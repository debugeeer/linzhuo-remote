package host

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"lanremote/internal/capture"
)

func rtpPacket(ssrc uint32, seq uint16, ts uint32) []byte {
	p := make([]byte, 14)
	p[0], p[1] = 0x80, 96
	binary.BigEndian.PutUint16(p[2:4], seq)
	binary.BigEndian.PutUint32(p[4:8], ts)
	binary.BigEndian.PutUint32(p[8:12], ssrc)
	return p
}

func TestRTPRewriterKeepsSequenceAcrossEncoderRestart(t *testing.T) {
	var r rtpRewriter
	now := time.Now()
	var lastSeq uint16
	var lastTS uint32
	for i := range 5 {
		p := rtpPacket(111, 65533+uint16(i), 1000+uint32(i)*1500)
		r.rewrite(p, now.Add(time.Duration(i)*16*time.Millisecond))
		lastSeq, lastTS = binary.BigEndian.Uint16(p[2:4]), binary.BigEndian.Uint32(p[4:8])
	}
	// New FFmpeg process: random SSRC, sequence and timestamp.
	restart := now.Add(500 * time.Millisecond)
	p := rtpPacket(222, 12345, 777777777)
	r.rewrite(p, restart)
	seq, ts := binary.BigEndian.Uint16(p[2:4]), binary.BigEndian.Uint32(p[4:8])
	if seq != lastSeq+1 {
		t.Fatalf("sequence jumped from %d to %d", lastSeq, seq)
	}
	if delta := ts - lastTS; delta < 90*400 || delta > 90*600 {
		t.Fatalf("timestamp advanced by %d ticks, want ~%d", delta, 90*436)
	}
	next := rtpPacket(222, 12346, 777777777+1500)
	r.rewrite(next, restart.Add(16*time.Millisecond))
	if binary.BigEndian.Uint16(next[2:4]) != seq+1 || binary.BigEndian.Uint32(next[4:8]) != ts+1500 {
		t.Fatal("rewriter did not keep the new stream contiguous")
	}
	if r.restarts != 1 {
		t.Fatalf("restarts = %d", r.restarts)
	}
}

func TestRTPRewriterCancelsEncoderStartupTimestampSkew(t *testing.T) {
	var r rtpRewriter
	now := time.Now()
	for i := range 5 {
		p := rtpPacket(111, uint16(100+i), 10_000+uint32(i)*1500)
		r.rewrite(p, now.Add(time.Duration(i)*16667*time.Microsecond))
	}

	// Simulate an FFmpeg restart where ddagrab grabs frame 0 at startup, AMF
	// takes ~70 ms to initialize and emit frame 0 (2 packets), and frame 1
	// arrives 16.7 ms later with a raw RTP timestamp +86.7 ms ahead of frame 0.
	restart := now.Add(350 * time.Millisecond)
	f0a := rtpPacket(222, 500, 900_000)
	f0b := rtpPacket(222, 501, 900_000)
	r.rewrite(f0a, restart)
	r.rewrite(f0b, restart.Add(time.Millisecond))
	ts0a := binary.BigEndian.Uint32(f0a[4:8])
	ts0b := binary.BigEndian.Uint32(f0b[4:8])
	if ts0a != ts0b {
		t.Fatalf("multi-packet restart frame split timestamps: %d vs %d", ts0a, ts0b)
	}

	// Frame 1 arrives 16.7 ms after frame 0 in wall time, but raw TS jumped by 86.7 ms (7800 ticks).
	f1a := rtpPacket(222, 502, 900_000+7800)
	f1b := rtpPacket(222, 503, 900_000+7800)
	r.rewrite(f1a, restart.Add(16667*time.Microsecond))
	r.rewrite(f1b, restart.Add(17667*time.Microsecond))
	ts1a := binary.BigEndian.Uint32(f1a[4:8])
	ts1b := binary.BigEndian.Uint32(f1b[4:8])
	if ts1a != ts1b {
		t.Fatalf("multi-packet calibrated frame split timestamps: %d vs %d", ts1a, ts1b)
	}
	// Frame 1 must track actual elapsed wall time (~1500 ticks), not +7800 ticks (+70 ms future skew).
	if delta := int32(ts1a - ts0a); delta < 1300 || delta > 1700 {
		t.Fatalf("re-anchored frame 1 delta = %d ticks (%.1f ms), want ~1500 ticks", delta, float64(delta)/90)
	}

	// Frame 2 arrives 16.7 ms after frame 1 with normal +1500 tick spacing and must stay aligned.
	f2 := rtpPacket(222, 504, 900_000+7800+1500)
	r.rewrite(f2, restart.Add(33334*time.Microsecond))
	ts2 := binary.BigEndian.Uint32(f2[4:8])
	if delta := int32(ts2 - ts1a); delta != 1500 {
		t.Fatalf("steady frame 2 delta = %d ticks, want 1500", delta)
	}

	// A second rapid restart must also stay strictly monotonic without stacking skew.
	restart2 := restart.Add(200 * time.Millisecond)
	g0 := rtpPacket(333, 900, 100)
	r.rewrite(g0, restart2)
	g0ts := binary.BigEndian.Uint32(g0[4:8])
	g1 := rtpPacket(333, 901, 100+7500)
	r.rewrite(g1, restart2.Add(16667*time.Microsecond))
	g1ts := binary.BigEndian.Uint32(g1[4:8])
	if delta := int32(g1ts - g0ts); delta < 1300 || delta > 1700 {
		t.Fatalf("second restart frame 1 delta = %d ticks, want ~1500", delta)
	}
}

