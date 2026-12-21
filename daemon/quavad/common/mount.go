package common

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"libquava/config"
	"libquava/session"
	"quavad/models"
)

// ---- Mounting phones ------------------------------------------------------

// browseCheckInterval is how often a connected phone's status is checked
// for a change in what it shares. Status reports arrive within a second or
// so of the change on the phone.
const browseCheckInterval = 2 * time.Second

// browseWatch mounts one connected phone's shared folders while it shares
// any, and takes them away when it stops sharing or disconnects.
type browseWatch struct {
	cancel context.CancelFunc
	done   chan struct{}
	mount  Mount // read and written under d.browseMu
	// mountGen is the d.mountGen the mount was placed under; once the mount
	// folder setting moves on, the mount is moved after it.
	mountGen uint64
	// unmountMu lets one unmount of this watch's mount run at a time; a
	// mount that fails to unmount stays recorded so it is tried again.
	unmountMu sync.Mutex
}

// startBrowse begins watching a phone that has just connected.
func (d *Daemon) startBrowse(peerID, phoneName string, active *session.Session) {
	d.stopBrowse(peerID)

	ctx, cancel := context.WithCancel(d.ctx)
	watch := &browseWatch{cancel: cancel, done: make(chan struct{})}
	d.browseMu.Lock()
	d.browse[peerID] = watch
	d.browseMu.Unlock()

	go func() {
		defer close(watch.done)
		defer func() {
			// One more try if the first fails: nothing retries after this.
			if d.unmountPhone(watch) != nil {
				time.Sleep(time.Second)
				_ = d.unmountPhone(watch)
			}
		}()

		ticker := time.NewTicker(browseCheckInterval)
		defer ticker.Stop()
		lastErr := ""
		for {
			status, ok := active.DeviceStatus()
			sharing := ok && status.SharedFolders > 0

			gen := d.currentMountGen() // before browseMu: d.mu is taken first elsewhere
			d.browseMu.Lock()
			mounted := watch.mount != nil
			stale := mounted && watch.mountGen != gen
			d.browseMu.Unlock()

			switch {
			case sharing && !mounted:
				dir, gen, err := d.browseDir(peerID, phoneName)
				var mount Mount
				if err == nil {
					mount, err = d.platform.Mounter.Mount(dir, phoneName, active.Files())
				}
				if err != nil {
					// Said once per distinct failure, not every tick.
					if err.Error() != lastErr {
						log.Printf("file transfer: cannot mount %s: %v", phoneName, err)
						lastErr = err.Error()
					}
				} else {
					lastErr = ""
					d.browseMu.Lock()
					watch.mount = mount
					watch.mountGen = gen
					d.browseMu.Unlock()
					// If the mount folder setting moved while this mounted,
					// the next tick finds the mount stale and moves it.
				}
			case !sharing && mounted, stale:
				_ = d.unmountPhone(watch)
			}

			select {
			case <-ctx.Done():
				return
			case <-active.Done():
				// The connection is gone, whichever way it ended: a dead
				// session must never leave its phone mounted.
				return
			case <-ticker.C:
			}
		}
	}()
}

// stopBrowse unmounts a phone that disconnected, waiting until it is done.
// The watch stays registered until then, so a shutdown sweep running at the
// same time still finds and waits for it.
func (d *Daemon) stopBrowse(peerID string) {
	d.browseMu.Lock()
	watch := d.browse[peerID]
	d.browseMu.Unlock()
	if watch == nil {
		return
	}
	watch.cancel()
	<-watch.done
	d.browseMu.Lock()
	if d.browse[peerID] == watch {
		delete(d.browse, peerID)
	}
	d.browseMu.Unlock()
}

// stopAllBrowse unmounts every phone; for shutdown.
func (d *Daemon) stopAllBrowse() {
	d.browseMu.Lock()
	peers := make([]string, 0, len(d.browse))
	for peerID := range d.browse {
		peers = append(peers, peerID)
	}
	d.browseMu.Unlock()
	for _, peerID := range peers {
		d.stopBrowse(peerID)
	}
}

