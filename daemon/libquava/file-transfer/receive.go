package filetransfer

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"log"

	"libquava/models"
	"libquava/protocol"
)

func (l *Lane) handleOpen(ctx context.Context, msg protocol.Message) error {
	l.mu.Lock()
	alreadyOpen := l.open
	l.mu.Unlock()
	if alreadyOpen {
		return l.ack(ctx, protocol.MessageFTOpenAck, msg.TransactionID, true, "")
	}

	if l.openHandler == nil {
		return l.ack(ctx, protocol.MessageFTOpenAck, msg.TransactionID, false, "file transfer is unavailable")
	}
	if err := l.openHandler(ctx); err != nil {
		return l.ack(ctx, protocol.MessageFTOpenAck, msg.TransactionID, false, err.Error())
	}

	l.mu.Lock()
	closed := l.closed
	if !closed {
		l.open = true
		l.openID = append([]byte(nil), msg.TransactionID...)
	}
	l.mu.Unlock()
	if closed {
		return l.ack(ctx, protocol.MessageFTOpenAck, msg.TransactionID, false, "the session is closing")
	}
	return l.ack(ctx, protocol.MessageFTOpenAck, msg.TransactionID, true, "")
}

func (l *Lane) handlePush(ctx context.Context, msg protocol.Message) error {
	refuse := func(reason string) error {
		return l.ack(ctx, protocol.MessageFTFilePushAck, msg.TransactionID, false, reason)
	}
	filename, err := protocol.PayloadString(msg.Payload, 0)
	if err != nil {
		return refuse("invalid request")
	}
	size, err := protocol.PayloadUint(msg.Payload, 1)
	if err != nil || len(msg.TransactionID) == 0 {
		return refuse("invalid request")
	}
	mimeType, _ := protocol.PayloadString(msg.Payload, 2)
	directory, _ := protocol.PayloadString(msg.Payload, protocol.FTFilePushDirectory)
	if l.pushHandler == nil {
		return refuse("file transfer is unavailable")
	}

	reservation := append([]byte(nil), msg.TransactionID...)
	l.mu.Lock()
	open, busy := l.open && !l.closed, l.busyLocked()
	if open && !busy {
		l.pending = reservation
	}
	l.mu.Unlock()
	if !open {
		return refuse("file transfer is not open")
	}
	if busy {
		return refuse("a transfer is already in progress")
	}
	release := func() {
		l.mu.Lock()
		if hmac.Equal(l.pending, reservation) {
			l.pending = nil
		}
		l.mu.Unlock()
	}

	dest, err := l.pushHandler(ctx, models.PushRequest{Filename: filename, Size: int64(size), MimeType: mimeType, Directory: directory})
	if err != nil {
		release()
		return refuse(err.Error())
	}

	t := &transfer{
		id: reservation,
		event: models.TransferEvent{
			ID:        hex.EncodeToString(reservation),
			Direction: models.FileTransferReceive,
			Name:      filename,
			Size:      int64(size),
			State:     models.FileTransferActive,
			Path:      dest.Destination(),
		},
	}

	empty := dest.Done()
	l.mu.Lock()
	owned := !l.closed && hmac.Equal(l.pending, reservation)
	if owned && !empty {
		l.pending = nil
		l.incoming = dest
		l.incomingID = reservation
		l.current = t
		if hmac.Equal(l.earlyPause, reservation) && l.earlyPaused {
			t.event.Paused = true
			t.event.PausedBy = models.FileTransferPausedPeer
			t.resume = make(chan struct{})
		}
		l.earlyPause = nil
	}
	l.mu.Unlock()
	if !owned {
		dest.Abort()
		return refuse("file transfer was closed")
	}

	if empty {
		err := dest.Finalize()
		release()
		if err != nil {
			dest.Abort()
			return refuse(err.Error())
		}
		t.event.Path = dest.Destination()
		l.emit(t)
		_ = l.finish(t, nil)
		return l.ack(ctx, protocol.MessageFTFilePushAck, msg.TransactionID, true, "")
	}
	l.emit(t)
	return l.ack(ctx, protocol.MessageFTFilePushAck, msg.TransactionID, true, "")
}

