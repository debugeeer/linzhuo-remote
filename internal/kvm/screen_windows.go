//go:build windows

package kvm

import (
	"syscall"
	"unsafe"
)

const (
	smCXScreen        = 0
	smCYScreen        = 1
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
)

var (
	screenUser32     = syscall.NewLazyDLL("user32.dll")
	procGetSysMetric = screenUser32.NewProc("GetSystemMetrics")
	procGetCursorPos = screenUser32.NewProc("GetCursorPos")
	procSetCursorPos = screenUser32.NewProc("SetCursorPos")
)

type winPoint struct {
	X int32
	Y int32
}

// VirtualScreenBounds queries the full Windows virtual desktop rectangle across
// all attached monitors.
func VirtualScreenBounds() ScreenBounds {
	if procGetSysMetric.Find() != nil {
		return ScreenBounds{Width: 1920, Height: 1080}
	}
	left := int(int32(getSystemMetric(smXVirtualScreen)))
	top := int(int32(getSystemMetric(smYVirtualScreen)))
	width := int(int32(getSystemMetric(smCXVirtualScreen)))
	height := int(int32(getSystemMetric(smCYVirtualScreen)))
	if width <= 0 || height <= 0 {
		left, top = 0, 0
		width = int(int32(getSystemMetric(smCXScreen)))
		height = int(int32(getSystemMetric(smCYScreen)))
	}
	if width <= 0 || height <= 0 {
		return ScreenBounds{Width: 1920, Height: 1080}
	}
	return ScreenBounds{
		Left:   left,
		Top:    top,
		Width:  width,
		Height: height,
	}
}

func getSystemMetric(index uintptr) uintptr {
	r, _, _ := procGetSysMetric.Call(index)
	return r
}

// CursorPosition returns the current global Windows cursor position in desktop coordinates.
func CursorPosition() (int, int, bool) {
	if procGetCursorPos.Find() != nil {
		return 0, 0, false
	}
	var pt winPoint
	ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if ok == 0 {
		return 0, 0, false
	}
	return int(pt.X), int(pt.Y), true
}

// SetCursorPosition moves the local Windows cursor to (x, y) in desktop coordinates.
func SetCursorPosition(x, y int) bool {
	if procSetCursorPos.Find() != nil {
		return false
	}
	ok, _, _ := procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y)))
	return ok != 0
}
