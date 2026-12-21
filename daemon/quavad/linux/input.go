//go:build linux

package linux

import (
	"libquava/inputs"
	"quavad/common"
)

// newInput opens uinput, or the X11/Wayland backend libquava picks.
func newInput() (common.Input, error) {
	emulator, err := inputs.New()
	if err != nil {
		return nil, err
	}
	return emulator, nil
}
