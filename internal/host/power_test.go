package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

type viewOnlyTestInput struct {
	testInput
	available bool
}

func (v *viewOnlyTestInput) Available() bool { return v.available }

func TestSystemActionSecurityGates(t *testing.T) {
	newStubOps := func(called *atomic.Int32) *powerOps {
		return &powerOps{
			lock: func(bool) error {
				called.Add(1)
				return nil
			},
			reboot: func() error {
				called.Add(1)
				return nil
			},
			shutdown: func() error {
				called.Add(1)
				return nil
			},
			delay: 5 * time.Millisecond,
		}
	}

	t.Run("curtain active rejects with exact message", func(t *testing.T) {
		var called atomic.Int32
		s := &session{
			ctx:      context.Background(),
			host:     &host{input: &testInput{released: make(chan struct{}, 2)}},
			powerOps: newStubOps(&called),
		}
		s.curtain.Store(&curtainSession{})
		for _, action := range []string{"lock", "reboot", "shutdown"} {
			res, asyncRun := s.executeSystemAction(action)
			if res.OK || asyncRun != nil {
				t.Fatalf("action=%s expected rejection while curtain active, got %+v", action, res)
			}
			if res.Message != "使用保密屏时不能执行系统电源操作，请先结束保密屏" {
				t.Fatalf("action=%s unexpected curtain message: %q", action, res.Message)
			}
		}
		if called.Load() != 0 {
			t.Fatalf("expected 0 OS calls, got %d", called.Load())
		}
	})

	t.Run("restricted host rejected", func(t *testing.T) {
		var called atomic.Int32
		s := &session{
			ctx: context.Background(),
			host: &host{
				options: Options{restrictedHost: true},
				input:   &testInput{released: make(chan struct{}, 2)},
			},
			powerOps: newStubOps(&called),
		}
		if s.systemActionsSupported() {
			t.Fatal("restrictedHost must not advertise systemActionsSupported")
		}
		if s.sasSupported() {
			t.Fatal("restrictedHost must not advertise sasSupported")
		}
		res, asyncRun := s.executeSystemAction("lock")
		if res.OK || asyncRun != nil || called.Load() != 0 {
			t.Fatalf("restrictedHost lock should fail without running hook: res=%+v calls=%d", res, called.Load())
		}
	})

	t.Run("view-only host via Available=false rejected", func(t *testing.T) {
		var called atomic.Int32
		dev := &viewOnlyTestInput{
			testInput: testInput{released: make(chan struct{}, 2)},
			available: false,
		}
		s := &session{
			ctx:      context.Background(),
			host:     &host{input: dev},
			powerOps: newStubOps(&called),
		}
		if s.systemActionsSupported() {
			t.Fatal("view-only host must not advertise systemActionsSupported")
		}
		res, asyncRun := s.executeSystemAction("reboot")
		if res.OK || asyncRun != nil || called.Load() != 0 {
			t.Fatalf("view-only reboot should fail: res=%+v calls=%d", res, called.Load())
		}
	})

	t.Run("nil input device rejected", func(t *testing.T) {
		var called atomic.Int32
		s := &session{
			ctx:      context.Background(),
			host:     &host{input: nil},
			powerOps: newStubOps(&called),
		}
		if s.systemActionsSupported() {
			t.Fatal("nil input host must not advertise systemActionsSupported")
		}
		res, asyncRun := s.executeSystemAction("shutdown")
		if res.OK || asyncRun != nil || called.Load() != 0 {
			t.Fatalf("nil input shutdown should fail: res=%+v calls=%d", res, called.Load())
		}
	})

	t.Run("recovery timer active rejected", func(t *testing.T) {
		var called atomic.Int32
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		s := &session{
			ctx:           context.Background(),
			host:          &host{input: &testInput{released: make(chan struct{}, 2)}},
			recoveryTimer: timer,
			powerOps:      newStubOps(&called),
		}
		res, asyncRun := s.executeSystemAction("lock")
		if res.OK || asyncRun != nil || called.Load() != 0 {
			t.Fatalf("recoveryTimer lock should fail: res=%+v calls=%d", res, called.Load())
		}
	})

	t.Run("canceled session context rejected", func(t *testing.T) {
		var called atomic.Int32
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s := &session{
			ctx:      ctx,
			host:     &host{input: &testInput{released: make(chan struct{}, 2)}},
			powerOps: newStubOps(&called),
		}
		res, asyncRun := s.executeSystemAction("lock")
		if res.OK || asyncRun != nil || called.Load() != 0 {
			t.Fatalf("canceled context lock should fail: res=%+v calls=%d", res, called.Load())
		}
	})

	t.Run("unknown and empty actions rejected", func(t *testing.T) {
		var called atomic.Int32
		s := &session{
			ctx:      context.Background(),
			host:     &host{input: &testInput{released: make(chan struct{}, 2)}},
			powerOps: newStubOps(&called),
		}
		for _, bad := range []string{"", "hibernate", "sleep", "rm -rf /"} {
			res, asyncRun := s.executeSystemAction(bad)
			if res.OK || asyncRun != nil || res.Message == "" {
				t.Fatalf("action=%q should be rejected cleanly, got %+v", bad, res)
			}
		}
		if called.Load() != 0 {
			t.Fatalf("expected 0 OS calls for invalid actions, got %d", called.Load())
		}
	})

	t.Run("unrelated message type ignored", func(t *testing.T) {
		s := &session{ctx: context.Background()}
		if s.handleSystemAction(nil, "telemetry", []byte(`{"type":"telemetry"}`)) {
			t.Fatal("handleSystemAction must return false for non system-action messages")
		}
	})
}

