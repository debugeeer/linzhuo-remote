package kvm

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestConfigNormalizationAndDeduplication(t *testing.T) {
	raw := Config{
		Enabled: true,
		Edges: map[Edge]string{
			EdgeTop:    "  AABBCCDDEEFF ",
			EdgeLeft:   "aabbccddeeff", // duplicate should be dropped
			EdgeRight:  "lanremote://192.168.1.2:48731?token=secret", // rejected
			EdgeBottom: "112233445566",
		},
		EdgeDelayMs:   -10,
		SyncClipboard: true,
	}
	norm := NormalizeConfig(raw)
	if norm.EdgeDelayMs != DefaultEdgeDelayMs {
		t.Fatalf("EdgeDelayMs = %d, want %d", norm.EdgeDelayMs, DefaultEdgeDelayMs)
	}
	if norm.Edges[EdgeTop] != "aabbccddeeff" {
		t.Fatalf("top edge = %q, want aabbccddeeff", norm.Edges[EdgeTop])
	}
	if _, dup := norm.Edges[EdgeLeft]; dup {
		t.Fatalf("duplicate device on left edge was not removed: %+v", norm.Edges)
	}
	if _, bad := norm.Edges[EdgeRight]; bad {
		t.Fatalf("token-bearing URL was not rejected on right edge: %+v", norm.Edges)
	}
	if norm.Edges[EdgeBottom] != "112233445566" {
		t.Fatalf("bottom edge = %q, want 112233445566", norm.Edges[EdgeBottom])
	}

	// AssignEdge moves an existing device cleanly to the new edge.
	reassigned := AssignEdge(norm, EdgeRight, "aabbccddeeff")
	if reassigned.Edges[EdgeRight] != "aabbccddeeff" {
		t.Fatalf("right edge = %q, want aabbccddeeff", reassigned.Edges[EdgeRight])
	}
	if _, old := reassigned.Edges[EdgeTop]; old {
		t.Fatalf("old top edge assignment should be cleared: %+v", reassigned.Edges)
	}

	// UnmarshalJSON fills safe defaults when optional fields are omitted.
	var fromDisk Config
	if err := json.Unmarshal([]byte(`{"enabled":false,"edges":{"left":"deadbeef1234"}}`), &fromDisk); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if fromDisk.EdgeDelayMs != DefaultEdgeDelayMs || !fromDisk.SyncClipboard ||
		!fromDisk.CornerDeadZone || !fromDisk.BlockWhileDragging || fromDisk.RequireModifier != ModifierNone {
		t.Fatalf("unexpected defaults after unmarshal: %+v", fromDisk)
	}
	if DefaultEdgeDelayMs != 120 {
		t.Fatalf("DefaultEdgeDelayMs = %d, want 120", DefaultEdgeDelayMs)
	}

	// Backward compat: legacy saved 50ms config is preserved while enabling new guards by default.
	var legacy Config
	if err := json.Unmarshal([]byte(`{"enabled":true,"edgeDelayMs":50}`), &legacy); err != nil {
		t.Fatalf("UnmarshalJSON legacy: %v", err)
	}
	if legacy.EdgeDelayMs != 50 || !legacy.CornerDeadZone || !legacy.BlockWhileDragging || legacy.RequireModifier != ModifierNone {
		t.Fatalf("unexpected legacy unmarshal: %+v", legacy)
	}

	// Supported delay presets: 0, 50, 120, 220.
	for _, tc := range [][2]int{{-5, 120}, {0, 0}, {20, 0}, {50, 50}, {120, 120}, {220, 220}, {500, 220}} {
		if got := NormalizeEdgeDelayMs(tc[0]); got != tc[1] {
			t.Fatalf("NormalizeEdgeDelayMs(%d) = %d, want %d", tc[0], got, tc[1])
		}
	}
}

