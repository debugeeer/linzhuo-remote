//go:build windows

package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole       = modKernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole       = modKernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole        = modKernel32.NewProc("ClosePseudoConsole")
	procUpdateProcThreadAttribute = modKernel32.NewProc("UpdateProcThreadAttribute")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// Start launches an interactive Windows shell inside a native Win32 ConPTY,
// falling back gracefully to a piped shell only on older Windows (<1809) where
// CreatePseudoConsole is unavailable.
func Start(opts StartOptions) (PTY, error) {
	opts = normalizeStartOptions(opts)
	if procCreatePseudoConsole.Find() == nil &&
		procResizePseudoConsole.Find() == nil &&
		procClosePseudoConsole.Find() == nil &&
		procUpdateProcThreadAttribute.Find() == nil {
		pty, err := startConPTY(opts)
		if err == nil {
			return pty, nil
		}
		// Only fall back when the OS reports ConPTY itself is unsupported.
		if !errors.Is(err, windows.ERROR_NOT_SUPPORTED) && !errors.Is(err, windows.ERROR_PROC_NOT_FOUND) {
			return nil, err
		}
	}
	return startPipedWindowsShell(opts)
}

func resolveWindowsShell() (exe string, cmdLine string) {
	if ps, err := exec.LookPath("powershell.exe"); err == nil && ps != "" {
		return ps, fmt.Sprintf(`"%s" -NoLogo`, ps)
	}
	if cmd, err := exec.LookPath("cmd.exe"); err == nil && cmd != "" {
		return cmd, fmt.Sprintf(`"%s"`, cmd)
	}
	return "cmd.exe", "cmd.exe"
}

func packCoord(cols, rows uint16) uintptr {
	return uintptr(uint32(cols) | (uint32(rows) << 16))
}

type conPTY struct {
	shell   string
	hPC     windows.Handle
	inWrite windows.Handle
	outRead windows.Handle
	process windows.Handle
	thread  windows.Handle
	job     windows.Handle

	mu        sync.Mutex
	closed    atomic.Bool
	closeOnce sync.Once

	waitOnce sync.Once
	exitCode int
	waitErr  error
}

func startConPTY(opts StartOptions) (PTY, error) {
	var inRead, inWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("create conpty input pipe: %w", err)
	}
	var outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		return nil, fmt.Errorf("create conpty output pipe: %w", err)
	}

	var hPC windows.Handle
	r1, _, callErr := procCreatePseudoConsole.Call(
		packCoord(opts.Cols, opts.Rows),
		uintptr(inRead),
		uintptr(outWrite),
		0,
		uintptr(unsafe.Pointer(&hPC)),
	)
	if int32(r1) != 0 {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
			return nil, fmt.Errorf("CreatePseudoConsole failed (hr=0x%08x): %w", uint32(r1), callErr)
		}
		return nil, fmt.Errorf("CreatePseudoConsole failed (hr=0x%08x)", uint32(r1))
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("InitializeProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	// For PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, Win32 expects the HPCON handle
	// value directly in lpValue (not a pointer to the handle).
	ok, _, updateErr := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		uintptr(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE),
		uintptr(hPC),
		unsafe.Sizeof(hPC),
		0,
		0,
	)
	if ok == 0 {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("UpdateProcThreadAttribute(PSEUDOCONSOLE): %w", updateErr)
	}

	exePath, cmdLine := resolveWindowsShell()
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("encode command line: %w", err)
	}

	var dirPtr *uint16
	if opts.Dir != "" {
		if ptr, err := windows.UTF16PtrFromString(opts.Dir); err == nil {
			dirPtr = ptr
		}
	}

	var siEx windows.StartupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	// Setting STARTF_USESTDHANDLES with zeroed standard handles prevents the
	// child from inheriting the parent's redirected stdout/stderr pipes (for
	// example under a Windows service, GUI app, or test runner) and binds its
	// console I/O cleanly to the PseudoConsole instead.
	siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	siEx.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	creationFlags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT)
	if err := windows.CreateProcess(
		nil,
		cmdLinePtr,
		nil,
		nil,
		false,
		creationFlags,
		nil,
		dirPtr,
		&siEx.StartupInfo,
		&pi,
	); err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, fmt.Errorf("CreateProcess(%s): %w", exePath, err)
	}

	// Close the pseudo-console side of the pipes in the parent so closing the
	// pseudo console yields immediate EOF on outRead.
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)

	// Attach a kill-on-close Job Object when permitted so child processes spawned
	// inside the terminal are always reaped on Close().
	var jobHandle windows.Handle
	if job, err := windows.CreateJobObject(nil, nil); err == nil {
		var info jobObjectExtendedLimitInfo
		info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
		if _, err := windows.SetInformationJobObject(
			job,
			jobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err == nil && windows.AssignProcessToJobObject(job, pi.Process) == nil {
			jobHandle = job
		} else {
			_ = windows.CloseHandle(job)
		}
	}

	return &conPTY{
		shell:   exePath,
		hPC:     hPC,
		inWrite: inWrite,
		outRead: outRead,
		process: pi.Process,
		thread:  pi.Thread,
		job:     jobHandle,
	}, nil
}

func (p *conPTY) Shell() string { return p.shell }

func (p *conPTY) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	if p.closed.Load() {
		return 0, io.EOF
	}
	var done uint32
	err := windows.ReadFile(p.outRead, buf, &done, nil)
	if done > 0 {
		return int(done), nil
	}
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
			errors.Is(err, windows.ERROR_OPERATION_ABORTED) ||
			errors.Is(err, windows.ERROR_INVALID_HANDLE) ||
			p.closed.Load() {
			return 0, io.EOF
		}
		return 0, err
	}
	return 0, io.EOF
}

