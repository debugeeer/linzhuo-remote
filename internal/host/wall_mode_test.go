package host

import (
	"context"
	"io"
	"log"
	"runtime"
	"strings"
	"testing"
	"time"

	"lanremote/internal/capture"
)

func TestNormalizeWallModeClamping(t *testing.T) {
	// Defaults when active with omitted/zero values.
	def := normalizeWallMode(wallModeRequest{Active: true})
	if !def.active || def.maxFPS != wallModeDefaultFPS || def.maxKbps != wallModeDefaultKbps || def.maxWidth != 0 {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	// Lower bounds clamp cleanly.
	low := normalizeWallMode(wallModeRequest{Active: true, MaxFPS: 1, MaxKbps: 50, MaxWidth: 100})
	if low.maxFPS != wallModeMinFPS || low.maxKbps != wallModeMinKbps || low.maxWidth != wallModeMinWidth {
		t.Fatalf("unexpected low clamp: %+v", low)
	}

	// Upper bounds clamp cleanly and align width to even pixels.
	high := normalizeWallMode(wallModeRequest{Active: true, MaxFPS: 120, MaxKbps: 20000, MaxWidth: 4096})
	if high.maxFPS != wallModeMaxFPS || high.maxKbps != wallModeMaxKbps || high.maxWidth != wallModeMaxWidth {
		t.Fatalf("unexpected high clamp: %+v", high)
	}

	odd := normalizeWallMode(wallModeRequest{Active: true, MaxFPS: 12, MaxKbps: 900, MaxWidth: 961})
	if odd.maxWidth != 960 {
		t.Fatalf("expected even width 960, got %d", odd.maxWidth)
	}

	// Inactive clears all limits.
	off := normalizeWallMode(wallModeRequest{Active: false, MaxFPS: 15, MaxKbps: 1200, MaxWidth: 960})
	if off.active || off.maxFPS != 0 || off.maxKbps != 0 || off.maxWidth != 0 {
		t.Fatalf("expected zero state on inactive, got %+v", off)
	}
}

func TestApplyWallModeConfig(t *testing.T) {
	base := capture.Config{
		Width:       2560,
		Height:      1440,
		FPS:         60,
		BitrateKbps: 12000,
		H264Level:   52,
	}

	// Inactive returns identical config.
	if got := applyWallModeConfig(base, wallModeState{}); got != base {
		t.Fatalf("inactive wall mode mutated config: got %+v want %+v", got, base)
	}

	// Active caps FPS, bitrate, and scales resolution while keeping aspect ratio.
	wall := normalizeWallMode(wallModeRequest{Active: true, MaxFPS: 15, MaxKbps: 1200, MaxWidth: 960})
	got := applyWallModeConfig(base, wall)
	if got.Width != 960 || got.Height != 540 || got.FPS != 15 || got.BitrateKbps != 1200 || got.H264Level != 31 {
		t.Fatalf("unexpected wall config: %+v", got)
	}

	// Never upscales a lower base preset.
	smallBase := capture.Config{Width: 640, Height: 360, FPS: 10, BitrateKbps: 500, H264Level: 31}
	gotSmall := applyWallModeConfig(smallBase, wall)
	if gotSmall.Width != 640 || gotSmall.Height != 360 || gotSmall.FPS != 10 || gotSmall.BitrateKbps != 500 {
		t.Fatalf("wall mode should not upscale lower preset: %+v", gotSmall)
	}
}

func TestWallModeLiveGateEnterExitAndBackwardCompat(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var restarted bool
	s := &session{
		host: &host{logger: log.New(io.Discard, "", 0)},
		ctx:  ctx,
		keyFrameReq: make(chan struct{}, 1),
		bgFrameGate: capture.NewFrameRateUpdates(60),
		captureCancel: func() {
			restarted = true
		},
	}
	s.wall.normalKbps = 10000

	// Unrelated message type is ignored (returns false).
	if s.handleWallMode("visibility", []byte(`{"hidden":true}`)) {
		t.Fatal("handleWallMode should not consume non-wall-mode message")
	}
	// Malformed or oversized payloads are safely absorbed without changing state.
	if !s.handleWallMode("wall-mode", []byte(`{bad json`)) {
		t.Fatal("expected malformed wall-mode to be absorbed")
	}
	oversized := `{"active":true,"pad":"` + strings.Repeat("a", 600) + `"}`
	if !s.handleWallMode("wall-mode", []byte(oversized)) {
		t.Fatal("expected oversized wall-mode to be absorbed")
	}
	if s.wallActive() || restarted {
		t.Fatal("invalid payloads must not activate wall mode or restart capture")
	}

	// Enter wall mode on live gate: updates frame gate & effective bitrate without restart.
	if !s.handleWallMode("wall-mode", []byte(`{"active":true,"maxFps":12,"maxKbps":900,"maxWidth":640}`)) {
		t.Fatal("expected valid wall-mode to be handled")
	}
	if restarted {
		t.Fatal("live frame gate path should not restart capture")
	}
	s.qualityMu.Lock()
	if !s.wall.state.active || s.effectiveFrameGateLimitLocked() != 12 || s.effectiveWallBitrateLocked() != 900 {
		s.qualityMu.Unlock()
		t.Fatalf("unexpected live wall state: state=%+v gate=%d kbps=%d",
			s.wall.state, s.effectiveFrameGateLimitLocked(), s.effectiveWallBitrateLocked())
	}
	s.qualityMu.Unlock()

	// Visibility hidden must be ignored while wall mode is active.
	s.handleVisibility("visibility", []byte(`{"hidden":true}`))
	if s.bgPaused || s.bgStandby.Load() {
		t.Fatal("visibility hidden must not pause or standby active wall mode session")
	}

	// Exit wall mode: restores gate limit to 0, restores normal bitrate, and requests keyframe.
	if !s.handleWallMode("wall-mode", []byte(`{"active":false}`)) {
		t.Fatal("expected wall-mode exit to be handled")
	}
	if restarted {
		t.Fatal("live frame gate exit should not restart capture")
	}
	s.qualityMu.Lock()
	if s.wall.state.active || s.effectiveFrameGateLimitLocked() != 0 || s.effectiveWallBitrateLocked() != 10000 {
		s.qualityMu.Unlock()
		t.Fatalf("failed to restore normal limits on exit: state=%+v gate=%d kbps=%d",
			s.wall.state, s.effectiveFrameGateLimitLocked(), s.effectiveWallBitrateLocked())
	}
	s.qualityMu.Unlock()
	select {
	case <-s.keyFrameReq:
	default:
		t.Fatal("expected keyframe request on wall-mode exit")
	}
}

func TestWallModeCaptureLoopLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	type captureStart struct {
		ctx context.Context
		cfg capture.Config
	}
	started := make(chan captureStart, 6)
	h := &host{
		input:  &testInput{released: make(chan struct{}, 1)},
		logger: log.New(io.Discard, "", 0),
		rtx:    newRTXSeqFactory(),
		capture: func(video context.Context, cfg capture.Config, _ func([]byte) error) error {
			select {
			case started <- captureStart{ctx: video, cfg: cfg}:
			case <-video.Done():
			}
			<-video.Done()
			return video.Err()
		},
	}
	s := &session{
		host:        h,
		ctx:         ctx,
		cancel:      cancel,
		preset:      "qhd",
		connected:   make(chan struct{}),
		done:        make(chan struct{}),
		bgWake:      make(chan struct{}, 1),
		keyFrameReq: make(chan struct{}, 1),
	}
	close(s.connected)
	base := capture.Config{Width: 2560, Height: 1440, FPS: 60, BitrateKbps: 12000, H264Level: 52}
	go s.run(base)
	defer func() {
		cancel()
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
			t.Error("session did not shut down")
		}
	}()

	waitStart := func() captureStart {
		t.Helper()
		select {
		case st := <-started:
			return st
		case <-s.done:
			t.Fatalf("session ended unexpectedly: %s", s.problem)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for capture start")
		}
		return captureStart{}
	}

	first := waitStart()
	if first.cfg.Width != 2560 || first.cfg.FPS != 60 || first.cfg.BitrateKbps != 12000 {
		t.Fatalf("initial capture config mismatch: %+v", first.cfg)
	}

	// Enter wall mode.
	s.handleWallMode("wall-mode", []byte(`{"active":true,"maxFps":15,"maxKbps":1200,"maxWidth":960}`))
	if runtime.GOOS != "darwin" {
		wallRun := waitStart()
		if wallRun.cfg.Width != 960 || wallRun.cfg.Height != 540 || wallRun.cfg.FPS != 15 || wallRun.cfg.BitrateKbps != 1200 {
			t.Fatalf("wall capture config mismatch: %+v", wallRun.cfg)
		}
		// Identical wall-mode update must not restart capture.
		s.handleWallMode("wall-mode", []byte(`{"active":true,"maxFps":15,"maxKbps":1200,"maxWidth":960}`))
		if wallRun.ctx.Err() != nil {
			t.Fatal("identical wall-mode message restarted capture unnecessarily")
		}
	}

	// Visibility pause must be ignored while wall mode is active.
	s.handleVisibility("visibility", []byte(`{"hidden":true}`))
	if s.bgPaused {
		t.Fatal("session entered bgPaused while wall mode is active")
	}

	// Exit wall mode -> immediately restore crisp 60 FPS full control.
	s.handleWallMode("wall-mode", []byte(`{"active":false}`))
	if runtime.GOOS != "darwin" {
		restored := waitStart()
		if restored.cfg.Width != 2560 || restored.cfg.Height != 1440 || restored.cfg.FPS != 60 || restored.cfg.BitrateKbps != 12000 {
			t.Fatalf("exit wall mode did not restore base config: %+v", restored.cfg)
		}
	}

	// Pause session via visibility, then verify entering wall mode wakes it cleanly.
	s.handleVisibility("visibility", []byte(`{"hidden":true}`))
	if !s.bgPaused {
		t.Fatal("expected session to pause when wall mode is inactive")
	}
	s.handleWallMode("wall-mode", []byte(`{"active":true,"maxFps":10,"maxKbps":750,"maxWidth":640}`))
	if s.bgPaused {
		t.Fatal("entering wall mode must clear bgPaused")
	}
	woken := waitStart()
	if runtime.GOOS != "darwin" {
		if woken.cfg.Width != 640 || woken.cfg.Height != 360 || woken.cfg.FPS != 10 || woken.cfg.BitrateKbps != 750 {
			t.Fatalf("woken wall config mismatch: %+v", woken.cfg)
		}
	} else {
		if woken.cfg.BitrateKbps != 750 {
			t.Fatalf("woken darwin wall bitrate cap mismatch: %+v", woken.cfg)
		}
	}
}
