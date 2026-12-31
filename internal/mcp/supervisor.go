package mcp

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxAuditEntries       = 200
	maxAuditFileBytes     = 2 << 20 // 2 MiB rolling cap
	csrfHeaderName        = "X-Linzhuo-CSRF"
	defaultAuditFileName  = "mcp-audit.jsonl"
)

// AuditEntry records one sanitized MCP tool or local human operator action.
type AuditEntry struct {
	Timestamp string `json:"timestamp"`
	Actor     string `json:"actor"` // "agent" or "human"
	Action    string `json:"action"`
	Summary   string `json:"summary,omitempty"`
	Outcome   string `json:"outcome"` // "ok", "blocked", "error"
	BlockedBy string `json:"blockedBy,omitempty"`
	Duration  int64  `json:"durationMs,omitempty"`
}

// SupervisorState is the JSON snapshot served by GET /api/state.
type SupervisorState struct {
	Paused          bool          `json:"paused"`
	PausedReason    string        `json:"pausedReason,omitempty"`
	PausedAt        string        `json:"pausedAt,omitempty"`
	ReadOnly        bool          `json:"readOnly"`
	AllowlistActive bool          `json:"allowlistActive"`
	Connected       bool          `json:"connected"`
	Device          *PublicDevice `json:"device,omitempty"`
	Capabilities    *Capabilities `json:"capabilities,omitempty"`
	HasFrame        bool          `json:"hasFrame"`
	FrameWidth      int           `json:"frameWidth,omitempty"`
	FrameHeight     int           `json:"frameHeight,omitempty"`
	FrameUpdatedAt  string        `json:"frameUpdatedAt,omitempty"`
	MonitorURL      string        `json:"monitorUrl"`
	AuditLog        []AuditEntry  `json:"auditLog"`
}

// SupervisorConfig configures the local human supervision & takeover monitor.
type SupervisorConfig struct {
	ListenAddr      string
	StartPaused     bool
	ReadOnly        bool
	AllowlistActive bool
	AuditLogPath    string
	Redactor        *SecretRedactor
	OnPause         func(ctx context.Context)
	OnDisconnect    func(ctx context.Context)
}

// Supervisor hosts the loopback-only human takeover web monitor and enforces
// live pause/resume/disconnect controls across all MCP tool calls.
type Supervisor struct {
	server       *http.Server
	listener     net.Listener
	addr         string
	origin       string
	csrf         string
	auditLogPath string
	redactor     *SecretRedactor

	onPause      func(ctx context.Context)
	onDisconnect func(ctx context.Context)

	mu              sync.RWMutex
	paused          bool
	pausedReason    string
	pausedAt        time.Time
	readOnly        bool
	allowlistActive bool
	connected       bool
	device          *PublicDevice
	capabilities    *Capabilities
	frameBytes      []byte
	frameMime       string
	frameWidth      int
	frameHeight     int
	frameAt         time.Time
	audit           []AuditEntry
	closed          bool
}

