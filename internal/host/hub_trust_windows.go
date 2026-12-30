//go:build windows

package host

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"lanremote/internal/diag"
)

// Overridden only in Windows unit tests to test console vs fallback resolution.
var (
	activeConsoleRoamingDirFunc = activeConsoleUserRoamingAppData
	programDataDirFunc          = windowsProgramDataDir
)

func overrideWindowsServiceHubTrustDirs(consoleFn func() (string, error), programDataFn func() string) (restore func(), supported bool) {
	prevConsole := activeConsoleRoamingDirFunc
	prevPD := programDataDirFunc
	activeConsoleRoamingDirFunc = consoleFn
	programDataDirFunc = programDataFn
	return func() {
		activeConsoleRoamingDirFunc = prevConsole
		programDataDirFunc = prevPD
	}, true
}

func activeConsoleUserRoamingAppData() (string, error) {
	sid := windows.WTSGetActiveConsoleSessionId()
	if sid == 0 || sid == ^uint32(0) {
		return "", errors.New("no active interactive console session")
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(sid, &tok); err != nil {
		return "", err
	}
	defer tok.Close()
	dir, err := tok.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("empty roaming AppData path for active console user")
	}
	return dir, nil
}

func windowsProgramDataDir() string {
	if pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0); err == nil && strings.TrimSpace(pd) != "" {
		return filepath.Join(strings.TrimSpace(pd), "Linzhuo")
	}
	return diag.ServiceDataDir()
}

func platformHubTrustPaths(serviceMode bool) (writePath string, cleanupPaths []string, err error) {
	if !serviceMode {
		dir, dirErr := userConfigDir()
		if dirErr != nil || strings.TrimSpace(dir) == "" {
			return "", nil, errors.New("无法定位当前用户的 Roaming AppData 目录")
		}
		p := filepath.Join(strings.TrimSpace(dir), "Linzhuo", hubTrustFileName)
		return p, []string{p}, nil
	}

	pdDir := strings.TrimSpace(programDataDirFunc())
	pdPath := ""
	if pdDir != "" {
		pdPath = filepath.Join(pdDir, hubTrustFileName)
	}

	if roamingDir, consoleErr := activeConsoleRoamingDirFunc(); consoleErr == nil && strings.TrimSpace(roamingDir) != "" {
		userPath := filepath.Join(strings.TrimSpace(roamingDir), "Linzhuo", hubTrustFileName)
		paths := []string{userPath}
		if pdPath != "" && !strings.EqualFold(pdPath, userPath) {
			paths = append(paths, pdPath)
		}
		return userPath, paths, nil
	}

	// Graceful fallback when no interactive console user is signed in.
	if pdPath != "" {
		return pdPath, []string{pdPath}, nil
	}
	return "", nil, errors.New("无法定位无人值守服务的 AI 枢纽配置目录")
}

// WakeConsoleDesktopForHubSetup brings an existing Linzhuo desktop window on
// the active console session to the foreground, or launches the installed
// desktop UI in the unlocked console user's session so the AI client setup
// confirmation modal appears immediately.
func WakeConsoleDesktopForHubSetup() error {
	user32 := windows.NewLazySystemDLL("user32.dll")
	_, _, _ = user32.NewProc("AllowSetForegroundWindow").Call(uintptr(^uint32(0)))

	// 1. Fast path: signal an already-running desktop instance (including tray-minimized).
	if namePtr, err := windows.UTF16PtrFromString(`Local\Linzhuo-Desktop-Activate-Default`); err == nil {
		if h, openErr := windows.OpenEvent(windows.EVENT_MODIFY_STATE|windows.SYNCHRONIZE, false, namePtr); openErr == nil && h != 0 {
			_ = windows.SetEvent(h)
			_ = windows.CloseHandle(h)
			return nil
		}
	}

	// 2. No desktop window is open: launch installed Linzhuo.exe in the unlocked console user session.
	token, err := openInteractiveOwnerToken()
	if err != nil {
		return err
	}
	defer token.Close()

	exe := ""
	if localAppData, err := token.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil && strings.TrimSpace(localAppData) != "" {
		candidate := filepath.Join(strings.TrimSpace(localAppData), "Programs", "Linzhuo", "Linzhuo.exe")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			exe = candidate
		}
	}
	if exe == "" {
		if pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0); err == nil && strings.TrimSpace(pf) != "" {
			candidate := filepath.Join(strings.TrimSpace(pf), "Linzhuo", "Linzhuo.exe")
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				exe = candidate
			}
		}
	}
	if exe == "" {
		if cur, err := os.Executable(); err == nil {
			exe = cur
		}
	}
	if exe == "" {
		return errors.New("无法定位本机邻桌桌面程序")
	}

	env, err := token.Environ(false)
	if err != nil || len(env) == 0 {
		return errors.New("无法准备机主桌面环境")
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
