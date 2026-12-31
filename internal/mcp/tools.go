package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lanremote/internal/input"
	"lanremote/internal/transfer"
	"lanremote/internal/update"
)

const (
	defaultStepDelay = 20 * time.Millisecond
	defaultKeyDelay  = 8 * time.Millisecond
	maxTypeTextBytes = 16 << 10
)

// ServerConfig configures the native Go Linzhuo MCP server.
type ServerConfig struct {
	Version      string
	MonitorAddr  string
	AllowDevices []string
	StartPaused  bool
	ReadOnly     bool
	FFmpegPath   string
	AuditLogPath string
	LogOut                io.Writer
	Hub                   *HubClient
	DisableDirectFallback bool
	HubProbeCooldown      time.Duration

	// Optional dependency overrides for tests.
	Resolver  *DeviceResolver
	Dialer    Dialer
	StepDelay time.Duration
	KeyDelay  time.Duration
	NowFunc   func() time.Time
}

const defaultClientSessionKey = "default"

type boundDeviceSession struct {
	session     SessionBackend
	frameW      int
	frameH      int
	viaFallback bool
}

type clientSessionSlot struct {
	activeID string
	devices  map[string]*boundDeviceSession
}

// Server ties together the MCP stdio transport, secret-isolated device
// resolver, local human takeover supervisor, and per-client remote sessions.
type Server struct {
	cfg          ServerConfig
	redactor     *SecretRedactor
	resolver     *DeviceResolver
	hub          *HubClient
	router       *FailoverRouter
	allowDevices []string
	supervisor   *Supervisor
	dialer       Dialer
	transport    *Transport
	logOut       io.Writer
	stepDelay    time.Duration
	keyDelay     time.Duration

	mu             sync.Mutex
	clientSessions map[string]*clientSessionSlot
}

// NewServer constructs and starts the local human supervision monitor along
// with the MCP server ready to serve stdio JSON-RPC 2.0.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Version == "" {
		cfg.Version = update.BuildVersion
	}
	if cfg.LogOut == nil {
		cfg.LogOut = io.Discard
	}
	allowDevices := NormalizeAllowlist(cfg.AllowDevices)
	redactor := NewSecretRedactor()
	resolver := cfg.Resolver
	if resolver == nil {
		resolver = DefaultDeviceResolver(allowDevices, redactor)
	} else {
		if resolver.Redactor == nil {
			resolver.Redactor = redactor
		} else {
			redactor = resolver.Redactor
		}
		if len(allowDevices) > 0 && len(resolver.AllowDevices) == 0 {
			resolver.AllowDevices = allowDevices
		} else if len(allowDevices) == 0 && len(resolver.AllowDevices) > 0 {
			allowDevices = NormalizeAllowlist(resolver.AllowDevices)
		}
	}
	if cfg.Hub != nil {
		cfg.Hub.AttachRedactor(redactor)
	}

	dialer := cfg.Dialer
	if dialer == nil {
		dialer = NewWebRTCDialer(WebRTCDialerConfig{
			FFmpegPath: cfg.FFmpegPath,
			Redactor:   redactor,
			LogOut:     cfg.LogOut,
		})
	}

	stepDelay := cfg.StepDelay
	if stepDelay == 0 {
		stepDelay = defaultStepDelay
	} else if stepDelay < 0 {
		stepDelay = 0
	}
	keyDelay := cfg.KeyDelay
	if keyDelay == 0 {
		keyDelay = defaultKeyDelay
	} else if keyDelay < 0 {
		keyDelay = 0
	}

	router := NewFailoverRouter(cfg.Hub, cfg.DisableDirectFallback, cfg.HubProbeCooldown, cfg.NowFunc)
	srv := &Server{
		cfg:            cfg,
		redactor:       redactor,
		resolver:       resolver,
		hub:            cfg.Hub,
		router:         router,
		allowDevices:   allowDevices,
		dialer:         dialer,
		logOut:         cfg.LogOut,
		stepDelay:      stepDelay,
		keyDelay:       keyDelay,
		clientSessions: make(map[string]*clientSessionSlot),
	}

	supervisor, err := StartSupervisor(SupervisorConfig{
		ListenAddr:      cfg.MonitorAddr,
		StartPaused:     cfg.StartPaused,
		ReadOnly:        cfg.ReadOnly,
		AllowlistActive: srv.allowlistActive(),
		AuditLogPath:    cfg.AuditLogPath,
		Redactor:        redactor,
		OnPause:         srv.handleHumanPause,
		OnDisconnect:    srv.handleHumanDisconnect,
	})
	if err != nil {
		return nil, err
	}
	// Never allow the local monitor CSRF token to leak into MCP output or logs.
	redactor.Register(supervisor.CSRFToken())
	srv.supervisor = supervisor

	instructions := "Linzhuo native LAN remote control MCP server. Devices are referenced strictly by safe id or name from list_devices; pairing links and Bearer tokens are never exposed. If a local human operator pauses control via the supervision monitor, mutating actions are blocked until resumed."
	if cfg.Hub != nil {
		instructions = "Linzhuo native LAN remote control MCP server (Host Hub delegation mode). Devices are referenced strictly by safe id or name from list_devices; pairing links, Hub URIs, and Bearer tokens are never exposed. Both the Host Hub operator and the local supervision monitor can pause or terminate delegation at any time."
	}
	srv.transport = NewTransport(
		"linzhuo-mcp",
		cfg.Version,
		instructions,
		srv.ListTools,
		srv.CallTool,
		redactor.Redact,
		cfg.LogOut,
	)
	return srv, nil
}

// MonitorURL returns the loopback HTTP URL of the local human supervision dashboard.
func (s *Server) MonitorURL() string {
	return s.supervisor.URL()
}

// Supervisor returns the local human supervision & takeover monitor.
func (s *Server) Supervisor() *Supervisor {
	return s.supervisor
}

// Transport returns the underlying MCP JSON-RPC stdio transport.
func (s *Server) Transport() *Transport {
	return s.transport
}

// Serve runs the stdio JSON-RPC loop until in reaches EOF or ctx is canceled.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	return s.transport.Serve(ctx, in, out)
}

// Close disconnects all active remote sessions and shuts down the local monitor.
func (s *Server) Close() error {
	s.disconnectAllSlots(context.Background())
	if s.hub != nil {
		s.hub.Close()
	}
	return s.supervisor.Close()
}

func clientSlotKey(ctx context.Context) string {
	if sid := mcpSessionIDFromContext(ctx); sid != "" {
		return sid
	}
	return defaultClientSessionKey
}

// CloseClientSession closes and removes every remote device session owned by
// one logical Streamable HTTP Mcp-Session-Id without disturbing other clients.
func (s *Server) CloseClientSession(ctx context.Context, sessionID string) {
	key := strings.TrimSpace(sessionID)
	if key == "" {
		return
	}
	s.mu.Lock()
	slot := s.clientSessions[key]
	delete(s.clientSessions, key)
	var remaining SessionBackend
	for _, sl := range s.clientSessions {
		if sl != nil && sl.activeID != "" {
			if b := sl.devices[sl.activeID]; b != nil {
				remaining = b.session
				break
			}
		}
	}
	s.mu.Unlock()

	if slot != nil {
		skipHubDisc := s.router != nil && s.router.IsInOfflineCooldown()
		closeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		for _, b := range slot.devices {
			if b != nil && b.session != nil {
				if skipHubDisc {
					if hs, ok := b.session.(*HubSession); ok {
						hs.MarkDetached()
					}
				}
				_ = b.session.ReleaseAll(closeCtx)
				_ = b.session.Close(closeCtx)
			}
		}
	}
	s.syncSupervisorSession(remaining)
}

func (s *Server) syncSupervisorSession(sess SessionBackend) {
	if sess != nil {
		dev := sess.Device()
		caps := sess.Capabilities()
		s.supervisor.SetSession(&dev, &caps)
	} else {
		s.supervisor.SetSession(nil, nil)
	}
}

func (s *Server) allowlistActive() bool {
	return len(s.allowDevices) > 0 || (s.resolver != nil && s.resolver.AllowlistActive())
}

func (s *Server) handleSessionError(ctx context.Context, sess SessionBackend, err error) {
	var hce *HubCommandError
	if errors.As(err, &hce) && hce.Terminated {
		key := clientSlotKey(ctx)
		s.mu.Lock()
		var remaining SessionBackend
		if slot := s.clientSessions[key]; slot != nil {
			for devID, b := range slot.devices {
				if b != nil && b.session == sess {
					delete(slot.devices, devID)
					if slot.activeID == devID {
						slot.activeID = ""
						for nextID := range slot.devices {
							slot.activeID = nextID
							break
						}
					}
					break
				}
			}
			if len(slot.devices) == 0 {
				delete(s.clientSessions, key)
			}
		}
		for _, sl := range s.clientSessions {
			if sl != nil && sl.activeID != "" {
				if b := sl.devices[sl.activeID]; b != nil {
					remaining = b.session
					break
				}
			}
		}
		s.mu.Unlock()
		s.syncSupervisorSession(remaining)
	}
}

// AttachSession binds an existing SessionBackend directly to the default
// session slot (useful in tests or pre-connected read-only inspection).
func (s *Server) AttachSession(sess SessionBackend) {
	s.attachSessionForKey(defaultClientSessionKey, sess, true)
}

func (s *Server) attachSessionForKey(key string, sess SessionBackend, replaceAll bool) {
	s.attachSessionWithMode(key, sess, replaceAll, false)
}

func (s *Server) attachSessionWithMode(key string, sess SessionBackend, replaceAll, viaFallback bool) {
	var toClose []SessionBackend
	s.mu.Lock()
	if sess == nil {
		if slot := s.clientSessions[key]; slot != nil {
			for _, b := range slot.devices {
				if b != nil && b.session != nil {
					toClose = append(toClose, b.session)
				}
			}
			delete(s.clientSessions, key)
		}
	} else {
		slot := s.clientSessions[key]
		if slot == nil {
			slot = &clientSessionSlot{devices: make(map[string]*boundDeviceSession)}
			s.clientSessions[key] = slot
		}
		devID := strings.ToLower(strings.TrimSpace(sess.Device().ID))
		if devID == "" {
			devID = "active"
		}
		if replaceAll {
			for id, b := range slot.devices {
				if b != nil && b.session != nil && b.session != sess {
					toClose = append(toClose, b.session)
				}
				delete(slot.devices, id)
			}
		} else if existing := slot.devices[devID]; existing != nil && existing.session != nil && existing.session != sess {
			toClose = append(toClose, existing.session)
		}
		fw, fh := sess.FrameSize()
		slot.devices[devID] = &boundDeviceSession{
			session:     sess,
			frameW:      fw,
			frameH:      fh,
			viaFallback: viaFallback,
		}
		slot.activeID = devID
	}
	s.mu.Unlock()

	skipHubDisc := s.router != nil && s.router.IsInOfflineCooldown()
	for _, prev := range toClose {
		if skipHubDisc {
			if hs, ok := prev.(*HubSession); ok {
				hs.MarkDetached()
			}
		}
		_ = prev.Close(context.Background())
	}
	s.syncSupervisorSession(sess)
}

