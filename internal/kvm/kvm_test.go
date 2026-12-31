package kvm

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"image/color"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

type fakeReceiverInput struct {
	mu         sync.Mutex
	events     []input.Event
	releases   int
	bounds     []input.DisplayBounds
	clipboard  string
	clipWrites []string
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
	mu        sync.Mutex
	cb        HookCallbacks
	remote    bool
	anchorX   int
	anchorY   int
	lastWarpX int
	lastWarpY int
	warpCount int
	closed    bool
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

type fakeImageReceiverInput struct {
	fakeReceiverInput

	imgMu           sync.Mutex
	image           []byte
	imageReads      int
	imageWrites     [][]byte
	lastWriteCtxHas bool
	readBlock       chan struct{}
	readStarted     chan struct{}
	clearTextOnImg  bool
}

func (f *fakeImageReceiverInput) ClipboardReadImage(ctx context.Context) ([]byte, error) {
	f.imgMu.Lock()
	f.imageReads++
	started := f.readStarted
	block := f.readBlock
	f.imgMu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	f.imgMu.Lock()
	defer f.imgMu.Unlock()
	if len(f.image) == 0 {
		return nil, nil
	}
	return append([]byte(nil), f.image...), nil
}

func (f *fakeImageReceiverInput) ClipboardWriteImage(ctx context.Context, pngBytes []byte) error {
	_, hasDeadline := ctx.Deadline()
	cp := append([]byte(nil), pngBytes...)
	f.imgMu.Lock()
	f.image = cp
	f.imageWrites = append(f.imageWrites, cp)
	f.lastWriteCtxHas = hasDeadline
	clearText := f.clearTextOnImg
	f.imgMu.Unlock()

	if clearText {
		f.mu.Lock()
		f.clipboard = ""
		f.mu.Unlock()
	}
	return nil
}

func (f *fakeImageReceiverInput) ClipboardWrite(ctx context.Context, text string) error {
	if err := f.fakeReceiverInput.ClipboardWrite(ctx, text); err != nil {
		return err
	}
	f.imgMu.Lock()
	if f.clearTextOnImg {
		f.image = nil
	}
	f.imgMu.Unlock()
	return nil
}

func (f *fakeImageReceiverInput) setImage(pngBytes []byte, clearText bool) {
	f.imgMu.Lock()
	f.image = append([]byte(nil), pngBytes...)
	f.imgMu.Unlock()
	if clearText {
		f.mu.Lock()
		f.clipboard = ""
		f.mu.Unlock()
	}
}

func (f *fakeImageReceiverInput) imageSnapshot() (cur []byte, reads int, writes [][]byte, hasDeadline bool) {
	f.imgMu.Lock()
	defer f.imgMu.Unlock()
	cur = append([]byte(nil), f.image...)
	writes = make([][]byte, len(f.imageWrites))
	for i, w := range f.imageWrites {
		writes[i] = append([]byte(nil), w...)
	}
	return cur, f.imageReads, writes, f.lastWriteCtxHas
}

type fakeImageLocalClipboard struct {
	mu              sync.Mutex
	text            string
	textWrites      []string
	image           []byte
	imageReads      int
	imageWrites     [][]byte
	lastReadCtxHas  bool
	lastWriteCtxHas bool
	readBlock       chan struct{}
	readStarted     chan struct{}
	clearOtherOnSet bool
}

func (f *fakeImageLocalClipboard) Read(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, nil
}

func (f *fakeImageLocalClipboard) Write(_ context.Context, text string) error {
	f.mu.Lock()
	f.text = text
	f.textWrites = append(f.textWrites, text)
	if f.clearOtherOnSet {
		f.image = nil
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeImageLocalClipboard) ReadImage(ctx context.Context) ([]byte, error) {
	_, hasDeadline := ctx.Deadline()
	f.mu.Lock()
	f.imageReads++
	f.lastReadCtxHas = hasDeadline
	started := f.readStarted
	block := f.readBlock
	f.mu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.image) == 0 {
		return nil, nil
	}
	return append([]byte(nil), f.image...), nil
}

func (f *fakeImageLocalClipboard) WriteImage(ctx context.Context, pngBytes []byte) error {
	_, hasDeadline := ctx.Deadline()
	cp := append([]byte(nil), pngBytes...)
	f.mu.Lock()
	f.image = cp
	f.imageWrites = append(f.imageWrites, cp)
	f.lastWriteCtxHas = hasDeadline
	if f.clearOtherOnSet {
		f.text = ""
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeImageLocalClipboard) imageSnapshot() (cur []byte, reads int, writes [][]byte, readDL, writeDL bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur = append([]byte(nil), f.image...)
	writes = make([][]byte, len(f.imageWrites))
	for i, w := range f.imageWrites {
		writes[i] = append([]byte(nil), w...)
	}
	return cur, f.imageReads, writes, f.lastReadCtxHas, f.lastWriteCtxHas
}

func setupImageKVMLoopback(
	t *testing.T,
	syncClipboard bool,
	localClip *fakeImageLocalClipboard,
	remoteInput *fakeImageReceiverInput,
) (ctrl *Controller, hook *fakeHook, cleanup func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	clientConn, serverConn := net.Pipe()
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

	ctrl = NewController(ctx, ControllerOptions{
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
			opts.HeartbeatInterval = 120 * time.Millisecond
			opts.HeartbeatTimeout = 800 * time.Millisecond
			return AttachStream(dctx, clientConn, bufio.NewReader(clientConn), bufio.NewWriter(clientConn), opts)
		},
	})

	if err := ctrl.ApplyConfig(Config{
		Enabled:       true,
		Edges:         map[Edge]string{EdgeRight: "aabbccddeeff"},
		EdgeDelayMs:   0,
		SyncClipboard: syncClipboard,
	}); err != nil {
		cancel()
		t.Fatalf("ApplyConfig: %v", err)
	}

	waitForCondition(t, 2*time.Second, func() bool {
		st := ctrl.Status()
		return st.HookActive && st.PeerStates["aabbccddeeff"].State == PeerStateReady
	}, "peer ready")

	hookMu.Lock()
	hook = activeHook
	hookMu.Unlock()

	cleanup = func() {
		ctrl.Close()
		_ = clientConn.Close()
		cancel()
		<-serverDone
	}
	return ctrl, hook, cleanup
}

func TestBidirectionalPNGClipboardSyncDedupAndInstantHandoff(t *testing.T) {
	img1 := makeTestPNG(t, 8, 8, color.RGBA{R: 0x10, G: 0x60, B: 0xf0, A: 0xff})
	img2 := makeTestPNG(t, 12, 10, color.RGBA{R: 0xf0, G: 0x20, B: 0x30, A: 0xff})
	img3 := makeTestPNG(t, 10, 10, color.RGBA{R: 0x20, G: 0xd0, B: 0x40, A: 0xff})

	localGate := make(chan struct{})
	localReadStarted := make(chan struct{}, 2)
	localClip := &fakeImageLocalClipboard{
		image:           img1,
		readBlock:       localGate,
		readStarted:     localReadStarted,
		clearOtherOnSet: true,
	}
	remoteInput := &fakeImageReceiverInput{clearTextOnImg: true}

	ctrl, h, cleanup := setupImageKVMLoopback(t, true, localClip, remoteInput)
	defer cleanup()

	// 1. Cross right edge -> enter MUST arrive on Receiver IMMEDIATELY while local ReadImage is still blocked.
	enter, ax, ay := h.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
	if !enter {
		t.Fatal("expected enter crossing")
	}
	h.SetRemote(true, ax, ay)

	waitForCondition(t, 2*time.Second, func() bool {
		evs, _, _, _ := remoteInput.snapshot()
		return len(evs) >= 1 && evs[0].Type == "move"
	}, "instant enter delivery while ReadImage is blocked")

	select {
	case <-localReadStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async ReadImage to start after enter")
	}
	// Image has not arrived yet because ReadImage is blocked.
	if _, _, writes, _ := remoteInput.imageSnapshot(); len(writes) != 0 {
		t.Fatalf("expected 0 remote image writes while ReadImage is blocked, got %d", len(writes))
	}

	// Unblock local ReadImage -> PNG arrives asynchronously on Receiver.
	close(localGate)
	localClip.mu.Lock()
	localClip.readBlock = nil
	localClip.mu.Unlock()

	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _ := remoteInput.imageSnapshot()
		return len(writes) == 1 && bytes.Equal(cur, img1)
	}, "async PNG arrival on receiver")

	_, _, _, remoteWriteDL := remoteInput.imageSnapshot()
	_, _, _, localReadDL, _ := localClip.imageSnapshot()
	if !localReadDL || !remoteWriteDL {
		t.Fatalf("expected bounded context deadlines on ReadImage (%v) and WriteImage (%v)", localReadDL, remoteWriteDL)
	}

	// 2. Immediately return from Receiver -> Controller without changing Receiver clipboard.
	// Dedup MUST prevent echoing img1 back to Controller!
	h.cb.OnRemoteMoveRel(-30, 0)
	waitForCondition(t, 2*time.Second, func() bool {
		return ctrl.Status().Mode == ModeLocal && !h.isRemote()
	}, "return to local")

	time.Sleep(120 * time.Millisecond)
	if _, _, localWrites, _, _ := localClip.imageSnapshot(); len(localWrites) != 0 {
		t.Fatalf("dedup failed: expected 0 echo writes on controller, got %d", len(localWrites))
	}

	// 3. Re-enter Receiver without changing Controller clipboard -> dedup prevents redundant send!
	time.Sleep(RecrossCooldown + 25*time.Millisecond)
	enter, ax, ay = h.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
	if !enter {
		t.Fatal("expected second enter crossing")
	}
	h.SetRemote(true, ax, ay)
	time.Sleep(120 * time.Millisecond)
	if _, _, remoteWrites, _ := remoteInput.imageSnapshot(); len(remoteWrites) != 1 {
		t.Fatalf("dedup failed: expected remote image write count to stay 1, got %d", len(remoteWrites))
	}

	// 4. Copy img2 on Receiver with a blocked ClipboardReadImage -> verify return handoff is instant,
	// then unblock and verify img2 arrives asynchronously on Controller!
	remoteGate := make(chan struct{})
	remoteReadStarted := make(chan struct{}, 2)
	remoteInput.imgMu.Lock()
	remoteInput.image = img2
	remoteInput.readBlock = remoteGate
	remoteInput.readStarted = remoteReadStarted
	remoteInput.imgMu.Unlock()

	h.cb.OnRemoteMoveRel(-30, 0)
	waitForCondition(t, 2*time.Second, func() bool {
		return ctrl.Status().Mode == ModeLocal && !h.isRemote()
	}, "instant return to local while receiver ReadImage is blocked")

	select {
	case <-remoteReadStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async receiver ReadImage to start after return")
	}
	if _, _, localWrites, _, _ := localClip.imageSnapshot(); len(localWrites) != 0 {
		t.Fatalf("expected 0 controller image writes while receiver ReadImage is blocked, got %d", len(localWrites))
	}

	close(remoteGate)
	remoteInput.imgMu.Lock()
	remoteInput.readBlock = nil
	remoteInput.imgMu.Unlock()

	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _, writeDL := localClip.imageSnapshot()
		return len(writes) == 1 && bytes.Equal(cur, img2) && writeDL
	}, "async img2 arrival on controller")

	// 5. Re-enter Receiver without changing Controller clipboard -> NO echo of img2 back to Receiver!
	time.Sleep(RecrossCooldown + 25*time.Millisecond)
	enter, ax, ay = h.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
	if !enter {
		t.Fatal("expected third enter crossing")
	}
	h.SetRemote(true, ax, ay)
	time.Sleep(120 * time.Millisecond)
	if _, _, remoteWrites, _ := remoteInput.imageSnapshot(); len(remoteWrites) != 1 {
		t.Fatalf("reverse dedup failed: expected remote writes still 1, got %d", len(remoteWrites))
	}

	// 6. Copy img3 on Receiver and leave via Pause emergency hotkey (TypeLeave) -> img3 still syncs back!
	remoteInput.setImage(img3, true)
	if !h.cb.OnRemoteKey("Pause", true) {
		t.Fatal("expected Pause hotkey to be swallowed")
	}
	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _, _ := localClip.imageSnapshot()
		return len(writes) == 2 && bytes.Equal(cur, img3)
	}, "async img3 arrival on controller after Pause leave")
}

