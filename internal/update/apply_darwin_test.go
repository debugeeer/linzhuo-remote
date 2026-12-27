package update

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacPreflightAndPendingReceipt(t *testing.T) {
	dir := t.TempDir()
	if err := preflightMacBundle(dir); err != nil {
		t.Fatal(err)
	}
	if err := preflightMacBundle(filepath.Join(dir, "AppTranslocation", "x.app")); !errors.Is(err, ErrMacAppReadOnly) {
		t.Fatalf("unexpected translocation result %v", err)
	}
	for _, test := range []struct {
		state string
		clean bool
	}{
		{"1.2.3 pending", false},
		{"1.2.3 authorizing", false},
		{"1.2.3 replacing", false},
		{"1.2.3 authorization-failed", true},
		{"1.2.3 opening", true},
		{"invalid-version authorizing", true},
	} {
		if err := os.WriteFile(filepath.Join(dir, "apply-state"), []byte(test.state), 0600); err != nil {
			t.Fatal(err)
		}
		if reportMacInstall(dir) != test.clean {
			t.Fatalf("cleanup during %q", test.state)
		}
	}
}

func TestMacSwapPreservesExistingAppOnBadBundle(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-n", "-c", macApplyScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper syntax: %v %s", err, out)
	}
	// Invoke only the unprivileged swap on temporary fixtures, never launch an app.
	_, body, ok := strings.Cut(macApplyScript, "swap='\n")
	swap, _, end := strings.Cut(body, "\n'\n")
	if !ok || !end {
		t.Fatal("missing swap")
	}
	root := t.TempDir()
	old, next := filepath.Join(root, "Owner's App.app"), filepath.Join(root, "Not an app")
	for _, path := range []string{old, next, old + ".old"} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec.Command("/bin/sh", "-c", swap, "test", old, next).Run(); err == nil {
		t.Fatal("accepted invalid bundle")
	}
	for _, path := range []string{old, old + ".old"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}