// StartSupervisor validates a loopback listen address, generates a per-process
// CSRF token, and starts the local human monitor HTTP server.
func StartSupervisor(cfg SupervisorConfig) (*Supervisor, error) {
	listenAddr := strings.TrimSpace(cfg.ListenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	addrPort, err := netip.ParseAddrPort(listenAddr)
	if err != nil || !addrPort.Addr().IsLoopback() {
		return nil, fmt.Errorf("--monitor-addr must bind strictly to a loopback address (e.g. 127.0.0.1:0), got %q", listenAddr)
	}
	network := "tcp4"
	if addrPort.Addr().Is6() {
		network = "tcp6"
	}
	listener, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(addrPort))
	if err != nil {
		return nil, fmt.Errorf("listen local monitor on %s: %w", listenAddr, err)
	}

	csrfRaw := make([]byte, 32)
	if _, err := rand.Read(csrfRaw); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("generate monitor CSRF token: %w", err)
	}

	redactor := cfg.Redactor
	if redactor == nil {
		redactor = NewSecretRedactor()
	}

	bound := listener.Addr().String()
	s := &Supervisor{
		listener:        listener,
		addr:            bound,
		origin:          "http://" + bound,
		csrf:            hex.EncodeToString(csrfRaw),
		auditLogPath:    strings.TrimSpace(cfg.AuditLogPath),
		redactor:        redactor,
		onPause:         cfg.OnPause,
		onDisconnect:    cfg.OnDisconnect,
		paused:          cfg.StartPaused,
		readOnly:        cfg.ReadOnly,
		allowlistActive: cfg.AllowlistActive,
		audit:           make([]AuditEntry, 0, 32),
	}
	s.loadAuditFromDisk()
	if cfg.StartPaused {
		s.pausedReason = "Started in paused mode (--start-paused); click Resume in the local monitor to grant AI control"
		s.pausedAt = time.Now()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/frame", s.handleFrame)
	mux.HandleFunc("POST /api/pause", s.handlePause)
	mux.HandleFunc("POST /api/resume", s.handleResume)
	mux.HandleFunc("POST /api/disconnect", s.handleDisconnect)

	s.server = &http.Server{
		Handler:           s.wrapSecurity(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	go func() {
		_ = s.server.Serve(listener)
	}()
	return s, nil
}

// URL returns the loopback HTTP URL of the local human supervision dashboard.
func (s *Supervisor) URL() string {
	if s == nil {
		return ""
	}
	return s.origin
}

// CSRFToken returns the per-process random CSRF token required by POST /api/*
// actions. Never expose this token to MCP tool responses or the LLM.
func (s *Supervisor) CSRFToken() string {
	if s == nil {
		return ""
	}
	return s.csrf
}

// Close shuts down the local monitor server cleanly.
func (s *Supervisor) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	s.server.SetKeepAlivesEnabled(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.server.Shutdown(ctx)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		_ = s.server.Close()
		return err
	}
	return nil
}

// IsPaused reports whether the local human operator currently holds takeover
// control and blocks mutating AI agent actions.
func (s *Supervisor) IsPaused() (bool, string) {
	if s == nil {
		return false, ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.paused, s.pausedReason
}

// IsReadOnly reports whether the server is running with --read-only.
func (s *Supervisor) IsReadOnly() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readOnly
}

// Pause immediately pauses AI agent control and runs the pause callback
// (releasing any held remote keys and mouse buttons).
func (s *Supervisor) Pause(ctx context.Context, reason string) {
	if s == nil {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "Paused by local human operator (human takeover)"
	}
	s.mu.Lock()
	s.paused = true
	s.pausedReason = s.redactor.Redact(reason)
	s.pausedAt = time.Now()
	s.appendAuditLocked(AuditEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     "human",
		Action:    "pause_takeover",
		Summary:   s.pausedReason,
		Outcome:   "ok",
	})
	cb := s.onPause
	s.mu.Unlock()

	if cb != nil {
		cb(ctx)
	}
}

// Resume restores AI agent control after a local human pause.
func (s *Supervisor) Resume() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.paused = false
	s.pausedReason = ""
	s.pausedAt = time.Time{}
	s.appendAuditLocked(AuditEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     "human",
		Action:    "resume_agent",
		Summary:   "Resumed AI agent control",
		Outcome:   "ok",
	})
	s.mu.Unlock()
}

// EmergencyDisconnect pauses AI agent control and disconnects the active remote
// session immediately.
func (s *Supervisor) EmergencyDisconnect(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.paused = true
	s.pausedReason = "Disconnected and paused by local human operator"
	s.pausedAt = time.Now()
	s.connected = false
	s.device = nil
	s.capabilities = nil
	s.frameBytes = nil
	s.frameMime = ""
	s.frameWidth = 0
	s.frameHeight = 0
	s.frameAt = time.Time{}
	s.appendAuditLocked(AuditEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     "human",
		Action:    "emergency_disconnect",
		Summary:   "Disconnected active session and paused AI agent",
		Outcome:   "ok",
	})
	cb := s.onDisconnect
	s.mu.Unlock()

	if cb != nil {
		cb(ctx)
	}
}