func TestRouterAntiMisTriggerCornerDeadZoneDragGuardModifierAndPause(t *testing.T) {
	bounds := ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080}
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	// 1. Corner Dead-Zone ignores top/bottom 10% on left/right edges and left/right 10% on top/bottom edges.
	t.Run("corner dead zone", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.EdgeDelayMs = 0
		cfg.Edges = map[Edge]string{
			EdgeLeft:  "peerleft1234",
			EdgeRight: "peerright123",
			EdgeTop:   "peertop12345",
		}
		r := NewRouter(cfg)
		r.SetPeerReady("peerleft1234", true, t0)
		r.SetPeerReady("peerright123", true, t0)
		r.SetPeerReady("peertop12345", true, t0)

		// Top-left menu (0, 20), bottom-left Start menu (0, 1060), top-right close X (1919, 12), bottom-right tray (1919, 1070) -> BLOCKED!
		for _, pt := range [][2]int{{0, 0}, {0, 50}, {0, 107}, {0, 972}, {0, 1079}, {1919, 12}, {1919, 1060}, {100, 0}, {1800, 0}} {
			if _, enter := r.OnLocalPointer(pt[0], pt[1], bounds, t0); enter {
				t.Fatalf("corner dead zone failed to block (%d,%d)", pt[0], pt[1])
			}
		}
		// Middle 80% of left edge crosses cleanly!
		act, enter := r.OnLocalPointer(0, 540, bounds, t0)
		if !enter || act.DeviceID != "peerleft1234" {
			t.Fatalf("expected middle left edge to cross, got enter=%v act=%+v", enter, act)
		}
	})

	// 2. Drag Guard blocks edge crossing while any mouse button is held down.
	t.Run("drag guard", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.EdgeDelayMs = 0
		cfg.Edges = map[Edge]string{EdgeLeft: "peerleft1234"}
		r := NewRouter(cfg)
		r.SetPeerReady("peerleft1234", true, t0)

		// Hold left button (dragging window to Windows Snap left edge) -> blocked!
		r.OnLocalMouseButton(MouseBtnLeft, true)
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0); enter {
			t.Fatal("crossed while left mouse button was held")
		}
		// Also hold right button, release left -> still blocked while right is held!
		r.OnLocalMouseButton(MouseBtnRight, true)
		r.OnLocalMouseButton(MouseBtnLeft, false)
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0); enter {
			t.Fatal("crossed while right mouse button was still held")
		}
		// Release right button -> crossing succeeds!
		r.OnLocalMouseButton(MouseBtnRight, false)
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0); !enter {
			t.Fatal("expected crossing once all mouse buttons released")
		}
	})

	// 3. RequireModifier ("ctrl" / "alt") gates crossing without swallowing modifier keys.
	t.Run("require modifier ctrl and alt", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.EdgeDelayMs = 0
		cfg.RequireModifier = ModifierCtrl
		cfg.Edges = map[Edge]string{EdgeLeft: "peerleft1234"}
		r := NewRouter(cfg)
		r.SetPeerReady("peerleft1234", true, t0)

		// Without Ctrl -> blocked.
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0); enter {
			t.Fatal("crossed without Ctrl when RequireModifier=ctrl")
		}
		// Holding Alt when Ctrl is required -> still blocked.
		if sw, _, _ := r.OnLocalKey("AltLeft", true, t0); sw {
			t.Fatal("AltLeft in ModeLocal must never be swallowed")
		}
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0); enter {
			t.Fatal("crossed with Alt instead of Ctrl")
		}
		r.OnLocalKey("AltLeft", false, t0)

		// Holding ControlLeft (not swallowed!) -> crosses cleanly!
		if sw, _, _ := r.OnLocalKey("ControlLeft", true, t0); sw {
			t.Fatal("ControlLeft in ModeLocal must never be swallowed")
		}
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0); !enter {
			t.Fatal("expected crossing while ControlLeft held")
		}
		// Return to Local: localMods must have been cleared on enter so Ctrl is NOT stuck!
		r.ReturnToLocal("test", t0)
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0.Add(time.Second)); enter {
			t.Fatal("local Ctrl state leaked across Remote session")
		}

		// Switch to Alt requirement.
		cfg.RequireModifier = ModifierAlt
		r.UpdateConfig(cfg)
		r.OnLocalKey("AltRight", true, t0.Add(2*time.Second))
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0.Add(2*time.Second)); !enter {
			t.Fatal("expected crossing while AltRight held for RequireModifier=alt")
		}
	})

	// 4. Global Ctrl+Alt+P toggles pause in ModeLocal AND returns + pauses from ModeRemote.
	t.Run("ctrl+alt+p pause and resume", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.EdgeDelayMs = 0
		cfg.Edges = map[Edge]string{EdgeLeft: "peerleft1234"}
		r := NewRouter(cfg)
		r.SetPeerReady("peerleft1234", true, t0)

		// Local Ctrl+Alt+P -> pauses KVM and swallows KeyP.
		r.OnLocalKey("ControlLeft", true, t0)
		r.OnLocalKey("AltLeft", true, t0)
		sw, toggled, paused := r.OnLocalKey("KeyP", true, t0)
		if !sw || !toggled || !paused || !r.Paused() {
			t.Fatalf("local Ctrl+Alt+P down = (sw=%v, toggled=%v, paused=%v), want (true, true, true)", sw, toggled, paused)
		}
		// Key auto-repeat while held must not unpause!
		if _, repToggle, repPaused := r.OnLocalKey("KeyP", true, t0.Add(50*time.Millisecond)); repToggle || !repPaused {
			t.Fatalf("auto-repeat toggled pause unexpectedly: repToggle=%v repPaused=%v", repToggle, repPaused)
		}
		r.OnLocalKey("KeyP", false, t0.Add(60*time.Millisecond))
		r.OnLocalKey("AltLeft", false, t0.Add(70*time.Millisecond))
		r.OnLocalKey("ControlLeft", false, t0.Add(80*time.Millisecond))

		// While paused, edge crossing is blocked!
		if _, enter := r.OnLocalPointer(0, 540, bounds, t0.Add(100*time.Millisecond)); enter {
			t.Fatal("crossed while KVM was paused")
		}

		// Second Ctrl+Alt+P resumes KVM -> edge crossing succeeds!
		r.OnLocalKey("ControlLeft", true, t0.Add(200*time.Millisecond))
		r.OnLocalKey("AltLeft", true, t0.Add(200*time.Millisecond))
		sw, toggled, paused = r.OnLocalKey("KeyP", true, t0.Add(200*time.Millisecond))
		if !sw || !toggled || paused || r.Paused() {
			t.Fatalf("resume Ctrl+Alt+P = (sw=%v, toggled=%v, paused=%v), want (true, true, false)", sw, toggled, paused)
		}
		r.OnLocalKey("KeyP", false, t0.Add(210*time.Millisecond))
		r.OnLocalKey("AltLeft", false, t0.Add(210*time.Millisecond))
		r.OnLocalKey("ControlLeft", false, t0.Add(210*time.Millisecond))

		if _, enter := r.OnLocalPointer(0, 540, bounds, t0.Add(300*time.Millisecond)); !enter {
			t.Fatal("expected crossing after resuming via Ctrl+Alt+P")
		}

		// Pressing Ctrl+Alt+P in ModeRemote returns to Local immediately AND pauses!
		r.OnRemoteKey("ControlLeft", true, t0.Add(400*time.Millisecond))
		r.OnRemoteKey("AltLeft", true, t0.Add(400*time.Millisecond))
		dec := r.OnRemoteKey("KeyP", true, t0.Add(400*time.Millisecond))
		if !dec.EmergencyReturn || dec.Reason != "hotkey_pause_toggle" || r.Mode() != ModeLocal || !r.Paused() {
			t.Fatalf("remote Ctrl+Alt+P = %+v mode=%s paused=%v", dec, r.Mode(), r.Paused())
		}
	})
}

