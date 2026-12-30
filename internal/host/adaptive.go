package host

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"lanremote/internal/capture"
)

// rtpRewriter keeps the outgoing RTP sequence numbers and timestamps
// continuous when FFmpeg restarts (bitrate changes, live quality switches,
// capture fallback, display changes). Each FFmpeg process picks a random SSRC,
// sequence and timestamp base; forwarding those jumps makes WebRTC receivers
// discard frames as stale or wait on a huge sequence gap, which shows up as a
// frozen picture.
type rtpRewriter struct {
	started      bool
	inSSRC       uint32
	seqOff       uint16
	tsOff        uint32
	lastRawTS    uint32
	lastSeq      uint16
	lastTS       uint32
	lastWall     time.Time
	restarts     int
	anchorFrames int
	anchorOutTS  uint32
	anchorWall   time.Time
}

func ticks90k(d time.Duration) uint32 {
	if d <= 0 {
		return 0
	}
	sec := uint64(d / time.Second)
	rem := uint64(d % time.Second)
	return uint32(sec*90000 + (rem*90)/uint64(time.Millisecond))
}

func (r *rtpRewriter) rewrite(packet []byte, now time.Time) {
	if len(packet) < 12 {
		return
	}
	ssrc := binary.BigEndian.Uint32(packet[8:12])
	seq := binary.BigEndian.Uint16(packet[2:4])
	ts := binary.BigEndian.Uint32(packet[4:8])
	newFrame := !r.started || ssrc != r.inSSRC || ts != r.lastRawTS
	switch {
	case !r.started:
		r.started, r.inSSRC = true, ssrc
	case ssrc != r.inSSRC:
		r.inSSRC = ssrc
		r.restarts++
		r.seqOff = r.lastSeq + 1 - seq
		elapsed := now.Sub(r.lastWall)
		if elapsed < time.Millisecond {
			elapsed = time.Millisecond
		}
		r.tsOff = r.lastTS + ticks90k(elapsed) - ts
		r.anchorFrames = 3
		r.anchorOutTS = ts + r.tsOff
		r.anchorWall = now
	case r.anchorFrames > 0 && newFrame:
		// Hardware encoders such as Windows ddagrab + h264_amf can take ~60-80 ms
		// to initialize and emit the first IDR, while ddagrab stamps subsequent
		// frames with real capture time. If the new stream's timestamps jump ahead
		// of elapsed wall time on the first steady-state frames, re-anchor so
		// WebRTC's TimestampExtrapolator does not hold frames in the jitter buffer
		// for minutes.
		r.anchorFrames--
		sinceAnchor := now.Sub(r.anchorWall)
		if sinceAnchor > 5*time.Second {
			r.anchorFrames = 0
		} else {
			if sinceAnchor < time.Millisecond {
				sinceAnchor = time.Millisecond
			}
			expectedTS := r.anchorOutTS + ticks90k(sinceAnchor)
			projOutTS := ts + r.tsOff
			if int32(projOutTS-expectedTS) > 25*90 {
				targetTS := expectedTS
				if int32(targetTS-r.lastTS) < 90 {
					targetTS = r.lastTS + 90
				}
				r.tsOff = targetTS - ts
			}
		}
	}
	outSeq, outTS := seq+r.seqOff, ts+r.tsOff
	binary.BigEndian.PutUint16(packet[2:4], outSeq)
	binary.BigEndian.PutUint32(packet[4:8], outTS)
	r.lastSeq, r.lastTS, r.lastRawTS = outSeq, outTS, ts
	if newFrame {
		r.lastWall = now
	}
}

// bitrateLevels scale the preset bitrate cap. Level 0 is the full preset;
// levels 5..6 are emergency low-bitrate recovery tiers for severe Wi-Fi collapse.
var bitrateLevels = []float64{1.0, 0.75, 0.55, 0.4, 0.28, 0.18, 0.12}