func TestSyncClipboardFalseBlocksImageReadAndWrite(t *testing.T) {
	img1 := makeTestPNG(t, 8, 8, color.RGBA{R: 0xaa, G: 0xbb, B: 0xcc, A: 0xff})
	img2 := makeTestPNG(t, 8, 8, color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff})

	localClip := &fakeImageLocalClipboard{image: img1, clearOtherOnSet: true}
	remoteInput := &fakeImageReceiverInput{image: img2, clearTextOnImg: true}

	ctrl, h, cleanup := setupImageKVMLoopback(t, false, localClip, remoteInput)
	defer cleanup()

	enter, ax, ay := h.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
	if !enter {
		t.Fatal("expected enter crossing")
	}
	h.SetRemote(true, ax, ay)

	waitForCondition(t, 2*time.Second, func() bool {
		evs, _, _, _ := remoteInput.snapshot()
		return len(evs) >= 1
	}, "remote enter delivered")

	// Return back to local.
	h.cb.OnRemoteMoveRel(-30, 0)
	waitForCondition(t, 2*time.Second, func() bool {
		return ctrl.Status().Mode == ModeLocal && !h.isRemote()
	}, "return to local")

	time.Sleep(150 * time.Millisecond)

	_, localReads, localWrites, _, _ := localClip.imageSnapshot()
	_, remoteReads, remoteWrites, _ := remoteInput.imageSnapshot()
	if localReads != 0 || len(localWrites) != 0 {
		t.Fatalf("SyncClipboard=false must never read/write local images: reads=%d writes=%d", localReads, len(localWrites))
	}
	if remoteReads != 0 || len(remoteWrites) != 0 {
		t.Fatalf("SyncClipboard=false must never read/write remote images: reads=%d writes=%d", remoteReads, len(remoteWrites))
	}
}

