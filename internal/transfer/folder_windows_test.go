package transfer

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Junctions can be created without the privilege required by os.Symlink.
func TestFolderRejectsJunction(t *testing.T) {
	src := t.TempDir()
	link := filepath.Join(src, "junction")
	command := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command",
		"$ErrorActionPreference='Stop'; New-Item -ItemType Junction -Path $env:LZ_LINK -Target $env:LZ_TARGET")
	command.Env = append(os.Environ(), "LZ_LINK="+link, "LZ_TARGET="+t.TempDir())
	if out, err := command.CombinedOutput(); err != nil {
		t.Skipf("junctions unavailable: %s, %v", out, err)
	}
	for _, path := range []string{link, src} {
		if _, err := ScanFolder(t.Context(), path); err == nil {
			t.Fatal("accepted a directory junction")
		}
	}
}
