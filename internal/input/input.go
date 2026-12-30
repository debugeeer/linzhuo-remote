package input

import (
	"errors"
	"fmt"
	"math"
	"sync"
)

// ErrUIPIBlocked indicates that Windows User Interface Privilege Isolation
// blocked input from a non-elevated desktop host to an elevated/system window.
var ErrUIPIBlocked = errors.New("Windows 拦截了对高权限窗口的输入（需开启系统级远控服务）")

// ErrSelfProtectedInput indicates that a security/antivirus suite's kernel
// self-protection driver rejected synthetic SendInput targeting its own UI.
var ErrSelfProtectedInput = errors.New("安全软件开启了内核自保护，拦截了对自身窗口的远控模拟输入")

// SelfProtectedError identifies the self-protecting security software whose
// window or tray menu rejected simulated remote input.
type SelfProtectedError struct {
	App      string
	Accepted bool
}

func (e SelfProtectedError) Error() string {
	if e.App != "" {
		return "安全软件（" + e.App + "）开启了内核自保护，拦截了对自身窗口的远控模拟输入"
	}
	return ErrSelfProtectedInput.Error()
}

func (SelfProtectedError) Unwrap() error           { return ErrSelfProtectedInput }
func (e SelfProtectedError) uipiInputAccepted() bool { return e.Accepted }

type uipiAccepted interface {
	uipiInputAccepted() bool
}

// DisplayBounds defines the target display rectangle in desktop coordinates
// when remote capture targets a specific monitor. Zero Width/Height reverts to
// the default primary display mapping.
type DisplayBounds struct {
	Left          int
	Top           int
	Width         int
	Height        int
	VirtualLeft   int
	VirtualTop    int
	VirtualWidth  int
	VirtualHeight int
	DisplayID     uint32
}

// Event describes a browser input event. Move and button coordinates range
// from 0 to 1 across the primary display. Wheel deltas are in CSS pixels.
type Event struct {
	Type   string  `json:"type"`
	Code   string  `json:"code,omitempty"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	Button int     `json:"button,omitempty"`
	DeltaX float64 `json:"deltaX,omitempty"`
	DeltaY float64 `json:"deltaY,omitempty"`
	Down   bool    `json:"down,omitempty"`
}

// Controller posts events to the local user's desktop. Its methods are safe
// to call concurrently. Each remote session should release its held inputs
// before another session starts using the controller.
type Controller struct {
	mu      sync.Mutex
	native  nativeInput
	keys    map[string]bool
	buttons [3]bool
	closed  bool
}

// New prepares keyboard and mouse input for the current desktop session.
func New() (*Controller, error) {
	native, err := openNativeInput()
	if err != nil {
		return nil, err
	}
	return &Controller{native: native, keys: make(map[string]bool)}, nil
}

// Apply validates a remote event and updates the held state after posting it.
func (c *Controller) Apply(event Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return errors.New("input controller is closed")
	}
	switch event.Type {
	case "move":
		if !validPosition(event) {
			return errors.New("pointer coordinates must be between 0 and 1")
		}
		for button, down := range c.buttons {
			if down {
				return c.native.move(event, button)
			}
		}
		return c.native.move(event, -1)
	case "button":
		if event.Button < 0 || event.Button >= len(c.buttons) {
			return errors.New("unsupported mouse button")
		}
		if !validPosition(event) {
			return errors.New("pointer coordinates must be between 0 and 1")
		}
		if event.Down == c.buttons[event.Button] {
			return nil
		}
		if err := c.native.button(event, true); err != nil {
			var acc uipiAccepted
			if errors.As(err, &acc) && acc.uipiInputAccepted() {
				c.buttons[event.Button] = event.Down
			}
			return err
		}
		c.buttons[event.Button] = event.Down
	case "key":
		held := c.keys[event.Code]
		if !event.Down && !held {
			return nil
		}
		if err := c.native.key(event, held && event.Down); err != nil {
			var acc uipiAccepted
			if errors.As(err, &acc) && acc.uipiInputAccepted() {
				if event.Down {
					c.keys[event.Code] = true
				} else {
					delete(c.keys, event.Code)
				}
			}
			return err
		}
		if event.Down {
			c.keys[event.Code] = true
		} else {
			delete(c.keys, event.Code)
		}
	case "wheel":
		const maxWheelDelta = 10000
		if !(math.Abs(event.DeltaX) <= maxWheelDelta && math.Abs(event.DeltaY) <= maxWheelDelta) {
			return errors.New("wheel delta is outside the supported range")
		}
		return c.native.wheel(event)
	case "release":
		return c.releaseAll()
	case "sas":
		return c.native.sas()
	default:
		return fmt.Errorf("unknown input type %q", event.Type)
	}
	return nil
}

// SetDisplayBounds updates the target monitor rectangle used to map normalized
// pointer events onto the currently captured display.
func (c *Controller) SetDisplayBounds(bounds DisplayBounds) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.native.setDisplayBounds(bounds)
	}
}

// ReleaseAll releases keys and buttons held by the remote session.
func (c *Controller) ReleaseAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		_ = c.releaseAll()
	}
}

// Close releases held input and any connection owned by this controller.
func (c *Controller) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	_ = c.releaseAll()
	if closer, ok := any(&c.native).(interface{ close() }); ok {
		closer.close()
	}
	c.closed = true
}

func (c *Controller) releaseAll() error {
	var releaseErrors []error
	for button, down := range c.buttons {
		if !down {
			continue
		}
		if err := c.native.button(Event{Button: button}, false); err != nil {
			releaseErrors = append(releaseErrors, err)
			continue
		}
		c.buttons[button] = false
	}
	for code := range c.keys {
		if err := c.native.key(Event{Code: code}, false); err != nil {
			releaseErrors = append(releaseErrors, err)
			continue
		}
		delete(c.keys, code)
	}
	c.native.reset()
	return errors.Join(releaseErrors...)
}

func validPosition(event Event) bool {
	return event.X >= 0 && event.X <= 1 && event.Y >= 0 && event.Y <= 1
}

// wheelDelta retains motion below one native wheel unit until a later event.
func wheelDelta(delta float64, remainder *float64) int32 {
	total := delta + *remainder
	units := int32(total)
	*remainder = total - float64(units)
	return units
}