func TestBitrateControllerStepsDownOnLossAndRecovers(t *testing.T) {
	start := time.Now()
	c := newBitrateController(0, start)
	at := func(s float64) time.Time { return start.Add(time.Duration(s * float64(time.Second))) }
	if _, _, changed := c.observe(at(2), 0.2, false); changed {
		t.Fatal("changed during warmup")
	}
	if _, _, changed := c.observe(at(6), 0.0, true); changed {
		t.Fatal("zero-loss viewer freeze must not trigger an encoder restart")
	}
	if _, _, changed := c.observe(at(8), 0.0, true); changed {
		t.Fatal("repeated zero-loss viewer freezes must not trigger an encoder restart")
	}
	if _, _, changed := c.observe(at(10), 0.04, false); changed {
		t.Fatal("a single moderate-loss window should not step down")
	}
	if level, _, changed := c.observe(at(12), 0.05, false); !changed || level != 1 {
		t.Fatalf("expected step down to level 1, got %d changed=%v", level, changed)
	}
	if level, _, changed := c.observe(at(20), 0.15, false); !changed || level != 2 {
		t.Fatalf("heavy loss should step down immediately, got %d", level)
	}
	for s := 22.0; s < 64; s += 2 {
		if _, _, changed := c.observe(at(s), 0.0, false); changed {
			t.Fatalf("stepped up too early at %.0fs", s)
		}
	}
	if level, _, changed := c.observe(at(66), 0.0, false); !changed || level != 1 {
		t.Fatalf("expected recovery to level 1 after 45 s clean, got %d changed=%v", level, changed)
	}
	if got := scaledBitrate(10000, 1); got != 7500 {
		t.Fatalf("scaledBitrate = %d", got)
	}
	if got := scaledBitrate(2500, 4); got != 1500 {
		t.Fatalf("scaledBitrate floor = %d", got)
	}
}

func TestBitrateControllerSuppressesStaticDesktopFalseRestart(t *testing.T) {
	start := time.Now()
	c := newBitrateController(0, start)
	at := func(s float64) time.Time { return start.Add(time.Duration(s * float64(time.Second))) }
	// Reproduce real idle-desktop Wi-Fi telemetry: 75 kbps, 114 packets, 12.2% NACK ratio.
	for _, sec := range []float64{6, 8, 10, 12} {
		lvl, perf, reason, changed := c.observeSample(adaptSample{
			now:        at(sec),
			loss:       0.122,
			winPkts:    114,
			actualKbps: 75,
			capKbps:    10000,
			actualFPS:  60,
			targetFPS:  60,
			rttMs:      6,
			decMs:      4,
			allowPerf:  true,
			maxPerf:    2,
		})
		if changed {
			t.Fatalf("idle static desktop triggered false restart at %.0fs: level=%d perf=%d reason=%q", sec, lvl, perf, reason)
		}
	}
}

