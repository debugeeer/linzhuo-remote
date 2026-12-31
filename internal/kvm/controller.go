package kvm

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lanremote/internal/pairing"
)

// ClipboardProvider abstracts reading and writing local plain-text clipboard content.
type ClipboardProvider interface {
	Read(ctx context.Context) (string, error)
	Write(ctx context.Context, text string) error
}

// ImageClipboardProvider is an optional extension interface implemented alongside
// ClipboardProvider to support bidirectional PNG image clipboard sync.
type ImageClipboardProvider interface {
	ReadImage(ctx context.Context) ([]byte, error)
	WriteImage(ctx context.Context, png []byte) error
}

// PeerLinkState describes the connection state of a configured edge peer.
type PeerLinkState string

const (
	PeerStateIdle       PeerLinkState = "idle"
	PeerStateConnecting PeerLinkState = "connecting"
	PeerStateReady      PeerLinkState = "ready"
	PeerStateOffline    PeerLinkState = "offline"
)

// PeerLinkInfo exposes non-secret live status for one configured peer.
type PeerLinkInfo struct {
	State     PeerLinkState `json:"state"`
	LastError string        `json:"lastError,omitempty"`
	OS        string        `json:"os,omitempty"`
	Screen    ScreenBounds  `json:"screen,omitempty"`
}

// ControllerStatus is a snapshot of the KVM controller's live state.
type ControllerStatus struct {
	Supported          bool                    `json:"supported"`
	Enabled            bool                    `json:"enabled"`
	Paused             bool                    `json:"paused"`
	Mode               Mode                    `json:"mode"`
	ActiveDeviceID     string                  `json:"activeDeviceId,omitempty"`
	ActiveEdge         Edge                    `json:"activeEdge,omitempty"`
	Edges              map[Edge]string         `json:"edges"`
	EdgeDelayMs        int                     `json:"edgeDelayMs"`
	SyncClipboard      bool                    `json:"syncClipboard"`
	CornerDeadZone     bool                    `json:"cornerDeadZone"`
	BlockWhileDragging bool                    `json:"blockWhileDragging"`
	RequireModifier    string                  `json:"requireModifier"`
	PeerStates         map[string]PeerLinkInfo `json:"peerStates"`
	HookActive         bool                    `json:"hookActive"`
	Error              string                  `json:"error,omitempty"`
}

// ControllerOptions configures a KVM Controller.
type ControllerOptions struct {
	CallerName           string
	ResolveInvite        func(deviceID string) (pairing.Invite, bool)
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	Clipboard            ClipboardProvider
	StartHookFn          func(HookCallbacks) (InputHook, error)
	DialPeerFn           func(ctx context.Context, deviceID string, inv pairing.Invite, opts StreamOptions) (*StreamClient, error)
	BoundsFn             func() ScreenBounds
	Supported            *bool
	Logger               *log.Logger
}

type outboundKind uint8

const (
	opEnter outboundKind = iota + 1
	opLeave
	opMoveRel
	opButton
	opWheel
	opKey
)

type outboundOp struct {
	kind       outboundKind
	deviceID   string
	remoteEdge Edge
	ratio      float64
	reason     string
	dx         int
	dy         int
	wheelDX    float64
	wheelDY    float64
	button     string
	code       string
	down       bool
}

type peerRunner struct {
	deviceID string
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}

	mu     sync.Mutex
	client *StreamClient
	info   PeerLinkInfo
}

func (p *peerRunner) currentClient() *StreamClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.client
}

func (p *peerRunner) snapshotInfo() PeerLinkInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

type hookHolder struct {
	hook InputHook
}

