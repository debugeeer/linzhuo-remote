package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/signaling"
)

const (
	securityAuditCapacity   = 80
	defaultAuditResultLimit = 25
	trustedPeerShortIDLen   = 12
)

var (
	reAuditURL        = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>]+`)
	reAuditSecretKV   = regexp.MustCompile(`(?i)\b(token|secret|key|password|passwd|pin|authorization|cookie|t)\s*[:=]\s*[^\s,;'"&<>]+`)
	reAuditLongHex    = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	reAuditPEMHeader  = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----`)
	reAuditMultiSpace = regexp.MustCompile(`\s+`)
)

// SecurityAuditEntry records one sanitized host or desktop security event.
// Pairing links, tokens, keys, URLs, and raw secrets are strictly redacted.
type SecurityAuditEntry struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Peer    string `json:"peer,omitempty"`
	Action  string `json:"action"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
}

// TrustedPeerSummary describes one remembered LAN controller without exposing
// raw certificates, full keys, or pairing tokens.
type TrustedPeerSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
	LastSeen string `json:"lastSeen,omitempty"`
}

// SecurityPolicySummary summarizes active inbound access and tool permissions.
type SecurityPolicySummary struct {
	Mode          string `json:"mode"`
	ViewOnly      bool   `json:"viewOnly"`
	DenyFiles     bool   `json:"denyFiles"`
	DenyLogs      bool   `json:"denyLogs"`
	DenyUpdate    bool   `json:"denyUpdate"`
	AllowTerminal bool   `json:"allowTerminal"`
	AllowTunnels  bool   `json:"allowTunnels"`
}

// SecurityOverview summarizes active remote connections, remembered trusted
// controllers, recent sanitized security audit entries, and current policy.
type SecurityOverview struct {
	ActiveScreen   int                   `json:"activeScreen"`
	ActiveTerminal int                   `json:"activeTerminal"`
	ActiveTunnels  int                   `json:"activeTunnels"`
	ActiveWebShare int                   `json:"activeWebShare"`
	ActiveKVM      int                   `json:"activeKVM"`
	ActiveTotal    int                   `json:"activeTotal"`
	TrustedPeers   []TrustedPeerSummary  `json:"trustedPeers"`
	Audit          []SecurityAuditEntry  `json:"audit"`
	PolicySummary  SecurityPolicySummary `json:"policySummary"`
	CanLockScreen  bool                  `json:"canLockScreen"`
}

// EmergencyLockdownOptions controls optional steps of EmergencyLockdownWithOptions.
type EmergencyLockdownOptions struct {
	LockScreen bool `json:"lockScreen"`
}

// EmergencyLockdownResult reports the outcome of an emergency lockdown action.
type EmergencyLockdownResult struct {
	Disconnected int    `json:"disconnected"`
	ScreenLocked bool   `json:"screenLocked"`
	LockError    string `json:"lockError,omitempty"`
}

// SanitizeAuditText strips pairing links, bearer tokens, desktop keys, URLs,
// key=value secrets, PEM blocks, long hex blobs, and control characters.
func SanitizeAuditText(raw string, maxRunes int) string {
	if raw == "" {
		return ""
	}
	s := diag.Sanitize(raw)
	s = reAuditPEMHeader.ReplaceAllString(s, "[REDACTED]")
	s = reAuditURL.ReplaceAllString(s, "[URL]")
	s = reAuditSecretKV.ReplaceAllString(s, "$1=[REDACTED]")
	s = reAuditLongHex.ReplaceAllStringFunc(s, func(m string) string {
		if len(m) >= 32 {
			return "[REDACTED]"
		}
		return m
	})
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(reAuditMultiSpace.ReplaceAllString(s, " "))
	if maxRunes > 0 {
		runes := []rune(s)
		if len(runes) > maxRunes {
			s = strings.TrimSpace(string(runes[:maxRunes]))
		}
	}
	return s
}

func shortFingerprint(fp string) string {
	clean := strings.ToLower(strings.TrimSpace(fp))
	if len(clean) > trustedPeerShortIDLen {
		return clean[:trustedPeerShortIDLen]
	}
	return clean
}

type securityAuditRing struct {
	mu      sync.Mutex
	entries []SecurityAuditEntry
	cap     int
}

func newSecurityAuditRing(capacity int) *securityAuditRing {
	if capacity <= 0 {
		capacity = securityAuditCapacity
	}
	return &securityAuditRing{
		cap:     capacity,
		entries: make([]SecurityAuditEntry, 0, capacity),
	}
}

