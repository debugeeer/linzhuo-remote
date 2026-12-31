package mcp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// RouteHub indicates the MCP operation was served by the configured Host AI Hub.
	RouteHub = "hub"
	// RouteDirect indicates pure direct LAN mode (no Host AI Hub configured).
	RouteDirect = "direct"
	// RouteDirectFallback indicates the configured Host AI Hub is unreachable
	// and the operation transparently failed over to a locally paired
	// trusted-circle peer.
	RouteDirectFallback = "direct-fallback"

	// HubStatusOnline indicates the configured Host AI Hub is reachable.
	HubStatusOnline = "online"
	// HubStatusOffline indicates the configured Host AI Hub is unreachable.
	HubStatusOffline = "offline"

	// DefaultHubProbeCooldown is the default window during which consecutive
	// MCP calls skip dialing an offline Host AI Hub to avoid repeated TCP stalls.
	DefaultHubProbeCooldown = 15 * time.Second

	// EnvDirectFallback opts out of automatic trusted-circle direct fallback
	// when set to "0", "false", "no", or "off" (default enabled).
	EnvDirectFallback = "LINZHUO_MCP_DIRECT_FALLBACK"
)

// HubTransportError represents a transport/reachability failure contacting the
// Host AI Hub (connection refused, dial timeout, EOF/reset before HTTP response).
// Message is always redacted via SecretRedactor.
type HubTransportError struct {
	Message string
}

func (e *HubTransportError) Error() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		return "Host AI Hub unreachable"
	}
	return e.Message
}

// HubHTTPError represents a non-200 HTTP response from the Host AI Hub or an
// intervening gateway, preserving the HTTP status code for strict failover
// policy decisions while keeping Error() fully secret-redacted.
type HubHTTPError struct {
	StatusCode int
	Message    string
	Gateway    bool
}

func (e *HubHTTPError) Error() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		if e != nil && e.StatusCode != 0 {
			return fmt.Sprintf("Hub request failed (HTTP %d)", e.StatusCode)
		}
		return "Hub request failed"
	}
	return e.Message
}

// DirectFallbackEnabledByEnv reports whether LINZHUO_MCP_DIRECT_FALLBACK
// permits automatic trusted-circle direct fallback (defaults to true).
func DirectFallbackEnabledByEnv() bool {
	val, ok := os.LookupEnv(EnvDirectFallback)
	if !ok {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "0", "false", "no", "off", "disable", "disabled":
		return false
	default:
		return true
	}
}

func isGatewayHTTPStatus(status int) bool {
	return status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

func isTLSSecurityError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrHubFingerprint) {
		return true
	}
	var (
		unknownAuth x509.UnknownAuthorityError
		certInvalid x509.CertificateInvalidError
		hostErr     x509.HostnameError
		sysRoots    x509.SystemRootsError
		recordHdr   tls.RecordHeaderError
		alertErr    tls.AlertError
		certVerify  *tls.CertificateVerificationError
	)
	return errors.As(err, &unknownAuth) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &sysRoots) ||
		errors.As(err, &recordHdr) ||
		errors.As(err, &alertErr) ||
		errors.As(err, &certVerify)
}

func isNetworkOrReachabilityError(ctx context.Context, err error) bool {
	if err == nil || isTLSSecurityError(err) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	return false
}

func classifyHubDoError(ctx context.Context, err error, prefix string, redact func(string) string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrHubFingerprint) {
		return ErrHubFingerprint
	}
	redacted := RedactSecrets(err.Error())
	if redact != nil {
		redacted = redact(err.Error())
	}
	msg := fmt.Sprintf("%s: %s", prefix, redacted)
	if isNetworkOrReachabilityError(ctx, err) {
		return &HubTransportError{Message: msg}
	}
	return errors.New(msg)
}