// SetSession updates the connected device and capabilities displayed in the monitor.
func (s *Supervisor) SetSession(dev *PublicDevice, caps *Capabilities) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if dev == nil {
		s.connected = false
		s.device = nil
		s.capabilities = nil
		s.frameBytes = nil
		s.frameMime = ""
		s.frameWidth = 0
		s.frameHeight = 0
		s.frameAt = time.Time{}
		return
	}
	devCopy := *dev
	devCopy.State = "connected"
	s.connected = true
	s.device = &devCopy
	if caps != nil {
		capsCopy := *caps
		s.capabilities = &capsCopy
	} else {
		s.capabilities = nil
	}
}

// SetLatestFrame stores the latest captured screen frame for the local monitor preview.
func (s *Supervisor) SetLatestFrame(frame CapturedFrame) {
	if s == nil || len(frame.Data) == 0 {
		return
	}
	buf := make([]byte, len(frame.Data))
	copy(buf, frame.Data)
	s.mu.Lock()
	s.frameBytes = buf
	s.frameMime = frame.MimeType
	s.frameWidth = frame.Width
	s.frameHeight = frame.Height
	s.frameAt = frame.Captured
	s.mu.Unlock()
}

// RecordAudit appends a sanitized entry to the bounded in-memory audit ring.
func (s *Supervisor) RecordAudit(entry AuditEntry) {
	if s == nil {
		return
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	entry.Action = s.redactor.Redact(entry.Action)
	entry.Summary = s.redactor.Redact(entry.Summary)
	entry.BlockedBy = s.redactor.Redact(entry.BlockedBy)
	if len(entry.Summary) > 240 {
		entry.Summary = entry.Summary[:240] + "..."
	}
	s.mu.Lock()
	s.appendAuditLocked(entry)
	s.mu.Unlock()
}

func (s *Supervisor) appendAuditLocked(entry AuditEntry) {
	if len(s.audit) >= maxAuditEntries {
		copy(s.audit, s.audit[1:])
		s.audit[len(s.audit)-1] = entry
	} else {
		s.audit = append(s.audit, entry)
	}
	s.persistAuditLocked(entry)
}

func (s *Supervisor) loadAuditFromDisk() {
	if s.auditLogPath == "" {
		return
	}
	f, err := os.Open(s.auditLogPath)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16<<10), 64<<10)
	var loaded []AuditEntry
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry AuditEntry
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Action != "" {
			loaded = append(loaded, entry)
			if len(loaded) > maxAuditEntries {
				loaded = loaded[len(loaded)-maxAuditEntries:]
			}
		}
	}
	if len(loaded) > 0 {
		s.audit = loaded
	}
}

func (s *Supervisor) persistAuditLocked(entry AuditEntry) {
	if s.auditLogPath == "" {
		return
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(s.auditLogPath), 0o700); err != nil {
		return
	}
	if info, err := os.Stat(s.auditLogPath); err == nil && info.Size()+int64(len(line)) > maxAuditFileBytes {
		var buf strings.Builder
		for _, e := range s.audit {
			if raw, mErr := json.Marshal(e); mErr == nil {
				buf.Write(raw)
				buf.WriteByte('\n')
			}
		}
		tmp := s.auditLogPath + ".tmp"
		if os.WriteFile(tmp, []byte(buf.String()), 0o600) == nil {
			_ = os.Rename(tmp, s.auditLogPath)
		}
		return
	}
	f, err := os.OpenFile(s.auditLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

// DefaultAuditLogPath returns the default per-user persistent MCP audit log path.
func DefaultAuditLogPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return ""
	}
	return filepath.Join(dir, "Linzhuo", defaultAuditFileName)
}