func (r *securityAuditRing) record(entry SecurityAuditEntry) {
	if r == nil {
		return
	}
	if strings.TrimSpace(entry.Time) == "" {
		entry.Time = time.Now().UTC().Format(time.RFC3339)
	}
	entry.Kind = SanitizeAuditText(entry.Kind, 24)
	if entry.Kind == "" {
		entry.Kind = "security"
	}
	entry.Peer = SanitizeAuditText(entry.Peer, 64)
	entry.Action = SanitizeAuditText(entry.Action, 48)
	if entry.Action == "" {
		entry.Action = "event"
	}
	entry.Outcome = SanitizeAuditText(entry.Outcome, 24)
	if entry.Outcome == "" {
		entry.Outcome = "ok"
	}
	entry.Detail = SanitizeAuditText(entry.Detail, 160)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cap <= 0 {
		r.cap = securityAuditCapacity
	}
	r.entries = append(r.entries, entry)
	if len(r.entries) > r.cap {
		excess := len(r.entries) - r.cap
		r.entries = append([]SecurityAuditEntry(nil), r.entries[excess:]...)
	}
}

// recent returns entries newest-first, capped to limit (defaults to 25).
func (r *securityAuditRing) recent(limit int) []SecurityAuditEntry {
	if r == nil {
		return []SecurityAuditEntry{}
	}
	if limit <= 0 {
		limit = defaultAuditResultLimit
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.entries)
	if n == 0 {
		return []SecurityAuditEntry{}
	}
	if limit > n {
		limit = n
	}
	out := make([]SecurityAuditEntry, limit)
	for i := range limit {
		out[i] = r.entries[n-1-i]
	}
	return out
}

type peerHint struct {
	name     string
	address  string
	lastSeen time.Time
}

type peerHintStore struct {
	mu    sync.RWMutex
	items map[string]peerHint
}

func newPeerHintStore() *peerHintStore {
	return &peerHintStore{items: make(map[string]peerHint)}
}

func (s *peerHintStore) put(fingerprint, name, address string) {
	if s == nil || !validDeviceFingerprint(fingerprint) {
		return
	}
	cleanName := SanitizeAuditText(name, 64)
	cleanAddr := SanitizeAuditText(address, 64)
	s.mu.Lock()
	if s.items == nil {
		s.items = make(map[string]peerHint)
	}
	prev := s.items[fingerprint]
	if cleanName != "" {
		prev.name = cleanName
	}
	if cleanAddr != "" {
		prev.address = cleanAddr
	}
	prev.lastSeen = time.Now().UTC()
	s.items[fingerprint] = prev
	s.mu.Unlock()
}

func (s *peerHintStore) get(fingerprint string) (peerHint, bool) {
	if s == nil {
		return peerHint{}, false
	}
	s.mu.RLock()
	h, ok := s.items[fingerprint]
	s.mu.RUnlock()
	return h, ok
}

func (s *peerHintStore) remove(fingerprint string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.items, fingerprint)
	s.mu.Unlock()
}

func (s *peerHintStore) clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.items = make(map[string]peerHint)
	s.mu.Unlock()
}

type rememberedRecord struct {
	fingerprint string
	modTime     time.Time
}

func (dir rememberedDevices) list() []rememberedRecord {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(string(dir))
	if err != nil {
		return nil
	}
	out := make([]rememberedRecord, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !validDeviceFingerprint(entry.Name()) {
			continue
		}
		var modTime time.Time
		if info, infoErr := entry.Info(); infoErr == nil {
			modTime = info.ModTime().UTC()
		}
		out = append(out, rememberedRecord{
			fingerprint: entry.Name(),
			modTime:     modTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].modTime.Equal(out[j].modTime) {
			return out[i].modTime.After(out[j].modTime)
		}
		return out[i].fingerprint < out[j].fingerprint
	})
	return out
}

func (dir rememberedDevices) touch(fingerprint string) {
	if dir == "" || !validDeviceFingerprint(fingerprint) {
		return
	}
	now := time.Now()
	_ = os.Chtimes(filepath.Join(string(dir), fingerprint), now, now)
}

func validTrustedPeerQueryID(id string) (string, bool) {
	clean := strings.ToLower(strings.TrimSpace(id))
	if len(clean) < trustedPeerShortIDLen || len(clean) > 64 {
		return "", false
	}
	if strings.Trim(clean, "0123456789abcdef") != "" {
		return "", false
	}
	return clean, true
}