// IsHubFallbackEligibleError enforces the strict security boundary for automatic
// direct fallback:
//   - Returns true ONLY for Hub transport/reachability failures (net.Error,
//     connection refused, dial timeout, EOF/reset before HTTP response) and
//     genuine 502/503/504 gateway availability failures.
//   - NEVER returns true for 401/403 (auth/permission/read-only/sensitive guard),
//     409/410/423 (human takeover / pause / termination), ErrHubFingerprint
//     (TLS fingerprint mismatch / MITM), 400/404 from a live Hub, or caller
//     context cancellation.
func IsHubFallbackEligibleError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrHubFingerprint) || isTLSSecurityError(err) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}

	var hce *HubCommandError
	if errors.As(err, &hce) {
		if hce.Paused || hce.Terminated || hce.ReadOnly {
			return false
		}
		if hce.StatusCode >= 400 && hce.StatusCode < 500 {
			return false
		}
		// 503/504 on /hub/v1/command indicate Host Hub / Viewer unavailability;
		// JSON-relayed 502 from a live Hub carries a remote-device error (such as
		// sensitive file path policy denial) and must NOT trigger fallback.
		return hce.StatusCode == http.StatusServiceUnavailable || hce.StatusCode == http.StatusGatewayTimeout
	}

	var hhe *HubHTTPError
	if errors.As(err, &hhe) {
		if hhe.StatusCode >= 400 && hhe.StatusCode < 500 {
			return false
		}
		return hhe.Gateway && isGatewayHTTPStatus(hhe.StatusCode)
	}

	var hte *HubTransportError
	if errors.As(err, &hte) {
		return true
	}

	return isNetworkOrReachabilityError(nil, err)
}

// isLiveHubHTTPRejection reports whether err came from a live, reachable Host
// Hub that explicitly rejected the request (4xx or structured Hub control error).
func isLiveHubHTTPRejection(err error) bool {
	if err == nil || errors.Is(err, ErrHubFingerprint) || isTLSSecurityError(err) {
		return false
	}
	var hce *HubCommandError
	if errors.As(err, &hce) {
		if hce.Paused || hce.Terminated || hce.ReadOnly {
			return true
		}
		if hce.StatusCode >= 400 && hce.StatusCode < 500 {
			return true
		}
		if hce.StatusCode == http.StatusBadGateway {
			return true
		}
	}
	var hhe *HubHTTPError
	if errors.As(err, &hhe) {
		return hhe.StatusCode >= 400 && hhe.StatusCode < 500
	}
	return false
}

// FailoverRouter manages Host AI Hub priority, offline health cooldown, and
// automatic recovery back to Hub once the Host PC returns online.
type FailoverRouter struct {
	hub           *HubClient
	disabled      bool
	probeCooldown time.Duration
	nowFn         func() time.Time

	mu              sync.RWMutex
	hubOffline      bool
	hubOfflineUntil time.Time
	lastHubErr      string
	lastRoute       string
}

