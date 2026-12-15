package host

import (
	"context"
	"io"
	"time"

	"lanremote/internal/transfer"
)

// Direct transfers have no file body on the controller. Pace reads at the
// receiver using the remote viewer's existing WebRTC feedback.
func (s *session) paceDirectClipboard(ctx context.Context, body io.ReadCloser, fullSpeed bool) (io.ReadCloser, func()) {
	if fullSpeed {
		return body, func() {}
	}
	release := s.directPace.Begin()
	return s.directPace.Body(ctx, body), release
}

func (s *session) observeDirectClipboard(prev, cur *viewerVideoStats, bufferMs int) {
	if cur.hidden {
		return
	}
	sample := transfer.ClipboardQualitySample{RTT: cur.rttMs, Buffer: bufferMs}
	if prev != nil && !prev.hidden && cur.at.Sub(prev.at) <= 6*time.Second {
		sample.Stalled = cur.freezes > prev.freezes
		sample.Dropped = hasSignificantViewerDrops(prev, cur)
		if cur.received >= prev.received && cur.lost >= prev.lost && prev.lost >= 0 {
			sample.Received = int(min(cur.received-prev.received, 1<<30))
			sample.Lost = int(min(cur.lost-prev.lost, 1<<30))
		}
	}
	s.directPace.Observe(cur.at, sample)
}
