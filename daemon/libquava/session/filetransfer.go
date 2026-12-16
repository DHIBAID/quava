package session

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strings"
	"time"

	"libquava/crypto"
	filetransfer "libquava/file-transfer"
	"libquava/models"
	"libquava/protocol"
)

const ftSendWindow = 32

type FTOpenRequest struct{}

type FTPushRequest struct {
	Filename  string
	Size      int64
	MimeType  string
	Directory string
}

type FTIncomingFile interface {
	Write(chunk []byte) error
	Done() bool
	Finalize() error
	Abort()
}

func (s *Session) SetFTOpenHandler(handler func(context.Context, FTOpenRequest) error) {
	s.ftOpenHandler = handler
}

func (s *Session) SetFTPushHandler(handler func(context.Context, FTPushRequest) (FTIncomingFile, error)) {
	s.ftPushHandler = handler
}

func (s *Session) PushFile(ctx context.Context, path string) (err error) {
	if s == nil || s.conn == nil {
		return errors.New("session: closed")
	}

	outgoing, err := filetransfer.OpenOutgoing(path)
	if err != nil {
		s.ftFailedEarly(path, err)
		return err
	}
	defer func() { _ = outgoing.Close() }()

	transferID, err := crypto.GenerateTransactionID()
	if err != nil {
		s.ftFailedEarly(path, err)
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	transfer := &ftTransfer{
		id:     transferID,
		cancel: cancel,
		event: FTEvent{
			ID:        hex.EncodeToString(transferID),
			Direction: models.FileTransferSend,
			Name:      outgoing.Name,
			Size:      outgoing.Size,
			Path:      path,
			State:     models.FileTransferActive,
		},
	}

	s.ftMu.Lock()
	closed := s.ftClosed
	busy := s.ftBusyLocked()
	if !busy && !closed {
		s.ftOutgoing = true
		s.ftCurrent = transfer
	}
	s.ftMu.Unlock()
	if closed {
		err := errors.New("session: closed")
		s.ftFailedEarly(path, err)
		return err
	}
	if busy {
		return ErrFileTransferBusy
	}
	s.emitFT(transfer)
	peerMayHold := false
	defer func() {
		err = s.ftFinish(transfer, err)
		if err != nil && peerMayHold {
			s.resetPeerBracket(strings.TrimPrefix(err.Error(), "session: "))
		}
		s.ftMu.Lock()
		s.ftOutgoing = false
		s.ftMu.Unlock()
	}()

	if err := s.ensureFileTransferOpen(ctx); err != nil {
		return err
	}

	pushPayload := map[uint64]any{0: outgoing.Name, 1: uint64(outgoing.Size)}
	if outgoing.MimeType != "" {
		pushPayload[2] = outgoing.MimeType
	}

	peerMayHold = true
	response, err := s.ftRequest(ctx, protocol.NewMessage(protocol.MessageFTFilePush, transferID, pushPayload))
	if err != nil {
		return err
	}
	if response.Type != protocol.MessageFTFilePushAck || !hmac.Equal(response.TransactionID, transferID) {
		return errors.New("session: invalid file-push acknowledgement")
	}
	if accepted, _ := response.Payload[0].(bool); !accepted {
		peerMayHold = false
		return errors.New("session: " + ackReason(response, "peer declined the file push"))
	}

	acks := make(chan protocol.Message, ftSendWindow+1)
	key := hex.EncodeToString(transferID)
	s.pendingMutex.Lock()
	s.pending[key] = acks
	s.pendingMutex.Unlock()
	defer func() {
		s.pendingMutex.Lock()
		if s.pending[key] == acks {
			delete(s.pending, key)
		}
		s.pendingMutex.Unlock()
	}()

	var inFlight []int
	awaitOldest := func() error {
		timer := time.NewTimer(protocol.FTRequestTimeout)
		defer timer.Stop()
		select {
		case ack := <-acks:
			if ack.Type != protocol.MessageFTWriteAck {
				return errors.New("session: invalid file-write acknowledgement")
			}
			if success, _ := ack.Payload[0].(bool); !success {
				return errors.New("session: " + ackReason(ack, "peer rejected a file chunk"))
			}
			s.ftProgress(transfer, int64(inFlight[0]))
			inFlight = inFlight[1:]
			return nil
		case <-timer.C:
			return errors.New("session: the other device stopped acknowledging the file")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	drain := func() error {
		for len(inFlight) > 0 {
			if err := awaitOldest(); err != nil {
				return err
			}
		}
		return nil
	}

	buf := make([]byte, protocol.SSHDataChunkSize)
	var sent int64
	for {
		if s.ftIsPaused(transfer) {
			if err := drain(); err != nil {
				return err
			}
			if err := s.ftWaitResumed(ctx, transfer); err != nil {
				return err
			}
		}
		if len(inFlight) >= ftSendWindow {
			if err := awaitOldest(); err != nil {
				return err
			}
		}
		n, readErr := outgoing.Read(buf)
		if n > 0 {
			if sent+int64(n) > outgoing.Size {
				return errors.New("session: the file grew while it was being sent")
			}
			sent += int64(n)
			chunk := append([]byte(nil), buf[:n]...)
			if err := s.writeFTMessage(ctx, protocol.NewMessage(protocol.MessageFTWrite, transferID, map[uint64]any{0: chunk})); err != nil {
				return err
			}
			inFlight = append(inFlight, n)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if sent != outgoing.Size {
					return errors.New("session: the file shrank while it was being sent")
				}
				return drain()
			}
			return readErr
		}
	}
}

func (s *Session) ftBusyLocked() bool {
	return s.ftIncoming != nil || s.ftOutgoing || s.ftPending != nil || s.ftClosing
}

func (s *Session) ftFailedEarly(path string, err error) {
	if s.ftObserver == nil {
		return
	}
	id, idErr := crypto.GenerateTransactionID()
	if idErr != nil {
		return
	}
	s.ftObserver(FTEvent{
		ID:        hex.EncodeToString(id),
		Direction: models.FileTransferSend,
		Name:      filepath.Base(path),
		Path:      path,
		State:     models.FileTransferFailed,
		Err:       strings.TrimPrefix(err.Error(), "session: "),
	})
}

func (s *Session) resetPeerBracket(reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), protocol.FTRequestTimeout)
	defer cancel()
	go func() {
		select {
		case <-s.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := s.CloseFileTransfer(ctx, reason); err != nil {
		log.Printf("session: reset file-transfer bracket: %v", err)
	}
}

func (s *Session) CloseFileTransfer(ctx context.Context, reason string) error {
	s.ftMu.Lock()
	transactionID, incoming, matched := s.detachFileTransferLocked()
	if matched {
		s.ftClosing = true
	}
	s.ftMu.Unlock()
	if incoming != nil {
		incoming.Abort()
	}
	s.ftEndIncoming(models.FileTransferCancelled, reason)
	if !matched {
		return nil
	}
	defer func() {
		s.ftMu.Lock()
		s.ftClosing = false
		s.ftMu.Unlock()
	}()

	response, err := s.ftRequest(ctx, protocol.NewMessage(protocol.MessageFTClose, transactionID, map[uint64]any{0: reason}))
	if err != nil {
		return err
	}
	if response.Type != protocol.MessageFTCloseAck || !hmac.Equal(response.TransactionID, transactionID) {
		return errors.New("session: invalid file-transfer close acknowledgement")
	}
	return nil
}

func (s *Session) ensureFileTransferOpen(ctx context.Context) error {
	s.ftMu.Lock()
	open := s.ftOpen
	s.ftMu.Unlock()
	if open {
		return nil
	}

	transactionID, err := crypto.GenerateTransactionID()
	if err != nil {
		return err
	}

	response, err := s.ftRequest(ctx, protocol.NewMessage(protocol.MessageFTOpen, transactionID, map[uint64]any{}))
	if err != nil {
		return err
	}
	if response.Type != protocol.MessageFTOpenAck || !hmac.Equal(response.TransactionID, transactionID) {
		return errors.New("session: invalid file-transfer open acknowledgement")
	}
	if granted, _ := response.Payload[0].(bool); !granted {
		return errors.New("session: " + ackReason(response, "file transfer was declined"))
	}

	s.ftMu.Lock()
	closed := s.ftClosed
	if !closed {
		s.ftOpen = true
		s.ftTransactionID = append([]byte(nil), transactionID...)
	}
	s.ftMu.Unlock()
	if closed {
		return errors.New("session: closed")
	}
	return nil
}

func (s *Session) runFTWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return

		case job := <-s.ftQueue:
			switch job.msg.Type {
			case protocol.MessageFTOpen:
				if err := s.handleFTOpen(job.ctx, job.msg); err != nil {
					log.Printf("session: handle ft open failed: %v", err)
				}

			case protocol.MessageFTFilePush:
				if err := s.handleFTFilePush(job.ctx, job.msg); err != nil {
					log.Printf("session: handle ft file push failed: %v", err)
				}

			case protocol.MessageFTWrite:
				if err := s.handleFTWrite(job.ctx, job.msg); err != nil {
					log.Printf("session: handle ft write failed: %v", err)
				}

			case protocol.MessageFTClose:
				s.handleFTClose(job.ctx, job.msg)
			}
		}
	}
}

