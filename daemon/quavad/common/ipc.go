package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"libquava/config"
	"libquava/discovery"
	lq "libquava/models"
	"libquava/pairing"
	"libquava/protocol"
	"libquava/session"
	"quavad/models"
	"quavad/utils"
)

// command is one thing the CLI can ask for.
type command struct {
	// needsPeer: the request must name a device in peer_device_id.
	needsPeer bool
	run       func(d *Daemon, req models.Request, dec *json.Decoder, enc *json.Encoder)
}

// global and perPeer build commands that only answer once.
func global(fn func(*Daemon, models.Request, *json.Encoder)) command {
	return command{run: func(d *Daemon, req models.Request, _ *json.Decoder, enc *json.Encoder) { fn(d, req, enc) }}
}

func perPeer(fn func(*Daemon, models.Request, *json.Encoder)) command {
	c := global(fn)
	c.needsPeer = true
	return c
}

func toggle(fn func(*Daemon, models.Request, *json.Encoder, bool), enabled bool) command {
	return perPeer(func(d *Daemon, req models.Request, enc *json.Encoder) { fn(d, req, enc, enabled) })
}

func notifSync(direction config.NotificationSyncDirection) command {
	return perPeer(func(d *Daemon, req models.Request, enc *json.Encoder) { d.setNotificationSync(req, enc, direction) })
}

// transferAction commands name a transfer, not a device: the daemon knows
// which device it belongs to.
func transferAction(action string) command {
	return global(func(d *Daemon, req models.Request, enc *json.Encoder) { d.transferAction(req, enc, action) })
}

var commands = map[string]command{
	"devices":  global((*Daemon).devices),
	"discover": global((*Daemon).discover),

	"pair": {needsPeer: true, run: (*Daemon).pair},

	"connect":         perPeer((*Daemon).connect),
	"disconnect":      perPeer((*Daemon).disconnect),
	"unpair":          perPeer((*Daemon).unpair),
	"autoconnect-on":  toggle((*Daemon).setAutoConnect, true),
	"autoconnect-off": toggle((*Daemon).setAutoConnect, false),
	"ping":            perPeer((*Daemon).ping),
	"ring":            perPeer((*Daemon).ring),

	"media-list":       global((*Daemon).mediaList),
	"media-active":     global((*Daemon).mediaActive),
	"media-set-active": global((*Daemon).mediaSetActive),
	"media-play-pause": global((*Daemon).mediaControl),
	"media-next":       global((*Daemon).mediaControl),
	"media-previous":   global((*Daemon).mediaControl),
	"media-play":       global((*Daemon).mediaControl),
	"media-pause":      global((*Daemon).mediaControl),
	"media-stop":       global((*Daemon).mediaControl),
	"media-seek":       global((*Daemon).mediaControl),
	"media-seek-to":    global((*Daemon).mediaControl),
	"media-shuffle":    global((*Daemon).mediaControl),
	"media-loop":       global((*Daemon).mediaControl),
	"media-volume":     global((*Daemon).mediaControl),
	"media-auto":       global((*Daemon).mediaAuto),

	"audio-list":    global((*Daemon).audioList),
	"audio-volume":  global((*Daemon).audioControl),
	"audio-mute":    global((*Daemon).audioControl),
	"audio-default": global((*Daemon).audioControl),

	"clipboard-push":          perPeer((*Daemon).clipboardPush),
	"clipboard-service-start": perPeer((*Daemon).clipboardServiceStart),
	"clipboard-service-stop":  perPeer((*Daemon).clipboardServiceStop),
	"clipboard-sync-on":       toggle((*Daemon).setClipboardSync, true),
	"clipboard-sync-off":      toggle((*Daemon).setClipboardSync, false),

	"notif-filters-get":   global((*Daemon).notificationFiltersGet),
	"notif-filters-set":   global((*Daemon).notificationFiltersSet),
	"notif-sync-both":     notifSync(config.NotificationSyncBoth),
	"notif-sync-stop":     notifSync(config.NotificationSyncNone),
	"notif-sync-toclient": notifSync(config.NotificationSyncToClient),
	"notif-sync-tohost":   notifSync(config.NotificationSyncToHost),

	"input-enable":   toggle((*Daemon).setInputEnabled, true),
	"input-disable":  toggle((*Daemon).setInputEnabled, false),
	"input-auto-on":  toggle((*Daemon).setInputAuto, true),
	"input-auto-off": toggle((*Daemon).setInputAuto, false),

	"ssh-enable":  toggle((*Daemon).setSSHAllowed, true),
	"ssh-disable": toggle((*Daemon).setSSHAllowed, false),

	"ft-auto-accept-on":  toggle((*Daemon).setAutoAcceptFT, true),
	"ft-auto-accept-off": toggle((*Daemon).setAutoAcceptFT, false),
	"browse-enable":      toggle((*Daemon).setBrowseAllowed, true),
	"browse-disable":     toggle((*Daemon).setBrowseAllowed, false),

	"file-push":                   perPeer((*Daemon).filePush),
	"file-transfers":              global((*Daemon).listTransfers),
	"file-transfers-clear":        global((*Daemon).clearTransfers),
	"file-transfer-dir":           global((*Daemon).transferDirectory),
	"file-transfer-dir-set":       global((*Daemon).setTransferDirectory),
	"file-transfer-mount-dir":     global((*Daemon).phoneMountDir),
	"file-transfer-mount-dir-set": global((*Daemon).setPhoneMountDir),
	"file-transfer-pause":         transferAction(lq.FileTransferActionPause),
	"file-transfer-resume":        transferAction(lq.FileTransferActionResume),
	"file-transfer-cancel":        transferAction(lq.FileTransferActionCancel),
}

