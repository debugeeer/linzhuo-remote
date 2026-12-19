package host

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/input"
)

type recoveryInput struct {
	held     bool
	applied  int
	releases int
}

func (d *recoveryInput) Apply(e input.Event) error {
	d.applied++
	d.held = e.Down
	return nil
}

func (d *recoveryInput) ReleaseAll() {
	d.releases++
	d.held = false
}

func newRecoverySession() (*session, *recoveryInput) {
	ctx, cancel := context.WithCancel(context.Background())
	device := &recoveryInput{}
	return &session{
		host: &host{input: device}, ctx: ctx, cancel: cancel,
		connected: make(chan struct{}),
	}, device
}

func TestRecoveryResumesExistingPeerWithoutHeldInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, device := newRecoverySession()
		defer s.cancel()
		s.observeConnection(webrtc.PeerConnectionStateConnected)
		down := positionedEvent{Event: input.Event{Type: "key", Code: "ShiftLeft", Down: true}}
		s.handleInput(down, false)
		s.pendingMove = &positionedEvent{Seq: 4, AfterControl: 2}
		s.observeConnection(webrtc.PeerConnectionStateDisconnected)
		if device.held || device.releases != 1 || s.pendingMove != nil {
			t.Fatal("disconnect did not immediately release held input and pending cursor")
		}
		s.handleInput(down, false)
		s.handleInput(positionedEvent{Event: input.Event{Type: "move"}, Seq: 5}, true)
		if s.requestSAS(true).OK || device.applied != 1 {
			t.Fatal("input was applied during the grace period")
		}
		time.Sleep(3 * time.Second)
		s.observeConnection(webrtc.PeerConnectionStateConnected)
		s.handleInput(down, false)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if s.ctx.Err() != nil || device.applied != 2 || !device.held || s.recoveryTimer != nil {
			t.Fatal("the grace timer survived recovery or input did not resume")
		}
	})
}

func TestRecoveryDeadlineDoesNotSlide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, device := newRecoverySession()
		defer s.cancel()
		s.observeConnection(webrtc.PeerConnectionStateConnected)
		s.observeConnection(webrtc.PeerConnectionStateDisconnected)
		time.Sleep(3 * time.Second)
		s.observeConnection(webrtc.PeerConnectionStateConnecting)
		s.observeConnection(webrtc.PeerConnectionStateDisconnected)
		time.Sleep(1999 * time.Millisecond)
		if s.ctx.Err() != nil || device.releases != 1 {
			t.Fatal("duplicate disconnect affected the first grace period")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		s.observeConnection(webrtc.PeerConnectionStateConnected)
		if s.ctx.Err() == nil {
			t.Fatal("the peer was not canceled after five seconds")
		}
	})
}

func TestRecoveryOnlyForEstablishedTransientLoss(t *testing.T) {
	for _, state := range []webrtc.PeerConnectionState{
		webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed,
	} {
		t.Run(state.String(), func(t *testing.T) {
			s, _ := newRecoverySession()
			defer s.cancel()
			if state != webrtc.PeerConnectionStateDisconnected {
				s.observeConnection(webrtc.PeerConnectionStateConnected)
			}
			s.observeConnection(state)
			if s.ctx.Err() == nil || s.recoveryTimer != nil {
				t.Fatal("terminal failure or initial connection loss must not enter grace")
			}
		})
	}
}