// Controller coordinates the edge-crossing Router, OS low-level input hooks,
// per-peer TLS 1.3 streams, and clipboard synchronization.
type Controller struct {
	opts      ControllerOptions
	supported bool

	ctx    context.Context
	cancel context.CancelFunc

	// routerMu is strictly for fast, in-memory state machine checks so Win32
	// hook callbacks never contend with network or disk I/O.
	routerMu sync.Mutex
	router   *Router

	// activeHook provides lock-free access from hook callbacks and async return
	// handlers so hook teardown can never deadlock against ctrlMu.
	activeHook atomic.Pointer[hookHolder]

	// ctrlMu guards lifecycle mutations (hook start/stop, peer runners, lastError).
	ctrlMu    sync.Mutex
	hook      InputHook
	peers     map[string]*peerRunner
	lastError string
	closed    bool

	// clipMu guards clipboard text/image dedup hashes across dispatch and async workers.
	clipMu        sync.Mutex
	lastTextHash  string
	lastImageHash string
	peerTextHash  map[string]string
	peerImageHash map[string]string
	clipImgWorker *clipboardImageWorker

	outCh        chan outboundOp
	dispatchDone chan struct{}
}

// NewController creates a Controller initially disabled with zero hooks installed.
func NewController(parentCtx context.Context, opts ControllerOptions) *Controller {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	supported := ControllerHookSupported()
	if opts.Supported != nil {
		supported = *opts.Supported
	}
	if opts.StartHookFn == nil {
		opts.StartHookFn = StartInputHook
	}
	if opts.DialPeerFn == nil {
		opts.DialPeerFn = func(ctx context.Context, _ string, inv pairing.Invite, sOpts StreamOptions) (*StreamClient, error) {
			return DialStream(ctx, inv, sOpts)
		}
	}
	if opts.BoundsFn == nil {
		opts.BoundsFn = VirtualScreenBounds
	}

	ctx, cancel := context.WithCancel(parentCtx)
	c := &Controller{
		opts:          opts,
		supported:     supported,
		ctx:           ctx,
		cancel:        cancel,
		router:        NewRouter(DefaultConfig()),
		peers:         make(map[string]*peerRunner),
		peerTextHash:  make(map[string]string),
		peerImageHash: make(map[string]string),
		outCh:         make(chan outboundOp, 512),
		dispatchDone:  make(chan struct{}),
	}
	c.clipImgWorker = newClipboardImageWorker(ctx, c.handleImageWrite, c.handleImageSend)
	go c.dispatchLoop()
	return c
}

// Supported reports whether this platform supports running as a KVM controller.
func (c *Controller) Supported() bool { return c.supported }

// ApplyConfig reconciles hooks and peer streams with cfg.
// When cfg.Enabled is false (or no edges are assigned), zero OS hooks remain installed.
func (c *Controller) ApplyConfig(cfg Config) error {
	clean := NormalizeConfig(cfg)
	if clean.Enabled && !c.supported {
		return errors.New("borderless kvm controller is only supported on Windows and macOS")
	}

	c.ctrlMu.Lock()
	defer c.ctrlMu.Unlock()
	if c.closed {
		return errors.New("kvm controller is closed")
	}

	c.routerMu.Lock()
	leaveAct, left := c.router.UpdateConfig(clean)
	c.routerMu.Unlock()
	if left {
		c.releaseHookLocked()
		c.enqueue(outboundOp{kind: opLeave, deviceID: leaveAct.DeviceID, reason: leaveAct.Reason})
	}

	c.lastError = ""
	wantPeers := map[string]bool{}
	if clean.Enabled {
		for _, devID := range clean.Edges {
			if devID != "" {
				wantPeers[devID] = true
			}
		}
	}

	// Stop peers that are no longer configured (or when disabled).
	for devID, runner := range c.peers {
		if !wantPeers[devID] {
			runner.cancel()
			delete(c.peers, devID)
			c.routerMu.Lock()
			_, _ = c.router.SetPeerReady(devID, false, time.Now())
			c.routerMu.Unlock()
		}
	}

	// Uninstall OS hooks when disabled or when no edge target is configured.
	if !clean.Enabled || len(wantPeers) == 0 {
		if c.hook != nil {
			oldHook := c.hook
			c.hook = nil
			c.activeHook.Store(nil)
			_ = oldHook.Close()
		}
		return nil
	}

	// Install OS hooks if not yet running.
	if c.hook == nil {
		hook, err := c.opts.StartHookFn(c.hookCallbacks())
		if err != nil {
			c.lastError = err.Error()
			// Clean up any started peers if hook installation fails.
			for devID, runner := range c.peers {
				runner.cancel()
				delete(c.peers, devID)
			}
			c.routerMu.Lock()
			disabled := clean
			disabled.Enabled = false
			c.router.UpdateConfig(disabled)
			c.routerMu.Unlock()
			return err
		}
		c.hook = hook
		c.activeHook.Store(&hookHolder{hook: hook})
	}

	// Start peer runners for newly assigned devices.
	for devID := range wantPeers {
		if _, exists := c.peers[devID]; exists {
			continue
		}
		pctx, pcancel := context.WithCancel(c.ctx)
		runner := &peerRunner{
			deviceID: devID,
			ctx:      pctx,
			cancel:   pcancel,
			done:     make(chan struct{}),
			info:     PeerLinkInfo{State: PeerStateConnecting},
		}
		c.peers[devID] = runner
		go c.runPeer(runner)
	}
	return nil
}

