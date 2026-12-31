//go:build windows || darwin

package viewer

import (
	"context"

	"lanremote/internal/input"
)

type localDesktopClipboard struct{}

func (localDesktopClipboard) Read(ctx context.Context) (string, error) {
	return (*input.Controller)(nil).ClipboardRead(ctx)
}

func (localDesktopClipboard) Write(ctx context.Context, text string) error {
	return (*input.Controller)(nil).ClipboardWrite(ctx, text)
}

func newLocalKVMClipboard() localDesktopClipboard {
	return localDesktopClipboard{}
}