func TestMixedTextAndImageClipboardPrecedence(t *testing.T) {
	img1 := makeTestPNG(t, 6, 6, color.RGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xff})
	img2 := makeTestPNG(t, 8, 8, color.RGBA{R: 0x40, G: 0x50, B: 0x60, A: 0xff})
	img3 := makeTestPNG(t, 10, 10, color.RGBA{R: 0x70, G: 0x80, B: 0x90, A: 0xff})

	localClip := &fakeImageLocalClipboard{image: img1, clearOtherOnSet: true}
	remoteInput := &fakeImageReceiverInput{clearTextOnImg: true}

	ctrl, h, cleanup := setupImageKVMLoopback(t, true, localClip, remoteInput)
	defer cleanup()

	crossEnter := func() {
		t.Helper()
		enter, ax, ay := h.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
		if !enter {
			t.Fatal("expected enter crossing")
		}
		h.SetRemote(true, ax, ay)
	}
	crossReturn := func() {
		t.Helper()
		h.cb.OnRemoteMoveRel(-30, 0)
		waitForCondition(t, 2*time.Second, func() bool {
			return ctrl.Status().Mode == ModeLocal && !h.isRemote()
		}, "return to local")
	}

	// Step 1: Controller starts with screenshot img1 -> syncs img1 to Receiver.
	crossEnter()
	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _ := remoteInput.imageSnapshot()
		return len(writes) == 1 && bytes.Equal(cur, img1)
	}, "step 1 img1 sync")
	crossReturn()

	// Step 2: User copies text after img1 on Controller (even if stale img1 were still present) -> text wins!
	localClip.mu.Lock()
	localClip.text = "text-after-image"
	localClip.image = img1
	localClip.mu.Unlock()

	time.Sleep(RecrossCooldown + 25*time.Millisecond)
	crossEnter()
	waitForCondition(t, 2*time.Second, func() bool {
		_, _, clip, _ := remoteInput.snapshot()
		return clip == "text-after-image"
	}, "step 2 text sync")
	time.Sleep(100 * time.Millisecond)
	if _, _, writes, _ := remoteInput.imageSnapshot(); len(writes) != 1 {
		t.Fatalf("step 2: expected text to win without sending image, got %d remote image writes", len(writes))
	}
	crossReturn()

	// Step 3: User copies a new screenshot img2 on Controller (text unchanged in mock) -> image changed more recently so img2 syncs!
	localClip.mu.Lock()
	localClip.image = img2
	localClip.mu.Unlock()

	time.Sleep(RecrossCooldown + 25*time.Millisecond)
	crossEnter()
	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _ := remoteInput.imageSnapshot()
		return len(writes) == 2 && bytes.Equal(cur, img2)
	}, "step 3 img2 sync")

	// Step 4: User copies text on Receiver after img2 -> returning to Controller syncs text (not image)!
	remoteInput.mu.Lock()
	remoteInput.clipboard = "remote-text-wins"
	remoteInput.mu.Unlock()
	crossReturn()

	waitForCondition(t, 2*time.Second, func() bool {
		localClip.mu.Lock()
		defer localClip.mu.Unlock()
		return localClip.text == "remote-text-wins"
	}, "step 4 remote text sync")
	time.Sleep(100 * time.Millisecond)
	if _, _, writes, _, _ := localClip.imageSnapshot(); len(writes) != 0 {
		t.Fatalf("step 4: expected remote text to win without writing image, got %d local image writes", len(writes))
	}

	// Step 5: User copies screenshot img3 on Controller (clearing text as OS does) -> syncs img3.
	localClip.mu.Lock()
	localClip.text = ""
	localClip.image = img3
	localClip.mu.Unlock()

	time.Sleep(RecrossCooldown + 25*time.Millisecond)
	crossEnter()
	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _ := remoteInput.imageSnapshot()
		return len(writes) == 3 && bytes.Equal(cur, img3)
	}, "step 5 img3 sync")

	// Step 6: User copies img1 AGAIN on Receiver (same bytes as step 1, superseded by text & img3) -> syncs back!
	remoteInput.setImage(img1, true)
	crossReturn()
	waitForCondition(t, 2*time.Second, func() bool {
		cur, _, writes, _, _ := localClip.imageSnapshot()
		return len(writes) == 1 && bytes.Equal(cur, img1)
	}, "step 6 re-copied img1 sync back to controller")
}

