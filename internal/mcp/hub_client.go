package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

const (
	hubScheme               = "linzhuo-hub"
	minHubTokenHexChars     = 32
	maxHubResponseBytes     = 24 << 20 // 24 MiB to safely accommodate base64 PNG screenshots
	maxHubFileResponseBytes = 48 << 20 // 48 MiB to safely accommodate 32 MiB fetched files (binary or base64 JSON)
	hubHTTPTimeout          = 25 * time.Second
	hubFileHTTPTimeout      = 120 * time.Second
	noSavedHubConfigMsg     = "no saved Linzhuo Hub credentials found; open Linzhuo -> Settings -> AI Hub on your controller PC, enable AI Hub, and click Authorize for this device"
)

// ErrHubFingerprint indicates that the Hub's TLS peer certificate SHA-256
// fingerprint does not match the saved Hub pairing configuration.
var ErrHubFingerprint = errors.New("hub TLS certificate SHA-256 fingerprint does not match saved config")

// HubConfig holds the locally persisted connection and pinning credentials for
// a Linzhuo Host Hub. Never serialize HubConfig into MCP tool output or logs.
type HubConfig struct {
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
	Name        string `json:"name,omitempty"`
}

// SafeID returns the 12-character lowercase hex fingerprint prefix safe to
// display in logs, CLI confirmations, and MCP status responses.
func (c HubConfig) SafeID() string {
	return safeIDFromHex(c.Fingerprint)
}

// URI reconstructs the canonical linzhuo-hub:// pairing URI (sensitive; use
// only for registering into SecretRedactor or tests).
func (c HubConfig) URI() string {
	addr := strings.TrimSpace(c.Address)
	fp := strings.ToLower(strings.TrimSpace(c.Fingerprint))
	tok := strings.TrimSpace(c.Token)
	if addr == "" || fp == "" || tok == "" {
		return ""
	}
	return (&url.URL{
		Scheme:   hubScheme,
		Host:     addr,
		Path:     "/" + fp,
		Fragment: tok,
	}).String()
}

// Validate normalizes and verifies all fields of HubConfig. Error messages
// intentionally omit tokens and raw URIs.
func (c *HubConfig) Validate() error {
	if c == nil {
		return errors.New("hub config is nil")
	}
	addr, err := validateHubAddress(c.Address)
	if err != nil {
		return err
	}
	fp, err := normalizeHubFingerprint(c.Fingerprint)
	if err != nil {
		return err
	}
	tok, err := validateHubToken(c.Token)
	if err != nil {
		return err
	}
	c.Address = addr
	c.Fingerprint = fp
	c.Token = tok
	c.Name = strings.TrimSpace(c.Name)
	return nil
}

// ParseHubURI parses and validates a Linzhuo Hub pairing URI of the exact form:
//
//	linzhuo-hub://<host>:<port>/<64-hex-sha256-cert-fingerprint>#<64-hex-token>
//
// Error messages never echo the raw URI or Bearer token.
func ParseHubURI(raw string) (HubConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return HubConfig{}, errors.New("empty Hub pairing URI")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return HubConfig{}, errors.New("malformed linzhuo-hub:// pairing URI")
	}
	if !strings.EqualFold(parsed.Scheme, hubScheme) {
		return HubConfig{}, errors.New("invalid Hub pairing URI scheme (expected linzhuo-hub://)")
	}
	if parsed.User != nil {
		return HubConfig{}, errors.New("Hub pairing URI must not contain userinfo")
	}
	addr, err := validateHubAddress(parsed.Host)
	if err != nil {
		return HubConfig{}, err
	}

	pathPart := strings.TrimPrefix(parsed.Path, "/")
	if pathPart == "" || strings.Contains(pathPart, "/") {
		return HubConfig{}, errors.New("Hub pairing URI path must be /<64-hex-sha256-cert-fingerprint>")
	}
	fp, err := normalizeHubFingerprint(pathPart)
	if err != nil {
		return HubConfig{}, err
	}

	tok, err := validateHubToken(parsed.Fragment)
	if err != nil {
		return HubConfig{}, err
	}

	name := ""
	if parsed.RawQuery != "" {
		q, err := url.ParseQuery(parsed.RawQuery)
		if err != nil {
			return HubConfig{}, errors.New("malformed query string in Hub pairing URI")
		}
		for k := range q {
			if k != "name" {
				return HubConfig{}, fmt.Errorf("unexpected query parameter %q in Hub pairing URI", k)
			}
		}
		name = strings.TrimSpace(q.Get("name"))
	}

	return HubConfig{
		Address:     addr,
		Fingerprint: fp,
		Token:       tok,
		Name:        name,
	}, nil
}

// DefaultHubConfigPath returns <UserConfigDir>/Linzhuo/mcp-hub.json.
func DefaultHubConfigPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(cfgDir) == "" {
		return "", errors.New("cannot determine user config directory for mcp-hub.json")
	}
	return filepath.Join(cfgDir, "Linzhuo", "mcp-hub.json"), nil
}

// ProgramDataHubConfigPath returns the Windows shared fallback path
// (%ProgramData%\Linzhuo\mcp-hub.json), or "" on non-Windows platforms.
func ProgramDataHubConfigPath() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	pd, ok := os.LookupEnv("ProgramData")
	if ok {
		pd = strings.TrimSpace(pd)
		if pd == "" {
			return ""
		}
	} else {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "Linzhuo", "mcp-hub.json")
}

func defaultHubConfigPaths() []string {
	var paths []string
	if userPath, err := DefaultHubConfigPath(); err == nil && userPath != "" {
		paths = append(paths, userPath)
	}
	if pdPath := ProgramDataHubConfigPath(); pdPath != "" {
		dup := false
		for _, p := range paths {
			if strings.EqualFold(p, pdPath) {
				dup = true
				break
			}
		}
		if !dup {
			paths = append(paths, pdPath)
		}
	}
	return paths
}

// SaveHubConfig validates and atomically writes cfg to path with mode 0600.
// When path is empty, DefaultHubConfigPath() is used.
func SaveHubConfig(path string, cfg HubConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	target := strings.TrimSpace(path)
	if target == "" {
		var err error
		target, err = DefaultHubConfigPath()
		if err != nil {
			return err
		}
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create hub config directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode hub config: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".mcp-hub-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp hub config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set hub config permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write hub config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync hub config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close hub config: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("replace hub config: %w", err)
	}
	cleanup = false
	_ = os.Chmod(target, 0o600)
	return nil
}

// LoadHubConfig reads and validates a saved mcp-hub.json file. When path is
// empty, auto-discovery checks <UserConfigDir>/Linzhuo/mcp-hub.json first and
// falls back to %ProgramData%\Linzhuo\mcp-hub.json on Windows.
func LoadHubConfig(path string) (HubConfig, error) {
	target := strings.TrimSpace(path)
	if target == "" {
		return loadHubConfigFromPaths(defaultHubConfigPaths())
	}
	return loadHubConfigFile(target)
}