func (dir rememberedDevices) resolveID(id string) (string, error) {
	clean, ok := validTrustedPeerQueryID(id)
	if !ok {
		return "", errors.New("设备标识无效")
	}
	if dir == "" {
		return "", errors.New("未找到这台已授权设备")
	}
	if validDeviceFingerprint(clean) {
		if dir.contains(clean) {
			return clean, nil
		}
		return "", errors.New("未找到这台已授权设备")
	}
	matches := make([]string, 0, 2)
	for _, rec := range dir.list() {
		if strings.HasPrefix(rec.fingerprint, clean) {
			matches = append(matches, rec.fingerprint)
		}
	}
	switch len(matches) {
	case 0:
		return "", errors.New("未找到这台已授权设备")
	case 1:
		return matches[0], nil
	default:
		return "", errors.New("设备标识存在多台匹配，请提供完整标识")
	}
}

func (dir rememberedDevices) removeOne(id string) (string, error) {
	full, err := dir.resolveID(id)
	if err != nil {
		return "", err
	}
	if err := os.Remove(filepath.Join(string(dir), full)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errors.New("未找到这台已授权设备")
		}
		return "", errors.New("未能撤销该设备授权")
	}
	return full, nil
}

// Host-level security audit & lockdown helpers.

func (h *host) auditRing() *securityAuditRing {
	if h == nil {
		return nil
	}
	h.auditMu.Lock()
	defer h.auditMu.Unlock()
	if h.audit == nil {
		if h.options.securityAudit != nil {
			h.audit = h.options.securityAudit
		} else {
			h.audit = newSecurityAuditRing(securityAuditCapacity)
		}
	}
	return h.audit
}

func (h *host) hintStore() *peerHintStore {
	if h == nil {
		return nil
	}
	h.auditMu.Lock()
	defer h.auditMu.Unlock()
	if h.peerHints == nil {
		if h.options.peerHints != nil {
			h.peerHints = h.options.peerHints
		} else {
			h.peerHints = newPeerHintStore()
		}
	}
	return h.peerHints
}

func (h *host) recordSecurityAudit(entry SecurityAuditEntry) {
	if r := h.auditRing(); r != nil {
		r.record(entry)
	}
}

func (h *host) recordPeerHint(fingerprint, name, address string) {
	if store := h.hintStore(); store != nil {
		store.put(fingerprint, name, address)
	}
}

func (h *host) buildTrustedPeers() []TrustedPeerSummary {
	records := h.options.remembered.list()
	if len(records) == 0 {
		return []TrustedPeerSummary{}
	}
	var peerMap map[string]diag.PeerInfo
	if h.options.peers != nil {
		discovered := h.options.peers()
		peerMap = make(map[string]diag.PeerInfo, len(discovered))
		for _, p := range discovered {
			fp := strings.ToLower(strings.TrimSpace(p.Fingerprint))
			if fp == "" {
				fp = strings.ToLower(strings.TrimSpace(p.ID))
			}
			if fp != "" {
				peerMap[fp] = p
			}
		}
	}
	hints := h.hintStore()
	out := make([]TrustedPeerSummary, 0, len(records))
	for _, rec := range records {
		shortID := shortFingerprint(rec.fingerprint)
		name := ""
		addr := ""
		lastSeen := ""
		if !rec.modTime.IsZero() {
			lastSeen = rec.modTime.UTC().Format(time.RFC3339)
		}
		if hint, ok := hints.get(rec.fingerprint); ok {
			if hint.name != "" {
				name = hint.name
			}
			if hint.address != "" {
				addr = hint.address
			}
			if !hint.lastSeen.IsZero() && hint.lastSeen.After(rec.modTime) {
				lastSeen = hint.lastSeen.UTC().Format(time.RFC3339)
			}
		}
		if peer, ok := peerMap[rec.fingerprint]; ok {
			if strings.TrimSpace(peer.Name) != "" {
				name = SanitizeAuditText(peer.Name, 64)
			}
			if strings.TrimSpace(peer.Address) != "" {
				addr = SanitizeAuditText(peer.Address, 64)
			}
		}
		if name == "" {
			name = "已记住设备 " + shortID
		}
		out = append(out, TrustedPeerSummary{
			ID:       shortID,
			Name:     name,
			Address:  addr,
			LastSeen: lastSeen,
		})
	}
	return out
}

