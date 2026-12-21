package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"libquava/discovery"
	quavaft "libquava/file-transfer"
	lq "libquava/models"
	"libquava/protocol"
	"libquava/session"
	"quavad/models"
)

func (d *Daemon) connect(req models.Request, enc *json.Encoder) {
	if err := d.startSession(req.PeerDeviceID); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	_ = enc.Encode(models.Response{})
}

// startSession begins keeping a session with a paired peer alive. It is a no-op
// when one is already running. The session retries on its own until the peer
// is reachable, so this can be called for phones that are not on the network.
func (d *Daemon) startSession(peerID string) error {
	d.mu.Lock()
	peer, ok := d.store.Device(peerID)
	if !ok {
		d.mu.Unlock()
		return errors.New("peer device is not paired")
	}

	identity, ok := d.store.Identity()
	if !ok {
		d.mu.Unlock()
		return errors.New("local identity not found")
	}

	if _, exists := d.sessions[peer.PeerDeviceID]; exists {
		d.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(d.ctx)
	d.sessions[peer.PeerDeviceID] = &models.ManagedSession{Cancel: cancel}
	d.mu.Unlock()

	go d.runSession(ctx, identity, peer)

	return nil
}

// startAutoConnect connects to every paired device that has automatic
// connecting on, which is the default.
func (d *Daemon) startAutoConnect() {
	d.mu.Lock()
	var ids []string
	for _, device := range d.store.Devices() {
		if d.store.AutoConnect(device.PeerDeviceID) {
			ids = append(ids, device.PeerDeviceID)
		}
	}
	d.mu.Unlock()

	for _, id := range ids {
		if err := d.startSession(id); err != nil {
			log.Printf("session: auto-connect %s: %v", id, err)
		}
	}
}

// setAutoConnect changes the saved preference. Turning it on also starts a
// session; turning it off leaves any current session alone.
func (d *Daemon) setAutoConnect(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	err := d.store.SetAutoConnect(req.PeerDeviceID, enabled)
	if err == nil {
		err = d.store.Save()
	}
	d.mu.Unlock()

	if err == nil && enabled {
		err = d.startSession(req.PeerDeviceID)
	}
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

// disconnect cancels the managed session for one peer. runSession performs the
// remaining cleanup and removes the entry once the protocol connection closes.
func (d *Daemon) disconnect(req models.Request, enc *json.Encoder) {
	d.mu.Lock()
	managed := d.sessions[req.PeerDeviceID]
	if managed == nil {
		d.mu.Unlock()
		_ = enc.Encode(models.Response{Error: "peer device is not connected"})
		return
	}
	cancel := managed.Cancel
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	_ = enc.Encode(models.Response{})
}

func (d *Daemon) runSession(ctx context.Context, identity lq.IdentityFile, peer lq.PairResult) {
	// The shared watcher listens for the phone to announce itself. Sessions
	// that cannot use it (no multicast-capable network at startup) fall back
	// to a private client.
	var client *discovery.Client
	if d.watcher == nil {
		var err error
		client, err = discovery.NewClient()
		if err != nil {
			d.clearSession(peer.PeerDeviceID)
			return
		}

		defer func() { _ = client.Close() }()
	}

	if err := session.RunWithCallbacks(ctx, identity, peer, func(dialCtx context.Context) (*protocol.Conn, error) {
		var device discovery.Device
		var err error
		if d.watcher != nil {
			// Waits quietly until the phone is heard; asks only occasionally.
			device, err = d.watcher.Find(dialCtx, peer.PeerDeviceID)
		} else {
			findCtx, cancelFind := context.WithTimeout(dialCtx, 8*time.Second)
			device, err = client.Find(findCtx, peer.PeerDeviceID)
			cancelFind()
		}
		if err != nil {
			return nil, fmt.Errorf("find %s: %w", peer.PeerDeviceID, err)
		}

		connection, err := device.Connect(dialCtx)
		if err != nil {
			// The address may be stale (new IP, phone gone); wait for a fresh announcement.
			if d.watcher != nil {
				d.watcher.Forget(peer.PeerDeviceID)
			}
			return nil, err
		}

		return connection.ProtocolConn(), nil
	}, func(active *session.Session) {
		d.registerHandlers(active, peer)
	}, func(active *session.Session) {
		log.Printf("session: %s connected from %s", peer.PeerDeviceID, active.RemoteAddr())
		d.mu.Lock()
		if managed := d.sessions[peer.PeerDeviceID]; managed != nil {
			managed.Active = active
		}
		// A phone the user chose to always allow gets remote input back on its
		// own, unless another device currently owns it.
		if d.store.InputAuto(peer.PeerDeviceID) && (d.inputOwner == "" || d.inputOwner == peer.PeerDeviceID) {
			d.inputOwner = peer.PeerDeviceID
			d.inputEnabled[peer.PeerDeviceID] = true
		}
		d.mu.Unlock()
		d.startBrowse(peer.PeerDeviceID, peer.PeerDeviceName, active)
	}, func(cause error) {
		d.stopBrowse(peer.PeerDeviceID)
		if cause != nil && !errors.Is(cause, context.Canceled) {
			log.Printf("session: %s unavailable, will retry: %v", peer.PeerDeviceID, cause)
		}
		d.mu.Lock()
		if managed := d.sessions[peer.PeerDeviceID]; managed != nil {
			managed.Active = nil
		}
		wasInputOwner := d.inputOwner == peer.PeerDeviceID
		if wasInputOwner {
			d.inputOwner = ""
			d.inputEnabled[peer.PeerDeviceID] = false
		}
		d.mu.Unlock()
		if wasInputOwner {
			if resetErr := d.resetRemoteInput(); resetErr != nil {
				log.Printf("input: release state after session loss: %v", resetErr)
			}
		}
	}); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("session: %s ended: %v", peer.PeerDeviceID, err)
	}

	d.clearSession(peer.PeerDeviceID)
}

// registerHandlers answers what a newly connected phone may ask of this
// computer.
func (d *Daemon) registerHandlers(active *session.Session, peer lq.PairResult) {
	active.SetRemoteInputHandler(func(inputCtx context.Context, event lq.RemoteInput) error {
		d.mu.Lock()
		enabled := d.inputEnabled[peer.PeerDeviceID] && d.inputOwner == peer.PeerDeviceID
		d.mu.Unlock()
		if !enabled {
			return errors.New("remote input is disabled for this device")
		}
		return d.applyRemoteInput(inputCtx, event)
	})
	active.SetClipboardHandler(func(clipboardCtx context.Context, content lq.ClipboardContent) error {
		d.mu.Lock()
		ready := d.clipboardReady
		d.mu.Unlock()
		if !ready {
			return errors.New("host clipboard service is unavailable in this session")
		}
		if content.ContentType != lq.Text {
			return fmt.Errorf("unsupported clipboard content type %q", content.ContentType)
		}
		if len(content.Content) > protocol.MaxClipboardBytes {
			return errors.New("clipboard payload exceeds 48 KiB sync limit")
		}
		return d.platform.Clipboard.Write(clipboardCtx, content)
	})
	active.SetUnpairHandler(func() {
		log.Printf("session: %s asked to be unpaired", peer.PeerDeviceID)
		if err := d.forgetDevice(peer.PeerDeviceID); err != nil {
			log.Printf("session: unpair %s: %v", peer.PeerDeviceID, err)
		}
	})
	active.SetAndroidNotificationHandler(func(ctx context.Context, notification lq.AndroidNotificationContent) error {
		phone := d.platform.PhoneNotifications
		if phone == nil || !d.notificationSyncsToHost(peer.PeerDeviceID) {
			return nil
		}
		return phone.Show(ctx, notification)
	})
	active.SetCallMuteHandler(func(_ context.Context, inCall bool) error {
		return d.applyCallMute(inCall)
	})
	active.SetSSHOpenHandler(func(sshCtx context.Context, req session.SSHOpenRequest) (io.ReadWriteCloser, [32]byte, error) {
		d.mu.Lock()
		allowed := d.store.SSHAllowed(peer.PeerDeviceID)
		d.mu.Unlock()
		if !allowed {
			return nil, [32]byte{}, errors.New("ssh access is not enabled for this device")
		}
		if d.platform.SSH == nil {
			return nil, [32]byte{}, errors.New("ssh service unavailable")
		}
		return d.platform.SSH.OpenTunnel(sshCtx, req.ClientPublicKey)
	})

	active.Files().SetOpenHandler(func(context.Context) error {
		if d.fileTransferService() == nil {
			return errors.New("file transfer is unavailable")
		}
		return nil
	})

	active.Files().SetPushHandler(func(_ context.Context, req lq.PushRequest) (lq.IncomingSink, error) {
		return d.acceptPush(peer.PeerDeviceID, req)
	})

	active.Files().SetObserver(func(event lq.TransferEvent) {
		d.transfers.observe(peer.PeerDeviceID, peer.PeerDeviceName, event)
	})

	active.Files().SetBrowseHandler(func(ctx context.Context, req lq.BrowseRequest) lq.BrowseReply {
		return d.answerBrowse(ctx, peer.PeerDeviceID, active, req)
	})
}

// acceptPush decides where a file the phone pushes goes, if anywhere.
func (d *Daemon) acceptPush(peerID string, req lq.PushRequest) (lq.IncomingSink, error) {
	d.mu.Lock()
	service := d.ftService
	autoAccept := d.store.AutoAcceptFT(peerID)
	browseAllowed := d.store.BrowseAllowed(peerID)
	d.mu.Unlock()
	if service == nil {
		return nil, errors.New("file transfer is unavailable")
	}
	// An upload from the phone's explorer names its folder. A phone
	// allowed to browse can already change any file this user can,
	// so it needs no separate auto-accept; any other phone's push
	// still lands in the file-transfer folder or not at all.
	if req.Directory != "" {
		if !browseAllowed {
			log.Printf("file transfer: declined upload of %q to %s from %s: browsing is off", req.Filename, req.Directory, peerID)
			return nil, errors.New("browsing this computer is off for this phone")
		}
		dir, err := d.platform.HostFiles.Directory(req.Directory)
		if err != nil {
			return nil, err
		}
		incoming, err := (&quavaft.Service{Directory: dir}).OpenIncoming(req.Filename, req.Size)
		if err != nil {
			log.Printf("file transfer: cannot accept upload %q into %s from %s: %v", req.Filename, dir, peerID, err)
			return nil, err
		}
		return incoming, nil
	}
	if !autoAccept {
		// Interactive accept/reject isn't wired up yet - see the
		// "Accept policy" paragraph of docs/protocol.md's File
		// transfer section.
		log.Printf("file transfer: declined %q (%d bytes) from %s: auto-accept is off", req.Filename, req.Size, peerID)
		return nil, errors.New("file transfer requires accepting on the host, which isn't supported yet - enable auto-accept for this device")
	}
	incoming, err := service.OpenIncoming(req.Filename, req.Size)
	if err != nil {
		log.Printf("file transfer: cannot accept %q from %s: %v", req.Filename, peerID, err)
		return nil, err
	}
	return incoming, nil
}

func (d *Daemon) clearSession(id string) {
	// A session cancelled from here (disconnect, unpair, shutdown) never
	// reaches the lost-connection callback, so unmount here as well.
	d.stopBrowse(id)
	d.mu.Lock()
	delete(d.sessions, id)
	wasInputOwner := d.inputOwner == id
	if wasInputOwner {
		d.inputOwner = ""
		d.inputEnabled[id] = false
	}
	d.mu.Unlock()
	if wasInputOwner {
		if err := d.resetRemoteInput(); err != nil {
			log.Printf("input: release state after disconnect: %v", err)
		}
	}
}

// setSSHAllowed remembers (or forgets) that a paired phone may open an SSH
// tunnel. Unlike input-auto, this never retroactively grants access to an
// already-open tunnel - each tunnel is authorized fresh when it opens.
func (d *Daemon) setSSHAllowed(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.store.SetSSHAllowed(req.PeerDeviceID, enabled); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

// forgetDevice ends any session with the device, then removes its trust record
// and settings from the config.
func (d *Daemon) forgetDevice(id string) error {
	d.mu.Lock()
	managed := d.sessions[id]
	wasInputOwner := d.inputOwner == id
	if wasInputOwner {
		d.inputOwner = ""
	}
	delete(d.inputEnabled, id)

	err := d.store.RemoveDevice(id)
	if err == nil {
		err = d.store.Save()
	}
	d.mu.Unlock()

	if managed != nil && managed.Cancel != nil {
		managed.Cancel()
	}
	if wasInputOwner {
		if resetErr := d.resetRemoteInput(); resetErr != nil {
			log.Printf("input: release state after unpair: %v", resetErr)
		}
	}
	return err
}

// unpair asks a connected phone to forget this host (best effort), then forgets
// the phone locally.
func (d *Daemon) unpair(req models.Request, enc *json.Encoder) {
	d.mu.Lock()
	_, paired := d.store.Device(req.PeerDeviceID)
	var active *session.Session
	if managed := d.sessions[req.PeerDeviceID]; managed != nil {
		active = managed.Active
	}
	d.mu.Unlock()

	if !paired {
		_ = enc.Encode(models.Response{Error: "peer device is not paired"})
		return
	}

	if active != nil {
		ctx, cancel := context.WithTimeout(d.ctx, 3*time.Second)
		if err := active.Unpair(ctx); err != nil {
			log.Printf("unpair: %s did not acknowledge: %v", req.PeerDeviceID, err)
		}
		cancel()
	}

	if err := d.forgetDevice(req.PeerDeviceID); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}