func (s *Session) overflowFileTransfer(ctx context.Context, msg protocol.Message) {
	if msg.Type == protocol.MessageFTOpen {
		go func() {
			if err := s.ackFTOpen(ctx, msg.TransactionID, false, "file transfer could not be started"); err != nil {
				log.Printf("session: deny ft open: %v", err)
			}
		}()
		return
	}

	log.Printf("session: ft queue full; aborting file transfer")
	go s.abortFileTransfer(context.WithoutCancel(ctx), "file transfer stalled")
}

func (s *Session) handleFTOpen(ctx context.Context, msg protocol.Message) error {
	s.ftMu.Lock()
	alreadyOpen := s.ftOpen
	s.ftMu.Unlock()
	if alreadyOpen {
		return s.ackFTOpen(ctx, msg.TransactionID, true, "")
	}

	if s.ftOpenHandler == nil {
		return s.ackFTOpen(ctx, msg.TransactionID, false, "file transfer is unavailable")
	}
	if err := s.ftOpenHandler(ctx, FTOpenRequest{}); err != nil {
		return s.ackFTOpen(ctx, msg.TransactionID, false, err.Error())
	}

	s.ftMu.Lock()
	closed := s.ftClosed
	if !closed {
		s.ftOpen = true
		s.ftTransactionID = append([]byte(nil), msg.TransactionID...)
	}
	s.ftMu.Unlock()
	if closed {
		return s.ackFTOpen(ctx, msg.TransactionID, false, "the session is closing")
	}

	return s.ackFTOpen(ctx, msg.TransactionID, true, "")
}

