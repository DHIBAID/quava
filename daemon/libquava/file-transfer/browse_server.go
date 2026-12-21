package filetransfer

import (
	"context"
	"log"

	"libquava/models"
	"libquava/protocol"
)

const browseServeLimit = 8

func (l *Lane) SetBrowseHandler(handler func(context.Context, models.BrowseRequest) models.BrowseReply) {
	l.browseHandler = handler
}

func (l *Lane) serveBrowse(ctx context.Context, msg protocol.Message) {
	select {
	case l.browseSem <- struct{}{}:
	default:
		l.replyBrowse(ctx, msg, models.BrowseReply{Err: &models.BrowseError{Code: protocol.BrowseErrBusy, Reason: "the computer is busy; try again"}})
		return
	}
	go func() {
		defer func() { <-l.browseSem }()
		request := models.BrowseRequest{}
		request.Op, _ = protocol.PayloadString(msg.Payload, protocol.BrowseKeyOp)
		request.Path, _ = protocol.PayloadString(msg.Payload, protocol.BrowseKeyPath)
		request.Target, _ = protocol.PayloadString(msg.Payload, protocol.BrowseKeyTarget)
		request.Recursive, _ = msg.Payload[protocol.BrowseKeyRecursive].(bool)

		reply := models.BrowseReply{Err: &models.BrowseError{Code: protocol.BrowseErrDenied, Reason: "this computer does not offer browsing"}}
		if l.browseHandler != nil {
			reply = l.browseHandler(ctx, request)
		}
		l.replyBrowse(ctx, msg, reply)
	}()
}

func (l *Lane) replyBrowse(ctx context.Context, msg protocol.Message, reply models.BrowseReply) {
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
				protocol.BrowseAckCode:   protocol.BrowseErrIO,
				protocol.BrowseAckReason: "this folder has too many items to list",
			})
		}
	}
	if err := l.write(ctx, ack); err != nil {
		log.Printf("filetransfer: answer browse request: %v", err)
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
