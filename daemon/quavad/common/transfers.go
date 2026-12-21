package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	quavaft "libquava/file-transfer"
	lq "libquava/models"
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

	notifier TransferNotifier // nil: no desktop notifications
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
		if b.notifier == nil {
			continue
		}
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
	case lq.FileTransferActionPause:
		return current.Files().Pause(ctx, transferID, true)
	case lq.FileTransferActionResume:
		return current.Files().Pause(ctx, transferID, false)
	case lq.FileTransferActionCancel:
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

func (d *Daemon) listTransfers(_ models.Request, enc *json.Encoder) {
	_ = enc.Encode(models.Response{Transfers: d.transfers.snapshot()})
}

func (d *Daemon) clearTransfers(_ models.Request, enc *json.Encoder) {
	d.transfers.clearFinished()
	_ = enc.Encode(models.Response{})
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

func (d *Daemon) transferDirectory(_ models.Request, enc *json.Encoder) {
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


// filePush starts sending local files to a connected phone, one after
// another, and replies once they are queued, not when they finish: a large
// file outlasts any IPC reply deadline, and both apps show the progress.
// Outcomes are logged.
func (d *Daemon) filePush(req models.Request, enc *json.Encoder) {
	paths := req.Paths
	if req.Path != "" {
		paths = append([]string{req.Path}, paths...)
	}
	if len(paths) == 0 {
		_ = enc.Encode(models.Response{Error: "file-push needs a path"})
		return
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			_ = enc.Encode(models.Response{Error: "file-push needs absolute paths"})
			return
		}
		if info, err := os.Stat(path); err != nil {
			_ = enc.Encode(models.Response{Error: err.Error()})
			return
		} else if !info.Mode().IsRegular() {
			_ = enc.Encode(models.Response{Error: path + " is not a regular file"})
			return
		}
	}

	d.mu.Lock()
	var active *session.Session
	if managed := d.sessions[req.PeerDeviceID]; managed != nil {
		active = managed.Active
	}
	d.mu.Unlock()

	if active == nil {
		_ = enc.Encode(models.Response{Error: "no active session; use connect first"})
		return
	}

	go func() {
		for _, path := range paths {
			if err := d.pushWhenIdle(active, path); err != nil {
				log.Printf("file transfer: push %s to %s failed: %v", path, req.PeerDeviceID, err)
			}
		}
	}()
	_ = enc.Encode(models.Response{})
}

// pushWhenIdle pushes one file, first waiting out a transfer that is
// already running on the session (the protocol moves one at a time).
func (d *Daemon) pushWhenIdle(active *session.Session, path string) error {
	for {
		err := active.Files().Push(d.ctx, path)
		if !errors.Is(err, quavaft.ErrBusy) {
			return err
		}
		select {
		case <-d.ctx.Done():
			return d.ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// setAutoAcceptFT remembers whether files a paired phone pushes are accepted
// without asking. Like SSH access, it is checked fresh on every push.
func (d *Daemon) setAutoAcceptFT(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	previous := d.store.AutoAcceptFT(req.PeerDeviceID)
	if err := d.store.SetAutoAcceptFT(req.PeerDeviceID, enabled); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		// Pushes read it under d.mu, held throughout, so none saw the
		// change that is now undone.
		_ = d.store.SetAutoAcceptFT(req.PeerDeviceID, previous)
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