// adaptSample captures one ~2s observation window across network, host encoder,
// and viewer decoder dimensions.
type adaptSample struct {
	now            time.Time
	loss           float64 // 0..1 packet loss ratio
	winPkts        uint64  // RTP packets sent in this window
	actualKbps     float64 // actual average sent bitrate in this window (kbps)
	capKbps        int     // currently configured bitrate cap (kbps)
	actualFPS      float64 // actual captured/sent FPS in this window
	targetFPS      int     // currently configured target FPS
	rttMs          int     // viewer-reported WebRTC RTT in ms (-1 if unknown)
	repeatedViewer bool    // same telemetry as the preceding sender window
	decMs          int     // viewer-reported average decode time per frame in ms (-1 if unknown)
	viewerFPS      int     // viewer-reported decoded frames per second (0 if unavailable)
	viewerDropped  bool    // viewer framesDropped incremented in this window
	stalled        bool    // viewer freezeCount incremented in this window
	allowPerf      bool    // true in auto mode: allow automatic FPS/resolution downscaling
	maxPerf        int     // maximum perfLevel available for the current preset (0..2)
}

// bitrateController monitors network loss/RTT alongside host capture FPS and
// viewer decode latency. It suppresses false encoder restarts on quiet/static
// desktops, lowers bitrate cap on real network congestion, lowers FPS or
// resolution (perfLevel) only in auto mode when host encoding or viewer
// decoding cannot keep up, and recovers smoothly after sustained stability.
type bitrateController struct {
	level          int
	perfLevel      int
	warmupEnd      time.Time
	lastChange     time.Time
	cleanSince     time.Time
	perfCleanSince time.Time
	badWindows     int
	perfBadWindows int
}

func newBitrateController(startLevel int, now time.Time) *bitrateController {
	return &bitrateController{
		level:          startLevel,
		warmupEnd:      now.Add(5 * time.Second),
		lastChange:     now,
		cleanSince:     now,
		perfCleanSince: now,
	}
}

// resetOnResume clears transient pre-pause counters while preserving the
// adapted bitrate/perf tier so switching tabs back does not slam a congested
// Wi-Fi link with a full-bitrate burst.
func (c *bitrateController) resetOnResume(now time.Time) {
	if c == nil {
		return
	}
	c.warmupEnd = now.Add(5 * time.Second)
	c.lastChange = now
	c.cleanSince = now
	c.perfCleanSince = now
	c.badWindows = 0
	c.perfBadWindows = 0
}

// observe evaluates a legacy network-only sample assuming active video traffic.
func (c *bitrateController) observe(now time.Time, loss float64, stalled bool) (int, string, bool) {
	level, _, reason, changed := c.observeSample(adaptSample{
		now:        now,
		loss:       loss,
		winPkts:    500,
		actualKbps: 6000,
		capKbps:    10000,
		rttMs:      5,
		decMs:      4,
		stalled:    stalled,
		allowPerf:  false,
	})
	return level, reason, changed
}