func loadHubConfigFromPaths(paths []string) (HubConfig, error) {
	for _, candidate := range paths {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		cfg, err := loadHubConfigFile(candidate)
		if err == nil {
			return cfg, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		return HubConfig{}, err
	}
	return HubConfig{}, errors.New(noSavedHubConfigMsg)
}

func loadHubConfigFile(target string) (HubConfig, error) {
	raw, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return HubConfig{}, fmt.Errorf("saved Hub config not found at %s: %w", target, os.ErrNotExist)
		}
		return HubConfig{}, fmt.Errorf("read Hub config %s: %w", target, err)
	}
	var cfg HubConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return HubConfig{}, fmt.Errorf("invalid Hub config JSON in %s", target)
	}
	if err := cfg.Validate(); err != nil {
		return HubConfig{}, fmt.Errorf("invalid Hub config in %s: %w", target, err)
	}
	return cfg, nil
}

// ResolveHubConfig interprets the --hub CLI flag value:
//   - "auto" or "default": auto-discover <UserConfigDir>/Linzhuo/mcp-hub.json
//     (with Windows fallback to %ProgramData%\Linzhuo\mcp-hub.json)
//   - "*.json": load from that explicit JSON config path
//   - "<host:port>": load fingerprint & token via auto-discovery and override address
func ResolveHubConfig(flagVal string) (HubConfig, error) {
	return resolveHubConfigWithDefault(flagVal, "")
}

func resolveHubConfigWithDefault(flagVal, defaultPath string) (HubConfig, error) {
	raw := strings.TrimSpace(flagVal)
	if raw == "" {
		return HubConfig{}, errors.New("empty --hub flag value")
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, hubScheme+"://") || strings.Contains(lower, "lanremote://") {
		return HubConfig{}, errors.New("do not pass a raw pairing URI directly to --hub; authorize this device in Linzhuo -> Settings -> AI Hub (or save once with --save-hub) and run with --hub auto")
	}
	if lower == "auto" || lower == "default" {
		return LoadHubConfig(defaultPath)
	}
	if strings.HasSuffix(lower, ".json") {
		return LoadHubConfig(raw)
	}
	addr, err := validateHubAddress(raw)
	if err != nil {
		return HubConfig{}, fmt.Errorf("invalid --hub value %q (expected auto, default, <host:port>, or <path.json>): %w", raw, err)
	}
	cfg, err := LoadHubConfig(defaultPath)
	if err != nil {
		return HubConfig{}, err
	}
	cfg.Address = addr
	if err := cfg.Validate(); err != nil {
		return HubConfig{}, err
	}
	return cfg, nil
}

// ResolveCallerName returns a sanitized caller display name for Host Hub
// supervision banners, defaulting to the local OS hostname.
func ResolveCallerName(explicit string) string {
	name := sanitizeCallerName(explicit)
	if name != "" {
		return name
	}
	if host, err := os.Hostname(); err == nil {
		if clean := sanitizeCallerName(host); clean != "" {
			return clean
		}
	}
	return "mcp-agent"
}

func sanitizeCallerName(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= 64 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func validateHubAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("hub address is required (expected <host>:<port>)")
	}
	if ap, err := netip.ParseAddrPort(raw); err == nil {
		ip := ap.Addr().Unmap()
		if ap.Port() == 0 {
			return "", errors.New("hub address must specify a non-zero port")
		}
		if !pairing.IsLocal(ip) || (ip.Is6() && ip.IsLinkLocalUnicast() && ip.Zone() == "") {
			return "", errors.New("hub address must be a private LAN, overlay (100.64.0.0/10), or loopback address")
		}
		return netip.AddrPortFrom(ip, ap.Port()).String(), nil
	}
	host, portText, err := net.SplitHostPort(raw)
	if err != nil {
		return "", errors.New("hub address must be in <host>:<port> format")
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return "", errors.New("hub address must specify a valid port (1-65535)")
	}
	if ip, ipErr := netip.ParseAddr(strings.Trim(host, "[]")); ipErr == nil {
		ip = ip.Unmap()
		if !pairing.IsLocal(ip) || (ip.Is6() && ip.IsLinkLocalUnicast() && ip.Zone() == "") {
			return "", errors.New("hub address must be a private LAN, overlay (100.64.0.0/10), or loopback address")
		}
		return netip.AddrPortFrom(ip, uint16(port)).String(), nil
	}
	if !isValidLANHostname(host) {
		return "", errors.New("hub address host must be a valid private IP or LAN hostname")
	}
	return net.JoinHostPort(strings.ToLower(strings.TrimSuffix(host, ".")), strconv.FormatUint(port, 10)), nil
}

func isValidLANHostname(host string) bool {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	allNumeric := true
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			isDigit := c >= '0' && c <= '9'
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			if !isDigit && !isAlpha && c != '-' {
				return false
			}
			if !isDigit {
				allNumeric = false
			}
		}
	}
	return !allNumeric
}

func normalizeHubFingerprint(raw string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if len(clean) != sha256.Size*2 {
		return "", errors.New("hub certificate fingerprint must be a 64-character SHA-256 hex string")
	}
	decoded, err := hex.DecodeString(clean)
	if err != nil || len(decoded) != sha256.Size {
		return "", errors.New("hub certificate fingerprint must be valid 64-character hex")
	}
	return hex.EncodeToString(decoded), nil
}

func validateHubToken(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if len(clean) < minHubTokenHexChars {
		return "", fmt.Errorf("hub token must be at least %d hex characters", minHubTokenHexChars)
	}
	for _, ch := range clean {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return "", errors.New("hub token must contain only hexadecimal characters")
		}
	}
	return clean, nil
}

// --- Hub Wire Types (/hub/v1/*) ---

// HubDevice describes one device visible through a Linzhuo Host Hub.
type HubDevice struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OS        string `json:"os,omitempty"`
	Address   string `json:"address"`
	Group     string `json:"group,omitempty"`
	Paired    bool   `json:"paired"`
	Connected bool   `json:"connected"`
	ActiveTab bool   `json:"activeTab"`
	Delegated bool   `json:"delegated"`
	Paused    bool   `json:"paused"`
	Caller    string `json:"caller,omitempty"`
	State     string `json:"state"`
}

// HubDevicesResponse is returned by GET /hub/v1/devices.
type HubDevicesResponse struct {
	HubName  string      `json:"hubName"`
	ReadOnly bool        `json:"readOnly"`
	Groups   []string    `json:"groups,omitempty"`
	Devices  []HubDevice `json:"devices"`
}