func (s *Session) ackFTOpen(ctx context.Context, transactionID []byte, granted bool, reason string) error {
	payload := map[uint64]any{0: granted}
	if !granted {
		payload[1] = reason
	}
	return s.writeFTMessage(ctx, protocol.NewMessage(protocol.MessageFTOpenAck, transactionID, payload))
}

func (s *Session) handleFTFilePush(ctx context.Context, msg protocol.Message) error {
	filename, err := protocol.PayloadString(msg.Payload, 0)
	if err != nil {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "invalid request")
	}
	size, err := protocol.PayloadUint(msg.Payload, 1)
	if err != nil {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "invalid request")
	}
	mimeType, _ := protocol.PayloadString(msg.Payload, 2)
	directory, _ := protocol.PayloadString(msg.Payload, protocol.FTFilePushDirectory)

	if len(msg.TransactionID) == 0 {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "invalid request")
	}
	if s.ftPushHandler == nil {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "file transfer is unavailable")
	}

	reservation := append([]byte(nil), msg.TransactionID...)
	s.ftMu.Lock()
	open := s.ftOpen && !s.ftClosed
	busy := s.ftBusyLocked()
	if open && !busy {
		s.ftPending = reservation
	}
	s.ftMu.Unlock()
	if !open {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "file transfer is not open")
	}
	if busy {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "a transfer is already in progress")
	}
	release := func() {
		s.ftMu.Lock()
		if hmac.Equal(s.ftPending, reservation) {
			s.ftPending = nil
		}
		s.ftMu.Unlock()
	}

	dest, err := s.ftPushHandler(ctx, FTPushRequest{Filename: filename, Size: int64(size), MimeType: mimeType, Directory: directory})
	if err != nil {
		release()
		return s.ackFTFilePush(ctx, msg.TransactionID, false, err.Error())
	}

	transfer := &ftTransfer{
		id: append([]byte(nil), msg.TransactionID...),
		event: FTEvent{
			ID:        hex.EncodeToString(msg.TransactionID),
			Direction: models.FileTransferReceive,
			Name:      filename,
			Size:      int64(size),
			State:     models.FileTransferActive,
		},
	}
	if named, ok := dest.(interface{ Destination() string }); ok {
		transfer.event.Path = named.Destination()
	}

	s.ftMu.Lock()
	owned := !s.ftClosed && hmac.Equal(s.ftPending, reservation)
	s.ftMu.Unlock()
	if !owned {
		dest.Abort()
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "file transfer was closed")
	}

	if dest.Done() {
		err := dest.Finalize()
		release()
		if err != nil {
			dest.Abort()
			return s.ackFTFilePush(ctx, msg.TransactionID, false, err.Error())
		}
		if named, ok := dest.(interface{ Destination() string }); ok {
			transfer.event.Path = named.Destination()
		}
		s.emitFT(transfer)
		_ = s.ftFinish(transfer, nil)
		return s.ackFTFilePush(ctx, msg.TransactionID, true, "")
	}

	s.ftMu.Lock()
	owned = !s.ftClosed && hmac.Equal(s.ftPending, reservation)
	if owned {
		s.ftPending = nil
		s.ftIncoming = dest
		s.ftIncomingID = reservation
		s.ftCurrent = transfer
		if hmac.Equal(s.ftEarlyPause, reservation) && s.ftEarlyPaused {
			transfer.event.Paused = true
			transfer.event.PausedBy = models.FileTransferPausedPeer
			transfer.resume = make(chan struct{})
		}
		s.ftEarlyPause = nil
	}
	s.ftMu.Unlock()
	if !owned {
		dest.Abort()
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "file transfer was closed")
	}
	s.emitFT(transfer)

	return s.ackFTFilePush(ctx, msg.TransactionID, true, "")
}

