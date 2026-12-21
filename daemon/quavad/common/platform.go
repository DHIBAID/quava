package common

import (
	"context"
	"errors"
	"io"
	"net"

	quavaft "libquava/file-transfer"
	lq "libquava/models"
	"libquava/session"
)

// ErrUnsupported is what a feature reports when this platform has none.
var ErrUnsupported = errors.New("not supported on this platform")

// Platform is everything the daemon needs from the operating system. Each OS
// builds one in its own package (quavad/linux, ...) from the daemon's Hooks;
// nothing in this package calls the OS directly.
//
// Fields marked optional may be nil when the feature is unavailable on this
// machine or OS. The others are required: a platform without the feature
// supplies an implementation that returns ErrUnsupported.
type Platform struct {
	// Listen opens the control socket the CLI talks to. release closes it,
	// removing anything it left on disk.
	Listen func(configDir string) (listener net.Listener, release func(), err error)

	Clipboard          Clipboard          // optional
	HostNotifications  HostNotifications  // optional
	PhoneNotifications PhoneNotifications // optional
	TransferNotifier   TransferNotifier   // optional
	SSH                SSH                // optional

	// NewInput opens remote input on first use: the graphical session may not
	// be ready yet when the daemon starts. Optional.
	NewInput func() (Input, error)

	Media     Media
	Audio     Audio
	Mounter   Mounter
	HostFiles HostFiles
}

// Hooks are the daemon's callbacks for events the platform notices.
type Hooks struct {
	ClipboardChanged           func(ctx context.Context, content lq.ClipboardContent) error
	HostNotification           func(ctx context.Context, content lq.NotificationContent) error
	HostNotificationClosed     func(ctx context.Context, id uint32) error
	PhoneNotificationAction    func(ctx context.Context, key string, action int, reply string) error
	PhoneNotificationDismissed func(ctx context.Context, key string) error
	TransferAction             func(transferID, action string)
}

// Clipboard is the host's clipboard.
type Clipboard interface {
	// Start watches for copies, reported through Hooks.ClipboardChanged.
	// Starting a clipboard already being watched is not an error.
	Start(ctx context.Context) error
	// Stop ends the watching; Read and Write still work.
	Stop()
	Read(ctx context.Context) ([]byte, error)
	// Write puts the phone's content on the clipboard without echoing it back.
	Write(ctx context.Context, content lq.ClipboardContent) error
}

// HostNotifications watches the desktop's own notifications, reported
// through Hooks.HostNotification and Hooks.HostNotificationClosed.
type HostNotifications interface {
	Start(ctx context.Context) error
	Stop() error
}

// PhoneNotifications shows the phone's notifications on the desktop. Their
// buttons are reported through Hooks.PhoneNotificationAction and
// Hooks.PhoneNotificationDismissed.
type PhoneNotifications interface {
	Show(ctx context.Context, notification lq.AndroidNotificationContent) error
	SetFilters(filters lq.NotificationFilters)
	Close() error
}

// TransferNotifier shows file-transfer progress on the desktop. Its buttons
// are reported through Hooks.TransferAction.
type TransferNotifier interface {
	Update(transfer lq.FileTransfer)
	Close() error
}

// SSH gives the phone a shell on this computer.
type SSH interface {
	OpenTunnel(ctx context.Context, clientPublicKey []byte) (io.ReadWriteCloser, [32]byte, error)
}

// Input injects the phone's keyboard and pointer events.
type Input interface {
	Apply(ctx context.Context, event lq.RemoteInput) error
	Reset(ctx context.Context) error
}

// Media controls the desktop's media players.
type Media interface {
	Start(ctx context.Context) error
	Stop() error
	Players() ([]lq.MPRISMediaPlayer, error)
	Active() (lq.MPRISMediaPlayer, error)
	SetActive(busName string) (lq.MPRISMediaPlayer, error)
	Control(command session.MediaCommand) error
	Auto() error
}

// Audio controls the system's audio outputs. An empty device name means the
// default output.
type Audio interface {
	State() (lq.SystemAudioState, error)
	Devices() ([]lq.AudioOutputDevice, error)
	SetVolume(device string, volume float64) error
	SetMuted(device string, muted bool) error
	SetDefault(device string) error
}

// Mounter shows a phone's shared folders as a folder on this computer.
type Mounter interface {
	// MountDir is the folder a phone with this name is mounted at under parent.
	MountDir(parent, phoneName string) (string, error)
	// CheckParent reports whether phones can be mounted under dir.
	CheckParent(dir string) error
	Mount(dir, phoneName string, files *quavaft.Lane) (Mount, error)
}

// Mount is one mounted phone.
type Mount interface {
	Dir() string
	Unmount() error
}

// HostFiles is this computer's files, as the phone's explorer sees them.
type HostFiles interface {
	Roots() []lq.BrowseEntry
	List(path string) ([]lq.BrowseEntry, error)
	Stat(path string) (lq.BrowseEntry, error)
	Mkdir(path string) error
	Delete(path string, recursive bool) error
	Rename(path, target string) error
	// File is the local path of a file the phone asked to pull.
	File(path string) (string, error)
	// Directory is the local folder an upload into path lands in.
	Directory(path string) (string, error)
}
