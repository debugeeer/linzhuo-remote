//go:build darwin && cgo

// Package curtain owns the local, reversible cover. It never suppresses
// input. On-site activity requests immediate termination of the session.
package curtain

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework IOKit -framework CoreGraphics
#include <stdint.h>
#include <stdlib.h>

int lzCoverSupported(void);
uintptr_t lzCoverShow(const char *source);
int lzCoverState(uintptr_t handle, uint32_t *display, uint32_t *panel, uint32_t *button, uint32_t *beat);
void lzCoverHide(uintptr_t handle);
*/
import "C"

import (
	"context"
	"errors"
	"net/netip"
	"sync/atomic"
	"time"
	"unsafe"
)

var running atomic.Bool

func Supported() bool {
	return C.lzCoverSupported() != 0
}

func sourceAddress(source string) (string, error) {
	ip, err := netip.ParseAddr(source)
	if err != nil {
		addr, err := netip.ParseAddrPort(source)
		if err != nil {
			return "", errors.New("无法确认保密会话来源")
		}
		ip = addr.Addr()
	}
	ip = ip.WithZone("").Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() {
		return "", errors.New("无法确认保密会话来源")
	}
	return ip.String(), nil
}

// The host owns ctx independently of capture, so the cover remains visible
// through remote disconnect and the final lock attempt.
func Run(ctx context.Context, source string, exclude func(uint32, uint32, uint32) bool, ready func(int), interrupt func(string)) error {
	if ctx == nil || exclude == nil || ready == nil || interrupt == nil || !Supported() {
		return errors.New("当前 macOS 桌面不支持现场遮挡")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	peer, err := sourceAddress(source)
	if err != nil {
		return err
	}
	if !running.CompareAndSwap(false, true) {
		return errors.New("已有现场遮挡会话")
	}
	defer running.Store(false)
	addr := C.CString(peer)
	handle := C.lzCoverShow(addr)
	C.free(unsafe.Pointer(addr))
	if handle == 0 {
		return errors.New("无法准备本机遮挡窗口")
	}
	defer C.lzCoverHide(handle)
	stop := func(reason string) error {
		interrupt(reason)
		select {
		case <-ctx.Done():
		case <-time.After(8 * time.Second):
			return errors.New("等待锁屏回执超时")
		}
		return nil
	}
	poll := time.NewTicker(30 * time.Millisecond)
	defer poll.Stop()
	now := time.Now()
	deadline := now.Add(15 * time.Minute)
	lastBeat := now
	var generation C.uint32_t
	var requested, confirmed bool
	applied := make(chan bool, 1)
	for {
		select {
		case <-ctx.Done():
			return nil
		case ok := <-applied:
			if !ok {
				return stop("无法确认 ScreenCaptureKit 已排除本机遮挡窗口")
			}
			confirmed = true
		case now = <-poll.C:
		}
		var display, panel, button, beat C.uint32_t
		state := C.lzCoverState(handle, &display, &panel, &button, &beat)
		if beat != generation {
			generation, lastBeat = beat, now
		}
		switch {
		case state == -2:
			return stop("现场操作已中断保密会话")
		case state == -3:
			return stop("本机显示器或工作空间已变化")
		case state < 0 || now.Sub(lastBeat) > time.Second:
			return stop("现场提示或紧急退出不可用")
		case !now.Before(deadline):
			return stop("现场遮挡已达 15 分钟上限")
		case state == 1 && !requested:
			requested = true
			go func(d, w, b uint32) {
				applied <- exclude(d, w, b)
			}(uint32(display), uint32(panel), uint32(button))
		case state == 1 && confirmed:
			confirmed = false
			ready(1)
		}
	}
}