func (s *Server) handleHumanPause(ctx context.Context) {
	s.mu.Lock()
	var list []SessionBackend
	for _, slot := range s.clientSessions {
		if slot == nil {
			continue
		}
		for _, b := range slot.devices {
			if b != nil && b.session != nil {
				list = append(list, b.session)
			}
		}
	}
	s.mu.Unlock()
	if len(list) == 0 {
		return
	}
	relCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, sess := range list {
		_ = sess.ReleaseAll(relCtx)
	}
}

func (s *Server) handleHumanDisconnect(ctx context.Context) {
	s.disconnectAllSlots(ctx)
}

func (s *Server) disconnectAllSlots(ctx context.Context) {
	s.mu.Lock()
	var list []SessionBackend
	for k, slot := range s.clientSessions {
		if slot != nil {
			for _, b := range slot.devices {
				if b != nil && b.session != nil {
					list = append(list, b.session)
				}
			}
		}
		delete(s.clientSessions, k)
	}
	s.mu.Unlock()

	s.supervisor.SetSession(nil, nil)
	if len(list) == 0 {
		return
	}
	skipHubDisc := s.router != nil && s.router.IsInOfflineCooldown()
	closeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, sess := range list {
		if skipHubDisc {
			if hs, ok := sess.(*HubSession); ok {
				hs.MarkDetached()
			}
		}
		_ = sess.ReleaseAll(closeCtx)
		_ = sess.Close(closeCtx)
	}
}

func (s *Server) disconnectActive(ctx context.Context, targetSelector string) (PublicDevice, bool) {
	key := clientSlotKey(ctx)
	sel := strings.ToLower(strings.TrimSpace(targetSelector))

	var closing []SessionBackend
	var firstDev PublicDevice
	var remaining SessionBackend

	s.mu.Lock()
	if slot := s.clientSessions[key]; slot != nil {
		if sel == "" {
			if b := slot.devices[slot.activeID]; b != nil && b.session != nil {
				firstDev = b.session.Device()
				closing = append(closing, b.session)
				delete(slot.devices, slot.activeID)
				slot.activeID = ""
				for nextID := range slot.devices {
					slot.activeID = nextID
					break
				}
			}
		} else {
			for devID, b := range slot.devices {
				if b == nil || b.session == nil {
					continue
				}
				d := b.session.Device()
				if strings.EqualFold(devID, sel) || matchDeviceSelector(d, sel) {
					firstDev = d
					closing = append(closing, b.session)
					delete(slot.devices, devID)
					if slot.activeID == devID {
						slot.activeID = ""
						for nextID := range slot.devices {
							slot.activeID = nextID
							break
						}
					}
					break
				}
			}
		}
		if len(slot.devices) == 0 {
			delete(s.clientSessions, key)
		}
	}
	for _, sl := range s.clientSessions {
		if sl != nil && sl.activeID != "" {
			if b := sl.devices[sl.activeID]; b != nil {
				remaining = b.session
				break
			}
		}
	}
	s.mu.Unlock()

	s.syncSupervisorSession(remaining)
	if len(closing) == 0 {
		return PublicDevice{}, false
	}
	skipHubDisc := s.router != nil && s.router.IsInOfflineCooldown()
	closeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, sess := range closing {
		if skipHubDisc {
			if hs, ok := sess.(*HubSession); ok {
				hs.MarkDetached()
			}
		}
		_ = sess.ReleaseAll(closeCtx)
		_ = sess.Close(closeCtx)
	}
	return firstDev, true
}

func matchDeviceSelector(d PublicDevice, queryLower string) bool {
	if queryLower == "" {
		return false
	}
	idL := strings.ToLower(strings.TrimSpace(d.ID))
	nameL := strings.ToLower(strings.TrimSpace(d.Name))
	addrL := strings.ToLower(strings.TrimSpace(d.Address))
	hostOnly, _, _ := net.SplitHostPort(addrL)
	if queryLower == idL || queryLower == nameL || queryLower == addrL || (hostOnly != "" && queryLower == hostOnly) {
		return true
	}
	if len(queryLower) >= 4 && isHexString(queryLower) && strings.HasPrefix(idL, queryLower) {
		return true
	}
	return false
}