func (s *Session) ackFTFilePush(ctx context.Context, transactionID []byte, accepted bool, reason string) error {
	payload := map[uint64]any{0: accepted}
	if !accepted {
		payload[1] = reason
	}
	return s.writeFTMessage(ctx, protocol.NewMessage(protocol.MessageFTFilePushAck, transactionID, payload))
}

func (s *Session) handleFTWrite(ctx context.Context, msg protocol.Message) error {
	chunk, err := protocol.PayloadBytes(msg.Payload, 0)
	if err != nil {
		return s.ackFTWrite(ctx, msg.TransactionID, false, "invalid chunk")
	}

	s.ftMu.Lock()
	dest := s.ftIncoming
	matches := dest != nil && hmac.Equal(msg.TransactionID, s.ftIncomingID)
	s.ftMu.Unlock()
	if !matches {
		return s.ackFTWrite(ctx, msg.TransactionID, false, "no active transfer")
	}

	if err := dest.Write(chunk); err != nil {
		writeErr := s.ackFTWrite(ctx, msg.TransactionID, false, err.Error())
		s.ftEndIncoming(models.FileTransferFailed, err.Error())
		s.abortFileTransfer(ctx, "file-transfer write failed")
		return writeErr
	}
	transfer := s.currentFT(msg.TransactionID)
	if transfer != nil {
		s.ftProgress(transfer, int64(len(chunk)))
	}

	if dest.Done() {
		if err := dest.Finalize(); err != nil {
			finalizeErr := s.ackFTWrite(ctx, msg.TransactionID, false, err.Error())
			s.ftEndIncoming(models.FileTransferFailed, err.Error())
			s.abortFileTransfer(ctx, "file-transfer finalize failed")
			return finalizeErr
		}
		s.ftMu.Lock()
		s.ftIncoming = nil
		s.ftIncomingID = nil
		if named, ok := dest.(interface{ Destination() string }); ok && transfer != nil {
			transfer.event.Path = named.Destination()
		}
		s.ftMu.Unlock()
		if transfer != nil {
			_ = s.ftFinish(transfer, nil)
		}
	}

	return s.ackFTWrite(ctx, msg.TransactionID, true, "")
}

func (s *Session) ackFTWrite(ctx context.Context, transactionID []byte, success bool, reason string) error {
	payload := map[uint64]any{0: success}
	if !success {
		payload[1] = reason
	}
	return s.writeFTMessage(ctx, protocol.NewMessage(protocol.MessageFTWriteAck, transactionID, payload))
}

func (s *Session) handleFTClose(ctx context.Context, msg protocol.Message) {
	if _, incoming, matched := s.detachFileTransfer(); matched && incoming != nil {
		incoming.Abort()
	}
	reason, _ := protocol.PayloadString(msg.Payload, 0)
	s.ftPeerCancelled(reason)

	ack := protocol.NewMessage(protocol.MessageFTCloseAck, msg.TransactionID, map[uint64]any{})
	if err := s.writeFTMessage(ctx, ack); err != nil {
		log.Printf("session: acknowledge ft close: %v", err)
	}
}

func (s *Session) detachFileTransfer() (transactionID []byte, incoming FTIncomingFile, matched bool) {
	s.ftMu.Lock()
	defer s.ftMu.Unlock()
	return s.detachFileTransferLocked()
}

func (s *Session) detachFileTransferLocked() (transactionID []byte, incoming FTIncomingFile, matched bool) {
	s.ftPending = nil
	matched = s.ftOpen
	if matched {
		transactionID = s.ftTransactionID
		incoming = s.ftIncoming
		s.ftOpen = false
		s.ftTransactionID = nil
		s.ftIncoming = nil
		s.ftIncomingID = nil
	}
	return transactionID, incoming, matched
}

func (s *Session) abortFileTransfer(ctx context.Context, reason string) {
	transactionID, incoming, matched := s.detachFileTransfer()
	if incoming != nil {
		incoming.Abort()
	}
	s.ftEndIncoming(models.FileTransferFailed, reason)
	if !matched {
		return
	}

	closeMsg := protocol.NewMessage(protocol.MessageFTClose, transactionID, map[uint64]any{0: reason})
	if err := s.writeFTMessage(ctx, closeMsg); err != nil {
		log.Printf("session: send ft close notice: %v", err)
	}
}