// observeSample evaluates one ~2s window across network, host compute, and
// viewer decode signals.
func (c *bitrateController) observeSample(s adaptSample) (bitrateLevel, perfLevel int, reason string, changed bool) {
	if s.now.Before(c.warmupEnd) {
		return c.level, c.perfLevel, "", false
	}

	// Anti-false-restart guard: on idle/static desktops (e.g. ~75 kbps, ~110
	// packets in 2s), losing a single packet can produce a burst of NACKs and
	// make loss look like 10%+. Restarting FFmpeg there only adds a visible
	// hiccup without relieving any bandwidth pressure.
	minTrafficKbps := max(800.0, float64(s.capKbps)*0.25)
	lowTraffic := s.winPkts < 180 || (s.actualKbps > 0 && s.actualKbps < minTrafficKbps)

	var lossBad, latencyBad, netSevere, netCollapse bool
	if lowTraffic {
		lossBad = s.loss >= 0.25 && s.winPkts >= 80
		latencyBad = s.rttMs >= 100 && s.winPkts >= 60
		netSevere = s.loss >= 0.35 && s.winPkts >= 120
	} else {
		lossBad = s.loss >= 0.04 || (s.stalled && s.loss >= 0.02)
		latencyBad = s.rttMs >= 65
		netSevere = s.loss >= 0.12 && s.winPkts >= 220
	}
	netCollapse = (s.rttMs >= 500 && s.loss >= 0.10 && s.winPkts >= 80) ||
		(s.rttMs >= 1000 && s.loss >= 0.05 && s.winPkts >= 60) ||
		(s.loss >= 0.25 && s.winPkts >= 80 && s.viewerFPS == 0)

	if !lossBad && !latencyBad {
		c.badWindows = 0
		if (s.loss >= 0.015 && s.winPkts >= 80) || s.rttMs >= 40 {
			c.cleanSince = s.now
		}
	} else {
		// Receiver telemetry arrives more slowly than the sender's 2s loop.
		// Re-reading one RTT spike must not cause a multi-second FFmpeg
		// restart. Keep the streak, but count fresh RTCP loss independently.
		if lossBad || !s.repeatedViewer {
			c.badWindows++
		}
		c.cleanSince = s.now
	}

	// Compute / decode dimension (auto mode or manual high-res FPS guard).
	var hostOverload, viewerOverload, decoderBehind bool
	if s.allowPerf && s.maxPerf > 0 {
		// Damage-driven desktops send only a few frames per second when idle.
		// Use FPS as a load signal only while the screen generates active traffic.
		activeCapture := !lowTraffic && s.targetFPS >= 30 && s.actualFPS > 0
		hostOverload = activeCapture && s.actualFPS < float64(s.targetFPS)*0.62
		// Decode time is an average of completed frames, so it can understate
		// pressure. Compare receiver throughput with actual transmitted FPS,
		// and require both decoder load and a healthy transport.
		decoderBehind = activeCapture && s.viewerFPS > 0 &&
			float64(s.viewerFPS) < s.actualFPS*0.75 && s.decMs >= (700+s.targetFPS-1)/s.targetFPS &&
			s.loss < 0.01 && s.rttMs >= 0 && s.rttMs < 65
		viewerOverload = (s.targetFPS >= 90 && s.decMs >= 10) ||
			(s.targetFPS >= 45 && s.decMs >= 18) ||
			(s.targetFPS > 0 && s.targetFPS < 45 && s.decMs >= 38) ||
			(s.viewerDropped && s.loss < 0.01) || decoderBehind
		if hostOverload || (viewerOverload && !s.repeatedViewer) {
			c.perfBadWindows++
			c.perfCleanSince = s.now
		} else if !viewerOverload {
			if s.targetFPS >= 45 && s.decMs >= 15 {
				// Borderline 60fps decode (15-17ms) should decay slowly rather
				// than resetting a real 4K decode overload streak back to zero.
				if c.perfBadWindows > 0 {
					c.perfBadWindows--
				}
			} else {
				c.perfBadWindows = 0
			}
			if lowTraffic || (activeCapture && s.actualFPS < float64(s.targetFPS)*0.85) ||
				s.decMs >= 15 || s.viewerDropped {
				c.perfCleanSince = s.now
			}
		}
	} else {
		c.perfBadWindows = 0
	}

	lastBitrate := len(bitrateLevels) - 1
	switch {
	case c.level < lastBitrate && netCollapse:
		// Under catastrophic Wi-Fi bufferbloat (e.g. RTT >= 500ms with >= 10%
		// loss), step down two bitrate tiers at once so the next PLI recovery
		// IDR shrinks immediately instead of stalling 10+ seconds waiting on
		// single-step reductions. Once already in the emergency bitrate range,
		// also step down perfLevel in auto mode to shrink keyframe macroblocks.
		c.level = min(c.level+2, lastBitrate)
		if s.allowPerf && c.perfLevel < s.maxPerf && c.level >= 4 {
			c.perfLevel++
			c.perfBadWindows = 0
			c.perfCleanSince = s.now
		}
		c.badWindows = 0
		c.lastChange, c.cleanSince, c.warmupEnd = s.now, s.now, s.now.Add(4*time.Second)
		return c.level, c.perfLevel, fmt.Sprintf("严重拥塞快速降码率 丢包 %.1f%% RTT=%dms", s.loss*100, max(s.rttMs, 0)), true

	case c.level == lastBitrate && s.allowPerf && c.perfLevel < s.maxPerf && (netCollapse || (netSevere && c.badWindows >= 2)):
		// Bitrate is already at the emergency floor; step down FPS/resolution
		// so recovery IDR keyframes are small enough to cross a stalled link.
		c.perfLevel++
		c.badWindows = 0
		c.perfBadWindows = 0
		c.lastChange, c.cleanSince, c.perfCleanSince, c.warmupEnd = s.now, s.now, s.now, s.now.Add(6*time.Second)
		return c.level, c.perfLevel, fmt.Sprintf("严重拥塞降画质保连通 丢包 %.1f%% RTT=%dms", s.loss*100, max(s.rttMs, 0)), true

	case c.level < lastBitrate && (netSevere || c.badWindows >= 2):
		c.level++
		// On high-refresh (>60 fps) streams, sustained packet loss or high RTT
		// that already reduced bitrate should also step frame rate down
		// gracefully (120 -> 60 -> 30 fps) instead of keeping 120 fps overhead.
		if s.allowPerf && c.perfLevel < s.maxPerf && ((s.targetFPS > 60 && c.level >= 2) || (c.perfLevel >= 1 && c.level >= 4)) {
			c.perfLevel++
			c.perfBadWindows = 0
			c.perfCleanSince = s.now
		}
		c.badWindows = 0
		c.lastChange, c.cleanSince, c.warmupEnd = s.now, s.now, s.now.Add(6*time.Second)
		if s.rttMs >= 65 && s.loss < 0.04 {
			return c.level, c.perfLevel, fmt.Sprintf("局域网延迟过高 RTT=%dms", s.rttMs), true
		}
		return c.level, c.perfLevel, fmt.Sprintf("丢包 %.1f%% RTT=%dms 卡顿=%v", s.loss*100, max(s.rttMs, 0), s.stalled), true

	case s.allowPerf && c.perfLevel < s.maxPerf && c.perfBadWindows >= 3:
		c.perfLevel++
		c.perfBadWindows = 0
		c.lastChange, c.perfCleanSince, c.warmupEnd = s.now, s.now, s.now.Add(8*time.Second)
		if hostOverload {
			return c.level, c.perfLevel, fmt.Sprintf("被控端编码帧率不足 %.0f/%d fps", s.actualFPS, s.targetFPS), true
		}
		if decoderBehind {
			return c.level, c.perfLevel, fmt.Sprintf("主控端解码帧率不足 %d/%.0f fps", s.viewerFPS, s.actualFPS), true
		}
		if s.decMs >= 18 {
			return c.level, c.perfLevel, fmt.Sprintf("主控端解码耗时较高 %dms", s.decMs), true
		}
		return c.level, c.perfLevel, "主控端持续掉帧，自动降低画质档位", true

	case c.level > 0 && s.now.Sub(c.cleanSince) >= 45*time.Second && s.now.Sub(c.lastChange) >= 45*time.Second:
		c.level--
		c.lastChange, c.cleanSince, c.warmupEnd = s.now, s.now, s.now.Add(6*time.Second)
		return c.level, c.perfLevel, "网络稳定 45 秒", true

	case s.allowPerf && c.perfLevel > 0 && c.level == 0 &&
		s.now.Sub(c.perfCleanSince) >= 90*time.Second && s.now.Sub(c.lastChange) >= 90*time.Second:
		c.perfLevel--
		c.lastChange, c.perfCleanSince, c.warmupEnd = s.now, s.now, s.now.Add(8*time.Second)
		return c.level, c.perfLevel, "编解码性能持续稳定 90 秒", true
	}
	return c.level, c.perfLevel, "", false
}

