//go:build windows

package main

import (
	"errors"
	"testing"
)

const (
	previousAutoStartImage = `C:\Users\Test\AppData\Local\Programs\Linzhuo\Linzhuo.exe`
	activeAutoStartImage   = `C:\Program Files\LinzhuoService\Linzhuo.exe`
)

// No registry, desktop, executable or filesystem access.
type fakeAutoStart struct {
	autoStartSettings
	cmd                 string
	approved, oldExists bool
	writes              int
}

func mockAutoStart() *fakeAutoStart {
	f := &fakeAutoStart{cmd: autoStartCommand(previousAutoStartImage), approved: true}
	f.autoStartSettings = autoStartSettings{
		image:    activeAutoStartImage,
		standard: []string{activeAutoStartImage, previousAutoStartImage},
		read:     func() (string, error) { return f.cmd, nil },
		write:    func(v string) error { f.cmd = v; f.writes++; return nil },
		allowed:  func() (bool, error) { return f.approved, nil },
		probe: func(path string) (bool, error) {
			return path == activeAutoStartImage || (path == previousAutoStartImage && f.oldExists), nil
		},
	}
	return f
}

func TestAutoStartRepair(t *testing.T) {
	f := mockAutoStart()
	if on, err := f.action("status"); err != nil || on {
		t.Fatalf("missing target reported enabled: %v, %v", on, err)
	}
	if f.repair() != autoStartRepaired || f.cmd != `"C:\Program Files\LinzhuoService\Linzhuo.exe" --minimized` {
		t.Fatalf("wrong repair %q", f.cmd)
	}
	if f.repair() != autoStartValid || f.writes != 1 {
		t.Fatal("repaired value must not be rewritten")
	}
	if on, err := f.action("disable"); err != nil || on || f.cmd != "" || f.repair() != autoStartDisabled {
		t.Fatal("manual disable was not preserved")
	}
	if on, err := f.action("enable"); err != nil || !on || f.cmd != autoStartCommand(activeAutoStartImage) {
		t.Fatal("manual enable did not verify the expected target")
	}
}

func TestAutoStartPreservesUserChoice(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fakeAutoStart)
		want   byte
	}{
		{"absent", func(f *fakeAutoStart) { f.cmd = "" }, autoStartDisabled},
		{"disabled by Windows", func(f *fakeAutoStart) { f.approved = false }, autoStartDisabled},
		{"existing old program", func(f *fakeAutoStart) { f.oldExists = true }, autoStartValid},
		{"foreign program", func(f *fakeAutoStart) { f.cmd = autoStartCommand(`C:\Other\Linzhuo.exe`) }, autoStartPreserved},
		{"custom cmd", func(f *fakeAutoStart) { f.cmd += " --service" }, autoStartPreserved},
		{"no minimized", func(f *fakeAutoStart) { f.cmd = `"` + previousAutoStartImage + `"` }, autoStartPreserved},
		{"temporary image", func(f *fakeAutoStart) { f.image = `C:\Temp\Linzhuo.exe` }, autoStartSkipped},
		{"access denied", func(f *fakeAutoStart) {
			f.probe = func(string) (bool, error) { return false, errors.New("access denied") }
		}, autoStartFailed},
		{"missing new file", func(f *fakeAutoStart) { f.probe = func(string) (bool, error) { return false, nil } }, autoStartFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mockAutoStart()
			tc.change(f)
			before := f.cmd
			if got := f.repair(); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
			if tc.want == autoStartPreserved {
				for _, action := range []string{"enable", "disable"} {
					if _, err := f.action(action); err == nil {
						t.Fatal("custom value accepted")
					}
				}
			}
			if !f.approved {
				if on, err := f.action("enable"); err == nil || on {
					t.Fatal("Windows startup override ignored")
				}
			}
			if f.cmd != before || f.writes != 0 {
				t.Fatal("unexpected write")
			}
		})
	}
}

func TestAutoStartRollback(t *testing.T) {
	f := mockAutoStart()
	before := f.cmd
	f.allowed = func() (bool, error) { return f.writes == 0, nil }
	if f.repair() != autoStartFailed || f.cmd != before || f.writes != 2 {
		t.Fatal("post-write approval failure must restore the prior command")
	}
	f = mockAutoStart()
	f.write = func(string) error {
		f.writes++
		f.cmd = "concurrent edit"
		return nil
	}
	if f.repair() != autoStartFailed || f.cmd != "concurrent edit" || f.writes != 1 {
		t.Fatal("rollback must preserve concurrent changes")
	}
}