func (s *Session) writeFTMessage(ctx context.Context, msg protocol.Message) error {
	writeCtx, cancel := context.WithTimeout(ctx, protocol.FTAckTimeout)
	defer cancel()

	s.pingMutex.Lock()
	defer s.pingMutex.Unlock()
	return s.conn.WriteMessage(writeCtx, msg)
}

func (s *Session) ftRequest(ctx context.Context, msg protocol.Message) (protocol.Message, error) {
	requestCtx, cancel := context.WithTimeout(ctx, protocol.FTRequestTimeout)
	defer cancel()
	return s.sendRequest(requestCtx, msg)
}

func ackReason(msg protocol.Message, fallback string) string {
	if reason, err := protocol.PayloadString(msg.Payload, 1); err == nil && reason != "" {
		return reason
	}
	return fallback
}

var ErrFileTransferBusy = errors.New("session: a file transfer is already in progress")

type FTEvent struct {
	ID        string
	Direction string
	Name      string
	Size      int64
	Bytes     int64
	State     string
	Paused    bool
	PausedBy  string
	Err       string
	Path      string
}

type ftTransfer struct {
	id     []byte
	event  FTEvent
	resume chan struct{}
	cancel context.CancelFunc

	cancelled string
	failed    string
	pauseGen  uint64
}

func (s *Session) SetFTObserver(observer func(FTEvent)) {
	s.ftObserver = observer
}

func (s *Session) emitFT(transfer *ftTransfer) {
	s.ftMu.Lock()
	event := transfer.event
	s.ftMu.Unlock()
	if s.ftObserver != nil {
		s.ftObserver(event)
	}
}

func (s *Session) currentFT(id []byte) *ftTransfer {
	s.ftMu.Lock()
	defer s.ftMu.Unlock()
	if s.ftCurrent != nil && hmac.Equal(s.ftCurrent.id, id) {
		return s.ftCurrent
	}
	return nil
}

func (s *Session) currentFTByHex(id string) *ftTransfer {
	raw, err := hex.DecodeString(strings.TrimSpace(id))
	if err != nil {
		return nil
	}
	return s.currentFT(raw)
}

func (s *Session) ftProgress(transfer *ftTransfer, n int64) {
	s.ftMu.Lock()
	transfer.event.Bytes += n
	s.ftMu.Unlock()
	s.emitFT(transfer)
}

func (s *Session) ftFinish(transfer *ftTransfer, err error) error {
	s.ftMu.Lock()
	if transfer.event.State != models.FileTransferActive {
		s.ftMu.Unlock()
		return err
	}
	switch {
	case transfer.cancelled != "":
		transfer.event.State = models.FileTransferCancelled
		transfer.event.Err = transfer.cancelled
		err = errors.New("session: " + transfer.cancelled)
	case transfer.failed != "":
		transfer.event.State = models.FileTransferFailed
		transfer.event.Err = transfer.failed
		err = errors.New("session: " + transfer.failed)
	case err != nil:
		transfer.event.State = models.FileTransferFailed
		transfer.event.Err = strings.TrimPrefix(err.Error(), "session: ")
	default:
		transfer.event.State = models.FileTransferDone
	}
	transfer.event.Paused = false
	transfer.event.PausedBy = ""
	if transfer.resume != nil {
		close(transfer.resume)
		transfer.resume = nil
	}
	if s.ftCurrent == transfer {
		s.ftCurrent = nil
	}
	s.ftMu.Unlock()
	s.emitFT(transfer)
	return err
}

func (s *Session) ftEndIncoming(state, reason string) {
	s.ftMu.Lock()
	transfer := s.ftCurrent
	if transfer == nil || transfer.event.Direction != models.FileTransferReceive {
		s.ftMu.Unlock()
		return
	}
	if state == models.FileTransferCancelled && transfer.cancelled == "" {
		transfer.cancelled = reason
	}
	s.ftMu.Unlock()
	var err error
	if state == models.FileTransferFailed {
		err = errors.New(reason)
	}
	_ = s.ftFinish(transfer, err)
}

func (s *Session) ftPeerCancelled(reason string) {
	cancelled := reason == "" || reason == "cancelled"
	if cancelled {
		reason = "cancelled on the other device"
	} else {
		reason = "the other device stopped: " + reason
	}
	s.ftMu.Lock()
	transfer := s.ftCurrent
	if transfer != nil && transfer.cancelled == "" && transfer.failed == "" {
		if cancelled {
			transfer.cancelled = reason
		} else {
			transfer.failed = reason
		}
	}
	s.ftMu.Unlock()
	if transfer == nil {
		return
	}
	if transfer.cancel != nil {
		transfer.cancel()
		return
	}
	if cancelled {
		s.ftEndIncoming(models.FileTransferCancelled, reason)
	} else {
		s.ftEndIncoming(models.FileTransferFailed, reason)
	}
}