func TestRouterEdgeDwellAndCrossing(t *testing.T) {
	bounds := ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080}
	cfg := Config{
		Enabled:       true,
		Edges:         map[Edge]string{EdgeRight: "peer12345678"},
		EdgeDelayMs:   50,
		SyncClipboard: true,
	}
	r := NewRouter(cfg)
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	// Peer not ready yet -> must not cross.
	if _, enter := r.OnLocalPointer(1919, 540, bounds, t0); enter {
		t.Fatal("crossed onto offline peer")
	}

	r.SetPeerReady("peer12345678", true, t0)

	// Touch right edge -> starts dwell timer.
	if _, enter := r.OnLocalPointer(1919, 540, bounds, t0); enter {
		t.Fatal("crossed before EdgeDelayMs elapsed")
	}
	// Still below 50ms -> no crossing.
	if _, enter := r.OnLocalPointer(1919, 540, bounds, t0.Add(40*time.Millisecond)); enter {
		t.Fatal("crossed at 40ms < 50ms")
	}
	// Moving away resets dwell timer.
	if _, enter := r.OnLocalPointer(1900, 540, bounds, t0.Add(45*time.Millisecond)); enter {
		t.Fatal("crossed away from edge")
	}
	// Re-touch at t+50ms -> dwell restarts.
	if _, enter := r.OnLocalPointer(1919, 270, bounds, t0.Add(50*time.Millisecond)); enter {
		t.Fatal("dwell should have reset after leaving edge")
	}
	// Past 50ms dwell -> crosses cleanly with accurate vertical ratio.
	act, enter := r.OnLocalPointer(1919, 270, bounds, t0.Add(105*time.Millisecond))
	if !enter {
		t.Fatal("expected crossing after dwell elapsed")
	}
	if act.DeviceID != "peer12345678" || act.LocalEdge != EdgeRight || act.RemoteEdge != EdgeLeft {
		t.Fatalf("unexpected enter action: %+v", act)
	}
	wantRatio := float64(270) / float64(1079)
	if math.Abs(act.Ratio-wantRatio) > 0.001 {
		t.Fatalf("enter ratio = %.4f, want %.4f", act.Ratio, wantRatio)
	}
	if r.Mode() != ModeRemote {
		t.Fatalf("mode = %s, want remote", r.Mode())
	}
}

