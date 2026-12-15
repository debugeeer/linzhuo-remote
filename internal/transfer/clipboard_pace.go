package transfer

import (
	"context"
	"io"
	"sync"
	"time"
)

// Body applies the shared budget to a single stream until closed or cancelled.
func (p *ClipboardPacer) Body(ctx context.Context, body io.ReadCloser) io.ReadCloser {
	return &pacedClipboardBody{body, p, ctx}
}

const (
	clipboardStartRate = 256 << 10 // bytes/s, before WebRTC feedback is available
	clipboardMaxRate   = 1 << 20
	clipboardMinRate   = 32 << 10
)

// The visible remote desktop owns the bandwidth budget, including when a
// transfer continues from another session. Peers and files share one clock.
type ClipboardPacer struct {
	mu                          sync.Mutex
	active, rate, clean         int
	next, lastSample, lastPause time.Time
}

type ClipboardQualitySample struct {
	RTT      int  `json:"rttMs"`
	Buffer   int  `json:"bufferMs"`
	Received int  `json:"received"`
	Lost     int  `json:"lost"`
	Stalled  bool `json:"stalled"`
	Dropped  bool `json:"dropped"`
}

func (p *ClipboardPacer) Observe(now time.Time, s ClipboardQualitySample) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == 0 || now.Sub(p.lastSample) < time.Second {
		return
	}
	p.lastSample = now
	packets := float64(s.Received) + float64(s.Lost)
	loss := float64(s.Lost) / max(1, packets)
	// A single lost packet on a static desktop is not evidence of congestion.
	heavy := s.Stalled || s.RTT >= 110 || s.Buffer >= 180 || (packets >= 80 && loss >= 0.1)
	switch {
	case heavy:
		p.rate, p.clean = clipboardMinRate, 0
		// A short pause drains the queue. Leave room for progress even if
		// the network remains bad over consecutive observation windows.
		if now.Sub(p.lastPause) >= 4*time.Second {
			p.next = now.Add(1200 * time.Millisecond)
			p.lastPause = now
		}
	case s.RTT >= 50 || s.Buffer >= 85 || s.Dropped || (packets >= 80 && loss >= 0.02):
		p.rate, p.clean = max(clipboardMinRate, p.rate/2), 0
	case s.RTT < 0 || s.RTT >= 30 || s.Buffer >= 50 || (packets >= 80 && loss >= 0.01):
		p.clean = 0
		p.rate = min(p.rate, clipboardStartRate)
	default:
		p.clean++
		if p.clean >= 3 {
			p.rate = min(clipboardMaxRate, p.rate+(128<<10))
			p.clean = 0
		}
	}
}

func (p *ClipboardPacer) Begin() func() {
	p.mu.Lock()
	if p.active == 0 {
		p.clean, p.rate = 0, clipboardStartRate
		p.next, p.lastPause, p.lastSample = time.Time{}, time.Time{}, time.Time{}
	}
	p.active++
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
	}
}

func (p *ClipboardPacer) reserve(now time.Time, n int) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.lastSample.IsZero() && now.Sub(p.lastSample) > 5*time.Second {
		p.clean, p.rate = 0, min(p.rate, clipboardStartRate)
	}
	// Never accumulate idle credit between files or after a blocked read.
	if p.next.Before(now) {
		p.next = now
	}
	p.next = p.next.Add(time.Second * time.Duration(n) / time.Duration(max(p.rate, clipboardMinRate)))
	return p.next.Sub(now)
}

type pacedClipboardBody struct {
	io.ReadCloser
	pace *ClipboardPacer
	ctx  context.Context
}

func (b *pacedClipboardBody) Read(buf []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.ReadCloser.Read(buf[:min(len(buf), 16<<10)])
	if n > 0 {
		timer := time.NewTimer(b.pace.reserve(time.Now(), n))
		defer timer.Stop()
		select {
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		case <-timer.C:
		}
	}
	return n, err
}