func (s *Session) ftIsPaused(transfer *ftTransfer) bool {
	s.ftMu.Lock()
	defer s.ftMu.Unlock()
	return transfer.resume != nil
}

func (s *Session) ftWaitResumed(ctx context.Context, transfer *ftTransfer) error {
	for {
		s.ftMu.Lock()
		resume := transfer.resume
		s.ftMu.Unlock()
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

func (s *Session) setFTPaused(transfer *ftTransfer, paused bool, by string) bool {
	s.ftMu.Lock()
	defer s.ftMu.Unlock()
	if transfer.event.State != models.FileTransferActive || transfer.event.Paused == paused {
		return false
	}
	transfer.event.Paused = paused
	transfer.pauseGen++
	if paused {
		transfer.event.PausedBy = by
		transfer.resume = make(chan struct{})
	} else {
		transfer.event.PausedBy = ""
		if transfer.resume != nil {
			close(transfer.resume)
			transfer.resume = nil
		}
	}
	return true
}

func (s *Session) PauseFileTransfer(ctx context.Context, id string, paused bool) error {
	transfer := s.currentFTByHex(id)
	if transfer == nil {
		return errors.New("session: no such transfer in progress")
	}
	s.ftControlMu.Lock()
	defer s.ftControlMu.Unlock()

	s.ftMu.Lock()
	previousBy := transfer.event.PausedBy
	gen := transfer.pauseGen + 1
	s.ftMu.Unlock()
	if !s.setFTPaused(transfer, paused, models.FileTransferPausedLocal) {
		return nil
	}
	s.emitFT(transfer)
	if err := s.writeFTMessage(ctx, protocol.NewMessage(protocol.MessageFTPause, transfer.id, map[uint64]any{0: paused})); err != nil {
		s.ftMu.Lock()
		unchanged := transfer.pauseGen == gen
		s.ftMu.Unlock()
		if unchanged && s.setFTPaused(transfer, !paused, previousBy) {
			s.emitFT(transfer)
		}
		return err
	}
	return nil
}

func (s *Session) CancelFileTransfer(ctx context.Context, id string) error {
	transfer := s.currentFTByHex(id)
	if transfer == nil {
		return errors.New("session: no such transfer in progress")
	}
	s.ftMu.Lock()
	if transfer.cancelled == "" {
		transfer.cancelled = "cancelled"
	}
	s.ftMu.Unlock()
	if transfer.cancel != nil {
		transfer.cancel()
	}
	return s.CloseFileTransfer(ctx, "cancelled")
}

func (s *Session) handleFTPause(msg protocol.Message) {
	paused, ok := msg.Payload[0].(bool)
	if !ok {
		return
	}
	transfer := s.currentFT(msg.TransactionID)
	if transfer == nil {
		s.ftMu.Lock()
		s.ftEarlyPause = append([]byte(nil), msg.TransactionID...)
		s.ftEarlyPaused = paused
		s.ftMu.Unlock()
		return
	}
	if s.setFTPaused(transfer, paused, models.FileTransferPausedPeer) {
		s.emitFT(transfer)
	}
}

const browseRequestTimeout = 15 * time.Second

func (s *Session) BrowseRoots(ctx context.Context) ([]models.BrowseEntry, error) {
	ack, err := s.browseOp(ctx, models.BrowseOpRoots, nil)
	if err != nil {
		return nil, err
	}
	return browseEntries(ack.Payload[protocol.BrowseAckResult]), nil
}

func (s *Session) BrowseList(ctx context.Context, path string) ([]models.BrowseEntry, error) {
	ack, err := s.browseOp(ctx, models.BrowseOpList, map[uint64]any{protocol.BrowseKeyPath: path})
	if err != nil {
		return nil, err
	}
	return browseEntries(ack.Payload[protocol.BrowseAckResult]), nil
}

func (s *Session) BrowseStat(ctx context.Context, path string) (models.BrowseEntry, error) {
	ack, err := s.browseOp(ctx, models.BrowseOpStat, map[uint64]any{protocol.BrowseKeyPath: path})
	if err != nil {
		return models.BrowseEntry{}, err
	}
	entry, ok := browseEntry(ack.Payload[protocol.BrowseAckResult])
	if !ok {
		return models.BrowseEntry{}, errors.New("browse: invalid stat reply")
	}
	return entry, nil
}

func (s *Session) BrowseOpen(ctx context.Context, path, mode string) (uint64, error) {
	return s.browseHandle(ctx, models.BrowseOpOpen, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeyMode: mode})
}

func (s *Session) BrowseCreate(ctx context.Context, path string) (uint64, error) {
	return s.browseHandle(ctx, models.BrowseOpCreate, map[uint64]any{protocol.BrowseKeyPath: path})
}

func (s *Session) browseHandle(ctx context.Context, op string, fields map[uint64]any) (uint64, error) {
	ack, err := s.browseOp(ctx, op, fields)
	if err != nil {
		return 0, err
	}
	handle, err := protocol.PayloadUint(ack.Payload, protocol.BrowseAckResult)
	if err != nil {
		return 0, errors.New("browse: invalid handle in reply")
	}
	return handle, nil
}

func (s *Session) BrowseRead(ctx context.Context, handle uint64, offset int64, length int) ([]byte, error) {
	if length > protocol.BrowseChunkSize {
		length = protocol.BrowseChunkSize
	}
	ack, err := s.browseRequest(ctx, protocol.MessageFTRead, protocol.MessageFTReadAck, map[uint64]any{
		protocol.BrowseKeyHandle: handle,
		protocol.BrowseKeyOffset: uint64(offset),
		protocol.BrowseKeyLength: uint64(length),
	})
	if err != nil {
		return nil, err
	}
	data, ok := ack.Payload[protocol.BrowseAckData].([]byte)
	if !ok || len(data) > length {
		return nil, errors.New("browse: invalid read reply")
	}
	return data, nil
}

func (s *Session) BrowseWrite(ctx context.Context, handle uint64, offset int64, data []byte) (int, error) {
	ack, err := s.browseOp(ctx, models.BrowseOpWrite, map[uint64]any{
		protocol.BrowseKeyHandle: handle,
		protocol.BrowseKeyOffset: uint64(offset),
		protocol.BrowseKeyData:   data,
	})
	if err != nil {
		return 0, err
	}
	written, err := protocol.PayloadUint(ack.Payload, protocol.BrowseAckResult)
	if err != nil || written > uint64(len(data)) {
		return 0, errors.New("browse: invalid write reply")
	}
	return int(written), nil
}

func (s *Session) BrowseClose(ctx context.Context, handle uint64) error {
	_, err := s.browseOp(ctx, models.BrowseOpClose, map[uint64]any{protocol.BrowseKeyHandle: handle})
	return err
}

func (s *Session) BrowseMkdir(ctx context.Context, path string) error {
	_, err := s.browseOp(ctx, models.BrowseOpMkdir, map[uint64]any{protocol.BrowseKeyPath: path})
	return err
}

func (s *Session) BrowseDelete(ctx context.Context, path string) error {
	_, err := s.browseOp(ctx, models.BrowseOpDelete, map[uint64]any{protocol.BrowseKeyPath: path})
	return err
}

func (s *Session) BrowseRename(ctx context.Context, path, target string) error {
	_, err := s.browseOp(ctx, models.BrowseOpRename, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeyTarget: target})
	return err
}