func (s *Server) activeSession(ctx context.Context) (SessionBackend, int, int) {
	key := clientSlotKey(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.clientSessions[key]
	if slot == nil || slot.activeID == "" {
		return nil, 0, 0
	}
	b := slot.devices[slot.activeID]
	if b == nil || b.session == nil {
		return nil, 0, 0
	}
	w, h := b.frameW, b.frameH
	if w <= 0 || h <= 0 {
		w, h = b.session.FrameSize()
	}
	return b.session, w, h
}

func (s *Server) activeDeviceID(ctx context.Context) string {
	sess, _, _ := s.activeSession(ctx)
	if sess == nil {
		return ""
	}
	return sess.Device().ID
}

func (s *Server) connectedDeviceIDs(ctx context.Context) []string {
	key := clientSlotKey(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.clientSessions[key]
	if slot == nil {
		return nil
	}
	ids := make([]string, 0, len(slot.devices))
	for _, b := range slot.devices {
		if b != nil && b.session != nil {
			ids = append(ids, b.session.Device().ID)
		}
	}
	return ids
}

func (s *Server) updateSessionFrameSize(ctx context.Context, sess SessionBackend, frame CapturedFrame) {
	w, h := frame.Width, frame.Height
	if frame.Crop != nil && frame.FrameWidth > 0 && frame.FrameHeight > 0 {
		w, h = frame.FrameWidth, frame.FrameHeight
	}
	if w <= 0 || h <= 0 {
		return
	}
	key := clientSlotKey(ctx)
	s.mu.Lock()
	if slot := s.clientSessions[key]; slot != nil {
		for _, b := range slot.devices {
			if b != nil && b.session == sess {
				b.frameW = w
				b.frameH = h
				break
			}
		}
	}
	s.mu.Unlock()
}

func findBoundSessionEntryLocked(slot *clientSessionSlot, selLower string) *boundDeviceSession {
	if slot == nil || selLower == "" {
		return nil
	}
	for devID, b := range slot.devices {
		if b != nil && b.session != nil && (strings.EqualFold(devID, selLower) || matchDeviceSelector(b.session.Device(), selLower)) {
			cp := *b
			return &cp
		}
	}
	return nil
}

// resolveToolSession returns the active session for the current client slot, or
// resolves/switches to optionalDevice if explicitly passed on a tool call.
func (s *Server) resolveToolSession(ctx context.Context, optionalDevice string) (SessionBackend, int, int, *ToolResult) {
	key := clientSlotKey(ctx)
	sel := strings.TrimSpace(optionalDevice)
	if sel == "" {
		s.mu.Lock()
		var bound *boundDeviceSession
		if slot := s.clientSessions[key]; slot != nil && slot.activeID != "" {
			if b := slot.devices[slot.activeID]; b != nil && b.session != nil {
				cp := *b
				bound = &cp
			}
		}
		s.mu.Unlock()
		if bound == nil {
			res := ToolErrorResult("no remote device connected; call connect_device first or pass device")
			return nil, 0, 0, &res
		}
		return s.reconcileBoundSession(ctx, key, bound)
	}

	selLower := strings.ToLower(sel)
	s.mu.Lock()
	var bound *boundDeviceSession
	if slot := s.clientSessions[key]; slot != nil {
		if b := findBoundSessionEntryLocked(slot, selLower); b != nil {
			slot.activeID = strings.ToLower(strings.TrimSpace(b.session.Device().ID))
			bound = b
		}
	}
	s.mu.Unlock()
	if bound != nil {
		return s.reconcileBoundSession(ctx, key, bound)
	}

	// Auto-connect to the requested device for this client slot.
	if s.hub != nil {
		connectRes, _ := s.connectDeviceForSlot(ctx, sel, "", false)
		if connectRes.IsError {
			return nil, 0, 0, &connectRes
		}
		s.mu.Lock()
		b := findBoundSessionEntryLocked(s.clientSessions[key], selLower)
		s.mu.Unlock()
		if b != nil {
			fw, fh := b.frameW, b.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = b.session.FrameSize()
			}
			return b.session, fw, fh, nil
		}
	} else {
		rawArgs, _ := json.Marshal(map[string]string{"device": sel})
		connectRes, _ := s.toolConnectDevice(ctx, rawArgs)
		if connectRes.IsError {
			return nil, 0, 0, &connectRes
		}
	}
	sess, fw, fh := s.activeSession(ctx)
	if sess == nil {
		res := ToolErrorResult("failed to resolve connected session for device " + s.redactor.Redact(sel))
		return nil, 0, 0, &res
	}
	return sess, fw, fh, nil
}

// isReadOnlyAllowedTool defines the strict tool allowlist when --read-only is enabled.
func isReadOnlyAllowedTool(name string) bool {
	switch name {
	case "list_devices", "connect_device", "disconnect_device", "agent_status",
		"capture_screen", "wait_for_change", "clipboard_read", "fetch_file",
		"list_files", "list_displays", "list_windows", "group_action":
		return true
	default:
		return false
	}
}

// isPauseBlockedTool defines all mutating tools immediately blocked when the
// local human operator pauses or takes over control.
func isPauseBlockedTool(name string) bool {
	switch name {
	case "connect_device", "mouse_action", "keyboard_action", "clipboard_write", "send_file", "switch_display", "focus_window":
		return true
	default:
		return false
	}
}

// ListTools returns the 18 MCP tool definitions with MCP annotations exposed by linzhuo-mcp.
func (s *Server) ListTools() []ToolDefinition {
	ro := s.supervisor.IsReadOnly()
	roNote := func(desc string, allowedInRO bool) string {
		if ro && !allowedInRO {
			return "[DISABLED in --read-only mode] " + desc
		}
		return desc
	}
	optDeviceProp := map[string]any{
		"type":        "string",
		"description": "Optional target device id or name (defaults to this client session's currently connected device).",
	}
	optCaptureAfterProp := map[string]any{
		"type":        "integer",
		"minimum":     0,
		"maximum":     maxCaptureAfterMs,
		"description": "Optional milliseconds to wait after the action (0-5000) and attach a fresh JPEG screenshot in the same response.",
	}
	return []ToolDefinition{
		{
			Name:        "list_devices",
			Description: "List authorized and discovered Linzhuo LAN devices using safe device IDs, names, and optional device groups. Pairing links and Bearer tokens are never exposed.",
			Annotations: toolAnnotations("List LAN Devices", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scan": map[string]any{
						"type":        "boolean",
						"description": "Set true to perform an active 2-second LAN UDP discovery scan in addition to reading local snapshots.",
					},
					"group": map[string]any{
						"type":        "string",
						"description": "Optional device group name filter (case-insensitive exact match on the group assigned in Linzhuo's device library).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "connect_device",
			Description: roNote("Connect to an authorized paired Linzhuo LAN device by its safe device id or name from list_devices.", true),
			Annotations: toolAnnotations("Connect Remote Device", false, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": map[string]any{
						"type":        "string",
						"description": "Safe 12-char device id, device name, or LAN address returned by list_devices. Raw lanremote:// and linzhuo-hub:// links are rejected.",
					},
					"preset": map[string]any{
						"type":        "string",
						"enum":        []string{"balanced", "auto", "wifi", "wired", "qhd", "quality"},
						"description": "Optional video stream quality preset (default: balanced).",
					},
				},
				"required":             []string{"device"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "disconnect_device",
			Description: roNote("Disconnect the active remote Linzhuo session (or a specific device) for this client and release all held keys and buttons.", true),
			Annotations: toolAnnotations("Disconnect Remote Device", false, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "agent_status",
			Description: "Inspect current supervision status (active/paused/read-only), connected device metadata (including OS and capabilities), latest frame dimensions, and local human monitor URL.",
			Annotations: toolAnnotations("Inspect Agent Status", true, false, true),
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name:        "capture_screen",
			Description: "Capture the current remote desktop screen (or a zoomed native-resolution sub-region) as a JPEG or PNG image along with exact dimensions for coordinate targeting.",
			Annotations: toolAnnotations("Capture Remote Screen", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"max_width": map[string]any{
						"type":        "integer",
						"minimum":     minCaptureMaxWidth,
						"maximum":     maxCaptureMaxWidth,
						"description": "Maximum image width in pixels (default 1280, range 320-2560).",
					},
					"format": map[string]any{
						"type":        "string",
						"enum":        []string{"jpeg", "png"},
						"description": "Image encoding format (default jpeg).",
					},
					"region": regionInputSchema(),
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "wait_for_change",
			Description: "Wait until the remote screen (or a specified sub-region) visually changes above threshold or timeout expires, then return the updated frame and change metrics.",
			Annotations: toolAnnotations("Wait For Screen Change", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"timeout_ms": map[string]any{
						"type":        "integer",
						"minimum":     200,
						"maximum":     maxWaitMs,
						"description": "Maximum milliseconds to wait for visual change (default 5000, max 30000).",
					},
					"poll_interval_ms": map[string]any{
						"type":        "integer",
						"minimum":     80,
						"maximum":     1000,
						"description": "Frame comparison interval in milliseconds (default 200).",
					},
					"threshold": map[string]any{
						"type":        "number",
						"minimum":     0.002,
						"maximum":     0.5,
						"description": "Normalized mean RGB pixel delta [0.002..0.5] to treat as changed (default 0.015).",
					},
					"region": regionInputSchema(),
					"max_width": map[string]any{
						"type":        "integer",
						"minimum":     minCaptureMaxWidth,
						"maximum":     maxCaptureMaxWidth,
						"description": "Maximum output image width in pixels (default 1280).",
					},
					"format": map[string]any{
						"type":        "string",
						"enum":        []string{"jpeg", "png"},
						"description": "Image encoding format (default jpeg).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "mouse_action",
			Description: roNote("Perform a mouse action on the connected remote desktop (move, click, double_click, right_click, drag, scroll). Supports left/middle/right buttons and optional post-action screenshot.", false),
			Annotations: toolAnnotations("Mouse Action", false, true, false),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"action": map[string]any{
						"type": "string",
						"enum": []string{"move", "click", "double_click", "right_click", "drag", "scroll"},
					},
					"x": map[string]any{
						"type":        "number",
						"description": "Target X coordinate (normalized 0..1 or pixel X relative to latest capture_screen width).",
					},
					"y": map[string]any{
						"type":        "number",
						"description": "Target Y coordinate (normalized 0..1 or pixel Y relative to latest capture_screen height).",
					},
					"end_x": map[string]any{
						"type":        "number",
						"description": "Drag destination X coordinate (required for action=drag).",
					},
					"end_y": map[string]any{
						"type":        "number",
						"description": "Drag destination Y coordinate (required for action=drag).",
					},
					"button": map[string]any{
						"type":        "string",
						"enum":        []string{"left", "middle", "right"},
						"description": "Mouse button for click, double_click, or drag (default left).",
					},
					"delta_x": map[string]any{
						"type":        "number",
						"description": "Horizontal scroll delta in CSS pixels for action=scroll.",
					},
					"delta_y": map[string]any{
						"type":        "number",
						"description": "Vertical scroll delta in CSS pixels for action=scroll (positive scrolls down, negative scrolls up).",
					},
					"coordinate_space": map[string]any{
						"type":        "string",
						"enum":        []string{"auto", "normalized", "pixels"},
						"description": "How to interpret coordinates (default auto: <=1 treated as normalized, >1 treated as pixels).",
					},
					"capture_after_ms": optCaptureAfterProp,
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "keyboard_action",
			Description: roNote("Send keyboard input to the connected remote desktop: type_text, press_key, or hotkey (e.g. Ctrl+C, Alt+Tab, Meta+L). Set use_clipboard=true for IME-safe exact ASCII/Unicode text entry.", false),
			Annotations: toolAnnotations("Keyboard Action", false, true, false),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"action": map[string]any{
						"type": "string",
						"enum": []string{"type_text", "press_key", "hotkey"},
					},
					"text": map[string]any{
						"type":        "string",
						"description": "Text to type for action=type_text. ASCII uses keystrokes unless use_clipboard=true; non-ASCII UTF-8 automatically uses clipboard-paste.",
					},
					"key": map[string]any{
						"type":        "string",
						"description": "Single key name (e.g. Enter, Tab, Escape, ArrowUp, F5, a) for press_key, or '+'-joined combo (e.g. Ctrl+Shift+T) for hotkey.",
					},
					"keys": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Ordered key list for action=hotkey (e.g. [\"Ctrl\", \"c\"]).",
					},
					"use_clipboard": map[string]any{
						"type":        "boolean",
						"description": "For action=type_text, force delivery via Linzhuo clipboard-paste (recommended for commands/paths to bypass remote IME).",
					},
					"capture_after_ms": optCaptureAfterProp,
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "clipboard_read",
			Description: "Read bounded plain UTF-8 text from the connected remote desktop's clipboard (pairing links and Bearer secrets are redacted).",
			Annotations: toolAnnotations("Read Remote Clipboard", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"max_bytes": map[string]any{
						"type":        "integer",
						"minimum":     256,
						"maximum":     maxMCPClipboardRead,
						"description": "Maximum UTF-8 bytes to return (default 65536).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "clipboard_write",
			Description: roNote("Write bounded plain UTF-8 text to the connected remote desktop clipboard. Defaults to pasting immediately (paste=true); pass paste=false to only populate the remote clipboard without triggering Ctrl+V/Cmd+V.", false),
			Annotations: toolAnnotations("Write Remote Clipboard", false, true, false),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"text": map[string]any{
						"type":        "string",
						"description": "Plain UTF-8 text to write/paste on the remote desktop (max 256 KiB).",
					},
					"paste": map[string]any{
						"type":        "boolean",
						"description": "Whether to synthesize paste after writing clipboard (default true; set false for clipboard-only write).",
					},
				},
				"required":             []string{"text"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "send_file",
			Description: roNote("Send a local regular file to the connected remote desktop's Downloads/Linzhuo folder (max 64 MiB).", false),
			Annotations: toolAnnotations("Send File To Remote", false, false, false),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"local_path": map[string]any{
						"type":        "string",
						"description": "Path to an existing regular file on this machine to send (max 64 MiB).",
					},
					"filename": map[string]any{
						"type":        "string",
						"description": "Optional remote filename (plain basename without path separators; defaults to local_path's basename).",
					},
				},
				"required":             []string{"local_path"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "fetch_file",
			Description: "Fetch a file from the connected remote desktop and save it locally (up to 128 MiB over streaming HTTPS, or 32 MiB on legacy hosts; sensitive credential and system paths are blocked). Pass an absolute remote path or \"latest-download\".",
			Annotations: toolAnnotations("Fetch File From Remote", false, false, false),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"remote_path": map[string]any{
						"type":        "string",
						"description": "Absolute path on the remote device, or \"latest-download\" for the newest non-blocked file in the remote user's Downloads folder.",
					},
					"local_dir": map[string]any{
						"type":        "string",
						"description": "Optional local directory to save the fetched file into (defaults to <UserDownloads>/Linzhuo-MCP; never silently overwrites existing files).",
					},
				},
				"required":             []string{"remote_path"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_files",
			Description: "List non-sensitive files and folders in a remote directory (defaults to \"downloads\"; also supports \"linzhuo\" or any non-blocked absolute path), sorted newest-first.",
			Annotations: toolAnnotations("List Remote Files", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"dir": map[string]any{
						"type":        "string",
						"description": "Remote directory: \"downloads\" (default), \"linzhuo\" (Downloads/Linzhuo), or an absolute path.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     maxListFilesN,
						"description": "Maximum number of entries to return (default 100, max 200).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_displays",
			Description: "List monitors available on the connected remote device along with active display ID, dimensions, and multi-display switch capability.",
			Annotations: toolAnnotations("List Remote Displays", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "switch_display",
			Description: roNote("Hot-switch the active captured monitor on a multi-display remote device using a display ID from list_displays.", false),
			Annotations: toolAnnotations("Switch Remote Display", false, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"display": map[string]any{
						"type":        "string",
						"description": "Target display ID returned by list_displays.",
					},
					"capture_after_ms": optCaptureAfterProp,
				},
				"required":             []string{"display"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_windows",
			Description: "List visible top-level windows on the connected remote desktop (app name, bounds, active/minimized state). Sensitive apps have titles masked as \"[protected]\".",
			Annotations: toolAnnotations("List Remote Windows", true, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "focus_window",
			Description: roNote("Bring a non-sensitive remote desktop window to the foreground by window_id, app name, or title substring. Sensitive protected apps cannot be focused.", false),
			Annotations: toolAnnotations("Focus Remote Window", false, false, true),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device": optDeviceProp,
					"window_id": map[string]any{
						"type":        "string",
						"description": "Exact window ID returned by list_windows.",
					},
					"app": map[string]any{
						"type":        "string",
						"description": "Application/executable name filter (case-insensitive, e.g. \"code\", \"powershell\", \"chrome\").",
					},
					"title_contains": map[string]any{
						"type":        "string",
						"description": "Case-insensitive substring of a non-sensitive window title.",
					},
					"capture_after_ms": optCaptureAfterProp,
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "group_action",
			Description: roNote("Execute a single MCP action across all authorized devices in a Linzhuo device group (or an explicit list of devices) in parallel or sequential order. Each device independently enforces allowlist, read-only, human pause, and sensitive-app foreground guards.", true),
			Annotations: toolAnnotations("Run Action Across Device Group", false, true, false),
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group": map[string]any{
						"type":        "string",
						"description": "Target device group name from list_devices (case-insensitive exact match). Provide either group or devices.",
					},
					"devices": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "string",
						},
						"description": "Explicit list of target device IDs or names (alternative to group).",
					},
					"action": map[string]any{
						"type": "string",
						"enum": []string{
							"capture_screen",
							"list_windows",
							"list_files",
							"list_displays",
							"clipboard_read",
							"keyboard_action",
							"mouse_action",
							"clipboard_write",
							"focus_window",
							"send_file",
							"disconnect",
						},
						"description": "Action to execute on every target device. In --read-only mode only capture_screen, list_windows, list_files, list_displays, clipboard_read, and disconnect are permitted.",
					},
					"params": map[string]any{
						"type":        "object",
						"description": "Optional action-specific parameters (same fields as the corresponding single-device tool, excluding device).",
					},
					"mode": map[string]any{
						"type":        "string",
						"enum":        []string{"parallel", "sequential"},
						"description": "Execution mode across devices (default: parallel with bounded concurrency in Hub mode; sequential in direct mode).",
					},
					"continue_on_error": map[string]any{
						"type":        "boolean",
						"description": "Whether to continue running remaining devices if one device fails or is paused (default: true).",
					},
					"online_only": map[string]any{
						"type":        "boolean",
						"description": "Skip offline devices when expanding a group (default: true).",
					},
					"max_devices": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     32,
						"description": "Maximum number of devices to target in one call (default: 16, max: 32).",
					},
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
	}
}

// CallTool enforces --read-only and local human supervision pause/takeover
// gates, dispatches the named tool, and records a sanitized audit entry.
func (s *Server) CallTool(ctx context.Context, name string, rawArgs json.RawMessage) (ToolResult, *RPCError) {
	started := time.Now()
	if !s.isKnownTool(name) {
		return ToolResult{}, &RPCError{
			Code:    errCodeInvalidParams,
			Message: fmt.Sprintf("unknown MCP tool %q", name),
		}
	}

	// Enforce --read-only before any remote input injection, clipboard mutation, or file upload.
	if s.supervisor.IsReadOnly() && !isReadOnlyAllowedTool(name) {
		msg := fmt.Sprintf("blocked: server is running in --read-only mode; tool %q is disabled (read-only tools only)", name)
		s.supervisor.RecordAudit(AuditEntry{
			Actor:     "agent",
			Action:    name,
			Summary:   "rejected by --read-only policy",
			Outcome:   "blocked",
			BlockedBy: "read_only",
			Duration:  time.Since(started).Milliseconds(),
		})
		return ToolErrorResult(msg), nil
	}

	// Enforce live human supervision pause/takeover gate for mutating tools.
	if isPauseBlockedTool(name) {
		if paused, reason := s.supervisor.IsPaused(); paused {
			msg := fmt.Sprintf("control paused by local human operator (%s); tool %q is blocked until the human clicks Resume in the local monitor (%s)", reason, name, s.supervisor.URL())
			s.supervisor.RecordAudit(AuditEntry{
				Actor:     "agent",
				Action:    name,
				Summary:   "blocked while human operator holds control",
				Outcome:   "blocked",
				BlockedBy: "human_pause",
				Duration:  time.Since(started).Milliseconds(),
			})
			return ToolErrorResult(msg), nil
		}
	}

	var (
		res     ToolResult
		summary string
	)
	switch name {
	case "list_devices":
		res, summary = s.toolListDevices(ctx, rawArgs)
	case "connect_device":
		res, summary = s.toolConnectDevice(ctx, rawArgs)
	case "disconnect_device":
		res, summary = s.toolDisconnectDevice(ctx, rawArgs)
	case "agent_status":
		res, summary = s.toolAgentStatus(ctx)
	case "capture_screen":
		res, summary = s.toolCaptureScreen(ctx, rawArgs)
	case "wait_for_change":
		res, summary = s.toolWaitForChange(ctx, rawArgs)
	case "mouse_action":
		res, summary = s.toolMouseAction(ctx, rawArgs)
	case "keyboard_action":
		res, summary = s.toolKeyboardAction(ctx, rawArgs)
	case "clipboard_read":
		res, summary = s.toolClipboardRead(ctx, rawArgs)
	case "clipboard_write":
		res, summary = s.toolClipboardWrite(ctx, rawArgs)
	case "send_file":
		res, summary = s.toolSendFile(ctx, rawArgs)
	case "fetch_file":
		res, summary = s.toolFetchFile(ctx, rawArgs)
	case "list_files":
		res, summary = s.toolListFiles(ctx, rawArgs)
	case "list_displays":
		res, summary = s.toolListDisplays(ctx, rawArgs)
	case "switch_display":
		res, summary = s.toolSwitchDisplay(ctx, rawArgs)
	case "list_windows":
		res, summary = s.toolListWindows(ctx, rawArgs)
	case "focus_window":
		res, summary = s.toolFocusWindow(ctx, rawArgs)
	case "group_action":
		res, summary = s.toolGroupAction(ctx, rawArgs)
	}

	outcome := "ok"
	if res.IsError {
		outcome = "error"
	}
	s.supervisor.RecordAudit(AuditEntry{
		Actor:    "agent",
		Action:   name,
		Summary:  summary,
		Outcome:  outcome,
		Duration: time.Since(started).Milliseconds(),
	})
	return res, nil
}

func (s *Server) isKnownTool(name string) bool {
	switch name {
	case "list_devices", "connect_device", "disconnect_device", "agent_status",
		"capture_screen", "wait_for_change", "mouse_action", "keyboard_action",
		"clipboard_read", "clipboard_write", "send_file", "fetch_file",
		"list_files", "list_displays", "switch_display", "list_windows", "focus_window",
		"group_action":
		return true
	default:
		return false
	}
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %w", err)
	}
	return nil
}

func (s *Server) toolListDevices(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Scan  bool   `json:"scan"`
		Group string `json:"group"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	groupFilter := strings.TrimSpace(args.Group)
	connectedID := s.activeDeviceID(ctx)
	paused, _ := s.supervisor.IsPaused()

	if s.hub != nil {
		if !s.router.ShouldTryHub() {
			return s.toolListDevicesDirectFallback(ctx, args.Scan, groupFilter, connectedID, paused)
		}
		resp, err := s.hub.ListDevices(ctx)
		if err != nil {
			if s.router.RecordHubFailure(err, s.redactor) {
				return s.toolListDevicesDirectFallback(ctx, args.Scan, groupFilter, connectedID, paused)
			}
			return ToolErrorResult(s.redactor.Redact(err.Error())), "hub device listing failed"
		}
		s.router.RecordHubSuccess()
		filtered := make([]HubDevice, 0, len(resp.Devices))
		groupSeen := make(map[string]struct{})
		groups := make([]string, 0, len(resp.Groups))
		addGroup := func(g string) {
			clean := strings.TrimSpace(g)
			if clean == "" {
				return
			}
			low := strings.ToLower(clean)
			if _, ok := groupSeen[low]; ok {
				return
			}
			groupSeen[low] = struct{}{}
			groups = append(groups, clean)
		}
		for _, g := range resp.Groups {
			addGroup(g)
		}
		for _, dev := range resp.Devices {
			if !matchAllowlist(s.allowDevices, dev.ID, dev.Name, dev.Address) {
				continue
			}
			if dev.Group != "" {
				addGroup(dev.Group)
			}
			if groupFilter != "" && !strings.EqualFold(strings.TrimSpace(dev.Group), groupFilter) {
				continue
			}
			dev.ID = safeHubDeviceID(dev.ID)
			if connectedID != "" && dev.ID == connectedID {
				dev.Connected = true
				if dev.State == "" || dev.State == "ready" {
					dev.State = "connected"
				}
			}
			filtered = append(filtered, dev)
		}
		sort.Strings(groups)
		payload := map[string]any{
			"mode":                "hub",
			"route":               RouteHub,
			"hub_status":          HubStatusOnline,
			"hub_name":            resp.HubName,
			"hub_address":         s.hub.Address(),
			"hub_id":              s.hub.SafeID(),
			"hub_read_only":       resp.ReadOnly,
			"groups":              groups,
			"devices":             filtered,
			"count":               len(filtered),
			"connected_device_id": connectedID,
			"paused":              paused,
			"read_only":           s.supervisor.IsReadOnly() || resp.ReadOnly,
			"allowlist_active":    s.allowlistActive(),
		}
		if groupFilter != "" {
			payload["group_filter"] = groupFilter
		}
		return ToolJSONResult(payload), fmt.Sprintf("hub count=%d group=%q", len(filtered), groupFilter)
	}

	if groupFilter != "" {
		return ToolErrorResult("group filtering requires Hub mode (device groups are managed in the Linzhuo desktop device library)"), "group filter requires hub"
	}

	devices, err := s.resolver.List(ctx, args.Scan, connectedID)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), "device listing failed"
	}
	payload := map[string]any{
		"groups":              []string{},
		"devices":             devices,
		"count":               len(devices),
		"connected_device_id": connectedID,
		"paused":              paused,
		"read_only":           s.supervisor.IsReadOnly(),
		"allowlist_active":    s.allowlistActive(),
	}
	return ToolJSONResult(payload), fmt.Sprintf("scan=%v count=%d", args.Scan, len(devices))
}

func (s *Server) toolConnectDevice(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device string `json:"device"`
		Preset string `json:"preset"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}

	if s.hub != nil {
		return s.connectDeviceForSlot(ctx, args.Device, args.Preset, true)
	}

	target, err := s.resolver.ResolveForConnect(ctx, args.Device)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), "resolve rejected"
	}
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s); connection aborted", reason)), "paused before connect"
	}

	// Disconnect any prior active session in THIS client slot cleanly before dialing the new host.
	s.disconnectActive(ctx, "")

	preset := strings.TrimSpace(args.Preset)
	if preset == "" {
		preset = "balanced"
	}
	sess, err := s.dialer(ctx, target, preset)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), fmt.Sprintf("connect failed device=%s", target.Public.ID)
	}

	// Re-check pause after dial completes; if the human paused mid-connect,
	// drop the session immediately instead of handing control to the agent.
	if paused, reason := s.supervisor.IsPaused(); paused {
		_ = sess.Close(context.Background())
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator during connect (%s); session closed", reason)), "paused during connect"
	}

	s.attachSessionForKey(clientSlotKey(ctx), sess, true)
	dev := sess.Device()
	caps := sess.Capabilities()
	hostOS := dev.OS
	if hostOS == "" {
		hostOS = caps.HostOS
	}
	return ToolJSONResult(map[string]any{
		"status":       "connected",
		"device":       dev,
		"host_os":      hostOS,
		"capabilities": caps,
		"preset":       preset,
		"monitor_url":  s.supervisor.URL(),
	}), fmt.Sprintf("device=%s (%s) preset=%s", dev.Name, dev.ID, preset)
}

func (s *Server) tryConnectDeviceViaHub(ctx context.Context, rawSelector string, replaceExisting bool) (ToolResult, string, error) {
	selector := strings.TrimSpace(rawSelector)
	if selector == "" {
		return ToolErrorResult("device selector is required; pass a device id or name from list_devices"), "empty selector", nil
	}
	lower := strings.ToLower(selector)
	if strings.Contains(lower, "lanremote://") || strings.Contains(lower, "linzhuo-hub://") || strings.Contains(lower, "token=") {
		return ToolErrorResult("raw pairing links, Hub URIs, and tokens are not accepted; pass a device id or name from list_devices"), "raw uri rejected", nil
	}
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s); connection aborted", reason)), "paused before connect", nil
	}

	if s.allowlistActive() {
		listResp, err := s.hub.ListDevices(ctx)
		if err != nil {
			return ToolResult{}, "hub allowlist check failed", err
		}
		s.router.RecordHubSuccess()
		matched, found, ambiguous := findMatchingHubDevice(listResp.Devices, lower)
		if len(ambiguous) > 1 {
			labels := make([]string, 0, len(ambiguous))
			for _, d := range ambiguous {
				if matchAllowlist(s.allowDevices, d.ID, d.Name, d.Address) {
					labels = append(labels, fmt.Sprintf("%s (%s)", d.Name, safeHubDeviceID(d.ID)))
				}
			}
			if len(labels) == 0 {
				return ToolErrorResult("target device is not permitted by --allow-device policy"), "allowlist rejected", nil
			}
			return ToolErrorResult(fmt.Sprintf("ambiguous device selector %q matched multiple devices: %s; specify the exact device id", selector, strings.Join(labels, ", "))), "ambiguous selector", nil
		}
		if !found {
			return ToolErrorResult(fmt.Sprintf("device %q is not permitted by --allow-device allowlist or was not found on Hub", selector)), "allowlist rejected", nil
		}
		if !matchAllowlist(s.allowDevices, matched.ID, matched.Name, matched.Address) {
			return ToolErrorResult(fmt.Sprintf("device %q (%s) is not permitted by --allow-device allowlist", matched.Name, safeHubDeviceID(matched.ID))), "allowlist rejected", nil
		}
	}

	// Only disconnect THIS client slot's previous device if replaceExisting is true.
	if replaceExisting {
		s.disconnectActive(ctx, "")
	}

	hubSess, err := s.hub.Connect(ctx, selector, s.supervisor.IsReadOnly())
	if err != nil {
		return ToolResult{}, "hub connect failed", err
	}
	s.router.RecordHubSuccess()
	if paused, reason := s.supervisor.IsPaused(); paused {
		_ = hubSess.Close(context.Background())
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator during connect (%s); session closed", reason)), "paused during connect", nil
	}

	s.attachSessionWithMode(clientSlotKey(ctx), hubSess, replaceExisting, false)
	dev := hubSess.Device()
	caps := hubSess.Capabilities()
	hostOS := dev.OS
	if hostOS == "" {
		hostOS = caps.HostOS
	}
	payload := map[string]any{
		"status":       "connected",
		"mode":         "hub",
		"route":        RouteHub,
		"hub_status":   HubStatusOnline,
		"device":       dev,
		"host_os":      hostOS,
		"capabilities": caps,
		"read_only":    s.supervisor.IsReadOnly(),
		"monitor_url":  s.supervisor.URL(),
	}
	if hubSess.InitiallyPaused() {
		payload["paused"] = true
		if reason := hubSess.InitialPausedReason(); reason != "" {
			payload["paused_reason"] = reason
		}
		payload["notice"] = "Paused by Host operator — wait for user or ask before retrying"
	}
	return ToolJSONResult(payload), fmt.Sprintf("hub device=%s (%s) readOnly=%v", dev.Name, dev.ID, s.supervisor.IsReadOnly()), nil
}

func matchAllowlist(rules []string, id, name, addr string) bool {
	if len(rules) == 0 {
		return true
	}
	idL := strings.ToLower(strings.TrimSpace(id))
	safeIDL := strings.ToLower(safeHubDeviceID(id))
	nameL := strings.ToLower(strings.TrimSpace(name))
	addrL := strings.ToLower(strings.TrimSpace(addr))
	hostOnly, _, _ := net.SplitHostPort(addrL)

	for _, rule := range rules {
		if rule == idL || rule == safeIDL || rule == nameL || rule == addrL || (hostOnly != "" && rule == hostOnly) {
			return true
		}
		if len(rule) >= 4 && isHexString(rule) && (strings.HasPrefix(idL, rule) || strings.HasPrefix(safeIDL, rule)) {
			return true
		}
	}
	return false
}

func findMatchingHubDevice(devices []HubDevice, queryLower string) (HubDevice, bool, []HubDevice) {
	var exactMatches []HubDevice
	var prefixMatches []HubDevice
	for _, d := range devices {
		idL := strings.ToLower(strings.TrimSpace(d.ID))
		safeIDL := strings.ToLower(safeHubDeviceID(d.ID))
		nameL := strings.ToLower(strings.TrimSpace(d.Name))
		addrL := strings.ToLower(strings.TrimSpace(d.Address))
		hostOnly, _, _ := net.SplitHostPort(addrL)

		if queryLower == idL || queryLower == safeIDL || queryLower == nameL || queryLower == addrL || (hostOnly != "" && queryLower == hostOnly) {
			exactMatches = append(exactMatches, d)
			continue
		}
		if len(queryLower) >= 4 && isHexString(queryLower) && (strings.HasPrefix(idL, queryLower) || strings.HasPrefix(safeIDL, queryLower)) {
			prefixMatches = append(prefixMatches, d)
		}
	}
	if len(exactMatches) == 1 {
		return exactMatches[0], true, nil
	}
	if len(exactMatches) > 1 {
		return HubDevice{}, false, exactMatches
	}
	if len(prefixMatches) == 1 {
		return prefixMatches[0], true, nil
	}
	if len(prefixMatches) > 1 {
		return HubDevice{}, false, prefixMatches
	}
	return HubDevice{}, false, nil
}

func (s *Server) toolDisconnectDevice(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device string `json:"device"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	dev, hadSession := s.disconnectActive(ctx, args.Device)
	if !hadSession {
		payload := map[string]any{
			"status":  "already_disconnected",
			"message": "no remote device was connected",
		}
		s.annotateRouteMeta(payload, nil)
		return ToolJSONResult(payload), "no active session"
	}
	payload := map[string]any{
		"status": "disconnected",
		"device": dev,
	}
	s.annotateRouteMeta(payload, nil)
	return ToolJSONResult(payload), fmt.Sprintf("disconnected device=%s (%s)", dev.Name, dev.ID)
}

func (s *Server) toolAgentStatus(ctx context.Context) (ToolResult, string) {
	snap := s.supervisor.Snapshot()
	sess, fw, fh := s.activeSession(ctx)
	connected := sess != nil
	var (
		devPtr  *PublicDevice
		capsPtr *Capabilities
		hostOS  string
	)
	if sess != nil {
		d := sess.Device()
		c := sess.Capabilities()
		devPtr = &d
		capsPtr = &c
		hostOS = d.OS
		if hostOS == "" {
			hostOS = c.HostOS
		}
	} else if snap.Connected && clientSlotKey(ctx) == defaultClientSessionKey {
		connected = true
		devPtr = snap.Device
		capsPtr = snap.Capabilities
		fw, fh = snap.FrameWidth, snap.FrameHeight
	}
	payload := map[string]any{
		"paused":            snap.Paused,
		"paused_reason":     snap.PausedReason,
		"read_only":         snap.ReadOnly,
		"allowlist_active":  snap.AllowlistActive,
		"connected":         connected,
		"device":            devPtr,
		"host_os":           hostOS,
		"capabilities":      capsPtr,
		"connected_devices": s.connectedDeviceIDs(ctx),
		"frame_width":       fw,
		"frame_height":      fh,
		"frame_updated_at":  snap.FrameUpdatedAt,
		"monitor_url":       snap.MonitorURL,
	}
	if sid := mcpSessionIDFromContext(ctx); sid != "" {
		payload["session_id"] = sid
	}
	if snap.ReadOnly {
		payload["allowed_tools"] = []string{
			"list_devices", "connect_device", "disconnect_device", "agent_status",
			"capture_screen", "wait_for_change", "clipboard_read", "fetch_file",
			"list_files", "list_displays", "list_windows",
		}
	}
	if s.hub != nil {
		payload["mode"] = "hub"
		payload["hub_address"] = s.hub.Address()
		payload["hub_id"] = s.hub.SafeID()
		payload["caller"] = s.hub.Caller()
		payload["direct_fallback_enabled"] = s.router.Enabled()
		if s.router.ShouldTryHub() {
			statusCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			hubStatus, err := s.hub.Status(statusCtx)
			cancel()
			if err == nil {
				s.router.RecordHubSuccess()
				payload["route"] = RouteHub
				payload["hub_status"] = HubStatusOnline
				payload["hub_name"] = hubStatus.HubName
				payload["hub_read_only"] = hubStatus.ReadOnly
				payload["hub_auto_pause"] = hubStatus.AutoPause
				payload["hub_sensitive_guard"] = hubStatus.SensitiveGuard
				payload["hub_sessions"] = hubStatus.Sessions
			} else {
				s.router.RecordHubFailure(err, s.redactor)
				route, statusLabel, lastErr, retryAfterMs := s.router.StatusSnapshot()
				if lastErr == "" {
					lastErr = s.redactor.Redact(err.Error())
				}
				if errors.Is(err, ErrHubFingerprint) {
					statusLabel = HubStatusOffline
					route = RouteHub
				}
				payload["route"] = route
				payload["hub_status"] = statusLabel
				payload["hub_error"] = s.redactor.Redact(lastErr)
				if retryAfterMs > 0 {
					payload["hub_retry_after_ms"] = retryAfterMs
				}
			}
		} else {
			route, statusLabel, lastErr, retryAfterMs := s.router.StatusSnapshot()
			payload["route"] = route
			payload["hub_status"] = statusLabel
			if lastErr != "" {
				payload["hub_error"] = s.redactor.Redact(lastErr)
			}
			if retryAfterMs > 0 {
				payload["hub_retry_after_ms"] = retryAfterMs
			}
		}
	} else {
		payload["route"] = RouteDirect
	}
	return ToolJSONResult(payload), fmt.Sprintf("connected=%v paused=%v readOnly=%v", connected, snap.Paused, snap.ReadOnly)
}

func (s *Server) toolCaptureScreen(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device   string         `json:"device"`
		MaxWidth int            `json:"max_width"`
		Format   string         `json:"format"`
		Region   *CaptureRegion `json:"region"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	maxWidth := clampCaptureWidth(args.MaxWidth)
	format := normalizeCaptureFormat(args.Format)

	captureOn := func(target SessionBackend) (CapturedFrame, error) {
		if args.Region != nil {
			if rc, ok := target.(RegionCaptureBackend); ok {
				return rc.CaptureRegion(ctx, maxWidth, format, args.Region)
			}
			full, capErr := target.CaptureFrame(ctx, maxCaptureMaxWidth, format)
			if capErr != nil {
				return CapturedFrame{}, capErr
			}
			return CropCapturedFrame(full, args.Region, maxWidth, format)
		}
		return target.CaptureFrame(ctx, maxWidth, format)
	}

	frame, err := captureOn(sess)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "capture failover failed"
		} else if retried {
			sess = directSess
			frame, err = captureOn(sess)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "capture failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	if frame.Captured.IsZero() {
		frame.Captured = time.Now()
	}

	s.updateSessionFrameSize(ctx, sess, frame)
	if frame.Crop == nil {
		s.supervisor.SetLatestFrame(frame)
	}

	dev := sess.Device()
	meta := map[string]any{
		"device_id":   dev.ID,
		"device_name": dev.Name,
		"width":       frame.Width,
		"height":      frame.Height,
		"mime_type":   frame.MimeType,
		"bytes":       len(frame.Data),
		"captured_at": frame.Captured.UTC().Format(time.RFC3339),
	}
	s.annotateRouteMeta(meta, sess)
	if frame.FrameWidth > 0 && frame.FrameHeight > 0 {
		meta["frame_width"] = frame.FrameWidth
		meta["frame_height"] = frame.FrameHeight
	}
	if frame.Crop != nil {
		meta["crop"] = frame.Crop
	}
	metaBytes, _ := json.MarshalIndent(meta, "", "  ")

	return ToolResult{
		Content: []ContentBlock{
			ImageBlock(base64.StdEncoding.EncodeToString(frame.Data), frame.MimeType),
			TextBlock(string(metaBytes)),
		},
	}, fmt.Sprintf("%dx%d %s (%d bytes)", frame.Width, frame.Height, frame.MimeType, len(frame.Data))
}

