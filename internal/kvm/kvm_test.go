package kvm

import (
	"bufio"
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

type fakeReceiverInput struct {
	mu          sync.Mutex
	events      []input.Event
	releases    int
	bounds      []input.DisplayBounds
	clipboard   string
	clipWrites  []string
}

func (f *fakeReceiverInput) Apply(ev input.Event) error {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
	return nil
}

func (f *fakeReceiverInput) ReleaseAll() {
	f.mu.Lock()
	f.releases++
	f.mu.Unlock()
}

func (f *fakeReceiverInput) SetDisplayBounds(b input.DisplayBounds) {
	f.mu.Lock()
	f.bounds = append(f.bounds, b)
	f.mu.Unlock()
}

func (f *fakeReceiverInput) ClipboardRead(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipboard, nil
}

func (f *fakeReceiverInput) ClipboardWrite(_ context.Context, text string) error {
	f.mu.Lock()
	f.clipboard = text
	f.clipWrites = append(f.clipWrites, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeReceiverInput) snapshot() (events []input.Event, releases int, clip string, writes []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	events = append([]input.Event(nil), f.events...)
	writes = append([]string(nil), f.clipWrites...)
	return events, f.releases, f.clipboard, writes
}

type fakeLocalClipboard struct {
	mu     sync.Mutex
	text   string
	writes []string
}

func (f *fakeLocalClipboard) Read(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, nil
}

func (f *fakeLocalClipboard) Write(_ context.Context, text string) error {
	f.mu.Lock()
	f.text = text
	f.writes = append(f.writes, text)
	f.mu.Unlock()
	return nil
}

type fakeHook struct {
	mu           sync.Mutex
	cb           HookCallbacks
	remote       bool
	anchorX      int
	anchorY      int
	lastWarpX    int
	lastWarpY    int
	warpCount    int
	closed       bool
}

func (h *fakeHook) SetRemote(remote bool, anchorX, anchorY int) {
	h.mu.Lock()
	h.remote = remote
	h.anchorX = anchorX
	h.anchorY = anchorY
	h.mu.Unlock()
}

func (h *fakeHook) WarpAndRelease(x, y int) {
	h.mu.Lock()
	h.remote = false
	h.lastWarpX = x
	h.lastWarpY = y
	h.warpCount++
	h.mu.Unlock()
}

func (h *fakeHook) Close() error {
	h.mu.Lock()
	h.closed = true
	h.remote = false
	h.mu.Unlock()
	return nil
}

func (h *fakeHook) isRemote() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.remote
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestLoopbackFullFlowEnterInputClipboardReturnAndEscape(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clientConn, serverConn := net.Pipe()
	remoteInput := &fakeReceiverInput{}
	localClip := &fakeLocalClipboard{text: "copy-from-local lanremote://192.168.1.9:48731?fp=1234&token=SECRET999"}

	serverDone := make(chan error, 1)
	go func() {
		serverDone <- ServeStream(ctx, serverConn, nil, remoteInput, ReceiverOptions{
			BoundsFn:    func() ScreenBounds { return ScreenBounds{Left: 0, Top: 0, Width: 2560, Height: 1440} },
			OSName:      "windows",
			ReadTimeout: 3 * time.Second,
		})
	}()

	var hookMu sync.Mutex
	var activeHook *fakeHook
	supported := true
	dialCount := 0

	ctrl := NewController(ctx, ControllerOptions{
		CallerName: "Controller-PC",
		Supported:  &supported,
		BoundsFn:   func() ScreenBounds { return ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080} },
		Clipboard:  localClip,
		ResolveInvite: func(deviceID string) (pairing.Invite, bool) {
			if deviceID == "aabbccddeeff" {
				return pairing.Invite{Token: "test-token"}, true
			}
			return pairing.Invite{}, false
		},
		StartHookFn: func(cb HookCallbacks) (InputHook, error) {
			h := &fakeHook{cb: cb}
			hookMu.Lock()
			activeHook = h
			hookMu.Unlock()
			return h, nil
		},
		DialPeerFn: func(dctx context.Context, _ string, _ pairing.Invite, opts StreamOptions) (*StreamClient, error) {
			dialCount++
			if dialCount > 1 {
				<-dctx.Done()
				return nil, dctx.Err()
			}
			opts.HeartbeatInterval = 80 * time.Millisecond
			opts.HeartbeatTimeout = 400 * time.Millisecond
			return AttachStream(dctx, clientConn, bufio.NewReader(clientConn), bufio.NewWriter(clientConn), opts)
		},
	})
	defer ctrl.Close()

	// Disabled by default -> zero hooks installed.
	if st := ctrl.Status(); st.HookActive || st.Enabled {
		t.Fatalf("expected disabled with zero hooks initially: %+v", st)
	}

	// Enable with right edge bound to peer.
	if err := ctrl.ApplyConfig(Config{
		Enabled:       true,
		Edges:         map[Edge]string{EdgeRight: "aabbccddeeff"},
		EdgeDelayMs:   0,
		SyncClipboard: true,
	}); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	waitForCondition(t, 2*time.Second, func() bool {
		st := ctrl.Status()
		return st.HookActive && st.PeerStates["aabbccddeeff"].State == PeerStateReady
	}, "peer ready")

	hookMu.Lock()
	h := activeHook
	hookMu.Unlock()

	// 1. Cross right edge -> enters remote, syncs redacted clipboard.
	enter, ax, ay := h.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
	if !enter || ax != 960 || ay != 540 {
		t.Fatalf("expected remote entry anchored at center, got enter=%v (%d,%d)", enter, ax, ay)
	}
	h.SetRemote(true, ax, ay)

	waitForCondition(t, 2*time.Second, func() bool {
		_, _, clip, _ := remoteInput.snapshot()
		return clip != ""
	}, "enter clipboard sync")

	_, _, remoteClip, _ := remoteInput.snapshot()
	if remoteClip != "copy-from-local [REDACTED]" {
		t.Fatalf("expected redacted clipboard on remote, got %q", remoteClip)
	}

	// 2. Send move_rel, mouse click, wheel, and keystrokes.
	h.cb.OnRemoteMoveRel(40, 20)
	h.cb.OnRemoteButton("left", true)
	h.cb.OnRemoteButton("left", false)
	h.cb.OnRemoteWheel(0, -100)
	if !h.cb.OnRemoteKey("KeyH", true) {
		t.Fatal("ordinary key should be swallowed locally in Remote mode")
	}
	h.cb.OnRemoteKey("KeyH", false)

	waitForCondition(t, 2*time.Second, func() bool {
		evs, _, _, _ := remoteInput.snapshot()
		hasKeyUp := false
		for _, e := range evs {
			if e.Type == "key" && e.Code == "KeyH" && !e.Down {
				hasKeyUp = true
			}
		}
		return hasKeyUp
	}, "remote input delivery")

	// 3. Put new text in remote clipboard and push cursor back across left edge (>= 6px overshoot).
	remoteInput.mu.Lock()
	remoteInput.clipboard = "copied-on-remote"
	remoteInput.mu.Unlock()

	h.cb.OnRemoteMoveRel(-60, 0) // curX was 46 -> rawX = -14 -> overshoot 14 >= 6!

	waitForCondition(t, 2*time.Second, func() bool {
		return ctrl.Status().Mode == ModeLocal && !h.isRemote()
	}, "pushback return to local")

	waitForCondition(t, 2*time.Second, func() bool {
		localClip.mu.Lock()
		defer localClip.mu.Unlock()
		return localClip.text == "copied-on-remote"
	}, "return clipboard sync to local")

	if h.lastWarpX != 1919-LocalReturnInsetPixels {
		t.Fatalf("expected local warp inset on right edge, got x=%d", h.lastWarpX)
	}

	// 4. Wait past recross cooldown, re-enter, hold a key, and trigger Pause emergency escape!
	time.Sleep(RecrossCooldown + 25*time.Millisecond)
	enter, ax, ay = h.cb.OnLocalMove(1919, 300, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
	if !enter {
		t.Fatal("expected second crossing after cooldown")
	}
	h.SetRemote(true, ax, ay)
	h.cb.OnRemoteKey("ShiftLeft", true)

	_, releasesBefore, _, _ := remoteInput.snapshot()
	swallow := h.cb.OnRemoteKey("Pause", true)
	if !swallow {
		t.Fatal("Pause escape hotkey should be swallowed")
	}
	if ctrl.Status().Mode != ModeLocal || h.isRemote() {
		t.Fatalf("Pause escape must immediately snap back to local")
	}
	waitForCondition(t, 2*time.Second, func() bool {
		_, rel, _, _ := remoteInput.snapshot()
		return rel > releasesBefore
	}, "remote ReleaseAll after emergency leave")

	// 5. Disabling KVM uninstalls hooks cleanly.
	if err := ctrl.ApplyConfig(DefaultConfig()); err != nil {
		t.Fatalf("disable ApplyConfig: %v", err)
	}
	if ctrl.Status().HookActive || !h.closed {
		t.Fatalf("expected hook uninstalled on disable")
	}

	_ = clientConn.Close()
	<-serverDone
}

func TestHeartbeatTimeoutSnapsBackToLocal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	// Respond to hello with ready, then silently drop pings to simulate Wi-Fi freeze.
	go func() {
		br := bufio.NewReader(serverConn)
		bw := bufio.NewWriter(serverConn)
		msg, err := DecodeMessage(br)
		if err != nil || msg.Type != TypeHello {
			return
		}
		_ = EncodeMessage(bw, Message{Type: TypeReady, Width: 1920, Height: 1080, OS: "darwin"})
		_ = bw.Flush()
		// Drain incoming frames silently without replying pong.
		for {
			if _, err := DecodeMessage(br); err != nil {
				return
			}
		}
	}()

	disconnected := make(chan error, 1)
	cl, err := AttachStream(ctx, clientConn, nil, nil, StreamOptions{
		Caller:            "Test",
		HeartbeatInterval: 40 * time.Millisecond,
		HeartbeatTimeout:  160 * time.Millisecond,
		OnDisconnect: func(err error) {
			disconnected <- err
		},
	})
	if err != nil {
		t.Fatalf("AttachStream: %v", err)
	}
	defer cl.Close()

	select {
	case err := <-disconnected:
		if !errors.Is(err, ErrHeartbeatTimeout) {
			t.Fatalf("expected ErrHeartbeatTimeout, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat timeout did not fire")
	}
}