// ForceReturn immediately returns control to Local and tells the remote peer
// to release all held keys and buttons.
func (c *Controller) ForceReturn(reason string) bool {
	if reason == "" {
		reason = "manual_return"
	}
	c.routerMu.Lock()
	leaveAct, left := c.router.ReturnToLocal(reason, time.Now())
	c.routerMu.Unlock()

	if holder := c.activeHook.Load(); holder != nil {
		bounds := c.opts.BoundsFn()
		cx, cy := bounds.Center()
		if left {
			holder.hook.WarpAndRelease(cx, cy)
		} else {
			holder.hook.SetRemote(false, 0, 0)
		}
	}

	if left {
		c.enqueue(outboundOp{kind: opLeave, deviceID: leaveAct.DeviceID, reason: leaveAct.Reason})
	}
	return left
}

// SetPaused pauses or resumes edge crossing at runtime without uninstalling
// peer links. Pausing while Remote immediately returns control to Local.
func (c *Controller) SetPaused(paused bool) bool {
	c.routerMu.Lock()
	leaveAct, left := c.router.SetPaused(paused, time.Now())
	curPaused := c.router.Paused()
	c.routerMu.Unlock()

	if left {
		if holder := c.activeHook.Load(); holder != nil {
			bounds := c.opts.BoundsFn()
			cx, cy := bounds.Center()
			holder.hook.WarpAndRelease(cx, cy)
		}
		c.enqueue(outboundOp{kind: opLeave, deviceID: leaveAct.DeviceID, reason: leaveAct.Reason})
	}
	return curPaused
}

// TogglePaused flips the runtime pause state and returns the new state.
func (c *Controller) TogglePaused() bool {
	c.routerMu.Lock()
	curPaused, leaveAct, left := c.router.TogglePaused(time.Now())
	c.routerMu.Unlock()

	if left {
		if holder := c.activeHook.Load(); holder != nil {
			bounds := c.opts.BoundsFn()
			cx, cy := bounds.Center()
			holder.hook.WarpAndRelease(cx, cy)
		}
		c.enqueue(outboundOp{kind: opLeave, deviceID: leaveAct.DeviceID, reason: leaveAct.Reason})
	}
	return curPaused
}

