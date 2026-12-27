package curtain

import (
	"cmp"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	u                = windows.NewLazySystemDLL("user32.dll")
	g                = windows.NewLazySystemDLL("gdi32.dll")
	dwm              = windows.NewLazySystemDLL("dwmapi.dll")
	moduleHandle     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	dwmAttribute     = dwm.NewProc("DwmGetWindowAttribute")
	dwmComposition   = dwm.NewProc("DwmIsCompositionEnabled")
	openInputDesktop = u.NewProc("OpenInputDesktop")
	closeDesktop     = u.NewProc("CloseDesktop")
	getThreadDesktop = u.NewProc("GetThreadDesktop")
	userInfo         = u.NewProc("GetUserObjectInformationW")
	setDPI           = u.NewProc("SetThreadDpiAwarenessContext")
	registerClass    = u.NewProc("RegisterClassExW")
	unregisterClass  = u.NewProc("UnregisterClassW")
	createWindow     = u.NewProc("CreateWindowExW")
	destroyWindow    = u.NewProc("DestroyWindow")
	updateWindow     = u.NewProc("UpdateWindow")
	getRect          = u.NewProc("GetWindowRect")
	getWindowLong    = u.NewProc("GetWindowLongW")
	isVisible        = u.NewProc("IsWindowVisible")
	isIconic         = u.NewProc("IsIconic")
	setAlpha         = u.NewProc("SetLayeredWindowAttributes")
	getAlpha         = u.NewProc("GetLayeredWindowAttributes")
	getAffinity      = u.NewProc("GetWindowDisplayAffinity")
	setAffinity      = u.NewProc("SetWindowDisplayAffinity")
	setPos           = u.NewProc("SetWindowPos")
	enumMonitors     = u.NewProc("EnumDisplayMonitors")
	monitorInfo      = u.NewProc("GetMonitorInfoW")
	registerHotKey   = u.NewProc("RegisterHotKey")
	unregisterHotKey = u.NewProc("UnregisterHotKey")
	peekMessage      = u.NewProc("PeekMessageW")
	dispatchMessage  = u.NewProc("DispatchMessageW")
	defaultProc      = u.NewProc("DefWindowProcW")
	beginPaint       = u.NewProc("BeginPaint")
	endPaint         = u.NewProc("EndPaint")
	drawText         = u.NewProc("DrawTextW")
	getClientRect    = u.NewProc("GetClientRect")
	stockObject      = g.NewProc("GetStockObject")
	createFont       = g.NewProc("CreateFontW")
	selectObject     = g.NewProc("SelectObject")
	deleteObject     = g.NewProc("DeleteObject")
	setColor         = g.NewProc("SetTextColor")
	setBkMode        = g.NewProc("SetBkMode")
	windowProc       = windows.NewCallback(handleWindow)
	enumProc         = windows.NewCallback(addMonitor)
)

const (
	// WS_EX_NOACTIVATE | WS_EX_LAYERED | WS_EX_TOOLWINDOW |
	// WS_EX_TRANSPARENT | WS_EX_TOPMOST. Never focus or intercept clicks.
	coverStyle = 0x08000000 | 0x80000 | 0x80 | 0x20 | 8
	hotkeyID   = 0x5801
)

type windowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}

type paintStruct struct {
	DC                 uintptr
	Erase              int32
	Area               rect
	Restore, IncUpdate int32
	Reserved           [32]byte
}

type message struct {
	Window         uintptr
	ID             uint32
	WParam, LParam uintptr
	Time           uint32
	X, Y           int32
	Private        uint32
}

func onThread() *cover {
	c := current.Load()
	if c != nil && c.thread == windows.GetCurrentThreadId() {
		return c
	}
	return nil
}

func addMonitor(monitor, _ uintptr, bounds *rect, _ uintptr) uintptr {
	c := onThread()
	if c == nil {
		return 0
	}
	if bounds == nil || len(c.enumerated) >= maxScreens {
		c.enumFailed = true
		return 0
	}
	var info struct {
		Size          uint32
		Monitor, Work rect
		Flags         uint32
		Device        [32]uint16
	}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, _ := monitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 || info.Monitor != *bounds {
		c.enumFailed = true
		return 0
	}
	c.enumerated = append(c.enumerated, screen{monitor, *bounds, info.Device})
	return 1
}