func (h *host) securityOverview(limit int) SecurityOverview {
	h.mu.Lock()
	activeScreen := 0
	activeWebShare := 0
	viewOnly := false
	if h.active != nil && (h.active.ctx == nil || h.active.ctx.Err() == nil) {
		if h.active.browserShare {
			activeWebShare = 1
		} else {
			activeScreen = 1
		}
		if h.active.restrictedInput {
			viewOnly = true
		}
	}
	if activeScreen == 0 && h.interactive != nil && h.interactive.reserved {
		activeScreen = 1
	}
	activeTerminal := h.activeTerminals
	activeTunnels := len(h.tunnelCancels)
	activeKVM := 0
	if h.kvmCancel != nil {
		activeKVM = 1
	}
	inp := h.input
	h.mu.Unlock()

	if !viewOnly && inp != nil {
		if checker, ok := inp.(inputAvailabilityChecker); ok && !checker.Available() {
			viewOnly = true
		}
	}
	if !viewOnly && runtime.GOOS == "darwin" {
		if _, accessOK := capture.PlatformPermissions(); !accessOK {
			viewOnly = true
		}
	}

	policy := h.options.policy.read()
	toolsPol := h.options.toolsPolicy.read()
	trusted := h.buildTrustedPeers()
	audit := h.auditRing().recent(limit)
	total := activeScreen + activeTerminal + activeTunnels + activeWebShare + activeKVM

	return SecurityOverview{
		ActiveScreen:   activeScreen,
		ActiveTerminal: activeTerminal,
		ActiveTunnels:  activeTunnels,
		ActiveWebShare: activeWebShare,
		ActiveKVM:      activeKVM,
		ActiveTotal:    total,
		TrustedPeers:   trusted,
		Audit:          audit,
		PolicySummary: SecurityPolicySummary{
			Mode:          policy.Mode,
			ViewOnly:      viewOnly,
			DenyFiles:     policy.DenyFiles,
			DenyLogs:      policy.DenyLogs,
			DenyUpdate:    policy.DenyUpdates,
			AllowTerminal: toolsPol.AllowTerminal,
			AllowTunnels:  toolsPol.AllowTunnel,
		},
		CanLockScreen: systemActionsPlatformSupported(),
	}
}

// disconnectAllSessions terminates all active inbound host sessions (screen,
// interactive broker, pending approval, grants, remote terminals, inbound TCP
// tunnels, and KVM receiver) and returns the number of active sessions severed.
func (h *host) disconnectAllSessions(ctx context.Context) int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	activeSess := h.active
	interactive := h.interactive
	pending := h.pending
	h.pending = nil
	h.grant = nil

	termStops := make([]func(), 0, len(h.terminalCancels))
	for k, fn := range h.terminalCancels {
		if fn != nil {
			termStops = append(termStops, fn)
		}
		delete(h.terminalCancels, k)
	}
	// If tests incremented activeTerminals without registering cancels, account accurately.
	extraTerminals := 0
	if len(termStops) == 0 && h.activeTerminals > 0 {
		extraTerminals = h.activeTerminals
	}

	tunStops := make([]func(), 0, len(h.tunnelCancels))
	for k, fn := range h.tunnelCancels {
		if fn != nil {
			tunStops = append(tunStops, fn)
		}
		delete(h.tunnelCancels, k)
	}

	kvmCancel := h.kvmCancel
	kvmConn := h.kvmConn
	h.kvmCancel = nil
	h.kvmConn = nil
	h.mu.Unlock()

	disconnected := 0

	if pending != nil {
		select {
		case pending.result <- approvalResult{}:
		default:
		}
	}

	if activeSess != nil {
		disconnected++
		// Clear session's automatic disconnect-lock so EmergencyLockdown controls
		// screen locking explicitly (respecting lockScreen=false and mock hooks).
		activeSess.clearDisconnectLock()
		if activeSess.cancel != nil {
			activeSess.cancel()
		}
		if activeSess.done != nil {
			waitCtx, stopWait := context.WithTimeout(ctx, 2*time.Second)
			select {
			case <-activeSess.done:
			case <-waitCtx.Done():
			}
			stopWait()
		}
		// If the session was constructed without a running goroutine (e.g. unit test),
		// ensure h.active is cleared deterministically.
		h.mu.Lock()
		if h.active == activeSess {
			h.active = nil
		}
		h.mu.Unlock()
	}

	if interactive != nil {
		if interactive.reserved {
			disconnected++
		}
		if interactive.cancel != nil {
			interactive.cancel()
		}
	}

	for _, stop := range termStops {
		disconnected++
		stop()
	}
	if extraTerminals > 0 {
		disconnected += extraTerminals
		h.mu.Lock()
		h.activeTerminals = 0
		h.mu.Unlock()
	}

	for _, stop := range tunStops {
		disconnected++
		stop()
	}

	if kvmCancel != nil {
		disconnected++
		kvmCancel()
	}
	if kvmConn != nil {
		_ = kvmConn.Close()
	}

	if h.input != nil {
		h.input.ReleaseAll()
	}
	return disconnected
}

