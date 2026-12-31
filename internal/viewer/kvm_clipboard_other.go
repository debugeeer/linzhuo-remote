//go:build !windows && !darwin

package viewer

import "context"

type localDesktopClipboard struct{}

func (localDesktopClipboard) Read(context.Context) (string, error) { return "", nil }
func (localDesktopClipboard) Write(context.Context, string) error  { return nil }

func newLocalKVMClipboard() localDesktopClipboard {
	return localDesktopClipboard{}
}
