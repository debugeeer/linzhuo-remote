package host

import (
	"context"
	"time"
)

// burstPacer smooths large single-frame RTP bursts (especially 1080p/1440p IDR
// keyframes of 60-150 packets) so they do not overwhelm Wi-Fi router queues.
// Small P-frames pass through without waiting.
type burstPacer struct {
	firstWait int // packet number at which to space the first chunk
	chunkSize int
	interval  time.Duration

	burstPkts int
	lastTick  time.Time
	timer     *time.Timer
}

func newBurstPacer(wired bool) *burstPacer {
	p := &burstPacer{}
	p.configure(wired, false)
	return p
}

func (p *burstPacer) configure(wired, smoothWiFi bool) {
	p.configureLink(wired, smoothWiFi, false)
}

func (p *burstPacer) configureLink(wired, smoothWiFi, congestedWiFi bool) {
	if wired {
		p.firstWait, p.chunkSize, p.interval = 72, 24, 500*time.Microsecond
		return
	}
	p.firstWait, p.chunkSize, p.interval = 26, 10, time.Millisecond
	if congestedWiFi {
		// Under active Wi-Fi packet loss or high RTT, pace large 4K recovery IDRs
		// gently (~12 Mbps peak burst) so tail packets do not overflow single-stream
		// Wi-Fi TX queues while keeping tiny 1-3 packet P-frames unthrottled.
		p.firstWait = 4
		p.chunkSize = 2
		p.interval = 1500 * time.Microsecond
		return
	}
	if smoothWiFi {
		// Space medium P-frames after four packets and cap large 4K IDR bursts
		// to 4 packets/ms (~36 Mbps) so normal uncongested 4K frames assemble
		// quickly with minimal jitter-buffer inflation while protecting Wi-Fi.
		p.firstWait = 5
		p.chunkSize = 4
	}
}

const bufferReportLifetime = 8 * time.Second // normally one report every 2.4–3s

type bufferPacingReport struct {
	at     time.Time
	ms     int
	smooth bool
}

func (r *bufferPacingReport) fresh(now time.Time) bool {
	return r != nil && now.Sub(r.at) < bufferReportLifetime
}

// Require two distinct high reports. Keep smoothing until the reported delay
// falls below 40ms, or feedback expires. An old viewer only supplies actual
// delay; newer viewers also report the minimum due to network conditions.
func nextBufferPacing(prev *bufferPacingReport, now time.Time, actual, minimum int) *bufferPacingReport {
	if actual < 0 {
		return nil
	}
	delay := actual
	if minimum >= 0 {
		delay = min(delay, minimum)
	}
	smooth := prev.fresh(now) && ((delay >= 80 && prev.ms >= 80) || (prev.smooth && delay >= 40))
	return &bufferPacingReport{at: now, ms: delay, smooth: smooth}
}

// shouldUseSmoothWiFiPacing enables fine-grained 4-packet/ms pacing only when
// 4K IDR bursts need proactive protection or the viewer reports active loss,
// high RTT, or sustained jitter-buffer inflation. Healthy 2.5K/1080p Wi-Fi
// stays on the standard Wi-Fi pacer (25-packet initial burst) so normal
// P-frames leave immediately without inflating WebRTC's jitterBufferMinimumDelay.
func shouldUseSmoothWiFiPacing(width, height int, report *bufferPacingReport, now time.Time, hasNack bool, rttMs int) bool {
	return (report.fresh(now) && report.smooth) ||
		width >= 3840 || height >= 2160 ||
		hasNack ||
		rttMs >= 80
}

func (p *burstPacer) close() {
	if p.timer != nil {
		p.timer.Stop()
	}
}

// pace waits briefly between chunks of a large burst, then records the packet.
func (p *burstPacer) pace(ctx context.Context, marker bool) error {
	now := time.Now()
	if p.burstPkts == 0 || now.Sub(p.lastTick) >= 4*time.Millisecond {
		p.burstPkts = 0
		p.lastTick = now
	}
	p.burstPkts++
	if p.burstPkts >= p.firstWait && (p.burstPkts-p.firstWait)%p.chunkSize == 0 {
		elapsed := now.Sub(p.lastTick)
		if wait := p.interval - elapsed; wait > 0 {
			if p.timer == nil {
				p.timer = time.NewTimer(wait)
			} else {
				p.timer.Reset(wait)
			}
			select {
			case <-ctx.Done():
				p.timer.Stop()
				return ctx.Err()
			case <-p.timer.C:
			}
			p.lastTick = time.Now()
		} else {
			p.lastTick = now
		}
	}
	if marker {
		p.burstPkts = 0
	}
	return nil
}
