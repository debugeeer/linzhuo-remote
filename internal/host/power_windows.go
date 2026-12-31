//go:build windows

package host

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/capture"
)

// Injectable low-level Windows hooks for unit tests.
var (
	winActiveConsoleSessionID = windows.WTSGetActiveConsoleSessionId
	winCurrentProcessSession  = func() (uint32, error) {
		var id uint32
		err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &id)
		return id, err
	}
	winReadSessionInfo      = readSessionInfo
	winDirectLockStation    = callLockWorkStation
	winLockConsoleAsUser    = lockConsoleSessionAsUser
	winRunShutdownCommand   = runWindowsShutdown
	winIsRunningAsSystemFn  = capture.IsRunningAsSystem
)

func systemActionsPlatformSupported() bool { return true }

func resolveWindowsSystemExe(name string) string {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil || sysDir == "" {
		sysDir = `C:\Windows\System32`
	}
	return filepath.Join(sysDir, name)
}

func callLockWorkStation() error {
	if err := requestWorkstationLock.Find(); err != nil {
		return fmt.Errorf("无法加载 LockWorkStation: %w", err)
	}
	ok, _, callErr := requestWorkstationLock.Call()
	if ok == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("Windows 未接受锁屏请求: %w", callErr)
		}
		return errors.New("Windows 未接受锁屏请求")
	}
	return nil
}

// lockConsoleSessionAsUser runs rundll32.exe user32.dll,LockWorkStation inside
// the active interactive console user's session when the host runs as SYSTEM
// (for example from Session 0 or when a direct LockWorkStation call is denied).
func lockConsoleSessionAsUser(sessionID uint32) error {
	if sessionID == 0 || sessionID == ^uint32(0) {
		return errors.New("当前没有可锁定的活动控制台会话")
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &token); err != nil {
		return fmt.Errorf("无法获取控制台用户会话令牌: %w", err)
	}
	defer token.Close()

	rundll := resolveWindowsSystemExe("rundll32.exe")
	appPtr, err := windows.UTF16PtrFromString(rundll)
	if err != nil {
		return err
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{rundll, "user32.dll,LockWorkStation"}))
	if err != nil {
		return err
	}
	deskPtr, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = deskPtr

	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(
		token,
		appPtr,
		cmdLinePtr,
		nil,
		nil,
		false,
		windows.CREATE_NO_WINDOW,
		nil,
		nil,
		&si,
		&pi,
	); err != nil {
		return fmt.Errorf("无法在控制台会话执行锁屏: %w", err)
	}
	defer windows.CloseHandle(pi.Process)
	_ = windows.CloseHandle(pi.Thread)
	_, _ = windows.WaitForSingleObject(pi.Process, 3000)
	return nil
}

func platformLockWorkstation(serviceMode bool) error {
	asSystem := serviceMode || winIsRunningAsSystemFn()
	activeSession := winActiveConsoleSessionID()
	if activeSession == 0 || activeSession == ^uint32(0) {
		return errors.New("当前没有可锁定的活动控制台会话")
	}
	if info, ok := winReadSessionInfo(activeSession); ok && info.state == windows.WTSActive && info.flags == 0 {
		// Workstation is already locked.
		return nil
	}
	procSession, procErr := winCurrentProcessSession()
	inActiveConsole := procErr == nil && procSession == activeSession

	if asSystem {
		// If running as LocalSystem inside the active console session, try
		// LockWorkStation first and fall back to launching inside the user's
		// console token; from Session 0, go straight to CreateProcessAsUser.
		if inActiveConsole {
			if err := winDirectLockStation(); err == nil {
				return nil
			}
		}
		return winLockConsoleAsUser(activeSession)
	}

	if !inActiveConsole {
		return errors.New("当前进程不在活动控制台会话，无法执行锁屏")
	}
	return winDirectLockStation()
}

func runWindowsShutdown(args ...string) error {
	exe := resolveWindowsSystemExe("shutdown.exe")
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail != "" {
			return fmt.Errorf("%w (%s)", err, detail)
		}
		return err
	}
	return nil
}

func platformReboot() error {
	return winRunShutdownCommand("/r", "/t", "1", "/c", "Linzhuo remote reboot")
}

func platformShutdown() error {
	return winRunShutdownCommand("/s", "/t", "1", "/c", "Linzhuo remote shutdown")
}
