//go:build linux

// Package linux is quavad's Linux platform: the common.Platform built from
// libquava's D-Bus, MPRIS, PipeWire/PulseAudio, uinput and FUSE code, with a
// control socket that systemd can hand over.
package linux

import (
	"log"
	"path/filepath"

	"libquava/config"
	"libquava/notifications"
	quavassh "libquava/ssh"
	"quavad/common"
	"quavad/shared"
)

// New builds the Linux platform. A feature this session can't offer is left
// out and logged; the daemon runs without it.
func New(store *config.Store, hooks common.Hooks) common.Platform {
	p := common.Platform{
		Listen:            listen,
		Clipboard:         shared.NewClipboard(hooks.ClipboardChanged),
		HostNotifications: hostNotifications{notifications.NewDBusNotificationWatcher(hooks.HostNotification, hooks.HostNotificationClosed)},
		NewInput:          newInput,
		Media:             mpris{},
		Audio:             audio{},
		Mounter:           fuseMounter{},
		HostFiles:         hostFiles{},
	}

	if service, err := quavassh.NewService(filepath.Join(store.Dir(), "ssh_host_key")); err != nil {
		log.Printf("ssh: service unavailable: %v", err)
	} else {
		p.SSH = service
	}

	if notifier, err := notifications.NewTransferNotifier(hooks.TransferAction); err != nil {
		log.Printf("file transfer: desktop notifications unavailable: %v", err)
	} else {
		p.TransferNotifier = notifier
	}

	if bridge, err := notifications.NewAndroidNotificationBridge(hooks.PhoneNotificationAction, hooks.PhoneNotificationDismissed); err != nil {
		log.Printf("notifications: Android notification bridge failed: %v", err)
	} else {
		p.PhoneNotifications = bridge
	}

	return p
}

// Compile-time checks that every piece fits the interface it fills.
var (
	_ common.Clipboard          = shared.Clipboard{}
	_ common.HostNotifications  = hostNotifications{}
	_ common.PhoneNotifications = (*notifications.AndroidNotificationBridge)(nil)
	_ common.TransferNotifier   = (*notifications.TransferNotifier)(nil)
	_ common.SSH                = (*quavassh.Service)(nil)
	_ common.Media              = mpris{}
	_ common.Audio              = audio{}
	_ common.Mounter            = fuseMounter{}
	_ common.Mount              = phoneMount{}
	_ common.HostFiles          = hostFiles{}
)