func (d *Daemon) handle(connection net.Conn) {
	d.connMu.Lock()
	d.connections[connection] = struct{}{}
	d.connMu.Unlock()
	defer func() {
		d.connMu.Lock()
		delete(d.connections, connection)
		d.connMu.Unlock()
		_ = connection.Close()
	}()

	// Bound IPC request size and idle connections. Pairing confirmation is
	// interactive, so allow up to three minutes for the full request exchange.
	_ = connection.SetDeadline(time.Now().Add(3 * time.Minute))
	decoder, encoder := json.NewDecoder(io.LimitReader(connection, 1<<20)), json.NewEncoder(connection)
	var req models.Request

	if err := decoder.Decode(&req); err != nil {
		_ = encoder.Encode(models.Response{Error: err.Error()})
		return
	}

	req.PeerDeviceID = strings.ToLower(strings.TrimSpace(req.PeerDeviceID))
	cmd, ok := commands[req.Command]
	if !ok {
		_ = encoder.Encode(models.Response{Error: fmt.Sprintf("unsupported daemon command %q", req.Command)})
		return
	}
	if cmd.needsPeer && req.PeerDeviceID == "" {
		_ = encoder.Encode(models.Response{Error: "peer_device_id is required"})
		return
	}
	cmd.run(d, req, decoder, encoder)
}

// activeSession is the connected session with a device, or nil.
func (d *Daemon) activeSession(peerID string) *session.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	if managed := d.sessions[peerID]; managed != nil {
		return managed.Active
	}
	return nil
}

func (d *Daemon) devices(req models.Request, enc *json.Encoder) {
	d.mu.Lock()
	defer d.mu.Unlock()

	connected := make([]string, 0, len(d.sessions))
	for deviceID, managed := range d.sessions {
		if managed.Active != nil {
			connected = append(connected, deviceID)
		}
	}

	if req.PeerDeviceID == "" {
		devices := d.store.Devices()
		settings := make(map[string]models.DeviceSettings, len(devices))
		for _, device := range devices {
			id := device.PeerDeviceID
			settings[id] = models.DeviceSettings{
				NotificationSync: string(d.store.NotificationSync(id)),
				ClipboardSync:    d.store.ClipboardSync(id),
				InputEnabled:     d.inputEnabled[id] && d.inputOwner == id,
				InputAuto:        d.store.InputAuto(id),
				AutoConnect:      d.store.AutoConnect(id),
				SSHAllowed:       d.store.SSHAllowed(id),
				AutoAcceptFT:     d.store.AutoAcceptFT(id),
				MountPath:        d.mountPath(id),
				BrowseAllowed:    d.store.BrowseAllowed(id),
			}
		}
		status := make(map[string]lq.DeviceStatus)
		for _, id := range connected {
			if managed := d.sessions[id]; managed != nil && managed.Active != nil {
				if reported, ok := managed.Active.DeviceStatus(); ok {
					status[id] = reported
				}
			}
		}
		_ = enc.Encode(models.Response{Devices: devices, ConnectedDeviceIDs: connected, Settings: settings, Status: status})
		return
	}

	device, ok := d.store.Device(req.PeerDeviceID)
	if !ok {
		_ = enc.Encode(models.Response{Error: "peer device not found"})
		return
	}

	_ = enc.Encode(models.Response{Device: &device})
}

