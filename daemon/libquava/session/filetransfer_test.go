package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"libquava/models"
	"libquava/protocol"
)

// fakeReceiver plays a phone accepting one push: it grants FTOpen, accepts
// FTFilePush, and acks every FTWrite in order, each one delay after its chunk
// arrived - a network round trip. It can pause the transfer partway through.
type fakeReceiver struct {
	conn    *protocol.Conn
	delay   time.Duration
	pauseAt int // pause after this many bytes; 0 never

	mu       sync.Mutex
	received bytes.Buffer
}

type outgoing struct {
	msg protocol.Message
	due time.Time
}

func (r *fakeReceiver) run() {
	// Dues only grow, so sending each when it falls due keeps acks in order
	// while letting any number be on their way at once.
	out := make(chan outgoing, 4096)
	go func() {
		for o := range out {
			time.Sleep(time.Until(o.due))
			_ = r.conn.WriteMessage(context.Background(), o.msg)
		}
	}()
	defer close(out)
	now := func(msg protocol.Message) outgoing { return outgoing{msg: msg, due: time.Now()} }

	paused := false
	for {
		msg, err := r.conn.ReadMessage(context.Background())
		if err != nil {
			return
		}
		switch msg.Type {
		case protocol.MessageTypePing:
			out <- now(protocol.NewMessage(protocol.MessageTypePingAck, msg.TransactionID, nil))
		case protocol.MessageFTOpen:
			out <- now(protocol.NewMessage(protocol.MessageFTOpenAck, msg.TransactionID, map[uint64]any{0: true}))
		case protocol.MessageFTFilePush:
			out <- now(protocol.NewMessage(protocol.MessageFTFilePushAck, msg.TransactionID, map[uint64]any{0: true}))
		case protocol.MessageFTWrite:
			chunk, _ := msg.Payload[0].([]byte)
			r.mu.Lock()
			r.received.Write(chunk)
			total := r.received.Len()
			r.mu.Unlock()
			out <- outgoing{
				msg: protocol.NewMessage(protocol.MessageFTWriteAck, msg.TransactionID, map[uint64]any{0: true}),
				due: time.Now().Add(r.delay),
			}
			if r.pauseAt > 0 && !paused && total >= r.pauseAt {
				paused = true
				out <- now(protocol.NewMessage(protocol.MessageFTPause, msg.TransactionID, map[uint64]any{0: true}))
				out <- outgoing{
					msg: protocol.NewMessage(protocol.MessageFTPause, msg.TransactionID, map[uint64]any{0: false}),
					due: time.Now().Add(200 * time.Millisecond),
				}
			}
		}
	}
}

func TestPushFilePipelinesAndPauses(t *testing.T) {
	serverConn, peerConn := tcpPair(t)
	defer func() { _ = peerConn.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := testSession(serverConn)
	var events []FTEvent
	var eventsMu sync.Mutex
	s.SetFTObserver(func(e FTEvent) {
		eventsMu.Lock()
		events = append(events, e)
		eventsMu.Unlock()
	})
	s.startDispatcher(ctx)

	const size = 8 << 20
	data := make([]byte, size)
	_, _ = rand.Read(data)
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	receiver := &fakeReceiver{conn: peerConn, delay: 5 * time.Millisecond, pauseAt: size / 2}
	go receiver.run()

	start := time.Now()
	if err := s.PushFile(ctx, path); err != nil {
		t.Fatalf("push: %v", err)
	}
	elapsed := time.Since(start)

	receiver.mu.Lock()
	got := receiver.received.Bytes()
	receiver.mu.Unlock()
	if !bytes.Equal(got, data) {
		t.Fatalf("received %d bytes, not the file's %d", len(got), size)
	}

	eventsMu.Lock()
	defer eventsMu.Unlock()
	sawPause := false
	for _, e := range events {
		if e.Paused && e.PausedBy == models.FileTransferPausedPeer {
			sawPause = true
		}
	}
	if !sawPause {
		t.Error("the receiver's pause was never reported")
	}
	last := events[len(events)-1]
	if last.State != models.FileTransferDone || last.Bytes != size {
		t.Fatalf("last event = %+v", last)
	}
	// Minus the 200ms pause, at 5ms per round trip. Waiting for each chunk's
	// ack would cap this near 32 KiB / 5 ms = 6.5 MB/s.
	rate := float64(size) / (elapsed - 200*time.Millisecond).Seconds() / 1e6
	t.Logf("8 MiB in %s with a 5ms round trip: %.0f MB/s", elapsed.Round(time.Millisecond), rate)
	if rate < 20 {
		t.Errorf("push is not pipelining: %.1f MB/s", rate)
	}
}

func TestPushEmptyFile(t *testing.T) {
	serverConn, peerConn := tcpPair(t)
	defer func() { _ = peerConn.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := testSession(serverConn)
	s.startDispatcher(ctx)
	receiver := &fakeReceiver{conn: peerConn}
	go receiver.run()

	path := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.PushFile(ctx, path); err != nil {
		t.Fatalf("push: %v", err)
	}
}

func TestServeBrowse(t *testing.T) {
	serverConn, peerConn := tcpPair(t)
	defer func() { _ = peerConn.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := testSession(serverConn)
	s.SetBrowseHandler(func(_ context.Context, req BrowseRequest) BrowseReply {
		if req.Op != models.BrowseOpList || req.Path != "/home/me" {
			return BrowseReply{Err: &models.BrowseError{Code: models.BrowseErrNotFound}}
		}
		return BrowseReply{Entries: []models.BrowseEntry{{Name: "Music", Dir: true, Mode: 0o755}}}
	})
	s.startDispatcher(ctx)

	request := func(path string) protocol.Message {
		id := make([]byte, 16)
		_, _ = rand.Read(id)
		if err := peerConn.WriteMessage(ctx, protocol.NewMessage(protocol.MessageFTFileOp, id, map[uint64]any{
			protocol.BrowseKeyOp: models.BrowseOpList, protocol.BrowseKeyPath: path,
		})); err != nil {
			t.Fatal(err)
		}
		reply, err := peerConn.ReadMessage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if reply.Type != protocol.MessageFTFileOpAck || !bytes.Equal(reply.TransactionID, id) {
			t.Fatalf("reply = %+v", reply)
		}
		return reply
	}

	listed := request("/home/me")
	if ok, _ := listed.Payload[protocol.BrowseAckOK].(bool); !ok {
		t.Fatalf("list refused: %+v", listed.Payload)
	}
	entries := browseEntries(listed.Payload[protocol.BrowseAckResult])
	if len(entries) != 1 || entries[0].Name != "Music" || !entries[0].Dir {
		t.Fatalf("entries = %+v", entries)
	}

	missing := request("/nope")
	if code, _ := missing.Payload[protocol.BrowseAckCode].(string); code != models.BrowseErrNotFound {
		t.Fatalf("missing path answered %+v", missing.Payload)
	}
}