func (s *Session) BrowseTruncate(ctx context.Context, path string, size int64) error {
	_, err := s.browseOp(ctx, models.BrowseOpTruncate, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeySize: uint64(size)})
	return err
}

func (s *Session) browseOp(ctx context.Context, op string, fields map[uint64]any) (protocol.Message, error) {
	payload := map[uint64]any{protocol.BrowseKeyOp: op}
	for key, value := range fields {
		payload[key] = value
	}
	return s.browseRequest(ctx, protocol.MessageFTFileOp, protocol.MessageFTFileOpAck, payload)
}

func (s *Session) browseRequest(ctx context.Context, msgType, ackType uint64, payload map[uint64]any) (protocol.Message, error) {
	if s == nil || s.conn == nil {
		return protocol.Message{}, errors.New("session: closed")
	}
	transactionID, err := crypto.GenerateTransactionID()
	if err != nil {
		return protocol.Message{}, err
	}

	requestCtx, cancel := context.WithTimeout(ctx, browseRequestTimeout)
	defer cancel()
	ack, err := s.sendRequest(requestCtx, protocol.NewMessage(msgType, transactionID, payload))
	if err != nil {
		return protocol.Message{}, err
	}
	if ack.Type != ackType || !hmac.Equal(ack.TransactionID, transactionID) {
		return protocol.Message{}, fmt.Errorf("browse: unexpected reply type %#x", ack.Type)
	}
	if ok, _ := ack.Payload[protocol.BrowseAckOK].(bool); !ok {
		code, _ := protocol.PayloadString(ack.Payload, protocol.BrowseAckCode)
		reason, _ := protocol.PayloadString(ack.Payload, protocol.BrowseAckReason)
		if code == "" {
			code = models.BrowseErrIO
		}
		return protocol.Message{}, &models.BrowseError{Code: code, Reason: reason}
	}
	return ack, nil
}