// NewFailoverRouter creates a failover router for hub. When hub is nil, the
// router operates in pure direct mode.
func NewFailoverRouter(hub *HubClient, disabled bool, probeCooldown time.Duration, nowFn func() time.Time) *FailoverRouter {
	if probeCooldown <= 0 {
		probeCooldown = DefaultHubProbeCooldown
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	initialRoute := RouteDirect
	if hub != nil {
		initialRoute = RouteHub
	}
	return &FailoverRouter{
		hub:           hub,
		disabled:      disabled,
		probeCooldown: probeCooldown,
		nowFn:         nowFn,
		lastRoute:     initialRoute,
	}
}

func (r *FailoverRouter) now() time.Time {
	if r != nil && r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now()
}

// HasHub reports whether a Host AI Hub client is configured.
func (r *FailoverRouter) HasHub() bool {
	return r != nil && r.hub != nil
}

// Enabled reports whether automatic direct trusted-circle fallback is active.
func (r *FailoverRouter) Enabled() bool {
	return r != nil && r.hub != nil && !r.disabled && DirectFallbackEnabledByEnv()
}

// ShouldTryHub reports whether the next MCP operation should attempt the Host
// AI Hub (always true when online, when fallback is disabled, or when the
// offline probe cooldown has elapsed).
func (r *FailoverRouter) ShouldTryHub() bool {
	if !r.HasHub() {
		return false
	}
	if !r.Enabled() {
		return true
	}
	r.mu.RLock()
	offline := r.hubOffline
	until := r.hubOfflineUntil
	r.mu.RUnlock()
	if !offline {
		return true
	}
	return !r.now().Before(until)
}

// IsInOfflineCooldown reports whether Hub is currently marked offline and its
// probe cooldown has not yet expired.
func (r *FailoverRouter) IsInOfflineCooldown() bool {
	if !r.Enabled() {
		return false
	}
	r.mu.RLock()
	offline := r.hubOffline
	until := r.hubOfflineUntil
	r.mu.RUnlock()
	return offline && r.now().Before(until)
}

// RecordHubSuccess marks the Host AI Hub online and clears any offline cooldown.
func (r *FailoverRouter) RecordHubSuccess() {
	if !r.HasHub() {
		return
	}
	r.mu.Lock()
	r.hubOffline = false
	r.hubOfflineUntil = time.Time{}
	r.lastHubErr = ""
	r.lastRoute = RouteHub
	r.mu.Unlock()
}

// RecordHubFailure classifies err against the strict failover security boundary.
// It returns true ONLY when err is an eligible transport/gateway failure AND
// direct fallback is enabled.
func (r *FailoverRouter) RecordHubFailure(err error, redactor *SecretRedactor) bool {
	if !r.HasHub() || err == nil {
		return false
	}
	if !IsHubFallbackEligibleError(err) {
		if isLiveHubHTTPRejection(err) {
			r.mu.Lock()
			r.hubOffline = false
			r.hubOfflineUntil = time.Time{}
			r.lastHubErr = ""
			r.lastRoute = RouteHub
			r.mu.Unlock()
		}
		return false
	}

	now := r.now()
	enabled := r.Enabled()
	redacted := redactError(redactor, err)
	r.mu.Lock()
	r.hubOffline = true
	r.hubOfflineUntil = now.Add(r.probeCooldown)
	r.lastHubErr = redacted
	if enabled {
		r.lastRoute = RouteDirectFallback
	} else {
		r.lastRoute = RouteHub
	}
	r.mu.Unlock()

	// Drop stale idle keep-alive sockets so the next post-cooldown probe dials cleanly.
	r.hub.Close()
	return enabled
}

// StatusSnapshot returns the current route, hub_status, redacted last Hub error,
// and remaining offline cooldown milliseconds.
func (r *FailoverRouter) StatusSnapshot() (route, hubStatus, lastErr string, retryAfterMs int64) {
	if !r.HasHub() {
		return RouteDirect, "", "", 0
	}
	enabled := r.Enabled()
	now := r.now()
	r.mu.RLock()
	offline := r.hubOffline
	until := r.hubOfflineUntil
	lastErr = r.lastHubErr
	r.mu.RUnlock()

	if offline {
		if rem := until.Sub(now); rem > 0 {
			retryAfterMs = rem.Milliseconds()
		}
		if enabled {
			return RouteDirectFallback, HubStatusOffline, lastErr, retryAfterMs
		}
		return RouteHub, HubStatusOffline, lastErr, retryAfterMs
	}
	return RouteHub, HubStatusOnline, "", 0
}

// LastHubError returns the latest secret-redacted Hub reachability error.
func (r *FailoverRouter) LastHubError() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastHubErr
}

// --- Server-side Failover & Trusted-Circle Direct Execution Helpers ---

func (s *Server) routeAndHubStatusForSession(sess SessionBackend) (string, string) {
	if s.hub == nil {
		return RouteDirect, ""
	}
	if _, isHub := sess.(*HubSession); isHub {
		return RouteHub, HubStatusOnline
	}
	if sess != nil {
		return RouteDirectFallback, HubStatusOffline
	}
	route, hubStatus, _, _ := s.router.StatusSnapshot()
	return route, hubStatus
}