// HubStatusSession describes one active or delegated session reported by GET /hub/v1/status.
type HubStatusSession struct {
	DeviceID     string `json:"deviceId,omitempty"`
	DeviceName   string `json:"deviceName,omitempty"`
	ID           string `json:"id,omitempty"`
	Device       string `json:"device,omitempty"`
	Name         string `json:"name,omitempty"`
	Caller       string `json:"caller,omitempty"`
	ReadOnly     bool   `json:"readOnly,omitempty"`
	Paused       bool   `json:"paused,omitempty"`
	PausedReason string `json:"pausedReason,omitempty"`
	LastAction   string `json:"lastAction,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
	Connected    bool   `json:"connected,omitempty"`
	State        string `json:"state,omitempty"`
}

// HubStatusResponse is returned by GET /hub/v1/status.
type HubStatusResponse struct {
	HubName        string             `json:"hubName"`
	ReadOnly       bool               `json:"readOnly"`
	AutoPause      bool               `json:"autoPause"`
	SensitiveGuard bool               `json:"sensitiveGuard,omitempty"`
	Sessions       []HubStatusSession `json:"sessions"`
}

// HubCapabilities mirrors the capabilities object returned by POST /hub/v1/connect.
type HubCapabilities struct {
	Clipboard          bool `json:"clipboard"`
	ClipboardWriteOnly bool `json:"clipboardWriteOnly,omitempty"`
	Input              bool `json:"input"`
	ForegroundGuard    bool `json:"foregroundGuard,omitempty"`
	MCPFiles           bool `json:"mcpFiles,omitempty"`
	MCPFileStream      bool `json:"mcpFileStream,omitempty"`
	MCPWindows         bool `json:"mcpWindows,omitempty"`
	MultiDisplay       bool `json:"multiDisplay,omitempty"`
}

type hubConnectRequest struct {
	Device   string `json:"device"`
	Caller   string `json:"caller"`
	ReadOnly bool   `json:"readOnly"`
}

// HubConnectResponse is returned by POST /hub/v1/connect.
type HubConnectResponse struct {
	OK           bool            `json:"ok"`
	Device       HubDevice       `json:"device"`
	Paused       bool            `json:"paused"`
	PausedReason string          `json:"pausedReason"`
	Capabilities HubCapabilities `json:"capabilities"`
	Error        string          `json:"error"`
}

type hubDisconnectRequest struct {
	Device string `json:"device"`
	Caller string `json:"caller"`
}

type hubDisconnectResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type hubCommandRequest struct {
	Device string `json:"device"`
	Caller string `json:"caller"`
	Action string `json:"action"`
	Params any    `json:"params"`
}

type hubCommandResponse struct {
	OK         bool            `json:"ok"`
	Paused     bool            `json:"paused"`
	Terminated bool            `json:"terminated"`
	ReadOnly   bool            `json:"readOnly"`
	Data       json.RawMessage `json:"data"`
	Error      string          `json:"error"`
}

// HubMouseParams matches the pinned POST /hub/v1/command mouse_action params.
type HubMouseParams struct {
	Op          string   `json:"op"`
	Button      *int     `json:"button,omitempty"`
	X           *float64 `json:"x,omitempty"`
	Y           *float64 `json:"y,omitempty"`
	ToX         *float64 `json:"toX,omitempty"`
	ToY         *float64 `json:"toY,omitempty"`
	DeltaX      *float64 `json:"deltaX,omitempty"`
	DeltaY      *float64 `json:"deltaY,omitempty"`
	Normalized  bool     `json:"normalized"`
	FrameWidth  int      `json:"frameWidth,omitempty"`
	FrameHeight int      `json:"frameHeight,omitempty"`
}

// HubKeyboardParams matches the pinned POST /hub/v1/command keyboard_action params.
type HubKeyboardParams struct {
	Op           string   `json:"op"`
	Text         string   `json:"text,omitempty"`
	Key          string   `json:"key,omitempty"`
	Keys         []string `json:"keys,omitempty"`
	UseClipboard bool     `json:"useClipboard,omitempty"`
}

// HubCommandError represents a structured control-state rejection from the Hub
// (Host operator pause, Host termination, or Hub read-only enforcement).
type HubCommandError struct {
	Paused     bool
	Terminated bool
	ReadOnly   bool
	StatusCode int
	Message    string
}

func (e *HubCommandError) Error() string {
	detail := strings.TrimSpace(e.Message)
	switch {
	case e.Terminated:
		if detail != "" {
			return "Terminated by Host operator — delegation ended: " + detail
		}
		return "Terminated by Host operator — delegation ended"
	case e.Paused:
		if detail != "" {
			return fmt.Sprintf("Paused by Host operator — wait for user or ask before retrying (%s)", detail)
		}
		return "Paused by Host operator — wait for user or ask before retrying"
	case e.ReadOnly:
		if detail != "" {
			return "Blocked by Host Hub read-only policy: " + detail
		}
		return "Blocked by Host Hub read-only policy — remote input and clipboard write are disabled by the Host operator"
	default:
		if detail != "" {
			return detail
		}
		if e.StatusCode != 0 {
			return fmt.Sprintf("Hub command failed (HTTP %d)", e.StatusCode)
		}
		return "Hub command failed"
	}
}

// --- Native TLS 1.3 Pinned HubClient ---

// HubClient communicates with a Linzhuo Host Hub over TLS 1.3 with strict
// SHA-256 certificate fingerprint pinning and Bearer token authentication.
type HubClient struct {
	cfg           HubConfig
	fpBytes       [sha256.Size]byte
	caller        string
	baseURL       string
	transport     *http.Transport
	http          *http.Client
	fileTransport *http.Transport
	fileHTTP      *http.Client

	mu       sync.RWMutex
	redactor *SecretRedactor
}

// NewHubClient constructs a TLS 1.3 certificate-pinned client for cfg.
func NewHubClient(cfg HubConfig, caller string) (*HubClient, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	fpRaw, err := hex.DecodeString(cfg.Fingerprint)
	if err != nil || len(fpRaw) != sha256.Size {
		return nil, errors.New("invalid hub certificate fingerprint")
	}
	var fp [sha256.Size]byte
	copy(fp[:], fpRaw)

	redactor := NewSecretRedactor()
	redactor.Register(cfg.Token)
	redactor.Register(cfg.Fingerprint)
	if uri := cfg.URI(); uri != "" {
		redactor.Register(uri)
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Pin the exact Host Hub leaf certificate SHA-256 fingerprint before any
		// HTTP request or Bearer Authorization header is transmitted.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) != 1 {
				return ErrHubFingerprint
			}
			cert, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return ErrHubFingerprint
			}
			sum := sha256.Sum256(cert.Raw)
			now := time.Now()
			if subtle.ConstantTimeCompare(fp[:], sum[:]) == 1 &&
				!now.Before(cert.NotBefore) && !now.After(cert.NotAfter) {
				return nil
			}
			return ErrHubFingerprint
		},
	}

	transport := &http.Transport{
		DialContext:           newHubDialContext(cfg.Address),
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	fileTransport := &http.Transport{
		DialContext:           newHubDialContext(cfg.Address),
		TLSClientConfig:       tlsCfg.Clone(),
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 95 * time.Second,
		MaxIdleConns:          2,
		IdleConnTimeout:       30 * time.Second,
	}

	return &HubClient{
		cfg:       cfg,
		fpBytes:   fp,
		caller:    ResolveCallerName(caller),
		baseURL:   "https://" + strings.TrimPrefix((&url.URL{Host: cfg.Address}).String(), "//"),
		transport: transport,
		http: &http.Client{
			Transport:     transport,
			Timeout:       hubHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		fileTransport: fileTransport,
		fileHTTP: &http.Client{
			Transport:     fileTransport,
			Timeout:       hubFileHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		redactor: redactor,
	}, nil
}

func newHubDialContext(expectedAddr string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !strings.EqualFold(addr, expectedAddr) {
			return nil, errors.New("unexpected hub dial destination")
		}
		if ap, err := netip.ParseAddrPort(expectedAddr); err == nil {
			ip := ap.Addr().Unmap()
			if !pairing.IsLocal(ip) {
				return nil, errors.New("hub destination is not a local/LAN address")
			}
			dialer := net.Dialer{Timeout: 5 * time.Second}
			return dialer.DialContext(ctx, network, ap.String())
		}
		host, portText, err := net.SplitHostPort(expectedAddr)
		if err != nil {
			return nil, errors.New("invalid hub dial address")
		}
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil || port == 0 {
			return nil, errors.New("invalid hub dial port")
		}
		resolveCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupNetIP(resolveCtx, "ip", host)
		if err != nil {
			return nil, err
		}
		var targets []netip.AddrPort
		seen := make(map[netip.Addr]bool)
		for _, ip := range ips {
			ip = ip.Unmap()
			if !pairing.IsLocal(ip) || (ip.Is6() && ip.IsLinkLocalUnicast()) || seen[ip] {
				continue
			}
			seen[ip] = true
			targets = append(targets, netip.AddrPortFrom(ip, uint16(port)))
			if len(targets) >= 8 {
				break
			}
		}
		if len(targets) == 0 {
			return nil, errors.New("hub hostname did not resolve to any private LAN or loopback address")
		}
		perTimeout := 4 * time.Second
		if len(targets) > 1 {
			perTimeout = 1500 * time.Millisecond
		}
		dialer := net.Dialer{Timeout: perTimeout}
		var lastErr error
		for _, ep := range targets {
			conn, err := dialer.DialContext(ctx, network, ep.String())
			if err == nil {
				return conn, nil
			}
			lastErr = err
			if ctx.Err() != nil {
				break
			}
		}
		return nil, lastErr
	}
}

// AttachRedactor registers the Hub token, full SHA-256 fingerprint, and
// canonical URI into r and shares r with this client so every Hub error message
// is redacted consistently.
func (c *HubClient) AttachRedactor(r *SecretRedactor) {
	if c == nil || r == nil {
		return
	}
	r.Register(c.cfg.Token)
	r.Register(c.cfg.Fingerprint)
	if uri := c.cfg.URI(); uri != "" {
		r.Register(uri)
	}
	c.mu.Lock()
	c.redactor = r
	c.mu.Unlock()
}

// Address returns the Hub host:port address.
func (c *HubClient) Address() string {
	if c == nil {
		return ""
	}
	return c.cfg.Address
}

// SafeID returns the safe 12-character hex Hub fingerprint prefix.
func (c *HubClient) SafeID() string {
	if c == nil {
		return ""
	}
	return c.cfg.SafeID()
}

// Caller returns the caller display name sent to the Hub.
func (c *HubClient) Caller() string {
	if c == nil {
		return ""
	}
	return c.caller
}

// Close releases idle HTTP connections to the Hub.
func (c *HubClient) Close() {
	if c == nil {
		return
	}
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	if c.fileTransport != nil {
		c.fileTransport.CloseIdleConnections()
	}
}

func (c *HubClient) redact(s string) string {
	c.mu.RLock()
	r := c.redactor
	c.mu.RUnlock()
	if r != nil {
		return r.Redact(s)
	}
	return RedactSecrets(s)
}

func (c *HubClient) doJSON(ctx context.Context, method, path string, reqBody any) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, fmt.Errorf("encode hub request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, nil, errors.New("invalid hub request URL")
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, classifyHubDoError(ctx, err, fmt.Sprintf("hub request %s %s failed", method, path), c.redact)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHubResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, classifyHubDoError(ctx, err, "read hub response", c.redact)
	}
	if len(raw) > maxHubResponseBytes {
		return resp.StatusCode, nil, errors.New("hub response exceeded maximum size limit")
	}
	return resp.StatusCode, raw, nil
}

func (c *HubClient) statusError(status int, raw []byte, fallback string) error {
	var errObj struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &errObj)
	detail := strings.TrimSpace(c.redact(errObj.Error))
	if status == http.StatusUnauthorized {
		return &HubHTTPError{
			StatusCode: status,
			Message:    "Hub rejected Bearer token (HTTP 401); re-authorize this device in Linzhuo -> Settings -> AI Hub on your controller PC (or re-run --save-hub)",
			Gateway:    false,
		}
	}
	msg := fmt.Sprintf("%s (HTTP %d)", fallback, status)
	if detail != "" {
		msg = fmt.Sprintf("%s (HTTP %d): %s", fallback, status, detail)
	}
	return &HubHTTPError{
		StatusCode: status,
		Message:    msg,
		Gateway:    isGatewayHTTPStatus(status),
	}
}

// ListDevices queries GET /hub/v1/devices.
func (c *HubClient) ListDevices(ctx context.Context) (HubDevicesResponse, error) {
	status, raw, err := c.doJSON(ctx, http.MethodGet, "/hub/v1/devices", nil)
	if err != nil {
		return HubDevicesResponse{}, err
	}
	if status != http.StatusOK {
		return HubDevicesResponse{}, c.statusError(status, raw, "Hub list devices failed")
	}
	var out HubDevicesResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return HubDevicesResponse{}, errors.New("Hub returned invalid JSON for /hub/v1/devices")
	}
	out.HubName = c.redact(out.HubName)
	for i := range out.Devices {
		out.Devices[i].Name = c.redact(out.Devices[i].Name)
		out.Devices[i].OS = c.redact(out.Devices[i].OS)
		out.Devices[i].Address = c.redact(out.Devices[i].Address)
		out.Devices[i].Group = c.redact(out.Devices[i].Group)
		out.Devices[i].Caller = c.redact(out.Devices[i].Caller)
		out.Devices[i].State = c.redact(out.Devices[i].State)
	}
	return out, nil
}

// Status queries GET /hub/v1/status.
func (c *HubClient) Status(ctx context.Context) (HubStatusResponse, error) {
	status, raw, err := c.doJSON(ctx, http.MethodGet, "/hub/v1/status", nil)
	if err != nil {
		return HubStatusResponse{}, err
	}
	if status != http.StatusOK {
		return HubStatusResponse{}, c.statusError(status, raw, "Hub status failed")
	}
	var out HubStatusResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return HubStatusResponse{}, errors.New("Hub returned invalid JSON for /hub/v1/status")
	}
	out.HubName = c.redact(out.HubName)
	for i := range out.Sessions {
		out.Sessions[i].DeviceName = c.redact(out.Sessions[i].DeviceName)
		out.Sessions[i].Name = c.redact(out.Sessions[i].Name)
		out.Sessions[i].Caller = c.redact(out.Sessions[i].Caller)
		out.Sessions[i].PausedReason = c.redact(out.Sessions[i].PausedReason)
		out.Sessions[i].LastAction = c.redact(out.Sessions[i].LastAction)
		out.Sessions[i].State = c.redact(out.Sessions[i].State)
	}
	return out, nil
}

// Connect delegates connecting to device via POST /hub/v1/connect and returns
// a HubSession implementing SessionBackend.
func (c *HubClient) Connect(ctx context.Context, device string, readOnly bool) (*HubSession, error) {
	status, raw, err := c.doJSON(ctx, http.MethodPost, "/hub/v1/connect", hubConnectRequest{
		Device:   device,
		Caller:   c.caller,
		ReadOnly: readOnly,
	})
	if err != nil {
		return nil, err
	}
	var resp HubConnectResponse
	parsedOK := json.Unmarshal(raw, &resp) == nil
	if status == http.StatusUnauthorized {
		return nil, c.statusError(status, raw, "Hub connect failed")
	}
	if !parsedOK {
		if status != http.StatusOK {
			return nil, c.statusError(status, raw, "Hub connect failed")
		}
		return nil, errors.New("Hub returned invalid JSON for /hub/v1/connect")
	}
	if status != http.StatusOK || !resp.OK {
		detail := strings.TrimSpace(c.redact(resp.Error))
		if detail == "" {
			detail = strings.TrimSpace(c.redact(resp.PausedReason))
		}
		if resp.Paused {
			return nil, &HubCommandError{Paused: true, StatusCode: status, Message: detail}
		}
		msg := fmt.Sprintf("Hub connect rejected (HTTP %d)", status)
		if detail != "" {
			msg = fmt.Sprintf("Hub connect rejected: %s", detail)
		}
		return nil, &HubHTTPError{
			StatusCode: status,
			Message:    msg,
			Gateway:    isGatewayHTTPStatus(status),
		}
	}

	remoteKey := strings.TrimSpace(resp.Device.ID)
	if remoteKey == "" {
		remoteKey = strings.TrimSpace(resp.Device.Name)
	}
	if remoteKey == "" {
		remoteKey = strings.TrimSpace(device)
	}
	pubID := safeHubDeviceID(resp.Device.ID)
	if pubID == "" {
		pubID = safeHubDeviceID(remoteKey)
	}
	pubName := strings.TrimSpace(c.redact(resp.Device.Name))
	if pubName == "" {
		pubName = pubID
	}
	pub := PublicDevice{
		ID:      pubID,
		Name:    pubName,
		OS:      strings.TrimSpace(c.redact(resp.Device.OS)),
		Address: strings.TrimSpace(c.redact(resp.Device.Address)),
		Paired:  true,
		State:   "connected",
	}
	caps := Capabilities{
		Clipboard:          resp.Capabilities.Clipboard,
		ClipboardWriteOnly: resp.Capabilities.ClipboardWriteOnly,
		HostOS:             pub.OS,
		ForegroundGuard:    resp.Capabilities.ForegroundGuard,
		MCPFiles:           resp.Capabilities.MCPFiles,
		MCPFileStream:      resp.Capabilities.MCPFileStream,
		MCPWindows:         resp.Capabilities.MCPWindows,
		MultiDisplay:       resp.Capabilities.MultiDisplay,
	}
	return &HubSession{
		client:        c,
		deviceKey:     remoteKey,
		device:        pub,
		caps:          caps,
		inputAllowed:  resp.Capabilities.Input,
		readOnly:      readOnly,
		initialPaused: resp.Paused,
		pausedReason:  strings.TrimSpace(c.redact(resp.PausedReason)),
	}, nil
}

// Disconnect sends POST /hub/v1/disconnect for device.
func (c *HubClient) Disconnect(ctx context.Context, device string) error {
	status, raw, err := c.doJSON(ctx, http.MethodPost, "/hub/v1/disconnect", hubDisconnectRequest{
		Device: device,
		Caller: c.caller,
	})
	if err != nil {
		return err
	}
	var resp hubDisconnectResponse
	if json.Unmarshal(raw, &resp) == nil && status == http.StatusOK && resp.OK {
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("Hub disconnect failed: %s", c.redact(resp.Error))
	}
	if status != http.StatusOK {
		return c.statusError(status, raw, "Hub disconnect failed")
	}
	return nil
}

// Command sends one POST /hub/v1/command request and checks for structured Host
// pause, termination, or read-only outcomes.
func (c *HubClient) Command(ctx context.Context, device, action string, params any) (json.RawMessage, error) {
	return c.commandWithHTTP(ctx, c.http, device, action, params)
}

// LongCommand sends a POST /hub/v1/command request using the long-timeout HTTP
// client (suitable for wait_for_change up to 30s).
func (c *HubClient) LongCommand(ctx context.Context, device, action string, params any) (json.RawMessage, error) {
	return c.commandWithHTTP(ctx, c.fileHTTP, device, action, params)
}

func (c *HubClient) commandWithHTTP(ctx context.Context, client *http.Client, device, action string, params any) (json.RawMessage, error) {
	if client == nil {
		client = c.http
	}
	encoded, err := json.Marshal(hubCommandRequest{
		Device: device,
		Caller: c.caller,
		Action: action,
		Params: params,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/hub/v1/command", bytes.NewReader(encoded))
	if err != nil {
		return nil, errors.New("invalid hub command URL")
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	httpResp, err := client.Do(req)
	if err != nil {
		return nil, classifyHubDoError(ctx, err, "hub command failed", c.redact)
	}
	defer httpResp.Body.Close()
	status := httpResp.StatusCode
	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, maxHubResponseBytes))
	if err != nil {
		return nil, classifyHubDoError(ctx, err, "read hub command response", c.redact)
	}
	if status == http.StatusUnauthorized {
		return nil, c.statusError(status, raw, "Hub command failed")
	}
	var resp hubCommandResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		if status != http.StatusOK {
			return nil, c.statusError(status, raw, "Hub command failed")
		}
		return nil, fmt.Errorf("Hub returned invalid JSON for /hub/v1/command (%s)", action)
	}
	detail := strings.TrimSpace(c.redact(resp.Error))
	if resp.Terminated {
		return nil, &HubCommandError{Terminated: true, StatusCode: status, Message: detail}
	}
	if resp.Paused {
		return nil, &HubCommandError{Paused: true, StatusCode: status, Message: detail}
	}
	if !resp.OK || status != http.StatusOK {
		if resp.ReadOnly {
			return nil, &HubCommandError{ReadOnly: true, StatusCode: status, Message: detail}
		}
		return nil, &HubCommandError{StatusCode: status, Message: detail}
	}
	return resp.Data, nil
}

// SendFile streams localPath to POST /hub/v1/send-file over TLS 1.3 pinned HTTPS.
func (c *HubClient) SendFile(ctx context.Context, device, filename, localPath string, size int64) (SendFileResult, error) {
	if size < 0 || size > maxMCPSendFileBytes {
		return SendFileResult{}, fmt.Errorf("file size exceeds maximum allowed %d MiB", maxMCPSendFileBytes>>20)
	}
	f, err := os.Open(localPath)
	if err != nil {
		return SendFileResult{}, fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()

	hasher := sha256.New()
	var body io.Reader = io.TeeReader(io.LimitReader(f, size), hasher)
	if size == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/hub/v1/send-file", body)
	if err != nil {
		return SendFileResult{}, errors.New("invalid hub send-file URL")
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Linzhuo-Device", device)
	req.Header.Set("X-Linzhuo-Caller", c.caller)
	req.Header.Set("X-Linzhuo-Filename", url.PathEscape(filename))

	resp, err := c.fileHTTP.Do(req)
	if err != nil {
		return SendFileResult{}, classifyHubDoError(ctx, err, "hub send-file failed", c.redact)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHubResponseBytes+1))
	if err != nil {
		return SendFileResult{}, classifyHubDoError(ctx, err, "read hub send-file response", c.redact)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return SendFileResult{}, c.statusError(resp.StatusCode, raw, "Hub send-file failed")
	}
	var cmdResp hubCommandResponse
	if err := json.Unmarshal(raw, &cmdResp); err != nil {
		if resp.StatusCode != http.StatusOK {
			return SendFileResult{}, c.statusError(resp.StatusCode, raw, "Hub send-file failed")
		}
		return SendFileResult{}, errors.New("Hub returned invalid JSON for /hub/v1/send-file")
	}
	detail := strings.TrimSpace(c.redact(cmdResp.Error))
	if cmdResp.Terminated {
		return SendFileResult{}, &HubCommandError{Terminated: true, StatusCode: resp.StatusCode, Message: detail}
	}
	if cmdResp.Paused {
		return SendFileResult{}, &HubCommandError{Paused: true, StatusCode: resp.StatusCode, Message: detail}
	}
	if !cmdResp.OK || resp.StatusCode != http.StatusOK {
		if cmdResp.ReadOnly {
			return SendFileResult{}, &HubCommandError{ReadOnly: true, StatusCode: resp.StatusCode, Message: detail}
		}
		return SendFileResult{}, &HubCommandError{StatusCode: resp.StatusCode, Message: detail}
	}
	var out struct {
		Filename  string `json:"filename"`
		Size      int64  `json:"size"`
		SHA256    string `json:"sha256"`
		RemoteDir string `json:"remoteDir"`
	}
	_ = json.Unmarshal(cmdResp.Data, &out)
	if out.Filename == "" {
		out.Filename = filename
	}
	if out.Size <= 0 {
		out.Size = size
	}
	if out.SHA256 == "" {
		out.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	}
	if out.RemoteDir == "" {
		out.RemoteDir = "Downloads/Linzhuo"
	}
	return SendFileResult{
		Filename:  c.redact(out.Filename),
		Size:      out.Size,
		SHA256:    out.SHA256,
		RemoteDir: c.redact(out.RemoteDir),
	}, nil
}

// FetchFile requests a file from a delegated remote device via POST /hub/v1/fetch-file.
// Handles both streaming application/octet-stream replies and base64 JSON replies.
func (c *HubClient) FetchFile(ctx context.Context, device, remotePath string) (FetchedFile, error) {
	encoded, err := json.Marshal(map[string]any{
		"device": device,
		"caller": c.caller,
		"path":   remotePath,
	})
	if err != nil {
		return FetchedFile{}, fmt.Errorf("encode hub fetch-file request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/hub/v1/fetch-file", bytes.NewReader(encoded))
	if err != nil {
		return FetchedFile{}, errors.New("invalid hub fetch-file URL")
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/octet-stream, application/json")

	resp, err := c.fileHTTP.Do(req)
	if err != nil {
		return FetchedFile{}, classifyHubDoError(ctx, err, "hub fetch-file failed", c.redact)
	}
	defer resp.Body.Close()

	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if resp.StatusCode == http.StatusOK && strings.HasPrefix(ct, "application/octet-stream") {
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMCPFetchFileBytes+1))
		if readErr != nil {
			return FetchedFile{}, classifyHubDoError(ctx, readErr, "read fetched file bytes", c.redact)
		}
		if len(data) > maxMCPFetchFileBytes {
			return FetchedFile{}, fmt.Errorf("fetched file exceeded maximum %d MiB limit", maxMCPFetchFileBytes>>20)
		}
		rawName := strings.TrimSpace(resp.Header.Get("X-Linzhuo-Filename"))
		filename, _ := url.PathUnescape(rawName)
		if strings.TrimSpace(filename) == "" {
			filename = "fetched-file"
		}
		mimeType := strings.TrimSpace(resp.Header.Get("X-Linzhuo-Mime-Type"))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		sum := sha256.Sum256(data)
		gotSHA := hex.EncodeToString(sum[:])
		if wantSHA := strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Linzhuo-Sha256"))); wantSHA != "" && wantSHA != gotSHA {
			return FetchedFile{}, errors.New("fetched file SHA-256 checksum mismatch")
		}
		return FetchedFile{
			Filename: filename,
			Data:     data,
			Size:     int64(len(data)),
			SHA256:   gotSHA,
			MimeType: mimeType,
		}, nil
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHubFileResponseBytes+1))
	if err != nil {
		return FetchedFile{}, classifyHubDoError(ctx, err, "read hub fetch-file response", c.redact)
	}
	if len(raw) > maxHubFileResponseBytes {
		return FetchedFile{}, errors.New("hub fetch-file response exceeded maximum size limit")
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return FetchedFile{}, c.statusError(resp.StatusCode, raw, "Hub fetch-file failed")
	}
	var cmdResp hubCommandResponse
	if err := json.Unmarshal(raw, &cmdResp); err != nil {
		if resp.StatusCode != http.StatusOK {
			return FetchedFile{}, c.statusError(resp.StatusCode, raw, "Hub fetch-file failed")
		}
		return FetchedFile{}, errors.New("Hub returned invalid JSON for /hub/v1/fetch-file")
	}
	detail := strings.TrimSpace(c.redact(cmdResp.Error))
	if cmdResp.Terminated {
		return FetchedFile{}, &HubCommandError{Terminated: true, StatusCode: resp.StatusCode, Message: detail}
	}
	if cmdResp.Paused {
		return FetchedFile{}, &HubCommandError{Paused: true, StatusCode: resp.StatusCode, Message: detail}
	}
	if !cmdResp.OK || resp.StatusCode != http.StatusOK {
		if cmdResp.ReadOnly {
			return FetchedFile{}, &HubCommandError{ReadOnly: true, StatusCode: resp.StatusCode, Message: detail}
		}
		return FetchedFile{}, &HubCommandError{StatusCode: resp.StatusCode, Message: detail}
	}
	var payload struct {
		Filename      string `json:"filename"`
		Size          int64  `json:"size"`
		SHA256        string `json:"sha256"`
		MimeType      string `json:"mimeType"`
		ContentBase64 string `json:"contentBase64"`
	}
	if err := json.Unmarshal(cmdResp.Data, &payload); err != nil {
		return FetchedFile{}, errors.New("Hub returned invalid fetch_file data payload")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.ContentBase64))
	if err != nil {
		return FetchedFile{}, errors.New("Hub returned invalid base64 content for fetch_file")
	}
	if len(data) > maxMCPFetchFileBytes {
		return FetchedFile{}, fmt.Errorf("fetched file exceeded maximum %d MiB limit", maxMCPFetchFileBytes>>20)
	}
	sum := sha256.Sum256(data)
	gotSHA := hex.EncodeToString(sum[:])
	if wantSHA := strings.ToLower(strings.TrimSpace(payload.SHA256)); wantSHA != "" && wantSHA != gotSHA {
		return FetchedFile{}, errors.New("fetched file SHA-256 checksum mismatch")
	}
	if strings.TrimSpace(payload.Filename) == "" {
		payload.Filename = "fetched-file"
	}
	if strings.TrimSpace(payload.MimeType) == "" {
		payload.MimeType = "application/octet-stream"
	}
	return FetchedFile{
		Filename: payload.Filename,
		Data:     data,
		Size:     int64(len(data)),
		SHA256:   gotSHA,
		MimeType: payload.MimeType,
	}, nil
}

func safeHubDeviceID(raw string) string {
	clean := strings.TrimSpace(raw)
	if len(clean) == sha256.Size*2 && isHexString(strings.ToLower(clean)) {
		return strings.ToLower(clean)[:DeviceIDPrefixLen]
	}
	return RedactSecrets(clean)
}

// --- HubSession implementing SessionBackend ---

// HubSession implements SessionBackend by routing screen captures, mouse/key
// inputs, clipboard operations, and disconnect calls through a Linzhuo Host Hub.
type HubSession struct {
	client        *HubClient
	deviceKey     string
	device        PublicDevice
	caps          Capabilities
	inputAllowed  bool
	readOnly      bool
	initialPaused bool
	pausedReason  string

	mu         sync.RWMutex
	frameW     int
	frameH     int
	terminated bool
	closed     bool
}

var _ SessionBackend = (*HubSession)(nil)

// Device returns the safe public descriptor for the delegated remote device.
func (s *HubSession) Device() PublicDevice {
	d := s.device
	d.State = "connected"
	return d
}

// Capabilities returns the delegated session's advertised capabilities.
func (s *HubSession) Capabilities() Capabilities {
	return s.caps
}

// FrameSize returns the latest captured frame dimensions.
func (s *HubSession) FrameSize() (int, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.frameW, s.frameH
}

// InitiallyPaused reports whether the Hub accepted the connection in a paused state.
func (s *HubSession) InitiallyPaused() bool {
	return s.initialPaused
}

// InitialPausedReason returns the pause reason returned during connect, if any.
func (s *HubSession) InitialPausedReason() string {
	return s.pausedReason
}

func (s *HubSession) checkCommandErr(err error) error {
	var hce *HubCommandError
	if errors.As(err, &hce) && hce.Terminated {
		s.mu.Lock()
		s.terminated = true
		s.closed = true
		s.mu.Unlock()
	}
	return err
}

// CaptureFrame executes capture_screen via POST /hub/v1/command.
func (s *HubSession) CaptureFrame(ctx context.Context, maxWidth int, format string) (CapturedFrame, error) {
	return s.CaptureRegion(ctx, maxWidth, format, nil)
}

// CaptureRegion executes capture_screen with an optional native crop region on Host.
func (s *HubSession) CaptureRegion(ctx context.Context, maxWidth int, format string, region *CaptureRegion) (CapturedFrame, error) {
	maxWidth = clampCaptureWidth(maxWidth)
	format = normalizeCaptureFormat(format)

	params := map[string]any{
		"max_width": maxWidth,
		"format":    format,
	}
	if region != nil {
		params["region"] = map[string]any{
			"x":                region.X,
			"y":                region.Y,
			"width":            region.Width,
			"height":           region.Height,
			"coordinate_space": region.CoordinateSpace,
		}
	}

	rawData, err := s.client.Command(ctx, s.deviceKey, "capture_screen", params)
	if err != nil {
		return CapturedFrame{}, s.checkCommandErr(err)
	}
	return s.decodeCapturedPayload(rawData, format, region != nil)
}

func (s *HubSession) decodeCapturedPayload(rawData json.RawMessage, format string, isCropped bool) (CapturedFrame, error) {
	var payload struct {
		Mime        string `json:"mime"`
		ImageBase64 string `json:"imageBase64"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
		FrameWidth  int    `json:"frameWidth"`
		FrameHeight int    `json:"frameHeight"`
		Crop        *struct {
			X      int     `json:"x"`
			Y      int     `json:"y"`
			Width  int     `json:"width"`
			Height int     `json:"height"`
			NormX  float64 `json:"normX"`
			NormY  float64 `json:"normY"`
			NormW  float64 `json:"normW"`
			NormH  float64 `json:"normH"`
		} `json:"crop"`
	}
	if err := json.Unmarshal(rawData, &payload); err != nil {
		return CapturedFrame{}, errors.New("Hub returned invalid capture_screen payload")
	}
	b64 := strings.TrimSpace(payload.ImageBase64)
	if strings.HasPrefix(b64, "data:") {
		if idx := strings.Index(b64, ";base64,"); idx > 0 {
			if payload.Mime == "" {
				payload.Mime = strings.TrimPrefix(b64[:idx], "data:")
			}
			b64 = b64[idx+len(";base64,"):]
		}
	}
	if b64 == "" {
		return CapturedFrame{}, errors.New("Hub returned empty image data for capture_screen")
	}
	imgBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return CapturedFrame{}, errors.New("Hub returned invalid base64 image data")
	}
	w, h := payload.Width, payload.Height
	if w <= 0 || h <= 0 {
		if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(imgBytes)); decErr == nil {
			w, h = cfg.Width, cfg.Height
		}
	}
	mimeType := strings.TrimSpace(payload.Mime)
	if mimeType == "" {
		if format == "png" {
			mimeType = "image/png"
		} else {
			mimeType = "image/jpeg"
		}
	}

	s.mu.Lock()
	if !isCropped && w > 0 && h > 0 {
		s.frameW = w
		s.frameH = h
	} else if payload.FrameWidth > 0 && payload.FrameHeight > 0 {
		s.frameW = payload.FrameWidth
		s.frameH = payload.FrameHeight
	}
	s.mu.Unlock()

	var cropMeta *CropMeta
	if payload.Crop != nil {
		cropMeta = &CropMeta{
			X:      payload.Crop.X,
			Y:      payload.Crop.Y,
			Width:  payload.Crop.Width,
			Height: payload.Crop.Height,
			NormX:  payload.Crop.NormX,
			NormY:  payload.Crop.NormY,
			NormW:  payload.Crop.NormW,
			NormH:  payload.Crop.NormH,
		}
	}
	return CapturedFrame{
		Data:        imgBytes,
		MimeType:    mimeType,
		Width:       w,
		Height:      h,
		FrameWidth:  payload.FrameWidth,
		FrameHeight: payload.FrameHeight,
		Crop:        cropMeta,
		Captured:    time.Now(),
	}, nil
}

