//go:build darwin && cgo

package kvm

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreGraphics -framework CoreFoundation

#include "hook_darwin.h"
*/
import "C"

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

const macBoundsCacheTTL = 500 * time.Millisecond

var (
	errMacAccessibilityRequired = errors.New("需要在「系统设置 → 隐私与安全性 → 辅助功能」中授予邻桌权限后，才能将此 Mac 作为无界漫游主控端")
	errMacEventTapCreateFailed  = errors.New("无法创建 macOS 全局输入监听（请确认已在「系统设置 → 隐私与安全性 → 辅助功能」中勾选并重新授权邻桌）")

	activeMacHook     atomic.Pointer[macInputHook]
	nextMacHookHandle atomic.Uint64
)

// ControllerHookSupported reports that macOS (with cgo) supports global
// CGEventTap KVM controller hooks.
func ControllerHookSupported() bool { return true }

type macInputHook struct {
	handleID uint64
	cb       HookCallbacks

	remote    atomic.Bool
	anchorX   atomic.Int32
	anchorY   atomic.Int32
	closeOnce sync.Once
	done      chan struct{}

	stateMu sync.Mutex
	state   *C.LinzhuoKVMTapState

	// Tap-thread-only fields (accessed exclusively inside linzhuoKVMGoHandleEvent
	// on the single dedicated CFRunLoop OS thread, requiring zero locks).
	flagsTracker MacFlagsTracker
	boundsCache  ScreenBounds
	boundsAt     time.Time
}

// StartInputHook installs a macOS session-level CGEventTap on a dedicated
// locked OS thread running a CFRunLoop. Requires Accessibility permission.
func StartInputHook(cb HookCallbacks) (InputHook, error) {
	if C.linzhuoKVMAXIsTrusted() == 0 {
		return nil, errMacAccessibilityRequired
	}

	h := &macInputHook{
		handleID: nextMacHookHandle.Add(1),
		cb:       cb,
		done:     make(chan struct{}),
	}
	h.flagsTracker.Init(uint64(C.linzhuoKVMCurrentModifierFlags()))

	if !activeMacHook.CompareAndSwap(nil, h) {
		return nil, errors.New("kvm input hook is already active")
	}

	started := make(chan error, 1)
	go h.runLoop(started)

	if err := <-started; err != nil {
		activeMacHook.CompareAndSwap(h, nil)
		return nil, err
	}
	return h, nil
}

func (h *macInputHook) runLoop(started chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(h.done)
	defer activeMacHook.CompareAndSwap(h, nil)

	st := C.linzhuoKVMTapCreate(C.uint64_t(h.handleID))
	if st == nil {
		if C.linzhuoKVMAXIsTrusted() == 0 {
			started <- errMacAccessibilityRequired
		} else {
			started <- errMacEventTapCreateFailed
		}
		return
	}

	h.stateMu.Lock()
	h.state = st
	h.stateMu.Unlock()

	started <- nil

	C.linzhuoKVMTapRun(st)
}

func (h *macInputHook) SetRemote(remote bool, anchorX, anchorY int) {
	if remote {
		h.anchorX.Store(int32(anchorX))
		h.anchorY.Store(int32(anchorY))
		h.remote.Store(true)
		C.linzhuoKVMEnterRemote(C.double(anchorX), C.double(anchorY))
		return
	}
	wasRemote := h.remote.Swap(false)
	if wasRemote {
		x, y := anchorX, anchorY
		if x == 0 && y == 0 {
			x = int(h.anchorX.Load())
			y = int(h.anchorY.Load())
		}
		C.linzhuoKVMWarpAndRelease(C.double(x), C.double(y))
		return
	}
	C.linzhuoKVMLeaveRemote()
}

func (h *macInputHook) WarpAndRelease(x, y int) {
	h.remote.Store(false)
	C.linzhuoKVMWarpAndRelease(C.double(x), C.double(y))
}

