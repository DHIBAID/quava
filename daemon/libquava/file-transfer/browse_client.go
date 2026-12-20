package filetransfer

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"time"

	"libquava/crypto"
	"libquava/models"
	"libquava/protocol"
)

const browseRequestTimeout = 15 * time.Second

func (l *Lane) BrowseRoots(ctx context.Context) ([]models.BrowseEntry, error) {
	ack, err := l.browseOp(ctx, models.BrowseOpRoots, nil)
	if err != nil {
		return nil, err
	}
	return browseEntries(ack.Payload[protocol.BrowseAckResult]), nil
}

func (l *Lane) BrowseList(ctx context.Context, path string) ([]models.BrowseEntry, error) {
	ack, err := l.browseOp(ctx, models.BrowseOpList, map[uint64]any{protocol.BrowseKeyPath: path})
	if err != nil {
		return nil, err
	}
	return browseEntries(ack.Payload[protocol.BrowseAckResult]), nil
}

func (l *Lane) BrowseStat(ctx context.Context, path string) (models.BrowseEntry, error) {
	ack, err := l.browseOp(ctx, models.BrowseOpStat, map[uint64]any{protocol.BrowseKeyPath: path})
	if err != nil {
		return models.BrowseEntry{}, err
	}
	entry, ok := browseEntry(ack.Payload[protocol.BrowseAckResult])
	if !ok {
		return models.BrowseEntry{}, errors.New("browse: invalid stat reply")
	}
	return entry, nil
}

func (l *Lane) BrowseOpen(ctx context.Context, path, mode string) (uint64, error) {
	return l.browseHandle(ctx, models.BrowseOpOpen, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeyMode: mode})
}

func (l *Lane) BrowseCreate(ctx context.Context, path string) (uint64, error) {
	return l.browseHandle(ctx, models.BrowseOpCreate, map[uint64]any{protocol.BrowseKeyPath: path})
}

func (l *Lane) browseHandle(ctx context.Context, op string, fields map[uint64]any) (uint64, error) {
	ack, err := l.browseOp(ctx, op, fields)
	if err != nil {
		return 0, err
	}
	handle, err := protocol.PayloadUint(ack.Payload, protocol.BrowseAckResult)
	if err != nil {
		return 0, errors.New("browse: invalid handle in reply")
	}
	return handle, nil
}

func (l *Lane) BrowseRead(ctx context.Context, handle uint64, offset int64, length int) ([]byte, error) {
	length = min(length, protocol.BrowseChunkSize)
	ack, err := l.browseRequest(ctx, protocol.MessageFTRead, protocol.MessageFTReadAck, map[uint64]any{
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

func (l *Lane) BrowseWrite(ctx context.Context, handle uint64, offset int64, data []byte) (int, error) {
	ack, err := l.browseOp(ctx, models.BrowseOpWrite, map[uint64]any{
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

func (l *Lane) BrowseClose(ctx context.Context, handle uint64) error {
	_, err := l.browseOp(ctx, models.BrowseOpClose, map[uint64]any{protocol.BrowseKeyHandle: handle})
	return err
}

func (l *Lane) BrowseMkdir(ctx context.Context, path string) error {
	_, err := l.browseOp(ctx, models.BrowseOpMkdir, map[uint64]any{protocol.BrowseKeyPath: path})
	return err
}

func (l *Lane) BrowseDelete(ctx context.Context, path string) error {
	_, err := l.browseOp(ctx, models.BrowseOpDelete, map[uint64]any{protocol.BrowseKeyPath: path})
	return err
}

func (l *Lane) BrowseRename(ctx context.Context, path, target string) error {
	_, err := l.browseOp(ctx, models.BrowseOpRename, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeyTarget: target})
	return err
}

func (l *Lane) BrowseTruncate(ctx context.Context, path string, size int64) error {
	_, err := l.browseOp(ctx, models.BrowseOpTruncate, map[uint64]any{protocol.BrowseKeyPath: path, protocol.BrowseKeySize: uint64(size)})
	return err
}

func (l *Lane) browseOp(ctx context.Context, op string, fields map[uint64]any) (protocol.Message, error) {
	payload := map[uint64]any{protocol.BrowseKeyOp: op}
	for key, value := range fields {
		payload[key] = value
	}
	return l.browseRequest(ctx, protocol.MessageFTFileOp, protocol.MessageFTFileOpAck, payload)
}

func (l *Lane) browseRequest(ctx context.Context, msgType, ackType uint64, payload map[uint64]any) (protocol.Message, error) {
	transactionID, err := crypto.GenerateTransactionID()
	if err != nil {
		return protocol.Message{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, browseRequestTimeout)
	defer cancel()
	ack, err := l.conn.Request(ctx, protocol.NewMessage(msgType, transactionID, payload))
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
	entry.Size = entryInt(fields[protocol.BrowseEntrySize])
	if ms := entryInt(fields[protocol.BrowseEntryModified]); ms > 0 {
		entry.Modified = time.UnixMilli(ms)
	}
	return entry, true
}

func entryInt(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case uint64:
		return int64(v)
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}