func (s *Server) annotateRouteMeta(meta map[string]any, sess SessionBackend) {
	if meta == nil || s.hub == nil {
		return
	}
	route, hubStatus := s.routeAndHubStatusForSession(sess)
	meta["route"] = route
	meta["hub_status"] = hubStatus
}

func (s *Server) detachSessionLocally(ctx context.Context, key string, target SessionBackend, skipHubDisconnect bool) {
	if target == nil {
		return
	}
	s.mu.Lock()
	var remaining SessionBackend
	if slot := s.clientSessions[key]; slot != nil {
		for devID, b := range slot.devices {
			if b != nil && b.session == target {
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

	if skipHubDisconnect {
		if hs, ok := target.(*HubSession); ok {
			hs.MarkDetached()
		}
	}
	closeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_ = target.ReleaseAll(closeCtx)
	_ = target.Close(closeCtx)
	s.syncSupervisorSession(remaining)
}

func (s *Server) toolListDevicesDirectFallback(ctx context.Context, scan bool, groupFilter, connectedID string, paused bool) (ToolResult, string) {
	if groupFilter != "" {
		return ToolErrorResult("Host AI Hub is offline; device group filtering requires Hub mode (groups are managed by Host Hub). Call list_devices without group to view locally paired trusted-circle devices."), "hub offline: group filter unavailable"
	}
	devices, err := s.resolver.ListTrusted(ctx, scan, connectedID)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), "direct fallback device listing failed"
	}
	payload := map[string]any{
		"mode":                "hub",
		"route":               RouteDirectFallback,
		"hub_status":          HubStatusOffline,
		"hub_address":         s.hub.Address(),
		"hub_id":              s.hub.SafeID(),
		"groups":              []string{},
		"devices":             devices,
		"count":               len(devices),
		"connected_device_id": connectedID,
		"paused":              paused,
		"read_only":           s.supervisor.IsReadOnly(),
		"allowlist_active":    s.allowlistActive(),
	}
	if hubErr := s.router.LastHubError(); hubErr != "" {
		payload["hub_error"] = s.redactor.Redact(hubErr)
	}
	return ToolJSONResult(payload), fmt.Sprintf("direct-fallback scan=%v count=%d", scan, len(devices))
}

func (s *Server) connectDeviceForSlot(ctx context.Context, rawSelector, preset string, replaceExisting bool) (ToolResult, string) {
	if s.hub == nil {
		rawArgs, _ := json.Marshal(map[string]string{"device": rawSelector, "preset": preset})
		return s.toolConnectDevice(ctx, rawArgs)
	}
	if s.router.ShouldTryHub() {
		res, summary, hubErr := s.tryConnectDeviceViaHub(ctx, rawSelector, replaceExisting)
		if hubErr == nil {
			return res, summary
		}
		if !s.router.RecordHubFailure(hubErr, s.redactor) {
			return ToolErrorResult(s.redactor.Redact(hubErr.Error())), summary
		}
	}
	return s.connectDeviceDirectFallback(ctx, rawSelector, preset, replaceExisting)
}

func (s *Server) connectDeviceDirectFallback(ctx context.Context, rawSelector, preset string, replaceExisting bool) (ToolResult, string) {
	selector := strings.TrimSpace(rawSelector)
	if selector == "" {
		return ToolErrorResult("device selector is required; pass a device id or name from list_devices"), "empty selector"
	}
	if paused, reason := s.supervisor.IsPaused(); paused {
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator (%s); connection aborted", reason)), "paused before direct fallback connect"
	}

	target, err := s.resolver.ResolveTrustedForConnect(ctx, selector)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), "direct fallback resolve rejected"
	}

	if replaceExisting {
		s.disconnectActive(ctx, "")
	}

	preset = strings.TrimSpace(preset)
	if preset == "" {
		preset = "balanced"
	}
	sess, err := s.dialer(ctx, target, preset)
	if err != nil {
		return ToolErrorResult(s.redactor.Redact(err.Error())), fmt.Sprintf("direct-fallback connect failed device=%s", target.Public.ID)
	}

	if paused, reason := s.supervisor.IsPaused(); paused {
		_ = sess.Close(context.Background())
		return ToolErrorResult(fmt.Sprintf("control paused by local human operator during connect (%s); session closed", reason)), "paused during direct fallback connect"
	}

	s.attachSessionWithMode(clientSlotKey(ctx), sess, replaceExisting, true)
	dev := sess.Device()
	caps := sess.Capabilities()
	hostOS := dev.OS
	if hostOS == "" {
		hostOS = caps.HostOS
	}
	payload := map[string]any{
		"status":       "connected",
		"mode":         "hub",
		"route":        RouteDirectFallback,
		"hub_status":   HubStatusOffline,
		"device":       dev,
		"host_os":      hostOS,
		"capabilities": caps,
		"preset":       preset,
		"read_only":    s.supervisor.IsReadOnly(),
		"monitor_url":  s.supervisor.URL(),
	}
	if hubErr := s.router.LastHubError(); hubErr != "" {
		payload["hub_error"] = s.redactor.Redact(hubErr)
	}
	return ToolJSONResult(payload), fmt.Sprintf("direct-fallback device=%s (%s) preset=%s", dev.Name, dev.ID, preset)
}