func TestBitrateControllerRespondsToHighRTT(t *testing.T) {
	start := time.Now()
	c := newBitrateController(0, start)
	at := func(s float64) time.Time { return start.Add(time.Duration(s * float64(time.Second))) }

	sample := adaptSample{
		winPkts:    600,
		actualKbps: 5200,
		capKbps:    10000,
		actualFPS:  60,
		targetFPS:  60,
		rttMs:      78,
		decMs:      5,
		allowPerf:  true,
		maxPerf:    2,
	}
	sample.now = at(6)
	if _, _, _, changed := c.observeSample(sample); changed {
		t.Fatal("single high-RTT window should not step down immediately")
	}
	sample.now = at(8)
	lvl, perf, _, changed := c.observeSample(sample)
	if !changed || lvl != 1 || perf != 0 {
		t.Fatalf("expected bitrate step-down on sustained high RTT, got level=%d perf=%d changed=%v", lvl, perf, changed)
	}
}

func TestBitrateControllerUsesActiveTrafficForCaptureFPS(t *testing.T) {
	for _, tc := range []struct {
		name      string
		targetFPS int
		actualFPS float64
		kbps      float64
		packets   uint64
		wantPerf  int
	}{
		{"static damage-driven desktop", 60, 4, 75, 114, 0},
		{"busy 1080p30 software encoder", 30, 14, 3200, 650, 1},
		{"healthy 1080p30 software encoder", 30, 29, 3200, 650, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			c := newBitrateController(0, start)
			for _, elapsed := range []time.Duration{6, 8, 10} {
				c.observeSample(adaptSample{
					now: start.Add(elapsed * time.Second), winPkts: tc.packets,
					actualKbps: tc.kbps, capKbps: 5000, actualFPS: tc.actualFPS,
					targetFPS: tc.targetFPS, rttMs: 4, decMs: 4, allowPerf: true, maxPerf: 1,
				})
			}
			if c.perfLevel != tc.wantPerf || c.level != 0 {
				t.Fatalf("perf=%d, bitrate=%d; want perf=%d and unchanged bitrate", c.perfLevel, c.level, tc.wantPerf)
			}
		})
	}
}

func TestBitrateControllerScalesPerfOnHostAndViewerOverload(t *testing.T) {
	start := time.Now()
	c := newBitrateController(0, start)
	at := func(s float64) time.Time { return start.Add(time.Duration(s * float64(time.Second))) }

	// Host encoder can only sustain 25 fps out of 60 fps -> perfLevel steps 0 -> 1 after 3 windows.
	for _, sec := range []float64{6, 8} {
		if _, _, _, changed := c.observeSample(adaptSample{
			now: at(sec), winPkts: 260, actualKbps: 3500, capKbps: 10000,
			actualFPS: 25, targetFPS: 60, rttMs: 5, decMs: 5, allowPerf: true, maxPerf: 2,
		}); changed {
			t.Fatalf("host overload stepped down too early at %.0fs", sec)
		}
	}
	lvl, perf, _, changed := c.observeSample(adaptSample{
		now: at(10), winPkts: 260, actualKbps: 3500, capKbps: 10000,
		actualFPS: 25, targetFPS: 60, rttMs: 5, decMs: 5, allowPerf: true, maxPerf: 2,
	})
	if !changed || lvl != 0 || perf != 1 {
		t.Fatalf("expected perfLevel 1 on sustained host FPS drop, got level=%d perf=%d changed=%v", lvl, perf, changed)
	}

	// Now running at 30 fps, viewer decoder takes 42 ms/frame -> perfLevel steps 1 -> 2 after 3 windows.
	for _, sec := range []float64{20, 22} {
		if _, _, _, changed := c.observeSample(adaptSample{
			now: at(sec), winPkts: 260, actualKbps: 3500, capKbps: 10000,
			actualFPS: 30, targetFPS: 30, rttMs: 5, decMs: 42, allowPerf: true, maxPerf: 2,
		}); changed {
			t.Fatalf("viewer decode overload stepped down too early at %.0fs", sec)
		}
	}
	lvl, perf, _, changed = c.observeSample(adaptSample{
		now: at(24), winPkts: 260, actualKbps: 3500, capKbps: 10000,
		actualFPS: 30, targetFPS: 30, rttMs: 5, decMs: 42, allowPerf: true, maxPerf: 2,
	})
	if !changed || lvl != 0 || perf != 2 {
		t.Fatalf("expected perfLevel 2 on sustained viewer decode overload, got level=%d perf=%d changed=%v", lvl, perf, changed)
	}

	// Manual mode must never change perfLevel.
	manual := newBitrateController(0, start)
	for _, sec := range []float64{6, 8, 10, 12} {
		if _, _, _, changed := manual.observeSample(adaptSample{
			now: at(sec), winPkts: 260, actualKbps: 3500, capKbps: 10000,
			actualFPS: 22, targetFPS: 60, rttMs: 5, decMs: 32, allowPerf: false, maxPerf: 2,
		}); changed {
			t.Fatalf("manual preset altered perfLevel at %.0fs", sec)
		}
	}

	// Sustained 90 s clean performance recovers perfLevel 2 -> 1.
	for sec := 34.0; sec < 114; sec += 2 {
		if _, _, _, changed := c.observeSample(adaptSample{
			now: at(sec), winPkts: 300, actualKbps: 3000, capKbps: 6000,
			actualFPS: 30, targetFPS: 30, rttMs: 4, decMs: 5, allowPerf: true, maxPerf: 2,
		}); changed {
			t.Fatalf("perfLevel recovered too early at %.0fs", sec)
		}
	}
	_, perf, _, changed = c.observeSample(adaptSample{
		now: at(116), winPkts: 300, actualKbps: 3000, capKbps: 6000,
		actualFPS: 30, targetFPS: 30, rttMs: 4, decMs: 5, allowPerf: true, maxPerf: 2,
	})
	if !changed || perf != 1 {
		t.Fatalf("expected perfLevel recovery to 1 after 90s clean, got perf=%d changed=%v", perf, changed)
	}
}

