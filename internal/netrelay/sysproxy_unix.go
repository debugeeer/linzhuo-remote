//go:build linux || darwin

package netrelay

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

func lockProxyFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }

// os.CreateTemp keeps the user's snapshot private (0600).
func protectProxy(data []byte) ([]byte, error)   { return data, nil }
func unprotectProxy(data []byte) ([]byte, error) { return data, nil }

// No shell. Native command output can contain PAC URLs or authentication
// details, so never expose it through returned errors.
func proxyCommand(input []byte, bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil || len(out) > maxProxySnapshot {
		return "", errors.New("无法读写桌面代理，请检查权限和系统组件")
	}
	return string(bytes.TrimSuffix(out, []byte{'\n'})), nil
}