func (h *host) revokeTrustedPeer(id string) error {
	full, err := h.options.remembered.resolveID(id)
	if err != nil {
		return err
	}
	change := &AccessChange{
		Service: h.options.policy.read().Service,
		Revoke:  full,
	}
	if _, err := h.managePolicy(change); err != nil {
		return err
	}
	h.hintStore().remove(full)
	return nil
}

func (h *host) localServiceSecurity(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	local := requestLocalAddress(r).Addr().Unmap()
	if !h.options.serviceMode || !local.IsValid() || source.Unmap() != local || !tokenEqual(bearer(r), h.invite.Token) ||
		r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
		signaling.Error(w, http.StatusForbidden, "仅限本机登记机主访问安全总览")
		return
	}
	signaling.JSON(w, http.StatusOK, h.securityOverview(defaultAuditResultLimit))
}

func (h *host) localServiceLockdown(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	local := requestLocalAddress(r).Addr().Unmap()
	if !h.options.serviceMode || !local.IsValid() || source.Unmap() != local || !tokenEqual(bearer(r), h.invite.Token) ||
		r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
		signaling.Error(w, http.StatusForbidden, "仅限本机登记机主执行紧急断开")
		return
	}
	var opts EmergencyLockdownOptions
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 512)
		_ = signaling.ReadJSON(w, r, &opts)
	}
	disconnected := h.disconnectAllSessions(r.Context())
	res := EmergencyLockdownResult{Disconnected: disconnected}
	if opts.LockScreen {
		if err := defaultLockFunc(true); err != nil {
			res.LockError = SanitizeAuditText(err.Error(), 120)
		} else {
			res.ScreenLocked = true
		}
	}
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "lockdown",
		Peer:    "local",
		Action:  "emergency_lockdown",
		Outcome: lockdownOutcome(opts.LockScreen, res.ScreenLocked, res.LockError),
		Detail:  formatLockdownAuditDetail(res.Disconnected, opts.LockScreen, res.ScreenLocked, res.LockError),
	})
	signaling.JSON(w, http.StatusOK, res)
}

func lockdownOutcome(wantLock, locked bool, lockErr string) string {
	if wantLock && (!locked || lockErr != "") {
		return "error"
	}
	return "ok"
}

func formatLockdownAuditDetail(disconnected int, wantLock, locked bool, lockErr string) string {
	if !wantLock {
		return fmt.Sprintf("断开 %d 项活跃连接（未锁屏）", disconnected)
	}
	if locked {
		return fmt.Sprintf("断开 %d 项活跃连接并锁定屏幕", disconnected)
	}
	if lockErr != "" {
		return fmt.Sprintf("断开 %d 项活跃连接，锁屏失败：%s", disconnected, lockErr)
	}
	return fmt.Sprintf("断开 %d 项活跃连接，未能锁定屏幕", disconnected)
}

// Desktop-level Security & Trust Center API.

func (d *Desktop) auditRing() *securityAuditRing {
	d.auditMu.Lock()
	defer d.auditMu.Unlock()
	if d.securityAudit == nil {
		d.securityAudit = newSecurityAuditRing(securityAuditCapacity)
	}
	return d.securityAudit
}

func (d *Desktop) hintStore() *peerHintStore {
	d.auditMu.Lock()
	defer d.auditMu.Unlock()
	if d.peerHints == nil {
		d.peerHints = newPeerHintStore()
	}
	return d.peerHints
}

// SetLockScreenFunc overrides the OS screen-lock helper used by EmergencyLockdown.
// Unit tests MUST inject a mock function so tests never lock the workstation.
func (d *Desktop) SetLockScreenFunc(fn func(serviceMode bool) error) {
	d.mu.Lock()
	d.lockScreenFn = fn
	d.mu.Unlock()
}

func (d *Desktop) invokeLockScreen(serviceMode bool) error {
	d.mu.Lock()
	fn := d.lockScreenFn
	d.mu.Unlock()
	if fn != nil {
		return fn(serviceMode)
	}
	return defaultLockFunc(serviceMode)
}

// RecordSecurityAudit appends one sanitized security event to the Desktop audit ring.
func (d *Desktop) RecordSecurityAudit(entry SecurityAuditEntry) {
	if d == nil {
		return
	}
	d.auditRing().record(entry)
}

