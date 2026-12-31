package kvm

import (
	"reflect"
	"testing"
)

func TestMacKeyCodeToDOMCoverage(t *testing.T) {
	cases := []struct {
		vk   uint16
		want string
	}{
		// All 26 ANSI letters
		{0x00, "KeyA"}, {0x0b, "KeyB"}, {0x08, "KeyC"}, {0x02, "KeyD"},
		{0x0e, "KeyE"}, {0x03, "KeyF"}, {0x05, "KeyG"}, {0x04, "KeyH"},
		{0x22, "KeyI"}, {0x26, "KeyJ"}, {0x28, "KeyK"}, {0x25, "KeyL"},
		{0x2e, "KeyM"}, {0x2d, "KeyN"}, {0x1f, "KeyO"}, {0x23, "KeyP"},
		{0x0c, "KeyQ"}, {0x0f, "KeyR"}, {0x01, "KeyS"}, {0x11, "KeyT"},
		{0x20, "KeyU"}, {0x09, "KeyV"}, {0x0d, "KeyW"}, {0x07, "KeyX"},
		{0x10, "KeyY"}, {0x06, "KeyZ"},

		// Digits 0..9
		{0x1d, "Digit0"}, {0x12, "Digit1"}, {0x13, "Digit2"}, {0x14, "Digit3"},
		{0x15, "Digit4"}, {0x17, "Digit5"}, {0x16, "Digit6"}, {0x1a, "Digit7"},
		{0x1c, "Digit8"}, {0x19, "Digit9"},

		// Symbols
		{0x1b, "Minus"}, {0x18, "Equal"}, {0x21, "BracketLeft"}, {0x1e, "BracketRight"},
		{0x2a, "Backslash"}, {0x29, "Semicolon"}, {0x27, "Quote"}, {0x2b, "Comma"},
		{0x2f, "Period"}, {0x2c, "Slash"}, {0x32, "Backquote"}, {0x0a, "IntlBackslash"},

		// Editing & navigation
		{0x24, "Enter"}, {0x30, "Tab"}, {0x31, "Space"}, {0x33, "Backspace"},
		{0x35, "Escape"}, {0x75, "Delete"}, {0x72, "Insert"}, {0x73, "Home"},
		{0x77, "End"}, {0x74, "PageUp"}, {0x79, "PageDown"},
		{0x7e, "ArrowUp"}, {0x7d, "ArrowDown"}, {0x7b, "ArrowLeft"}, {0x7c, "ArrowRight"},

		// Function keys F1..F12
		{0x7a, "F1"}, {0x78, "F2"}, {0x63, "F3"}, {0x76, "F4"},
		{0x60, "F5"}, {0x61, "F6"}, {0x62, "F7"}, {0x64, "F8"},
		{0x65, "F9"}, {0x6d, "F10"}, {0x67, "F11"}, {0x6f, "F12"},

		// Numpad
		{0x52, "Numpad0"}, {0x53, "Numpad1"}, {0x54, "Numpad2"}, {0x55, "Numpad3"},
		{0x56, "Numpad4"}, {0x57, "Numpad5"}, {0x58, "Numpad6"}, {0x59, "Numpad7"},
		{0x5b, "Numpad8"}, {0x5c, "Numpad9"},
		{0x41, "NumpadDecimal"}, {0x43, "NumpadMultiply"}, {0x45, "NumpadAdd"},
		{0x4b, "NumpadDivide"}, {0x4c, "NumpadEnter"}, {0x4e, "NumpadSubtract"},
		{0x51, "NumpadEqual"}, {0x47, "NumLock"},

		// Modifiers
		{0x37, "MetaLeft"}, {0x36, "MetaRight"},
		{0x38, "ShiftLeft"}, {0x3c, "ShiftRight"},
		{0x3a, "AltLeft"}, {0x3d, "AltRight"},
		{0x3b, "ControlLeft"}, {0x3e, "ControlRight"},
		{0x39, "CapsLock"},

		// Unknown / Fn key
		{0x3f, ""},
		{0xff, ""},
	}

	for _, tc := range cases {
		if got := MacKeyCodeToDOM(tc.vk); got != tc.want {
			t.Errorf("MacKeyCodeToDOM(0x%02x) = %q, want %q", tc.vk, got, tc.want)
		}
	}
}

