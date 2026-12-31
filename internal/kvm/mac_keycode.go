package kvm

import "math"

// CoreGraphics CGEventFlags constants for macOS modifier tracking.
// Upper bits are device-independent masks; lower bits identify left/right keys
// from IOKit's IOLLEvent.h (NX_DEVICEL* / NX_DEVICER*).
const (
	MacFlagCapsLock uint64 = 0x00010000
	MacFlagShift    uint64 = 0x00020000
	MacFlagControl  uint64 = 0x00040000
	MacFlagOption   uint64 = 0x00080000
	MacFlagCommand  uint64 = 0x00100000

	MacFlagDevLeftControl  uint64 = 0x00000001
	MacFlagDevLeftShift    uint64 = 0x00000002
	MacFlagDevRightShift   uint64 = 0x00000004
	MacFlagDevLeftCommand  uint64 = 0x00000008
	MacFlagDevRightCommand uint64 = 0x00000010
	MacFlagDevLeftOption   uint64 = 0x00000020
	MacFlagDevRightOption  uint64 = 0x00000040
	MacFlagDevRightControl uint64 = 0x00002000
)

const (
	macVKRightCommand uint16 = 0x36
	macVKLeftCommand  uint16 = 0x37
	macVKLeftShift    uint16 = 0x38
	macVKCapsLock     uint16 = 0x39
	macVKLeftOption   uint16 = 0x3a
	macVKLeftControl  uint16 = 0x3b
	macVKRightShift   uint16 = 0x3c
	macVKRightOption  uint16 = 0x3d
	macVKRightControl uint16 = 0x3e
)

// macKeyToDOM maps macOS Quartz / Carbon virtual keycodes (HIToolbox Events.h)
// to standard DOM KeyboardEvent.code strings accepted by internal/input across
// Windows, macOS, and Linux receivers.
var macKeyToDOM = map[uint16]string{
	// ANSI letters
	0x00: "KeyA",
	0x01: "KeyS",
	0x02: "KeyD",
	0x03: "KeyF",
	0x04: "KeyH",
	0x05: "KeyG",
	0x06: "KeyZ",
	0x07: "KeyX",
	0x08: "KeyC",
	0x09: "KeyV",
	0x0a: "IntlBackslash",
	0x0b: "KeyB",
	0x0c: "KeyQ",
	0x0d: "KeyW",
	0x0e: "KeyE",
	0x0f: "KeyR",
	0x10: "KeyY",
	0x11: "KeyT",
	0x1f: "KeyO",
	0x20: "KeyU",
	0x22: "KeyI",
	0x23: "KeyP",
	0x25: "KeyL",
	0x26: "KeyJ",
	0x28: "KeyK",
	0x2d: "KeyN",
	0x2e: "KeyM",

	// ANSI digits
	0x12: "Digit1",
	0x13: "Digit2",
	0x14: "Digit3",
	0x15: "Digit4",
	0x16: "Digit6",
	0x17: "Digit5",
	0x19: "Digit9",
	0x1a: "Digit7",
	0x1c: "Digit8",
	0x1d: "Digit0",

	// ANSI symbols
	0x18: "Equal",
	0x1b: "Minus",
	0x1e: "BracketRight",
	0x21: "BracketLeft",
	0x27: "Quote",
	0x29: "Semicolon",
	0x2a: "Backslash",
	0x2b: "Comma",
	0x2c: "Slash",
	0x2f: "Period",
	0x32: "Backquote",

	// Editing & navigation
	0x24: "Enter",
	0x30: "Tab",
	0x31: "Space",
	0x33: "Backspace",
	0x35: "Escape",
	0x6e: "ContextMenu",
	0x72: "Insert",
	0x73: "Home",
	0x74: "PageUp",
	0x75: "Delete",
	0x77: "End",
	0x79: "PageDown",
	0x7b: "ArrowLeft",
	0x7c: "ArrowRight",
	0x7d: "ArrowDown",
	0x7e: "ArrowUp",

	// Modifiers
	macVKRightCommand: "MetaRight",
	macVKLeftCommand:  "MetaLeft",
	macVKLeftShift:    "ShiftLeft",
	macVKCapsLock:     "CapsLock",
	macVKLeftOption:   "AltLeft",
	macVKLeftControl:  "ControlLeft",
	macVKRightShift:   "ShiftRight",
	macVKRightOption:  "AltRight",
	macVKRightControl: "ControlRight",

	// Function keys
	0x7a: "F1",
	0x78: "F2",
	0x63: "F3",
	0x76: "F4",
	0x60: "F5",
	0x61: "F6",
	0x62: "F7",
	0x64: "F8",
	0x65: "F9",
	0x6d: "F10",
	0x67: "F11",
	0x6f: "F12",
	0x69: "F13",
	0x6b: "F14",
	0x71: "F15",
	0x6a: "F16",
	0x40: "F17",
	0x4f: "F18",
	0x50: "F19",
	0x5a: "F20",

	// Numpad & JIS keys
	0x41: "NumpadDecimal",
	0x43: "NumpadMultiply",
	0x45: "NumpadAdd",
	0x47: "NumLock",
	0x4b: "NumpadDivide",
	0x4c: "NumpadEnter",
	0x4e: "NumpadSubtract",
	0x51: "NumpadEqual",
	0x52: "Numpad0",
	0x53: "Numpad1",
	0x54: "Numpad2",
	0x55: "Numpad3",
	0x56: "Numpad4",
	0x57: "Numpad5",
	0x58: "Numpad6",
	0x59: "Numpad7",
	0x5b: "Numpad8",
	0x5c: "Numpad9",
	0x5d: "IntlYen",
	0x5e: "IntlRo",
	0x5f: "NumpadComma",
}

