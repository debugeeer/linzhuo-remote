package kvm

import (
	"encoding/json"
	"math"
	"strings"
	"time"
)

const (
	// DefaultEdgeDelayMs prevents accidental crossings when bumping screen corners.
	DefaultEdgeDelayMs = 50

	// TripleEscWindow is the maximum span for 3 Escape presses to trigger emergency return.
	TripleEscWindow = 900 * time.Millisecond

	// ReturnOvershootThreshold is the pixel pushback needed on a remote return edge.
	ReturnOvershootThreshold = 6

	// EntryInsetPixels places the cursor slightly inside the target screen on entry.
	EntryInsetPixels = 6

	// LocalReturnInsetPixels places the local cursor safely off the border after return.
	LocalReturnInsetPixels = 10

	// RecrossCooldown prevents immediate ping-pong re-entry right after returning.
	RecrossCooldown = 180 * time.Millisecond
)

// Mode represents whether local input stays on this PC or routes to a remote peer.
type Mode string

const (
	ModeLocal  Mode = "local"
	ModeRemote Mode = "remote"
)

// Config holds the user-configurable Borderless KVM preferences.
// It stores ONLY safe device identifiers — never tokens, invites, or secrets.
type Config struct {
	Enabled       bool            `json:"enabled"`
	Edges         map[Edge]string `json:"edges"`
	EdgeDelayMs   int             `json:"edgeDelayMs"`
	SyncClipboard bool            `json:"syncClipboard"`
}

// DefaultConfig returns the safe initial configuration (disabled by default).
func DefaultConfig() Config {
	return Config{
		Enabled:       false,
		Edges:         map[Edge]string{},
		EdgeDelayMs:   DefaultEdgeDelayMs,
		SyncClipboard: true,
	}
}

// UnmarshalJSON defaults EdgeDelayMs to 50 and SyncClipboard to true when absent.
func (c *Config) UnmarshalJSON(data []byte) error {
	type alias Config
	aux := struct {
		*alias
		EdgeDelayMs   *int  `json:"edgeDelayMs"`
		SyncClipboard *bool `json:"syncClipboard"`
	}{alias: (*alias)(c)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.EdgeDelayMs == nil {
		c.EdgeDelayMs = DefaultEdgeDelayMs
	} else {
		c.EdgeDelayMs = *aux.EdgeDelayMs
	}
	if aux.SyncClipboard == nil {
		c.SyncClipboard = true
	} else {
		c.SyncClipboard = *aux.SyncClipboard
	}
	*c = NormalizeConfig(*c)
	return nil
}

// Clone returns a deep copy of Config.
func (c Config) Clone() Config {
	edges := make(map[Edge]string, len(c.Edges))
	for k, v := range c.Edges {
		edges[k] = v
	}
	return Config{
		Enabled:       c.Enabled,
		Edges:         edges,
		EdgeDelayMs:   c.EdgeDelayMs,
		SyncClipboard: c.SyncClipboard,
	}
}

// NormalizeConfig validates edges, sanitizes device IDs, clamps EdgeDelayMs,
// and deduplicates so one device ID cannot occupy two edges simultaneously.
func NormalizeConfig(cfg Config) Config {
	out := Config{
		Enabled:       cfg.Enabled,
		Edges:         make(map[Edge]string, len(cfg.Edges)),
		EdgeDelayMs:   NormalizeEdgeDelayMs(cfg.EdgeDelayMs),
		SyncClipboard: cfg.SyncClipboard,
	}
	seenDevice := make(map[string]bool, len(cfg.Edges))
	for _, edge := range AllEdges {
		devID := SanitizeDeviceID(cfg.Edges[edge])
		if devID == "" || seenDevice[devID] {
			continue
		}
		seenDevice[devID] = true
		out.Edges[edge] = devID
	}
	return out
}

// AssignEdge updates edge -> deviceID while removing deviceID from any other edge.
func AssignEdge(cfg Config, edge Edge, deviceID string) Config {
	out := NormalizeConfig(cfg)
	if !edge.Valid() {
		return out
	}
	clean := SanitizeDeviceID(deviceID)
	if clean == "" {
		delete(out.Edges, edge)
		return out
	}
	for e, existing := range out.Edges {
		if existing == clean {
			delete(out.Edges, e)
		}
	}
	out.Edges[edge] = clean
	return out
}

// NormalizeEdgeDelayMs snaps/clamps the dwell delay to supported safe bounds.
func NormalizeEdgeDelayMs(ms int) int {
	switch {
	case ms < 0:
		return DefaultEdgeDelayMs
	case ms == 0:
		return 0
	case ms <= 25:
		return 0
	case ms <= 85:
		return 50
	default:
		return 120
	}
}

// SanitizeDeviceID normalizes a safe paired device ID and rejects URLs/tokens.
func SanitizeDeviceID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || len(s) > 64 {
		return ""
	}
	if strings.Contains(s, "://") || strings.Contains(s, "token=") {
		return ""
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return ""
		}
	}
	return s
}

