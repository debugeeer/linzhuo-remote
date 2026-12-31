//go:build darwin

package terminal

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/unix"
)

func preparePTS(ptmxFD int) (string, error) {
	if err := unix.IoctlSetInt(ptmxFD, unix.TIOCPTYGRANT, 0); err != nil {
		return "", fmt.Errorf("TIOCPTYGRANT: %w", err)
	}
	if err := unix.IoctlSetInt(ptmxFD, unix.TIOCPTYUNLK, 0); err != nil {
		return "", fmt.Errorf("TIOCPTYUNLK: %w", err)
	}
	var nameBuf [128]byte
	if _, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		uintptr(ptmxFD),
		unix.TIOCPTYGNAME,
		uintptr(unsafe.Pointer(&nameBuf[0])),
	); errno != 0 {
		return "", fmt.Errorf("TIOCPTYGNAME: %w", errno)
	}
	nul := bytes.IndexByte(nameBuf[:], 0)
	if nul <= 0 {
		return "", fmt.Errorf("TIOCPTYGNAME returned empty device path")
	}
	return string(nameBuf[:nul]), nil
}

func defaultUnixShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		if path, err := exec.LookPath(sh); err == nil {
			return path
		}
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/bin/sh"
}