// MacKeyCodeToDOM translates a macOS Quartz virtual keycode (CGKeyCode) into a
// standard DOM KeyboardEvent.code string. Returns "" for unrecognized keys.
func MacKeyCodeToDOM(vk uint16) string {
	return macKeyToDOM[vk]
}

// MacKeyEvent describes a translated key press or release emitted from macOS
// modifier flag changes.
type MacKeyEvent struct {
	Code string
	Down bool
}

type macModifierSpec struct {
	vk        uint16
	code      string
	groupMask uint64
	devBit    uint64
	pairMask  uint64
}

var macModifierSpecs = []macModifierSpec{
	{macVKLeftCommand, "MetaLeft", MacFlagCommand, MacFlagDevLeftCommand, MacFlagDevLeftCommand | MacFlagDevRightCommand},
	{macVKRightCommand, "MetaRight", MacFlagCommand, MacFlagDevRightCommand, MacFlagDevLeftCommand | MacFlagDevRightCommand},
	{macVKLeftShift, "ShiftLeft", MacFlagShift, MacFlagDevLeftShift, MacFlagDevLeftShift | MacFlagDevRightShift},
	{macVKRightShift, "ShiftRight", MacFlagShift, MacFlagDevRightShift, MacFlagDevLeftShift | MacFlagDevRightShift},
	{macVKLeftOption, "AltLeft", MacFlagOption, MacFlagDevLeftOption, MacFlagDevLeftOption | MacFlagDevRightOption},
	{macVKRightOption, "AltRight", MacFlagOption, MacFlagDevRightOption, MacFlagDevLeftOption | MacFlagDevRightOption},
	{macVKLeftControl, "ControlLeft", MacFlagControl, MacFlagDevLeftControl, MacFlagDevLeftControl | MacFlagDevRightControl},
	{macVKRightControl, "ControlRight", MacFlagControl, MacFlagDevRightControl, MacFlagDevLeftControl | MacFlagDevRightControl},
}

func macModifierSpecForVK(vk uint16) (macModifierSpec, bool) {
	for _, spec := range macModifierSpecs {
		if spec.vk == vk {
			return spec, true
		}
	}
	return macModifierSpec{}, false
}

// MacFlagsTracker translates macOS kCGEventFlagsChanged events into discrete
// modifier key press/release transitions, distinguishing Left vs Right keys
// (even when both are held simultaneously) and handling CapsLock toggles.
type MacFlagsTracker struct {
	initialized bool
	capsLock    bool
	held        [8]bool
}

// Init seeds the tracker with the current session CGEventFlags snapshot before
// the event tap begins receiving events.
func (t *MacFlagsTracker) Init(flags uint64) {
	t.initialized = true
	t.capsLock = flags&MacFlagCapsLock != 0
	for i, spec := range macModifierSpecs {
		if flags&spec.pairMask != 0 {
			t.held[i] = flags&spec.devBit != 0
		} else {
			t.held[i] = false
		}
	}
}

