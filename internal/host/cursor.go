package host

import (
	"encoding/json"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/input"
)

type cursorDevice interface {
	CursorSupported() bool
	ReadCursor() (input.CursorState, bool)
}

type cursorMessage struct {
	Type  string `json:"type"`
	Shape string `json:"shape"`
	Data  string `json:"data,omitempty"`
	HotX  int    `json:"hotX,omitempty"`
	HotY  int    `json:"hotY,omitempty"`
}

func (h *host) cursorSupported() bool {
	if h == nil || h.input == nil {
		return false
	}
	cd, ok := h.input.(cursorDevice)
	return ok && cd.CursorSupported()
}

func (s *session) nudgeCursor() {
	if s == nil || !s.localCursor || s.cursorWake == nil {
		return
	}
	select {
	case s.cursorWake <- struct{}{}:
	default:
	}
}

func (s *session) isCursorPaused() bool {
	s.qualityMu.Lock()
	paused := s.bgPaused
	s.qualityMu.Unlock()
	return paused || s.bgStandby.Load()
}

// The periodic poll and a movement notification can arrive in the same
// scheduler turn. Two reads are not evidence of a sustained hidden cursor.
type cursorHideFilter struct{ since time.Time }

func (f *cursorHideFilter) transient(shape string, now time.Time) bool {
	if shape != "none" {
		f.since = time.Time{}
		return false
	}
	if f.since.IsZero() {
		f.since = now
	}
	return now.Sub(f.since) < 30*time.Millisecond
}

func (s *session) watchCursor() {
	if s == nil || !s.localCursor || s.host == nil {
		return
	}
	cd, ok := s.host.input.(cursorDevice)
	if !ok || !cd.CursorSupported() {
		return
	}

	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	var (
		lastKey   uint64
		lastShape string
		lastDC    *webrtc.DataChannel
		hide      cursorHideFilter
	)

	syncOnce := func() {
		dc := s.controlDC.Load()
		if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		if dc != lastDC {
			lastDC = dc
			lastKey = 0
			lastShape = ""
			hide = cursorHideFilter{}
		}
		state, ok := cd.ReadCursor()
		if !ok || state.Shape == "" {
			return
		}
		if hide.transient(state.Shape, time.Now()) {
			return
		}
		if state.Key != 0 && state.Key == lastKey && state.Shape == lastShape {
			return
		}
		payload, err := json.Marshal(cursorMessage{
			Type:  "cursor",
			Shape: state.Shape,
			Data:  state.Data,
			HotX:  state.HotX,
			HotY:  state.HotY,
		})
		if err != nil {
			return
		}
		if dc.SendText(string(payload)) == nil {
			lastKey = state.Key
			lastShape = state.Shape
		}
	}

	syncOnce()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.cursorWake:
			// Give the target window's WM_SETCURSOR handler a few milliseconds
			// to update its cursor after SendInput delivers mouse motion/clicks.
			timer := time.NewTimer(8 * time.Millisecond)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			// Drain any duplicate wake queued during the 8ms coalesce window.
			select {
			case <-s.cursorWake:
			default:
			}
			if !s.isCursorPaused() {
				syncOnce()
			}
		case <-ticker.C:
			if !s.isCursorPaused() {
				syncOnce()
			}
		}
	}
}
