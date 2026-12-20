package filetransfer

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"strings"

	"libquava/models"
	"libquava/protocol"
)

type transfer struct {
	id     []byte
	event  models.TransferEvent
	resume chan struct{}
	cancel context.CancelFunc

	cancelled string
	failed    string
	pauseGen  uint64
}

func (l *Lane) emit(t *transfer) {
	l.mu.Lock()
	event := t.event
	l.mu.Unlock()
	if l.observer != nil {
		l.observer(event)
	}
}

func (l *Lane) currentByID(id []byte) *transfer {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current != nil && hmac.Equal(l.current.id, id) {
		return l.current
	}
	return nil
}

func (l *Lane) currentByHex(id string) *transfer {
	raw, err := hex.DecodeString(strings.TrimSpace(id))
	if err != nil {
		return nil
	}
	return l.currentByID(raw)
}

func (l *Lane) progress(t *transfer, n int64) {
	l.mu.Lock()
	t.event.Bytes += n
	l.mu.Unlock()
	l.emit(t)
}

func (l *Lane) finish(t *transfer, err error) error {
	l.mu.Lock()
	if t.event.State != models.FileTransferActive {
		l.mu.Unlock()
		return err
	}
	switch {
	case t.cancelled != "":
		t.event.State, t.event.Err = models.FileTransferCancelled, t.cancelled
		err = errors.New(t.cancelled)
	case t.failed != "":
		t.event.State, t.event.Err = models.FileTransferFailed, t.failed
		err = errors.New(t.failed)
	case err != nil:
		t.event.State, t.event.Err = models.FileTransferFailed, err.Error()
	default:
		t.event.State = models.FileTransferDone
	}
	t.event.Paused, t.event.PausedBy = false, ""
	if t.resume != nil {
		close(t.resume)
		t.resume = nil
	}
	if l.current == t {
		l.current = nil
	}
	l.mu.Unlock()
	l.emit(t)
	return err
}

func (l *Lane) endIncoming(state, reason string) {
	l.mu.Lock()
	t := l.current
	if t == nil || t.event.Direction != models.FileTransferReceive {
		l.mu.Unlock()
		return
	}
	if state == models.FileTransferCancelled && t.cancelled == "" {
		t.cancelled = reason
	}
	l.mu.Unlock()
	var err error
	if state == models.FileTransferFailed {
		err = errors.New(reason)
	}
	_ = l.finish(t, err)
}

func (l *Lane) peerCancelled(reason string) {
	cancelled := reason == "" || reason == "cancelled"
	if cancelled {
		reason = "cancelled on the other device"
	} else {
		reason = "the other device stopped: " + reason
	}
	l.mu.Lock()
	t := l.current
	if t != nil && t.cancelled == "" && t.failed == "" {
		if cancelled {
			t.cancelled = reason
		} else {
			t.failed = reason
		}
	}
	l.mu.Unlock()
	if t == nil {
		return
	}
	if t.cancel != nil {
		t.cancel()
		return
	}
	if cancelled {
		l.endIncoming(models.FileTransferCancelled, reason)
	} else {
		l.endIncoming(models.FileTransferFailed, reason)
	}
}

func (l *Lane) isPaused(t *transfer) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return t.resume != nil
}

func (l *Lane) waitResumed(ctx context.Context, t *transfer) error {
	for {
		l.mu.Lock()
		resume := t.resume
		l.mu.Unlock()
		if resume == nil {
			return nil
		}
		select {
		case <-resume:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *Lane) setPaused(t *transfer, paused bool, by string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t.event.State != models.FileTransferActive || t.event.Paused == paused {
		return false
	}
	t.event.Paused = paused
	t.pauseGen++
	if paused {
		t.event.PausedBy = by
		t.resume = make(chan struct{})
	} else {
		t.event.PausedBy = ""
		if t.resume != nil {
			close(t.resume)
			t.resume = nil
		}
	}
	return true
}

func (l *Lane) Pause(ctx context.Context, id string, paused bool) error {
	t := l.currentByHex(id)
	if t == nil {
		return errors.New("no such transfer in progress")
	}
	l.controlMu.Lock()
	defer l.controlMu.Unlock()

	l.mu.Lock()
	previousBy := t.event.PausedBy
	gen := t.pauseGen + 1
	l.mu.Unlock()
	if !l.setPaused(t, paused, models.FileTransferPausedLocal) {
		return nil
	}
	l.emit(t)
	if err := l.write(ctx, protocol.NewMessage(protocol.MessageFTPause, t.id, map[uint64]any{0: paused})); err != nil {
		l.mu.Lock()
		unchanged := t.pauseGen == gen
		l.mu.Unlock()
		if unchanged && l.setPaused(t, !paused, previousBy) {
			l.emit(t)
		}
		return err
	}
	return nil
}

func (l *Lane) Cancel(ctx context.Context, id string) error {
	t := l.currentByHex(id)
	if t == nil {
		return errors.New("no such transfer in progress")
	}
	l.mu.Lock()
	if t.cancelled == "" {
		t.cancelled = "cancelled"
	}
	l.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
	return l.closeTransfer(ctx, "cancelled")
}
