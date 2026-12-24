//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"lanremote/internal/capture"
)

// The desktop app and unattended service can be updated independently.
// Only report the version of a running console instance, never its path.
func logConsoleComponents() {
	log.Printf("[service-agent] display drivers: %s", capture.DisplayDriverSummary())
	// Let the temporary service update helper finish before enumerating.
	time.Sleep(5 * time.Second)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	var session uint32
	if windows.ProcessIdToSessionId(uint32(os.Getpid()), &session) != nil {
		return
	}
	desktop := "not-running"
	dwm := false
	for err = windows.Process32First(snap, &p); err == nil; err = windows.Process32Next(snap, &p) {
		if p.ProcessID == uint32(os.Getpid()) {
			continue
		}
		name := strings.ToLower(windows.UTF16ToString(p.ExeFile[:]))
		if name != "linzhuo.exe" && name != "dwm.exe" {
			continue
		}
		var sid uint32
		if windows.ProcessIdToSessionId(p.ProcessID, &sid) != nil || sid != session {
			continue
		}
		if name == "dwm.exe" {
			dwm = true
			continue
		}
		if v := consoleAppVersion(p.ProcessID); desktop == "not-running" || (len(v) > 0 && v[0] >= '0' && v[0] <= '9') {
			desktop = v
		}
	}
	log.Printf("[service-agent] console desktop=%s dwm=%t", desktop, dwm)
}

func consoleAppVersion(pid uint32) string {
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "unavailable"
	}
	defer windows.CloseHandle(proc)
	var path [1024]uint16
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(proc, 0, &path[0], &n) != nil {
		return "no-path"
	}
	file := windows.UTF16ToString(path[:n])
	file = strings.TrimPrefix(file, "\\\\?\\")
	file = strings.TrimPrefix(file, "\\??\\")
	if len(file) < 4 || file[1:3] != ":\\" {
		return "no-drive-letter"
	}
	if !strings.HasSuffix(strings.ToLower(file), "\\linzhuo.exe") {
		return "exe-renamed"
	}
	drive, err := windows.UTF16PtrFromString(file[:3])
	if err != nil || windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return "nonlocal"
	}
	size, err := windows.GetFileVersionInfoSize(file, nil)
	if err != nil || size == 0 || size > 1<<20 {
		return "unversioned"
	}
	buf := make([]byte, size)
	if windows.GetFileVersionInfo(file, 0, size, unsafe.Pointer(&buf[0])) != nil {
		return "no-version-resource"
	}
	var v *windows.VS_FIXEDFILEINFO
	if windows.VerQueryValue(unsafe.Pointer(&buf[0]), "\\", unsafe.Pointer(&v), &n) != nil || v == nil || n < uint32(unsafe.Sizeof(*v)) || v.Signature != 0xFEEF04BD {
		return "invalid-version-resource"
	}
	return fmt.Sprintf("%d.%d.%d.%d", v.FileVersionMS>>16, v.FileVersionMS&65535, v.FileVersionLS>>16, v.FileVersionLS&65535)
}