func (s *Server) toolMouseAction(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device          string   `json:"device"`
		Action          string   `json:"action"`
		X               *float64 `json:"x"`
		Y               *float64 `json:"y"`
		EndX            *float64 `json:"end_x"`
		EndY            *float64 `json:"end_y"`
		Button          string   `json:"button"`
		DeltaX          float64  `json:"delta_x"`
		DeltaY          float64  `json:"delta_y"`
		CoordinateSpace string   `json:"coordinate_space"`
		CaptureAfterMs  int      `json:"capture_after_ms"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, fw, fh, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}

	btnCode, err := parseMouseButton(args.Button)
	if err != nil {
		return ToolErrorResult(err.Error()), "invalid button"
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	if hs, isHub := sess.(*HubSession); isHub {
		res, summary, hubErr := s.toolHubMouseAction(ctx, hs, action, btnCode, args.X, args.Y, args.EndX, args.EndY, args.DeltaX, args.DeltaY, args.CoordinateSpace, args.CaptureAfterMs, fw, fh)
		if hubErr == nil {
			return res, summary
		}
		if directSess, dfw, dfh, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, hs, hubErr); failoverErr != nil {
			return *failoverErr, "mouse failover failed"
		} else if retried {
			sess, fw, fh = directSess, dfw, dfh
		} else {
			s.handleSessionError(ctx, hs, hubErr)
			return ToolErrorResult(s.redactor.Redact(hubErr.Error())), action + " failed"
		}
	}
	if blocked := s.checkDirectForegroundGuard(ctx, sess); blocked != nil {
		return *blocked, "blocked by sensitive foreground guard"
	}
	switch action {
	case "move":
		if args.X == nil || args.Y == nil {
			return ToolErrorResult("mouse move requires x and y"), "missing coordinates"
		}
		nx, ny, err := TranslateCoordinates(*args.X, *args.Y, args.CoordinateSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid coordinates"
		}
		if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "move", X: nx, Y: ny}); err != nil {
			return ToolErrorResult(s.redactor.Redact(err.Error())), "move failed"
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "x": nx, "y": ny}), fmt.Sprintf("move (%.3f, %.3f)", nx, ny)

	case "click", "right_click", "double_click":
		if args.X == nil || args.Y == nil {
			return ToolErrorResult(fmt.Sprintf("mouse %s requires x and y", action)), "missing coordinates"
		}
		nx, ny, err := TranslateCoordinates(*args.X, *args.Y, args.CoordinateSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid coordinates"
		}
		if action == "right_click" {
			btnCode = 2
		}
		clicks := 1
		if action == "double_click" {
			clicks = 2
		}
		if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "move", X: nx, Y: ny}); err != nil {
			return ToolErrorResult(s.redactor.Redact(err.Error())), "click move failed"
		}
		for i := 0; i < clicks; i++ {
			if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "button", Button: btnCode, X: nx, Y: ny, Down: true}); err != nil {
				return ToolErrorResult(s.redactor.Redact(err.Error())), "button down failed"
			}
			if err := sleepContext(ctx, s.stepDelay); err != nil {
				_ = sess.ReleaseAll(context.Background())
				return ToolErrorResult(err.Error()), "canceled during click"
			}
			if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "button", Button: btnCode, X: nx, Y: ny, Down: false}); err != nil {
				_ = sess.ReleaseAll(context.Background())
				return ToolErrorResult(s.redactor.Redact(err.Error())), "button up failed"
			}
			if i+1 < clicks {
				if err := sleepContext(ctx, s.stepDelay*2); err != nil {
					return ToolErrorResult(err.Error()), "canceled between clicks"
				}
			}
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "button": btnCode, "x": nx, "y": ny}), fmt.Sprintf("%s btn=%d (%.3f, %.3f)", action, btnCode, nx, ny)

	case "drag":
		if args.X == nil || args.Y == nil || args.EndX == nil || args.EndY == nil {
			return ToolErrorResult("mouse drag requires x, y, end_x, and end_y"), "missing drag coordinates"
		}
		sx, sy, err := TranslateCoordinates(*args.X, *args.Y, args.CoordinateSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid start coordinates"
		}
		ex, ey, err := TranslateCoordinates(*args.EndX, *args.EndY, args.CoordinateSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid end coordinates"
		}
		if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "move", X: sx, Y: sy}); err != nil {
			return ToolErrorResult(s.redactor.Redact(err.Error())), "drag start move failed"
		}
		if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "button", Button: btnCode, X: sx, Y: sy, Down: true}); err != nil {
			return ToolErrorResult(s.redactor.Redact(err.Error())), "drag press failed"
		}
		const steps = 8
		for step := 1; step <= steps; step++ {
			if err := sleepContext(ctx, s.stepDelay); err != nil {
				_ = sess.ReleaseAll(context.Background())
				return ToolErrorResult(err.Error()), "drag canceled"
			}
			t := float64(step) / float64(steps)
			cx := sx + (ex-sx)*t
			cy := sy + (ey-sy)*t
			if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "move", X: cx, Y: cy}); err != nil {
				_ = sess.ReleaseAll(context.Background())
				return ToolErrorResult(s.redactor.Redact(err.Error())), "drag interrupted"
			}
		}
		if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "button", Button: btnCode, X: ex, Y: ey, Down: false}); err != nil {
			_ = sess.ReleaseAll(context.Background())
			return ToolErrorResult(s.redactor.Redact(err.Error())), "drag release failed"
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "button": btnCode, "from": []float64{sx, sy}, "to": []float64{ex, ey}}), fmt.Sprintf("drag btn=%d (%.3f,%.3f)->(%.3f,%.3f)", btnCode, sx, sy, ex, ey)

	case "scroll":
		ev := input.Event{Type: "wheel", X: -1, Y: -1, DeltaX: args.DeltaX, DeltaY: args.DeltaY}
		if args.X != nil && args.Y != nil {
			nx, ny, err := TranslateCoordinates(*args.X, *args.Y, args.CoordinateSpace, fw, fh)
			if err != nil {
				return ToolErrorResult(err.Error()), "invalid scroll coordinates"
			}
			ev.X, ev.Y = nx, ny
		}
		if err := s.sendCheckedInput(ctx, sess, ev); err != nil {
			return ToolErrorResult(s.redactor.Redact(err.Error())), "scroll failed"
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "delta_x": args.DeltaX, "delta_y": args.DeltaY}), fmt.Sprintf("scroll dx=%.0f dy=%.0f", args.DeltaX, args.DeltaY)

	default:
		return ToolErrorResult(fmt.Sprintf("unsupported mouse action %q", args.Action)), "unsupported mouse action"
	}
}

func (s *Server) toolHubMouseAction(
	ctx context.Context,
	hs *HubSession,
	action string,
	btnCode int,
	xPtr, yPtr, endXPtr, endYPtr *float64,
	deltaX, deltaY float64,
	coordSpace string,
	captureAfterMs int,
	fw, fh int,
) (ToolResult, string, error) {
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s)", reason)), "paused before mouse action", nil
	}
	params := HubMouseParams{
		Normalized:  true,
		FrameWidth:  fw,
		FrameHeight: fh,
	}
	var (
		auditSummary string
		resultMap    map[string]any
	)
	switch action {
	case "move":
		if xPtr == nil || yPtr == nil {
			return ToolErrorResult("mouse move requires x and y"), "missing coordinates", nil
		}
		nx, ny, err := TranslateCoordinates(*xPtr, *yPtr, coordSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid coordinates", nil
		}
		params.Op = "move"
		params.X, params.Y = &nx, &ny
		resultMap = map[string]any{"status": "ok", "action": action, "x": nx, "y": ny}
		auditSummary = fmt.Sprintf("move (%.3f, %.3f)", nx, ny)

	case "click", "right_click", "double_click":
		if xPtr == nil || yPtr == nil {
			return ToolErrorResult(fmt.Sprintf("mouse %s requires x and y", action)), "missing coordinates", nil
		}
		nx, ny, err := TranslateCoordinates(*xPtr, *yPtr, coordSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid coordinates", nil
		}
		op := action
		if action == "click" && btnCode == 2 {
			op = "right_click"
		}
		if op == "right_click" {
			btnCode = 2
		}
		btn := btnCode
		params.Op = op
		params.Button = &btn
		params.X, params.Y = &nx, &ny
		resultMap = map[string]any{"status": "ok", "action": action, "button": btnCode, "x": nx, "y": ny}
		auditSummary = fmt.Sprintf("%s btn=%d (%.3f, %.3f)", action, btnCode, nx, ny)

	case "drag":
		if xPtr == nil || yPtr == nil || endXPtr == nil || endYPtr == nil {
			return ToolErrorResult("mouse drag requires x, y, end_x, and end_y"), "missing drag coordinates", nil
		}
		sx, sy, err := TranslateCoordinates(*xPtr, *yPtr, coordSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid start coordinates", nil
		}
		ex, ey, err := TranslateCoordinates(*endXPtr, *endYPtr, coordSpace, fw, fh)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid end coordinates", nil
		}
		btn := btnCode
		params.Op = "drag"
		params.Button = &btn
		params.X, params.Y = &sx, &sy
		params.ToX, params.ToY = &ex, &ey
		resultMap = map[string]any{"status": "ok", "action": action, "button": btnCode, "from": []float64{sx, sy}, "to": []float64{ex, ey}}
		auditSummary = fmt.Sprintf("drag btn=%d (%.3f,%.3f)->(%.3f,%.3f)", btnCode, sx, sy, ex, ey)

	case "scroll":
		dx, dy := deltaX, deltaY
		params.Op = "scroll"
		params.DeltaX, params.DeltaY = &dx, &dy
		if xPtr != nil && yPtr != nil {
			nx, ny, err := TranslateCoordinates(*xPtr, *yPtr, coordSpace, fw, fh)
			if err != nil {
				return ToolErrorResult(err.Error()), "invalid scroll coordinates", nil
			}
			params.X, params.Y = &nx, &ny
		}
		resultMap = map[string]any{"status": "ok", "action": action, "delta_x": deltaX, "delta_y": deltaY}
		auditSummary = fmt.Sprintf("scroll dx=%.0f dy=%.0f", deltaX, deltaY)

	default:
		return ToolErrorResult(fmt.Sprintf("unsupported mouse action %q", action)), "unsupported mouse action", nil
	}

	hubSummary, err := hs.MouseAction(ctx, params)
	if err != nil {
		return ToolResult{}, action + " failed", err
	}
	s.router.RecordHubSuccess()
	if hubSummary != "" {
		resultMap["summary"] = s.redactor.Redact(hubSummary)
	}
	return s.maybeAttachPostCapture(ctx, hs, captureAfterMs, resultMap), auditSummary, nil
}

func (s *Server) toolKeyboardAction(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device         string   `json:"device"`
		Action         string   `json:"action"`
		Text           string   `json:"text"`
		Key            string   `json:"key"`
		Keys           []string `json:"keys"`
		UseClipboard   bool     `json:"use_clipboard"`
		CaptureAfterMs int      `json:"capture_after_ms"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	if hs, isHub := sess.(*HubSession); isHub {
		res, summary, hubErr := s.toolHubKeyboardAction(ctx, hs, action, args.Text, args.Key, args.Keys, args.UseClipboard, args.CaptureAfterMs)
		if hubErr == nil {
			return res, summary
		}
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, hs, hubErr); failoverErr != nil {
			return *failoverErr, "keyboard failover failed"
		} else if retried {
			sess = directSess
		} else {
			s.handleSessionError(ctx, hs, hubErr)
			return ToolErrorResult(s.redactor.Redact(hubErr.Error())), action + " failed"
		}
	}
	if blocked := s.checkDirectForegroundGuard(ctx, sess); blocked != nil {
		return *blocked, "blocked by sensitive foreground guard"
	}
	switch action {
	case "press_key":
		stroke, ok := ResolveKeyCode(args.Key)
		if !ok {
			return ToolErrorResult(fmt.Sprintf("unsupported key %q", args.Key)), "unsupported key"
		}
		if err := s.sendKeyStroke(ctx, sess, stroke); err != nil {
			_ = sess.ReleaseAll(context.Background())
			return ToolErrorResult(s.redactor.Redact(err.Error())), "press_key failed"
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "code": stroke.Code}), fmt.Sprintf("press_key %s", stroke.Code)

	case "hotkey":
		codes, err := ParseHotkeyCombo(args.Key, args.Keys)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid hotkey"
		}
		pressed := make([]string, 0, len(codes))
		releasePressed := func() {
			for i := len(pressed) - 1; i >= 0; i-- {
				_ = sess.SendInput(context.Background(), input.Event{Type: "key", Code: pressed[i], Down: false})
			}
		}
		for _, code := range codes {
			if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "key", Code: code, Down: true}); err != nil {
				releasePressed()
				return ToolErrorResult(s.redactor.Redact(err.Error())), "hotkey interrupted"
			}
			pressed = append(pressed, code)
			if err := sleepContext(ctx, s.keyDelay); err != nil {
				releasePressed()
				return ToolErrorResult(err.Error()), "hotkey canceled"
			}
		}
		if err := sleepContext(ctx, s.stepDelay); err != nil {
			releasePressed()
			return ToolErrorResult(err.Error()), "hotkey canceled"
		}
		for i := len(pressed) - 1; i >= 0; i-- {
			if err := sess.SendInput(ctx, input.Event{Type: "key", Code: pressed[i], Down: false}); err != nil {
				_ = sess.ReleaseAll(context.Background())
				return ToolErrorResult(s.redactor.Redact(err.Error())), "hotkey release failed"
			}
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "codes": codes}), fmt.Sprintf("hotkey %s", strings.Join(codes, "+"))

	case "type_text":
		if args.Text == "" {
			return ToolErrorResult("type_text requires non-empty text"), "empty text"
		}
		if !utf8.ValidString(args.Text) || strings.ContainsRune(args.Text, 0) {
			return ToolErrorResult("type_text requires valid UTF-8 text without NUL bytes"), "invalid utf-8"
		}
		if len(args.Text) > maxTypeTextBytes {
			return ToolErrorResult(fmt.Sprintf("type_text exceeds maximum length (%d bytes); use clipboard_write for larger text", maxTypeTextBytes)), "text too long"
		}

		// Determine whether all runes map to physical US-QWERTY keystrokes.
		var strokes []KeyStroke
		allKeystrokes := !args.UseClipboard
		if allKeystrokes {
			strokes = make([]KeyStroke, 0, len(args.Text))
			for _, r := range args.Text {
				st, ok := CharToKeyStroke(r)
				if !ok {
					allKeystrokes = false
					break
				}
				strokes = append(strokes, st)
			}
		}

		// Note: Never log raw args.Text in audit summary to avoid leaking passwords or secrets.
		runeCount := utf8.RuneCountInString(args.Text)
		if !allKeystrokes {
			if !sess.Capabilities().Clipboard {
				return ToolErrorResult("text contains non-ASCII characters (or use_clipboard=true), but the remote host does not advertise clipboard support"), fmt.Sprintf("type_text len=%d clipboard unavailable", runeCount)
			}
			if paused, reason := s.supervisor.IsPaused(); paused {
				return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s)", reason)), "paused before type_text paste"
			}
			if err := sess.ClipboardWrite(ctx, args.Text); err != nil {
				return ToolErrorResult(s.redactor.Redact(err.Error())), fmt.Sprintf("type_text paste failed len=%d", runeCount)
			}
			return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "method": "clipboard_paste", "chars": runeCount}), fmt.Sprintf("type_text via clipboard chars=%d", runeCount)
		}

		for _, st := range strokes {
			if err := s.sendKeyStroke(ctx, sess, st); err != nil {
				_ = sess.ReleaseAll(context.Background())
				return ToolErrorResult(s.redactor.Redact(err.Error())), fmt.Sprintf("type_text interrupted chars=%d", runeCount)
			}
		}
		return s.maybeAttachPostCapture(ctx, sess, args.CaptureAfterMs, map[string]any{"status": "ok", "action": action, "method": "keystrokes", "chars": runeCount}), fmt.Sprintf("type_text keystrokes chars=%d", runeCount)

	default:
		return ToolErrorResult(fmt.Sprintf("unsupported keyboard action %q", args.Action)), "unsupported keyboard action"
	}
}

