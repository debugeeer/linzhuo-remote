//go:build windows || darwin

package viewer

import (
	"context"

	"lanremote/internal/input"
	"lanremote/internal/kvm"
)

type localDesktopClipboard struct{}

var _ kvm.ImageClipboardProvider = localDesktopClipboard{}

func (localDesktopClipboard) Read(ctx context.Context) (string, error) {
	return (*input.Controller)(nil).ClipboardRead(ctx)
}

func (localDesktopClipboard) Write(ctx context.Context, text string) error {
	return (*input.Controller)(nil).ClipboardWrite(ctx, text)
}

func (localDesktopClipboard) ReadImage(ctx context.Context) ([]byte, error) {
	return (*input.Controller)(nil).ClipboardReadImage(ctx)
}

func (localDesktopClipboard) WriteImage(ctx context.Context, png []byte) error {
	return (*input.Controller)(nil).ClipboardWriteImage(ctx, png)
}

func newLocalKVMClipboard() localDesktopClipboard {
	return localDesktopClipboard{}
}
