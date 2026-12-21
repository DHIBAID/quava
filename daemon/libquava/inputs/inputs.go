// Package inputs injects the phone's keyboard and pointer events. Only Linux
// (uinput) has an implementation: New exists in Linux builds only.
package inputs

import (
	"context"

	"libquava/models"
)

type Backend string

const (
	BackendX11     Backend = "x11"
	BackendWayland Backend = "wayland"
)

// Emulator applies validated Android input events. On Linux it uses uinput.
// The backend constants remain for compatibility with callers; input is now
// injected through kernel virtual devices and is compositor-independent.
type Emulator interface {
	Apply(context.Context, models.RemoteInput) error
	Reset(context.Context) error
	Close() error
}
