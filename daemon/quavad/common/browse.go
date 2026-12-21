package common

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	lq "libquava/models"
	"libquava/protocol"
	"libquava/session"
	"quavad/models"
)

// ---- The phone browsing this computer ---------------------------------------

// answerBrowse carries out one request from the phone's file explorer. The
// permission is checked on every request, so turning it off takes effect at
// once, even mid-browse.
func (d *Daemon) answerBrowse(_ context.Context, peerID string, active *session.Session, req lq.BrowseRequest) lq.BrowseReply {
	d.mu.Lock()
	allowed := d.store.BrowseAllowed(peerID)
	d.mu.Unlock()
	if !allowed {
		return lq.BrowseReply{Err: &lq.BrowseError{
			Code:   protocol.BrowseErrDenied,
			Reason: "browsing this computer is off; turn it on in Quava's settings on the computer",
		}}
	}

	fail := func(err error) lq.BrowseReply {
		var browseErr *lq.BrowseError
		if !errors.As(err, &browseErr) {
			browseErr = &lq.BrowseError{Code: protocol.BrowseErrIO, Reason: err.Error()}
		}
		return lq.BrowseReply{Err: browseErr}
	}
	changed := func(err error, what string) lq.BrowseReply {
		if err != nil {
			return fail(err)
		}
		log.Printf("file transfer: %s from %s's explorer", what, peerID)
		return lq.BrowseReply{}
	}

	switch req.Op {
	case protocol.BrowseOpRoots:
		return lq.BrowseReply{Entries: d.platform.HostFiles.Roots()}
	case protocol.BrowseOpList:
		entries, err := d.platform.HostFiles.List(req.Path)
		if err != nil {
			return fail(err)
		}
		return lq.BrowseReply{Entries: entries}
	case protocol.BrowseOpStat:
		entry, err := d.platform.HostFiles.Stat(req.Path)
		if err != nil {
			return fail(err)
		}
		return lq.BrowseReply{Entry: &entry}
	case protocol.BrowseOpMkdir:
		return changed(d.platform.HostFiles.Mkdir(req.Path), "made folder "+req.Path)
	case protocol.BrowseOpDelete:
		return changed(d.platform.HostFiles.Delete(req.Path, req.Recursive), "deleted "+req.Path)
	case protocol.BrowseOpRename:
		return changed(d.platform.HostFiles.Rename(req.Path, req.Target), "moved "+req.Path+" to "+req.Target)
	case protocol.BrowseOpPull:
		path, err := d.platform.HostFiles.File(req.Path)
		if err != nil {
			return fail(err)
		}
		// The file travels as an ordinary push, so it gets the usual
		// progress, pause, cancel and notifications on both sides.
		go func() {
			if err := d.pushWhenIdle(active, path); err != nil {
				log.Printf("file transfer: sending %s to %s's explorer failed: %v", path, peerID, err)
			}
		}()
		return lq.BrowseReply{}
	}
	return lq.BrowseReply{Err: &lq.BrowseError{Code: protocol.BrowseErrUnsupported, Reason: "unknown request " + req.Op}}
}

// setBrowseAllowed lets (or stops) a paired phone's explorer browse this computer.
func (d *Daemon) setBrowseAllowed(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	previous := d.store.BrowseAllowed(req.PeerDeviceID)
	if err := d.store.SetBrowseAllowed(req.PeerDeviceID, enabled); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		// Requests read it under d.mu, held throughout, so none saw the
		// change that is now undone.
		_ = d.store.SetBrowseAllowed(req.PeerDeviceID, previous)
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	log.Printf("file transfer: browsing by %s turned %s", req.PeerDeviceID, map[bool]string{true: "on", false: "off"}[enabled])
	_ = enc.Encode(models.Response{})
}