func TestApplyAdaptiveConfig(t *testing.T) {
	base2K := capture.Config{Width: 2560, Height: 1440, FPS: 60, BitrateKbps: 14000, H264Level: 52}
	p1 := applyAdaptiveConfig(base2K, 0, 1)
	if p1.Width != 2560 || p1.Height != 1440 || p1.FPS != 30 || p1.BitrateKbps != 14000 || p1.H264Level != 52 {
		t.Fatalf("2K perfLevel 1 = %+v", p1)
	}
	p2 := applyAdaptiveConfig(base2K, 0, 2)
	if p2.Width != 1920 || p2.Height != 1080 || p2.FPS != 30 || p2.BitrateKbps != 6000 || p2.H264Level != 40 {
		t.Fatalf("2K perfLevel 2 = %+v", p2)
	}
	base25K := capture.Config{Width: 2560, Height: 1600, FPS: 60, BitrateKbps: 10000, H264Level: 52}
	if r1 := applyAdaptiveConfig(base25K, 0, 1); r1.Width != 2560 || r1.Height != 1600 || r1.FPS != 30 || r1.BitrateKbps != 10000 || r1.H264Level != 52 {
		t.Fatalf("2.5K perfLevel 1 = %+v", r1)
	}
	if r2 := applyAdaptiveConfig(base25K, 0, 2); r2.Width != 1920 || r2.Height != 1080 || r2.FPS != 30 || r2.BitrateKbps != 6000 || r2.H264Level != 40 {
		t.Fatalf("2.5K perfLevel 2 = %+v", r2)
	}
	base1080 := capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 10000, H264Level: 42}
	q2 := applyAdaptiveConfig(base1080, 1, 2)
	if q2.Width != 1280 || q2.Height != 720 || q2.FPS != 30 || q2.BitrateKbps != 6000 || q2.H264Level != 31 {
		t.Fatalf("1080p60 (bitrate=1, perf=2) = %+v", q2)
	}
}

func TestIsBitrateOnlyChange(t *testing.T) {
	base := capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 8000, H264Level: 42}
	if !isBitrateOnlyChange(base, applyAdaptiveConfig(base, 1, 0)) {
		t.Fatal("a bitrate-only adjustment should run in place")
	}
	for _, next := range []capture.Config{base, applyAdaptiveConfig(base, 1, 1), applyAdaptiveConfig(base, 1, 2)} {
		if isBitrateOnlyChange(base, next) {
			t.Fatalf("unexpected in-place bitrate change: %+v", next)
		}
	}
}

