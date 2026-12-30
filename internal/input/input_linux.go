package input

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"

	"lanremote/internal/linuxdesktop"
)

type nativeInput struct {
	portal         *linuxdesktop.PortalSession
	ctx            context.Context
	conn           *xgb.Conn
	xvfb           *linuxdesktop.Xvfb
	root           xproto.Window
	clipboard      *x11Clipboard
	width, height  int
	geometryAt     time.Time
	wheelX, wheelY float64
}

// Xvfb exposes an optional verifier for this input connection only.
func (c *Controller) Xvfb() *linuxdesktop.Xvfb { return c.native.xvfb }

func (*nativeInput) setDisplayBounds(DisplayBounds) {}

// NewPortal operates only on the desktop selected in the portal dialog.
// The controller closes the shared capture/input session when the host exits.
func NewPortal(ctx context.Context, session *linuxdesktop.PortalSession) *Controller {
	return &Controller{
		native: nativeInput{ctx: ctx, portal: session},
		keys:   make(map[string]bool),
	}
}

func openNativeInput() (nativeInput, error) {
	display, err := linuxdesktop.X11Display()
	if err != nil {
		return nativeInput{}, err
	}
	var conn *xgb.Conn
	var virtual *linuxdesktop.Xvfb
	if linuxdesktop.XvfbRequested() {
		conn, virtual = linuxdesktop.OpenXvfb(display)
		if conn == nil {
			return nativeInput{}, errors.New("未确认机主独享的单屏 Xvfb，已停止共享。请检查 Xvfb、私有 Xauthority 和禁用 TCP 监听的设置。")
		}
	} else {
		conn, err = xgb.NewConnDisplay(display)
	}
	if err != nil {
		return nativeInput{}, fmt.Errorf("无法连接当前 X11 桌面 %s：%w", display, err)
	}
	if err := xtest.Init(conn); err != nil {
		conn.Close()
		return nativeInput{}, fmt.Errorf("X11 键鼠控制需要 XTEST 扩展：%w", err)
	}
	n := nativeInput{conn: conn, xvfb: virtual}
	if err := n.refreshGeometry(); err != nil {
		conn.Close()
		return nativeInput{}, err
	}
	n.root = xproto.Setup(conn).DefaultScreen(conn).Root
	n.clipboard = openX11Clipboard(conn, n.root, display)
	// Even without selecting events, X11 can send MappingNotify to all
	// clients. Drain them so that a long-lived connection can still read replies.
	go func() {
		for {
			event, err := conn.WaitForEvent()
			if event == nil && err == nil {
				return
			}
			if _, ok := event.(xfixes.SelectionNotifyEvent); ok && n.clipboard != nil {
				n.clipboard.seq.Add(1)
			}
		}
	}()
	return n, nil
}

func (n *nativeInput) refreshGeometry() error {
	w, h, err := linuxdesktop.RootGeometry(n.conn)
	if err != nil {
		return err
	}
	// XTEST absolute motion uses signed 16-bit pixel coordinates.
	if w < 1 || h < 1 || w-1 > math.MaxInt16 || h-1 > math.MaxInt16 {
		return fmt.Errorf("X11 桌面尺寸 %d × %d 超出可控制范围", w, h)
	}
	n.width, n.height, n.geometryAt = w, h, time.Now()
	return nil
}

func (n *nativeInput) move(event Event, _ int) error {
	if n.portal != nil {
		return n.portal.MoveNormalized(n.ctx, event.X, event.Y)
	}
	if time.Since(n.geometryAt) > time.Second {
		if err := n.refreshGeometry(); err != nil {
			return err
		}
	}
	x := int16(math.Round(event.X * float64(n.width-1)))
	y := int16(math.Round(event.Y * float64(n.height-1)))
	return xtest.FakeInputChecked(n.conn, xproto.MotionNotify, 0, 0, n.root, x, y, 0).Check()
}

func (n *nativeInput) button(event Event, position bool) error {
	if position {
		if err := n.move(event, -1); err != nil {
			return err
		}
	}
	if n.portal != nil {
		// Browser left, middle, right map to evdev BTN_LEFT, BTN_MIDDLE, BTN_RIGHT.
		codes := [...]int32{0x110, 0x112, 0x111}
		return n.portal.Button(n.ctx, codes[event.Button], event.Down)
	}
	return n.postButton(byte(event.Button+1), event.Down)
}

func (n *nativeInput) postButton(button byte, down bool) error {
	kind := byte(xproto.ButtonRelease)
	if down {
		kind = xproto.ButtonPress
	}
	return xtest.FakeInputChecked(n.conn, kind, button, 0, 0, 0, 0, 0).Check()
}

