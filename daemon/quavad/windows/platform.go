//go:build windows

// Package windows is quavad's Windows platform. It is a sample so far: the
// control socket and clipboard sync work; every other feature reports
// common.ErrUnsupported or is left out.
package windows

import (
	"libquava/config"
	"quavad/common"
	"quavad/shared"
)

// New builds the Windows platform.
func New(_ *config.Store, hooks common.Hooks) common.Platform {
	return common.Platform{
		Listen:    listen,
		Clipboard: shared.NewClipboard(hooks.ClipboardChanged),
		Media:     unsupported{},
		Audio:     unsupported{},
		Mounter:   unsupported{},
		HostFiles: unsupported{},
	}
}

// Compile-time checks that every piece fits the interface it fills.
var (
	_ common.Clipboard = shared.Clipboard{}
	_ common.Media     = unsupported{}
	_ common.Audio     = unsupported{}
	_ common.Mounter   = unsupported{}
	_ common.HostFiles = unsupported{}
)
