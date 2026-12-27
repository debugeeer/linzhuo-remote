//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"lanremote/internal/diag"
	"lanremote/internal/netrelay"
	"lanremote/internal/update"
)

const (
	installIdle byte = iota
	installHeld
	installRecovery
	installUnknown
	installManaged
)

// A matching, pre-existing proxy has no restore journal but still has a
// live lease. Check the lock itself without creating or deleting anything.
func installProxyLease(dir string) byte {
	idle := installIdle
	if _, err := os.Lstat(filepath.Join(dir, "netrelay-state.json")); err == nil {
		idle = installRecovery
	} else if !errors.Is(err, os.ErrNotExist) {
		return installUnknown
	}
	f, err := os.Open(filepath.Join(dir, "netrelay-state.lock"))
	if errors.Is(err, os.ErrNotExist) {
		return idle
	}
	if err != nil {
		return installUnknown
	}
	defer f.Close()
	var ov windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		if _, err := os.Lstat(filepath.Join(dir, "netrelay-state.json")); err == nil {
			return installManaged
		} else if !errors.Is(err, os.ErrNotExist) {
			return installUnknown
		}
		return installHeld
	}
	if err != nil {
		return installUnknown
	}
	defer windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
	if _, err := os.Lstat(filepath.Join(dir, "netrelay-state.json")); !errors.Is(err, os.ErrNotExist) {
		return installRecovery
	}
	return installIdle
}

func reportInstallProxy(autoStart byte) (byte, bool) {
	lease, system := installUnknown, byte(0)
	if base, err := os.UserConfigDir(); err == nil && !windows.GetCurrentProcessToken().IsElevated() {
		dir := filepath.Join(base, "Linzhuo")
		lease = installProxyLease(dir)
		if ep := netrelay.CurrentLANProxy(); ep.IsValid() {
			system = 1
			path := filepath.Join(dir, "netrelay.json")
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() < 4096 {
				var cfg netrelay.Config
				if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &cfg) == nil &&
					cfg.Mode == "client" && cfg.System && cfg.Validate() == nil && cfg.Host == ep.Addr().String() && cfg.Port == ep.Port() {
					system = 2
				}
			}
		}
	}
	if kind, err := windows.GetFileType(windows.Handle(os.Stdout.Fd())); err == nil && kind == windows.FILE_TYPE_PIPE {
		var cleanup byte
		if desktopInstall == "once" {
			cleanup = cleanupUserInstall()
		}
		_, _ = os.Stdout.Write([]byte{lease, system, autoStart, cleanup})
	}
	return lease, system == 2
}

func canFinishUserInstall(continueUnchanged bool) bool {
	dir, err := os.UserConfigDir()
	if err != nil || windows.GetCurrentProcessToken().IsElevated() {
		return false
	}
	lease := installProxyLease(filepath.Join(dir, "Linzhuo"))
	if desktopInstall == "resume" && lease == installManaged {
		return resumeManagedProxy(filepath.Join(dir, "Linzhuo"))
	}
	return lease == installIdle || (continueUnchanged && lease == installHeld)
}

func resumeManagedProxy(dir string) bool {
	path := filepath.Join(dir, "netrelay.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() >= 8192 {
		return false
	}
	data, err := os.ReadFile(path)
	var v struct {
		netrelay.Config
		OptionsVersion int    `json:"optionsVersion"`
		Grant          string `json:"reconnectGrant"`
	}
	if err != nil || len(data) >= 8192 || json.Unmarshal(data, &v) != nil || v.OptionsVersion != 1 || v.Grant == "" {
		return false
	}
	v.ReconnectGrant = v.Grant
	return netrelay.CanResumeUpgrade(dir, v.Config)
}

func noRelayLease(dir string) bool {
	return installProxyLease(dir) == installIdle
}

