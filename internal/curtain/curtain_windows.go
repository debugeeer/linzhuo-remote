// Package curtain provides a visible, explicitly reversible on-site screen
// cover. It does not isolate input, capture pixels or guarantee what a viewer
// sees. Only the owner-authorized host session is allowed to start it.
package curtain

import (
	"context"
	"errors"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	lifetime   = 15 * time.Minute
	stopGrace  = 2 * time.Second
	maxScreens = 32
)

type rect struct{ Left, Top, Right, Bottom int32 }
type screen struct {
	Monitor uintptr
	Bounds  rect
	Device  [32]uint16
}

func validLayout(layout []screen) bool {
	if len(layout) == 0 || len(layout) > maxScreens {
		return false
	}
	for i, s := range layout {
		r := s.Bounds
		w, h := int64(r.Right)-int64(r.Left), int64(r.Bottom)-int64(r.Top)
		// Refuse layouts too small for a legible emergency instruction.
		if s.Monitor == 0 || s.Device[0] == 0 || w < 320 || h < 200 || w > 65535 || h > 65535 {
			return false
		}
		for _, other := range layout[:i] {
			q := other.Bounds
			if other.Monitor == s.Monitor || other.Device == s.Device ||
				(r.Left < q.Right && q.Left < r.Right && r.Top < q.Bottom && q.Top < r.Bottom) {
				return false
			}
		}
	}
	return true
}

func sourceAddress(source string) (string, error) {
	ip, err := netip.ParseAddr(source)
	if err != nil {
		endpoint, e := netip.ParseAddrPort(source)
		if e != nil {
			return "", errors.New("无法确认遮挡会话来源")
		}
		ip = endpoint.Addr()
	}
	ip = ip.WithZone("").Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() {
		return "", errors.New("无法确认遮挡会话来源")
	}
	return ip.String(), nil
}

// Exactly one native window group per process. User32 dispatches all window
// callbacks on the creating thread, which remains locked throughout a run.
type cover struct {
	source     string
	thread     uint32
	layout     []screen
	windows    []uintptr
	hotkey     bool
	preview    bool
	activity   bool
	reason     string
	enumerated []screen
	enumFailed bool
	painted    map[uintptr]bool
}

var current atomic.Pointer[cover]

func (c *cover) stop(reason string) {
	if c.reason == "" {
		c.reason = reason
	}
}

// Supported is a capability hint; the interactive desktop, hotkey and windows
// are checked again at activation time.
func Supported() bool {
	v := windows.RtlGetVersion()
	return v != nil && v.MajorVersion >= 10 && v.BuildNumber >= 19041 &&
		setDPI.Find() == nil && dwmComposition.Find() == nil && composing()
}

func composing() bool {
	var enabled int32
	hr, _, _ := dwmComposition.Call(uintptr(unsafe.Pointer(&enabled)))
	return int32(hr) == 0 && enabled != 0
}

func defaultDesktop() bool {
	var sid uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sid) != nil || sid == 0 ||
		sid == ^uint32(0) || sid != windows.WTSGetActiveConsoleSessionId() {
		return false
	}
	input, _, _ := openInputDesktop.Call(0, 0, 1) // DESKTOP_READOBJECTS only
	if input == 0 {
		return false
	}
	defer closeDesktop.Call(input)
	thread, _, _ := getThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	for _, desk := range []uintptr{thread, input} {
		var buf [128]uint16
		var n uint32
		ok, _, _ := userInfo.Call(desk, 2, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&n)))
		if ok == 0 || !strings.EqualFold(windows.UTF16ToString(buf[:]), "Default") {
			return false
		}
	}
	return true
}

// Check probes only this process's own hidden, never-shown windows. It never
// captures content, reserves a hotkey or verifies any physical display.
func Check() (int, error) {
	var count int
	err := withWindows(context.Background(), "本机检查", false, false, func(c *cover) {
		count = len(c.windows)
	})
	return count, err
}

// Run blocks until ctx is canceled or protection is interrupted. The host
// must only cancel after its lock request. Both callbacks must be nonblocking.
func Run(ctx context.Context, source string, ready func(monitors int), interrupt func(reason string)) error {
	if ctx == nil || ready == nil || interrupt == nil {
		return errors.New("缺少遮挡会话参数")
	}
	addr, err := sourceAddress(source)
	if err != nil {
		return err
	}
	return display(ctx, addr, false, ready, interrupt)
}

func display(ctx context.Context, addr string, preview bool, ready func(int), interrupt func(string)) error {
	return withWindows(ctx, addr, true, preview, func(c *cover) {
		expiry := time.Now().Add(lifetime)
		ready(len(c.windows))
		tick := time.NewTicker(32 * time.Millisecond)
		defer tick.Stop()
		nextCheck := time.Now()
		var closing time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			c.pump()
			now := time.Now()
			if !closing.IsZero() {
				if !now.Before(closing) {
					return
				}
				continue
			}
			if !now.Before(expiry) {
				c.stop("现场遮挡已达 15 分钟上限")
			}
			if !now.Before(nextCheck) && c.reason == "" {
				if err := c.verify(true); err != nil {
					c.stop(err.Error())
				}
				nextCheck = now.Add(250 * time.Millisecond)
			}
			if c.reason != "" {
				closing = now.Add(stopGrace)
				interrupt(c.reason)
				if preview {
					return
				}
			}
		}
	})
}