func TestImageClipboardBackwardCompatWithLegacyPeer(t *testing.T) {
	img1 := makeTestPNG(t, 8, 8, color.RGBA{R: 0xde, G: 0xad, B: 0xbe, A: 0xff})

	t.Run("new_controller_to_legacy_receiver", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		clientConn, serverConn := net.Pipe()
		defer serverConn.Close()

		var (
			gotEnter    atomic.Bool
			gotImgFrame atomic.Bool
		)
		go func() {
			br := bufio.NewReader(serverConn)
			bw := bufio.NewWriter(serverConn)
			for {
				msg, err := DecodeMessage(br)
				if err != nil {
					return
				}
				switch msg.Type {
				case TypeHello:
					// Legacy peer replies Ready WITHOUT ClipboardImageSupported.
					_ = EncodeMessage(bw, Message{Type: TypeReady, Width: 1920, Height: 1080, OS: "windows"})
					_ = bw.Flush()
				case TypePing:
					_ = EncodeMessage(bw, Message{Type: TypePong, Seq: msg.Seq})
					_ = bw.Flush()
				case TypeEnter:
					gotEnter.Store(true)
				case TypeClipboardImage:
					gotImgFrame.Store(true)
				}
			}
		}()

		localClip := &fakeImageLocalClipboard{image: img1}
		var activeHook *fakeHook
		supported := true
		dialCount := 0
		ctrl := NewController(ctx, ControllerOptions{
			CallerName: "New-Controller",
			Supported:  &supported,
			BoundsFn:   func() ScreenBounds { return ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080} },
			Clipboard:  localClip,
			ResolveInvite: func(deviceID string) (pairing.Invite, bool) {
				return pairing.Invite{Token: "tok"}, deviceID == "aabbccddeeff"
			},
			StartHookFn: func(cb HookCallbacks) (InputHook, error) {
				activeHook = &fakeHook{cb: cb}
				return activeHook, nil
			},
			DialPeerFn: func(dctx context.Context, _ string, _ pairing.Invite, opts StreamOptions) (*StreamClient, error) {
				dialCount++
				if dialCount > 1 {
					<-dctx.Done()
					return nil, dctx.Err()
				}
				return AttachStream(dctx, clientConn, bufio.NewReader(clientConn), bufio.NewWriter(clientConn), opts)
			},
		})
		defer ctrl.Close()

		if err := ctrl.ApplyConfig(Config{
			Enabled:       true,
			Edges:         map[Edge]string{EdgeRight: "aabbccddeeff"},
			EdgeDelayMs:   0,
			SyncClipboard: true,
		}); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		waitForCondition(t, 2*time.Second, func() bool {
			return ctrl.Status().PeerStates["aabbccddeeff"].State == PeerStateReady
		}, "legacy peer ready")

		enter, ax, ay := activeHook.cb.OnLocalMove(1919, 540, ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080})
		if !enter {
			t.Fatal("expected enter")
		}
		activeHook.SetRemote(true, ax, ay)

		waitForCondition(t, 2*time.Second, gotEnter.Load, "enter delivered to legacy receiver")
		time.Sleep(120 * time.Millisecond)
		if gotImgFrame.Load() {
			t.Fatal("must not send TypeClipboardImage to legacy peer that did not advertise support")
		}
		if ctrl.Status().PeerStates["aabbccddeeff"].State != PeerStateReady {
			t.Fatalf("expected legacy peer stream to stay ready, got %+v", ctrl.Status().PeerStates["aabbccddeeff"])
		}
	})

	t.Run("legacy_controller_to_new_receiver", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		clientConn, serverConn := net.Pipe()
		remoteInput := &fakeImageReceiverInput{image: img1, clearTextOnImg: true}
		serverDone := make(chan error, 1)
		go func() {
			serverDone <- ServeStream(ctx, serverConn, nil, remoteInput, ReceiverOptions{
				BoundsFn:    func() ScreenBounds { return ScreenBounds{Left: 0, Top: 0, Width: 1920, Height: 1080} },
				OSName:      "windows",
				ReadTimeout: 2 * time.Second,
			})
		}()

		br := bufio.NewReader(clientConn)
		bw := bufio.NewWriter(clientConn)
		// Legacy hello WITHOUT ClipboardImageSupported.
		if err := EncodeMessage(bw, Message{Type: TypeHello, Caller: "Legacy", Version: ProtocolVersion}); err != nil {
			t.Fatalf("encode hello: %v", err)
		}
		_ = bw.Flush()
		ready, err := DecodeMessage(br)
		if err != nil || ready.Type != TypeReady {
			t.Fatalf("expected ready, got %+v err=%v", ready, err)
		}
		_ = EncodeMessage(bw, Message{Type: TypeEnter, Edge: EdgeLeft, Ratio: 0.5})
		_ = EncodeMessage(bw, Message{Type: TypeMoveRel, DX: -30, DY: 0})
		_ = EncodeMessage(bw, Message{Type: TypePing, Seq: 77})
		_ = bw.Flush()

		gotReturn := false
		for {
			msg, err := DecodeMessage(br)
			if err != nil {
				t.Fatalf("DecodeMessage: %v", err)
			}
			if msg.Type == TypeClipboardImage {
				t.Fatal("new receiver must not send TypeClipboardImage to legacy controller")
			}
			if msg.Type == TypeReturn {
				gotReturn = true
			}
			if msg.Type == TypePong && msg.Seq == 77 {
				break
			}
		}
		if !gotReturn {
			t.Fatal("expected TypeReturn from receiver")
		}
		_ = clientConn.Close()
		<-serverDone
	})
}

