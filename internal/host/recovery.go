package host

import (
	"time"

	"github.com/pion/webrtc/v4"
)

// Match the viewer's grace period. This only keeps an existing, authenticated
// PeerConnection alive. Neither the approval nor the session is renewed.
const connectionRecoveryGrace = 5 * time.Second

func (s *session) observeConnection(state webrtc.PeerConnectionState) {
	switch state {
	case webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateFailed:
		s.cancel()
		return
	case webrtc.PeerConnectionStateConnected, webrtc.PeerConnectionStateDisconnected:
	default:
		return
	}

	// Pion dispatches callbacks asynchronously. Do not let a stale disconnect
	// arm a timer after the peer has already recovered.
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if s.ctx.Err() != nil || (s.pc != nil && s.pc.ConnectionState() != state) {
		return
	}
	if state == webrtc.PeerConnectionStateConnected {
		s.stopRecoveryLocked()
		select {
		case <-s.connected:
		default:
			close(s.connected)
		}
		return
	}
	select {
	case <-s.connected:
	default:
		// No established connection to recover.
		s.cancel()
		return
	}
	if s.curtain.Load() != nil {
		// A privacy session must not survive a network interruption.
		s.cancel()
		return
	}
	if s.recoveryTimer != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(connectionRecoveryGrace, func() {
		s.eventMu.Lock()
		defer s.eventMu.Unlock()
		if s.recoveryTimer == timer && (s.pc == nil || s.pc.ConnectionState() != webrtc.PeerConnectionStateConnected) {
			s.cancel()
		}
	})
	s.recoveryTimer = timer
	s.pendingMove = nil
	s.host.input.ReleaseAll()
}

func (s *session) stopRecoveryLocked() {
	if s.recoveryTimer != nil {
		s.recoveryTimer.Stop()
		s.recoveryTimer = nil
	}
}