// Status returns a consistent, secret-free status snapshot.
func (c *Controller) Status() ControllerStatus {
	c.routerMu.Lock()
	cfg := c.router.Config()
	mode := c.router.Mode()
	paused := c.router.Paused()
	activeDev, activeEdge := c.router.ActivePeer()
	c.routerMu.Unlock()

	c.ctrlMu.Lock()
	hookActive := c.hook != nil
	lastErr := c.lastError
	peerStates := make(map[string]PeerLinkInfo, len(c.peers))
	for id, runner := range c.peers {
		peerStates[id] = runner.snapshotInfo()
	}
	c.ctrlMu.Unlock()

	return ControllerStatus{
		Supported:          c.supported,
		Enabled:            cfg.Enabled,
		Paused:             paused,
		Mode:               mode,
		ActiveDeviceID:     activeDev,
		ActiveEdge:         activeEdge,
		Edges:              cfg.Edges,
		EdgeDelayMs:        cfg.EdgeDelayMs,
		SyncClipboard:      cfg.SyncClipboard,
		CornerDeadZone:     cfg.CornerDeadZone,
		BlockWhileDragging: cfg.BlockWhileDragging,
		RequireModifier:    cfg.RequireModifier,
		PeerStates:         peerStates,
		HookActive:         hookActive,
		Error:              lastErr,
	}
}

// Close stops all peer streams, releases remote input, and uninstalls global OS hooks.
func (c *Controller) Close() {
	c.ctrlMu.Lock()
	if c.closed {
		c.ctrlMu.Unlock()
		return
	}
	c.closed = true
	hook := c.hook
	c.hook = nil
	c.activeHook.Store(nil)
	runners := make([]*peerRunner, 0, len(c.peers))
	for id, r := range c.peers {
		r.cancel()
		runners = append(runners, r)
		delete(c.peers, id)
	}
	c.ctrlMu.Unlock()

	c.routerMu.Lock()
	leaveAct, left := c.router.ReturnToLocal("shutdown", time.Now())
	c.routerMu.Unlock()

	if left {
		for _, r := range runners {
			if r.deviceID == leaveAct.DeviceID {
				if cl := r.currentClient(); cl != nil {
					_ = cl.Send(Message{Type: TypeLeave, Reason: leaveAct.Reason})
				}
			}
		}
	}

	if hook != nil {
		_ = hook.Close()
	}
	c.cancel()
	for _, r := range runners {
		<-r.done
	}
	<-c.dispatchDone
	<-c.clipImgWorker.Done()
}

func (c *Controller) releaseHookLocked() {
	if c.hook != nil {
		c.hook.SetRemote(false, 0, 0)
	}
}