func (h *macInputHook) Close() error {
	h.closeOnce.Do(func() {
		h.remote.Store(false)
		C.linzhuoKVMLeaveRemote()

		h.stateMu.Lock()
		st := h.state
		h.stateMu.Unlock()

		if st != nil {
			C.linzhuoKVMTapStop(st)
		}
		select {
		case <-h.done:
			if st != nil {
				h.stateMu.Lock()
				h.state = nil
				h.stateMu.Unlock()
				C.linzhuoKVMTapDestroy(st)
			}
		case <-time.After(2 * time.Second):
		}
		activeMacHook.CompareAndSwap(h, nil)
	})
	return nil
}

func (h *macInputHook) cachedBounds() ScreenBounds {
	now := time.Now()
	if !h.boundsCache.Valid() || now.Sub(h.boundsAt) >= macBoundsCacheTTL {
		h.boundsCache = VirtualScreenBounds()
		h.boundsAt = now
	}
	return h.boundsCache
}

//export linzhuoKVMGoHandleEvent
func linzhuoKVMGoHandleEvent(handleID C.uint64_t, kind C.int32_t, a C.int64_t, b C.int64_t, c C.int64_t, d C.int64_t, e C.int64_t) C.int32_t {
	h := activeMacHook.Load()
	if h == nil || h.handleID != uint64(handleID) {
		return 0
	}

	remote := h.remote.Load()

	switch int32(kind) {
	case int32(C.LINZHUO_KVM_EV_MOUSE_MOVE):
		if !remote {
			if h.cb.OnLocalMove != nil {
				bounds := h.cachedBounds()
				if enter, ax, ay := h.cb.OnLocalMove(int(a), int(b), bounds); enter {
					h.SetRemote(true, ax, ay)
					return 1
				}
			}
			return 0
		}
		dx, dy := int(c), int(d)
		if (dx != 0 || dy != 0) && h.cb.OnRemoteMoveRel != nil {
			h.cb.OnRemoteMoveRel(dx, dy)
		}
		return 1

	case int32(C.LINZHUO_KVM_EV_MOUSE_DOWN), int32(C.LINZHUO_KVM_EV_MOUSE_UP):
		down := int32(kind) == int32(C.LINZHUO_KVM_EV_MOUSE_DOWN)
		wire, localMask, ok := MacMouseButtonToWire(int64(a))
		if !remote {
			if ok && h.cb.OnLocalMouseButton != nil {
				h.cb.OnLocalMouseButton(localMask, down)
			}
			return 0
		}
		if ok && h.cb.OnRemoteButton != nil {
			h.cb.OnRemoteButton(wire, down)
		}
		return 1

	case int32(C.LINZHUO_KVM_EV_SCROLL):
		if !remote {
			return 0
		}
		dx, dy := MacScrollToWheelDelta(e != 0, int64(a), int64(b), int64(c), int64(d))
		if (dx != 0 || dy != 0) && h.cb.OnRemoteWheel != nil {
			h.cb.OnRemoteWheel(dx, dy)
		}
		return 1

	case int32(C.LINZHUO_KVM_EV_KEY_DOWN), int32(C.LINZHUO_KVM_EV_KEY_UP):
		down := int32(kind) == int32(C.LINZHUO_KVM_EV_KEY_DOWN)
		code := MacKeyCodeToDOM(uint16(a))
		if !remote {
			if code != "" && h.cb.OnLocalKey != nil && h.cb.OnLocalKey(code, down) {
				return 1
			}
			return 0
		}
		if code == "" {
			return 1
		}
		if h.cb.OnRemoteKey != nil {
			if h.cb.OnRemoteKey(code, down) {
				return 1
			}
			return 0
		}
		return 1

	case int32(C.LINZHUO_KVM_EV_FLAGS_CHANGED):
		events := h.flagsTracker.HandleFlagsChanged(uint16(a), uint64(b))
		if !remote {
			if h.cb.OnLocalKey != nil {
				for _, ev := range events {
					_ = h.cb.OnLocalKey(ev.Code, ev.Down)
				}
			}
			return 0
		}
		swallow := true
		if h.cb.OnRemoteKey != nil {
			for _, ev := range events {
				if !h.cb.OnRemoteKey(ev.Code, ev.Down) {
					swallow = false
				}
			}
		}
		if swallow {
			return 1
		}
		return 0
	}

	return 0
}