func scaledBitrate(base, level int) int {
	if level < 0 {
		level = 0
	}
	if level >= len(bitrateLevels) {
		level = len(bitrateLevels) - 1
	}
	floor := 1500
	if level >= 5 {
		floor = 600
	}
	return max(int(float64(base)*bitrateLevels[level]), min(base, floor))
}

func maxPerfLevel(base capture.Config) int {
	if base.FPS > 60 {
		if base.Width > 1280 || base.Height > 720 {
			return 3
		}
		return 2
	}
	if base.FPS > 30 {
		if base.Width > 1280 || base.Height > 720 {
			return 2
		}
		return 1
	}
	if base.Width > 1280 || base.Height > 720 {
		return 1
	}
	return 0
}

// applyAdaptiveConfig produces the effective capture configuration for a base
// preset combined with the active network bitrateLevel and compute perfLevel.
func applyAdaptiveConfig(base capture.Config, bitrateLevel, perfLevel int) capture.Config {
	cfg := base
	if perfLevel < 0 {
		perfLevel = 0
	}
	if maxP := maxPerfLevel(base); perfLevel > maxP {
		perfLevel = maxP
	}
	if base.FPS > 60 {
		if perfLevel >= 1 {
			cfg.FPS = 60
		}
		if perfLevel >= 2 {
			cfg.FPS = 30
		}
		if perfLevel >= 3 {
			if cfg.Width > 1920 || cfg.Height > 1080 {
				cfg.Width, cfg.Height = 1920, 1080
			} else if cfg.Width > 1280 || cfg.Height > 720 {
				cfg.Width, cfg.Height = 1280, 720
			}
		}
	} else {
		if perfLevel >= 1 {
			if cfg.FPS > 30 {
				cfg.FPS = 30
			} else if cfg.Width > 1920 || cfg.Height > 1080 {
				cfg.Width, cfg.Height = 1920, 1080
			} else if cfg.Width > 1280 || cfg.Height > 720 {
				cfg.Width, cfg.Height = 1280, 720
			}
		}
		if perfLevel >= 2 {
			if cfg.Width > 1920 || cfg.Height > 1080 {
				cfg.Width, cfg.Height = 1920, 1080
			} else if cfg.Width > 1280 || cfg.Height > 720 {
				cfg.Width, cfg.Height = 1280, 720
			}
		}
	}
	cfg.BitrateKbps = scaledBitrate(base.BitrateKbps, bitrateLevel)
	if perfLevel >= 2 && cfg.Width <= 1920 && cfg.Height <= 1080 && cfg.FPS <= 30 {
		cfg.BitrateKbps = min(cfg.BitrateKbps, 6000)
	}
	switch {
	case cfg.Width <= 1280 && cfg.Height <= 720 && cfg.FPS <= 30:
		cfg.H264Level = 31
	case cfg.Width <= 1920 && cfg.Height <= 1080 && cfg.FPS <= 30:
		cfg.H264Level = 40
	case cfg.Width <= 1920 && cfg.Height <= 1080 && cfg.FPS <= 60:
		cfg.H264Level = 42
	default:
		cfg.H264Level = 52
	}
	return cfg
}

func isAutoPreset(preset string) bool {
	return preset == "auto" || preset == "auto-wifi"
}

func isBitrateOnlyChange(current, next capture.Config) bool {
	if current.BitrateKbps == next.BitrateKbps {
		return false
	}
	current.BitrateKbps = next.BitrateKbps
	return current == next
}

func isFrameRateOnlyChange(current, next capture.Config) bool {
	if current.FPS == next.FPS {
		return false
	}
	current.FPS = next.FPS
	// The native encoder negotiates the profile at session startup and handles
	// the lower frame rate without switching the H.264 level.
	current.H264Level = next.H264Level
	return current == next
}

// Keep draining RTP while the encoder acknowledges the bitrate change. Its
// native queue may itself be waiting for the capture reader to drain a frame.
func updateCaptureBitrate(ctx context.Context, set func(context.Context, int) error, kbps int, onFailure func(error)) <-chan struct{} {
	applied := make(chan struct{})
	go func() {
		updateCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := set(updateCtx, kbps); err != nil {
			if ctx.Err() == nil {
				onFailure(err)
			}
			return
		}
		close(applied)
	}()
	return applied
}