func TestIsFrameRateOnlyChange(t *testing.T) {
	base := capture.Config{Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 8000, H264Level: 42}
	lower := applyAdaptiveConfig(base, 0, 1)
	if !isFrameRateOnlyChange(base, lower) || !isFrameRateOnlyChange(lower, base) {
		t.Fatal("an FPS-only change should be supported in either direction")
	}
	for _, next := range []capture.Config{base, applyAdaptiveConfig(base, 1, 1), applyAdaptiveConfig(base, 0, 2)} {
		if isFrameRateOnlyChange(base, next) {
			t.Fatalf("unexpected in-place frame rate change: %+v", next)
		}
	}
}

func TestBitrateControllerUsesDecodeThroughputOnHealthyLinks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		viewerFPS int
		kbps      float64
		decMs     int
		loss      float64
		wantPerf  int
	}{
		{"decoder cannot sustain capture rate", 39, 6500, 14, 0, 1},
		{"decoder keeps up", 58, 6500, 14, 0, 0},
		{"low traffic static scene", 39, 150, 14, 0, 0},
		{"loss may explain low throughput", 39, 6500, 14, 0.02, 0},
		{"decoder has time to spare", 39, 6500, 3, 0, 0},
		{"viewer did not report throughput", 0, 6500, 14, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			c := newBitrateController(0, start)
			for _, elapsed := range []time.Duration{6, 8, 10} {
				c.observeSample(adaptSample{
					now: start.Add(elapsed * time.Second), winPkts: 600, capKbps: 8000,
					actualKbps: tc.kbps, targetFPS: 60, actualFPS: 58, rttMs: 10,
					decMs: tc.decMs, loss: tc.loss, viewerFPS: tc.viewerFPS, allowPerf: true, maxPerf: 2,
				})
			}
			if c.perfLevel != tc.wantPerf || c.level != 0 {
				t.Fatalf("perf=%d, bitrate=%d; want perf=%d and unchanged bitrate", c.perfLevel, c.level, tc.wantPerf)
			}
		})
	}
}