func (d *Desktop) buildLocalTrustedPeers(remembered rememberedDevices) []TrustedPeerSummary {
	records := remembered.list()
	if len(records) == 0 {
		return []TrustedPeerSummary{}
	}
	discovered := d.discoveredDevices()
	peerMap := make(map[string]struct{ name, addr string }, len(discovered))
	for _, dev := range discovered {
		fp := strings.ToLower(strings.TrimSpace(dev.Fingerprint))
		if fp == "" {
			fp = strings.ToLower(strings.TrimSpace(dev.ID))
		}
		if fp != "" {
			peerMap[fp] = struct{ name, addr string }{
				name: SanitizeAuditText(dev.Name, 64),
				addr: SanitizeAuditText(dev.Address, 64),
			}
		}
	}
	hints := d.hintStore()
	out := make([]TrustedPeerSummary, 0, len(records))
	for _, rec := range records {
		shortID := shortFingerprint(rec.fingerprint)
		name := ""
		addr := ""
		lastSeen := ""
		if !rec.modTime.IsZero() {
			lastSeen = rec.modTime.UTC().Format(time.RFC3339)
		}
		if hint, ok := hints.get(rec.fingerprint); ok {
			if hint.name != "" {
				name = hint.name
			}
			if hint.address != "" {
				addr = hint.address
			}
			if !hint.lastSeen.IsZero() && hint.lastSeen.After(rec.modTime) {
				lastSeen = hint.lastSeen.UTC().Format(time.RFC3339)
			}
		}
		if peer, ok := peerMap[rec.fingerprint]; ok {
			if peer.name != "" {
				name = peer.name
			}
			if peer.addr != "" {
				addr = peer.addr
			}
		}
		if name == "" {
			name = "已记住设备 " + shortID
		}
		out = append(out, TrustedPeerSummary{
			ID:       shortID,
			Name:     name,
			Address:  addr,
			LastSeen: lastSeen,
		})
	}
	return out
}

// SecurityOverview returns the consolidated host security status, trusted peers,
// recent sanitized audit entries, and current access/tool policy.
func (d *Desktop) SecurityOverview(ctx context.Context) SecurityOverview {
	if ctx == nil {
		ctx = context.Background()
	}
	wsActive := 0
	d.mu.Lock()
	ws := d.webShare
	d.mu.Unlock()
	if ws != nil {
		wsActive = ws.Status().ActiveCount
	}

	_, svcRunning := d.serviceState()
	if svcRunning && !d.isServiceMode() {
		if ov, ok := d.fetchServiceSecurityOverview(ctx); ok {
			if wsActive > ov.ActiveWebShare {
				ov.ActiveTotal += wsActive - ov.ActiveWebShare
				ov.ActiveWebShare = wsActive
			}
			ov.Audit = mergeAuditEntries(ov.Audit, d.auditRing().recent(defaultAuditResultLimit), defaultAuditResultLimit)
			if ov.TrustedPeers == nil {
				ov.TrustedPeers = []TrustedPeerSummary{}
			}
			if ov.Audit == nil {
				ov.Audit = []SecurityAuditEntry{}
			}
			return ov
		}
		// Fallback when running against an older Windows service without /local-security.
		return d.fallbackServiceSecurityOverview(ctx, wsActive)
	}

	if h := d.activeHostInstance(); h != nil {
		ov := h.securityOverview(defaultAuditResultLimit)
		if wsActive > ov.ActiveWebShare {
			ov.ActiveTotal += wsActive - ov.ActiveWebShare
			ov.ActiveWebShare = wsActive
		}
		return ov
	}

	d.mu.Lock()
	policy := d.policy.read()
	toolsPol := d.toolsPolicy.read()
	remembered := d.remembered
	d.mu.Unlock()

	viewOnly := false
	if runtime.GOOS == "darwin" {
		if _, accessOK := capture.PlatformPermissions(); !accessOK {
			viewOnly = true
		}
	}

	return SecurityOverview{
		ActiveWebShare: wsActive,
		ActiveTotal:    wsActive,
		TrustedPeers:   d.buildLocalTrustedPeers(remembered),
		Audit:          d.auditRing().recent(defaultAuditResultLimit),
		PolicySummary: SecurityPolicySummary{
			Mode:          policy.Mode,
			ViewOnly:      viewOnly,
			DenyFiles:     policy.DenyFiles,
			DenyLogs:      policy.DenyLogs,
			DenyUpdate:    policy.DenyUpdates,
			AllowTerminal: toolsPol.AllowTerminal,
			AllowTunnels:  toolsPol.AllowTunnel,
		},
		CanLockScreen: systemActionsPlatformSupported(),
	}
}