func browseEntries(value any) []models.BrowseEntry {
	list, _ := value.([]any)
	entries := make([]models.BrowseEntry, 0, len(list))
	for _, item := range list {
		if entry, ok := browseEntry(item); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

func browseEntry(value any) (models.BrowseEntry, bool) {
	fields := map[uint64]any{}
	switch raw := value.(type) {
	case map[uint64]any:
		fields = raw
	case map[any]any:
		for key, field := range raw {
			switch k := key.(type) {
			case uint64:
				fields[k] = field
			case int64:
				fields[uint64(k)] = field
			}
		}
	default:
		return models.BrowseEntry{}, false
	}

	name, _ := fields[protocol.BrowseEntryName].(string)
	if name == "" {
		return models.BrowseEntry{}, false
	}
	entry := models.BrowseEntry{Name: name}
	entry.Dir, _ = fields[protocol.BrowseEntryDir].(bool)
	entry.Writable, _ = fields[protocol.BrowseEntryWritable].(bool)
	entry.Size = int64(payloadInt(fields, protocol.BrowseEntrySize, 0))
	if ms := payloadInt(fields, protocol.BrowseEntryModified, 0); ms > 0 {
		entry.Modified = time.UnixMilli(int64(ms))
	}
	return entry, true
}

const browseServeLimit = 8

type BrowseRequest struct {
	Op        string
	Path      string
	Target    string
	Recursive bool
}

type BrowseReply struct {
	Err     *models.BrowseError
	Entries []models.BrowseEntry
	Entry   *models.BrowseEntry
}

func (s *Session) SetBrowseHandler(handler func(context.Context, BrowseRequest) BrowseReply) {
	s.browseHandler = handler
}

func (s *Session) serveBrowse(ctx context.Context, msg protocol.Message) {
	s.browseSemInit.Do(func() { s.browseSem = make(chan struct{}, browseServeLimit) })
	select {
	case s.browseSem <- struct{}{}:
	default:
		s.replyBrowse(ctx, msg, BrowseReply{Err: &models.BrowseError{Code: models.BrowseErrBusy, Reason: "the computer is busy; try again"}})
		return
	}
	go func() {
		defer func() { <-s.browseSem }()
		request := BrowseRequest{}
		request.Op, _ = protocol.PayloadString(msg.Payload, protocol.BrowseKeyOp)
		request.Path, _ = protocol.PayloadString(msg.Payload, protocol.BrowseKeyPath)
		request.Target, _ = protocol.PayloadString(msg.Payload, protocol.BrowseKeyTarget)
		request.Recursive, _ = msg.Payload[protocol.BrowseKeyRecursive].(bool)

		reply := BrowseReply{Err: &models.BrowseError{Code: models.BrowseErrDenied, Reason: "this computer does not offer browsing"}}
		if s.browseHandler != nil {
			reply = s.browseHandler(ctx, request)
		}
		s.replyBrowse(ctx, msg, reply)
	}()
}

func (s *Session) replyBrowse(ctx context.Context, msg protocol.Message, reply BrowseReply) {
	payload := map[uint64]any{protocol.BrowseAckOK: reply.Err == nil}
	switch {
	case reply.Err != nil:
		payload[protocol.BrowseAckCode] = reply.Err.Code
		payload[protocol.BrowseAckReason] = reply.Err.Reason
	case reply.Entries != nil:
		list := make([]any, 0, len(reply.Entries))
		for _, entry := range reply.Entries {
			list = append(list, encodeBrowseEntry(entry))
		}
		payload[protocol.BrowseAckResult] = list
	case reply.Entry != nil:
		payload[protocol.BrowseAckResult] = encodeBrowseEntry(*reply.Entry)
	}
	ack := protocol.NewMessage(protocol.MessageFTFileOpAck, msg.TransactionID, payload)
	if reply.Err == nil {
		if encoded, err := protocol.EncodeMessage(ack); err == nil && len(encoded) > int(protocol.DefaultMaxFrameSize) {
			ack = protocol.NewMessage(protocol.MessageFTFileOpAck, msg.TransactionID, map[uint64]any{
				protocol.BrowseAckOK:     false,
				protocol.BrowseAckCode:   models.BrowseErrIO,
				protocol.BrowseAckReason: "this folder has too many items to list",
			})
		}
	}
	if err := s.writeFTMessage(ctx, ack); err != nil {
		log.Printf("session: answer browse request: %v", err)
	}
}

func encodeBrowseEntry(entry models.BrowseEntry) map[uint64]any {
	fields := map[uint64]any{
		protocol.BrowseEntryName:     entry.Name,
		protocol.BrowseEntryDir:      entry.Dir,
		protocol.BrowseEntrySize:     uint64(max(entry.Size, 0)),
		protocol.BrowseEntryWritable: entry.Writable,
		protocol.BrowseEntryMode:     uint64(entry.Mode),
	}
	if !entry.Modified.IsZero() {
		fields[protocol.BrowseEntryModified] = uint64(entry.Modified.UnixMilli())
	}
	return fields
}
