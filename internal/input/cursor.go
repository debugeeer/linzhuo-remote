package input

// CursorState describes the active desktop pointer appearance on the host so
// capable viewers can render a zero-latency local hardware OS cursor while
// video capture omits the baked-in mouse sprite (draw_mouse=0).
type CursorState struct {
	Key   uint64 `json:"-"`
	Shape string `json:"shape"`
	Data  string `json:"data,omitempty"`
	HotX  int    `json:"hotX,omitempty"`
	HotY  int    `json:"hotY,omitempty"`
}

// CursorSupported reports whether this platform can inspect live OS cursor
// shapes for local hardware cursor rendering on the viewer.
func (c *Controller) CursorSupported() bool {
	if c == nil {
		return false
	}
	return c.native.cursorSupported()
}

// ReadCursor returns the current desktop cursor shape without contending with
// Controller.mu (keyboard/mouse SendInput or clipboard operations).
func (c *Controller) ReadCursor() (CursorState, bool) {
	if c == nil {
		return CursorState{}, false
	}
	return c.native.readCursor()
}
