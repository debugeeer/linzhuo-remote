//go:build windows

package kvm

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	whKeyboardLL = 13
	whMouseLL    = 14

	wmQuit        = 0x0012
	wmKeyDown     = 0x0100
	wmKeyUp       = 0x0101
	wmSysKeyDown  = 0x0104
	wmSysKeyUp    = 0x0105
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmRButtonUp   = 0x0205
	wmMButtonDown = 0x0207
	wmMButtonUp   = 0x0208
	wmMouseWheel  = 0x020A
	wmXButtonDown = 0x020B
	wmXButtonUp   = 0x020C
	wmMouseHWheel = 0x020E

	llmhfInjected = 0x00000001
	llkhfInjected = 0x00000010

	pmNoRemove = 0x0000
)

var (
	hookUser32            = syscall.NewLazyDLL("user32.dll")
	hookKernel32          = syscall.NewLazyDLL("kernel32.dll")
	procSetWindowsHookExW = hookUser32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHook = hookUser32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx    = hookUser32.NewProc("CallNextHookEx")
	procGetMessageW       = hookUser32.NewProc("GetMessageW")
	procPeekMessageW      = hookUser32.NewProc("PeekMessageW")
	procPostThreadMsgW    = hookUser32.NewProc("PostThreadMessageW")
	procGetCurrentTID     = hookKernel32.NewProc("GetCurrentThreadId")
	procGetModuleHandleW  = hookKernel32.NewProc("GetModuleHandleW")
	procRtlMoveMemory     = hookKernel32.NewProc("RtlMoveMemory")

	winHookCallbacksOnce sync.Once
	winMouseProcPtr      uintptr
	winKeyboardProcPtr   uintptr
	activeWinHook        atomic.Pointer[winInputHook]
)

type msllHookStruct struct {
	Pt          winPoint
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type kbdllHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

// ControllerHookSupported reports that Windows supports global low-level KVM hooks.
func ControllerHookSupported() bool { return true }

type winInputHook struct {
	cb HookCallbacks

	remote    atomic.Bool
	anchorX   atomic.Int32
	anchorY   atomic.Int32
	threadID  atomic.Uint32
	closeOnce sync.Once
	done      chan struct{}
}

func initWinHookCallbacks() {
	winHookCallbacksOnce.Do(func() {
		winMouseProcPtr = syscall.NewCallback(winMouseHookProc)
		winKeyboardProcPtr = syscall.NewCallback(winKeyboardHookProc)
	})
}

// StartInputHook installs Windows WH_MOUSE_LL and WH_KEYBOARD_LL hooks on a
// dedicated locked OS thread running a Win32 message loop.
func StartInputHook(cb HookCallbacks) (InputHook, error) {
	if err := procSetWindowsHookExW.Find(); err != nil {
		return nil, fmt.Errorf("load SetWindowsHookExW: %w", err)
	}
	initWinHookCallbacks()

	h := &winInputHook{
		cb:   cb,
		done: make(chan struct{}),
	}
	if !activeWinHook.CompareAndSwap(nil, h) {
		return nil, errors.New("kvm input hook is already active")
	}

	started := make(chan error, 1)
	go h.runLoop(started)

	if err := <-started; err != nil {
		activeWinHook.CompareAndSwap(h, nil)
		return nil, err
	}
	return h, nil
}

func (h *winInputHook) runLoop(started chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(h.done)
	defer activeWinHook.CompareAndSwap(h, nil)

	tid, _, _ := procGetCurrentTID.Call()
	h.threadID.Store(uint32(tid))

	// Ensure a Win32 message queue exists before exposing threadID to Close().
	var msg winMsg
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)

	hMod, _, _ := procGetModuleHandleW.Call(0)
	mouseHook, _, mErr := procSetWindowsHookExW.Call(whMouseLL, winMouseProcPtr, hMod, 0)
	if mouseHook == 0 {
		started <- fmt.Errorf("install WH_MOUSE_LL hook: %w", mErr)
		return
	}
	defer procUnhookWindowsHook.Call(mouseHook)

	kbdHook, _, kErr := procSetWindowsHookExW.Call(whKeyboardLL, winKeyboardProcPtr, hMod, 0)
	if kbdHook == 0 {
		started <- fmt.Errorf("install WH_KEYBOARD_LL hook: %w", kErr)
		return
	}
	defer procUnhookWindowsHook.Call(kbdHook)

	started <- nil

	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		// GetMessageW returns 0 on WM_QUIT and -1 (^uintptr(0)) on error.
		if ret == 0 || int32(ret) == -1 {
			return
		}
	}
}

func (h *winInputHook) SetRemote(remote bool, anchorX, anchorY int) {
	if remote {
		h.anchorX.Store(int32(anchorX))
		h.anchorY.Store(int32(anchorY))
		h.remote.Store(true)
		SetCursorPosition(anchorX, anchorY)
		return
	}
	h.remote.Store(false)
}

func (h *winInputHook) WarpAndRelease(x, y int) {
	h.remote.Store(false)
	SetCursorPosition(x, y)
}