func TestImageClipboardWorkerLatestWinsAndCancelsStale(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	firstStarted := make(chan struct{}, 1)
	firstCanceled := make(chan struct{}, 1)
	var (
		mu        sync.Mutex
		completed []string
	)

	w := newClipboardImageWorker(ctx, func(opCtx context.Context, job imageWriteJob) {
		if job.hash == "h1" {
			select {
			case firstStarted <- struct{}{}:
			default:
			}
			<-opCtx.Done()
			select {
			case firstCanceled <- struct{}{}:
			default:
			}
			return
		}
		mu.Lock()
		completed = append(completed, job.hash)
		mu.Unlock()
	}, nil)

	w.enqueueWrite(imageWriteJob{hash: "h1"})
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first write job did not start")
	}

	// Burst rapid updates while h1 is blocked -> h1 gets canceled, h2..h4 coalesce, only h5 runs!
	for _, h := range []string{"h2", "h3", "h4", "h5"} {
		w.enqueueWrite(imageWriteJob{hash: h})
	}

	select {
	case <-firstCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("stale write job h1 was not canceled on newer write")
	}

	waitForCondition(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(completed) == 1 && completed[0] == "h5"
	}, "latest-wins write h5 completion")

	cancel()
	select {
	case <-w.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not exit cleanly after context cancel")
	}
}
