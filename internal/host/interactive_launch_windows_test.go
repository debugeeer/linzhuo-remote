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
	"testing"
	"time"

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
