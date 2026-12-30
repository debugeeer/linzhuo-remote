//go:build linux

package capture

import "errors"

// SupportsResolutionSwitch reports false on Linux (Wayland portals own monitor
// selection and scaling; X11 resolution switching is not enabled yet).
func SupportsResolutionSwitch() bool { return false }

// ListDisplays reports the current Linux desktop screen.
func ListDisplays() []DisplayInfo {
	w, h, _ := PrimaryDisplayInfo()
	if w <= 0 || h <= 0 {
		return nil
	}
	return []DisplayInfo{{
		ID:      "0",
		Name:    "显示器 1（主屏）",
		Primary: true,
		Width:   w,
		Height:  h,
		Hz:      60,
		Scale:   1.0,
	}}
}

// DisplayBoundsByID returns the default screen bounds on Linux.
func DisplayBoundsByID(id string) (DisplayBounds, bool) {
	if id != "" && id != "0" {
		return DisplayBounds{}, false
	}
	w, h, _ := PrimaryDisplayInfo()
	if w <= 0 || h <= 0 {
		return DisplayBounds{}, false
	}
	return DisplayBounds{Width: w, Height: h}, true
}

// SetDisplayMode is currently unsupported on Linux.
func SetDisplayMode(string, DisplayModeSpec) (DisplayModeSpec, error) {
	return DisplayModeSpec{}, errors.New("Linux 暂不支持远程切换物理分辨率")
}
