//go:build linux

package linux

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"quavad/models"
)

// listen opens the control socket in the config folder, or takes the one
// systemd already bound: keeping the socket owned by systemd lets a CLI
// connection start the daemon.
func listen(configDir string) (net.Listener, func(), error) {
	listener, socketActivated, err := systemdListener()
	if err != nil {
		return nil, nil, err
	}
	if socketActivated {
		return listener, func() { _ = listener.Close() }, nil
	}

	path := filepath.Join(configDir, models.ControlSocketName)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	listener, err = net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}

	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, nil, err
	}

	return listener, func() {
		_ = listener.Close()
		_ = os.Remove(path)
	}, nil
}

// systemdListener is the listener systemd passed as file descriptor 3, if
// it started the daemon through quavad.socket.
func systemdListener() (net.Listener, bool, error) {
	fds, err := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	if err != nil || fds == 0 {
		// Not started by systemd (the variable is unset or not a number); the
		// caller opens the socket itself.
		return nil, false, nil //nolint:nilerr
	}

	pid, err := strconv.Atoi(os.Getenv("LISTEN_PID"))
	if err != nil || pid != os.Getpid() || fds != 1 {
		return nil, false, errors.New("invalid systemd socket activation environment")
	}

	file := os.NewFile(uintptr(3), "quavad.socket")
	listener, err := net.FileListener(file)
	_ = file.Close()

	if err != nil {
		return nil, false, fmt.Errorf("use systemd socket: %w", err)
	}

	return listener, true, nil
}
