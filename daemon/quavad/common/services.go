package common

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"libquava/config"
	lq "libquava/models"
	"libquava/session"
	"quavad/models"
)

// eachSession runs fn on every connected session that include accepts, and
// joins their errors.
func (d *Daemon) eachSession(include func(deviceID string) bool, fn func(*session.Session) error) error {
	d.mu.Lock()
	active := make([]*session.Session, 0, len(d.sessions))
	for deviceID, managed := range d.sessions {
		if managed.Active != nil && (include == nil || include(deviceID)) {
			active = append(active, managed.Active)
		}
	}
	d.mu.Unlock()

	var errs []error
	for _, s := range active {
		if err := fn(s); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ---- Clipboard --------------------------------------------------------------

func (d *Daemon) pushClipboardContent(ctx context.Context, content lq.ClipboardContent) error {
	// A closure, not d.store.ClipboardSync: pairing replaces d.store, so read
	// it only under d.mu, where eachSession calls this.
	syncs := func(deviceID string) bool { return d.store.ClipboardSync(deviceID) }
	return d.eachSession(syncs, func(active *session.Session) error {
		return active.SyncClipboard(ctx, content)
	})
}

func (d *Daemon) clipboardServiceStart(_ models.Request, enc *json.Encoder) {
	clipboard := d.platform.Clipboard
	if clipboard == nil {
		_ = enc.Encode(models.Response{Error: "clipboard: " + ErrUnsupported.Error()})
		return
	}
	if err := clipboard.Start(d.ctx); err != nil {
		log.Printf("clipboard: failed to start: %v", err)
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	d.mu.Lock()
	d.clipboardReady = true
	d.mu.Unlock()

	_ = enc.Encode(models.Response{})
}

func (d *Daemon) clipboardServiceStop(_ models.Request, enc *json.Encoder) {
	if clipboard := d.platform.Clipboard; clipboard != nil {
		// Stop disables automatic watching, not clipboard read/write capability.
		clipboard.Stop()
	}
	_ = enc.Encode(models.Response{})
}

func (d *Daemon) setClipboardSync(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.store.SetClipboardSync(req.PeerDeviceID, enabled); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

// ---- Notifications ----------------------------------------------------------

func (d *Daemon) syncsToClient(deviceID string) bool {
	return notificationSyncsToClient(d.store.NotificationSync(deviceID))
}

func (d *Daemon) pushNotificationContent(ctx context.Context, content lq.NotificationContent) error {
	return d.eachSession(d.syncsToClient, func(active *session.Session) error {
		return active.SyncNotifications(ctx, content)
	})
}

func (d *Daemon) clearNotificationContent(ctx context.Context, id uint32) error {
	return d.eachSession(d.syncsToClient, func(active *session.Session) error {
		return active.ClearNotification(ctx, id)
	})
}

func (d *Daemon) sendAndroidNotificationAction(ctx context.Context, key string, action int, reply string) error {
	return d.eachSession(nil, func(active *session.Session) error {
		return active.SendAndroidNotificationAction(ctx, key, action, reply)
	})
}

func (d *Daemon) dismissAndroidNotification(ctx context.Context, key string) error {
	return d.eachSession(nil, func(active *session.Session) error {
		return active.DismissAndroidNotification(ctx, key)
	})
}

func (d *Daemon) setNotificationSync(req models.Request, enc *json.Encoder, direction config.NotificationSyncDirection) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, paired := d.store.Device(req.PeerDeviceID); !paired {
		_ = enc.Encode(models.Response{Error: "peer device is not paired"})
		return
	}
	if err := d.store.SetNotificationSync(req.PeerDeviceID, direction); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

func notificationSyncsToHost(direction config.NotificationSyncDirection) bool {
	return direction == config.NotificationSyncBoth || direction == config.NotificationSyncToHost
}

func notificationSyncsToClient(direction config.NotificationSyncDirection) bool {
	return direction == config.NotificationSyncBoth || direction == config.NotificationSyncToClient
}

// notificationSyncsToHost returns the persisted per-device direction under the
// daemon state lock before applying the shared direction predicate.
func (d *Daemon) notificationSyncsToHost(deviceID string) bool {
	d.mu.Lock()
	direction := d.store.NotificationSync(deviceID)
	d.mu.Unlock()
	return notificationSyncsToHost(direction)
}

func (d *Daemon) notificationFiltersGet(_ models.Request, enc *json.Encoder) {
	d.mu.Lock()
	filters := d.store.NotificationFilters()
	d.mu.Unlock()
	_ = enc.Encode(models.Response{Filters: &filters})
}

// notificationFiltersSet validates, persists, and applies new filters to the
// running bridge immediately.
func (d *Daemon) notificationFiltersSet(req models.Request, enc *json.Encoder) {
	if req.Filters == nil {
		_ = enc.Encode(models.Response{Error: "filters are required"})
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.store.SetNotificationFilters(*req.Filters); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if phone := d.platform.PhoneNotifications; phone != nil {
		phone.SetFilters(d.store.NotificationFilters())
	}
	filters := d.store.NotificationFilters()
	_ = enc.Encode(models.Response{Filters: &filters})
}

// ---- Media ------------------------------------------------------------------

func (d *Daemon) mediaList(_ models.Request, enc *json.Encoder) {
	players, err := d.platform.Media.Players()
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{Players: players})
}

func (d *Daemon) mediaActive(_ models.Request, enc *json.Encoder) {
	player, err := d.platform.Media.Active()
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{Player: &player})
}

func (d *Daemon) mediaSetActive(req models.Request, enc *json.Encoder) {
	player, err := d.platform.Media.SetActive(req.BusName)
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{Player: &player})
}

func (d *Daemon) mediaControl(req models.Request, enc *json.Encoder) {
	err := d.platform.Media.Control(session.MediaCommand{Command: req.Command, BusName: req.BusName, OffsetMS: req.OffsetMS, PositionMS: req.PositionMS, Enabled: req.Enabled, LoopStatus: req.LoopStatus, Volume: req.Volume})
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

func (d *Daemon) mediaAuto(_ models.Request, enc *json.Encoder) {
	if err := d.platform.Media.Auto(); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

// ---- System audio -----------------------------------------------------------

func (d *Daemon) audioList(_ models.Request, enc *json.Encoder) {
	devices, err := d.platform.Audio.Devices()
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{AudioDevices: devices})
}

// audioControl applies a system-audio change to req.Device (the default
// output when empty).
func (d *Daemon) audioControl(req models.Request, enc *json.Encoder) {
	var err error
	switch req.Command {
	case "audio-volume":
		err = d.platform.Audio.SetVolume(req.Device, req.Volume)
	case "audio-mute":
		err = d.platform.Audio.SetMuted(req.Device, req.Enabled)
	case "audio-default":
		err = d.platform.Audio.SetDefault(req.Device)
	}
	if err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	_ = enc.Encode(models.Response{})
}

// applyCallMute mutes or unmutes the host's default audio output in response
// to the phone's active-call state. It remembers whether the host was
// already muted before the call so ending the call restores that prior
// state instead of always unmuting - otherwise a device the user had
// deliberately muted would get unmuted out from under them.
func (d *Daemon) applyCallMute(inCall bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	audio := d.platform.Audio
	if inCall {
		if d.audioAutoMuted {
			return nil
		}
		state, err := audio.State()
		if err != nil {
			return err
		}
		d.audioWasMutedBefore = state.Muted
		d.audioAutoMuted = true
		if state.Muted {
			return nil
		}
		return audio.SetMuted("", true)
	}

	if !d.audioAutoMuted {
		return nil
	}
	d.audioAutoMuted = false
	if d.audioWasMutedBefore {
		return nil
	}
	return audio.SetMuted("", false)
}
