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

// ftSendWindow is how many chunks (32 KiB each, so 1 MiB) a push from this
// side keeps unacknowledged. The receiver's queue must hold a whole window:
// the daemon's holds 256 file-transfer messages, the Android app's has no limit.
const ftSendWindow = 32

// FTOpenRequest carries what the peer declared when asking to open the
// file-transfer subsystem. It is empty today - granting or denying an open
// is purely a local capability check - but exists as its own type so
// SetFTOpenHandler's signature need not change if an open ever carries
// fields. (Browsing does not use FTOpen; see the Browsing section below.)
type FTOpenRequest struct{}

// FTPushRequest carries what the peer declared about one incoming file push.
type FTPushRequest struct {
	Filename string
	Size     int64
	MimeType string
	// Directory is where the phone asked for the file to go (an upload from
	// its explorer); empty for an ordinary push. See protocol.FTFilePushDirectory.
	Directory string
}

// FTIncomingFile is the destination side of an accepted push. It is
// satisfied by *filetransfer.IncomingFile; declaring it as an interface
// here keeps this package from needing to know how destinations are
// resolved or stored on disk.
type FTIncomingFile interface {
	Write(chunk []byte) error
	Done() bool
	Finalize() error
	Abort()
}

// SetFTOpenHandler installs the host-side callback that grants or denies a
// peer's request to open the file-transfer subsystem for this session.
// Install it before the session dispatcher starts.
func (s *Session) SetFTOpenHandler(handler func(context.Context, FTOpenRequest) error) {
	s.ftOpenHandler = handler
}

// SetFTPushHandler installs the host-side callback that decides whether to
// accept an incoming file push and, on acceptance, opens its destination.
// A non-nil error denies the push with its message as the reason reported
// to the peer. Install it before the session dispatcher starts.
func (s *Session) SetFTPushHandler(handler func(context.Context, FTPushRequest) (FTIncomingFile, error)) {
	s.ftPushHandler = handler
}

// PushFile sends a local file to the peer, opening the file-transfer
// subsystem first if it is not already open. It blocks until every chunk is
// acknowledged - keeping up to ftSendWindow chunks in flight (see
// docs/protocol.md's "File transfer" section) - or the push is
// rejected, cancelled, or fails partway. While the transfer is paused, from
// either side, it waits between chunks. The subsystem is left open
// afterwards so further pushes, in either direction, don't each pay for
// their own FTOpen/FTOpenAck round trip.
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
	// peerMayHold is set once the peer may have accepted the push: from then
	// on a failure here can leave it holding a partial file, so the bracket
	// is reset before another push may claim it.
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
		peerMayHold = false // an explicit refusal: the peer holds nothing
		return errors.New("session: " + ackReason(response, "peer declined the file push"))
	}

	// Up to ftSendWindow chunks travel unacknowledged. Every FTWrite of one
	// file shares this transfer ID, so their acks are matched by order, not
	// ID: the receiver handles a file's chunks in order and acks each one.
	// One long-lived channel collects them (deliverResponse never removes a
	// pending entry); it holds a whole window, so delivery never drops one.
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

	var inFlight []int // sizes of the chunks sent but not yet acknowledged, oldest first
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
			// Let what is in flight land, so progress shows where it stopped.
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
					// The receiver still waits for the rest; the deferred
					// bracket reset tells it to give up the partial file.
					return errors.New("session: the file shrank while it was being sent")
				}
				return drain()
			}
			return readErr
		}
	}
}

// ftBusyLocked reports whether the single transfer slot is taken: by a push
// either way, by an incoming push still opening its destination, or by a
// bracket still being closed. Call with ftMu held.
func (s *Session) ftBusyLocked() bool {
	return s.ftIncoming != nil || s.ftOutgoing || s.ftPending != nil || s.ftClosing
}

// ftFailedEarly reports a push that failed before it was tracked (its file
// could not be opened, say), so it still shows up as a failed transfer.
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

// resetPeerBracket closes the file-transfer bracket after a push failed
// once the peer may have accepted it, so the peer drops its partial file
// instead of refusing the next push as busy. It runs on its own bounded
// context - the push's own is usually what was cancelled - and gives up
// early if the session closes.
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

// CloseFileTransfer ends the file-transfer subsystem for this session,
// aborting any transfer in progress, and blocks for the peer's FTCloseAck -
// so the caller knows it is safe to open a new bracket afterwards rather
// than racing a still-cleaning-up peer. It is a no-op if nothing is open.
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

