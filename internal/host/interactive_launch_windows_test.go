//go:build windows

package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"lanremote/internal/pairing"
)

// Exercise the agent/worker pipe protocol with this test binary at normal
// privilege. No service, UI, sockets, screen or real pairing data are used.
func TestInteractiveDesktopPipes(t *testing.T) {
	const key = "LINZHUO_TEST_DESKTOP_PIPE"
	local, peer := netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("192.168.1.21")
	if os.Getenv(key) == "child" {
		in := bufio.NewReader(os.Stdin)
		opts, got, err := interactiveWorkerOptions(in)
		if err != nil || got != peer || opts.Listen.Addr() != local {
			os.Exit(2)
		}
		invite, _, err := pairing.New(netip.AddrPortFrom(local, 52002))
		if err != nil {
			os.Exit(3)
		}
		fmt.Fprintln(os.Stdout, invite.String())
		fmt.Fprintln(os.Stdout, "connected")
		if _, err := io.Copy(io.Discard, in); err != nil {
			os.Exit(4)
		}
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInteractiveDesktopPipes$")
	cmd.Env = append(os.Environ(), key+"=child")
	ready := make(chan pairing.Invite, 1)
	connected := false
	err := exchangeDesktopGrant(ctx, cmd, local, peer, ready, func() {
		connected = true
		cancel()
	})
	if !connected || len(ready) != 1 || (<-ready).Address != netip.AddrPortFrom(local, 52002) {
		t.Fatalf("desktop handshake failed: %v", err)
	}
	if (err != nil && !errors.Is(err, context.Canceled)) || cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("desktop did not exit cleanly on cancellation: %v", err)
	}
}

func TestDecodeEnvironmentUnits(t *testing.T) {
	raw := []string{
		`USERPROFILE=C:\Users\王一`,
		`LOCALAPPDATA=C:\Users\王一\AppData\Local`,
		`TEMP=C:\Users\王一\AppData\Local\Temp`,
	}
	var units []uint16
	for _, entry := range raw {
		units = append(units, utf16.Encode([]rune(entry))...)
		units = append(units, 0)
	}
	units = append(units, 0)
	units = append(units, utf16.Encode([]rune("IGNORED=after-double-nul"))...)
	got := decodeEnvironmentUnits(units)
	if !slices.Equal(got, raw) {
		t.Fatalf("decodeEnvironmentUnits = %v, want %v", got, raw)
	}
}

func TestInteractiveDesktopCapturesStderr(t *testing.T) {
	const key = "LINZHUO_TEST_DESKTOP_ERR"
	if os.Getenv(key) == "child" {
		_, _ = fmt.Fprintln(os.Stderr, "未找到 FFmpeg 视频组件")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInteractiveDesktopCapturesStderr$")
	cmd.Env = append(os.Environ(), key+"=child")
	ready := make(chan pairing.Invite, 1)
	err := exchangeDesktopGrant(ctx, cmd, netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("192.168.1.21"), ready, func() {})
	if err == nil || !strings.Contains(err.Error(), "未找到 FFmpeg 视频组件") {
		t.Fatalf("expected stderr detail in error, got: %v", err)
	}
}
