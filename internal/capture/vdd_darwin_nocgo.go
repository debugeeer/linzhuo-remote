//go:build darwin && !cgo

package capture

import (
	"context"
	"errors"
)

// VirtualDisplayLease is a no-op stub when macOS is built without CGO.
type VirtualDisplayLease = darwinVirtualDisplayLease

var errDarwinVDDRequiresCGO = errors.New("macOS 内置虚拟显示器需要启用 CGO 编译")

func BeginHeadlessSession(context.Context, DisplayModeSpec) (*VirtualDisplayLease, func(), bool) {
	return nil, func() {}, false
}

func VDDStatus() (bool, string)                         { return false, "" }
func NeedsVirtualDisplay() bool                         { return false }
func HasOnlyParsecVirtualDisplay() bool                 { return false }
func InstallVDD(context.Context) error                  { return errDarwinVDDRequiresCGO }
func DownloadVerifiedVDD(context.Context, string) error { return errDarwinVDDRequiresCGO }
func InstallVDDElevated(context.Context, string) error  { return errDarwinVDDRequiresCGO }
func ConfigureVDDResolutions() error                    { return nil }

func AttachVirtualDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
	return nil, errDarwinVDDRequiresCGO
}

func EnsureVirtualDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
	return nil, nil
}

func ResetAndAttachVirtualDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
	return nil, errDarwinVDDRequiresCGO
}

func AttachExtendedDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, int, error) {
	return nil, -1, errDarwinVDDRequiresCGO
}
