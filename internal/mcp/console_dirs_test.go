package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveLocalFetchDirUsesConsoleUserDirs(t *testing.T) {
	tmp := t.TempDir()
	fakeDownloads := filepath.Join(tmp, "Users", "alice", "Downloads")
	fakeHome := filepath.Join(tmp, "Users", "alice")

	origDL := resolveMCPUserDownloadsDir
	origHome := resolveMCPUserHomeDir
	t.Cleanup(func() {
		resolveMCPUserDownloadsDir = origDL
		resolveMCPUserHomeDir = origHome
	})
	resolveMCPUserDownloadsDir = func() (string, error) { return fakeDownloads, nil }
	resolveMCPUserHomeDir = func() (string, error) { return fakeHome, nil }

	gotDefault, err := resolveLocalFetchDir("")
	if err != nil {
		t.Fatalf("resolveLocalFetchDir default: %v", err)
	}
	wantDefault := filepath.Join(fakeDownloads, "Linzhuo-MCP")
	if gotDefault != wantDefault {
		t.Fatalf("default fetch dir = %q, want %q", gotDefault, wantDefault)
	}
	if st, err := os.Stat(gotDefault); err != nil || !st.IsDir() {
		t.Fatalf("expected default fetch dir to exist as directory, err=%v", err)
	}

	gotTilde, err := resolveLocalFetchDir("~/Desktop/out")
	if err != nil {
		t.Fatalf("resolveLocalFetchDir tilde: %v", err)
	}
	wantTilde := filepath.Join(fakeHome, "Desktop", "out")
	if gotTilde != wantTilde {
		t.Fatalf("tilde fetch dir = %q, want %q", gotTilde, wantTilde)
	}
}