// unmountPhone takes a watch's mount away. If that fails the mount stays
// recorded, so the watch tries again on its next check.
func (d *Daemon) unmountPhone(watch *browseWatch) error {
	watch.unmountMu.Lock()
	defer watch.unmountMu.Unlock()
	d.browseMu.Lock()
	mount := watch.mount
	d.browseMu.Unlock()
	if mount == nil {
		return nil
	}
	if err := mount.Unmount(); err != nil {
		log.Printf("file transfer: %v", err)
		return err
	}
	d.browseMu.Lock()
	if watch.mount == mount {
		watch.mount = nil
	}
	d.browseMu.Unlock()
	// ~/Phones only needs to exist while a phone is in it. A folder the user
	// set up is left alone: they may not be able to make it again (/mnt).
	if parent := filepath.Dir(mount.Dir()); parent == config.DefaultPhoneMountDir() {
		_ = os.Remove(parent) // fails, harmlessly, while another phone is there
	}
	return nil
}

// currentMountGen is the mount folder setting's generation. Don't call it
// with d.browseMu held: the status reply takes d.mu, then d.browseMu.
func (d *Daemon) currentMountGen() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.mountGen
}

func (d *Daemon) phoneMountDir(_ models.Request, enc *json.Encoder) {
	d.mu.Lock()
	dir := d.store.PhoneMountDir()
	d.mu.Unlock()
	_ = enc.Encode(models.Response{Directory: dir})
}

// setPhoneMountDir moves where phones are mounted (empty: back to ~/Phones).
// Phones mounted now are unmounted and come back at the new place within a
// couple of seconds.
func (d *Daemon) setPhoneMountDir(req models.Request, enc *json.Encoder) {
	dir := strings.TrimSpace(req.Path)
	if dir == "" {
		dir = config.DefaultPhoneMountDir()
	}
	if !filepath.IsAbs(dir) {
		_ = enc.Encode(models.Response{Error: "the mount folder must be an absolute path"})
		return
	}
	if err := d.platform.Mounter.CheckParent(filepath.Clean(dir)); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	d.mu.Lock()
	previous := d.store.PhoneMountDir()
	if err := d.store.SetPhoneMountDir(dir); err != nil {
		d.mu.Unlock()
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = d.store.SetPhoneMountDir(previous)
		d.mu.Unlock()
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	current := d.store.PhoneMountDir()
	if current != previous {
		d.mountGen++
	}
	d.mu.Unlock()

	if current != previous {
		log.Printf("file transfer: phones are now mounted in %s", current)
		d.browseMu.Lock()
		watches := make([]*browseWatch, 0, len(d.browse))
		for _, watch := range d.browse {
			watches = append(watches, watch)
		}
		d.browseMu.Unlock()
		// Each watch remounts on its next check, at the new place. One
		// that fails to unmount now, or that finishes a mount at the old
		// place after this, sees its mount is stale and moves it then.
		for _, watch := range watches {
			_ = d.unmountPhone(watch)
		}
	}
	_ = enc.Encode(models.Response{Directory: current})
}

// browseDir picks the mount folder, adding part of the device ID when two
// paired phones share a name, and returns the mount folder setting's
// generation it was picked under.
func (d *Daemon) browseDir(peerID, phoneName string) (string, uint64, error) {
	d.mu.Lock()
	parent := d.store.PhoneMountDir()
	gen := d.mountGen
	d.mu.Unlock()
	dir, err := d.platform.Mounter.MountDir(parent, phoneName)
	if err != nil {
		return "", 0, err
	}
	d.browseMu.Lock()
	defer d.browseMu.Unlock()
	for other, watch := range d.browse {
		if other != peerID && watch.mount != nil && watch.mount.Dir() == dir {
			suffix := peerID
			if len(suffix) > 6 {
				suffix = suffix[:6]
			}
			dir, err := d.platform.Mounter.MountDir(parent, phoneName+" "+suffix)
			return dir, gen, err
		}
	}
	return dir, gen, nil
}

// mountPath is where a phone is mounted right now, or "".
func (d *Daemon) mountPath(peerID string) string {
	d.browseMu.Lock()
	defer d.browseMu.Unlock()
	if watch := d.browse[peerID]; watch != nil && watch.mount != nil {
		return watch.mount.Dir()
	}
	return ""
}

