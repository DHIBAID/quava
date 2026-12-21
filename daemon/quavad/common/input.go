package common

import (
	"context"
	"encoding/json"
	"time"

	lq "libquava/models"
	"quavad/models"
)

// applyRemoteInput opens the platform's input on demand. A daemon can be
// started before the graphical session is fully ready, so opening it at
// startup would make remote input permanently fail.
func (d *Daemon) applyRemoteInput(ctx context.Context, event lq.RemoteInput) error {
	d.inputMu.Lock()
	if d.input == nil {
		if d.platform.NewInput == nil {
			d.inputMu.Unlock()
			return ErrUnsupported
		}
		input, err := d.platform.NewInput()
		if err != nil {
			d.inputMu.Unlock()
			return err
		}
		d.input = input
	}
	input := d.input
	d.inputMu.Unlock()

	eventCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	d.inputDispatchMu.Lock()
	defer d.inputDispatchMu.Unlock()
	return input.Apply(eventCtx, event)
}

func (d *Daemon) resetRemoteInput() error {
	d.inputMu.Lock()
	input := d.input
	d.inputMu.Unlock()
	if input == nil {
		return nil
	}
	d.inputDispatchMu.Lock()
	defer d.inputDispatchMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return input.Reset(ctx)
}

func (d *Daemon) setInputEnabled(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	if _, paired := d.store.Device(req.PeerDeviceID); !paired {
		d.mu.Unlock()
		_ = enc.Encode(models.Response{Error: "peer device is not paired"})
		return
	}
	managed := d.sessions[req.PeerDeviceID]
	if enabled && (managed == nil || managed.Active == nil) {
		d.mu.Unlock()
		_ = enc.Encode(models.Response{Error: "connect to the peer before enabling remote input"})
		return
	}
	if enabled && d.inputOwner != "" && d.inputOwner != req.PeerDeviceID {
		d.mu.Unlock()
		_ = enc.Encode(models.Response{Error: "remote input is already enabled for another device"})
		return
	}
	if enabled {
		d.inputOwner = req.PeerDeviceID
		d.inputEnabled[req.PeerDeviceID] = true
		d.mu.Unlock()
		_ = enc.Encode(models.Response{})
		return
	}
	d.inputEnabled[req.PeerDeviceID] = false
	wasOwner := d.inputOwner == req.PeerDeviceID
	if wasOwner {
		d.inputOwner = ""
	}
	d.mu.Unlock()
	if wasOwner {
		if err := d.resetRemoteInput(); err != nil {
			_ = enc.Encode(models.Response{Error: err.Error()})
			return
		}
	}
	_ = enc.Encode(models.Response{})
}

// setInputAuto remembers (or forgets) that a paired phone may use remote input
// every time it connects. Turning it on also enables input right away when the
// phone is already connected.
func (d *Daemon) setInputAuto(req models.Request, enc *json.Encoder, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.store.SetInputAuto(req.PeerDeviceID, enabled); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}
	if err := d.store.Save(); err != nil {
		_ = enc.Encode(models.Response{Error: err.Error()})
		return
	}

	if enabled {
		managed := d.sessions[req.PeerDeviceID]
		if managed != nil && managed.Active != nil && (d.inputOwner == "" || d.inputOwner == req.PeerDeviceID) {
			d.inputOwner = req.PeerDeviceID
			d.inputEnabled[req.PeerDeviceID] = true
		}
	}
	_ = enc.Encode(models.Response{})
}