func (l *Lane) handleWrite(ctx context.Context, msg protocol.Message) error {
	chunk, err := protocol.PayloadBytes(msg.Payload, 0)
	if err != nil {
		return l.ack(ctx, protocol.MessageFTWriteAck, msg.TransactionID, false, "invalid chunk")
	}

	l.mu.Lock()
	dest := l.incoming
	matches := dest != nil && hmac.Equal(msg.TransactionID, l.incomingID)
	l.mu.Unlock()
	if !matches {
		return l.ack(ctx, protocol.MessageFTWriteAck, msg.TransactionID, false, "no active transfer")
	}

	fail := func(err error, abortReason string) error {
		ackErr := l.ack(ctx, protocol.MessageFTWriteAck, msg.TransactionID, false, err.Error())
		l.endIncoming(models.FileTransferFailed, err.Error())
		l.abort(ctx, abortReason)
		return ackErr
	}
	if err := dest.Write(chunk); err != nil {
		return fail(err, "file-transfer write failed")
	}
	t := l.currentByID(msg.TransactionID)
	if t != nil {
		l.progress(t, int64(len(chunk)))
	}

	if dest.Done() {
		if err := dest.Finalize(); err != nil {
			return fail(err, "file-transfer finalize failed")
		}
		l.mu.Lock()
		l.incoming = nil
		l.incomingID = nil
		if t != nil {
			t.event.Path = dest.Destination()
		}
		l.mu.Unlock()
		if t != nil {
			_ = l.finish(t, nil)
		}
	}
	return l.ack(ctx, protocol.MessageFTWriteAck, msg.TransactionID, true, "")
}

func (l *Lane) handleClose(ctx context.Context, msg protocol.Message) {
	if _, incoming, matched := l.detach(); matched && incoming != nil {
		incoming.Abort()
	}
	reason, _ := protocol.PayloadString(msg.Payload, 0)
	l.peerCancelled(reason)

	ack := protocol.NewMessage(protocol.MessageFTCloseAck, msg.TransactionID, map[uint64]any{})
	if err := l.write(ctx, ack); err != nil {
		log.Printf("filetransfer: acknowledge close: %v", err)
	}
}

func (l *Lane) detach() (transactionID []byte, incoming models.IncomingSink, matched bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.detachLocked()
}

func (l *Lane) detachLocked() (transactionID []byte, incoming models.IncomingSink, matched bool) {
	l.pending = nil
	matched = l.open
	if matched {
		transactionID, incoming = l.openID, l.incoming
		l.open, l.openID = false, nil
		l.incoming, l.incomingID = nil, nil
	}
	return transactionID, incoming, matched
}

func (l *Lane) abort(ctx context.Context, reason string) {
	transactionID, incoming, matched := l.detach()
	if incoming != nil {
		incoming.Abort()
	}
	l.endIncoming(models.FileTransferFailed, reason)
	if !matched {
		return
	}
	closeMsg := protocol.NewMessage(protocol.MessageFTClose, transactionID, map[uint64]any{0: reason})
	if err := l.write(ctx, closeMsg); err != nil {
		log.Printf("filetransfer: send close notice: %v", err)
	}
}

func (l *Lane) closeTransfer(ctx context.Context, reason string) error {
	l.mu.Lock()
	transactionID, incoming, matched := l.detachLocked()
	if matched {
		l.closing = true
	}
	l.mu.Unlock()
	if incoming != nil {
		incoming.Abort()
	}
	l.endIncoming(models.FileTransferCancelled, reason)
	if !matched {
		return nil
	}
	defer func() {
		l.mu.Lock()
		l.closing = false
		l.mu.Unlock()
	}()

	response, err := l.request(ctx, protocol.NewMessage(protocol.MessageFTClose, transactionID, map[uint64]any{0: reason}))
	if err != nil {
		return err
	}
	return checkAck(response, protocol.MessageFTCloseAck, transactionID, "file-transfer close")
}