// EnterAction describes a transition from Local control to a remote peer.
type EnterAction struct {
	DeviceID   string
	LocalEdge  Edge
	RemoteEdge Edge
	Ratio      float64
}

// LeaveAction describes returning control from a remote peer back to Local.
type LeaveAction struct {
	DeviceID string
	Edge     Edge
	Reason   string
}

// KeyDecision describes how the hook should handle a keyboard event in Remote mode.
type KeyDecision struct {
	Forward          bool
	SwallowLocal     bool
	EmergencyReturn  bool
	PassThroughLocal bool
	Reason           string
}

// Router is the deterministic controller-side edge-crossing & escape-hatch state machine.
type Router struct {
	cfg            Config
	mode           Mode
	activeEdge     Edge
	activeDeviceID string
	dwellEdge      Edge
	dwellStart     time.Time
	cooldownUntil  time.Time
	readyPeers     map[string]bool

	heldMods map[string]bool
	escDown  bool
	escTaps  []time.Time
}

// NewRouter creates a new KVM Router in ModeLocal.
func NewRouter(cfg Config) *Router {
	return &Router{
		cfg:        NormalizeConfig(cfg),
		mode:       ModeLocal,
		readyPeers: make(map[string]bool),
		heldMods:   make(map[string]bool),
	}
}

// Mode returns ModeLocal or ModeRemote.
func (r *Router) Mode() Mode { return r.mode }

// ActivePeer returns the currently controlled remote device ID and edge.
func (r *Router) ActivePeer() (deviceID string, edge Edge) {
	return r.activeDeviceID, r.activeEdge
}

// Config returns a copy of the active normalized configuration.
func (r *Router) Config() Config { return r.cfg.Clone() }

// UpdateConfig updates the router configuration. If KVM was disabled or the
// currently active remote peer was unassigned, it immediately snaps back to
// ModeLocal and returns the LeaveAction.
func (r *Router) UpdateConfig(cfg Config) (LeaveAction, bool) {
	r.cfg = NormalizeConfig(cfg)
	r.dwellEdge = ""
	r.dwellStart = time.Time{}

	if r.mode == ModeRemote {
		if !r.cfg.Enabled || r.cfg.Edges[r.activeEdge] != r.activeDeviceID {
			return r.ReturnToLocal("config_changed", time.Time{})
		}
	}
	return LeaveAction{}, false
}

// SetPeerReady updates whether a peer stream is connected and ready for entry.
// If the active remote peer goes offline, control snaps immediately to Local.
func (r *Router) SetPeerReady(deviceID string, ready bool, now time.Time) (LeaveAction, bool) {
	id := SanitizeDeviceID(deviceID)
	if id == "" {
		return LeaveAction{}, false
	}
	if ready {
		r.readyPeers[id] = true
		return LeaveAction{}, false
	}
	delete(r.readyPeers, id)
	if r.mode == ModeRemote && r.activeDeviceID == id {
		return r.ReturnToLocal("peer_disconnected", now)
	}
	return LeaveAction{}, false
}

// IsPeerReady reports whether deviceID is currently marked ready.
func (r *Router) IsPeerReady(deviceID string) bool {
	return r.readyPeers[SanitizeDeviceID(deviceID)]
}

// OnLocalPointer evaluates a local cursor position against configured ready edges.
// When dwell reaches EdgeDelayMs, it transitions to ModeRemote and returns EnterAction.
func (r *Router) OnLocalPointer(x, y int, bounds ScreenBounds, now time.Time) (EnterAction, bool) {
	if r.mode != ModeLocal || !r.cfg.Enabled || !bounds.Valid() {
		r.dwellEdge = ""
		r.dwellStart = time.Time{}
		return EnterAction{}, false
	}
	if !r.cooldownUntil.IsZero() && now.Before(r.cooldownUntil) {
		r.dwellEdge = ""
		r.dwellStart = time.Time{}
		return EnterAction{}, false
	}

	edge := r.detectBoundaryEdge(x, y, bounds)
	if edge == "" {
		r.dwellEdge = ""
		r.dwellStart = time.Time{}
		return EnterAction{}, false
	}

	devID := r.cfg.Edges[edge]
	if devID == "" || !r.readyPeers[devID] {
		r.dwellEdge = ""
		r.dwellStart = time.Time{}
		return EnterAction{}, false
	}

	if r.dwellEdge != edge || r.dwellStart.IsZero() {
		r.dwellEdge = edge
		r.dwellStart = now
		if r.cfg.EdgeDelayMs > 0 {
			return EnterAction{}, false
		}
	} else if r.cfg.EdgeDelayMs > 0 && now.Sub(r.dwellStart) < time.Duration(r.cfg.EdgeDelayMs)*time.Millisecond {
		return EnterAction{}, false
	}

	ratio := bounds.EdgeRatio(edge, x, y)
	r.mode = ModeRemote
	r.activeEdge = edge
	r.activeDeviceID = devID
	r.dwellEdge = ""
	r.dwellStart = time.Time{}
	r.clearEscapeTracking()

	return EnterAction{
		DeviceID:   devID,
		LocalEdge:  edge,
		RemoteEdge: OppositeEdge(edge),
		Ratio:      ratio,
	}, true
}