func (s *Server) dialTrustedFallbackPeer(ctx context.Context, dev PublicDevice, preset string) (SessionBackend, error) {
	if strings.TrimSpace(preset) == "" {
		preset = "balanced"
	}
	var (
		target ResolvedTarget
		err    error
	)
	if id := strings.TrimSpace(dev.ID); id != "" {
		target, err = s.resolver.ResolveTrustedForConnect(ctx, id)
	} else {
		err = errors.New("missing device id")
	}
	if err != nil && strings.TrimSpace(dev.Name) != "" && !strings.EqualFold(strings.TrimSpace(dev.Name), strings.TrimSpace(dev.ID)) {
		if !strings.Contains(err.Error(), "--allow-device") {
			if byName, nameErr := s.resolver.ResolveTrustedForConnect(ctx, dev.Name); nameErr == nil {
				target, err = byName, nil
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return s.dialer(ctx, target, preset)
}

func (s *Server) reconcileBoundSession(ctx context.Context, key string, b *boundDeviceSession) (SessionBackend, int, int, *ToolResult) {
	if b == nil || b.session == nil {
		res := ToolErrorResult("no remote device connected; call connect_device first or pass device")
		return nil, 0, 0, &res
	}
	sess := b.session
	fw, fh := b.frameW, b.frameH
	if fw <= 0 || fh <= 0 {
		fw, fh = sess.FrameSize()
	}
	if s.hub == nil || s.router == nil {
		return sess, fw, fh, nil
	}

	if b.viaFallback {
		if !s.router.ShouldTryHub() {
			return sess, fw, fh, nil
		}
		return s.probeHubAndPromoteSession(ctx, key, sess, fw, fh)
	}

	if hs, isHub := sess.(*HubSession); isHub && s.router.IsInOfflineCooldown() {
		return s.failoverHubSession(ctx, key, hs, fw, fh, nil)
	}
	return sess, fw, fh, nil
}

func (s *Server) probeHubAndPromoteSession(ctx context.Context, key string, directSess SessionBackend, prevW, prevH int) (SessionBackend, int, int, *ToolResult) {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_, err := s.hub.Status(probeCtx)
	cancel()
	if err != nil {
		if s.router.RecordHubFailure(err, s.redactor) {
			// Hub is still unreachable; cooldown refreshed, continue smoothly on direct session.
			return directSess, prevW, prevH, nil
		}
		// Hub responded with a non-fallback rejection (401/403/ErrHubFingerprint) or
		// fallback was disabled. Drop the direct session so we never bypass a live Hub.
		s.detachSessionLocally(ctx, key, directSess, false)
		res := ToolErrorResult(s.redactor.Redact(err.Error()))
		return nil, 0, 0, &res
	}

	// Hub is back online! Release the direct peer's single-session slot before
	// asking the Host Hub to connect.
	dev := directSess.Device()
	s.router.RecordHubSuccess()
	s.detachSessionLocally(ctx, key, directSess, false)

	selector := strings.TrimSpace(dev.ID)
	if selector == "" {
		selector = strings.TrimSpace(dev.Name)
	}
	hubSess, connErr := s.hub.Connect(ctx, selector, s.supervisor.IsReadOnly())
	if connErr != nil && strings.TrimSpace(dev.Name) != "" && !strings.EqualFold(selector, strings.TrimSpace(dev.Name)) {
		var hhe *HubHTTPError
		if errors.As(connErr, &hhe) && hhe.StatusCode == http.StatusNotFound {
			hubSess, connErr = s.hub.Connect(ctx, dev.Name, s.supervisor.IsReadOnly())
		}
	}
	if connErr != nil {
		if s.router.RecordHubFailure(connErr, s.redactor) {
			// Hub went offline again mid-promotion; re-establish direct fallback.
			reDialed, dialErr := s.dialTrustedFallbackPeer(ctx, dev, "balanced")
			if dialErr != nil {
				res := ToolErrorResult(s.redactor.Redact(fmt.Sprintf("Host Hub unreachable (%s) and direct trusted-peer fallback failed: %s", connErr.Error(), dialErr.Error())))
				return nil, 0, 0, &res
			}
			s.attachSessionWithMode(key, reDialed, false, true)
			fw, fh := reDialed.FrameSize()
			if fw <= 0 || fh <= 0 {
				fw, fh = prevW, prevH
			}
			return reDialed, fw, fh, nil
		}
		res := ToolErrorResult(s.redactor.Redact(connErr.Error()))
		return nil, 0, 0, &res
	}

	s.router.RecordHubSuccess()
	s.attachSessionWithMode(key, hubSess, false, false)
	fw, fh := hubSess.FrameSize()
	if fw <= 0 || fh <= 0 {
		fw, fh = prevW, prevH
	}
	return hubSess, fw, fh, nil
}

func (s *Server) failoverHubSession(ctx context.Context, key string, hs *HubSession, prevW, prevH int, cause error) (SessionBackend, int, int, *ToolResult) {
	dev := hs.Device()
	s.detachSessionLocally(ctx, key, hs, true)

	directSess, err := s.dialTrustedFallbackPeer(ctx, dev, "balanced")
	if err != nil {
		hubMsg := s.router.LastHubError()
		if cause != nil {
			hubMsg = s.redactor.Redact(cause.Error())
		}
		msg := fmt.Sprintf("Host AI Hub is offline (%s) and direct trusted-circle fallback for %q failed: %s", hubMsg, dev.Name, err.Error())
		res := ToolErrorResult(s.redactor.Redact(msg))
		return nil, 0, 0, &res
	}

	s.attachSessionWithMode(key, directSess, false, true)
	fw, fh := directSess.FrameSize()
	if fw <= 0 || fh <= 0 {
		fw, fh = prevW, prevH
	}
	return directSess, fw, fh, nil
}

// maybeFailoverHubSessionError checks whether an error returned by an active
// HubSession is an eligible Hub transport/gateway failure. When eligible and
// fallback is enabled, it transparently switches the client slot to a direct
// trusted-circle peer session so the caller can retry the operation once.
func (s *Server) maybeFailoverHubSessionError(ctx context.Context, sess SessionBackend, err error) (SessionBackend, int, int, bool, *ToolResult) {
	if s.hub == nil || s.router == nil || err == nil {
		return nil, 0, 0, false, nil
	}
	hs, isHub := sess.(*HubSession)
	if !isHub {
		return nil, 0, 0, false, nil
	}
	if !s.router.RecordHubFailure(err, s.redactor) {
		return nil, 0, 0, false, nil
	}
	fw, fh := hs.FrameSize()
	directSess, dfw, dfh, errRes := s.failoverHubSession(ctx, clientSlotKey(ctx), hs, fw, fh, err)
	if errRes != nil {
		return nil, 0, 0, false, errRes
	}
	return directSess, dfw, dfh, true, nil
}
