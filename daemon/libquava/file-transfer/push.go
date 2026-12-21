package filetransfer

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"path/filepath"
	"time"

	"libquava/crypto"
	"libquava/models"
	"libquava/protocol"
)

func (l *Lane) Push(ctx context.Context, path string) (err error) {
	outgoing, err := OpenOutgoing(path)
	if err != nil {
		l.failedEarly(path, err)
		return err
	}
	defer func() { _ = outgoing.Close() }()

	transferID, err := crypto.GenerateTransactionID()
	if err != nil {
		l.failedEarly(path, err)
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := &transfer{
		id:     transferID,
		cancel: cancel,
		event: models.TransferEvent{
			ID:        hex.EncodeToString(transferID),
			Direction: models.FileTransferSend,
			Name:      outgoing.Name,
			Size:      outgoing.Size,
			Path:      path,
			State:     models.FileTransferActive,
		},
	}

	l.mu.Lock()
	closed, busy := l.closed, l.busyLocked()
	if !busy && !closed {
		l.outgoing = true
		l.current = t
	}
	l.mu.Unlock()
	if closed {
		l.failedEarly(path, errClosed)
		return errClosed
	}
	if busy {
		return ErrBusy
	}
	l.emit(t)

	peerMayHold := false
	defer func() {
		err = l.finish(t, err)
		if err != nil && peerMayHold {
			l.resetPeerBracket(err.Error())
		}
		l.mu.Lock()
		l.outgoing = false
		l.mu.Unlock()
	}()

	if err := l.ensureOpen(ctx); err != nil {
		return err
	}

	payload := map[uint64]any{0: outgoing.Name, 1: uint64(outgoing.Size)}
	if outgoing.MimeType != "" {
		payload[2] = outgoing.MimeType
	}
	peerMayHold = true
	response, err := l.request(ctx, protocol.NewMessage(protocol.MessageFTFilePush, transferID, payload))
	if err != nil {
		return err
	}
	if err := checkAck(response, protocol.MessageFTFilePushAck, transferID, "file-push"); err != nil {
		return err
	}
	if err := refusal(response, "peer declined the file push"); err != nil {
		peerMayHold = false
		return err
	}

	acks, unsubscribe := l.conn.Subscribe(transferID, sendWindow+1)
	defer unsubscribe()
	w := &window{lane: l, transfer: t, acks: acks}

	buf := make([]byte, protocol.FTWriteChunkSize)
	var sent int64
	for {
		if l.isPaused(t) {
			if err := w.drain(ctx); err != nil {
				return err
			}
			if err := l.waitResumed(ctx, t); err != nil {
				return err
			}
		}
		if len(w.inFlight) >= sendWindow {
			if err := w.awaitOldest(ctx); err != nil {
				return err
			}
		}
		n, readErr := outgoing.Read(buf)
		if n > 0 {
			if sent+int64(n) > outgoing.Size {
				return errors.New("the file grew while it was being sent")
			}
			sent += int64(n)
			chunk := append([]byte(nil), buf[:n]...)
			if err := l.write(ctx, protocol.NewMessage(protocol.MessageFTWrite, transferID, map[uint64]any{0: chunk})); err != nil {
				return err
			}
			w.inFlight = append(w.inFlight, n)
		}
		if errors.Is(readErr, io.EOF) {
			if sent != outgoing.Size {
				return errors.New("the file shrank while it was being sent")
			}
			return w.drain(ctx)
		}
		if readErr != nil {
			return readErr
		}
	}
}

type window struct {
	lane     *Lane
	transfer *transfer
	acks     <-chan protocol.Message
	inFlight []int
}

func (w *window) awaitOldest(ctx context.Context) error {
	timer := time.NewTimer(protocol.FTRequestTimeout)
	defer timer.Stop()
	select {
	case ack := <-w.acks:
		if ack.Type != protocol.MessageFTWriteAck {
			return errors.New("invalid file-write acknowledgement")
		}
		if err := refusal(ack, "peer rejected a file chunk"); err != nil {
			return err
		}
		w.lane.progress(w.transfer, int64(w.inFlight[0]))
		w.inFlight = w.inFlight[1:]
		return nil
	case <-timer.C:
		return errors.New("the other device stopped acknowledging the file")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *window) drain(ctx context.Context) error {
	for len(w.inFlight) > 0 {
		if err := w.awaitOldest(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (l *Lane) busyLocked() bool {
	return l.incoming != nil || l.outgoing || l.pending != nil || l.closing
}

func (l *Lane) failedEarly(path string, err error) {
	if l.observer == nil {
		return
	}
	id, idErr := crypto.GenerateTransactionID()
	if idErr != nil {
		return
	}
	l.observer(models.TransferEvent{
		ID:        hex.EncodeToString(id),
		Direction: models.FileTransferSend,
		Name:      filepath.Base(path),
		Path:      path,
		State:     models.FileTransferFailed,
		Err:       err.Error(),
	})
}

func (l *Lane) resetPeerBracket(reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), protocol.FTRequestTimeout)
	defer cancel()
	go func() {
		select {
		case <-l.conn.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := l.closeTransfer(ctx, reason); err != nil {
		log.Printf("filetransfer: reset bracket: %v", err)
	}
}

func (l *Lane) ensureOpen(ctx context.Context) error {
	l.mu.Lock()
	open := l.open
	l.mu.Unlock()
	if open {
		return nil
	}

	transactionID, err := crypto.GenerateTransactionID()
	if err != nil {
		return err
	}
	response, err := l.request(ctx, protocol.NewMessage(protocol.MessageFTOpen, transactionID, map[uint64]any{}))
	if err != nil {
		return err
	}
	if err := checkAck(response, protocol.MessageFTOpenAck, transactionID, "file-transfer open"); err != nil {
		return err
	}
	if err := refusal(response, "file transfer was declined"); err != nil {
		return err
	}

	l.mu.Lock()
	closed := l.closed
	if !closed {
		l.open = true
		l.openID = append([]byte(nil), transactionID...)
	}
	l.mu.Unlock()
	if closed {
		return errClosed
	}
	return nil
}