// HandleFlagsChanged processes one kCGEventFlagsChanged event and returns zero
// or more DOM key transitions.
func (t *MacFlagsTracker) HandleFlagsChanged(vk uint16, flags uint64) []MacKeyEvent {
	var out []MacKeyEvent

	// Reconcile any previously held modifier whose upper group flag bit dropped
	// to 0 (e.g. if macOS Secure Input hid the original release event).
	for i, spec := range macModifierSpecs {
		if t.held[i] && flags&spec.groupMask == 0 && spec.vk != vk {
			t.held[i] = false
			out = append(out, MacKeyEvent{Code: spec.code, Down: false})
		}
	}

	if vk == macVKCapsLock {
		nowCaps := flags&MacFlagCapsLock != 0
		if !t.initialized || nowCaps != t.capsLock {
			t.initialized = true
			t.capsLock = nowCaps
			// Emit a full press+release tap so Windows, macOS, and Linux
			// receivers all toggle CapsLock cleanly without leaving it stuck.
			out = append(out,
				MacKeyEvent{Code: "CapsLock", Down: true},
				MacKeyEvent{Code: "CapsLock", Down: false},
			)
		}
		return out
	}

	spec, ok := macModifierSpecForVK(vk)
	if !ok {
		return out
	}

	idx := -1
	for i, s := range macModifierSpecs {
		if s.vk == vk {
			idx = i
			break
		}
	}
	if idx < 0 {
		return out
	}

	var down bool
	if flags&spec.pairMask != 0 {
		// Standard macOS hardware events set the exact Left/Right device bit.
		down = flags&spec.devBit != 0
	} else {
		// Fallback for synthetic/VM keyboards that only toggle the upper group flag.
		down = flags&spec.groupMask != 0
	}

	if down != t.held[idx] {
		t.held[idx] = down
		out = append(out, MacKeyEvent{Code: spec.code, Down: down})
	}
	return out
}

// MacMouseButtonToWire maps CoreGraphics kCGMouseEventButtonNumber (0=left,
// 1=right, 2=middle, 3=back/X1, 4=forward/X2) to KVM wire button names and
// local drag-guard button bitmasks.
func MacMouseButtonToWire(button int64) (wire string, localMask uint8, ok bool) {
	switch button {
	case 0:
		return "left", MouseBtnLeft, true
	case 1:
		return "right", MouseBtnRight, true
	case 2:
		return "middle", MouseBtnMiddle, true
	case 3:
		return "back", MouseBtnX1, true
	case 4:
		return "forward", MouseBtnX2, true
	default:
		return "", 0, false
	}
}

// MacScrollToWheelDelta converts CoreGraphics kCGEventScrollWheel axes into
// CSS-pixel-scaled KVM wheel deltas matching hook_windows.go and internal/input:
//   - Positive CoreGraphics Axis1 (scroll up) -> negative DeltaY
//   - Positive CoreGraphics Axis2 (scroll left) -> negative DeltaX
func MacScrollToWheelDelta(isContinuous bool, pointDeltaX, pointDeltaY, lineDeltaX, lineDeltaY int64) (dx, dy float64) {
	const (
		lineScale = 40.0
		maxWheel  = 10000.0
	)
	if isContinuous {
		dx = -float64(pointDeltaX)
		dy = -float64(pointDeltaY)
	} else {
		dx = -float64(lineDeltaX) * lineScale
		dy = -float64(lineDeltaY) * lineScale
	}
	dx = clampWheelDelta(dx, maxWheel)
	dy = clampWheelDelta(dy, maxWheel)
	return dx, dy
}

func clampWheelDelta(v, limit float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v == 0 {
		return 0
	}
	if v > limit {
		return limit
	}
	if v < -limit {
		return -limit
	}
	return v
}

// MacUnionDisplayBounds computes the bounding box spanning all active macOS
// display rectangles in CoreGraphics global point coordinates. Falls back to
// 1920x1080 when no valid displays are present.
func MacUnionDisplayBounds(rects []ScreenBounds) ScreenBounds {
	have := false
	var minX, minY, maxX, maxY int
	for _, r := range rects {
		if !r.Valid() {
			continue
		}
		rx := r.Left + r.Width
		ry := r.Top + r.Height
		if !have {
			minX, minY, maxX, maxY = r.Left, r.Top, rx, ry
			have = true
			continue
		}
		if r.Left < minX {
			minX = r.Left
		}
		if r.Top < minY {
			minY = r.Top
		}
		if rx > maxX {
			maxX = rx
		}
		if ry > maxY {
			maxY = ry
		}
	}
	if !have || maxX <= minX || maxY <= minY {
		return ScreenBounds{Width: 1920, Height: 1080}
	}
	return ScreenBounds{
		Left:   minX,
		Top:    minY,
		Width:  maxX - minX,
		Height: maxY - minY,
	}
}