func (d *Desktop) fetchServiceSecurityOverview(ctx context.Context) (SecurityOverview, bool) {
	_, _, inv, ok := LocalServiceInvite()
	if !ok {
		return SecurityOverview{}, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+inv.Authority()+"/local-security", nil)
	if err != nil {
		return SecurityOverview{}, false
	}
	req.Header.Set("Authorization", "Bearer "+inv.Token)
	client := http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DialContext:       inv.DialContext,
			TLSClientConfig:   inv.TLSConfig(),
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return SecurityOverview{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return SecurityOverview{}, false
	}
	var ov SecurityOverview
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&ov) != nil {
		return SecurityOverview{}, false
	}
	return ov, true
}

func (d *Desktop) fallbackServiceSecurityOverview(ctx context.Context, wsActive int) SecurityOverview {
	activeScreen := 0
	if snap, ok := readServiceStatusSnapshot(); ok && snap.State == "connected" {
		activeScreen = 1
	}
	report, reportErr := d.ManageAccess(ctx, nil)
	toolsPol, toolsErr := d.ManageToolsPolicy(ctx, nil)
	if toolsErr != nil {
		toolsPol = DefaultToolsPolicy()
	}
	trusted := make([]TrustedPeerSummary, 0)
	if reportErr == nil {
		for _, fp := range report.Trusted {
			if validDeviceFingerprint(fp) {
				shortID := shortFingerprint(fp)
				trusted = append(trusted, TrustedPeerSummary{
					ID:   shortID,
					Name: "已记住设备 " + shortID,
				})
			}
		}
	} else {
		d.mu.Lock()
		remembered := d.remembered
		report = d.policy.read()
		d.mu.Unlock()
		trusted = d.buildLocalTrustedPeers(remembered)
	}
	return SecurityOverview{
		ActiveScreen:   activeScreen,
		ActiveWebShare: wsActive,
		ActiveTotal:    activeScreen + wsActive,
		TrustedPeers:   trusted,
		Audit:          d.auditRing().recent(defaultAuditResultLimit),
		PolicySummary: SecurityPolicySummary{
			Mode:          report.Mode,
			DenyFiles:     report.DenyFiles,
			DenyLogs:      report.DenyLogs,
			DenyUpdate:    report.DenyUpdates,
			AllowTerminal: toolsPol.AllowTerminal,
			AllowTunnels:  toolsPol.AllowTunnel,
		},
		CanLockScreen: systemActionsPlatformSupported(),
	}
}

// RevokeTrustedPeer removes a single remembered controller identified by its
// 12-character fingerprint prefix (or full 64-character fingerprint) without
// affecting any other remembered devices.
func (d *Desktop) RevokeTrustedPeer(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanID, ok := validTrustedPeerQueryID(id)
	if !ok {
		return errors.New("设备标识无效")
	}

	_, svcRunning := d.serviceState()
	if svcRunning && !d.isServiceMode() {
		report, err := d.ManageAccess(ctx, nil)
		if err != nil {
			return err
		}
		fullMatch := ""
		matchCount := 0
		for _, fp := range report.Trusted {
			if fp == cleanID || strings.HasPrefix(fp, cleanID) {
				fullMatch = fp
				matchCount++
			}
		}
		if matchCount == 0 {
			return errors.New("未找到这台已授权设备")
		}
		if matchCount > 1 {
			return errors.New("设备标识存在多台匹配，请提供完整标识")
		}
		_, err = d.ManageAccess(ctx, &AccessChange{Service: report.Service, Revoke: fullMatch})
		if err != nil {
			return err
		}
		d.hintStore().remove(fullMatch)
		d.RecordSecurityAudit(SecurityAuditEntry{
			Kind:    "trust",
			Peer:    "local",
			Action:  "peer_revoked",
			Outcome: "ok",
			Detail:  shortFingerprint(fullMatch),
		})
		return nil
	}

	if h := d.activeHostInstance(); h != nil {
		return h.revokeTrustedPeer(cleanID)
	}

	d.mu.Lock()
	remembered := d.remembered
	policy := d.policy
	d.mu.Unlock()

	full, err := remembered.resolveID(cleanID)
	if err != nil {
		return err
	}
	if policy != nil {
		_, err = policy.manage(&AccessChange{Service: policy.read().Service, Revoke: full}, remembered)
		if err != nil {
			return err
		}
	} else {
		if _, err := remembered.removeOne(full); err != nil {
			return err
		}
	}
	d.hintStore().remove(full)
	d.RecordSecurityAudit(SecurityAuditEntry{
		Kind:    "trust",
		Peer:    "local",
		Action:  "peer_revoked",
		Outcome: "ok",
		Detail:  shortFingerprint(full),
	})
	return nil
}