// Snapshot returns a thread-safe copy of the current supervisor state.
func (s *Supervisor) Snapshot() SupervisorState {
	s.mu.RLock()
	defer s.mu.RUnlock()

	auditCopy := make([]AuditEntry, len(s.audit))
	copy(auditCopy, s.audit)
	var devCopy *PublicDevice
	if s.device != nil {
		d := *s.device
		devCopy = &d
	}
	var capsCopy *Capabilities
	if s.capabilities != nil {
		c := *s.capabilities
		capsCopy = &c
	}
	state := SupervisorState{
		Paused:          s.paused,
		PausedReason:    s.pausedReason,
		ReadOnly:        s.readOnly,
		AllowlistActive: s.allowlistActive,
		Connected:       s.connected,
		Device:          devCopy,
		Capabilities:    capsCopy,
		HasFrame:        len(s.frameBytes) > 0,
		FrameWidth:      s.frameWidth,
		FrameHeight:     s.frameHeight,
		MonitorURL:      s.origin,
		AuditLog:        auditCopy,
	}
	if !s.pausedAt.IsZero() {
		state.PausedAt = s.pausedAt.UTC().Format(time.RFC3339)
	}
	if !s.frameAt.IsZero() {
		state.FrameUpdatedAt = s.frameAt.UTC().Format(time.RFC3339)
	}
	return state
}