func (c *Controller) hookCallbacks() HookCallbacks {
	return HookCallbacks{
		OnLocalMove: func(x, y int, bounds ScreenBounds) (bool, int, int) {
			c.routerMu.Lock()
			act, enter := c.router.OnLocalPointer(x, y, bounds, time.Now())
			c.routerMu.Unlock()
			if !enter {
				return false, 0, 0
			}
			ax, ay := bounds.Center()
			c.enqueue(outboundOp{
				kind:       opEnter,
				deviceID:   act.DeviceID,
				remoteEdge: act.RemoteEdge,
				ratio:      act.Ratio,
			})
			return true, ax, ay
		},
		OnLocalMouseButton: func(button uint8, down bool) {
			c.routerMu.Lock()
			c.router.OnLocalMouseButton(button, down)
			c.routerMu.Unlock()
		},
		OnLocalKey: func(code string, down bool) bool {
			c.routerMu.Lock()
			swallow, toggled, paused := c.router.OnLocalKey(code, down, time.Now())
			c.routerMu.Unlock()
			if toggled && c.opts.Logger != nil {
				if paused {
					c.opts.Logger.Printf("[kvm] 已通过 Ctrl+Alt+P 暂停无界漫游")
				} else {
					c.opts.Logger.Printf("[kvm] 已通过 Ctrl+Alt+P 恢复无界漫游")
				}
			}
			return swallow
		},
		OnRemoteMoveRel: func(dx, dy int) {
			c.routerMu.Lock()
			devID, _ := c.router.ActivePeer()
			mode := c.router.Mode()
			c.routerMu.Unlock()
			if mode != ModeRemote || devID == "" {
				return
			}
			c.enqueue(outboundOp{kind: opMoveRel, deviceID: devID, dx: dx, dy: dy})
		},
		OnRemoteButton: func(button string, down bool) {
			c.routerMu.Lock()
			devID, _ := c.router.ActivePeer()
			mode := c.router.Mode()
			c.routerMu.Unlock()
			if mode != ModeRemote || devID == "" {
				return
			}
			c.enqueue(outboundOp{kind: opButton, deviceID: devID, button: button, down: down})
		},
		OnRemoteWheel: func(dx, dy float64) {
			c.routerMu.Lock()
			devID, _ := c.router.ActivePeer()
			mode := c.router.Mode()
			c.routerMu.Unlock()
			if mode != ModeRemote || devID == "" {
				return
			}
			c.enqueue(outboundOp{kind: opWheel, deviceID: devID, wheelDX: dx, wheelDY: dy})
		},
		OnRemoteKey: func(code string, down bool) bool {
			c.routerMu.Lock()
			devID, _ := c.router.ActivePeer()
			decision := c.router.OnRemoteKey(code, down, time.Now())
			c.routerMu.Unlock()

			if decision.EmergencyReturn {
				if holder := c.activeHook.Load(); holder != nil {
					holder.hook.SetRemote(false, 0, 0)
				}
				if devID != "" {
					c.enqueue(outboundOp{kind: opLeave, deviceID: devID, reason: decision.Reason})
				}
				return !decision.PassThroughLocal
			}
			if decision.Forward && devID != "" {
				c.enqueue(outboundOp{kind: opKey, deviceID: devID, code: code, down: down})
			}
			return decision.SwallowLocal
		},
	}
}

func (c *Controller) enqueue(op outboundOp) {
	select {
	case c.outCh <- op:
	default:
		// Never block a Win32 low-level hook callback; drop stale moves if saturated.
		if op.kind == opMoveRel {
			return
		}
		select {
		case <-c.outCh:
		default:
		}
		select {
		case c.outCh <- op:
		default:
		}
	}
}

func (c *Controller) peerClient(deviceID string) *StreamClient {
	c.ctrlMu.Lock()
	runner := c.peers[deviceID]
	c.ctrlMu.Unlock()
	if runner == nil {
		return nil
	}
	return runner.currentClient()
}

func (c *Controller) dispatchLoop() {
	defer close(c.dispatchDone)
	for {
		select {
		case <-c.ctx.Done():
			return
		case op := <-c.outCh:
			// Coalesce consecutive move_rel deltas to the same peer so fast 1000 Hz mice
			// stay zero-lag without building up a queue.
			if op.kind == opMoveRel {
			coalesce:
				for {
					select {
					case next := <-c.outCh:
						if next.kind == opMoveRel && next.deviceID == op.deviceID {
							op.dx += next.dx
							op.dy += next.dy
							continue
						}
						c.sendOutboundOp(op)
						op = next
						if op.kind != opMoveRel {
							break coalesce
						}
					default:
						break coalesce
					}
				}
			}
			c.sendOutboundOp(op)
		}
	}
}