// WaitForChange polls the remote video stream inside Host Hub until visual change
// exceeds threshold or timeout expires, then returns the fresh frame.
func (s *HubSession) WaitForChange(ctx context.Context, opts WaitForChangeOptions) (WaitForChangeResult, error) {
	params := map[string]any{
		"timeout_ms":       opts.TimeoutMs,
		"poll_interval_ms": opts.PollIntervalMs,
		"threshold":        opts.Threshold,
		"max_width":        clampCaptureWidth(opts.MaxWidth),
		"format":           normalizeCaptureFormat(opts.Format),
	}
	if opts.Region != nil {
		params["region"] = map[string]any{
			"x":                opts.Region.X,
			"y":                opts.Region.Y,
			"width":            opts.Region.Width,
			"height":           opts.Region.Height,
			"coordinate_space": opts.Region.CoordinateSpace,
		}
	}
	rawData, err := s.client.LongCommand(ctx, s.deviceKey, "wait_for_change", params)
	if err != nil {
		return WaitForChangeResult{}, s.checkCommandErr(err)
	}
	frame, err := s.decodeCapturedPayload(rawData, normalizeCaptureFormat(opts.Format), opts.Region != nil)
	if err != nil {
		return WaitForChangeResult{}, err
	}
	var meta struct {
		Changed   bool    `json:"changed"`
		ElapsedMs int64   `json:"elapsedMs"`
		DiffRatio float64 `json:"diffRatio"`
	}
	_ = json.Unmarshal(rawData, &meta)
	return WaitForChangeResult{
		Frame:     frame,
		Changed:   meta.Changed,
		ElapsedMs: meta.ElapsedMs,
		DiffRatio: meta.DiffRatio,
	}, nil
}