func (s *Supervisor) wrapSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data: blob:; frame-ancestors 'none'; base-uri 'none'")

		if r.Host != s.addr {
			writeSupervisorJSON(w, http.StatusForbidden, map[string]string{"error": "invalid Host header"})
			return
		}
		if r.Method == http.MethodPost {
			if origin := r.Header.Get("Origin"); origin != "" && origin != s.origin {
				writeSupervisorJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin POST rejected"})
				return
			}
			supplied := r.Header.Get(csrfHeaderName)
			if subtle.ConstantTimeCompare([]byte(supplied), []byte(s.csrf)) != 1 {
				writeSupervisorJSON(w, http.StatusForbidden, map[string]string{"error": "missing or invalid CSRF token"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Supervisor) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := strings.ReplaceAll(monitorPageHTML, "__LINZHUO_CSRF__", html.EscapeString(s.csrf))
	_, _ = w.Write([]byte(page))
}

func (s *Supervisor) handleState(w http.ResponseWriter, _ *http.Request) {
	writeSupervisorJSON(w, http.StatusOK, s.Snapshot())
}

func (s *Supervisor) handleFrame(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	data := s.frameBytes
	mimeType := s.frameMime
	s.mu.RUnlock()
	if len(data) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if mimeType == "" {
		mimeType = "image/jpeg"
	}
	w.Header().Set("Content-Type", mimeType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Supervisor) handlePause(w http.ResponseWriter, r *http.Request) {
	s.Pause(r.Context(), "Paused by local human operator (human takeover)")
	writeSupervisorJSON(w, http.StatusOK, s.Snapshot())
}

func (s *Supervisor) handleResume(w http.ResponseWriter, _ *http.Request) {
	s.Resume()
	writeSupervisorJSON(w, http.StatusOK, s.Snapshot())
}

func (s *Supervisor) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	s.EmergencyDisconnect(r.Context())
	writeSupervisorJSON(w, http.StatusOK, s.Snapshot())
}

func writeSupervisorJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const monitorPageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Linzhuo MCP · Local Human Supervision</title>
<style>
  :root {
    --bg: #0f1216; --panel: #171c23; --border: #26303d; --text: #e6edf3;
    --muted: #8b949e; --ok: #2ea043; --warn: #d29922; --danger: #f85149; --accent: #58a6ff;
  }
  * { box-sizing: border-box; }
  body { margin: 0; font: 14px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; background: var(--bg); color: var(--text); }
  header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; padding: 14px 20px; border-bottom: 1px solid var(--border); background: var(--panel); }
  .brand { font-weight: 600; font-size: 15px; display: flex; align-items: center; gap: 10px; }
  .pill { font-size: 12px; font-weight: 600; padding: 3px 10px; border-radius: 999px; letter-spacing: .04em; text-transform: uppercase; }
  .pill-active { background: rgba(46,160,67,.18); color: #56d364; border: 1px solid rgba(46,160,67,.45); }
  .pill-paused { background: rgba(210,153,34,.2); color: #e3b341; border: 1px solid rgba(210,153,34,.5); }
  .pill-ro { background: rgba(88,166,255,.16); color: #79c0ff; border: 1px solid rgba(88,166,255,.45); }
  .controls { display: flex; flex-wrap: wrap; gap: 8px; }
  button { cursor: pointer; font: inherit; font-weight: 600; border: 1px solid var(--border); border-radius: 8px; padding: 8px 14px; color: var(--text); background: #21262d; }
  button:hover { filter: brightness(1.12); }
  button.pause { background: #8a5a00; border-color: #d29922; }
  button.resume { background: #1f6f33; border-color: #2ea043; }
  button.disconnect { background: #8e1e1b; border-color: #f85149; }
  main { display: grid; grid-template-columns: minmax(320px, 1.4fr) minmax(300px, 1fr); gap: 16px; padding: 16px 20px; max-width: 1440px; margin: 0 auto; }
  @media (max-width: 960px) { main { grid-template-columns: 1fr; } }
  .card { background: var(--panel); border: 1px solid var(--border); border-radius: 10px; overflow: hidden; display: flex; flex-direction: column; }
  .card h2 { margin: 0; font-size: 13px; text-transform: uppercase; letter-spacing: .05em; color: var(--muted); padding: 10px 14px; border-bottom: 1px solid var(--border); display: flex; justify-content: space-between; }
  .frame-wrap { background: #080a0d; min-height: 320px; display: flex; align-items: center; justify-content: center; padding: 8px; }
  .frame-wrap img { max-width: 100%; max-height: 68vh; border-radius: 4px; display: none; }
  .empty { color: var(--muted); text-align: center; padding: 24px; }
  .meta { padding: 10px 14px; font-size: 12px; color: var(--muted); border-top: 1px solid var(--border); display: flex; flex-wrap: wrap; gap: 14px; }
  .audit { max-height: 68vh; overflow: auto; }
  table { width: 100%; border-collapse: collapse; font-size: 12px; }
  th, td { text-align: left; padding: 7px 10px; border-bottom: 1px solid var(--border); vertical-align: top; }
  th { position: sticky; top: 0; background: var(--panel); color: var(--muted); font-weight: 600; }
  .tag-ok { color: #56d364; } .tag-blocked { color: #e3b341; } .tag-error { color: #f85149; }
  .banner { display: none; padding: 10px 20px; background: rgba(210,153,34,.15); border-bottom: 1px solid rgba(210,153,34,.4); color: #f2cc60; font-size: 13px; }
</style>
</head>
<body>
<header>
  <div class="brand">
    <span>Linzhuo MCP · Local Supervision</span>
    <span id="status-pill" class="pill pill-active">ACTIVE</span>
    <span id="ro-pill" class="pill pill-ro" style="display:none">READ-ONLY</span>
  </div>
  <div class="controls">
    <button class="pause" id="btn-pause" onclick="postAction('/api/pause')">Pause Agent / Take Over</button>
    <button class="resume" id="btn-resume" onclick="postAction('/api/resume')">Resume Agent</button>
    <button class="disconnect" id="btn-disconnect" onclick="postAction('/api/disconnect')">Emergency Disconnect</button>
  </div>
</header>
<div id="pause-banner" class="banner"></div>
<main>
  <section class="card">
    <h2><span>Latest Captured Frame</span><span id="device-label">Disconnected</span></h2>
    <div class="frame-wrap">
      <img id="frame-img" alt="Latest remote screen frame">
      <div id="frame-empty" class="empty">No remote frame captured yet. Connect a device and call capture_screen to preview here.</div>
    </div>
    <div class="meta">
      <span id="meta-dim">Resolution: —</span>
      <span id="meta-time">Updated: —</span>
      <span id="meta-policy">Policy: Standard</span>
    </div>
  </section>
  <section class="card">
    <h2><span>Sanitized Audit Log</span><span id="audit-count">0 events</span></h2>
    <div class="audit">
      <table>
        <thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Result</th></tr></thead>
        <tbody id="audit-body"></tbody>
      </table>
    </div>
  </section>
</main>
<script>
const CSRF = "__LINZHUO_CSRF__";
let lastFrameStamp = "";

async function postAction(path) {
  try {
    const res = await fetch(path, {
      method: "POST",
      headers: { "X-Linzhuo-CSRF": CSRF }
    });
    if (res.ok) renderState(await res.json());
  } catch (_) {}
}

function renderState(s) {
  const pill = document.getElementById("status-pill");
  const banner = document.getElementById("pause-banner");
  if (s.paused) {
    pill.textContent = "PAUSED · HUMAN TAKEOVER";
    pill.className = "pill pill-paused";
    banner.textContent = s.pausedReason || "AI agent is paused by local human operator.";
    banner.style.display = "block";
  } else {
    pill.textContent = s.connected ? "ACTIVE · CONNECTED" : "ACTIVE · IDLE";
    pill.className = "pill pill-active";
    banner.style.display = "none";
  }
  document.getElementById("ro-pill").style.display = s.readOnly ? "inline-block" : "none";
  document.getElementById("device-label").textContent = s.connected && s.device
    ? (s.device.name + " (" + s.device.id + ") · " + s.device.address)
    : "Disconnected";
  document.getElementById("meta-dim").textContent = s.frameWidth && s.frameHeight
    ? ("Frame: " + s.frameWidth + "×" + s.frameHeight)
    : "Frame: —";
  document.getElementById("meta-time").textContent = s.frameUpdatedAt
    ? ("Updated: " + s.frameUpdatedAt.replace("T", " ").replace("Z", " UTC"))
    : "Updated: —";
  const policies = [];
  if (s.readOnly) policies.push("read-only");
  if (s.allowlistActive) policies.push("allowlist");
  document.getElementById("meta-policy").textContent = "Policy: " + (policies.length ? policies.join(", ") : "standard");

  const img = document.getElementById("frame-img");
  const empty = document.getElementById("frame-empty");
  if (s.hasFrame) {
    if (s.frameUpdatedAt !== lastFrameStamp) {
      lastFrameStamp = s.frameUpdatedAt || String(Date.now());
      img.src = "/api/frame?t=" + encodeURIComponent(lastFrameStamp);
    }
    img.style.display = "block";
    empty.style.display = "none";
  } else {
    img.style.display = "none";
    empty.style.display = "block";
    lastFrameStamp = "";
  }

  const list = (s.auditLog || []).slice().reverse();
  document.getElementById("audit-count").textContent = list.length + " events";
  const tbody = document.getElementById("audit-body");
  tbody.innerHTML = "";
  for (const e of list) {
    const tr = document.createElement("tr");
    const ts = (e.timestamp || "").slice(11, 19);
    const cls = e.outcome === "ok" ? "tag-ok" : (e.outcome === "blocked" ? "tag-blocked" : "tag-error");
    const detail = e.summary ? (e.action + " — " + e.summary) : e.action;
    const outcomeText = e.blockedBy ? (e.outcome + " (" + e.blockedBy + ")") : e.outcome;
    tr.innerHTML = "<td></td><td></td><td></td><td class=\"" + cls + "\"></td>";
    tr.children[0].textContent = ts;
    tr.children[1].textContent = e.actor || "";
    tr.children[2].textContent = detail;
    tr.children[3].textContent = outcomeText;
    tbody.appendChild(tr);
  }
}

async function poll() {
  try {
    const res = await fetch("/api/state");
    if (res.ok) renderState(await res.json());
  } catch (_) {}
}
poll();
setInterval(poll, 1200);
</script>
</body>
</html>
`