func (c *Controller) sendOutboundOp(op outboundOp) {
	cl := c.peerClient(op.deviceID)
	if cl == nil {
		return
	}

	switch op.kind {
	case opEnter:
		c.routerMu.Lock()
		syncClip := c.router.Config().SyncClipboard
		c.routerMu.Unlock()

		var (
			clipText    string
			textChanged bool
			observedTxt string
		)
		if syncClip && c.opts.Clipboard != nil {
			rctx, cancel := context.WithTimeout(c.ctx, 180*time.Millisecond)
			if raw, err := c.opts.Clipboard.Read(rctx); err == nil {
				if clean, serr := SanitizeClipboardText(raw); serr == nil {
					observedTxt = clean
				}
			}
			cancel()
			clipText, textChanged = c.prepareOutboundText(op.deviceID, observedTxt)
		}
		_ = cl.Send(Message{
			Type:            TypeEnter,
			Edge:            op.remoteEdge,
			Ratio:           op.ratio,
			ClipboardText:   clipText,
			NoClipboardSync: !syncClip,
		})
		if syncClip && !textChanged && cl.SupportsClipboardImage() {
			if _, ok := c.imageClipboard(); ok {
				c.clipImgWorker.enqueueSend(imageSendJob{
					deviceID:  op.deviceID,
					client:    cl,
					textEmpty: observedTxt == "",
				})
			}
		}
	case opLeave:
		c.routerMu.Lock()
		syncClip := c.router.Config().SyncClipboard
		c.routerMu.Unlock()
		_ = cl.Send(Message{
			Type:            TypeLeave,
			Reason:          op.reason,
			NoClipboardSync: !syncClip,
		})
	case opMoveRel:
		_ = cl.Send(Message{Type: TypeMoveRel, DX: float64(op.dx), DY: float64(op.dy)})
	case opButton:
		_ = cl.Send(Message{Type: TypeButton, Button: op.button, Down: op.down})
	case opWheel:
		_ = cl.Send(Message{Type: TypeWheel, DX: op.wheelDX, DY: op.wheelDY})
	case opKey:
		_ = cl.Send(Message{Type: TypeKey, Code: op.code, Down: op.down})
	}
}