// EmergencyLockdown immediately disconnects all active inbound host sessions,
// stops web-share / wireless extended display, records an audit entry, and
// locks the OS screen.
func (d *Desktop) EmergencyLockdown(ctx context.Context) EmergencyLockdownResult {
	return d.EmergencyLockdownWithOptions(ctx, EmergencyLockdownOptions{LockScreen: true})
}

// EmergencyLockdownWithOptions disconnects all active inbound host sessions and
// optionally invokes the host OS screen-lock helper.
func (d *Desktop) EmergencyLockdownWithOptions(ctx context.Context, opts EmergencyLockdownOptions) EmergencyLockdownResult {
	if ctx == nil {
		ctx = context.Background()
	}
	disconnected := 0

	// Check whether an active browser-share session exists before stopping webShare
	// so we avoid double-counting when host.active.browserShare already tracks it.
	d.mu.Lock()
	ws := d.webShare
	d.mu.Unlock()
	wsHadActive := 0
	if ws != nil {
		wsHadActive = ws.Status().ActiveCount
	}

	activeHost := d.activeHostInstance()
	hostHadBrowserShare := false
	if activeHost != nil {
		activeHost.mu.Lock()
		hostHadBrowserShare = activeHost.active != nil && activeHost.active.browserShare
		activeHost.mu.Unlock()
		disconnected += activeHost.disconnectAllSessions(ctx)
	}

	_, svcRunning := d.serviceState()
	if svcRunning && !d.isServiceMode() {
		if svcRes, ok := d.forwardServiceLockdown(ctx); ok {
			disconnected += svcRes.Disconnected
		}
	}

	if ws != nil {
		wsSt := ws.Status()
		if wsSt.Enabled || wsSt.ActiveCount > 0 {
			ws.Stop()
		}
		if wsHadActive > 0 && !hostHadBrowserShare {
			disconnected += wsHadActive
		}
	}

	result := EmergencyLockdownResult{
		Disconnected: disconnected,
	}
	if opts.LockScreen {
		if err := d.invokeLockScreen(d.isServiceMode()); err != nil {
			result.LockError = SanitizeAuditText(err.Error(), 120)
			log.Printf("[security] 紧急断开已执行 (disconnected=%d)，但锁屏失败: %s", disconnected, result.LockError)
		} else {
			result.ScreenLocked = true
		}
	}

	d.RecordSecurityAudit(SecurityAuditEntry{
		Kind:    "lockdown",
		Peer:    "local",
		Action:  "emergency_lockdown",
		Outcome: lockdownOutcome(opts.LockScreen, result.ScreenLocked, result.LockError),
		Detail:  formatLockdownAuditDetail(result.Disconnected, opts.LockScreen, result.ScreenLocked, result.LockError),
	})
	return result
}

func (d *Desktop) forwardServiceLockdown(ctx context.Context) (EmergencyLockdownResult, bool) {
	_, _, inv, ok := LocalServiceInvite()
	if !ok {
		return EmergencyLockdownResult{}, false
	}
	// Disconnect all sessions inside the unattended service without locking there;
	// the interactive GUI caller handles the single OS lock call when requested.
	body, _ := json.Marshal(EmergencyLockdownOptions{LockScreen: false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Authority()+"/local-security/lockdown", bytes.NewReader(body))
	if err != nil {
		return EmergencyLockdownResult{}, false
	}
	req.Header.Set("Authorization", "Bearer "+inv.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext:       inv.DialContext,
			TLSClientConfig:   inv.TLSConfig(),
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return EmergencyLockdownResult{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return EmergencyLockdownResult{}, false
	}
	var res EmergencyLockdownResult
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res) != nil {
		return EmergencyLockdownResult{}, false
	}
	return res, true
}

func mergeAuditEntries(a, b []SecurityAuditEntry, limit int) []SecurityAuditEntry {
	if limit <= 0 {
		limit = defaultAuditResultLimit
	}
	combined := make([]SecurityAuditEntry, 0, len(a)+len(b))
	combined = append(combined, a...)
	combined = append(combined, b...)
	if len(combined) == 0 {
		return []SecurityAuditEntry{}
	}
	sort.SliceStable(combined, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339Nano, combined[i].Time)
		tj, ej := time.Parse(time.RFC3339Nano, combined[j].Time)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.After(tj)
		}
		return combined[i].Time > combined[j].Time
	})
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined
}