func (s *Server) toolHubKeyboardAction(
	ctx context.Context,
	hs *HubSession,
	action, text, key string,
	keys []string,
	useClipboard bool,
	captureAfterMs int,
) (ToolResult, string, error) {
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s)", reason)), "paused before keyboard action", nil
	}
	var (
		params       HubKeyboardParams
		resultMap    map[string]any
		auditSummary string
	)
	switch action {
	case "press_key":
		stroke, ok := ResolveKeyCode(key)
		if !ok {
			return ToolErrorResult(fmt.Sprintf("unsupported key %q", key)), "unsupported key", nil
		}
		if stroke.Shift {
			params = HubKeyboardParams{Op: "hotkey", Keys: []string{"ShiftLeft", stroke.Code}}
		} else {
			params = HubKeyboardParams{Op: "press_key", Key: stroke.Code}
		}
		resultMap = map[string]any{"status": "ok", "action": action, "code": stroke.Code}
		auditSummary = fmt.Sprintf("press_key %s", stroke.Code)

	case "hotkey":
		codes, err := ParseHotkeyCombo(key, keys)
		if err != nil {
			return ToolErrorResult(err.Error()), "invalid hotkey", nil
		}
		params = HubKeyboardParams{Op: "hotkey", Keys: codes}
		resultMap = map[string]any{"status": "ok", "action": action, "codes": codes}
		auditSummary = fmt.Sprintf("hotkey %s", strings.Join(codes, "+"))

	case "type_text":
		if text == "" {
			return ToolErrorResult("type_text requires non-empty text"), "empty text", nil
		}
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return ToolErrorResult("type_text requires valid UTF-8 text without NUL bytes"), "invalid utf-8", nil
		}
		if len(text) > maxTypeTextBytes {
			return ToolErrorResult(fmt.Sprintf("type_text exceeds maximum length (%d bytes); use clipboard_write for larger text", maxTypeTextBytes)), "text too long", nil
		}
		runeCount := utf8.RuneCountInString(text)
		params = HubKeyboardParams{Op: "type_text", Text: text, UseClipboard: useClipboard}
		resultMap = map[string]any{"status": "ok", "action": action, "chars": runeCount, "use_clipboard": useClipboard}
		// Never log raw text in audit summary.
		auditSummary = fmt.Sprintf("type_text chars=%d", runeCount)

	default:
		return ToolErrorResult(fmt.Sprintf("unsupported keyboard action %q", action)), "unsupported keyboard action", nil
	}

	hubSummary, err := hs.KeyboardAction(ctx, params)
	if err != nil {
		return ToolResult{}, action + " failed", err
	}
	s.router.RecordHubSuccess()
	if hubSummary != "" {
		resultMap["summary"] = s.redactor.Redact(hubSummary)
	}
	return s.maybeAttachPostCapture(ctx, hs, captureAfterMs, resultMap), auditSummary, nil
}

