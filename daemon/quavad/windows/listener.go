//go:build windows

package windows

import (
	"errors"
	"net"
	"os"
	"path/filepath"

	"quavad/models"
)

// listen opens the control socket in the config folder, as on Linux:
// Windows 10 1803 and later have AF_UNIX sockets, so the CLI dials the same
// path on both. The socket file takes the folder's permissions; the config
// folder is under %AppData%, which only this user can open.
func listen(configDir string) (net.Listener, func(), error) {
	path := filepath.Join(configDir, models.ControlSocketName)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}

	return listener, func() {
		_ = listener.Close()
		_ = os.Remove(path)
	}, nil
}
