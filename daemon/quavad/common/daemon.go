// Package common is quavad itself: sessions with paired phones, the control
// socket the CLI talks to, and the features both drive. It builds on every OS;
// what it needs from the OS comes in through a Platform.
package common

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sync"
	"time"

	"libquava/config"
	"libquava/discovery"
	quavaft "libquava/file-transfer"
	"quavad/models"
)

type Daemon struct {
	ctx      context.Context
	platform Platform

	mu                  sync.Mutex
	store               *config.Store
	sessions            map[string]*models.ManagedSession
	inputEnabled        map[string]bool
	inputOwner          string
	clipboardReady      bool
	ftService           *quavaft.Service
	mountGen            uint64 // bumped whenever PhoneMountDir changes
	audioAutoMuted      bool   // true while a phone call put the host's audio into a mute WE applied
	audioWasMutedBefore bool   // the host's own mute state right before we auto-muted it

	inputMu         sync.Mutex
	inputDispatchMu sync.Mutex
	input           Input

	connMu      sync.Mutex
	connections map[net.Conn]struct{}

	browseMu sync.Mutex
	browse   map[string]*browseWatch // by peer device ID

	watcher   *discovery.Watcher
	transfers *transferBook
}

// New makes a daemon that runs until ctx ends.
func New(ctx context.Context, store *config.Store) *Daemon {
	return &Daemon{
		ctx:          ctx,
		store:        store,
		sessions:     map[string]*models.ManagedSession{},
		inputEnabled: map[string]bool{},
		connections:  map[net.Conn]struct{}{},
		browse:       map[string]*browseWatch{},
		transfers:    newTransferBook(),
	}
}

// Hooks are the callbacks a Platform reports events through.
func (d *Daemon) Hooks() Hooks {
	return Hooks{
		ClipboardChanged:           d.pushClipboardContent,
		HostNotification:           d.pushNotificationContent,
		HostNotificationClosed:     d.clearNotificationContent,
		PhoneNotificationAction:    d.sendAndroidNotificationAction,
		PhoneNotificationDismissed: d.dismissAndroidNotification,
		TransferAction:             d.onTransferNotificationAction,
	}
}

// Run serves the CLI and keeps sessions with paired phones until the
// daemon's context ends. It returns an error only if it could not start.
func (d *Daemon) Run(platform Platform) error {
	d.platform = platform

	listener, closeListener, err := platform.Listen(d.store.Dir())
	if err != nil {
		return err
	}

	if service, err := quavaft.NewService(d.store.FileTransferDir()); err != nil {
		log.Printf("file transfer: service unavailable: %v", err)
	} else {
		d.ftService = service
		log.Printf("file transfer: saving received files to %s", service.Directory)
	}

	// Phones mounted as folders must not outlive the daemon as dead mounts.
	defer d.stopAllBrowse()
	if notifier := platform.TransferNotifier; notifier != nil {
		d.transfers.notifier = notifier
		defer func() { _ = notifier.Close() }()
	}
	go d.transfers.runNotifications(d.ctx)

	if err := platform.Media.Start(d.ctx); err != nil {
		log.Printf("mpris: service unavailable: %v", err)
	} else {
		defer func() {
			if err := platform.Media.Stop(); err != nil {
				log.Printf("mpris: shutdown failed: %v", err)
			}
		}()
	}

	if clipboard := platform.Clipboard; clipboard != nil {
		clipboardCtx, clipboardCancel := context.WithCancel(d.ctx)
		defer clipboardCancel()
		if err := clipboard.Start(clipboardCtx); err != nil {
			log.Printf("clipboard: failed to start: %v", err)
		} else {
			d.clipboardReady = true
		}
		defer clipboard.Stop()
	}

	if phone := platform.PhoneNotifications; phone != nil {
		phone.SetFilters(d.store.NotificationFilters())
		defer func() {
			if err := phone.Close(); err != nil {
				log.Printf("notifications: stop android bridge: %v", err)
			}
		}()
	}

	if host := platform.HostNotifications; host != nil {
		notifCtx, notifCancel := context.WithCancel(d.ctx)
		defer notifCancel()
		if err := host.Start(notifCtx); err != nil {
			log.Printf("notifications: start: %v", err)
		}
		defer func() {
			if err := host.Stop(); err != nil {
				log.Printf("notifications: close dbus connection: %v", err)
			}
		}()
	}

	defer closeListener()

	// Reconnect to paired phones on its own. The watcher listens for their
	// announcements instead of polling the network.
	if watcher, err := discovery.NewWatcher(); err != nil {
		log.Printf("discovery: watcher unavailable, falling back to per-session discovery: %v", err)
	} else {
		watcher.Start(d.ctx)
		d.watcher = watcher
	}
	d.startAutoConnect()

	go d.shutdownWatchdog(listener)
	d.serve(listener)
	return nil
}

// serve answers CLI connections until the listener closes, then ends every
// session and waits for the connections still being handled.
func (d *Daemon) serve(listener net.Listener) {
	var handlers sync.WaitGroup
	for {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			if d.ctx.Err() != nil || errors.Is(acceptErr, net.ErrClosed) {
				break
			}

			log.Printf("ipc: accept failed: %v", acceptErr)
			time.Sleep(100 * time.Millisecond)

			continue
		}

		handlers.Add(1)
		go func(conn net.Conn) {
			defer handlers.Done()
			d.handle(conn)
		}(connection)
	}

	d.shutdown()
	handlers.Wait()
}

// shutdownWatchdog closes the listener once the daemon is told to stop. If
// cleanup then blocks (a hung D-Bus call, a stuck handler), a stopping daemon
// would otherwise sit in "deactivating" until the service manager kills it,
// with the control socket unanswered and every CLI call hanging. Dump
// goroutines so the cause shows up in the log.
func (d *Daemon) shutdownWatchdog(listener net.Listener) {
	<-d.ctx.Done()
	_ = listener.Close()

	time.Sleep(8 * time.Second)
	log.Printf("shutdown: cleanup did not finish within 8s; dumping goroutines and exiting")
	_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
	os.Exit(1)
}

func (d *Daemon) shutdown() {
	d.connMu.Lock()
	for conn := range d.connections {
		_ = conn.Close()
	}
	d.connMu.Unlock()
	d.mu.Lock()
	for _, managed := range d.sessions {
		if managed.Cancel != nil {
			managed.Cancel()
		}
	}
	d.inputOwner = ""
	for id := range d.inputEnabled {
		d.inputEnabled[id] = false
	}
	d.mu.Unlock()
	if err := d.resetRemoteInput(); err != nil {
		log.Printf("input: shutdown cleanup: %v", err)
	}
}

// SSHKeyPath is where the SSH service keeps its host key.
func SSHKeyPath(store *config.Store) string {
	return filepath.Join(store.Dir(), "ssh_host_key")
}
