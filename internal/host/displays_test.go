package host

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"testing"

	"lanremote/internal/capture"
	"lanremote/internal/input"
)

type fakeDisplayInput struct {
	bounds input.DisplayBounds
}

func (f *fakeDisplayInput) Apply(input.Event) error            { return nil }
func (f *fakeDisplayInput) ReleaseAll()                        {}
func (f *fakeDisplayInput) SetDisplayBounds(b input.DisplayBounds) { f.bounds = b }

func TestSessionDisplaySwitchAndResolutionRestore(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("multi-display switching is active on windows and darwin")
	}

	displays := []capture.DisplayInfo{
		{
			ID: "0", Name: "显示器 1（主屏）", DeviceName: `\\.\DISPLAY1`, Primary: true,
			Left: 0, Top: 0, Width: 2560, Height: 1440, Hz: 60,
			Modes: []capture.DisplayModeSpec{
				{Width: 2560, Height: 1440, Hz: 60},
				{Width: 1920, Height: 1080, Hz: 60},
			},
		},
		{
			ID: "1", Name: "显示器 2", DeviceName: `\\.\DISPLAY2`, Primary: false,
			Left: 2560, Top: 0, Width: 1920, Height: 1080, Hz: 60,
			Modes: []capture.DisplayModeSpec{
				{Width: 1920, Height: 1080, Hz: 60},
				{Width: 1280, Height: 720, Hz: 60},
			},
		},
	}

	var applied []struct {
		id   string
		mode capture.DisplayModeSpec
	}
	ops := &displayOps{
		list: func() []capture.DisplayInfo { return displays },
		boundsByID: func(id string) (capture.DisplayBounds, bool) {
			for _, d := range displays {
				if d.ID == id {
					return capture.DisplayBounds{
						Left: d.Left, Top: d.Top, Width: d.Width, Height: d.Height,
						VirtualLeft: 0, VirtualTop: 0, VirtualWidth: 4480, VirtualHeight: 1440,
					}, true
				}
			}
			return capture.DisplayBounds{}, false
		},
		setMode: func(id string, want capture.DisplayModeSpec) (capture.DisplayModeSpec, error) {
			for i := range displays {
				if displays[i].ID == id {
					if want.Width == 1000 {
						return capture.DisplayModeSpec{}, errors.New("unsupported mode")
					}
					prev := capture.DisplayModeSpec{Width: displays[i].Width, Height: displays[i].Height, Hz: displays[i].Hz}
					displays[i].Width = want.Width
					displays[i].Height = want.Height
					if want.Hz > 0 {
						displays[i].Hz = want.Hz
					}
					applied = append(applied, struct {
						id   string
						mode capture.DisplayModeSpec
					}{id, want})
					return prev, nil
				}
			}
			return capture.DisplayModeSpec{}, errors.New("not found")
		},
		canSwitchRes: func() bool { return true },
	}

	dev := &fakeDisplayInput{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	canceledCount := 0
	s := &session{
		host:         &host{input: dev},
		ctx:          ctx,
		cancel:       cancel,
		displayOps:   ops,
		displayGuard: capture.NewDisplayModeGuard(filepath.Join(t.TempDir(), "restore.json")),
		captureCancel: func() {
			canceledCount++
		},
	}

	// 1. Switch to Display 1 -> updates displayID, triggers capture restart, updates pointer bounds.
	setDisp, _ := json.Marshal(map[string]any{"type": "display-set", "display": "1"})
	if !s.handleDisplays(nil, "display-set", setDisp) {
		t.Fatal("display-set was not handled")
	}
	if s.currentDisplayID() != "1" {
		t.Fatalf("expected active display 1, got %q", s.currentDisplayID())
	}
	if canceledCount != 1 {
		t.Fatalf("expected capture restart on display switch, count=%d", canceledCount)
	}
	if dev.bounds.Left != 2560 || dev.bounds.Width != 1920 {
		t.Fatalf("unexpected input display bounds: %+v", dev.bounds)
	}

	// 2. Reject invalid resolution without mutating guard.
	badRes, _ := json.Marshal(map[string]any{"type": "resolution-set", "display": "1", "width": 1000, "height": 700, "hz": 60})
	s.handleDisplays(nil, "resolution-set", badRes)
	if s.displayGuard.HasModified("1") {
		t.Fatal("failed resolution switch should not leave guard modified")
	}

	// 3. Apply valid temporary resolution on Display 1 (1920x1080 -> 1280x720).
	okRes, _ := json.Marshal(map[string]any{"type": "resolution-set", "display": "1", "width": 1280, "height": 720, "hz": 60})
	s.handleDisplays(nil, "resolution-set", okRes)
	if !s.displayGuard.HasModified("1") {
		t.Fatal("expected display 1 recorded in restore guard")
	}
	if displays[1].Width != 1280 || displays[1].Height != 720 {
		t.Fatalf("expected display 1 switched to 1280x720, got %dx%d", displays[1].Width, displays[1].Height)
	}
	if canceledCount != 2 {
		t.Fatalf("expected capture restart on resolution switch, count=%d", canceledCount)
	}

	// 4. Session teardown restores original 1920x1080 and resets input bounds.
	s.restoreDisplays()
	if displays[1].Width != 1920 || displays[1].Height != 1080 {
		t.Fatalf("expected display 1 restored to 1920x1080, got %dx%d", displays[1].Width, displays[1].Height)
	}
	if s.displayGuard.HasModified("") {
		t.Fatal("expected restore guard cleared after session end")
	}
	if dev.bounds != (input.DisplayBounds{}) {
		t.Fatalf("expected input bounds reset on session end, got %+v", dev.bounds)
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 mode applications (change + restore), got %d", len(applied))
	}
}