func TestSystemActionLockSyncAndServiceMode(t *testing.T) {
	dev := &testInput{released: make(chan struct{}, 4)}
	var gotService bool
	var lockErr error
	s := &session{
		ctx: context.Background(),
		host: &host{
			options: Options{serviceMode: true},
			input:   dev,
			logger:  log.New(io.Discard, "", 0),
		},
		powerOps: &powerOps{
			lock: func(serviceMode bool) error {
				gotService = serviceMode
				return lockErr
			},
			delay: 5 * time.Millisecond,
		},
	}

	res, asyncRun := s.executeSystemAction("lock")
	if !res.OK || res.Action != "lock" || asyncRun != nil || !gotService {
		t.Fatalf("unexpected lock success result: res=%+v async=%v gotService=%v", res, asyncRun != nil, gotService)
	}
	select {
	case <-dev.released:
	default:
		t.Fatal("expected held input to be released before locking")
	}

	lockErr = errors.New("mock lock denied")
	res, asyncRun = s.executeSystemAction("lock")
	if res.OK || asyncRun != nil || !strings.Contains(res.Message, "mock lock denied") {
		t.Fatalf("unexpected lock error result: %+v", res)
	}
}

func setupPowerTestDataChannels(t *testing.T, sess *session) (*webrtc.DataChannel, <-chan systemActionResult) {
	t.Helper()
	viewerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = viewerPC.Close() })
	hostPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hostPC.Close() })

	hostReady := make(chan struct{})
	hostPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			sess.controlDC.Store(dc)
			close(hostReady)
		})
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			var header controlMessage
			if json.Unmarshal(msg.Data, &header) == nil {
				sess.handleSystemAction(dc, header.Type, msg.Data)
			}
		})
	})

	ordered := true
	controlDC, err := viewerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan systemActionResult, 16)
	dcOpen := make(chan struct{})
	controlDC.OnOpen(func() { close(dcOpen) })
	controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		var res systemActionResult
		if json.Unmarshal(msg.Data, &res) == nil && res.Type == "system-action-result" {
			results <- res
		}
	})

	offer, err := viewerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherViewer := webrtc.GatheringCompletePromise(viewerPC)
	if err := viewerPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherViewer
	if err := hostPC.SetRemoteDescription(*viewerPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherHost := webrtc.GatheringCompletePromise(hostPC)
	if err := hostPC.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gatherHost
	if err := viewerPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	select {
	case <-dcOpen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for viewer control channel")
	}
	select {
	case <-hostReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for host control channel")
	}
	return controlDC, results
}