func (s *Server) sendKeyStroke(ctx context.Context, sess SessionBackend, st KeyStroke) error {
	if st.Shift {
		if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "key", Code: "ShiftLeft", Down: true}); err != nil {
			return err
		}
		defer func() {
			_ = sess.SendInput(context.Background(), input.Event{Type: "key", Code: "ShiftLeft", Down: false})
		}()
	}
	if err := s.sendCheckedInput(ctx, sess, input.Event{Type: "key", Code: st.Code, Down: true}); err != nil {
		return err
	}
	if err := sleepContext(ctx, s.keyDelay); err != nil {
		return err
	}
	if err := sess.SendInput(ctx, input.Event{Type: "key", Code: st.Code, Down: false}); err != nil {
		return err
	}
	return sleepContext(ctx, s.keyDelay)
}

func (s *Server) sendCheckedInput(ctx context.Context, sess SessionBackend, ev input.Event) error {
	if paused, reason := s.supervisor.IsPaused(); paused {
		_ = sess.ReleaseAll(context.Background())
		return fmt.Errorf("control paused by local human operator (%s)", reason)
	}
	return sess.SendInput(ctx, ev)
}

func (s *Server) toolClipboardRead(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device   string `json:"device"`
		MaxBytes int    `json:"max_bytes"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	limit := args.MaxBytes
	if limit <= 0 {
		limit = defaultClipboardRead
	}
	if limit > maxMCPClipboardRead {
		limit = maxMCPClipboardRead
	}
	text, err := sess.ClipboardRead(ctx)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "clipboard read failover failed"
		} else if retried {
			sess = directSess
			text, err = sess.ClipboardRead(ctx)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "clipboard read failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	clean := s.redactor.Redact(text)
	truncated := false
	if len(clean) > limit {
		clean = truncateUTF8(clean, limit)
		truncated = true
	}
	payload := map[string]any{
		"text":      clean,
		"bytes":     len(clean),
		"truncated": truncated,
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("read bytes=%d truncated=%v", len(clean), truncated)
}

func (s *Server) toolClipboardWrite(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device string  `json:"device"`
		Text   *string `json:"text"`
		Paste  *bool   `json:"paste"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	if args.Text == nil {
		return ToolErrorResult("clipboard_write requires text"), "missing text"
	}
	text := *args.Text
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return ToolErrorResult("clipboard_write requires valid UTF-8 text without NUL bytes"), "invalid utf-8"
	}
	if len(text) > maxMCPClipboardWrite {
		return ToolErrorResult(fmt.Sprintf("clipboard_write text exceeds maximum %d bytes", maxMCPClipboardWrite)), "text too large"
	}
	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s)", reason)), "paused before clipboard write"
	}
	if blocked := s.checkDirectForegroundGuard(ctx, sess); blocked != nil {
		return *blocked, "blocked by sensitive foreground guard"
	}

	paste := true
	if args.Paste != nil {
		paste = *args.Paste
	}
	writeOn := func(target SessionBackend) (error, *ToolResult) {
		if !paste {
			wo, ok := target.(ClipboardWriteOnlyBackend)
			if !ok {
				r := ToolErrorResult("current session backend does not support clipboard write without paste")
				return nil, &r
			}
			return wo.ClipboardWriteOnly(ctx, text), nil
		}
		return target.ClipboardWrite(ctx, text), nil
	}
	err, unsupRes := writeOn(sess)
	if unsupRes != nil {
		return *unsupRes, "write-only unsupported"
	}
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "clipboard write failover failed"
		} else if retried {
			sess = directSess
			if blocked := s.checkDirectForegroundGuard(ctx, sess); blocked != nil {
				return *blocked, "blocked by sensitive foreground guard"
			}
			err, unsupRes = writeOn(sess)
			if unsupRes != nil {
				return *unsupRes, "write-only unsupported"
			}
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), fmt.Sprintf("write failed bytes=%d", len(text))
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	note := "text written to remote clipboard and pasted via Linzhuo clipboard-paste"
	if !paste {
		note = "text written to remote clipboard without pasting"
	}
	payload := map[string]any{
		"status": "ok",
		"bytes":  len(text),
		"paste":  paste,
		"note":   note,
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("wrote bytes=%d paste=%v", len(text), paste)
}

