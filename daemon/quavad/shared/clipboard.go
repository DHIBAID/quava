// Package shared holds Platform pieces that work the same on more than one
// OS, so each OS package can use them instead of keeping its own copy.
package shared

import (
	"context"

	clip "golang.design/x/clipboard"

	"libquava/clipboard"
	lq "libquava/models"
)

// Clipboard is the system clipboard through golang.design/x/clipboard
// (X11/Wayland, Windows, macOS), watched by libquava's service.
type Clipboard struct {
	service *clipboard.ClipboardService
}

func NewClipboard(onChange func(context.Context, lq.ClipboardContent) error) Clipboard {
	return Clipboard{service: clipboard.NewClipboardService(onChange)}
}

func (c Clipboard) Start(ctx context.Context) error {
	err := c.service.StartClipboardService(ctx)
	if err != nil && err.Error() == "clipboard: service already running" {
		return nil
	}
	return err
}

func (c Clipboard) Stop() { c.service.StopClipboardService() }

func (c Clipboard) Read(ctx context.Context) ([]byte, error) {
	return clip.Read(ctx, clip.FmtText)
}

func (c Clipboard) Write(ctx context.Context, content lq.ClipboardContent) error {
	// Remembered first, so the watcher doesn't send it straight back.
	c.service.RememberContent(content)
	_, err := clip.Write(ctx, clip.FmtText, content.Content)
	return err
}