// MouseAction executes a high-level mouse_action via POST /hub/v1/command.
func (s *HubSession) MouseAction(ctx context.Context, params HubMouseParams) (string, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "mouse_action", params)
	if err != nil {
		return "", s.checkCommandErr(err)
	}
	var res struct {
		Summary string `json:"summary"`
	}
	_ = json.Unmarshal(rawData, &res)
	return s.client.redact(strings.TrimSpace(res.Summary)), nil
}

// KeyboardAction executes a high-level keyboard_action via POST /hub/v1/command.
func (s *HubSession) KeyboardAction(ctx context.Context, params HubKeyboardParams) (string, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "keyboard_action", params)
	if err != nil {
		return "", s.checkCommandErr(err)
	}
	var res struct {
		Summary string `json:"summary"`
	}
	_ = json.Unmarshal(rawData, &res)
	return s.client.redact(strings.TrimSpace(res.Summary)), nil
}

// SendInput adapts low-level input.Event calls if invoked via SessionBackend.
// High-level MCP tools dispatch directly to MouseAction/KeyboardAction.
func (s *HubSession) SendInput(ctx context.Context, ev input.Event) error {
	switch ev.Type {
	case "release":
		return nil
	case "move":
		x, y := ev.X, ev.Y
		_, err := s.MouseAction(ctx, HubMouseParams{Op: "move", X: &x, Y: &y, Normalized: true})
		return err
	case "wheel":
		dx, dy := ev.DeltaX, ev.DeltaY
		p := HubMouseParams{Op: "scroll", DeltaX: &dx, DeltaY: &dy, Normalized: true}
		if ev.X >= 0 && ev.Y >= 0 {
			x, y := ev.X, ev.Y
			p.X, p.Y = &x, &y
		}
		_, err := s.MouseAction(ctx, p)
		return err
	default:
		return fmt.Errorf("low-level input event %q is not directly supported in Hub mode", ev.Type)
	}
}

