//go:build windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// Only use temporary files. Do not call installDesktopShortcuts in tests.
func TestInstallShortcutFile(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err != nil && err != syscall.Errno(1) {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "Linzhuo.exe")
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "邻桌.lnk")
	if !shortcutFile(link, exe, true) {
		t.Fatal("failed to save temporary shell link")
	}
	if !shortcutFile(link, exe, false) || shortcutFile(link, filepath.Join(dir, "other.exe"), false) {
		t.Fatal("incorrect shell link target verification")
	}
	data, err := os.ReadFile(link)
	if err != nil {
		t.Fatal(err)
	}
	data[21] |= 0x20 // RunAsUser
	if err := os.WriteFile(link, data, 0600); err != nil {
		t.Fatal(err)
	}
	if shortcutFile(link, exe, false) {
		t.Fatal("unexpected elevated shortcut accepted")
	}
}

func TestInstallShortcutCandidates(t *testing.T) {
	const first, second = "邻桌.lnk", "邻桌（新版）.lnk"
	for _, tc := range []struct {
		name, existing, fallback, want string
	}{
		{"new", "", "", first},
		{"already installed", "verified", "", first},
		{"foreign link", "unrelated", "", second},
		{"fallback installed", "unrelated", "verified", second},
		{"both taken", "unrelated", "reserved", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"stage.lnk": "verified", first: tc.existing, second: tc.fallback}
			for name, contents := range files {
				if contents != "" {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			verify := func(path string) bool {
				data, err := os.ReadFile(path)
				return err == nil && string(data) == "verified"
			}
			for i := 0; i < 2; i++ {
				got := publishShortcut(filepath.Join(dir, "stage.lnk"), dir, verify)
				if got != tc.want {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
			}
			for name, contents := range files {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if contents != "" && (err != nil || string(data) != contents) {
					t.Fatalf("changed existing %s", name)
				}
				if contents == "" && name != tc.want && !os.IsNotExist(err) {
					t.Fatalf("unexpected %s", name)
				}
			}
		})
	}
}
