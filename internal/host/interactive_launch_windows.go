//go:build windows

package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"lanremote/internal/pairing"
)

func platformDesktopBroker() *desktopBroker {
	return &desktopBroker{interactiveOwnerDesktop, promptInteractiveOwner, runUserDesktop}
}

// Keep the user token and the pipe handles local. Neither a service credential
// nor a program path, command line, or environment can be supplied by a peer.
func runUserDesktop(ctx context.Context, local, peer netip.Addr, ready chan<- pairing.Invite, connected func()) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return err
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(session, &token); err != nil {
		return err
	}
	defer token.Close()
	if token.IsElevated() || !interactiveOwnerDesktop() {
		return errors.New("无法使用机主普通桌面")
	}
	cmd := exec.CommandContext(ctx, exe, "--interactive-desktop")
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token), HideWindow: true}
	return exchangeDesktopGrant(ctx, cmd, local, peer, ready, connected)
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
		_ = cmd.Wait()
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
