//go:build linux

package linux

import (
	"context"

	"libquava/media"
	lq "libquava/models"
	"libquava/session"
)

// mpris controls media players over MPRIS.
type mpris struct{}

func (mpris) Start(ctx context.Context) error            { return session.StartMedia(ctx) }
func (mpris) Stop() error                                { return session.StopMedia() }
func (mpris) Players() ([]lq.MPRISMediaPlayer, error)    { return session.ListMediaPlayers() }
func (mpris) Active() (lq.MPRISMediaPlayer, error)       { return session.ActiveMediaPlayer() }
func (mpris) Control(command session.MediaCommand) error { return session.ControlMedia(command) }
func (mpris) Auto() error                                { return session.UseAutomaticMediaPlayer() }

func (mpris) SetActive(busName string) (lq.MPRISMediaPlayer, error) {
	return session.SetActiveMediaPlayer(busName)
}

// audio controls outputs through PipeWire (wpctl) or PulseAudio (pactl).
type audio struct{}

func (audio) State() (lq.SystemAudioState, error)      { return media.SystemAudioState() }
func (audio) Devices() ([]lq.AudioOutputDevice, error) { return media.ListAudioOutputDevices() }
func (audio) SetMuted(device string, muted bool) error {
	return media.SetOutputDeviceMuted(device, muted)
}
func (audio) SetDefault(device string) error { return media.SetDefaultOutputDevice(device) }

func (audio) SetVolume(device string, volume float64) error {
	return media.SetOutputDeviceVolume(device, volume)
}
