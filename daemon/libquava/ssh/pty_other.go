//go:build !linux

package ssh

import (
	"fmt"

	"golang.org/x/crypto/ssh"
)

// runPTYShell has no implementation outside Linux yet (Windows needs
// ConPTY), so an interactive shell is refused with a message.
func runPTYShell(channel ssh.Channel, _ <-chan *ssh.Request, _ ptyRequest) {
	_, _ = fmt.Fprintln(channel, "Interactive shells are not supported on this computer yet.")
}