func TestMacFlagsTrackerLeftRightSimultaneousAndReconcile(t *testing.T) {
	var tr MacFlagsTracker
	tr.Init(0)

	// Press Left Shift -> ShiftLeft down
	got := tr.HandleFlagsChanged(macVKLeftShift, MacFlagShift|MacFlagDevLeftShift)
	want := []MacKeyEvent{{Code: "ShiftLeft", Down: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("press LShift = %+v, want %+v", got, want)
	}

	// Press Right Shift while holding Left Shift -> ShiftRight down
	got = tr.HandleFlagsChanged(macVKRightShift, MacFlagShift|MacFlagDevLeftShift|MacFlagDevRightShift)
	want = []MacKeyEvent{{Code: "ShiftRight", Down: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("press RShift = %+v, want %+v", got, want)
	}

	// Release Left Shift while still holding Right Shift -> ShiftLeft up (even though MacFlagShift remains 1)
	got = tr.HandleFlagsChanged(macVKLeftShift, MacFlagShift|MacFlagDevRightShift)
	want = []MacKeyEvent{{Code: "ShiftLeft", Down: false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("release LShift while RShift held = %+v, want %+v", got, want)
	}

	// Release Right Shift -> ShiftRight up
	got = tr.HandleFlagsChanged(macVKRightShift, 0)
	want = []MacKeyEvent{{Code: "ShiftRight", Down: false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("release RShift = %+v, want %+v", got, want)
	}

	// Press Left Command + Right Option + Left Control
	got = tr.HandleFlagsChanged(macVKLeftCommand, MacFlagCommand|MacFlagDevLeftCommand)
	if !reflect.DeepEqual(got, []MacKeyEvent{{Code: "MetaLeft", Down: true}}) {
		t.Fatalf("press LCommand = %+v", got)
	}
	got = tr.HandleFlagsChanged(macVKRightOption, MacFlagCommand|MacFlagDevLeftCommand|MacFlagOption|MacFlagDevRightOption)
	if !reflect.DeepEqual(got, []MacKeyEvent{{Code: "AltRight", Down: true}}) {
		t.Fatalf("press ROption = %+v", got)
	}

	// Simulate missed release during Secure Input: next event is ControlLeft down with Command & Option flags cleared.
	got = tr.HandleFlagsChanged(macVKLeftControl, MacFlagControl|MacFlagDevLeftControl)
	want = []MacKeyEvent{
		{Code: "MetaLeft", Down: false},
		{Code: "AltRight", Down: false},
		{Code: "ControlLeft", Down: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reconcile + press LControl = %+v, want %+v", got, want)
	}

	// Release Left Control
	got = tr.HandleFlagsChanged(macVKLeftControl, 0)
	if !reflect.DeepEqual(got, []MacKeyEvent{{Code: "ControlLeft", Down: false}}) {
		t.Fatalf("release LControl = %+v", got)
	}
}

func TestMacFlagsTrackerSyntheticFallbackAndCapsLock(t *testing.T) {
	var tr MacFlagsTracker
	tr.Init(0)

	// Synthetic keyboard setting only upper generic flag bit (no device-specific lower bit)
	got := tr.HandleFlagsChanged(macVKLeftOption, MacFlagOption)
	if !reflect.DeepEqual(got, []MacKeyEvent{{Code: "AltLeft", Down: true}}) {
		t.Fatalf("synthetic AltLeft down = %+v", got)
	}
	// Duplicate no-change event -> ignored
	if dup := tr.HandleFlagsChanged(macVKLeftOption, MacFlagOption); len(dup) != 0 {
		t.Fatalf("expected no duplicate event, got %+v", dup)
	}
	got = tr.HandleFlagsChanged(macVKLeftOption, 0)
	if !reflect.DeepEqual(got, []MacKeyEvent{{Code: "AltLeft", Down: false}}) {
		t.Fatalf("synthetic AltLeft up = %+v", got)
	}

	// CapsLock toggle ON -> emits full tap (down + up)
	got = tr.HandleFlagsChanged(macVKCapsLock, MacFlagCapsLock)
	wantTap := []MacKeyEvent{{Code: "CapsLock", Down: true}, {Code: "CapsLock", Down: false}}
	if !reflect.DeepEqual(got, wantTap) {
		t.Fatalf("CapsLock ON = %+v, want %+v", got, wantTap)
	}
	// Physical CapsLock release with AlphaShift still ON -> no duplicate toggle
	if dup := tr.HandleFlagsChanged(macVKCapsLock, MacFlagCapsLock); len(dup) != 0 {
		t.Fatalf("expected no event on CapsLock release without state flip, got %+v", dup)
	}
	// CapsLock toggle OFF -> emits full tap (down + up)
	got = tr.HandleFlagsChanged(macVKCapsLock, 0)
	if !reflect.DeepEqual(got, wantTap) {
		t.Fatalf("CapsLock OFF = %+v, want %+v", got, wantTap)
	}
}

func TestMacScrollToWheelDeltaAndButtons(t *testing.T) {
	// Continuous trackpad: positive Axis1 (scroll up) -> negative DeltaY; positive Axis2 (scroll left) -> negative DeltaX.
	dx, dy := MacScrollToWheelDelta(true, 12, 25, 1, 2)
	if dx != -12 || dy != -25 {
		t.Fatalf("continuous scroll = (%v, %v), want (-12, -25)", dx, dy)
	}
	// Discrete notched mouse wheel: line delta * 40 with inverted sign matching hook_windows.go.
	dx, dy = MacScrollToWheelDelta(false, 999, 999, -2, 3)
	if dx != 80 || dy != -120 {
		t.Fatalf("discrete scroll = (%v, %v), want (80, -120)", dx, dy)
	}
	// Extreme values are clamped to protocol maxWheel (10000).
	dx, dy = MacScrollToWheelDelta(false, 0, 0, 500, -500)
	if dx != -10000 || dy != 10000 {
		t.Fatalf("clamped scroll = (%v, %v), want (-10000, 10000)", dx, dy)
	}

	// Mouse button mapping (including side buttons 3/4).
	for _, tc := range []struct {
		btn  int64
		wire string
		mask uint8
		ok   bool
	}{
		{0, "left", MouseBtnLeft, true},
		{1, "right", MouseBtnRight, true},
		{2, "middle", MouseBtnMiddle, true},
		{3, "back", MouseBtnX1, true},
		{4, "forward", MouseBtnX2, true},
		{5, "", 0, false},
	} {
		w, m, ok := MacMouseButtonToWire(tc.btn)
		if w != tc.wire || m != tc.mask || ok != tc.ok {
			t.Errorf("MacMouseButtonToWire(%d) = (%q, %d, %v), want (%q, %d, %v)", tc.btn, w, m, ok, tc.wire, tc.mask, tc.ok)
		}
	}
}

func TestMacUnionDisplayBounds(t *testing.T) {
	// Empty / invalid list -> safe 1920x1080 fallback.
	if got := MacUnionDisplayBounds(nil); got != (ScreenBounds{Width: 1920, Height: 1080}) {
		t.Fatalf("empty union = %+v", got)
	}

	// Multi-display layout: secondary monitor on the left (-1920, -180, 1920x1080)
	// + Retina primary (0, 0, 1440x900) + monitor above/right (1440, 0, 2560x1440).
	got := MacUnionDisplayBounds([]ScreenBounds{
		{Left: 0, Top: 0, Width: 1440, Height: 900},
		{Left: -1920, Top: -180, Width: 1920, Height: 1080},
		{Left: 1440, Top: 0, Width: 2560, Height: 1440},
		{Left: 0, Top: 0, Width: 0, Height: 0}, // invalid ignored
	})
	want := ScreenBounds{Left: -1920, Top: -180, Width: 5920, Height: 1620}
	if got != want {
		t.Fatalf("multi-display union = %+v, want %+v", got, want)
	}
	if got.Right() != 3999 || got.Bottom() != 1439 {
		t.Fatalf("union Right/Bottom = (%d, %d), want (3999, 1439)", got.Right(), got.Bottom())
	}
}