func (n *nativeInput) key(event Event, repeat bool) error {
	scan, ok := evdevKeys[event.Code]
	if !ok {
		return fmt.Errorf("unsupported Linux key %q", event.Code)
	}
	if repeat {
		return nil // The local desktop handles autorepeat for held keys.
	}
	if n.portal != nil {
		return n.portal.Key(n.ctx, int32(scan), event.Down)
	}
	kind := byte(xproto.KeyRelease)
	if event.Down {
		kind = xproto.KeyPress
	}
	return xtest.FakeInputChecked(n.conn, kind, scan+8, 0, 0, 0, 0, 0).Check()
}

func (n *nativeInput) wheel(event Event) error {
	if n.portal != nil {
		return n.portal.Scroll(n.ctx, event.DeltaX, event.DeltaY)
	}
	const pixelsPerNotch = 100
	if err := n.scroll(wheelDelta(event.DeltaY/pixelsPerNotch, &n.wheelY), 4, 5); err != nil {
		return err
	}
	return n.scroll(wheelDelta(event.DeltaX/pixelsPerNotch, &n.wheelX), 6, 7)
}

func (n *nativeInput) scroll(steps int32, negative, positive byte) error {
	button := positive
	if steps < 0 {
		button, steps = negative, -steps
	}
	for range steps {
		if err := n.postButton(button, true); err != nil {
			return err
		}
		if err := n.postButton(button, false); err != nil {
			return err
		}
	}
	return nil
}

func (n *nativeInput) reset() { n.wheelX, n.wheelY = 0, 0 }
func (n *nativeInput) close() {
	if n.portal != nil {
		n.portal.Close()
	} else {
		n.conn.Close()
	}
}
func (*nativeInput) sas() error {
	return errors.New("发送 Ctrl+Alt+Del 仅适用于 Windows 被控端")
}

// Linux evdev physical key numbers. Xorg's evdev keymap adds 8 to obtain
// an X keycode. The desktop's active keyboard layout interprets each key.
var evdevKeys = map[string]byte{
	"Escape": 1, "Digit1": 2, "Digit2": 3, "Digit3": 4, "Digit4": 5,
	"Digit5": 6, "Digit6": 7, "Digit7": 8, "Digit8": 9, "Digit9": 10,
	"Digit0": 11, "Minus": 12, "Equal": 13, "Backspace": 14, "Tab": 15,
	"KeyQ": 16, "KeyW": 17, "KeyE": 18, "KeyR": 19, "KeyT": 20,
	"KeyY": 21, "KeyU": 22, "KeyI": 23, "KeyO": 24, "KeyP": 25,
	"BracketLeft": 26, "BracketRight": 27, "Enter": 28, "ControlLeft": 29,
	"KeyA": 30, "KeyS": 31, "KeyD": 32, "KeyF": 33, "KeyG": 34,
	"KeyH": 35, "KeyJ": 36, "KeyK": 37, "KeyL": 38, "Semicolon": 39,
	"Quote": 40, "Backquote": 41, "ShiftLeft": 42, "Backslash": 43,
	"KeyZ": 44, "KeyX": 45, "KeyC": 46, "KeyV": 47, "KeyB": 48,
	"KeyN": 49, "KeyM": 50, "Comma": 51, "Period": 52, "Slash": 53,
	"ShiftRight": 54, "NumpadMultiply": 55, "AltLeft": 56, "Space": 57,
	"CapsLock": 58, "F1": 59, "F2": 60, "F3": 61, "F4": 62, "F5": 63,
	"F6": 64, "F7": 65, "F8": 66, "F9": 67, "F10": 68, "NumLock": 69,
	"ScrollLock": 70, "Numpad7": 71, "Numpad8": 72, "Numpad9": 73,
	"NumpadSubtract": 74, "Numpad4": 75, "Numpad5": 76, "Numpad6": 77,
	"NumpadAdd": 78, "Numpad1": 79, "Numpad2": 80, "Numpad3": 81,
	"Numpad0": 82, "NumpadDecimal": 83, "IntlBackslash": 86, "F11": 87,
	"F12": 88, "IntlRo": 89, "Convert": 92, "NonConvert": 94,
	"NumpadEnter": 96, "ControlRight": 97, "NumpadDivide": 98, "PrintScreen": 99,
	"AltRight": 100, "Home": 102, "ArrowUp": 103, "PageUp": 104,
	"ArrowLeft": 105, "ArrowRight": 106, "End": 107, "ArrowDown": 108,
	"PageDown": 109, "Insert": 110, "Delete": 111, "NumpadEqual": 117,
	"Pause": 119, "NumpadComma": 121, "IntlYen": 124, "MetaLeft": 125,
	"MetaRight": 126, "ContextMenu": 127, "F13": 183, "F14": 184, "F15": 185,
	"F16": 186, "F17": 187, "F18": 188, "F19": 189, "F20": 190,
	"F21": 191, "F22": 192, "F23": 193, "F24": 194,
}
