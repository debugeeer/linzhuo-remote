//go:build windows

package host

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	fgUser32                     = windows.NewLazySystemDLL("user32.dll")
	procGetForegroundWindow      = fgUser32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = fgUser32.NewProc("GetWindowThreadProcessId")
	procGetWindowTextW           = fgUser32.NewProc("GetWindowTextW")
)

// detectForegroundAppInfo inspects the active foreground window on Windows using
// least-privilege PROCESS_QUERY_LIMITED_INFORMATION. Raw values stay strictly
// local and are only fed into ClassifyForegroundAppWithRules.
func detectForegroundAppInfo() foregroundAppRawInfo {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return foregroundAppRawInfo{}
	}

	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return foregroundAppRawInfo{}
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

	return foregroundAppRawInfo{
		ExeName:     exeName,
		WindowTitle: title,
	}
}

func detectForegroundApp() ForegroundGuardResult {
	info := detectForegroundAppInfo()
	return ClassifyForegroundApp(info.ExeName, info.WindowTitle, info.BundleID)
}
