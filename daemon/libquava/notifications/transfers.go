package notifications

import (
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"libquava/models"

	"github.com/godbus/dbus/v5"
)

// transferActionOpen is the button that opens a received file. The others
// are models.FileTransferAction*, which the callback gets.
const transferActionOpen = "open"

// transferUpdateInterval spaces out progress updates: each one replaces the
// notification, and some servers redraw or re-announce it every time.
const transferUpdateInterval = time.Second

// TransferNotifier shows one desktop notification per file transfer and
// keeps it current: progress with Pause/Resume and Cancel buttons while it
// runs, then how it ended. Button presses go to the action callback.
type TransferNotifier struct {
	conn   *dbus.Conn
	action func(transferID, action string)

	mu       sync.Mutex
	byID     map[string]uint32 // transfer ID -> notification ID
	byLinux  map[uint32]shownTransfer
	lastShow map[string]time.Time
	lastKey  map[string]string // what was last shown, to skip identical updates
}

type shownTransfer struct {
	transferID string
	path       string
}

func NewTransferNotifier(action func(transferID, action string)) (*TransferNotifier, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("notifications: connect to session bus: %w", err)
	}
	n := &TransferNotifier{
		conn:     conn,
		action:   action,
		byID:     make(map[string]uint32),
		byLinux:  make(map[uint32]shownTransfer),
		lastShow: make(map[string]time.Time),
		lastKey:  make(map[string]string),
	}

	matches := [][]dbus.MatchOption{
		{dbus.WithMatchInterface("org.freedesktop.Notifications"), dbus.WithMatchMember("ActionInvoked")},
		{dbus.WithMatchInterface("org.freedesktop.Notifications"), dbus.WithMatchMember("NotificationClosed")},
	}
	for i, match := range matches {
		if err := conn.AddMatchSignal(match...); err != nil {
			for _, registered := range matches[:i] {
				_ = conn.RemoveMatchSignal(registered...)
			}
			_ = conn.Close()
			return nil, fmt.Errorf("notifications: subscribe to signal: %w", err)
		}
	}
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	go n.watch(signals)
	return n, nil
}

// Update shows the transfer's current state. Progress-only changes are
// rate-limited; starting, pausing, resuming and ending always show.
func (n *TransferNotifier) Update(t models.FileTransfer) {
	if n == nil {
		return
	}
	summary, body, actions, urgency := describeTransfer(t)
	key := fmt.Sprintf("%s|%v|%s", t.State, t.Paused, t.PausedBy)

	n.mu.Lock()
	replaces := n.byID[t.ID]
	stateChanged := n.lastKey[t.ID] != key
	if !stateChanged && time.Since(n.lastShow[t.ID]) < transferUpdateInterval {
		n.mu.Unlock()
		return
	}
	n.lastShow[t.ID] = time.Now()
	n.lastKey[t.ID] = key
	n.mu.Unlock()

	hints := map[string]dbus.Variant{
		// Never forward these to the phone, which shows its own.
		"x-quava-android": dbus.MakeVariant(true),
		"urgency":         dbus.MakeVariant(urgency),
		"category":        dbus.MakeVariant("transfer"),
	}
	expire := int32(-1)
	if !t.Finished() {
		hints["value"] = dbus.MakeVariant(int32(percent(t.Bytes, t.Size)))
		hints["suppress-sound"] = dbus.MakeVariant(true)
		// Keep it in the tray while it is moving, so the buttons stay reachable.
		hints["resident"] = dbus.MakeVariant(true)
		expire = 0
	} else if !stateChanged {
		return
	}

	var id uint32
	call := n.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").Call(
		"org.freedesktop.Notifications.Notify", 0,
		"Quava", replaces, "folder-download", summary, body, actions, hints, expire)
	if call.Err != nil {
		log.Printf("notifications: show transfer %s: %v", t.ID, call.Err)
		return
	}
	if err := call.Store(&id); err != nil {
		return
	}

	// The close signal for these IDs must not reach the phone either.
	androidOriginIDs.Lock()
	androidOriginIDs.ids[id] = struct{}{}
	androidOriginIDs.Unlock()

	n.mu.Lock()
	if replaces != 0 && replaces != id {
		delete(n.byLinux, replaces)
	}
	n.byID[t.ID] = id
	n.byLinux[id] = shownTransfer{transferID: t.ID, path: t.Path}
	if t.Finished() {
		// Nothing will update it again; keep the button mapping until it closes.
		delete(n.byID, t.ID)
		delete(n.lastShow, t.ID)
		delete(n.lastKey, t.ID)
	}
	n.mu.Unlock()
}

