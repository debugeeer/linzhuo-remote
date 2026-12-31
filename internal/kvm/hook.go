package kvm

// HookCallbacks receives lightweight, non-blocking notifications from the
// platform low-level input hook. Callbacks must never block on network or disk I/O.
type HookCallbacks struct {
	// OnLocalMove is invoked in Local mode on cursor motion.
	// Returning (true, anchorX, anchorY) transitions the hook immediately to Remote mode.
	OnLocalMove func(x, y int, bounds ScreenBounds) (enterRemote bool, anchorX, anchorY int)

	// OnLocalMouseButton receives local mouse button press/release transitions
	// in Local mode without swallowing them (used for drag-guard protection).
	OnLocalMouseButton func(button uint8, down bool)

	// OnLocalKey receives translated DOM KeyboardEvent.code events in Local mode
	// (used for modifier-gate tracking and global Ctrl+Alt+P pause/resume hotkey).
	// Returning swallow=true suppresses only the matched global hotkey.
	OnLocalKey func(code string, down bool) (swallow bool)

	// OnRemoteMoveRel receives relative mouse deltas while in Remote mode.
	OnRemoteMoveRel func(dx, dy int)

	// OnRemoteButton receives mouse button transitions while in Remote mode.
	OnRemoteButton func(button string, down bool)

	// OnRemoteWheel receives CSS-pixel-scaled mouse wheel deltas while in Remote mode.
	OnRemoteWheel func(dx, dy float64)

	// OnRemoteKey receives translated DOM KeyboardEvent.code events while in Remote mode.
	// Returning swallow=true prevents the local OS from receiving the keystroke.
	OnRemoteKey func(code string, down bool) (swallow bool)
}

// InputHook manages the OS-level mouse and keyboard interception lifecycle.
type InputHook interface {
	SetRemote(remote bool, anchorX, anchorY int)
	WarpAndRelease(x, y int)
	Close() error
}