// Use the Windows installer API only within the ordinary user's process.
// Register a single replaced image by PID + creation time, never a directory,
// service or shared file. No force flag. If declined, normal single-instance
// handling leaves the old app running and explains how to exit from the tray.
func finishReplacedDesktop(continueUnchanged bool) bool {
	old, _ := diag.ReadConsole(update.BuildVersion, update.BuildID)
	if old == nil || old.State != "replaced" || !needsDesktopRestart(old, update.BuildVersion) {
		return false
	}
	pid := old.PID
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(proc)
	var path [1024]uint16
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(proc, 0, &path[0], &n) != nil ||
		!replacedDesktopPath(windows.UTF16ToString(path[:n])) {
		return false
	}
	var sid, self uint32
	if windows.ProcessIdToSessionId(pid, &sid) != nil || windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &self) != nil ||
		sid == 0 || sid != self || sid != windows.WTSGetActiveConsoleSessionId() {
		return false
	}
	var token windows.Token
	if windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	owner, err := token.GetTokenUser()
	if err != nil || token.IsElevated() {
		return false
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !owner.User.Sid.Equals(me.User.Sid) {
		return false
	}
	target := struct {
		PID   uint32
		Start windows.Filetime
	}{PID: pid}
	var end, kernel, user windows.Filetime
	if windows.GetProcessTimes(proc, &target.Start, &end, &kernel, &user) != nil {
		return false
	}
	// Updated clients own their handoff. They save live controller sessions
	// and launch the replacement only after the service is back online.
	// A missing acknowledgement must never cause a forced fallback.
	if desktopInstall == "resume" {
		if signal := openEvent(upgradeEventName(pid)); signal != 0 {
			defer windows.CloseHandle(signal)
			if canFinishUserInstall(false) {
				_ = windows.SetEvent(signal)
			}
			return false
		}
	}
	rm := windows.NewLazySystemDLL("rstrtmgr.dll")
	start, register := rm.NewProc("RmStartSession"), rm.NewProc("RmRegisterResources")
	shutdown, finish := rm.NewProc("RmShutdown"), rm.NewProc("RmEndSession")
	if start.Find() != nil || register.Find() != nil || shutdown.Find() != nil || finish.Find() != nil {
		return false
	}
	var handle uint32
	var key [33]uint16
	if code, _, _ := start.Call(uintptr(unsafe.Pointer(&handle)), 0, uintptr(unsafe.Pointer(&key[0]))); code != 0 {
		return false
	}
	defer finish.Call(uintptr(handle))
	if code, _, _ := register.Call(uintptr(handle), 0, 0, 1, uintptr(unsafe.Pointer(&target)), 0, 0); code != 0 {
		return false
	}
	if !canFinishUserInstall(continueUnchanged) {
		return false
	}
	if code, _, _ := shutdown.Call(uintptr(handle), 0, 0); code != 0 {
		log.Printf("[install] 旧版仍在运行，保留原窗口 (Windows %d)", code)
		return false
	}
	status, err := windows.WaitForSingleObject(proc, 3000)
	return err == nil && status == windows.WAIT_OBJECT_0
}

func replacedDesktopPath(file string) bool {
	file = strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(file, `\\?\`), `\??\`))
	if replacedImageOf(file, serviceBinaryPath()) {
		return true
	}
	// A service update also installs a copy under the console owner's
	// per-user Programs folder. No other profile or custom path is eligible.
	dir, err := os.UserCacheDir()
	return err == nil && filepath.IsAbs(dir) && replacedImageOf(file, filepath.Join(dir, "Programs", "Linzhuo", "Linzhuo.exe"))
}

func replacedImageOf(file, exe string) bool {
	base := strings.ToLower(exe) + ".old"
	if file == base {
		return true
	}
	n, ok := strings.CutPrefix(file, base+"-.linzhuo-replace-")
	if !ok || !strings.HasSuffix(n, ".tmp") {
		return false
	}
	n = strings.TrimSuffix(n, ".tmp")
	return n != "" && len(n) <= 10 && strings.Trim(n, "0123456789") == ""
}
