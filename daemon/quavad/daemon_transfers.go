package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"libquava/config"
	quavaft "libquava/file-transfer"
	lq "libquava/models"
	"libquava/notifications"
	"libquava/protocol"
	"libquava/session"
	"quavad/models"
)

// maxTransfersListed bounds the history kept for the desktop app; the
// oldest finished transfers fall off first.
const maxTransfersListed = 50

// transferBook is every file transfer this daemon has seen since it
// started, newest first. Sessions report into it; the IPC "file-transfers"
// command and the desktop notifications read from it.
type transferBook struct {
	mu      sync.Mutex
	list    []*lq.FileTransfer
	started map[string]time.Time
	speed   map[string]*speedSample

	notifier *notifications.TransferNotifier
	// Notifications go out from one goroutine, newest state per transfer
	// only, so a slow notification server never stalls a session and an
	// out-of-date progress update can't land after the final one.
	pending map[string]lq.FileTransfer
	wake    chan struct{}
}

func newTransferBook() *transferBook {
	return &transferBook{
		started: map[string]time.Time{},
		speed:   map[string]*speedSample{},
		pending: map[string]lq.FileTransfer{},
		wake:    make(chan struct{}, 1),
	}
}

// observe records one session event. It runs on session goroutines, so it
// does nothing slow.
func (b *transferBook) observe(peerID, peerName string, event lq.TransferEvent) {
	now := time.Now()

	b.mu.Lock()
	var record *lq.FileTransfer
	for _, t := range b.list {
		if t.ID == event.ID && t.PeerDeviceID == peerID {
			record = t
			break
		}
	}
	previous := lq.FileTransfer{}
	isNew := record == nil
	if isNew {
		record = &lq.FileTransfer{ID: event.ID, PeerDeviceID: peerID, StartedAt: now.UnixMilli()}
		b.list = append([]*lq.FileTransfer{record}, b.list...)
		b.started[event.ID] = now
		b.speed[event.ID] = &speedSample{at: now}
		b.trim()
	} else {
		previous = *record
	}
	record.PeerName = peerName
	record.Direction = event.Direction
	record.Name = event.Name
	record.Size = event.Size
	record.Bytes = event.Bytes
	record.State = event.State
	record.Paused = event.Paused
	record.PausedBy = event.PausedBy
	record.Error = event.Err
	record.Path = event.Path
	record.UpdatedAt = now.UnixMilli()
	elapsed := now.Sub(b.started[event.ID])
	if sample := b.speed[event.ID]; sample != nil {
		record.Rate = sample.update(now, record)
		elapsed -= sample.pausedFor
	}
	snapshot := *record
	if snapshot.Finished() {
		delete(b.started, event.ID)
		delete(b.speed, event.ID)
	}
	b.pending[snapshot.ID] = snapshot
	b.mu.Unlock()

	logTransfer(snapshot, previous, isNew, elapsed)
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// speedSample turns progress events into a transfer speed: the bytes moved
// since the last sample, smoothed over a few seconds so a progress display
// doesn't jitter, and without the time spent paused.
type speedSample struct {
	at        time.Time
	bytes     int64
	rate      float64
	pausedAt  time.Time
	pausedFor time.Duration
}

// speedWindow is how often a new sample is taken; between samples the
// last rate stands.
const speedWindow = 500 * time.Millisecond

func (s *speedSample) update(now time.Time, t *lq.FileTransfer) int64 {
	if t.Paused {
		if s.pausedAt.IsZero() {
			s.pausedAt = now
		}
		return 0
	}
	if !s.pausedAt.IsZero() {
		s.pausedFor += now.Sub(s.pausedAt)
		s.pausedAt = time.Time{}
		s.at, s.bytes = now, t.Bytes // restart from here, not from before the pause
	}
	if t.Finished() {
		active := now.Sub(time.UnixMilli(t.StartedAt)) - s.pausedFor
		if t.State == lq.FileTransferDone && active > 0 {
			return int64(float64(t.Size) / active.Seconds())
		}
		return 0
	}
	if dt := now.Sub(s.at); dt >= speedWindow {
		instant := float64(t.Bytes-s.bytes) / dt.Seconds()
		if s.rate == 0 {
			s.rate = instant
		} else {
			s.rate = 0.6*s.rate + 0.4*instant
		}
		s.at, s.bytes = now, t.Bytes
	}
	return int64(s.rate)
}

// trim drops the oldest finished transfers beyond the limit. Call with mu held.
func (b *transferBook) trim() {
	for len(b.list) > maxTransfersListed {
		dropped := false
		for i := len(b.list) - 1; i >= 0; i-- {
			if b.list[i].Finished() {
				b.list = append(b.list[:i], b.list[i+1:]...)
				dropped = true
				break
			}
		}
		if !dropped {
			return
		}
	}
}

func logTransfer(t, previous lq.FileTransfer, isNew bool, elapsed time.Duration) {
	verb, preposition := "receiving", "from"
	if t.Direction == lq.FileTransferSend {
		verb, preposition = "sending", "to"
	}
	who := fmt.Sprintf("%s (%s)", t.PeerName, t.PeerDeviceID)

	if isNew {
		log.Printf("file transfer: %s %q (%d bytes) %s %s, id=%s", verb, t.Name, t.Size, preposition, who, t.ID)
	}
	if t.Paused != previous.Paused && !t.Finished() {
		by := "here"
		if t.PausedBy == lq.FileTransferPausedPeer {
			by = "on " + who
		}
		if t.Paused {
			log.Printf("file transfer: %q paused %s at %d of %d bytes", t.Name, by, t.Bytes, t.Size)
		} else {
			log.Printf("file transfer: %q resumed", t.Name)
		}
	}
	if !t.Finished() || previous.Finished() {
		return
	}
	switch t.State {
	case lq.FileTransferDone:
		rate := ""
		if seconds := elapsed.Seconds(); seconds > 0 {
			rate = fmt.Sprintf(", %.1f MB/s", float64(t.Size)/seconds/1e6)
		}
		where := ""
		if t.Path != "" {
			where = " -> " + t.Path
		}
		log.Printf("file transfer: %q done in %s%s%s", t.Name, elapsed.Round(10*time.Millisecond), rate, where)
	case lq.FileTransferCancelled:
		log.Printf("file transfer: %q cancelled after %d of %d bytes: %s", t.Name, t.Bytes, t.Size, t.Error)
	default:
		log.Printf("file transfer: %q failed after %d of %d bytes: %s", t.Name, t.Bytes, t.Size, t.Error)
	}
}

// runNotifications shows each transfer's latest state until ctx ends.
func (b *transferBook) runNotifications(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		}
		b.mu.Lock()
		batch := b.pending
		b.pending = map[string]lq.FileTransfer{}
		b.mu.Unlock()
		for _, t := range batch {
			b.notifier.Update(t)
		}
	}
}