// ReleaseAll is a safe no-op in Hub mode because the Host executes atomic
// commands and manages input release on pause or termination.
func (s *HubSession) ReleaseAll(_ context.Context) error {
	return nil
}

// ClipboardRead executes clipboard_read via POST /hub/v1/command.
func (s *HubSession) ClipboardRead(ctx context.Context) (string, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "clipboard_read", map[string]any{})
	if err != nil {
		return "", s.checkCommandErr(err)
	}
	var res struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rawData, &res); err != nil {
		return "", errors.New("Hub returned invalid clipboard_read payload")
	}
	return res.Text, nil
}

// ClipboardWrite executes clipboard_write via POST /hub/v1/command.
func (s *HubSession) ClipboardWrite(ctx context.Context, text string) error {
	_, err := s.client.Command(ctx, s.deviceKey, "clipboard_write", map[string]any{
		"text":  text,
		"paste": true,
	})
	return s.checkCommandErr(err)
}

// ClipboardWriteOnly places text in the remote clipboard without pasting.
func (s *HubSession) ClipboardWriteOnly(ctx context.Context, text string) error {
	_, err := s.client.Command(ctx, s.deviceKey, "clipboard_write", map[string]any{
		"text":  text,
		"paste": false,
	})
	return s.checkCommandErr(err)
}

