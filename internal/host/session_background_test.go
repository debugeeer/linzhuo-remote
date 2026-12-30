package host

import (
	"context"
	"io"
	"log"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/capture"
)

// Exercise the actual capture loop with a fake video source only.
func TestBackgroundCaptureTransitions(t *testing.T) {
	if backgroundMode("windows") != "quick-pause" || backgroundMode("darwin") != "native-fps" || backgroundMode("linux") != "" {
		t.Fatal("incorrect platform background negotiation")
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan context.Context, 2)
	var awakeAcquires, awakeReleases atomic.Int32
	h := &host{
		input:  &testInput{released: make(chan struct{}, 1)},
		logger: log.New(io.Discard, "", 0),
		rtx:    newRTXSeqFactory(),
		keepAwake: func() func() {
			awakeAcquires.Add(1)
			return func() { awakeReleases.Add(1) }
		},
		capture: func(video context.Context, cfg capture.Config, _ func([]byte) error) error {
			if cfg.Width != 2560 || cfg.Height != 1440 || cfg.FPS != 60 || cfg.BitrateKbps != 12000 {
				t.Errorf("standby changed capture preset: %+v", cfg)
			}
			select {
			case started <- video:
			case <-video.Done():
			}
			<-video.Done()
			return video.Err()
		},
	}
	s := &session{
		host: h, ctx: ctx, cancel: cancel, preset: "qhd",
		connected: make(chan struct{}), done: make(chan struct{}), bgWake: make(chan struct{}, 1),
	}
	close(s.connected)
	go s.run(capture.Config{Width: 2560, Height: 1440, FPS: 60, BitrateKbps: 12000})
	defer func() {
		cancel()
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
			t.Error("capture did not shut down")
		}
	}()
	wantCapture := func() context.Context {
		t.Helper()
		select {
		case video := <-started:
			return video
		case <-s.done:
			t.Fatalf("background transition closed session: %s", s.problem)
		case <-time.After(2 * time.Second):
			t.Fatal("capture did not start")
		}
		return nil
	}
	visibility := func(msg string) { s.handleVisibility("visibility", []byte(msg)) }
	const standby = `{"hidden":true,"standby":true}`
	const resume = `{"hidden":false}`
	original := wantCapture()
	for range 4 {
		visibility(standby)
		visibility(standby)
		if !s.bgStandby.Load() || original.Err() != nil {
			t.Fatal("standby did not preserve the running capture")
		}
		visibility(resume)
		if s.bgStandby.Load() || original.Err() != nil {
			t.Fatal("quick switch back should not restart capture")
		}
	}
	visibility(standby)
	visibility(`{"hidden":true}`)
	if original.Err() == nil || ctx.Err() != nil {
		t.Fatal("pause should stop only video, not the session")
	}
	if awakeAcquires.Load() != 1 || awakeReleases.Load() != 0 {
		t.Fatalf("background capture pause must keep display awake: acquires=%d releases=%d", awakeAcquires.Load(), awakeReleases.Load())
	}
	visibility(resume)
	if fresh := wantCapture(); fresh == original || fresh.Err() != nil || s.bgStandby.Load() {
		t.Fatal("full pause did not resume normal capture")
	}
	if awakeAcquires.Load() != 1 || awakeReleases.Load() != 0 {
		t.Fatalf("resuming capture must reuse the session awake lock: acquires=%d releases=%d", awakeAcquires.Load(), awakeReleases.Load())
	}
	cancel()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		t.Fatal("capture did not shut down")
	}
	if awakeReleases.Load() != 1 {
		t.Fatalf("expected display awake lock to release on disconnect, got releases=%d", awakeReleases.Load())
	}
}
