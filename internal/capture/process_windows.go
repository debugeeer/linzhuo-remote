package capture

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ffmpegJobOnce   sync.Once
	ffmpegJob       windows.Handle
	winmmDLL        = windows.NewLazySystemDLL("winmm.dll")
	timeBeginPeriod = winmmDLL.NewProc("timeBeginPeriod")
	timeEndPeriod   = winmmDLL.NewProc("timeEndPeriod")

	systemCheckOnce      sync.Once
	runningAsSystem      bool
	captureGetThreadDesk = captureUser32.NewProc("GetThreadDesktop")
	captureSetThreadDesk = captureUser32.NewProc("SetThreadDesktop")
)

func configureFFmpegProcess(cmd *exec.Cmd) {
	// Run screen capture and hardware encoding at HIGH_PRIORITY_CLASS so heavy
	// CPU/GPU apps on the host never starve remote desktop frame delivery.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.HIGH_PRIORITY_CLASS,
	}
}

// BoostAppPriority elevates the Linzhuo desktop process slightly above normal
// so WebRTC packet forwarding, audio, and input injection stay responsive when
// the host PC is under heavy CPU load.
func BoostAppPriority() {
	_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.ABOVE_NORMAL_PRIORITY_CLASS)
}

// IsRunningAsSystem reports whether this process is running under the Windows
// LocalSystem account (e.g. LinzhuoService or its console session agent).
func IsRunningAsSystem() bool {
	systemCheckOnce.Do(func() {
		tok := windows.GetCurrentProcessToken()
		user, err := tok.GetTokenUser()
		if err != nil || user == nil || user.User.Sid == nil {
			return
		}
		sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
		if err != nil {
			return
		}
		runningAsSystem = windows.EqualSid(user.User.Sid, sysSID)
	})
	return runningAsSystem
}

// ActiveInputDesktop returns the current Windows input desktop name
// ("Default", "Winlogon", "Screen-saver", or "" if inaccessible).
func ActiveInputDesktop() string {
	const (
		desktopReadObjects = 0x0001
		uoiName            = 2
	)
	hDesk, _, _ := captureOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk == 0 {
		return ""
	}
	defer captureCloseDesktop.Call(hDesk)
	var buf [128]uint16
	var needed uint32
	if ok, _, _ := captureGetUserObjectInfo.Call(
		hDesk,
		uoiName,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	); ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

// withActiveInputDesktop temporarily binds the calling OS thread to the active
// Windows input desktop (such as Winlogon when locked or at UAC) when running
// as LocalSystem. This lets EnumDisplayDevicesW, ChangeDisplaySettingsExW, and
// SendInput operate against the live visible desktop instead of background Default.
func withActiveInputDesktop(fn func()) {
	if !IsRunningAsSystem() {
		fn()
		return
	}
	const desktopAll = 0x01ff
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	prev, _, _ := captureGetThreadDesk.Call(uintptr(windows.GetCurrentThreadId()))
	hDesk, _, _ := captureOpenInputDesktop.Call(0, 0, desktopAll)
	if hDesk == 0 {
		fn()
		return
	}
	defer captureCloseDesktop.Call(hDesk)

	switched := false
	if prev != 0 && hDesk != prev {
		if ok, _, _ := captureSetThreadDesk.Call(hDesk); ok != 0 {
			switched = true
		}
	}
	defer func() {
		if switched {
			_, _, _ = captureSetThreadDesk.Call(prev)
		}
	}()
	fn()
}

// beginLowLatencyTimer switches the Windows multimedia timer from the default
// 15.6 ms tick to 1 ms while a capture session is active, eliminating hidden
// sleep jitter in packet pacing and audio loops.
func beginLowLatencyTimer() func() {
	if timeBeginPeriod.Find() != nil || timeEndPeriod.Find() != nil {
		return func() {}
	}
	ret, _, _ := timeBeginPeriod.Call(1)
	if ret != 0 {
		return func() {}
	}
	return func() {
		_, _, _ = timeEndPeriod.Call(1)
	}
}

func ensureFFmpegJob() windows.Handle {
	ffmpegJobOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
				LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
			},
		}
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			_ = windows.CloseHandle(job)
			return
		}
		ffmpegJob = job
	})
	return ffmpegJob
}

// attachFFmpegProcess binds spawned FFmpeg processes to a Windows Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so child encoders can
// never survive as orphans if Linzhuo exits or is replaced during an update.
func attachFFmpegProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	job := ensureFFmpegJob()
	if job == 0 {
		return
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(proc)
	_ = windows.AssignProcessToJobObject(job, proc)
}

