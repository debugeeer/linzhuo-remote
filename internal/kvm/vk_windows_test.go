//go:build windows

package kvm

import "testing"

func TestWinKeyToDOMCode(t *testing.T) {
	cases := []struct {
		name     string
		vk       uint32
		scan     uint32
		flags    uint32
		wantCode string
	}{
		{"KeyA by scan", 0x41, 0x1e, 0, "KeyA"},
		{"Digit5 by scan", 0x35, 0x06, 0, "Digit5"},
		{"Enter standard", 0x0d, 0x1c, 0, "Enter"},
		{"NumpadEnter extended", 0x0d, 0x1c, llkhfExtended, "NumpadEnter"},
		{"ArrowUp extended", 0x26, 0x48, llkhfExtended, "ArrowUp"},
		{"Numpad8 non-extended", 0x68, 0x48, 0, "Numpad8"},
		{"Home extended", 0x24, 0x47, llkhfExtended, "Home"},
		{"Delete extended", 0x2e, 0x53, llkhfExtended, "Delete"},
		{"Pause special vk", 0x13, 0x45, 0, "Pause"},
		{"PrintScreen special vk", 0x2c, 0x37, llkhfExtended, "PrintScreen"},
		{"NumLock special vk", 0x90, 0x45, llkhfExtended, "NumLock"},
		{"ShiftLeft", 0xa0, 0x2a, 0, "ShiftLeft"},
		{"ShiftRight", 0xa1, 0x36, 0, "ShiftRight"},
		{"ControlLeft", 0xa2, 0x1d, 0, "ControlLeft"},
		{"ControlRight", 0xa3, 0x1d, llkhfExtended, "ControlRight"},
		{"AltLeft", 0xa4, 0x38, 0, "AltLeft"},
		{"AltRight", 0xa5, 0x38, llkhfExtended, "AltRight"},
		{"MetaLeft", 0x5b, 0x5b, llkhfExtended, "MetaLeft"},
		{"Escape fallback scan=0", 0x1b, 0, 0, "Escape"},
		{"F12 fallback scan=0", 0x7b, 0, 0, "F12"},
		{"Semicolon fallback scan=0", 0xba, 0, 0, "Semicolon"},
		{"Unknown key", 0xff, 0, 0, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WinKeyToDOMCode(tc.vk, tc.scan, tc.flags); got != tc.wantCode {
				t.Fatalf("WinKeyToDOMCode(0x%x, 0x%x, 0x%x) = %q, want %q", tc.vk, tc.scan, tc.flags, got, tc.wantCode)
			}
		})
	}
}