func TestSystemActionRebootAndShutdownAckBeforeExecOverDataChannel(t *testing.T) {
	t.Run("reboot acks before executing and blocks duplicate", func(t *testing.T) {
		rebootRan := make(chan time.Time, 2)
		var rebootCount atomic.Int32
		sess := &session{
			ctx: context.Background(),
			host: &host{
				input:  &testInput{released: make(chan struct{}, 4)},
				logger: log.New(io.Discard, "", 0),
			},
			powerOps: &powerOps{
				reboot: func() error {
					rebootCount.Add(1)
					rebootRan <- time.Now()
					return nil
				},
				delay: 60 * time.Millisecond,
			},
		}
		controlDC, results := setupPowerTestDataChannels(t, sess)

		if err := controlDC.SendText(`{"type":"system-action","action":"reboot"}`); err != nil {
			t.Fatal(err)
		}
		var ackAt time.Time
		select {
		case res := <-results:
			ackAt = time.Now()
			if !res.OK || res.Action != "reboot" {
				t.Fatalf("unexpected reboot ack: %+v", res)
			}
			if rebootCount.Load() != 0 {
				t.Fatal("reboot command ran before ok ack was delivered")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for reboot ack")
		}

		// Duplicate submission while reboot is pending must be rejected.
		if err := controlDC.SendText(`{"type":"system-action","action":"shutdown"}`); err != nil {
			t.Fatal(err)
		}
		select {
		case dup := <-results:
			if dup.OK || dup.Action != "shutdown" {
				t.Fatalf("expected duplicate rejection, got %+v", dup)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for duplicate rejection")
		}

		select {
		case execAt := <-rebootRan:
			if execAt.Before(ackAt) {
				t.Fatalf("reboot executed before ack: exec=%v ack=%v", execAt, ackAt)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for delayed reboot execution")
		}
		if rebootCount.Load() != 1 {
			t.Fatalf("expected exactly 1 reboot execution, got %d", rebootCount.Load())
		}
	})

	t.Run("shutdown acks before executing", func(t *testing.T) {
		shutdownRan := make(chan struct{}, 1)
		sess := &session{
			ctx: context.Background(),
			host: &host{
				input:  &testInput{released: make(chan struct{}, 4)},
				logger: log.New(io.Discard, "", 0),
			},
			powerOps: &powerOps{
				shutdown: func() error {
					shutdownRan <- struct{}{}
					return nil
				},
				delay: 40 * time.Millisecond,
			},
		}
		controlDC, results := setupPowerTestDataChannels(t, sess)

		if err := controlDC.SendText(`{"type":"system-action","action":"shutdown"}`); err != nil {
			t.Fatal(err)
		}
		select {
		case res := <-results:
			if !res.OK || res.Action != "shutdown" {
				t.Fatalf("unexpected shutdown ack: %+v", res)
			}
			select {
			case <-shutdownRan:
				t.Fatal("shutdown ran before ack was delivered")
			default:
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for shutdown ack")
		}
		select {
		case <-shutdownRan:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for delayed shutdown execution")
		}
	})

	t.Run("async reboot failure sends follow-up error and clears pending flag", func(t *testing.T) {
		sess := &session{
			ctx: context.Background(),
			host: &host{
				input:  &testInput{released: make(chan struct{}, 4)},
				logger: log.New(io.Discard, "", 0),
			},
			powerOps: &powerOps{
				reboot: func() error {
					return errors.New("permission denied")
				},
				delay: 25 * time.Millisecond,
			},
		}
		controlDC, results := setupPowerTestDataChannels(t, sess)

		if err := controlDC.SendText(`{"type":"system-action","action":"reboot"}`); err != nil {
			t.Fatal(err)
		}
		// 1st message: immediate ok=true ack.
		select {
		case ack := <-results:
			if !ack.OK || ack.Action != "reboot" {
				t.Fatalf("expected immediate ack, got %+v", ack)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for immediate reboot ack")
		}
		// 2nd message: async ok=false error notification.
		select {
		case fail := <-results:
			if fail.OK || fail.Action != "reboot" || !strings.Contains(fail.Message, "permission denied") {
				t.Fatalf("expected async failure report, got %+v", fail)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for async reboot error")
		}
		if sess.powerActionPending.Load() {
			t.Fatal("expected powerActionPending to reset after async error")
		}
	})

	t.Run("malformed and oversized requests reply cleanly", func(t *testing.T) {
		sess := &session{
			ctx:  context.Background(),
			host: &host{input: &testInput{released: make(chan struct{}, 2)}},
		}
		controlDC, results := setupPowerTestDataChannels(t, sess)

		big := `{"type":"system-action","action":"` + strings.Repeat("a", 600) + `"}`
		if err := controlDC.SendText(big); err != nil {
			t.Fatal(err)
		}
		select {
		case res := <-results:
			if res.OK || res.Message == "" {
				t.Fatalf("expected oversized rejection, got %+v", res)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for oversized rejection")
		}
	})
}

func TestCapabilitiesAdvertiseSystemActions(t *testing.T) {
	for _, tc := range []struct {
		name           string
		restricted     bool
		input          inputDevice
		wantSysActions bool
	}{
		{
			name:           "normal desktop host advertises systemActionsSupported",
			restricted:     false,
			input:          &testInput{released: make(chan struct{}, 1)},
			wantSysActions: systemActionsPlatformSupported(),
		},
		{
			name:           "restricted host hides systemActionsSupported",
			restricted:     true,
			input:          &testInput{released: make(chan struct{}, 1)},
			wantSysActions: false,
		},
		{
			name:           "view-only host hides systemActionsSupported",
			restricted:     false,
			input:          &viewOnlyTestInput{available: false},
			wantSysActions: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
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

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sess := &session{
				host: &host{
					options: Options{restrictedHost: tc.restricted},
					input:   tc.input,
				},
				ctx:        ctx,
				cancel:     cancel,
				control:    make(chan *webrtc.DataChannel, 1),
				cursorWake: make(chan struct{}, 1),
			}
			hostPC.OnDataChannel(sess.handleChannel)

			ordered := true
			controlDC, err := viewerPC.CreateDataChannel("control", &webrtc.DataChannelInit{Ordered: &ordered})
			if err != nil {
				t.Fatal(err)
			}
			capsCh := make(chan map[string]any, 4)
			controlDC.OnMessage(func(msg webrtc.DataChannelMessage) {
				var m map[string]any
				if json.Unmarshal(msg.Data, &m) == nil && m["type"] == "capabilities" {
					capsCh <- m
				}
			})

			offer, err := viewerPC.CreateOffer(nil)
			if err != nil {
				t.Fatal(err)
			}
			g1 := webrtc.GatheringCompletePromise(viewerPC)
			if err := viewerPC.SetLocalDescription(offer); err != nil {
				t.Fatal(err)
			}
			<-g1
			if err := hostPC.SetRemoteDescription(*viewerPC.LocalDescription()); err != nil {
				t.Fatal(err)
			}
			answer, err := hostPC.CreateAnswer(nil)
			if err != nil {
				t.Fatal(err)
			}
			g2 := webrtc.GatheringCompletePromise(hostPC)
			if err := hostPC.SetLocalDescription(answer); err != nil {
				t.Fatal(err)
			}
			<-g2
			if err := viewerPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
				t.Fatal(err)
			}

			select {
			case caps := <-capsCh:
				gotSys, ok := caps["systemActionsSupported"].(bool)
				if !ok || gotSys != tc.wantSysActions {
					t.Fatalf("capabilities.systemActionsSupported = %v (present=%v), want %v", gotSys, ok, tc.wantSysActions)
				}
				if _, hasSas := caps["sasSupported"].(bool); !hasSas {
					t.Fatalf("capabilities missing boolean sasSupported field: %+v", caps)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for capabilities message")
			}
		})
	}
}
