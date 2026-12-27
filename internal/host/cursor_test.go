package host

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
)

type fakeCursorInput struct {
	testInput
	mu        sync.Mutex
	supported bool
	current   input.CursorState
}

func (f *fakeCursorInput) CursorSupported() bool {
	return f.supported
}

func (f *fakeCursorInput) ReadCursor() (input.CursorState, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current.Shape == "" {
		return input.CursorState{}, false
	}
	return f.current, true
}

func (f *fakeCursorInput) setCursor(state input.CursorState) {
	f.mu.Lock()
	f.current = state
	f.mu.Unlock()
}

func TestCursorTransientHideUsesElapsedTime(t *testing.T) {
	var f cursorHideFilter
	now := time.Unix(100, 0)
	if !f.transient("none", now) || !f.transient("none", now.Add(time.Millisecond)) ||
		!f.transient("none", now.Add(12*time.Millisecond)) || f.transient("pointer", now.Add(13*time.Millisecond)) {
		t.Fatal("adjacent poll and wake must not hide a visible cursor")
	}
	if !f.transient("none", now.Add(time.Second)) || f.transient("none", now.Add(time.Second+33*time.Millisecond)) {
		t.Fatal("sustained hide not delivered")
	}
}

func TestLocalCursorProfilePreservationAndStreaming(t *testing.T) {
	fake := &fakeCursorInput{
		testInput: testInput{released: make(chan struct{}, 1)},
		supported: true,
		current:   input.CursorState{Key: 10, Shape: "default"},
	}
	h := &host{
		input:  fake,
		logger: log.New(io.Discard, "", 0),
		rtx:    newRTXSeqFactory(),
	}
	if !h.cursorSupported() {
		t.Fatal("expected host.cursorSupported() to report true")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{
		host:        h,
		ctx:         ctx,
		cancel:      cancel,
		done:        make(chan struct{}),
		connected:   make(chan struct{}),
		control:     make(chan *webrtc.DataChannel, 1),
		bgWake:      make(chan struct{}, 1),
		localCursor: true,
		cursorWake:  make(chan struct{}, 1),
	}
	cfg, err := s.profile("wired")
	if err != nil {
		t.Fatalf("s.profile(wired) failed: %v", err)
	}
	if !cfg.HideCursor {
		t.Fatal("expected s.profile to preserve HideCursor=true when localCursor is negotiated")
	}

	// Spin up an in-memory WebRTC PeerConnection pair to exercise real control DataChannel cursor pushes.
	viewerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("viewer NewPeerConnection: %v", err)
	}
	defer viewerPC.Close()
	hostPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("host NewPeerConnection: %v", err)
	}
	defer hostPC.Close()

	cursorMsgs := make(chan cursorMessage, 16)
	gotLocalCursorCap := make(chan bool, 1)
	controlDC, err := viewerPC.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		var raw map[string]any
		if json.Unmarshal(msg.Data, &raw) != nil {
			return
		}
		switch raw["type"] {
		case "capabilities":
			gotLocalCursorCap <- raw["localCursor"] == true
		case "cursor":
			var cm cursorMessage
			if json.Unmarshal(msg.Data, &cm) == nil {
				cursorMsgs <- cm
			}
		}
	})
	hostPC.OnDataChannel(s.handleChannel)

	offer, err := viewerPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	gatherViewer := webrtc.GatheringCompletePromise(viewerPC)
	if err := viewerPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("viewer SetLocalDescription: %v", err)
	}
	<-gatherViewer
	if err := hostPC.SetRemoteDescription(*viewerPC.LocalDescription()); err != nil {
		t.Fatalf("host SetRemoteDescription: %v", err)
	}
	answer, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	gatherHost := webrtc.GatheringCompletePromise(hostPC)
	if err := hostPC.SetLocalDescription(answer); err != nil {
		t.Fatalf("host SetLocalDescription: %v", err)
	}
	<-gatherHost
	if err := viewerPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
		t.Fatalf("viewer SetRemoteDescription: %v", err)
	}

	select {
	case ok := <-gotLocalCursorCap:
		if !ok {
			t.Fatal("expected capabilities message to include localCursor=true")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for capabilities message")
	}

	// Verify capture receives HideCursor=true and watchCursor streams live cursor updates.
	h.capture = func(video context.Context, gotCfg capture.Config, _ func([]byte) error) error {
		if !gotCfg.HideCursor {
			t.Errorf("expected capture Config.HideCursor=true, got false")
		}
		<-video.Done()
		return video.Err()
	}
	close(s.connected)
	go s.run(cfg)

	wantShape := func(expected string) {
		t.Helper()
		select {
		case msg := <-cursorMsgs:
			if msg.Shape != expected {
				t.Fatalf("expected cursor shape %q, got %+v", expected, msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for cursor shape %q", expected)
		}
	}

	wantShape("default")

	fake.setCursor(input.CursorState{Key: 20, Shape: "text"})
	s.nudgeCursor()
	wantShape("text")

	// Single transient "none" sample followed immediately by "pointer" must not emit "none".
	fake.setCursor(input.CursorState{Key: 1, Shape: "none"})
	s.nudgeCursor()
	time.Sleep(12 * time.Millisecond)
	fake.setCursor(input.CursorState{Key: 30, Shape: "pointer"})
	s.nudgeCursor()
	wantShape("pointer")

	cancel()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		t.Fatal("session did not shut down")
	}
}

type uipiBlockingInput struct {
	testInput
	err error
}

func (u *uipiBlockingInput) Apply(ev input.Event) error {
	if ev.Type == "button" && ev.Down {
		if u.err != nil {
			return u.err
		}
		return input.ErrUIPIBlocked
	}
	return u.testInput.Apply(ev)
}

func TestUIPIBlockedInputNotifiesViewerWithThrottle(t *testing.T) {
	h := &host{
		input:  &uipiBlockingInput{testInput: testInput{released: make(chan struct{}, 1)}},
		logger: log.New(io.Discard, "", 0),
		rtx:    newRTXSeqFactory(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{
		host:      h,
		ctx:       ctx,
		cancel:    cancel,
		done:      make(chan struct{}),
		connected: make(chan struct{}),
		control:   make(chan *webrtc.DataChannel, 1),
		bgWake:    make(chan struct{}, 1),
	}

	viewerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer viewerPC.Close()
	hostPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer hostPC.Close()

	uipiNotices := make(chan string, 8)
	readyCh := make(chan struct{}, 1)
	controlDC, err := viewerPC.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		var raw map[string]any
		if json.Unmarshal(msg.Data, &raw) != nil {
			return
		}
		if raw["type"] == "capabilities" {
			select {
			case readyCh <- struct{}{}:
			default:
			}
		} else if raw["type"] == "uipi-blocked" {
			if m, ok := raw["message"].(string); ok {
				uipiNotices <- m
			}
		}
	})
	hostPC.OnDataChannel(s.handleChannel)

	offer, err := viewerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	g1 := webrtc.GatheringCompletePromise(viewerPC)
	_ = viewerPC.SetLocalDescription(offer)
	<-g1
	_ = hostPC.SetRemoteDescription(*viewerPC.LocalDescription())
	ans, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	g2 := webrtc.GatheringCompletePromise(hostPC)
	_ = hostPC.SetLocalDescription(ans)
	<-g2
	_ = viewerPC.SetRemoteDescription(*hostPC.LocalDescription())

	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for control DataChannel capabilities")
	}

	x, y := 0.85, 0.85
	s.handleInput(positionedEvent{Event: input.Event{Type: "button", Button: 0, Down: true}, Seq: 1, X: &x, Y: &y}, false)
	s.handleInput(positionedEvent{Event: input.Event{Type: "button", Button: 0, Down: true}, Seq: 2, X: &x, Y: &y}, false)

	select {
	case got := <-uipiNotices:
		if got == "" {
			t.Fatal("expected non-empty UIPI hint message")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for uipi-blocked message")
	}

	// Second click within 8s throttle window must not send a duplicate notice.
	select {
	case dup := <-uipiNotices:
		t.Fatalf("expected throttled UIPI notice, got duplicate: %q", dup)
	case <-time.After(120 * time.Millisecond):
	}

	// Self-protected security suite click after throttle reset sends specific self-protection guidance.
	s.lastUIPINotice = time.Time{}
	h.input.(*uipiBlockingInput).err = input.SelfProtectedError{App: "腾讯电脑管家", Accepted: true}
	s.handleInput(positionedEvent{Event: input.Event{Type: "button", Button: 2, Down: true}, Seq: 3, X: &x, Y: &y}, false)
	select {
	case got := <-uipiNotices:
		if !strings.Contains(got, "腾讯电脑管家") || !strings.Contains(got, "自保护") {
			t.Fatalf("expected Tencent PC Manager self-protection notice, got: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for self-protection notice")
	}
}
