//go:build !windows && !darwin

package capture

import (
	"context"
	"errors"
)

// VirtualDisplayLease is a no-op stub on platforms without virtual display support.
type VirtualDisplayLease struct {
	Width     int
	Height    int
	Hz        int
	DisplayID uint32
}

func (l *VirtualDisplayLease) Close()   {}
func (l *VirtualDisplayLease) Release() { l.Close() }

func BeginHeadlessSession(context.Context, DisplayModeSpec) (*VirtualDisplayLease, func(), bool) {
	return nil, func() {}, false
}

func VDDStatus() (bool, string)                         { return false, "" }
func NeedsVirtualDisplay() bool                         { return false }
func HasOnlyParsecVirtualDisplay() bool                 { return false }
func InstallVDD(context.Context) error                  { return errors.New("仅 Windows 支持虚拟显示器驱动") }
func DownloadVerifiedVDD(context.Context, string) error { return errors.New("仅 Windows 支持虚拟显示器驱动") }
func InstallVDDElevated(context.Context, string) error  { return errors.New("仅 Windows 支持虚拟显示器驱动") }
func ConfigureVDDResolutions() error                    { return nil }
func AttachVirtualDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
	return nil, errors.New("仅 Windows 支持虚拟显示器驱动")
}
func EnsureVirtualDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
	return nil, nil
}
func ResetAndAttachVirtualDisplay(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
	return nil, errors.New("仅 Windows 支持虚拟显示器驱动")
}