func withWindows(ctx context.Context, source string, show, preview bool, run func(*cover)) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !Supported() {
		return errors.New("现场遮挡需要 Windows 10 2004 及以上版本和桌面合成")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	c := &cover{thread: windows.GetCurrentThreadId(), source: source, painted: make(map[uintptr]bool)}
	c.preview = preview
	if !current.CompareAndSwap(nil, c) {
		return errors.New("已有遮挡或检查正在进行")
	}
	defer current.Store(nil)
	if !defaultDesktop() {
		return errors.New("需要当前控制台的普通桌面")
	}
	oldDPI, _, _ := setDPI.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	if oldDPI == 0 {
		return errors.New("无法确认显示缩放")
	}
	defer setDPI.Call(oldDPI)
	c.layout = c.screens()
	if !validLayout(c.layout) {
		return errors.New("无法确认各显示器范围或提示空间不足")
	}
	instance, _, _ := moduleHandle.Call(0)
	brush, _, _ := stockObject.Call(4) // BLACK_BRUSH
	className, _ := windows.UTF16PtrFromString("Linzhuo.VisibleCurtain")
	wc := windowClass{Proc: windowProc, Instance: instance, Background: brush, Name: className}
	wc.Size = uint32(unsafe.Sizeof(wc))
	atom, _, _ := registerClass.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return errors.New("无法注册本机遮挡窗口")
	}
	defer func() {
		removed := c.cleanup()
		ok, _, _ := unregisterClass.Call(atom, instance)
		if !removed || ok == 0 {
			err = errors.New("未能确认遮挡窗口清理完成")
		}
	}()
	title, _ := windows.UTF16PtrFromString("邻桌 · 现场遮挡")
	for _, s := range c.layout {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := s.Bounds
		h, _, _ := createWindow.Call(coverStyle, atom, uintptr(unsafe.Pointer(title)), 0x80000000,
			uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0, 0, instance, 0)
		if h == 0 {
			return errors.New("无法创建本机遮挡窗口")
		}
		c.windows = append(c.windows, h)
		if ok, _, _ := setAlpha.Call(h, 0, 255, 2); ok == 0 {
			return errors.New("无法设置遮挡窗口不透明度")
		}
		if ok, _, _ := setAffinity.Call(h, 0x11); ok == 0 {
			return errors.New("系统不支持排除遮挡窗口采集")
		}
	}
	if err := c.verify(false); err != nil {
		return err
	}
	if show {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Ctrl+Shift+F10, without auto-repeat. Never block the keyboard.
		ok, _, _ := registerHotKey.Call(c.windows[0], hotkeyID, 0x4006, 0x79)
		if ok == 0 {
			return errors.New("本机紧急退出快捷键 Ctrl+Shift+F10 不可用")
		}
		c.hotkey = true
		if !watchActivity(c.windows[0]) {
			return errors.New("现场活动退出通知不可用或已被本进程占用")
		}
		c.activity = true
		for i, h := range c.windows {
			r := c.layout[i].Bounds
			if ok, _, _ := setPos.Call(h, ^uintptr(0), uintptr(r.Left), uintptr(r.Top),
				uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0x50); ok == 0 {
				return errors.New("无法显示所有遮挡窗口")
			}
			updateWindow.Call(h)
		}
		c.pump()
		if err := c.verify(true); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run(c)
	return nil
}

func (c *cover) cleanup() bool {
	removed := true
	if c.activity {
		removed = stopActivity(c.windows[0])
	}
	if c.hotkey {
		if ok, _, _ := unregisterHotKey.Call(c.windows[0], hotkeyID); ok == 0 {
			removed = false
		}
	}
	for _, h := range c.windows {
		if ok, _, _ := destroyWindow.Call(h); ok == 0 {
			removed = false
		}
	}
	return removed
}

func (c *cover) verify(visible bool) error {
	if c.reason != "" {
		return errors.New(c.reason)
	}
	if !defaultDesktop() || !composing() {
		return errors.New("本机桌面或合成状态已变化")
	}
	if !slices.Equal(c.layout, c.screens()) {
		return errors.New("显示器布局已变化")
	}
	if visible && !activityRegistered(c.windows[0]) {
		return errors.New("现场活动退出通知已失效")
	}
	for i, h := range c.windows {
		var r rect
		var affinity uint32
		var alpha byte
		var flags uint32
		if ok, _, _ := getAlpha.Call(h, 0, uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags))); ok == 0 || flags != 2 || alpha != 255 {
			return errors.New("未能确认遮挡窗口完全不透明")
		}
		if ok, _, _ := getAffinity.Call(h, uintptr(unsafe.Pointer(&affinity))); ok == 0 || affinity != 0x11 {
			return errors.New("未能确认排除遮挡窗口采集")
		}
		if ok, _, _ := getRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 || r != c.layout[i].Bounds {
			return errors.New("遮挡窗口范围与显示器不符")
		}
		if visible {
			var cloaked uint32
			hr, _, _ := dwmAttribute.Call(h, 14, uintptr(unsafe.Pointer(&cloaked)), 4)
			style, _, _ := getWindowLong.Call(h, ^uintptr(19))
			shown, _, _ := isVisible.Call(h)
			iconic, _, _ := isIconic.Call(h)
			if int32(hr) != 0 || cloaked != 0 || shown == 0 || iconic != 0 || style&coverStyle != coverStyle || !c.painted[h] {
				return errors.New("无法确认全部遮挡提示窗口可见")
			}
		}
	}
	return nil
}
