package host

import (
	"context"
	"encoding/json"
	"time"

	"lanremote/internal/capture"
)

const (
	wallModeMinFPS       = 5
	wallModeMaxFPS       = 20
	wallModeDefaultFPS   = 15
	wallModeMinKbps      = 300
	wallModeMaxKbps      = 2500
	wallModeDefaultKbps  = 1500
	wallModeMinWidth     = 320
	wallModeMaxWidth     = 1920
	wallModeMinHeight    = 180
	wallModeBitrateLimit = 3 * time.Second
)

type wallModeRequest struct {
	Active   bool `json:"active"`
	MaxFPS   int  `json:"maxFps"`
	MaxKbps  int  `json:"maxKbps"`
	MaxWidth int  `json:"maxWidth"`
}

type wallModeState struct {
	active   bool
	maxFPS   int
	maxKbps  int
	maxWidth int
}

type wallSessionState struct {
	state         wallModeState
	restart       bool
	normalKbps    int
	bitrate       *capture.BitrateUpdates
	bitrateCancel context.CancelFunc
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalizeWallMode(req wallModeRequest) wallModeState {
	if !req.Active {
		return wallModeState{}
	}
	fps := req.MaxFPS
	if fps <= 0 {
		fps = wallModeDefaultFPS
	}
	fps = clampInt(fps, wallModeMinFPS, wallModeMaxFPS)

	kbps := req.MaxKbps
	if kbps <= 0 {
		kbps = wallModeDefaultKbps
	}
	kbps = clampInt(kbps, wallModeMinKbps, wallModeMaxKbps)

	width := 0
	if req.MaxWidth > 0 {
		width = clampInt(req.MaxWidth, wallModeMinWidth, wallModeMaxWidth)
		width &^= 1 // H.264 requires even dimensions
	}
	return wallModeState{
		active:   true,
		maxFPS:   fps,
		maxKbps:  kbps,
		maxWidth: width,
	}
}

func wallH264Level(cfg capture.Config) int {
	switch {
	case cfg.Width <= 1280 && cfg.Height <= 720 && cfg.FPS <= 30:
		return 31
	case cfg.Width <= 1920 && cfg.Height <= 1080 && cfg.FPS <= 30:
		return 40
	case cfg.Width <= 1920 && cfg.Height <= 1080:
		return 42
	default:
		return 52
	}
}

// applyWallModeConfig produces the thumbnail-budgeted capture configuration
// when DeskHub wall mode is active, leaving normal configs untouched otherwise.
func applyWallModeConfig(base capture.Config, wall wallModeState) capture.Config {
	if !wall.active {
		return base
	}
	cfg := base
	if wall.maxFPS > 0 && (cfg.FPS <= 0 || cfg.FPS > wall.maxFPS) {
		cfg.FPS = wall.maxFPS
	}
	if wall.maxKbps > 0 && (cfg.BitrateKbps <= 0 || cfg.BitrateKbps > wall.maxKbps) {
		cfg.BitrateKbps = wall.maxKbps
	}
	if wall.maxWidth > 0 && cfg.Width > wall.maxWidth && cfg.Height > 0 {
		scaledW := wall.maxWidth &^ 1
		scaledH := (cfg.Height * scaledW / cfg.Width) &^ 1
		if scaledH < wallModeMinHeight {
			scaledH = wallModeMinHeight
		}
		cfg.Width = scaledW
		cfg.Height = scaledH
	}
	cfg.H264Level = wallH264Level(cfg)
	return cfg
}

func (s *session) wallActive() bool {
	s.qualityMu.Lock()
	active := s.wall.state.active
	s.qualityMu.Unlock()
	return active
}

func (s *session) effectiveFrameGateLimitLocked() int {
	if s.wall.state.active && s.wall.state.maxFPS > 0 {
		return s.wall.state.maxFPS
	}
	if s.bgStandby.Load() && !s.bgPaused {
		return backgroundEncodeFPS
	}
	return 0
}

func (s *session) syncFrameGateLocked() {
	if s.bgFrameGate == nil {
		return
	}
	s.bgFrameGate.SetLimit(s.effectiveFrameGateLimitLocked())
}

func (s *session) effectiveWallBitrateLocked() int {
	normal := s.wall.normalKbps
	if !s.wall.state.active || s.wall.state.maxKbps <= 0 {
		return normal
	}
	if normal <= 0 {
		return s.wall.state.maxKbps
	}
	return min(normal, s.wall.state.maxKbps)
}

func (s *session) scheduleWallBitrateLocked() (context.Context, *capture.BitrateUpdates, int) {
	if s.wall.bitrateCancel != nil {
		s.wall.bitrateCancel()
		s.wall.bitrateCancel = nil
	}
	updates := s.wall.bitrate
	targetKbps := s.effectiveWallBitrateLocked()
	if updates == nil || targetKbps <= 0 || !updates.Available() {
		return nil, nil, 0
	}
	parent := s.ctx
	if parent == nil {
		parent = context.Background()
	}
	bctx, bcancel := context.WithTimeout(parent, wallModeBitrateLimit)
	s.wall.bitrateCancel = bcancel
	return bctx, updates, targetKbps
}

func (s *session) applyWallBitrateAsync(bctx context.Context, updates *capture.BitrateUpdates, targetKbps int) {
	if updates == nil || targetKbps <= 0 || bctx == nil {
		return
	}
	go func() {
		if err := updates.Set(bctx, targetKbps); err != nil && bctx.Err() == nil && s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[wall-mode] live bitrate cap %d kbps failed: %v", targetKbps, err)
		}
	}()
}