func TestRouterEmergencyEscapeHatches(t *testing.T) {
	bounds := ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080}
	enterRemote := func(r *Router, now time.Time) {
		r.SetPeerReady("peer12345678", true, now)
		if _, ok := r.OnLocalPointer(1919, 500, bounds, now); !ok {
			t.Fatal("expected immediate entry with EdgeDelayMs=0")
		}
	}

	baseCfg := Config{Enabled: true, Edges: map[Edge]string{EdgeRight: "peer12345678"}, EdgeDelayMs: 0}
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	// 1. Pause key immediately returns to Local.
	r := NewRouter(baseCfg)
	enterRemote(r, t0)
	d := r.OnRemoteKey("Pause", true, t0.Add(10*time.Millisecond))
	if !d.EmergencyReturn || d.Reason != "hotkey_pause" || r.Mode() != ModeLocal {
		t.Fatalf("Pause escape failed: %+v mode=%s", d, r.Mode())
	}

	// 2. Ctrl + Alt + Home immediately returns to Local.
	r = NewRouter(baseCfg)
	enterRemote(r, t0)
	_ = r.OnRemoteKey("ControlLeft", true, t0.Add(10*time.Millisecond))
	_ = r.OnRemoteKey("AltLeft", true, t0.Add(20*time.Millisecond))
	d = r.OnRemoteKey("Home", true, t0.Add(30*time.Millisecond))
	if !d.EmergencyReturn || d.Reason != "hotkey_ctrl_alt_home" || r.Mode() != ModeLocal {
		t.Fatalf("Ctrl+Alt+Home escape failed: %+v mode=%s", d, r.Mode())
	}

	// 3. Ctrl + Alt + Delete is NEVER swallowed and returns to Local.
	r = NewRouter(baseCfg)
	enterRemote(r, t0)
	_ = r.OnRemoteKey("ControlLeft", true, t0.Add(10*time.Millisecond))
	_ = r.OnRemoteKey("AltLeft", true, t0.Add(20*time.Millisecond))
	d = r.OnRemoteKey("Delete", true, t0.Add(30*time.Millisecond))
	if d.SwallowLocal || !d.PassThroughLocal || !d.EmergencyReturn || r.Mode() != ModeLocal {
		t.Fatalf("Ctrl+Alt+Del must never be swallowed: %+v mode=%s", d, r.Mode())
	}

	// 4. Triple-Tap Esc within 900ms (ignoring auto-repeat while held) triggers return.
	r = NewRouter(baseCfg)
	enterRemote(r, t0)
	d = r.OnRemoteKey("Escape", true, t0.Add(100*time.Millisecond))
	if d.EmergencyReturn {
		t.Fatal("1st Esc must not trigger return")
	}
	// Key auto-repeat while still held must not count as 2nd or 3rd tap.
	_ = r.OnRemoteKey("Escape", true, t0.Add(150*time.Millisecond))
	_ = r.OnRemoteKey("Escape", true, t0.Add(200*time.Millisecond))
	if r.Mode() != ModeRemote {
		t.Fatal("auto-repeated held Esc must not trigger triple-Esc")
	}
	_ = r.OnRemoteKey("Escape", false, t0.Add(220*time.Millisecond))
	_ = r.OnRemoteKey("Escape", true, t0.Add(400*time.Millisecond))
	_ = r.OnRemoteKey("Escape", false, t0.Add(450*time.Millisecond))
	d = r.OnRemoteKey("Escape", true, t0.Add(850*time.Millisecond))
	if !d.EmergencyReturn || d.Reason != "hotkey_triple_esc" || r.Mode() != ModeLocal {
		t.Fatalf("3rd Esc within 900ms should trigger return: %+v mode=%s", d, r.Mode())
	}

	// 5. Stale Esc taps (> 900ms apart) do NOT trigger false positives.
	r = NewRouter(baseCfg)
	enterRemote(r, t0)
	_ = r.OnRemoteKey("Escape", true, t0)
	_ = r.OnRemoteKey("Escape", false, t0.Add(50*time.Millisecond))
	_ = r.OnRemoteKey("Escape", true, t0.Add(600*time.Millisecond))
	_ = r.OnRemoteKey("Escape", false, t0.Add(650*time.Millisecond))
	d = r.OnRemoteKey("Escape", true, t0.Add(1100*time.Millisecond))
	if d.EmergencyReturn || r.Mode() != ModeRemote {
		t.Fatalf("Esc taps >900ms apart should not trigger: %+v", d)
	}

	// 6. Peer disconnect while in Remote mode immediately snaps back to Local.
	r = NewRouter(baseCfg)
	enterRemote(r, t0)
	leave, ok := r.SetPeerReady("peer12345678", false, t0.Add(20*time.Millisecond))
	if !ok || leave.Reason != "peer_disconnected" || r.Mode() != ModeLocal {
		t.Fatalf("peer disconnect should snap to Local: ok=%v leave=%+v mode=%s", ok, leave, r.Mode())
	}
}

