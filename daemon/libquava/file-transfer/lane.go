package filetransfer

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"log"
	"sync"

	"libquava/models"
	"libquava/protocol"
)

var (
	ErrBusy   = errors.New("a file transfer is already in progress")
	errClosed = errors.New("session closed")
)

const (
	queueSize  = 256
	sendWindow = 32
	chunkSize  = 32 * 1024
)

type job struct {
	ctx context.Context
	msg protocol.Message
}

type Lane struct {
	conn  models.TransferConn
	queue chan job

	openHandler   func(context.Context) error
	pushHandler   func(context.Context, models.PushRequest) (models.IncomingSink, error)
	observer      func(models.TransferEvent)
	browseHandler func(context.Context, models.BrowseRequest) models.BrowseReply
	browseSem     chan struct{}

	mu          sync.Mutex
	open        bool
	openID      []byte
	outgoing    bool
	incoming    models.IncomingSink
	incomingID  []byte
	current     *transfer
	pending     []byte
	closing     bool
	closed      bool
	earlyPause  []byte
	earlyPaused bool

	controlMu sync.Mutex
}

func NewLane(conn models.TransferConn) *Lane {
	return &Lane{
		conn:      conn,
		queue:     make(chan job, queueSize),
		browseSem: make(chan struct{}, browseServeLimit),
	}
}

func (l *Lane) SetOpenHandler(handler func(context.Context) error) { l.openHandler = handler }

func (l *Lane) SetPushHandler(handler func(context.Context, models.PushRequest) (models.IncomingSink, error)) {
	l.pushHandler = handler
}

func (l *Lane) SetObserver(observer func(models.TransferEvent)) { l.observer = observer }

func (l *Lane) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-l.queue:
			var err error
			switch j.msg.Type {
			case protocol.MessageFTOpen:
				err = l.handleOpen(j.ctx, j.msg)
			case protocol.MessageFTFilePush:
				err = l.handlePush(j.ctx, j.msg)
			case protocol.MessageFTWrite:
				err = l.handleWrite(j.ctx, j.msg)
			case protocol.MessageFTClose:
				l.handleClose(j.ctx, j.msg)
			}
			if err != nil {
				log.Printf("filetransfer: handle message %#x: %v", j.msg.Type, err)
			}
		}
	}
}

func (l *Lane) HandlePause(msg protocol.Message) {
	paused, ok := msg.Payload[0].(bool)
	if !ok {
		return
	}
	t := l.currentByID(msg.TransactionID)
	if t == nil {
		l.mu.Lock()
		l.earlyPause = append([]byte(nil), msg.TransactionID...)
		l.earlyPaused = paused
		l.mu.Unlock()
		return
	}
	if l.setPaused(t, paused, models.FileTransferPausedPeer) {
		l.emit(t)
	}
}

func (l *Lane) Handle(ctx context.Context, msg protocol.Message) bool {
	switch msg.Type {
	case protocol.MessageFTFileOp:
		l.serveBrowse(ctx, msg)
	case protocol.MessageFTOpen, protocol.MessageFTFilePush, protocol.MessageFTWrite, protocol.MessageFTClose:
		select {
		case l.queue <- job{ctx: ctx, msg: msg}:
		default:
			l.overflow(ctx, msg)
		}
	default:
		return false
	}
	return true
}

func (l *Lane) overflow(ctx context.Context, msg protocol.Message) {
	if msg.Type == protocol.MessageFTOpen {
		go func() {
			if err := l.ack(ctx, protocol.MessageFTOpenAck, msg.TransactionID, false, "file transfer could not be started"); err != nil {
				log.Printf("filetransfer: deny open: %v", err)
			}
		}()
		return
	}
	log.Printf("filetransfer: queue full; aborting file transfer")
	go l.abort(context.WithoutCancel(ctx), "file transfer stalled")
}

func (l *Lane) Close() {
	l.mu.Lock()
	l.closed = true
	out := l.current
	if out != nil && out.cancel != nil && out.cancelled == "" && out.failed == "" {
		out.failed = "disconnected"
	}
	l.mu.Unlock()
	if _, incoming, matched := l.detach(); matched && incoming != nil {
		incoming.Abort()
	}
	l.endIncoming(models.FileTransferFailed, "disconnected")
	if out != nil && out.cancel != nil {
		out.cancel()
	}
}

func (l *Lane) write(ctx context.Context, msg protocol.Message) error {
	ctx, cancel := context.WithTimeout(ctx, protocol.FTAckTimeout)
	defer cancel()
	return l.conn.Write(ctx, msg)
}

func (l *Lane) request(ctx context.Context, msg protocol.Message) (protocol.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, protocol.FTRequestTimeout)
	defer cancel()
	return l.conn.Request(ctx, msg)
}

func (l *Lane) ack(ctx context.Context, ackType uint64, transactionID []byte, ok bool, reason string) error {
	payload := map[uint64]any{0: ok}
	if !ok {
		payload[1] = reason
	}
	return l.write(ctx, protocol.NewMessage(ackType, transactionID, payload))
}

func checkAck(msg protocol.Message, ackType uint64, transactionID []byte, what string) error {
	if msg.Type != ackType || !hmac.Equal(msg.TransactionID, transactionID) {
		return fmt.Errorf("invalid %s acknowledgement", what)
	}
	return nil
}

func refusal(msg protocol.Message, fallback string) error {
	if ok, _ := msg.Payload[0].(bool); ok {
		return nil
	}
	if reason, err := protocol.PayloadString(msg.Payload, 1); err == nil && reason != "" {
		return errors.New(reason)
	}
	return errors.New(fallback)
}
