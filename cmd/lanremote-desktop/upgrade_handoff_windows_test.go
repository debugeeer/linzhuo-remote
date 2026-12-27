//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHandoffDesktopVersion(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"1.0.32.0", "1.0.32"}, {"1.1.0", "1.1.0"}, {"0.0.1.0", "0.0.1"},
		{"", ""}, {"0.0.0.0", ""}, {"1.0.32.1", ""}, {"1.0", ""},
		{"1.01.2", ""}, {"1.0.2-beta", ""}, {"1.2.4294967296.0", ""},
	} {
		if got := desktopVersion(tc.raw); got != tc.want {
			t.Errorf("desktopVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestHandoffRestartAcknowledgement(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		// Two slots make a duplicate acknowledgement observable without blocking.
		u := &desktopUpdater{prepareID: "current", prepared: make(chan bool, 2)}
		u.acknowledgeRestart("", true)
		u.acknowledgeRestart("expired", true)
		if len(u.prepared) != 0 {
			t.Fatal("accepted an unrelated acknowledgement")
		}
		u.acknowledgeRestart("current", accepted)
		u.acknowledgeRestart("current", !accepted)
		if len(u.prepared) != 1 || <-u.prepared != accepted {
			t.Fatal("did not keep exactly the first acknowledgement")
		}
	}
}

// Hold a reader on an inert file. With FILE_SHARE_DELETE Windows permits a
// rename of the open file, as when an earlier desktop still owns its image.
func holdHandoffFile(t *testing.T, path string, shareDelete bool) *os.File {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if shareDelete {
		share |= windows.FILE_SHARE_DELETE
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(handle), path)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func handoffFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "new.bin"), filepath.Join(dir, "current.bin")
	for file, body := range map[string]string{src: "new data", dst: "running", dst + ".old": "previous"} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	holdHandoffFile(t, dst+".old", false)
	return src, dst
}

func checkHandoffFiles(t *testing.T, src, dst, expected string) {
	t.Helper()
	for file, want := range map[string]string{src: "new data", dst: expected, dst + ".old": "previous"} {
		body, err := os.ReadFile(file)
		if err != nil || string(body) != want {
			t.Errorf("read %s = %q (%v), want %q", file, body, err, want)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil || len(entries) != 3 {
		t.Errorf("unexpected staging files: %v (%v)", entries, err)
	}
}

func TestHandoffCopyWithOccupiedBackup(t *testing.T) {
	src, dst := handoffFixture(t)
	running := holdHandoffFile(t, dst, true)
	if err := copyFileAtomic(src, dst); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("running"))
	if _, err := running.ReadAt(buf, 0); err != nil || string(buf) != "running" {
		t.Fatalf("old reader lost its file: %q (%v)", buf, err)
	}
	if err := running.Close(); err != nil {
		t.Fatal(err)
	}
	checkHandoffFiles(t, src, dst, "new data")
}

func TestHandoffCopyFailurePreservesGenerations(t *testing.T) {
	t.Run("destination refuses rename", func(t *testing.T) {
		src, dst := handoffFixture(t)
		holdHandoffFile(t, dst, false)
		if err := copyFileAtomic(src, dst); err == nil {
			t.Fatal("replaced a locked destination")
		}
		checkHandoffFiles(t, src, dst, "running")
	})
	t.Run("staging file refuses publication after backup", func(t *testing.T) {
		src, dst := handoffFixture(t)
		holdHandoffFile(t, src, false)
		if err := publishReplacement(src, dst); err == nil {
			t.Fatal("published a locked file")
		}
		checkHandoffFiles(t, src, dst, "running")
	})
	t.Run("missing input", func(t *testing.T) {
		src, dst := handoffFixture(t)
		if err := copyFileAtomic(src+".missing", dst); err == nil {
			t.Fatal("accepted missing input")
		}
		checkHandoffFiles(t, src, dst, "running")
	})
}