func (r *Router) detectBoundaryEdge(x, y int, bounds ScreenBounds) Edge {
	touches := func(e Edge) bool {
		switch e {
		case EdgeLeft:
			return x <= bounds.Left
		case EdgeRight:
			return x >= bounds.Right()
		case EdgeTop:
			return y <= bounds.Top
		case EdgeBottom:
			return y >= bounds.Bottom()
		default:
			return false
		}
	}
	// Preserve current dwelling edge at screen corners while still touching it.
	if r.dwellEdge != "" && touches(r.dwellEdge) {
		devID := r.cfg.Edges[r.dwellEdge]
		if devID != "" && r.readyPeers[devID] {
			return r.dwellEdge
		}
	}
	for _, e := range AllEdges {
		devID := r.cfg.Edges[e]
		if devID == "" || !r.readyPeers[devID] {
			continue
		}
		if touches(e) {
			return e
		}
	}
	return ""
}

// OnRemoteKey evaluates a physical key event while in ModeRemote.
// It guarantees Ctrl+Alt+Del is never swallowed and checks all emergency return
// hotkeys: Pause, Ctrl+Alt+Home, and Triple-Tap Esc (3 presses within 900ms).
func (r *Router) OnRemoteKey(code string, down bool, now time.Time) KeyDecision {
	if r.mode != ModeRemote {
		return KeyDecision{PassThroughLocal: true}
	}

	switch code {
	case "ControlLeft", "ControlRight", "AltLeft", "AltRight":
		if down {
			r.heldMods[code] = true
		} else {
			delete(r.heldMods, code)
		}
	}

	ctrlHeld := r.heldMods["ControlLeft"] || r.heldMods["ControlRight"]
	altHeld := r.heldMods["AltLeft"] || r.heldMods["AltRight"]

	// Never swallow Ctrl+Alt+Del; return to Local immediately and let OS handle SAS.
	if ctrlHeld && altHeld && code == "Delete" {
		if down {
			r.ReturnToLocal("ctrl_alt_del", now)
		}
		return KeyDecision{
			Forward:          false,
			SwallowLocal:     false,
			PassThroughLocal: true,
			EmergencyReturn:  down,
			Reason:           "ctrl_alt_del",
		}
	}

	if code == "Escape" {
		if !down {
			r.escDown = false
			return KeyDecision{Forward: true, SwallowLocal: true}
		}
		// Ignore OS key auto-repeat while Escape is continuously held down.
		if !r.escDown {
			r.escDown = true
			if r.recordEscTap(now) {
				r.ReturnToLocal("hotkey_triple_esc", now)
				return KeyDecision{
					Forward:         false,
					SwallowLocal:    true,
					EmergencyReturn: true,
					Reason:          "hotkey_triple_esc",
				}
			}
		}
		return KeyDecision{Forward: true, SwallowLocal: true}
	}

	// Non-Escape keydown breaks an in-progress triple-Esc sequence.
	if down {
		r.escTaps = r.escTaps[:0]
	}

	if down && code == "Pause" {
		r.ReturnToLocal("hotkey_pause", now)
		return KeyDecision{
			Forward:         false,
			SwallowLocal:    true,
			EmergencyReturn: true,
			Reason:          "hotkey_pause",
		}
	}

	if down && ctrlHeld && altHeld && code == "Home" {
		r.ReturnToLocal("hotkey_ctrl_alt_home", now)
		return KeyDecision{
			Forward:         false,
			SwallowLocal:    true,
			EmergencyReturn: true,
			Reason:          "hotkey_ctrl_alt_home",
		}
	}

	return KeyDecision{Forward: true, SwallowLocal: true}
}

