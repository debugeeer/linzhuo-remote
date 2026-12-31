//go:build windows

package kvm

const llkhfExtended = 0x01

// winScanToDOM maps PC Set 1 scan codes (with 0xE000 for LLKHF_EXTENDED)
// to standard DOM KeyboardEvent.code strings accepted by internal/input.
var winScanToDOM = map[uint16]string{
	0x01: "Escape",
	0x02: "Digit1",
	0x03: "Digit2",
	0x04: "Digit3",
	0x05: "Digit4",
	0x06: "Digit5",
	0x07: "Digit6",
	0x08: "Digit7",
	0x09: "Digit8",
	0x0a: "Digit9",
	0x0b: "Digit0",
	0x0c: "Minus",
	0x0d: "Equal",
	0x0e: "Backspace",
	0x0f: "Tab",
	0x10: "KeyQ",
	0x11: "KeyW",
	0x12: "KeyE",
	0x13: "KeyR",
	0x14: "KeyT",
	0x15: "KeyY",
	0x16: "KeyU",
	0x17: "KeyI",
	0x18: "KeyO",
	0x19: "KeyP",
	0x1a: "BracketLeft",
	0x1b: "BracketRight",
	0x1c: "Enter",
	0x1d: "ControlLeft",
	0x1e: "KeyA",
	0x1f: "KeyS",
	0x20: "KeyD",
	0x21: "KeyF",
	0x22: "KeyG",
	0x23: "KeyH",
	0x24: "KeyJ",
	0x25: "KeyK",
	0x26: "KeyL",
	0x27: "Semicolon",
	0x28: "Quote",
	0x29: "Backquote",
	0x2a: "ShiftLeft",
	0x2b: "Backslash",
	0x2c: "KeyZ",
	0x2d: "KeyX",
	0x2e: "KeyC",
	0x2f: "KeyV",
	0x30: "KeyB",
	0x31: "KeyN",
	0x32: "KeyM",
	0x33: "Comma",
	0x34: "Period",
	0x35: "Slash",
	0x36: "ShiftRight",
	0x37: "NumpadMultiply",
	0x38: "AltLeft",
	0x39: "Space",
	0x3a: "CapsLock",
	0x3b: "F1",
	0x3c: "F2",
	0x3d: "F3",
	0x3e: "F4",
	0x3f: "F5",
	0x40: "F6",
	0x41: "F7",
	0x42: "F8",
	0x43: "F9",
	0x44: "F10",
	0x46: "ScrollLock",
	0x47: "Numpad7",
	0x48: "Numpad8",
	0x49: "Numpad9",
	0x4a: "NumpadSubtract",
	0x4b: "Numpad4",
	0x4c: "Numpad5",
	0x4d: "Numpad6",
	0x4e: "NumpadAdd",
	0x4f: "Numpad1",
	0x50: "Numpad2",
	0x51: "Numpad3",
	0x52: "Numpad0",
	0x53: "NumpadDecimal",
	0x56: "IntlBackslash",
	0x57: "F11",
	0x58: "F12",
	0x64: "F13",
	0x65: "F14",
	0x66: "F15",
	0x67: "F16",
	0x68: "F17",
	0x69: "F18",
	0x6a: "F19",
	0x6b: "F20",
	0x6c: "F21",
	0x6d: "F22",
	0x6e: "F23",
	0x73: "IntlRo",
	0x76: "F24",
	0x7d: "IntlYen",

	// Extended (E0-prefixed) keys
	0xe01c: "NumpadEnter",
	0xe01d: "ControlRight",
	0xe035: "NumpadDivide",
	0xe038: "AltRight",
	0xe047: "Home",
	0xe048: "ArrowUp",
	0xe049: "PageUp",
	0xe04b: "ArrowLeft",
	0xe04d: "ArrowRight",
	0xe04f: "End",
	0xe050: "ArrowDown",
	0xe051: "PageDown",
	0xe052: "Insert",
	0xe053: "Delete",
	0xe05b: "MetaLeft",
	0xe05c: "MetaRight",
	0xe05d: "ContextMenu",
}

