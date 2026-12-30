package capture

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestFilterDisplayModes(t *testing.T) {
	raw := []DisplayModeSpec{
		{Width: 640, Height: 480, Hz: 60},   // too small
		{Width: 1921, Height: 1080, Hz: 60}, // odd width
		{Width: 1920, Height: 1080, Hz: 30},
		{Width: 1920, Height: 1080, Hz: 60},
		{Width: 1920, Height: 1080, Hz: 144},
		{Width: 2560, Height: 1440, Hz: 75},
		{Width: 2560, Height: 1440, Hz: 144},
		{Width: 3840, Height: 2160, Hz: 60},
		{Width: 1280, Height: 720, Hz: 0}, // 0 normalizes to 60
	}
	got := FilterDisplayModes(raw)
	if len(got) != 4 {
		t.Fatalf("expected 4 filtered modes, got %d: %+v", len(got), got)
	}
	// Sorted descending by pixel area.
	if got[0] != (DisplayModeSpec{Width: 3840, Height: 2160, Hz: 60}) {
		t.Fatalf("unexpected mode[0]: %+v", got[0])
	}
	if got[1] != (DisplayModeSpec{Width: 2560, Height: 1440, Hz: 144}) {
		t.Fatalf("expected highest <=144Hz for 2560x1440 when 60Hz absent, got %+v", got[1])
	}
	if got[2] != (DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}) {
		t.Fatalf("expected 60Hz preferred for 1920x1080, got %+v", got[2])
	}
	if got[3] != (DisplayModeSpec{Width: 1280, Height: 720, Hz: 60}) {
		t.Fatalf("expected 1280x720@60Hz, got %+v", got[3])
	}
}

func TestDisplayModeGuardPersistsOriginalAndRestores(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "display-restore.json")
	guard := NewDisplayModeGuard(statePath)

	orig := DisplayModeSpec{Width: 3840, Height: 2160, Hz: 60}
	if err := guard.RecordOriginal("0", `\\.\DISPLAY1`, orig); err != nil {
		t.Fatalf("RecordOriginal failed: %v", err)
	}
	// Second resolution change on the same monitor must NOT overwrite original.
	if err := guard.RecordOriginal("0", `\\.\DISPLAY1`, DisplayModeSpec{Width: 1920, Height: 1080, Hz: 60}); err != nil {
		t.Fatalf("second RecordOriginal failed: %v", err)
	}
	if !guard.HasModified("0") {
		t.Fatal("expected display 0 to be marked modified")
	}

	// Simulate process crash and reload persisted file.
	pending, err := LoadPendingDisplayRestores(statePath)
	if err != nil {
		t.Fatalf("LoadPendingDisplayRestores failed: %v", err)
	}
	if len(pending) != 1 || pending[0].Original != orig {
		t.Fatalf("unexpected persisted entries: %+v", pending)
	}

	// Failed restore keeps the entry persisted.
	if err := guard.RestoreAll(func(DisplayRestoreEntry) error { return errors.New("busy") }); err == nil {
		t.Fatal("expected RestoreAll error")
	}
	if !guard.HasModified("0") {
		t.Fatal("failed restore should retain pending entry")
	}

	// Successful restore clears memory and removes the persisted file.
	var applied []DisplayRestoreEntry
	if err := guard.RestoreAll(func(e DisplayRestoreEntry) error {
		applied = append(applied, e)
		return nil
	}); err != nil {
		t.Fatalf("RestoreAll failed: %v", err)
	}
	if len(applied) != 1 || applied[0].Original != orig {
		t.Fatalf("unexpected restored entries: %+v", applied)
	}
	if guard.HasModified("") {
		t.Fatal("expected guard to be empty after restore")
	}
	pending, err = LoadPendingDisplayRestores(statePath)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected persisted file removed after restore, got %+v, err=%v", pending, err)
	}
}
