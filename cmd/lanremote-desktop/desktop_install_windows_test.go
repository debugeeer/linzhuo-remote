//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDesktopInstallOnceAndRelayGuard(t *testing.T) {
	dir := t.TempDir()
	if desktopInstall != "" {
		t.Fatal("desktop repair must be opt-in")
	}
	if ok, err := claimDesktopInstall(dir, "1.0.69"); err != nil || !ok {
		t.Fatalf("first receipt: %t %v", ok, err)
	}
	if ok, err := claimDesktopInstall(dir, "1.0.69"); err != nil || ok {
		t.Fatalf("repeat install: %t %v", ok, err)
	}
	if ok, err := claimDesktopInstall(dir, "invalid/name"); err == nil || ok {
		t.Fatal("invalid version accepted")
	}
	if !noRelayLease(dir) {
		t.Fatal("unexpected lease")
	}
	lock, err := os.Create(filepath.Join(dir, "netrelay-state.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if !noRelayLease(dir) {
		t.Fatal("a file alone is not a lease")
	}
	h := windows.Handle(lock.Fd())
	var ov windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov); err != nil {
		t.Fatal(err)
	}
	if installProxyLease(dir) != installHeld {
		t.Fatal("missed matching proxy without a recovery journal")
	}
	if err := windows.UnlockFileEx(h, 0, 1, 0, &ov); err != nil {
		t.Fatal(err)
	}
	if !noRelayLease(dir) {
		t.Fatal("released lock marked busy")
	}
	state := filepath.Join(dir, "netrelay-state.json")
	if err := os.WriteFile(state, []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	if noRelayLease(dir) {
		t.Fatal("must not restart when proxy recovery is pending")
	}
	if b, err := os.ReadFile(state); err != nil || string(b) != "pending" {
		t.Fatal("proxy state changed")
	}
}