func TestReturnDetectorOvershootAndRatio(t *testing.T) {
	bounds := ScreenBounds{Left: 0, Top: 0, Width: 2560, Height: 1440}
	var det ReturnDetector

	x, y, _, _ := det.Enter(bounds, EdgeLeft, 0.5)
	if x != EntryInsetPixels {
		t.Fatalf("entry x = %d, want %d", x, EntryInsetPixels)
	}
	if math.Abs(float64(y)-720) > 1 {
		t.Fatalf("entry y = %d, want ~720", y)
	}

	// Move right into remote screen -> no return.
	if _, _, trig, _ := det.MoveRel(100, 0); trig {
		t.Fatal("moving away from return edge must not trigger return")
	}

	// Move back to left boundary (106 -> 0, overshoot 0).
	if _, _, trig, _ := det.MoveRel(-106, 0); trig {
		t.Fatal("reaching boundary without overshoot must not trigger yet")
	}

	// Push 3px past left edge -> below 6px threshold.
	if _, _, trig, _ := det.MoveRel(-3, 0); trig {
		t.Fatal("3px overshoot should not trigger yet")
	}

	// Push 4px more -> total 7px >= 6px triggers return at ~0.5 ratio!
	_, _, trig, ratio := det.MoveRel(-4, 0)
	if !trig {
		t.Fatal("7px cumulative overshoot should trigger return")
	}
	if math.Abs(ratio-0.5) > 0.002 {
		t.Fatalf("return ratio = %.4f, want ~0.5", ratio)
	}
	if det.Active() {
		t.Fatal("detector should be inactive after triggering return")
	}
}

func TestRouterRemoteReturnWarpAndCooldown(t *testing.T) {
	localBounds := ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080}
	r := NewRouter(Config{Enabled: true, Edges: map[Edge]string{EdgeRight: "peer12345678"}, EdgeDelayMs: 0})
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	r.SetPeerReady("peer12345678", true, t0)
	if _, ok := r.OnLocalPointer(1919, 540, localBounds, t0); !ok {
		t.Fatal("failed to enter remote")
	}

	wx, wy, ok := r.OnRemoteReturn("peer12345678", EdgeLeft, 0.25, localBounds, t0.Add(50*time.Millisecond))
	if !ok {
		t.Fatal("OnRemoteReturn returned false")
	}
	if wx != 1919-LocalReturnInsetPixels {
		t.Fatalf("warpX = %d, want %d", wx, 1919-LocalReturnInsetPixels)
	}
	if math.Abs(float64(wy)-270) > 1 {
		t.Fatalf("warpY = %d, want ~270", wy)
	}

	// Immediate bump during cooldown does not bounce back onto remote.
	if _, enter := r.OnLocalPointer(1919, 270, localBounds, t0.Add(100*time.Millisecond)); enter {
		t.Fatal("should respect recross cooldown")
	}
	// After cooldown expires, intentional crossing works again.
	if _, enter := r.OnLocalPointer(1919, 270, localBounds, t0.Add(300*time.Millisecond)); !enter {
		t.Fatal("expected crossing after cooldown expired")
	}
}