func (p *conPTY) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() || p.inWrite == 0 {
		return 0, os.ErrClosed
	}
	total := 0
	for total < len(data) {
		var written uint32
		if err := windows.WriteFile(p.inWrite, data[total:], &written, nil); err != nil {
			return total, err
		}
		if written == 0 {
			return total, io.ErrShortWrite
		}
		total += int(written)
	}
	return total, nil
}

func (p *conPTY) Resize(cols, rows uint16) error {
	cols, rows = ClampSize(int(cols), int(rows))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() || p.hPC == 0 {
		return os.ErrClosed
	}
	r1, _, callErr := procResizePseudoConsole.Call(uintptr(p.hPC), packCoord(cols, rows))
	if int32(r1) != 0 {
		if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
			return fmt.Errorf("ResizePseudoConsole failed (hr=0x%08x): %w", uint32(r1), callErr)
		}
		return fmt.Errorf("ResizePseudoConsole failed (hr=0x%08x)", uint32(r1))
	}
	return nil
}

func (p *conPTY) Wait() (int, error) {
	p.waitOnce.Do(func() {
		if p.process == 0 {
			return
		}
		event, err := windows.WaitForSingleObject(p.process, windows.INFINITE)
		if err != nil {
			p.waitErr = err
			return
		}
		if event != windows.WAIT_OBJECT_0 {
			p.waitErr = fmt.Errorf("wait process returned %d", event)
			return
		}
		var code uint32
		if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
			p.waitErr = err
			return
		}
		p.exitCode = int(int32(code))
	})
	return p.exitCode, p.waitErr
}

func (p *conPTY) Close() error {
	p.closeOnce.Do(func() {
		p.closed.Store(true)

		// Terminate child processes first so conhost stops producing output.
		if p.job != 0 {
			_ = windows.CloseHandle(p.job)
			p.job = 0
		}
		if p.process != 0 {
			_ = windows.TerminateProcess(p.process, 1)
		}

		// Cancel any blocked synchronous ReadFile on outRead and close the
		// input pipe before closing the pseudo console.
		if p.outRead != 0 {
			_ = windows.CancelIoEx(p.outRead, nil)
		}

		p.mu.Lock()
		inWrite := p.inWrite
		p.inWrite = 0
		hPC := p.hPC
		p.hPC = 0
		p.mu.Unlock()

		if inWrite != 0 {
			_ = windows.CloseHandle(inWrite)
		}

		// Drain outRead asynchronously while ClosePseudoConsole tears down
		// conhost so a full pipe buffer can never block ClosePseudoConsole.
		outRead := p.outRead
		if hPC != 0 {
			drainDone := make(chan struct{})
			if outRead != 0 {
				go func() {
					defer close(drainDone)
					var tmp [4096]byte
					var n uint32
					for {
						if err := windows.ReadFile(outRead, tmp[:], &n, nil); err != nil || n == 0 {
							return
						}
					}
				}()
			} else {
				close(drainDone)
			}
			_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
			if outRead != 0 {
				_ = windows.CancelIoEx(outRead, nil)
			}
			<-drainDone
		}

		if outRead != 0 {
			p.outRead = 0
			_ = windows.CloseHandle(outRead)
		}
		if p.process != 0 {
			_, _ = windows.WaitForSingleObject(p.process, 2000)
			_ = windows.CloseHandle(p.process)
			p.process = 0
		}
		if p.thread != 0 {
			_ = windows.CloseHandle(p.thread)
			p.thread = 0
		}
	})
	return nil
}

// pipedWindowsPTY is the legacy fallback used only when CreatePseudoConsole
// is absent on very old Windows builds (<1809).
type pipedWindowsPTY struct {
	shell     string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	outReader *io.PipeReader
	outWriter *io.PipeWriter
	closeOnce sync.Once
	waitOnce  sync.Once
	exitCode  int
	waitErr   error
}

func startPipedWindowsShell(opts StartOptions) (PTY, error) {
	exePath, _ := resolveWindowsShell()
	args := []string{}
	if strings.HasSuffix(strings.ToLower(exePath), "powershell.exe") {
		args = []string{"-NoLogo", "-NoExit"}
	}
	cmd := exec.Command(exePath, args...)
	cmd.Dir = opts.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}

	p := &pipedWindowsPTY{
		shell:     exePath,
		cmd:       cmd,
		stdin:     stdin,
		outReader: pr,
		outWriter: pw,
	}
	go func() {
		_, _ = p.Wait()
		_ = pw.Close()
	}()
	return p, nil
}

func (p *pipedWindowsPTY) Shell() string              { return p.shell }
func (p *pipedWindowsPTY) Read(b []byte) (int, error) { return p.outReader.Read(b) }
func (p *pipedWindowsPTY) Write(b []byte) (int, error) {
	return p.stdin.Write(b)
}
func (p *pipedWindowsPTY) Resize(_, _ uint16) error { return nil }

func (p *pipedWindowsPTY) Wait() (int, error) {
	p.waitOnce.Do(func() {
		err := p.cmd.Wait()
		if err == nil {
			p.exitCode = 0
			return
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			p.exitCode = exitErr.ExitCode()
			return
		}
		p.waitErr = err
	})
	return p.exitCode, p.waitErr
}

func (p *pipedWindowsPTY) Close() error {
	p.closeOnce.Do(func() {
		_ = p.stdin.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.outWriter.Close()
		_ = p.outReader.Close()
		_, _ = p.Wait()
	})
	return nil
}
