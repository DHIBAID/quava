//go:build linux

package linux

import (
	"context"

	clip "golang.design/x/clipboard"

	"libquava/clipboard"
	lq "libquava/models"
)

// x11Clipboard is the X11/Wayland clipboard, watched by libquava's service.
type x11Clipboard struct {
	service *clipboard.ClipboardService
}

func newClipboard(onChange func(context.Context, lq.ClipboardContent) error) x11Clipboard {
	return x11Clipboard{service: clipboard.NewClipboardService(onChange)}
}

func (c x11Clipboard) Start(ctx context.Context) error {
	err := c.service.StartClipboardService(ctx)
	if err != nil && err.Error() == "clipboard: service already running" {
		return nil
	}
	return err
}

func (c x11Clipboard) Stop() { c.service.StopClipboardService() }

func (c x11Clipboard) Read(ctx context.Context) ([]byte, error) {
	return clip.Read(ctx, clip.FmtText)
}

func (c x11Clipboard) Write(ctx context.Context, content lq.ClipboardContent) error {
	// Remembered first, so the watcher doesn't send it straight back.
	c.service.RememberContent(content)
	_, err := clip.Write(ctx, clip.FmtText, content.Content)
	return err
}
