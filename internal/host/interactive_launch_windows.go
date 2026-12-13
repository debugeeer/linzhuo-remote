//go:build windows

package host

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
)

var (
	userenvDLL              = windows.NewLazySystemDLL("userenv.dll")
	createEnvironmentBlock  = userenvDLL.NewProc("CreateEnvironmentBlock")
	destroyEnvironmentBlock = userenvDLL.NewProc("DestroyEnvironmentBlock")
)

func platformDesktopBroker() *desktopBroker {
	return &desktopBroker{check: checkInteractiveOwnerDesktop, confirm: promptInteractiveOwner, serve: runUserDesktop}
}

// Keep the user token and the pipe handles local. Neither a service credential
// nor a program path, command line, or environment can be supplied by a peer.
func runUserDesktop(ctx context.Context, local, peer netip.Addr, ready chan<- pairing.Invite, connected func()) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	token, err := openInteractiveOwnerToken()
	if err != nil {
		return err
	}
	defer token.Close()
	cmd := exec.CommandContext(ctx, exe, "--interactive-desktop")
	cmd.Dir = filepath.Dir(exe)
	// Build the interactive owner's real environment block so USERPROFILE,
	// LOCALAPPDATA and TEMP point to the user's profile instead of LocalSystem.
	if env, err := userTokenEnvironment(token); err == nil && len(env) > 0 {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token), HideWindow: true}
	return exchangeDesktopGrant(ctx, cmd, local, peer, ready, connected)
}

func userTokenEnvironment(token windows.Token) ([]string, error) {
	var block *uint16
	ok, _, callErr := createEnvironmentBlock.Call(uintptr(unsafe.Pointer(&block)), uintptr(token), 0)
	if ok == 0 || block == nil {
		if callErr != nil && callErr != syscall.Errno(0) {
			return nil, callErr
		}
		return nil, errors.New("CreateEnvironmentBlock failed")
	}
	defer destroyEnvironmentBlock.Call(uintptr(unsafe.Pointer(block)))
	// Windows environment blocks are double-NUL-terminated UTF-16 sequences.
	// Cap the scan to 1 MiB (512K UTF-16 units) to avoid unbounded memory reads.
	const maxUnits = 512 * 1024
	return decodeEnvironmentUnits(unsafe.Slice(block, maxUnits)), nil
}

func decodeEnvironmentUnits(units []uint16) []string {
	var env []string
	start := 0
	for i := 0; i < len(units); i++ {
		if units[i] != 0 {
			continue
		}
		if i == start {
			break
		}
		entry := string(utf16.Decode(units[start:i]))
		if strings.Contains(entry, "=") {
			env = append(env, entry)
		}
		start = i + 1
	}
	return env
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	orig := len(p)
	if remain := l.max - l.buf.Len(); remain > 0 {
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = l.buf.Write(p)
	}
	return orig, nil
}

func exchangeDesktopGrant(ctx context.Context, cmd *exec.Cmd, local, peer netip.Addr, ready chan<- pairing.Invite, connected func()) error {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderr := &limitedBuffer{max: 2048}
	cmd.Stderr = stderr
	// EOF also ends sharing if the parent agent exits unexpectedly. Give the
	// desktop time to restore audio and release input before forced cleanup.
	cmd.Cancel = stdin.Close
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdin, local, peer); err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		return err
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 4096), 4096)
	if !lines.Scan() {
		waitErr := cmd.Wait()
		if detail := strings.TrimSpace(diag.Sanitize(stderr.buf.String())); detail != "" {
			return fmt.Errorf("机主普通桌面未就绪: %s", detail)
		}
		if waitErr != nil {
			return fmt.Errorf("机主普通桌面未就绪: %w", waitErr)
		}
		return errors.New("机主普通桌面未就绪")
	}
	invite, err := pairing.Parse(lines.Text())
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		return errors.New("无效的临时桌面响应")
	}
	select {
	case ready <- invite:
	case <-ctx.Done():
	}
	if lines.Scan() && lines.Text() == "connected" && ctx.Err() == nil {
		connected()
	}
	return cmd.Wait()
}