// ListDisplays enumerates remote displays via POST /hub/v1/command.
func (s *HubSession) ListDisplays(ctx context.Context) (DisplayListResult, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "list_displays", map[string]any{})
	if err != nil {
		return DisplayListResult{}, s.checkCommandErr(err)
	}
	var res struct {
		Active           string        `json:"active"`
		CanSwitchDisplay bool          `json:"canSwitchDisplay"`
		Displays         []DisplayInfo `json:"displays"`
	}
	if err := json.Unmarshal(rawData, &res); err != nil {
		return DisplayListResult{}, errors.New("Hub returned invalid list_displays payload")
	}
	return DisplayListResult{
		Active:           res.Active,
		CanSwitchDisplay: res.CanSwitchDisplay,
		Displays:         res.Displays,
	}, nil
}

// SwitchDisplay switches the active remote display via POST /hub/v1/command.
func (s *HubSession) SwitchDisplay(ctx context.Context, displayID string) (SwitchDisplayResult, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "switch_display", map[string]any{
		"display": displayID,
	})
	if err != nil {
		return SwitchDisplayResult{}, s.checkCommandErr(err)
	}
	var res SwitchDisplayResult
	if err := json.Unmarshal(rawData, &res); err != nil {
		return SwitchDisplayResult{}, errors.New("Hub returned invalid switch_display payload")
	}
	return res, nil
}