func (b *transferBook) snapshot() []lq.FileTransfer {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]lq.FileTransfer, 0, len(b.list))
	for _, t := range b.list {
		out = append(out, *t)
	}
	return out
}

func (b *transferBook) peerOf(transferID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.list {
		if t.ID == transferID {
			return t.PeerDeviceID, !t.Finished()
		}
	}
	return "", false
}

func (b *transferBook) clearFinished() {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.list[:0]
	for _, t := range b.list {
		if !t.Finished() {
			kept = append(kept, t)
		}
	}
	b.list = kept
}

// ---- Daemon side -------------------------------------------------------------

// controlTransfer pauses, resumes or cancels a transfer in progress.
func (d *Daemon) controlTransfer(ctx context.Context, transferID, action string) error {
	peerID, active := d.transfers.peerOf(transferID)
	if !active {
		return fmt.Errorf("transfer %s is not in progress", transferID)
	}
	d.mu.Lock()
	var current *session.Session
	if managed := d.sessions[peerID]; managed != nil {
		current = managed.Active
	}
	d.mu.Unlock()
	if current == nil {
		return fmt.Errorf("the device for transfer %s is not connected", transferID)
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	switch action {
	case notifications.TransferActionPause:
		return current.Files().Pause(ctx, transferID, true)
	case notifications.TransferActionResume:
		return current.Files().Pause(ctx, transferID, false)
	case notifications.TransferActionCancel:
		return current.Files().Cancel(ctx, transferID)
	}
	return fmt.Errorf("unknown transfer action %q", action)
}

// onTransferNotificationAction handles a button pressed on a desktop notification.
func (d *Daemon) onTransferNotificationAction(transferID, action string) {
	if err := d.controlTransfer(d.ctx, transferID, action); err != nil {
		log.Printf("file transfer: %s from notification failed: %v", action, err)
	}
}

func (d *Daemon) listTransfers(enc *json.Encoder) {
	_ = enc.Encode(models.Response{Transfers: d.transfers.snapshot()})
}

func (d *Daemon) transferAction(req models.Request, enc *json.Encoder, action string) {
	if err := d.controlTransfer(d.ctx, req.TransferID, action); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

// fileTransferService is the service received files go through. It is
// replaced when the save directory changes, so read it under d.mu.
func (d *Daemon) fileTransferService() *quavaft.Service {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ftService
}

func (d *Daemon) transferDirectory(enc *json.Encoder) {
	d.mu.Lock()
	dir := d.store.FileTransferDir()
	d.mu.Unlock()
	_ = enc.Encode(models.Response{Directory: dir})
}

// setTransferDirectory changes where received files are saved; an empty
// path goes back to the default (~/quava). The directory is created if
// needed, and a transfer already arriving finishes where it started.
func (d *Daemon) setTransferDirectory(req models.Request, enc *json.Encoder) {
	d.mu.Lock()
	defer d.mu.Unlock()

	previous := d.store.FileTransferDir()
	if err := d.store.SetFileTransferDir(req.Path); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	service, err := quavaft.NewService(d.store.FileTransferDir())
	if err == nil {
		err = service.CheckWritable()
	}
	if err != nil {
		_ = d.store.SetFileTransferDir(previous)
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = d.store.SetFileTransferDir(previous)
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	d.ftService = service
	log.Printf("file transfer: saving received files to %s", service.Directory)
	_ = enc.Encode(models.Response{Directory: service.Directory})
}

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
	mount  *quavaft.PhoneMount // read and written under d.browseMu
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
				var mount *quavaft.PhoneMount
				if err == nil {
					mount, err = quavaft.MountPhone(dir, phoneName, active.Files())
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
	if parent := filepath.Dir(mount.Dir); parent == config.DefaultPhoneMountDir() {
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

func (d *Daemon) phoneMountDir(enc *json.Encoder) {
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
	if err := quavaft.CheckMountParent(filepath.Clean(dir)); err != nil {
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
	dir, err := quavaft.MountDir(parent, phoneName)
	if err != nil {
		return "", 0, err
	}
	d.browseMu.Lock()
	defer d.browseMu.Unlock()
	for other, watch := range d.browse {
		if other != peerID && watch.mount != nil && watch.mount.Dir == dir {
			suffix := peerID
			if len(suffix) > 6 {
				suffix = suffix[:6]
			}
			dir, err := quavaft.MountDir(parent, phoneName+" "+suffix)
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
		return watch.mount.Dir
	}
	return ""
}

// ---- The phone browsing this computer ---------------------------------------

// answerBrowse carries out one request from the phone's file explorer. The
// permission is checked on every request, so turning it off takes effect at
// once, even mid-browse.
func (d *Daemon) answerBrowse(_ context.Context, peerID string, active *session.Session, req lq.BrowseRequest) lq.BrowseReply {
	d.mu.Lock()
	allowed := d.store.BrowseAllowed(peerID)
	d.mu.Unlock()
	if !allowed {
		return lq.BrowseReply{Err: &lq.BrowseError{
			Code:   protocol.BrowseErrDenied,
			Reason: "browsing this computer is off; turn it on in Quava's settings on the computer",
		}}
	}

	fail := func(err error) lq.BrowseReply {
		var browseErr *lq.BrowseError
		if !errors.As(err, &browseErr) {
			browseErr = &lq.BrowseError{Code: protocol.BrowseErrIO, Reason: err.Error()}
		}
		return lq.BrowseReply{Err: browseErr}
	}
	changed := func(err error, what string) lq.BrowseReply {
		if err != nil {
			return fail(err)
		}
		log.Printf("file transfer: %s from %s's explorer", what, peerID)
		return lq.BrowseReply{}
	}

	switch req.Op {
	case protocol.BrowseOpRoots:
		return lq.BrowseReply{Entries: quavaft.HostRoots()}
	case protocol.BrowseOpList:
		entries, err := quavaft.HostList(req.Path)
		if err != nil {
			return fail(err)
		}
		return lq.BrowseReply{Entries: entries}
	case protocol.BrowseOpStat:
		entry, err := quavaft.HostStat(req.Path)
		if err != nil {
			return fail(err)
		}
		return lq.BrowseReply{Entry: &entry}
	case protocol.BrowseOpMkdir:
		return changed(quavaft.HostMkdir(req.Path), "made folder "+req.Path)
	case protocol.BrowseOpDelete:
		return changed(quavaft.HostDelete(req.Path, req.Recursive), "deleted "+req.Path)
	case protocol.BrowseOpRename:
		return changed(quavaft.HostRename(req.Path, req.Target), "moved "+req.Path+" to "+req.Target)
	case protocol.BrowseOpPull:
		path, err := quavaft.HostFile(req.Path)
		if err != nil {
			return fail(err)
		}
		// The file travels as an ordinary push, so it gets the usual
		// progress, pause, cancel and notifications on both sides.
		go func() {
			if err := d.pushWhenIdle(active, path); err != nil {
				log.Printf("file transfer: sending %s to %s's explorer failed: %v", path, peerID, err)
			}
		}()
		return lq.BrowseReply{}
	}
	return lq.BrowseReply{Err: &lq.BrowseError{Code: protocol.BrowseErrUnsupported, Reason: "unknown request " + req.Op}}
}

// setBrowseAllowed lets (or stops) a paired phone's explorer browse this computer.
func (d *Daemon) setBrowseAllowed(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	previous := d.store.BrowseAllowed(req.PeerDeviceID)
	if err := d.store.SetBrowseAllowed(req.PeerDeviceID, enabled); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		// Requests read it under d.mu, held throughout, so none saw the
		// change that is now undone.
		_ = d.store.SetBrowseAllowed(req.PeerDeviceID, previous)
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	log.Printf("file transfer: browsing by %s turned %s", req.PeerDeviceID, map[bool]string{true: "on", false: "off"}[enabled])
	_ = enc.Encode(models.Response{})
}