func (c *cover) screens() []screen {
	c.enumerated = nil
	c.enumFailed = false
	ok, _, _ := enumMonitors.Call(0, 0, enumProc, 0)
	if ok == 0 || c.enumFailed {
		return nil
	}
	result := c.enumerated
	slices.SortFunc(result, func(a, b screen) int { return cmp.Compare(a.Monitor, b.Monitor) })
	return result
}

func handleWindow(h uintptr, msg uint32, w, l uintptr) uintptr {
	if c := onThread(); c != nil {
		switch msg {
		case 0x000f: // WM_PAINT
			c.painted[h] = paint(h, c.lines())
			if !c.painted[h] {
				c.stop("无法绘制现场遮挡提示")
			}
			return 0
		case 0x0010: // WM_CLOSE
			c.stop("机主结束了现场遮挡")
			return 0
		case 0x007e, 0x02e0, 0x031e: // display, DPI or composition change
			c.stop("显示器布局或桌面合成已变化")
			return 0
		case 0x0312: // WM_HOTKEY
			if w == hotkeyID {
				c.stop("机主使用紧急快捷键结束遮挡")
			}
			return 0
		case 0x00ff: // WM_INPUT. Never request its data. User32 handles cleanup.
			c.stop("检测到本机输入活动，现场遮挡已中止")
		case 0x0002, 0x0016: // WM_DESTROY / WM_ENDSESSION
			c.stop("现场遮挡窗口或登录会话已结束")
		}
	}
	result, _, _ := defaultProc.Call(h, uintptr(msg), w, l)
	return result
}

func (c *cover) pump() {
	// Limit each pass so a flood cannot postpone the exit deadline.
	var msg message
	for _, h := range c.windows {
		for range 16 {
			ok, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&msg)), h, 0, 0, 1)
			if ok == 0 {
				break
			}
			if msg.ID == 0x12 {
				c.stop("遮挡消息循环已停止")
				return
			}
			dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}

func (c *cover) lines() []string {
	if c.preview {
		return []string{"邻桌 · 屏幕遮挡自检", "即将自动恢复，现场操作可提前结束", "Ctrl+Shift+F10 紧急结束", "键鼠未隔离"}
	}
	return []string{"邻桌 · 现场遮挡", "远程会话来源", c.source, "Ctrl+Shift+F10 紧急结束", "键鼠未隔离，现场操作将结束远控"}
}

// Only paint text in our own window. No screen or other window is read.
func paint(h uintptr, lines []string) bool {
	var p paintStruct
	dc, _, _ := beginPaint.Call(h, uintptr(unsafe.Pointer(&p)))
	if dc == 0 {
		return false
	}
	defer endPaint.Call(h, uintptr(unsafe.Pointer(&p)))
	var r rect
	if ok, _, _ := getClientRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return false
	}
	height := max(int32(12), min(r.Bottom/15, r.Right/24, int32(56)))
	step := height * 2
	y := (r.Bottom - int32(len(lines))*step) / 2
	if ok, _, _ := setBkMode.Call(dc, 1); ok == 0 {
		return false
	}
	if color, _, _ := setColor.Call(dc, 0xffffff); uint32(color) == 0xffffffff {
		return false
	}
	for i, text := range lines {
		size := height
		weight := uintptr(400)
		if i == 0 || i == len(lines)-2 {
			weight = 600
		}
		if len(text) > 32 && i == 2 {
			size = max(10, r.Right/35)
		}
		if !line(dc, text, rect{0, y, r.Right, y + step}, min(size, height), weight) {
			return false
		}
		y += step
	}
	return true
}

func line(dc uintptr, text string, bounds rect, height int32, weight uintptr) bool {
	face, _ := windows.UTF16PtrFromString("Microsoft YaHei UI")
	font, _, _ := createFont.Call(uintptr(-height), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 0, 0, uintptr(unsafe.Pointer(face)))
	if font == 0 {
		return false
	}
	defer deleteObject.Call(font)
	previous, _, _ := selectObject.Call(dc, font)
	if previous == 0 || previous == ^uintptr(0) {
		return false
	}
	defer selectObject.Call(dc, previous)
	label, _ := windows.UTF16PtrFromString(text)
	// DT_CENTER | DT_VCENTER | DT_SINGLELINE | DT_NOPREFIX
	rows, _, _ := drawText.Call(dc, uintptr(unsafe.Pointer(label)), ^uintptr(0), uintptr(unsafe.Pointer(&bounds)), 0x825)
	return rows != 0
}