func describeTransfer(t models.FileTransfer) (summary, body string, actions []string, urgency byte) {
	sending := t.Direction == models.FileTransferSend
	peer := t.PeerName
	if peer == "" {
		peer = "your phone"
	}
	progress := fmt.Sprintf("%s of %s", formatBytes(t.Bytes), formatBytes(t.Size))

	switch t.State {
	case models.FileTransferActive:
		if sending {
			summary = fmt.Sprintf("Sending %s to %s", t.Name, peer)
		} else {
			summary = fmt.Sprintf("Receiving %s from %s", t.Name, peer)
		}
		switch {
		case t.Paused && t.PausedBy == models.FileTransferPausedPeer:
			body = "Paused on " + peer + " · " + progress
		case t.Paused:
			body = "Paused · " + progress
		default:
			body = fmt.Sprintf("%s · %d%%", progress, percent(t.Bytes, t.Size))
			if t.Rate > 0 {
				body += " · " + formatBytes(t.Rate) + "/s"
			}
		}
		if t.Paused {
			actions = []string{models.FileTransferActionResume, "Resume"}
		} else {
			actions = []string{models.FileTransferActionPause, "Pause"}
		}
		actions = append(actions, models.FileTransferActionCancel, "Cancel")
		return summary, body, actions, 0

	case models.FileTransferDone:
		if sending {
			return "Sent " + t.Name, "Sent to " + peer, nil, 1
		}
		if t.Path != "" {
			actions = []string{"default", "Open", transferActionOpen, "Open"}
			body = "Saved to " + filepath.Dir(t.Path)
		}
		return "Received " + t.Name, body, actions, 1

	case models.FileTransferCancelled:
		return "Cancelled " + t.Name, sentenceCase(t.Error), nil, 1

	default:
		verb := "receive"
		if sending {
			verb = "send"
		}
		return fmt.Sprintf("Couldn't %s %s", verb, t.Name), sentenceCase(t.Error), nil, 1
	}
}

func (n *TransferNotifier) watch(signals <-chan *dbus.Signal) {
	for signal := range signals {
		if signal == nil || len(signal.Body) == 0 {
			continue
		}
		id, ok := signal.Body[0].(uint32)
		if !ok {
			continue
		}
		n.mu.Lock()
		shown, found := n.byLinux[id]
		if found && signal.Name == "org.freedesktop.Notifications.NotificationClosed" {
			delete(n.byLinux, id)
			// The closed ID can't be replaced any more: the next update
			// shows a new notification, unless a newer one took over.
			if n.byID[shown.transferID] == id {
				delete(n.byID, shown.transferID)
			}
		}
		n.mu.Unlock()
		if !found || signal.Name != "org.freedesktop.Notifications.ActionInvoked" || len(signal.Body) < 2 {
			continue
		}
		name, _ := signal.Body[1].(string)
		switch name {
		case "default", transferActionOpen:
			if shown.path != "" {
				cmd := exec.Command("xdg-open", shown.path)
				if err := cmd.Start(); err != nil {
					log.Printf("notifications: open %s: %v", shown.path, err)
				} else {
					go func() { _ = cmd.Wait() }() // reap it
				}
			}
		case models.FileTransferActionPause, models.FileTransferActionResume, models.FileTransferActionCancel:
			if n.action != nil {
				go n.action(shown.transferID, name)
			}
		}
	}
}

func (n *TransferNotifier) Close() error {
	if n == nil || n.conn == nil {
		return nil
	}
	return n.conn.Close()
}

func percent(done, total int64) int {
	if total <= 0 {
		return 0
	}
	p := int(done * 100 / total)
	if p > 100 {
		return 100
	}
	return p
}

// formatBytes matches the desktop app's formatSize: decimal units.
func formatBytes(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d bytes", n)
	}
	value := float64(n)
	units := []string{"kB", "MB", "GB", "TB"}
	unit := -1
	for value >= 1000 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

func sentenceCase(s string) string {
	if s == "" {
		return s
	}
	if s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-'a'+'A') + s[1:]
	}
	return s
}
