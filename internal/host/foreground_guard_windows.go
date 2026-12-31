//go:build windows

package host

import (
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/capture"
)

var (
	fgUser32                     = windows.NewLazySystemDLL("user32.dll")
	procGetForegroundWindow      = fgUser32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = fgUser32.NewProc("GetWindowThreadProcessId")
	procGetWindowTextW           = fgUser32.NewProc("GetWindowTextW")
	procHostOpenInputDesktop     = fgUser32.NewProc("OpenInputDesktop")
	procHostGetThreadDesktop     = fgUser32.NewProc("GetThreadDesktop")
	procHostSetThreadDesktop     = fgUser32.NewProc("SetThreadDesktop")
	procHostCloseDesktop         = fgUser32.NewProc("CloseDesktop")
)

// withHostInputDesktop temporarily binds the calling OS thread to the active
// Windows input desktop when running under LocalSystem (LinzhuoService), so
// GetForegroundWindow, EnumWindows, and SetForegroundWindow inspect/target the
// live interactive desktop instead of a background service desktop.
func withHostInputDesktop(fn func()) {
	if !capture.IsRunningAsSystem() {
		fn()
		return
	}
	const (
		desktopAll          = 0x000F01FF
		desktopReadAndEnum  = 0x0001 | 0x0040
	)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	prev, _, _ := procHostGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	hDesk, _, _ := procHostOpenInputDesktop.Call(0, 0, desktopAll)
	if hDesk == 0 {
		hDesk, _, _ = procHostOpenInputDesktop.Call(0, 0, desktopReadAndEnum)
	}
	if hDesk == 0 {
		fn()
		return
	}
	defer procHostCloseDesktop.Call(hDesk)

	switched := false
	if prev != 0 && hDesk != prev {
		if ok, _, _ := procHostSetThreadDesktop.Call(hDesk); ok != 0 {
			switched = true
		}
	}
	defer func() {
		if switched {
			_, _, _ = procHostSetThreadDesktop.Call(prev)
		}
	}()
	fn()
}

// detectForegroundAppInfo inspects the active foreground window on Windows using
// least-privilege PROCESS_QUERY_LIMITED_INFORMATION. Raw values stay strictly
// local and are only fed into ClassifyForegroundAppWithRules.
func detectForegroundAppInfo() foregroundAppRawInfo {
	var info foregroundAppRawInfo
	withHostInputDesktop(func() {
		hwnd, _, _ := procGetForegroundWindow.Call()
		if hwnd == 0 {
			return
		}

		var pid uint32
		_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 {
			return
		}

		var exeName string
		if hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil && hProc != 0 {
			defer windows.CloseHandle(hProc)
			var buf [windows.MAX_PATH]uint16
			size := uint32(len(buf))
			if err := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &size); err == nil && size > 0 {
				exeName = syscall.UTF16ToString(buf[:size])
			}
		}

		var title string
		var titleBuf [256]uint16
		if n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf))); n > 0 {
			if int(n) > len(titleBuf) {
				n = uintptr(len(titleBuf))
			}
			title = syscall.UTF16ToString(titleBuf[:n])
		}

		info = foregroundAppRawInfo{
			ExeName:     exeName,
			WindowTitle: title,
		}
	})
	return info
}

func detectForegroundApp() ForegroundGuardResult {
	info := detectForegroundAppInfo()
	return ClassifyForegroundApp(info.ExeName, info.WindowTitle, info.BundleID)
}