func TestUpdateCaptureBitrateWaitsForAcknowledgment(t *testing.T) {
	requested := make(chan int, 1)
	releaseEncoder := make(chan struct{})
	failure := make(chan error, 1)
	applied := updateCaptureBitrate(t.Context(), func(ctx context.Context, kbps int) error {
		requested <- kbps
		select {
		case <-releaseEncoder:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, 4400, func(err error) { failure <- err })

	select {
	case got := <-requested:
		if got != 4400 {
			t.Fatalf("encoder requested %d kbps, want 4400", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("encoder did not receive bitrate change")
	}
	select {
	case <-applied:
		t.Fatal("reported a bitrate change before the encoder acknowledged it")
	default:
	}
	close(releaseEncoder)
	select {
	case <-applied:
	case err := <-failure:
		t.Fatalf("valid bitrate change fell back to restart: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("encoder acknowledgment did not reach the session")
	}
}

func TestUpdateCaptureBitrateFallsBackAfterEncoderRejection(t *testing.T) {
	encoderErr := errors.New("encoder rejected new rate")
	failure := make(chan error, 1)
	applied := updateCaptureBitrate(t.Context(), func(context.Context, int) error { return encoderErr }, 4400,
		func(err error) { failure <- err })
	select {
	case got := <-failure:
		if !errors.Is(got, encoderErr) {
			t.Fatalf("fallback reported %v, want %v", got, encoderErr)
		}
	case <-applied:
		t.Fatal("rejected bitrate change was reported as applied")
	case <-time.After(2 * time.Second):
		t.Fatal("rejected bitrate change did not trigger the fallback")
	}
}

func TestBitrateControllerFastReliefOnWiFiCollapse(t *testing.T) {
	start := time.Now()
	c := newBitrateController(0, start)
	lvl, perf, reason, changed := c.observeSample(adaptSample{
		now:        start.Add(6 * time.Second),
		loss:       0.18,
		winPkts:    180,
		actualKbps: 1800,
		capKbps:    6000,
		rttMs:      1900,
		decMs:      -1,
		allowPerf:  true,
		maxPerf:    2,
	})
	if !changed || lvl != 2 || perf != 0 {
		t.Fatalf("expected 2-tier fast drop (lvl=2, perf=0) on Wi-Fi collapse, got lvl=%d perf=%d changed=%v reason=%q", lvl, perf, changed, reason)
	}
	// Sustained collapse drops to level 4 and steps perfLevel 0 -> 1.
	lvl, perf, _, changed = c.observeSample(adaptSample{
		now:        start.Add(11 * time.Second),
		loss:       0.12,
		winPkts:    120,
		actualKbps: 1200,
		capKbps:    3300,
		rttMs:      1500,
		decMs:      -1,
		allowPerf:  true,
		maxPerf:    2,
	})
	if !changed || lvl != 4 || perf != 1 {
		t.Fatalf("expected lvl=4 perf=1 on sustained collapse, got lvl=%d perf=%d changed=%v", lvl, perf, changed)
	}
	// Continued collapse (even with rttMs=-1 and viewerFPS=0, 30%+ loss) drops to emergency floor + 720p (perf=2).
	lvl, perf, _, changed = c.observeSample(adaptSample{
		now:        start.Add(16 * time.Second),
		loss:       0.32,
		winPkts:    120,
		actualKbps: 900,
		capKbps:    1680,
		rttMs:      -1,
		decMs:      -1,
		viewerFPS:  0,
		allowPerf:  true,
		maxPerf:    2,
	})
	if !changed || lvl != len(bitrateLevels)-1 || perf != 2 {
		t.Fatalf("expected emergency floor lvl=%d perf=2 on persistent collapse, got lvl=%d perf=%d changed=%v", len(bitrateLevels)-1, lvl, perf, changed)
	}
	if got := scaledBitrate(6000, lvl); got != 720 {
		t.Fatalf("emergency scaledBitrate(6000, %d) = %d, want 720", lvl, got)
	}
	if got := scaledBitrate(2500, lvl); got != 600 {
		t.Fatalf("emergency scaledBitrate floor(2500, %d) = %d, want 600", lvl, got)
	}
	// Resuming from background pause must preserve adapted level/perfLevel.
	resumeAt := start.Add(40 * time.Second)
	c.resetOnResume(resumeAt)
	if c.level != len(bitrateLevels)-1 || c.perfLevel != 2 {
		t.Fatalf("resetOnResume lost adapted tier: level=%d perf=%d", c.level, c.perfLevel)
	}
	if _, _, _, changed := c.observeSample(adaptSample{
		now: resumeAt.Add(2 * time.Second), loss: 0.5, winPkts: 200, actualKbps: 500, capKbps: 720, rttMs: 2000, allowPerf: true, maxPerf: 2,
	}); changed {
		t.Fatal("resetOnResume did not re-arm warmup")
	}
}

func TestHasSignificantViewerDrops(t *testing.T) {
	base := &viewerVideoStats{decoded: 100, dropped: 10}
	cases := []struct {
		name string
		prev *viewerVideoStats
		cur  *viewerVideoStats
		want bool
	}{
		{"nil prev", nil, base, false},
		{"no drop increase", base, &viewerVideoStats{decoded: 220, dropped: 10}, false},
		{"single vsync drop at 60fps", base, &viewerVideoStats{decoded: 220, dropped: 11}, false},
		{"three resize drops at 60fps", base, &viewerVideoStats{decoded: 220, dropped: 13}, false},
		{"five drops below 6 percent", base, &viewerVideoStats{decoded: 220, dropped: 15}, false},
		{"sustained 60fps drops above 6 percent", base, &viewerVideoStats{decoded: 212, dropped: 18}, true},
		{"sustained 30fps drops above 6 percent", base, &viewerVideoStats{decoded: 155, dropped: 15}, true},
		{"stalled decoder dropping frames", base, &viewerVideoStats{decoded: 100, dropped: 14}, true},
		{"hidden viewer ignored", base, &viewerVideoStats{decoded: 120, dropped: 30, hidden: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasSignificantViewerDrops(tc.prev, tc.cur); got != tc.want {
				t.Fatalf("hasSignificantViewerDrops = %v, want %v", got, tc.want)
			}
		})
	}
}
