package session

import (
	"context"
	"encoding/hex"

	filetransfer "libquava/file-transfer"
	"libquava/protocol"
)

func (s *Session) Files() *filetransfer.Lane { return s.files }

type laneConn struct{ s *Session }

func (c laneConn) Write(ctx context.Context, msg protocol.Message) error {
	c.s.pingMutex.Lock()
	defer c.s.pingMutex.Unlock()
	return c.s.conn.WriteMessage(ctx, msg)
}

func (c laneConn) Request(ctx context.Context, msg protocol.Message) (protocol.Message, error) {
	return c.s.sendRequest(ctx, msg)
}

func (c laneConn) Subscribe(transactionID []byte, buffer int) (<-chan protocol.Message, func()) {
	messages := make(chan protocol.Message, buffer)
	key := hex.EncodeToString(transactionID)
	c.s.pendingMutex.Lock()
	c.s.pending[key] = messages
	c.s.pendingMutex.Unlock()
	return messages, func() {
		c.s.pendingMutex.Lock()
		if c.s.pending[key] == messages {
			delete(c.s.pending, key)
		}
		c.s.pendingMutex.Unlock()
	}
}

func (c laneConn) Done() <-chan struct{} { return c.s.Done() }
