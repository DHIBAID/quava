//go:build windows

package windows

import (
	"context"

	quavaft "libquava/file-transfer"
	lq "libquava/models"
	"libquava/session"
	"quavad/common"
)

// unsupported stands in for every required feature Windows has no
// implementation of yet. Replace its use in New one feature at a time.
type unsupported struct{}

// Media.
func (unsupported) Start(context.Context) error             { return common.ErrUnsupported }
func (unsupported) Stop() error                             { return nil }
func (unsupported) Players() ([]lq.MPRISMediaPlayer, error) { return nil, common.ErrUnsupported }
func (unsupported) Active() (lq.MPRISMediaPlayer, error) {
	return lq.MPRISMediaPlayer{}, common.ErrUnsupported
}
func (unsupported) SetActive(string) (lq.MPRISMediaPlayer, error) {
	return lq.MPRISMediaPlayer{}, common.ErrUnsupported
}
func (unsupported) Control(session.MediaCommand) error { return common.ErrUnsupported }
func (unsupported) Auto() error                        { return common.ErrUnsupported }

// Audio.
func (unsupported) State() (lq.SystemAudioState, error) {
	return lq.SystemAudioState{}, common.ErrUnsupported
}
func (unsupported) Devices() ([]lq.AudioOutputDevice, error) { return nil, common.ErrUnsupported }
func (unsupported) SetVolume(string, float64) error          { return common.ErrUnsupported }
func (unsupported) SetMuted(string, bool) error              { return common.ErrUnsupported }
func (unsupported) SetDefault(string) error                  { return common.ErrUnsupported }

// Mounter.
func (unsupported) MountDir(string, string) (string, error) { return "", common.ErrUnsupported }
func (unsupported) CheckParent(string) error                { return common.ErrUnsupported }
func (unsupported) Mount(string, string, *quavaft.Lane) (common.Mount, error) {
	return nil, common.ErrUnsupported
}

// HostFiles.
func (unsupported) Roots() []lq.BrowseEntry               { return nil }
func (unsupported) List(string) ([]lq.BrowseEntry, error) { return nil, common.ErrUnsupported }
func (unsupported) Stat(string) (lq.BrowseEntry, error) {
	return lq.BrowseEntry{}, common.ErrUnsupported
}
func (unsupported) Mkdir(string) error               { return common.ErrUnsupported }
func (unsupported) Delete(string, bool) error        { return common.ErrUnsupported }
func (unsupported) Rename(string, string) error      { return common.ErrUnsupported }
func (unsupported) File(string) (string, error)      { return "", common.ErrUnsupported }
func (unsupported) Directory(string) (string, error) { return "", common.ErrUnsupported }