// winVKToDOM provides fallback translation when a keyboard driver or virtual
// input source reports scanCode == 0.
var winVKToDOM = map[uint32]string{
	0x08: "Backspace",
	0x09: "Tab",
	0x0d: "Enter",
	0x10: "ShiftLeft",
	0x11: "ControlLeft",
	0x12: "AltLeft",
	0x13: "Pause",
	0x14: "CapsLock",
	0x1b: "Escape",
	0x20: "Space",
	0x21: "PageUp",
	0x22: "PageDown",
	0x23: "End",
	0x24: "Home",
	0x25: "ArrowLeft",
	0x26: "ArrowUp",
	0x27: "ArrowRight",
	0x28: "ArrowDown",
	0x2c: "PrintScreen",
	0x2d: "Insert",
	0x2e: "Delete",
	0x30: "Digit0",
	0x31: "Digit1",
	0x32: "Digit2",
	0x33: "Digit3",
	0x34: "Digit4",
	0x35: "Digit5",
	0x36: "Digit6",
	0x37: "Digit7",
	0x38: "Digit8",
	0x39: "Digit9",
	0x41: "KeyA",
	0x42: "KeyB",
	0x43: "KeyC",
	0x44: "KeyD",
	0x45: "KeyE",
	0x46: "KeyF",
	0x47: "KeyG",
	0x48: "KeyH",
	0x49: "KeyI",
	0x4a: "KeyJ",
	0x4b: "KeyK",
	0x4c: "KeyL",
	0x4d: "KeyM",
	0x4e: "KeyN",
	0x4f: "KeyO",
	0x50: "KeyP",
	0x51: "KeyQ",
	0x52: "KeyR",
	0x53: "KeyS",
	0x54: "KeyT",
	0x55: "KeyU",
	0x56: "KeyV",
	0x57: "KeyW",
	0x58: "KeyX",
	0x59: "KeyY",
	0x5a: "KeyZ",
	0x5b: "MetaLeft",
	0x5c: "MetaRight",
	0x5d: "ContextMenu",
	0x60: "Numpad0",
	0x61: "Numpad1",
	0x62: "Numpad2",
	0x63: "Numpad3",
	0x64: "Numpad4",
	0x65: "Numpad5",
	0x66: "Numpad6",
	0x67: "Numpad7",
	0x68: "Numpad8",
	0x69: "Numpad9",
	0x6a: "NumpadMultiply",
	0x6b: "NumpadAdd",
	0x6d: "NumpadSubtract",
	0x6e: "NumpadDecimal",
	0x6f: "NumpadDivide",
	0x70: "F1",
	0x71: "F2",
	0x72: "F3",
	0x73: "F4",
	0x74: "F5",
	0x75: "F6",
	0x76: "F7",
	0x77: "F8",
	0x78: "F9",
	0x79: "F10",
	0x7a: "F11",
	0x7b: "F12",
	0x7c: "F13",
	0x7d: "F14",
	0x7e: "F15",
	0x7f: "F16",
	0x80: "F17",
	0x81: "F18",
	0x82: "F19",
	0x83: "F20",
	0x84: "F21",
	0x85: "F22",
	0x86: "F23",
	0x87: "F24",
	0x90: "NumLock",
	0x91: "ScrollLock",
	0xa0: "ShiftLeft",
	0xa1: "ShiftRight",
	0xa2: "ControlLeft",
	0xa3: "ControlRight",
	0xa4: "AltLeft",
	0xa5: "AltRight",
	0xba: "Semicolon",
	0xbb: "Equal",
	0xbc: "Comma",
	0xbd: "Minus",
	0xbe: "Period",
	0xbf: "Slash",
	0xc0: "Backquote",
	0xdb: "BracketLeft",
	0xdc: "Backslash",
	0xdd: "BracketRight",
	0xde: "Quote",
	0xe2: "IntlBackslash",
}

// WinKeyToDOMCode translates Win32 WH_KEYBOARD_LL hook fields into a standard
// DOM KeyboardEvent.code string. Returns "" for unrecognized keys.
func WinKeyToDOMCode(vkCode, scanCode, flags uint32) string {
	// Resolve unambiguous special & left/right modifier virtual keys first.
	switch vkCode {
	case 0x13:
		return "Pause"
	case 0x2c:
		return "PrintScreen"
	case 0x90:
		return "NumLock"
	case 0xa0:
		return "ShiftLeft"
	case 0xa1:
		return "ShiftRight"
	case 0xa2:
		return "ControlLeft"
	case 0xa3:
		return "ControlRight"
	case 0xa4:
		return "AltLeft"
	case 0xa5:
		return "AltRight"
	case 0x5b:
		return "MetaLeft"
	case 0x5c:
		return "MetaRight"
	case 0x5d:
		return "ContextMenu"
	}

	if scan := uint16(scanCode & 0xff); scan != 0 {
		key := scan
		if flags&llkhfExtended != 0 {
			key |= 0xe000
		}
		if code, ok := winScanToDOM[key]; ok {
			return code
		}
		// Some laptops emit non-extended scan codes for navigation keys when synthetic.
		if flags&llkhfExtended == 0 {
			if code, ok := winScanToDOM[scan]; ok {
				return code
			}
		}
	}

	if vkCode == 0x0d && flags&llkhfExtended != 0 {
		return "NumpadEnter"
	}
	if code, ok := winVKToDOM[vkCode]; ok {
		return code
	}
	return ""
}