// prepareWallCaptureLocked installs runtime handles and computes the effective
// capture attempt configuration for the current wall-mode state.
func (s *session) prepareWallCaptureLocked(attempt capture.Config, normal capture.Config) capture.Config {
	s.wall.normalKbps = normal.BitrateKbps
	s.wall.bitrate = attempt.BitrateUpdates
	if s.bgFrameGate != nil {
		s.syncFrameGateLocked()
		if s.wall.state.active && s.wall.state.maxKbps > 0 && (attempt.BitrateKbps <= 0 || attempt.BitrateKbps > s.wall.state.maxKbps) {
			attempt.BitrateKbps = s.wall.state.maxKbps
		}
		return attempt
	}
	return applyWallModeConfig(attempt, s.wall.state)
}

func (s *session) finishWallCaptureLocked() bool {
	if s.wall.bitrateCancel != nil {
		s.wall.bitrateCancel()
		s.wall.bitrateCancel = nil
	}
	s.wall.bitrate = nil
	restart := s.wall.restart
	s.wall.restart = false
	return restart
}

func (s *session) handleWallMode(msgType string, data []byte) bool {
	if msgType != "wall-mode" {
		return false
	}
	if len(data) > 512 {
		return true
	}
	var req wallModeRequest
	if json.Unmarshal(data, &req) != nil {
		return true
	}
	next := normalizeWallMode(req)

	s.qualityMu.Lock()
	prev := s.wall.state
	wasPaused := s.bgPaused
	wasStandby := s.bgStandby.Load()

	// Entering wall mode keeps capture alive (never bgPaused or bgStandby).
	if next.active {
		s.bgStandby.Store(false)
		s.bgPaused = false
	}

	if prev == next && (!next.active || (!wasPaused && !wasStandby)) {
		s.qualityMu.Unlock()
		return true
	}

	s.wall.state = next
	hasLiveGate := s.bgFrameGate != nil
	var (
		cancelCapture context.CancelFunc
		wake          chan struct{}
		bctx          context.Context
		updates       *capture.BitrateUpdates
		targetKbps    int
		needKeyframe  bool
	)

	if hasLiveGate {
		s.syncFrameGateLocked()
		bctx, updates, targetKbps = s.scheduleWallBitrateLocked()
		if prev.active && !next.active {
			needKeyframe = true
		}
	} else if !wasPaused {
		// Fixed-rate backends (e.g., FFmpeg on Windows/Linux) apply wall caps
		// cleanly on a fast capture restart without closing the WebRTC session.
		if s.captureCancel != nil && prev != next {
			s.wall.restart = true
			cancelCapture = s.captureCancel
		}
	}

	if next.active && wasPaused {
		wake = s.bgWake
	}
	s.qualityMu.Unlock()

	if s.host != nil && s.host.logger != nil {
		if next.active {
			s.host.logger.Printf("[wall-mode] enabled maxFps=%d maxKbps=%d maxWidth=%d liveGate=%v",
				next.maxFPS, next.maxKbps, next.maxWidth, hasLiveGate)
		} else if prev.active {
			s.host.logger.Printf("[wall-mode] disabled, restoring foreground stream liveGate=%v", hasLiveGate)
		}
	}

	s.applyWallBitrateAsync(bctx, updates, targetKbps)
	if needKeyframe && s.keyFrameReq != nil {
		select {
		case s.keyFrameReq <- struct{}{}:
		default:
		}
	}
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	if cancelCapture != nil {
		cancelCapture()
	}
	return true
}