// ListWindows returns sanitized visible remote windows via POST /hub/v1/command.
func (s *HubSession) ListWindows(ctx context.Context) ([]RemoteWindow, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "list_windows", map[string]any{})
	if err != nil {
		return nil, s.checkCommandErr(err)
	}
	var res struct {
		Windows []RemoteWindow `json:"windows"`
	}
	if err := json.Unmarshal(rawData, &res); err != nil {
		return nil, errors.New("Hub returned invalid list_windows payload")
	}
	return res.Windows, nil
}

// FocusWindow activates a non-sensitive remote window via POST /hub/v1/command.
func (s *HubSession) FocusWindow(ctx context.Context, req FocusWindowRequest) (*RemoteWindow, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "focus_window", req)
	if err != nil {
		return nil, s.checkCommandErr(err)
	}
	var res struct {
		Window *RemoteWindow `json:"window"`
	}
	if err := json.Unmarshal(rawData, &res); err != nil {
		return nil, errors.New("Hub returned invalid focus_window payload")
	}
	return res.Window, nil
}

// ListFiles lists non-sensitive entries inside a remote directory via POST /hub/v1/command.
func (s *HubSession) ListFiles(ctx context.Context, dir string, limit int) (FileListResult, error) {
	rawData, err := s.client.Command(ctx, s.deviceKey, "list_files", map[string]any{
		"dir":   dir,
		"limit": limit,
	})
	if err != nil {
		return FileListResult{}, s.checkCommandErr(err)
	}
	var res struct {
		Dir       string `json:"dir"`
		Truncated bool   `json:"truncated"`
		Entries   []struct {
			Name    string `json:"name"`
			Path    string `json:"path"`
			IsDir   bool   `json:"isDir"`
			Size    int64  `json:"size"`
			ModTime string `json:"modTime"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(rawData, &res); err != nil {
		return FileListResult{}, errors.New("Hub returned invalid list_files payload")
	}
	entries := make([]RemoteFileEntry, len(res.Entries))
	for i, e := range res.Entries {
		entries[i] = RemoteFileEntry{
			Name:    e.Name,
			Path:    e.Path,
			IsDir:   e.IsDir,
			Size:    e.Size,
			ModTime: e.ModTime,
		}
	}
	return FileListResult{Dir: res.Dir, Entries: entries, Truncated: res.Truncated}, nil
}

// SendFile uploads localPath to the delegated remote device via POST /hub/v1/send-file.
func (s *HubSession) SendFile(ctx context.Context, filename, localPath string, size int64) (SendFileResult, error) {
	res, err := s.client.SendFile(ctx, s.deviceKey, filename, localPath, size)
	if err != nil {
		return SendFileResult{}, s.checkCommandErr(err)
	}
	return res, nil
}

// FetchFile retrieves remotePath from the delegated remote device via POST /hub/v1/fetch-file.
func (s *HubSession) FetchFile(ctx context.Context, remotePath string) (FetchedFile, error) {
	res, err := s.client.FetchFile(ctx, s.deviceKey, remotePath)
	if err != nil {
		return FetchedFile{}, s.checkCommandErr(err)
	}
	return res, nil
}

// MarkDetached marks this HubSession closed locally without sending a network
// POST /hub/v1/disconnect request (used when the Host Hub is already offline).
func (s *HubSession) MarkDetached() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// Close terminates the delegated session via POST /hub/v1/disconnect unless
// already closed or terminated by the Host operator.
func (s *HubSession) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed || s.terminated {
		s.closed = true
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	return s.client.Disconnect(ctx, s.deviceKey)
}