func (c *Controller) runPeer(runner *peerRunner) {
	defer close(runner.done)
	backoff := time.Second
	const maxBackoff = 8 * time.Second

	for {
		if runner.ctx.Err() != nil {
			return
		}

		if c.opts.ResolveInvite == nil {
			c.setPeerInfo(runner, PeerLinkInfo{State: PeerStateOffline, LastError: "invite resolver unavailable"})
			if !sleepCtx(runner.ctx, backoff) {
				return
			}
			continue
		}

		inv, ok := c.opts.ResolveInvite(runner.deviceID)
		if !ok {
			c.setPeerInfo(runner, PeerLinkInfo{State: PeerStateOffline, LastError: "device is not paired"})
			if !sleepCtx(runner.ctx, backoff) {
				return
			}
			if backoff < maxBackoff {
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		c.setPeerInfo(runner, PeerLinkInfo{State: PeerStateConnecting})
		streamOpts := StreamOptions{
			Caller:               c.opts.CallerName,
			GetClientCertificate: c.opts.GetClientCertificate,
			OnReturn: func(msg Message) {
				c.handlePeerReturn(runner.deviceID, msg)
			},
			OnClipboard: func(text string) {
				c.handlePeerClipboard(runner.deviceID, text)
			},
			OnClipboardImage: func(msg Message) {
				c.handlePeerClipboardImage(runner.deviceID, msg)
			},
			OnDisconnect: func(err error) {
				c.handlePeerDisconnect(runner, err)
			},
		}

		cl, err := c.opts.DialPeerFn(runner.ctx, runner.deviceID, inv, streamOpts)
		if err != nil {
			if runner.ctx.Err() != nil {
				return
			}
			c.setPeerInfo(runner, PeerLinkInfo{State: PeerStateOffline, LastError: err.Error()})
			if !sleepCtx(runner.ctx, backoff) {
				return
			}
			if backoff < maxBackoff {
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		// Connected successfully: reset backoff and mark ready.
		backoff = time.Second
		runner.mu.Lock()
		runner.client = cl
		runner.info = PeerLinkInfo{
			State:  PeerStateReady,
			OS:     cl.RemoteOS(),
			Screen: cl.RemoteScreen(),
		}
		runner.mu.Unlock()

		c.routerMu.Lock()
		_, _ = c.router.SetPeerReady(runner.deviceID, true, time.Now())
		c.routerMu.Unlock()

		select {
		case <-runner.ctx.Done():
			_ = cl.Close()
			<-cl.Done()
			return
		case <-cl.Done():
		}

		runner.mu.Lock()
		if runner.client == cl {
			runner.client = nil
		}
		runner.mu.Unlock()

		if runner.ctx.Err() != nil {
			return
		}
		if !sleepCtx(runner.ctx, backoff) {
			return
		}
		if backoff < maxBackoff {
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

func (c *Controller) setPeerInfo(runner *peerRunner, info PeerLinkInfo) {
	runner.mu.Lock()
	runner.info = info
	runner.mu.Unlock()
}

func (c *Controller) handlePeerReturn(deviceID string, msg Message) {
	bounds := c.opts.BoundsFn()
	c.routerMu.Lock()
	wx, wy, ok := c.router.OnRemoteReturn(deviceID, msg.Edge, msg.Ratio, bounds, time.Now())
	syncClip := c.router.Config().SyncClipboard
	c.routerMu.Unlock()

	if !ok {
		return
	}
	if holder := c.activeHook.Load(); holder != nil {
		holder.hook.WarpAndRelease(wx, wy)
	}

	if syncClip {
		if msg.ClipboardText != "" {
			c.handlePeerClipboard(deviceID, msg.ClipboardText)
		}
		if msg.ClipboardImage != "" {
			c.handlePeerClipboardImage(deviceID, msg)
		}
	}
}

func (c *Controller) imageClipboard() (ImageClipboardProvider, bool) {
	if c.opts.Clipboard == nil {
		return nil, false
	}
	img, ok := c.opts.Clipboard.(ImageClipboardProvider)
	return img, ok
}

func (c *Controller) prepareOutboundText(deviceID, cleanText string) (toSend string, textChanged bool) {
	c.clipMu.Lock()
	defer c.clipMu.Unlock()

	if cleanText == "" {
		c.lastTextHash = ""
		return "", false
	}

	h := hashClipboardText(cleanText)
	localChanged := h != c.lastTextHash
	peerChanged := h != c.peerTextHash[deviceID]

	if localChanged {
		c.lastTextHash = h
		c.lastImageHash = ""
	}
	if peerChanged {
		c.peerTextHash[deviceID] = h
		delete(c.peerImageHash, deviceID)
		return cleanText, true
	}
	return "", false
}

func (c *Controller) handlePeerClipboard(deviceID, text string) {
	if text == "" || c.opts.Clipboard == nil {
		return
	}
	c.routerMu.Lock()
	syncClip := c.router.Config().SyncClipboard
	c.routerMu.Unlock()
	if !syncClip {
		return
	}
	clean, err := SanitizeClipboardText(text)
	if err != nil || clean == "" {
		return
	}
	h := hashClipboardText(clean)
	c.clipMu.Lock()
	if h == c.lastTextHash {
		if deviceID != "" {
			c.peerTextHash[deviceID] = h
		}
		c.clipMu.Unlock()
		return
	}
	c.lastTextHash = h
	c.lastImageHash = ""
	if deviceID != "" {
		c.peerTextHash[deviceID] = h
		delete(c.peerImageHash, deviceID)
	}
	c.clipMu.Unlock()

	go func() {
		wctx, cancel := context.WithTimeout(c.ctx, 400*time.Millisecond)
		defer cancel()
		if err := c.opts.Clipboard.Write(wctx, clean); err != nil {
			c.clipMu.Lock()
			if c.lastTextHash == h {
				c.lastTextHash = ""
			}
			if deviceID != "" && c.peerTextHash[deviceID] == h {
				delete(c.peerTextHash, deviceID)
			}
			c.clipMu.Unlock()
		}
	}()
}

func (c *Controller) handlePeerClipboardImage(deviceID string, msg Message) {
	if msg.ClipboardImage == "" {
		return
	}
	c.routerMu.Lock()
	syncClip := c.router.Config().SyncClipboard
	c.routerMu.Unlock()
	if !syncClip {
		return
	}
	if _, ok := c.imageClipboard(); !ok {
		return
	}
	c.clipImgWorker.enqueueWrite(imageWriteJob{
		b64:      msg.ClipboardImage,
		hash:     msg.ClipboardImageHash,
		deviceID: deviceID,
	})
}

func (c *Controller) handleImageWrite(ctx context.Context, job imageWriteJob) {
	c.routerMu.Lock()
	syncClip := c.router.Config().SyncClipboard
	c.routerMu.Unlock()
	if !syncClip || ctx.Err() != nil {
		return
	}
	imgClip, ok := c.imageClipboard()
	if !ok {
		return
	}
	raw, imgHash, err := DecodeAndValidateClipboardPNG(job.b64)
	if err != nil {
		return
	}
	if job.hash != "" && !strings.EqualFold(job.hash, imgHash) {
		return
	}

	c.clipMu.Lock()
	if imgHash == c.lastImageHash {
		if job.deviceID != "" {
			c.peerImageHash[job.deviceID] = imgHash
		}
		c.clipMu.Unlock()
		return
	}
	c.clipMu.Unlock()

	if err := imgClip.WriteImage(ctx, raw); err != nil {
		return
	}

	c.clipMu.Lock()
	c.lastImageHash = imgHash
	c.lastTextHash = ""
	if job.deviceID != "" {
		c.peerImageHash[job.deviceID] = imgHash
		delete(c.peerTextHash, job.deviceID)
	}
	c.clipMu.Unlock()
}

func (c *Controller) handleImageSend(ctx context.Context, job imageSendJob) {
	if job.client == nil || ctx.Err() != nil {
		return
	}
	c.routerMu.Lock()
	syncClip := c.router.Config().SyncClipboard
	c.routerMu.Unlock()
	if !syncClip {
		return
	}
	imgClip, ok := c.imageClipboard()
	if !ok {
		return
	}
	raw, err := imgClip.ReadImage(ctx)
	if err != nil || len(raw) == 0 || ctx.Err() != nil {
		return
	}
	b64, imgHash, err := ValidateAndEncodeClipboardPNG(raw)
	if err != nil || ctx.Err() != nil {
		return
	}

	c.clipMu.Lock()
	if imgHash == c.peerImageHash[job.deviceID] {
		c.lastImageHash = imgHash
		c.clipMu.Unlock()
		return
	}
	c.clipMu.Unlock()

	if err := job.client.Send(Message{
		Type:               TypeClipboardImage,
		ClipboardImage:     b64,
		ClipboardImageHash: imgHash,
	}); err != nil {
		return
	}

	c.clipMu.Lock()
	c.lastImageHash = imgHash
	c.peerImageHash[job.deviceID] = imgHash
	if job.textEmpty {
		c.lastTextHash = ""
		delete(c.peerTextHash, job.deviceID)
	}
	c.clipMu.Unlock()
}

func (c *Controller) handlePeerDisconnect(runner *peerRunner, err error) {
	c.clipMu.Lock()
	delete(c.peerTextHash, runner.deviceID)
	delete(c.peerImageHash, runner.deviceID)
	c.clipMu.Unlock()

	c.routerMu.Lock()
	_, forcedReturn := c.router.SetPeerReady(runner.deviceID, false, time.Now())
	c.routerMu.Unlock()

	if forcedReturn {
		bounds := c.opts.BoundsFn()
		cx, cy := bounds.Center()
		if holder := c.activeHook.Load(); holder != nil {
			holder.hook.WarpAndRelease(cx, cy)
		}
		if c.opts.Logger != nil {
			c.opts.Logger.Printf("[kvm] active peer %s disconnected; snapped control back to local", runner.deviceID)
		}
	}

	errMsg := ""
	if err != nil && !errors.Is(err, context.Canceled) {
		errMsg = err.Error()
	}
	runner.mu.Lock()
	runner.info.State = PeerStateOffline
	runner.info.LastError = errMsg
	runner.mu.Unlock()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