func (s *Server) toolSendFile(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device    string `json:"device"`
		LocalPath string `json:"local_path"`
		Filename  string `json:"filename"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	localPath := strings.TrimSpace(args.LocalPath)
	if localPath == "" {
		return ToolErrorResult("send_file requires local_path"), "missing local_path"
	}
	if strings.ContainsRune(localPath, 0) {
		return ToolErrorResult("local_path contains invalid NUL byte"), "invalid local_path"
	}
	if localPath == "~" || strings.HasPrefix(localPath, "~/") || strings.HasPrefix(localPath, `~\`) {
		if home, err := resolveMCPUserHomeDir(); err == nil && home != "" {
			localPath = filepath.Join(home, strings.TrimLeft(localPath[1:], `/\`))
		}
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return ToolErrorResult(fmt.Sprintf("cannot access local_path: %s", s.redactor.Redact(err.Error()))), "local file inaccessible"
	}
	if !info.Mode().IsRegular() {
		return ToolErrorResult("local_path must point to a regular file (directories and special files are not supported)"), "non-regular file"
	}
	if info.Size() > maxMCPSendFileBytes {
		return ToolErrorResult(fmt.Sprintf("file size (%d bytes) exceeds maximum allowed %d MiB", info.Size(), maxMCPSendFileBytes>>20)), "file too large"
	}

	rawName := strings.TrimSpace(args.Filename)
	if rawName == "" {
		rawName = filepath.Base(localPath)
	}
	filename, nameErr := transfer.ParseName(url.PathEscape(rawName))
	if nameErr != nil {
		return ToolErrorResult(fmt.Sprintf("invalid target filename: %s", nameErr.Error())), "invalid filename"
	}

	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s)", reason)), "paused before send_file"
	}

	res, err := sess.SendFile(ctx, filename, localPath, info.Size())
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, fmt.Sprintf("send_file failover failed (%s)", filename)
		} else if retried {
			sess = directSess
			res, err = sess.SendFile(ctx, filename, localPath, info.Size())
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), fmt.Sprintf("send_file failed (%s)", filename)
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}
	savedName := s.redactor.Redact(res.Filename)
	if savedName == "" {
		savedName = filename
	}
	remoteDir := s.redactor.Redact(res.RemoteDir)
	if remoteDir == "" {
		remoteDir = "Downloads/Linzhuo"
	}
	payload := map[string]any{
		"status":     "ok",
		"filename":   savedName,
		"size":       res.Size,
		"sha256":     res.SHA256,
		"remote_dir": remoteDir,
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("sent %s (%d bytes)", savedName, res.Size)
}

func (s *Server) toolFetchFile(ctx context.Context, raw json.RawMessage) (ToolResult, string) {
	var args struct {
		Device     string `json:"device"`
		RemotePath string `json:"remote_path"`
		LocalDir   string `json:"local_dir"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return ToolErrorResult(err.Error()), "invalid arguments"
	}
	remotePath := strings.TrimSpace(args.RemotePath)
	if remotePath == "" {
		return ToolErrorResult("fetch_file requires remote_path (absolute path or \"latest-download\")"), "missing remote_path"
	}
	if strings.ContainsRune(remotePath, 0) {
		return ToolErrorResult("remote_path contains invalid NUL byte"), "invalid remote_path"
	}

	sess, _, _, errRes := s.resolveToolSession(ctx, args.Device)
	if errRes != nil {
		return *errRes, "not connected"
	}

	localDir, err := resolveLocalFetchDir(args.LocalDir)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), "invalid local_dir"
	}

	fetched, err := sess.FetchFile(ctx, remotePath)
	if err != nil {
		if directSess, _, _, retried, failoverErr := s.maybeFailoverHubSessionError(ctx, sess, err); failoverErr != nil {
			return *failoverErr, "fetch_file failover failed"
		} else if retried {
			sess = directSess
			fetched, err = sess.FetchFile(ctx, remotePath)
		}
	}
	if err != nil {
		s.handleSessionError(ctx, sess, err)
		return ToolErrorResult(s.redactor.Redact(err.Error())), "fetch_file failed"
	}
	if _, isHub := sess.(*HubSession); isHub {
		s.router.RecordHubSuccess()
	}

	safeFilename := sanitizeFetchedFilename(fetched.Filename)
	savedPath, finalName, err := saveFetchedFileAtomically(localDir, safeFilename, fetched.Data)
	if err != nil {
		return ToolErrorResult(fmt.Sprintf("failed to save fetched file locally: %s", s.redactor.Redact(err.Error()))), "local save failed"
	}

	shaHex := strings.ToLower(strings.TrimSpace(fetched.SHA256))
	if shaHex == "" {
		sum := sha256.Sum256(fetched.Data)
		shaHex = hex.EncodeToString(sum[:])
	}
	mimeType := strings.TrimSpace(fetched.MimeType)
	if mimeType == "" {
		mimeType = mime.TypeByExtension(strings.ToLower(filepath.Ext(finalName)))
	}
	if mimeType == "" && len(fetched.Data) > 0 {
		sniff := fetched.Data
		if len(sniff) > 512 {
			sniff = sniff[:512]
		}
		mimeType = http.DetectContentType(sniff)
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	payload := map[string]any{
		"saved_path": s.redactor.Redact(savedPath),
		"filename":   s.redactor.Redact(finalName),
		"size":       len(fetched.Data),
		"sha256":     shaHex,
		"mime_type":  s.redactor.Redact(mimeType),
	}
	s.annotateRouteMeta(payload, sess)
	return ToolJSONResult(payload), fmt.Sprintf("fetched %s (%d bytes)", finalName, len(fetched.Data))
}