// startFFmpegProcess launches FFmpeg either on the current desktop (desktop=="")
// or on an explicit Windows desktop such as "winsta0\\winlogon" (when running
// as LocalSystem to capture the Lock Screen or UAC secure desktop).
func startFFmpegProcess(ctx context.Context, bin string, args []string, desktop string, stderr io.Writer) (wait func() error, err error) {
	if desktop == "" {
		cmd := ffmpegCommand(ctx, bin, args...)
		// Windows.Graphics.Capture relies on the signed-in user's capture
		// service. Never try this on the lock screen or on another session.
		if IsRunningAsSystem() && isGraphicsCapture(args) {
			var session uint32
			if !filepath.IsAbs(bin) || !strings.EqualFold(ActiveInputDesktop(), "Default") ||
				windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil ||
				session == 0 || session != windows.WTSGetActiveConsoleSessionId() {
				return nil, fmt.Errorf("no eligible interactive desktop for Windows Graphics Capture")
			}
			var user windows.Token
			if err := windows.WTSQueryUserToken(session, &user); err != nil {
				return nil, err
			}
			defer user.Close()
			env, err := user.Environ(false)
			if err != nil {
				return nil, err
			}
			cmd.SysProcAttr.Token = syscall.Token(user)
			cmd.Dir = filepath.Dir(bin)
			cmd.Env = env
		}
		cmd.Stderr = stderr
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		attachFFmpegProcess(cmd)
		return cmd.Wait, nil
	}

	var readPipe, writePipe windows.Handle
	if err := windows.CreatePipe(&readPipe, &writePipe, nil, 0); err != nil {
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	if err := windows.SetHandleInformation(writePipe, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = windows.CloseHandle(readPipe)
		_ = windows.CloseHandle(writePipe)
		return nil, err
	}

	nulPtr, _ := windows.UTF16PtrFromString("NUL")
	nulHandle, nulErr := windows.CreateFile(
		nulPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1},
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)

	appPtr, err := windows.UTF16PtrFromString(bin)
	if err != nil {
		_ = windows.CloseHandle(readPipe)
		_ = windows.CloseHandle(writePipe)
		if nulErr == nil {
			_ = windows.CloseHandle(nulHandle)
		}
		return nil, err
	}
	cmdLineStr := windows.ComposeCommandLine(append([]string{bin}, args...))
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLineStr)
	if err != nil {
		_ = windows.CloseHandle(readPipe)
		_ = windows.CloseHandle(writePipe)
		if nulErr == nil {
			_ = windows.CloseHandle(nulHandle)
		}
		return nil, err
	}
	deskPtr, err := windows.UTF16PtrFromString(desktop)
	if err != nil {
		_ = windows.CloseHandle(readPipe)
		_ = windows.CloseHandle(writePipe)
		if nulErr == nil {
			_ = windows.CloseHandle(nulHandle)
		}
		return nil, err
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = deskPtr
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdErr = writePipe
	if nulErr == nil {
		si.StdInput = nulHandle
		si.StdOutput = nulHandle
	}

	var pi windows.ProcessInformation
	err = windows.CreateProcess(
		appPtr,
		cmdLinePtr,
		nil,
		nil,
		true,
		windows.CREATE_NO_WINDOW|windows.HIGH_PRIORITY_CLASS,
		nil,
		nil,
		&si,
		&pi,
	)
	_ = windows.CloseHandle(writePipe)
	if nulErr == nil {
		_ = windows.CloseHandle(nulHandle)
	}
	if err != nil {
		_ = windows.CloseHandle(readPipe)
		return nil, fmt.Errorf("create FFmpeg on desktop %s: %w", desktop, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	if job := ensureFFmpegJob(); job != 0 {
		_ = windows.AssignProcessToJobObject(job, pi.Process)
	}

	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		f := os.NewFile(uintptr(readPipe), "ffmpeg-stderr")
		defer f.Close()
		if stderr != nil {
			_, _ = io.Copy(stderr, f)
		} else {
			_, _ = io.Copy(io.Discard, f)
		}
	}()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = windows.TerminateProcess(pi.Process, 1)
	})

	return func() error {
		defer stopCancel()
		defer windows.CloseHandle(pi.Process)
		_, waitErr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		<-stderrDone
		if waitErr != nil {
			return waitErr
		}
		var exitCode uint32
		if err := windows.GetExitCodeProcess(pi.Process, &exitCode); err != nil {
			return err
		}
		if exitCode != 0 {
			return fmt.Errorf("exit status 0x%x (desktop=%s)", exitCode, strings.ToLower(desktop))
		}
		return nil
	}, nil
}