func (h *winInputHook) Close() error {
	h.closeOnce.Do(func() {
		h.remote.Store(false)
		if tid := h.threadID.Load(); tid != 0 {
			for range 5 {
				ok, _, _ := procPostThreadMsgW.Call(uintptr(tid), wmQuit, 0, 0)
				if ok != 0 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		select {
		case <-h.done:
		case <-time.After(2 * time.Second):
		}
		activeWinHook.CompareAndSwap(h, nil)
	})
	return nil
}

func winMouseHookProc(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode < 0 {
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}
	h := activeWinHook.Load()
	if h == nil || lParam == 0 {
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}
	var info msllHookStruct
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&info)), lParam, unsafe.Sizeof(info))
	if info.Flags&llmhfInjected != 0 {
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}

	if !h.remote.Load() {
		switch wParam {
		case wmMouseMove:
			if h.cb.OnLocalMove != nil {
				bounds := VirtualScreenBounds()
				if enter, ax, ay := h.cb.OnLocalMove(int(info.Pt.X), int(info.Pt.Y), bounds); enter {
					h.SetRemote(true, ax, ay)
					return 1
				}
			}
		case wmLButtonDown:
			if h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(MouseBtnLeft, true)
			}
		case wmLButtonUp:
			if h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(MouseBtnLeft, false)
			}
		case wmRButtonDown:
			if h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(MouseBtnRight, true)
			}
		case wmRButtonUp:
			if h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(MouseBtnRight, false)
			}
		case wmMButtonDown:
			if h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(MouseBtnMiddle, true)
			}
		case wmMButtonUp:
			if h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(MouseBtnMiddle, false)
			}
		case wmXButtonDown, wmXButtonUp:
			if h.cb.OnLocalMouseButton != nil {
				down := wParam == wmXButtonDown
				switch uint16(info.MouseData >> 16) {
				case 1:
					h.cb.OnLocalMouseButton(MouseBtnX1, down)
				case 2:
					h.cb.OnLocalMouseButton(MouseBtnX2, down)
				}
			}
		}
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}

	// Remote mode: swallow all local mouse events and emit relative/button/wheel messages.
	switch wParam {
	case wmMouseMove:
		ax := int(h.anchorX.Load())
		ay := int(h.anchorY.Load())
		dx := int(info.Pt.X) - ax
		dy := int(info.Pt.Y) - ay
		if (dx != 0 || dy != 0) && h.cb.OnRemoteMoveRel != nil {
			h.cb.OnRemoteMoveRel(dx, dy)
		}
		return 1
	case wmLButtonDown:
		if h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton("left", true)
		}
		return 1
	case wmLButtonUp:
		if h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton("left", false)
		}
		return 1
	case wmRButtonDown:
		if h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton("right", true)
		}
		return 1
	case wmRButtonUp:
		if h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton("right", false)
		}
		return 1
	case wmMButtonDown:
		if h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton("middle", true)
		}
		return 1
	case wmMButtonUp:
		if h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton("middle", false)
		}
		return 1
	case wmXButtonDown, wmXButtonUp:
		down := wParam == wmXButtonDown
		xbtn := uint16(info.MouseData >> 16)
		if h.cb.OnRemoteButton != nil {
			switch xbtn {
			case 1:
				h.cb.OnRemoteButton("back", down)
			case 2:
				h.cb.OnRemoteButton("forward", down)
			}
		}
		return 1
	case wmMouseWheel:
		if h.cb.OnRemoteWheel != nil {
			delta := int16(info.MouseData >> 16)
			// Match internal/input CSS-pixel convention: positive Win32 wheel (scroll up)
			// maps to negative DeltaY.
			h.cb.OnRemoteWheel(0, -float64(delta)*(100.0/120.0))
		}
		return 1
	case wmMouseHWheel:
		if h.cb.OnRemoteWheel != nil {
			delta := int16(info.MouseData >> 16)
			h.cb.OnRemoteWheel(float64(delta)*(100.0/120.0), 0)
		}
		return 1
	}

	return 1
}

func winKeyboardHookProc(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode < 0 {
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}
	h := activeWinHook.Load()
	if h == nil || lParam == 0 {
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}
	var info kbdllHookStruct
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&info)), lParam, unsafe.Sizeof(info))
	if info.Flags&llkhfInjected != 0 {
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}

	var down bool
	switch wParam {
	case wmKeyDown, wmSysKeyDown:
		down = true
	case wmKeyUp, wmSysKeyUp:
		down = false
	default:
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}

	code := WinKeyToDOMCode(info.VkCode, info.ScanCode, info.Flags)
	if !h.remote.Load() {
		if code != "" && h.cb.OnLocalKey != nil && h.cb.OnLocalKey(code, down) {
			return 1
		}
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}

	if code == "" {
		return 1
	}
	if h.cb.OnRemoteKey != nil {
		if h.cb.OnRemoteKey(code, down) {
			return 1
		}
		r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
		return r
	}
	return 1
}