var (
	resolveMCPUserDownloadsDir = platformUserDownloadsDir
	resolveMCPUserHomeDir      = platformUserHomeDir
)

func resolveLocalFetchDir(raw string) (string, error) {
	dir := strings.TrimSpace(raw)
	if dir != "" {
		if strings.ContainsRune(dir, 0) {
			return "", errors.New("local_dir contains invalid NUL byte")
		}
		if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
			if home, err := resolveMCPUserHomeDir(); err == nil && home != "" {
				dir = filepath.Join(home, strings.TrimLeft(dir[1:], `/\`))
			}
		}
		dir = filepath.Clean(dir)
	} else {
		if dl, err := resolveMCPUserDownloadsDir(); err == nil && strings.TrimSpace(dl) != "" {
			dir = filepath.Join(dl, "Linzhuo-MCP")
		} else {
			dir = filepath.Join(os.TempDir(), "linzhuo-mcp")
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("cannot create local_dir: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("local_dir must be a directory")
	}
	return dir, nil
}

func sanitizeFetchedFilename(raw string) string {
	base := strings.TrimSpace(filepath.Base(strings.ReplaceAll(raw, "\\", "/")))
	if valid, err := transfer.ParseName(url.PathEscape(base)); err == nil && valid != "" {
		return valid
	}
	return "fetched-file"
}

func saveFetchedFileAtomically(dir, filename string, data []byte) (string, string, error) {
	tmp, err := os.CreateTemp(dir, ".linzhuo-mcp-fetch-*.part")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmp.Chmod(0o600)
	if len(data) > 0 {
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			return "", "", err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", "", err
	}
	if err := tmp.Close(); err != nil {
		return "", "", err
	}

	ext := filepath.Ext(filename)
	if ext == filename {
		ext = ""
	}
	stem := strings.TrimSuffix(filename, ext)
	for attempt := 1; attempt <= 10000; attempt++ {
		candidate := filename
		if attempt > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, attempt, ext)
		}
		dst := filepath.Join(dir, candidate)
		// Hard link fails atomically with os.ErrExist if dst already exists,
		// preventing silent overwrites even under concurrent fetches.
		if err := os.Link(tmpPath, dst); err == nil {
			_ = os.Remove(tmpPath)
			cleanup = false
			return dst, candidate, nil
		} else if !errors.Is(err, os.ErrExist) {
			// Fallback on filesystems where hard links are unsupported: check O_EXCL creation.
			f, openErr := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if openErr == nil {
				_, wErr := f.Write(data)
				cErr := f.Close()
				if wErr == nil && cErr == nil {
					_ = os.Remove(tmpPath)
					cleanup = false
					return dst, candidate, nil
				}
				_ = os.Remove(dst)
				return "", "", errors.Join(wErr, cErr)
			}
			if !errors.Is(openErr, os.ErrExist) {
				return "", "", openErr
			}
		}
	}
	return "", "", errors.New("too many colliding files with the same name in local_dir")
}

func parseMouseButton(raw string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "left":
		return 0, nil
	case "middle":
		return 1, nil
	case "right":
		return 2, nil
	default:
		return 0, fmt.Errorf("invalid mouse button %q (expected left, middle, or right)", raw)
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
