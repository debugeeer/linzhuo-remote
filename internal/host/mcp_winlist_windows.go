//go:build windows

package host

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procEnumWindows        = fgUser32.NewProc("EnumWindows")
	procIsWindowVisible    = fgUser32.NewProc("IsWindowVisible")
	procIsIconic           = fgUser32.NewProc("IsIconic")
	procGetWindowRect      = fgUser32.NewProc("GetWindowRect")
	procGetWindowLongW     = fgUser32.NewProc("GetWindowLongW")
	procShowWindow         = fgUser32.NewProc("ShowWindow")
	procSetForegroundWin   = fgUser32.NewProc("SetForegroundWindow")
	procBringWindowToTop   = fgUser32.NewProc("BringWindowToTop")
	procIsWindow           = fgUser32.NewProc("IsWindow")
	procGetWindowTextLenW  = fgUser32.NewProc("GetWindowTextLengthW")
)

const (
	winGWLExStyle     = ^uintptr(19) // -20 (GWL_EXSTYLE)
	winWSExToolWindow = 0x00000080
	winSWRestore      = 9
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func enumerateDesktopWindows() ([]rawDesktopWindow, error) {
	var results []rawDesktopWindow
	withHostInputDesktop(func() {
		fgHwnd, _, _ := procGetForegroundWindow.Call()

		cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			if len(results) >= maxMCPListedWindows*2 {
				return 0
			}
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			exStyle, _, _ := procGetWindowLongW.Call(hwnd, winGWLExStyle)
			if exStyle&winWSExToolWindow != 0 {
				return 1
			}
			titleLen, _, _ := procGetWindowTextLenW.Call(hwnd)
			if titleLen == 0 {
				return 1
			}

			var titleBuf [256]uint16
			n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
			if n == 0 {
				return 1
			}
			if int(n) > len(titleBuf) {
				n = uintptr(len(titleBuf))
			}
			title := strings.TrimSpace(syscall.UTF16ToString(titleBuf[:n]))
			if title == "" {
				return 1
			}

			var rect winRect
			_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
			width := int(rect.Right - rect.Left)
			height := int(rect.Bottom - rect.Top)
			iconic, _, _ := procIsIconic.Call(hwnd)
			minimized := iconic != 0
			if !minimized && (width <= 1 || height <= 1) {
				return 1
			}

			var pid uint32
			_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			var exeName string
			if pid != 0 {
				if hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil && hProc != 0 {
					var buf [windows.MAX_PATH]uint16
					size := uint32(len(buf))
					if err := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &size); err == nil && size > 0 {
						exeName = syscall.UTF16ToString(buf[:size])
					}
					_ = windows.CloseHandle(hProc)
				}
			}

			results = append(results, rawDesktopWindow{
				ID:        fmt.Sprintf("0x%x", hwnd),
				ExeName:   exeName,
				Title:     title,
				X:         int(rect.Left),
				Y:         int(rect.Top),
				Width:     width,
				Height:    height,
				Active:    hwnd == fgHwnd,
				Minimized: minimized,
			})
			return 1
		})

		_, _, _ = procEnumWindows.Call(cb, 0)
	})
	return results, nil
}

func focusDesktopWindow(windowID string) error {
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(windowID)), "0x")
	val, err := strconv.ParseUint(trimmed, 16, 64)
	if err != nil || val == 0 {
		return errors.New("无效的 Windows 窗口 ID")
	}
	hwnd := uintptr(val)
	var focusErr error
	withHostInputDesktop(func() {
		ok, _, _ := procIsWindow.Call(hwnd)
		if ok == 0 {
			focusErr = errors.New("目标窗口已关闭")
			return
		}
		iconic, _, _ := procIsIconic.Call(hwnd)
		if iconic != 0 {
			_, _, _ = procShowWindow.Call(hwnd, winSWRestore)
		}
		_, _, _ = procBringWindowToTop.Call(hwnd)
		_, _, _ = procSetForegroundWin.Call(hwnd)
	})
	return focusErr
}
