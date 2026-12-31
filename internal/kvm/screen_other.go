//go:build !windows && !(darwin && cgo)

package kvm

import "lanremote/internal/capture"

// VirtualScreenBounds returns the active display bounds on non-Windows hosts
// using the capture package, falling back to 1920x1080 when unavailable.
func VirtualScreenBounds() ScreenBounds {
	displays := capture.ListDisplays()
	if len(displays) > 0 {
		for _, d := range displays {
			if d.Primary && d.Width > 0 && d.Height > 0 {
				return ScreenBounds{
					Left:   d.Left,
					Top:    d.Top,
					Width:  d.Width,
					Height: d.Height,
				}
			}
		}
		if d := displays[0]; d.Width > 0 && d.Height > 0 {
			return ScreenBounds{
				Left:   d.Left,
				Top:    d.Top,
				Width:  d.Width,
				Height: d.Height,
			}
		}
	}
	if w, h, _ := capture.PrimaryDisplayInfo(); w > 0 && h > 0 {
		return ScreenBounds{Width: w, Height: h}
	}
	return ScreenBounds{Width: 1920, Height: 1080}
}

// CursorPosition is not needed on non-Windows platforms where controller hooks
// are disabled.
func CursorPosition() (int, int, bool) { return 0, 0, false }

// SetCursorPosition is a no-op on non-Windows platforms.
func SetCursorPosition(_, _ int) bool { return false }