func (d *Daemon) discover(req models.Request, enc *json.Encoder) {
	ctx, cancel := context.WithTimeout(d.ctx, utils.Duration(req.TimeoutMS, 10*time.Second))
	defer cancel()

	devices, err := discovery.Discover(ctx)
	if err != nil && ctx.Err() == nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	_ = enc.Encode(models.Response{Discovered: devices})
}

func (d *Daemon) pair(req models.Request, dec *json.Decoder, enc *json.Encoder) {
	ctx, cancel := context.WithTimeout(d.ctx, utils.Duration(req.TimeoutMS, 2*time.Minute))
	defer cancel()

	client, err := discovery.NewClient()
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	defer func() { _ = client.Close() }()
	remote, err := client.Find(ctx, req.PeerDeviceID)

	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	connection, err := remote.Connect(ctx)
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	defer func() { _ = connection.Close() }()
	result, err := pairing.Initiate(ctx, connection.ProtocolConn(), lq.InitiatorOptions{DeviceName: utils.LocalDeviceName(), RemoteDeviceName: remote.Name, ExpectedPeerDeviceID: req.PeerDeviceID}, func(code uint32, peerName string) (bool, error) {
		if err := enc.Encode(models.Response{Event: "pairing_code", Code: code, PeerName: peerName}); err != nil {
			return false, err
		}

		var confirmation models.Request
		if err := dec.Decode(&confirmation); err != nil {
			return false, err
		}

		if confirmation.Command != "confirm_pairing" || confirmation.Confirm == nil {
			return false, errors.New("expected pairing confirmation")
		}

		return *confirmation.Confirm, nil
	})

	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	if result.PeerDeviceID != req.PeerDeviceID {
		_ = enc.Encode(models.Response{Error: "advertised peer_device_id does not match pairing identity"})
		return
	}

	// pairing persists through its own config transaction; refresh our daemon view
	// before accepting a follow-up connect request.
	if refreshed, refreshErr := config.Open(""); refreshErr == nil {
		d.mu.Lock()
		d.store = refreshed
		d.mu.Unlock()
	}

	// A newly paired phone should just work: connect now, and keep doing so.
	if d.store.AutoConnect(result.PeerDeviceID) {
		if err := d.startSession(result.PeerDeviceID); err != nil {
			log.Printf("session: auto-connect after pairing: %v", err)
		}
	}

	_ = enc.Encode(models.Response{Device: result})
}

func (d *Daemon) ping(req models.Request, enc *json.Encoder) {
	active := d.activeSession(req.PeerDeviceID)
	if active == nil {
		_ = enc.Encode(models.Response{Error: "no active session; use connect first"})
		return
	}

	ctx, cancel := context.WithTimeout(d.ctx, utils.Duration(req.TimeoutMS, 15*time.Second))
	defer cancel()

	if err := active.SendPing(ctx); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	_ = enc.Encode(models.Response{})
}

func (d *Daemon) ring(req models.Request, enc *json.Encoder) {
	active := d.activeSession(req.PeerDeviceID)
	if active == nil {
		_ = enc.Encode(models.Response{Error: "no active session; use connect first"})
		return
	}

	ctx, cancel := context.WithTimeout(d.ctx, utils.Duration(req.TimeoutMS, 15*time.Second))
	defer cancel()

	if err := active.SendRing(ctx); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	_ = enc.Encode(models.Response{})
}

func (d *Daemon) clipboardPush(req models.Request, enc *json.Encoder) {
	active := d.activeSession(req.PeerDeviceID)
	if active == nil {
		_ = enc.Encode(models.Response{Error: "no active session; use connect first"})
		return
	}

	d.mu.Lock()
	clipboardReady := d.clipboardReady
	d.mu.Unlock()
	if !clipboardReady {
		_ = enc.Encode(models.Response{Error: "host clipboard is unavailable in this graphical session"})
		return
	}
	ctx, cancel := context.WithTimeout(d.ctx, utils.Duration(req.TimeoutMS, 15*time.Second))
	defer cancel()

	content, err := d.platform.Clipboard.Read(ctx)
	if err != nil {
		_ = enc.Encode(models.Response{Error: "failed to read clipboard content"})
		return
	}

	if len(content) > protocol.MaxClipboardBytes {
		_ = enc.Encode(models.Response{Error: "clipboard content exceeds 48 KiB sync limit"})
		return
	}
	clipboardContent := lq.ClipboardContent{
		ContentType: lq.Text,
		Content:     content,
	}

	// This command explicitly names one peer; do not route it through the
	// automatic clipboard broadcast callback.
	err = active.SyncClipboard(ctx, clipboardContent)
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	_ = enc.Encode(models.Response{})
}
