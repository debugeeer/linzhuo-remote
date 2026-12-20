//go:build !windows

package input

func (n *nativeInput) cursorSupported() bool {
	return false
}

func (n *nativeInput) readCursor() (CursorState, bool) {
	return CursorState{}, false
}
