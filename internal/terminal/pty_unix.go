//go:build darwin || linux

package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type unixPTY struct {
	shell     string
	ptmx      *os.File
	cmd       *exec.Cmd
	mu        sync.Mutex
	closed    atomic.Bool
	closeOnce sync.Once
	waitOnce  sync.Once
	exitCode  int
	waitErr   error
}

// Start launches the user's shell attached to a native POSIX pseudo-terminal
// allocated via /dev/ptmx without any CGO dependency.
func Start(opts StartOptions) (PTY, error) {
	opts = normalizeStartOptions(opts)

	masterFD, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	ptmx := os.NewFile(uintptr(masterFD), "/dev/ptmx")

	slavePath, err := preparePTS(masterFD)
	if err != nil {
		_ = ptmx.Close()
		return nil, err
	}

	slaveFD, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("open slave pty %s: %w", slavePath, err)
	}
	slave := os.NewFile(uintptr(slaveFD), slavePath)

	_ = unix.IoctlSetWinsize(masterFD, unix.TIOCSWINSZ, &unix.Winsize{
		Col: opts.Cols,
		Row: opts.Rows,
	})

	shell := defaultUnixShell()
	cmd := exec.Command(shell)
	cmd.Dir = opts.Dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = ptmx.Close()
		return nil, fmt.Errorf("start shell %s: %w", shell, err)
	}
	// Close the slave descriptor in the parent so master reads receive EOF
	// promptly when the child shell and its descendants exit.
	_ = slave.Close()

	return &unixPTY{
		shell: shell,
		ptmx:  ptmx,
		cmd:   cmd,
	}, nil
}

func (p *unixPTY) Shell() string { return p.shell }

func (p *unixPTY) Read(buf []byte) (int, error) {
	n, err := p.ptmx.Read(buf)
	if n > 0 {
		return n, nil
	}
	if err != nil {
		// Linux returns EIO on the PTY master once the slave side closes.
		if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed) || p.closed.Load() {
			return 0, io.EOF
		}
		return 0, err
	}
	return 0, io.EOF
}

func (p *unixPTY) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() {
		return 0, os.ErrClosed
	}
	return p.ptmx.Write(data)
}

func (p *unixPTY) Resize(cols, rows uint16) error {
	cols, rows = ClampSize(int(cols), int(rows))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() {
		return os.ErrClosed
	}
	return unix.IoctlSetWinsize(int(p.ptmx.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
		Col: cols,
		Row: rows,
	})
}

func (p *unixPTY) Wait() (int, error) {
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

func (p *unixPTY) Close() error {
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		pid := 0
		if p.cmd != nil && p.cmd.Process != nil {
			pid = p.cmd.Process.Pid
		}
		if pid > 0 {
			_ = unix.Kill(-pid, unix.SIGHUP)
		}

		p.mu.Lock()
		_ = p.ptmx.Close()
		p.mu.Unlock()

		waitDone := make(chan struct{})
		go func() {
			defer close(waitDone)
			_, _ = p.Wait()
		}()

		select {
		case <-waitDone:
		case <-time.After(300 * time.Millisecond):
			if pid > 0 {
				_ = unix.Kill(-pid, unix.SIGKILL)
			}
			select {
			case <-waitDone:
			case <-time.After(2 * time.Second):
			}
		}
	})
	return nil
}