// ensureFileTransferOpen opens the file-transfer subsystem if it is not
// already open, mirroring the lazy-open-on-first-use pattern SSH tunnels
// use elsewhere in this package.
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

// overflowFileTransfer runs when the FT queue is full, meaning the worker is
// stuck somewhere downstream (a slow disk, a push handler that never
// returns). As with overflowSSHTunnel, the session's only frame reader must
// not block here, so an Open that cannot be queued is denied outright, and
// anything else aborts the whole subsystem - a lost FTWrite chunk can't be
// recovered anyway (there is no resume).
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
		// Idempotent: a peer racing its own open against ours should not
		// have to tear anything down to recover.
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
	mimeType, _ := protocol.PayloadString(msg.Payload, 2)                             // optional
	directory, _ := protocol.PayloadString(msg.Payload, protocol.FTFilePushDirectory) // optional

	if len(msg.TransactionID) == 0 {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "invalid request")
	}
	if s.ftPushHandler == nil {
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "file transfer is unavailable")
	}

	// Reserve the slot before opening the destination, so a desktop send
	// starting meanwhile sees it taken instead of both claiming it.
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

	// The reservation is gone if the bracket was closed or the session
	// ended while the destination was being opened: discard it.
	s.ftMu.Lock()
	owned := !s.ftClosed && hmac.Equal(s.ftPending, reservation)
	s.ftMu.Unlock()
	if !owned {
		dest.Abort()
		return s.ackFTFilePush(ctx, msg.TransactionID, false, "file transfer was closed")
	}

	// An empty file is complete the moment it is accepted: no FTWrite will
	// ever arrive to finalize it, so do that here instead of leaving a .part
	// file behind and the subsystem marked busy for the rest of the session.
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
		// A pause that overtook this push on the reader applies now.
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
		// Still answered, so the sender's ack count stays in step.
		return s.ackFTWrite(ctx, msg.TransactionID, false, "invalid chunk")
	}

	s.ftMu.Lock()
	dest := s.ftIncoming
	matches := dest != nil && hmac.Equal(msg.TransactionID, s.ftIncomingID)
	s.ftMu.Unlock()
	if !matches {
		// Stray chunk from a transfer that is already gone. Unlike SSHData,
		// FTWrite always gets an ack, so the sender learns immediately
		// instead of stalling on a chunk that will never be written.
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
			// Publishing may have picked another free name.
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

// handleFTClose is the peer-initiated teardown path. Unlike SSHClose, FTClose
// always gets an FTCloseAck in reply - regardless of whether this session's
// own bracket matched - so a peer that sent it is never left waiting.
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

// detachFileTransfer clears this session's file-transfer state and returns
// what was cleared, so the caller finishes tearing it down (aborting any
// in-flight write, notifying the peer) without racing another teardown that
// got here first - the same pattern detachSSHTunnel uses.
func (s *Session) detachFileTransfer() (transactionID []byte, incoming FTIncomingFile, matched bool) {
	s.ftMu.Lock()
	defer s.ftMu.Unlock()
	return s.detachFileTransferLocked()
}

// detachFileTransferLocked is detachFileTransfer with ftMu already held. It
// also drops the reservation of an incoming push still opening its
// destination, so that push discards it rather than installing it.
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

// abortFileTransfer is the daemon-initiated teardown path: it fires when a
// local error breaks a transfer partway (a write failure, a finalize
// failure, or the overflow path above). Any such break invalidates the
// whole bracket - there is no resume - so the peer is told with FTClose
// rather than just the one message's ack.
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

// writeFTMessage writes one file-transfer protocol message under the same
// lock and deadline discipline as every other write in this package: bound
// by protocol.FTAckTimeout, and serialised against heartbeats via pingMutex so a
// peer that stops reading cannot park the connection's write side forever.
func (s *Session) writeFTMessage(ctx context.Context, msg protocol.Message) error {
	writeCtx, cancel := context.WithTimeout(ctx, protocol.FTAckTimeout)
	defer cancel()

	s.pingMutex.Lock()
	defer s.pingMutex.Unlock()
	return s.conn.WriteMessage(writeCtx, msg)
}

// ftRequest is sendRequest bounded by protocol.FTRequestTimeout.
func (s *Session) ftRequest(ctx context.Context, msg protocol.Message) (protocol.Message, error) {
	requestCtx, cancel := context.WithTimeout(ctx, protocol.FTRequestTimeout)
	defer cancel()
	return s.sendRequest(requestCtx, msg)
}

// ackReason reads the optional reason string (field 1) a denial/rejection
// carries, falling back to a generic message when the peer didn't send one.
func ackReason(msg protocol.Message, fallback string) string {
	if reason, err := protocol.PayloadString(msg.Payload, 1); err == nil && reason != "" {
		return reason
	}
	return fallback
}

// ---- Transfer records, pause and cancel ----------------------------------

// ErrFileTransferBusy is PushFile's answer while another transfer, in
// either direction, is still running on this session.
var ErrFileTransferBusy = errors.New("session: a file transfer is already in progress")

// FTEvent is a snapshot of the transfer in flight, reported to the observer
// whenever it starts, moves, pauses or resumes, and ends. State and the
// paused fields use the models.FileTransfer* constants.
type FTEvent struct {
	ID        string // hex transaction ID of the FTFilePush
	Direction string
	Name      string
	Size      int64
	Bytes     int64
	State     string
	Paused    bool
	PausedBy  string
	Err       string
	Path      string // the local file: sent, or where a received one is saved
}

type ftTransfer struct {
	id     []byte
	event  FTEvent
	resume chan struct{}      // non-nil while paused; closed on resume
	cancel context.CancelFunc // outgoing only: stops PushFile
	// cancelled is set when the transfer was stopped on purpose, by either
	// side, rather than broken; it is the reason shown.
	cancelled string
	// failed is set when the peer ended the transfer because its side broke.
	failed string
	// pauseGen counts pause state changes, so a rolled-back local control
	// can tell whether the peer changed the state meanwhile.
	pauseGen uint64
}

// SetFTObserver installs the callback told about every transfer's progress.
// It runs on the session's own goroutines, so it must return quickly.
// Install it before the session dispatcher starts.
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

// ftFinish records how a transfer ended, reports it, and returns the error
// the caller should see: a cancellation replaces the context error it caused.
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

// ftEndIncoming ends the record of an incoming transfer that was torn down
// (an outgoing one is ended by PushFile itself, which sees the failure).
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

// ftPeerCancelled handles the peer ending the subsystem with FTClose: the
// transfer in flight, either way, was cancelled over there.
func (s *Session) ftPeerCancelled(reason string) {
	// "cancelled" (or nothing) is someone cancelling over there; any other
	// reason is that side breaking, which is a failure, not a cancel.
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

// ftWaitResumed blocks while the transfer is paused.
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

// setFTPaused flips the pause state, reporting whether it changed.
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

// PauseFileTransfer pauses or resumes the transfer with the given hex ID, on
// this side and on the peer's. Whichever side is sending stops between
// chunks; either side can resume.
func (s *Session) PauseFileTransfer(ctx context.Context, id string, paused bool) error {
	transfer := s.currentFTByHex(id)
	if transfer == nil {
		return errors.New("session: no such transfer in progress")
	}
	s.ftControlMu.Lock()
	defer s.ftControlMu.Unlock()

	s.ftMu.Lock()
	previousBy := transfer.event.PausedBy
	gen := transfer.pauseGen + 1 // what this change makes it
	s.ftMu.Unlock()
	if !s.setFTPaused(transfer, paused, models.FileTransferPausedLocal) {
		return nil
	}
	s.emitFT(transfer)
	if err := s.writeFTMessage(ctx, protocol.NewMessage(protocol.MessageFTPause, transfer.id, map[uint64]any{0: paused})); err != nil {
		// The peer never heard it: put the state back, so it still matches
		// the peer's and a retry sends again instead of seeing no change.
		// A pause or resume from the peer meanwhile already set the state
		// both sides agree on, so that is left alone.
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

// CancelFileTransfer stops the transfer with the given hex ID. There is no
// resume, so this ends the whole subsystem (FTClose); the peer discards
// what it had, and the next push reopens it.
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

// handleFTPause runs on the frame reader (see dispatchIncoming): it only
// flips state, never writes.
func (s *Session) handleFTPause(msg protocol.Message) {
	paused, ok := msg.Payload[0].(bool)
	if !ok {
		return
	}
	transfer := s.currentFT(msg.TransactionID)
	if transfer == nil {
		// It can overtake the FTFilePush it belongs to, still queued for
		// the worker: keep it for when that push is installed.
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

// ---- Browsing ------------------------------------------------------------

// browseRequestTimeout bounds one browse request. A file manager blocks on
// each one, so a phone that stops answering must surface as an I/O error
// quickly rather than freeze the window that asked.
const browseRequestTimeout = 15 * time.Second

// The browse lane (see protocol.MessageFTFileOp): this host asks, the phone
// answers. Each method is one request with its own transaction ID, so any
// number may run at once; they share nothing with push transfers.

// BrowseRoots lists the folders the phone shares.
func (s *Session) BrowseRoots(ctx context.Context) ([]models.BrowseEntry, error) {
	ack, err := s.browseOp(ctx, models.BrowseOpRoots, nil)
	if err != nil {
		return nil, err
	}
	return browseEntries(ack.Payload[protocol.BrowseAckResult]), nil
}

// BrowseList lists one folder.
func (s *Session) BrowseList(ctx context.Context, path string) ([]models.BrowseEntry, error) {
	ack, err := s.browseOp(ctx, models.BrowseOpList, map[uint64]any{protocol.BrowseKeyPath: path})
	if err != nil {
		return nil, err
	}
	return browseEntries(ack.Payload[protocol.BrowseAckResult]), nil
}

// BrowseStat describes one file or folder.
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

// BrowseOpen opens a file and returns the phone's handle for it. mode is
// "r", "rw" or "rwt" (truncating).
func (s *Session) BrowseOpen(ctx context.Context, path, mode string) (uint64, error) {
	return s.browseHandle(ctx, models.BrowseOpOpen, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeyMode: mode})
}

// BrowseCreate creates an empty file and returns a read-write handle to it.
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

// BrowseRead reads up to length bytes (at most protocol.BrowseChunkSize)
// at offset. Fewer bytes than asked for means the end of the file.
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
	// An empty byte string is the end of the file; no bytes at all, or more
	// than were asked for, is a broken reply, not a short read.
	data, ok := ack.Payload[protocol.BrowseAckData].([]byte)
	if !ok || len(data) > length {
		return nil, errors.New("browse: invalid read reply")
	}
	return data, nil
}

// BrowseWrite writes data (at most protocol.BrowseChunkSize) at offset.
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

// BrowseClose releases a handle.
func (s *Session) BrowseClose(ctx context.Context, handle uint64) error {
	_, err := s.browseOp(ctx, models.BrowseOpClose, map[uint64]any{protocol.BrowseKeyHandle: handle})
	return err
}

// BrowseMkdir creates a folder.
func (s *Session) BrowseMkdir(ctx context.Context, path string) error {
	_, err := s.browseOp(ctx, models.BrowseOpMkdir, map[uint64]any{protocol.BrowseKeyPath: path})
	return err
}

// BrowseDelete deletes a file or an empty folder.
func (s *Session) BrowseDelete(ctx context.Context, path string) error {
	_, err := s.browseOp(ctx, models.BrowseOpDelete, map[uint64]any{protocol.BrowseKeyPath: path})
	return err
}

// BrowseRename moves a file or folder, replacing whatever is at target.
func (s *Session) BrowseRename(ctx context.Context, path, target string) error {
	_, err := s.browseOp(ctx, models.BrowseOpRename, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeyTarget: target})
	return err
}

// BrowseTruncate sets a file's size.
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

// browseRequest sends one request and returns its ack, turning a refusal
// into a *models.BrowseError.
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

// ---- Being browsed ----------------------------------------------------------
//
// The other direction of the browse lane: the phone's file explorer browsing
// this computer. Requests arrive as FTFileOp and are answered by the handler
// the daemon installs, which decides whether this phone may browse at all.

// browseServeLimit bounds how many of the phone's requests run at once; a
// phone asking for more is told it is busy rather than queued without end.
const browseServeLimit = 8

// BrowseRequest is one request from the phone to browse this computer.
type BrowseRequest struct {
	Op        string
	Path      string
	Target    string // rename
	Recursive bool   // delete
}

// BrowseReply answers a BrowseRequest. Err refuses it; otherwise Entries
// (roots, list) or Entry (stat) carry the result, if the operation has one.
type BrowseReply struct {
	Err     *models.BrowseError
	Entries []models.BrowseEntry
	Entry   *models.BrowseEntry
}

// SetBrowseHandler installs what answers the phone browsing this computer.
// Without one, every request is refused. Install it before the session
// dispatcher starts.
func (s *Session) SetBrowseHandler(handler func(context.Context, BrowseRequest) BrowseReply) {
	s.browseHandler = handler
}

// serveBrowse answers one request on its own goroutine: listing a big folder
// or deleting a tree takes a while, and the frame reader must keep reading.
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
		// A listing too big for one frame would be refused by the writer
		// and leave the phone waiting; answer with a small error instead.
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