func (r *Router) recordEscTap(now time.Time) bool {
	cutoff := now.Add(-TripleEscWindow)
	kept := r.escTaps[:0]
	for _, ts := range r.escTaps {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	r.escTaps = kept
	return len(r.escTaps) >= 3
}

// ReturnToLocal immediately resets the router back to ModeLocal.
func (r *Router) ReturnToLocal(reason string, now time.Time) (LeaveAction, bool) {
	if r.mode != ModeRemote {
		return LeaveAction{}, false
	}
	action := LeaveAction{
		DeviceID: r.activeDeviceID,
		Edge:     r.activeEdge,
		Reason:   reason,
	}
	r.mode = ModeLocal
	r.activeEdge = ""
	r.activeDeviceID = ""
	r.dwellEdge = ""
	r.dwellStart = time.Time{}
	if !now.IsZero() {
		r.cooldownUntil = now.Add(RecrossCooldown)
	}
	r.clearEscapeTracking()
	return action, true
}

// OnRemoteReturn processes a return event emitted by the active remote host
// and computes the local warp coordinate inset from the matching local edge.
func (r *Router) OnRemoteReturn(deviceID string, remoteEdge Edge, ratio float64, localBounds ScreenBounds, now time.Time) (warpX, warpY int, ok bool) {
	if r.mode != ModeRemote || r.activeDeviceID != SanitizeDeviceID(deviceID) {
		return 0, 0, false
	}
	localEdge := OppositeEdge(remoteEdge)
	if !localEdge.Valid() {
		localEdge = r.activeEdge
	}
	r.ReturnToLocal("remote_return", now)
	wx, wy := localBounds.PointForEdgeEntry(localEdge, ratio, LocalReturnInsetPixels)
	return wx, wy, true
}

func (r *Router) clearEscapeTracking() {
	clear(r.heldMods)
	r.escDown = false
	r.escTaps = r.escTaps[:0]
}

// ReturnDetector tracks cursor coordinates on the receiving host and detects
// deliberate pushback across the return edge.
type ReturnDetector struct {
	bounds     ScreenBounds
	returnEdge Edge
	curX       int
	curY       int
	overshoot  int
	active     bool
}

// Enter initializes the virtual cursor inset by EntryInsetPixels from entryEdge
// and returns the starting pixel and normalized [0, 1] coordinates.
func (d *ReturnDetector) Enter(bounds ScreenBounds, entryEdge Edge, ratio float64) (x, y int, nx, ny float64) {
	d.bounds = bounds
	d.returnEdge = entryEdge
	d.overshoot = 0
	d.active = bounds.Valid() && entryEdge.Valid()
	x, y = bounds.PointForEdgeEntry(entryEdge, ratio, EntryInsetPixels)
	d.curX, d.curY = x, y
	nx, ny = bounds.Normalized(x, y)
	return x, y, nx, ny
}

// Active reports whether a remote KVM cursor is currently inside this receiver.
func (d *ReturnDetector) Active() bool { return d.active }

// ReturnEdge returns the edge that returns control to the controller.
func (d *ReturnDetector) ReturnEdge() Edge { return d.returnEdge }

// NormalizedPosition returns the receiver cursor's current [0, 1] position.
func (d *ReturnDetector) NormalizedPosition() (float64, float64) {
	return d.bounds.Normalized(d.curX, d.curY)
}

// Leave clears the active receiving state.
func (d *ReturnDetector) Leave() {
	d.active = false
	d.overshoot = 0
}

// MoveRel advances the receiver cursor by (dx, dy), clamps to screen bounds,
// and triggers a return when overshoot against returnEdge reaches ReturnOvershootThreshold.
func (d *ReturnDetector) MoveRel(dx, dy int) (nx, ny float64, triggered bool, returnRatio float64) {
	if !d.active || !d.bounds.Valid() {
		return 0.5, 0.5, false, 0.5
	}
	rawX := d.curX + dx
	rawY := d.curY + dy

	switch d.returnEdge {
	case EdgeLeft:
		if rawX < d.bounds.Left {
			d.overshoot += d.bounds.Left - rawX
		} else if dx > 0 {
			d.overshoot = 0
		}
	case EdgeRight:
		if rawX > d.bounds.Right() {
			d.overshoot += rawX - d.bounds.Right()
		} else if dx < 0 {
			d.overshoot = 0
		}
	case EdgeTop:
		if rawY < d.bounds.Top {
			d.overshoot += d.bounds.Top - rawY
		} else if dy > 0 {
			d.overshoot = 0
		}
	case EdgeBottom:
		if rawY > d.bounds.Bottom() {
			d.overshoot += rawY - d.bounds.Bottom()
		} else if dy < 0 {
			d.overshoot = 0
		}
	}

	d.curX, d.curY = d.bounds.ClampPoint(rawX, rawY)
	nx, ny = d.bounds.Normalized(d.curX, d.curY)

	if d.overshoot >= ReturnOvershootThreshold {
		ratio := d.bounds.EdgeRatio(d.returnEdge, d.curX, d.curY)
		d.active = false
		d.overshoot = 0
		return nx, ny, true, math.Round(ratio*10000) / 10000
	}
	return nx, ny, false, 0
}
