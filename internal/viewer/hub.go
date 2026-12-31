package viewer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"lanremote/internal/host"
	"lanremote/internal/mcp"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
	"lanremote/internal/update"
)

const (
	defaultHubPort       uint16 = 48739
	hubConfigFileName           = "hub-delegation.json"
	hubIdentityFile             = "hub-identity.pem"
	hostIdentityFile            = "host-identity.pem"
	mcpHubFileName              = "mcp-hub.json"
	ownerInvitesFileName        = "owner-invites.json"

	maxHubSmallBody      = 256 << 10
	maxHubCommandBody    = 2 << 20
	maxHubReplyBody      = 48 << 20
	maxHubSendFileBytes  = 64 << 20
	maxHubFetchFileBytes = host.MaxMCPStreamFetchFileBytes
	maxHubSendJSONBody   = 90 << 20

	hubConnectTimeout         = 30 * time.Second
	hubCommandTimeout         = 15 * time.Second
	hubWaitChangeTimeout      = 38 * time.Second
	hubForegroundCheckTimeout = 2 * time.Second
	hubFileTransferTimeout    = 90 * time.Second
	hubDisconnectTimeout      = 5 * time.Second
	hubTrustSyncTimeout       = 8 * time.Second
)

// HubSyncedPeer records one LAN peer that received encrypted Hub credentials.
type HubSyncedPeer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Address  string `json:"address"`
	OS       string `json:"os,omitempty"`
	SyncedAt string `json:"syncedAt"`
}

// HubSyncablePeer merges owner-paired peers, live discovered/connected peers,
// and previously authorized peers for the AI Hub settings UI.
type HubSyncablePeer struct {
	ID             string `json:"id"`
	FullID         string `json:"fullId,omitempty"`
	Name           string `json:"name"`
	OS             string `json:"os,omitempty"`
	Address        string `json:"address,omitempty"`
	Online         bool   `json:"online"`
	Connected      bool   `json:"connected"`
	HasOwnerInvite bool   `json:"hasOwnerInvite"`
	CanSync        bool   `json:"canSync"`
	Authorized     bool   `json:"authorized"`
	SyncedAt       string `json:"syncedAt,omitempty"`
}

// HubConfig is persisted to <UserConfigDir>/Linzhuo/hub-delegation.json (mode 0600).
type HubConfig struct {
	Enabled            bool                     `json:"enabled"`
	Port               uint16                   `json:"port"`
	Token              string                   `json:"token"`
	ReadOnly           bool                     `json:"readOnly"`
	AutoPause          bool                     `json:"autoPause"`
	SensitiveGuard     bool                     `json:"sensitiveGuard"`
	SensitiveExtraApps []string                 `json:"sensitiveExtraApps,omitempty"`
	SensitiveAllowApps []string                 `json:"sensitiveAllowApps,omitempty"`
	AuthorizedPeers    map[string]HubSyncedPeer `json:"authorizedPeers,omitempty"`
}

// UnmarshalJSON defaults SensitiveGuard to true when absent in legacy saved
// hub-delegation.json files while preserving explicit false values.
func (c *HubConfig) UnmarshalJSON(data []byte) error {
	type alias HubConfig
	aux := struct {
		*alias
		SensitiveGuard *bool `json:"sensitiveGuard"`
	}{alias: (*alias)(c)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.SensitiveGuard == nil {
		c.SensitiveGuard = true
	} else {
		c.SensitiveGuard = *aux.SensitiveGuard
	}
	c.SensitiveExtraApps = host.NormalizeForegroundKeywords(c.SensitiveExtraApps)
	c.SensitiveAllowApps = host.NormalizeForegroundKeywords(c.SensitiveAllowApps)
	return nil
}

// HubDevice describes a device known to or currently opened on the Host desktop.
// Never contains pairing tokens, invite links, or secrets.
type HubDevice struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OS        string `json:"os"`
	Address   string `json:"address"`
	Group     string `json:"group,omitempty"`
	Paired    bool   `json:"paired"`
	Connected bool   `json:"connected"`
	ActiveTab bool   `json:"activeTab"`
	Delegated bool   `json:"delegated"`
	Paused    bool   `json:"paused"`
	Caller    string `json:"caller"`
	State     string `json:"state"`
}

// HubDelegationSession is the public status view of one active AI delegation.
type HubDelegationSession struct {
	DeviceID     string `json:"deviceId"`
	DeviceName   string `json:"deviceName"`
	Caller       string `json:"caller"`
	Paused       bool   `json:"paused"`
	PausedReason string `json:"pausedReason"`
	LastAction   string `json:"lastAction"`
	UpdatedAt    string `json:"updatedAt"`
}

// HubConfigSnapshot is returned by GET/POST /api/hub/config over loopback only.
type HubConfigSnapshot struct {
	Enabled            bool                     `json:"enabled"`
	Port               uint16                   `json:"port"`
	ReadOnly           bool                     `json:"readOnly"`
	AutoPause          bool                     `json:"autoPause"`
	SensitiveGuard     bool                     `json:"sensitiveGuard"`
	SensitiveExtraApps []string                 `json:"sensitiveExtraApps"`
	SensitiveAllowApps []string                 `json:"sensitiveAllowApps"`
	HubLink            string                   `json:"hubLink"`
	Fingerprint        string                   `json:"fingerprint"`
	Running            bool                     `json:"running"`
	ListenAddr         string                   `json:"listenAddr"`
	HubName            string                   `json:"hubName"`
	Platform           string                   `json:"platform"`
	DefaultCommand     string                   `json:"defaultCommand"`
	LocalSaved         bool                     `json:"localSaved"`
	AuthorizedPeers    map[string]HubSyncedPeer `json:"authorizedPeers"`
	SyncablePeers      []HubSyncablePeer        `json:"syncablePeers"`
	ActiveDelegations  []HubDelegationSession   `json:"activeDelegations"`
	SyncWarnings       []string                 `json:"syncWarnings,omitempty"`
	Error              string                   `json:"error"`
}

type hubViewerSession struct {
	Key                         string `json:"key"`
	DeviceID                    string `json:"deviceId"`
	Fingerprint                 string `json:"fingerprint"`
	Name                        string `json:"name"`
	RawName                     string `json:"rawName"`
	OS                          string `json:"os"`
	Address                     string `json:"address"`
	Group                       string `json:"group,omitempty"`
	Connected                   bool   `json:"connected"`
	HasFrame                    bool   `json:"hasFrame"`
	ActiveTab                   bool   `json:"activeTab"`
	InputSupported              *bool  `json:"inputSupported,omitempty"`
	ClipboardSupported          bool   `json:"clipboardSupported"`
	ClipboardWriteOnlySupported bool   `json:"clipboardWriteOnlySupported,omitempty"`
	ForegroundGuardSupported    bool   `json:"foregroundGuardSupported,omitempty"`
	MCPFilesSupported           bool   `json:"mcpFilesSupported,omitempty"`
	MCPFileStreamSupported      bool   `json:"mcpFileStreamSupported,omitempty"`
	MCPWindowsSupported         bool   `json:"mcpWindowsSupported,omitempty"`
	MultiDisplaySupported       bool   `json:"multiDisplaySupported,omitempty"`
}

type hubViewerDevice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	RawName string `json:"rawName"`
	OS      string `json:"os"`
	Address string `json:"address"`
	Group   string `json:"group,omitempty"`
	Paired  bool   `json:"paired"`
}

type hubDelegation struct {
	DeviceID                 string
	RawID                    string
	ViewerKey                string
	DeviceName               string
	Caller                   string
	ReadOnly                 bool
	Paused                   bool
	PausedReason             string
	PausedApp                string
	ApprovedApps             map[string]bool
	ForegroundGuardSupported bool
	LastAction               string
	UpdatedAt                time.Time
}

type hubTerminated struct {
	Reason string
	At     time.Time
}

type hubResolvedDevice struct {
	ShortID                     string
	FullID                      string
	ViewerKey                   string
	Name                        string
	RawName                     string
	OS                          string
	Address                     string
	Group                       string
	Paired                      bool
	Connected                   bool
	ActiveTab                   bool
	InputSupported              bool
	ClipboardSupported          bool
	ClipboardWriteOnlySupported bool
	ForegroundGuardSupported    bool
	MCPFilesSupported           bool
	MCPFileStreamSupported      bool
	MCPWindowsSupported         bool
	MultiDisplaySupported       bool
}

type hubSSEEvent struct {
	ReqID       string                 `json:"reqId,omitempty"`
	Type        string                 `json:"type"`
	Device      *hubCommandDevice      `json:"device,omitempty"`
	Caller      string                 `json:"caller,omitempty"`
	ReadOnly    bool                   `json:"readOnly,omitempty"`
	Enabled     *bool                  `json:"enabled,omitempty"`
	Action      string                 `json:"action,omitempty"`
	Params      json.RawMessage        `json:"params,omitempty"`
	Reason      string                 `json:"reason,omitempty"`
	Sessions    []HubDelegationSession `json:"sessions,omitempty"`
	SetupPrompt *HubSetupPromptPayload `json:"setupPrompt,omitempty"`
}

// HubSetupPromptPayload is sent over loopback SSE (and GET /api/hub/local-mcp)
// to open the local AI client setup confirmation dialog on the target PC.
type HubSetupPromptPayload struct {
	ID      string                 `json:"id"`
	HubName string                 `json:"hubName"`
	HubID   string                 `json:"hubId"`
	MCPURL  string                 `json:"mcpUrl"`
	Clients []mcp.DetectedAIClient `json:"clients"`
}

// LocalMCPSnapshot describes the local Streamable HTTP MCP bridge status,
// detected AI clients on this PC, and any pending remote setup confirmation prompt.
type LocalMCPSnapshot struct {
	Ready         bool                   `json:"ready"`
	URL           string                 `json:"url"`
	HubName       string                 `json:"hubName,omitempty"`
	HubID         string                 `json:"hubId,omitempty"`
	Clients       []mcp.DetectedAIClient `json:"clients"`
	PendingPrompt *HubSetupPromptPayload `json:"pendingPrompt,omitempty"`
}

type hubCommandDevice struct {
	ID        string `json:"id"`
	RawID     string `json:"rawId,omitempty"`
	ViewerKey string `json:"viewerKey,omitempty"`
	Name      string `json:"name,omitempty"`
	Address   string `json:"address,omitempty"`
}

type hubReplyPayload struct {
	ReqID    string          `json:"reqId"`
	OK       bool            `json:"ok"`
	Data     json.RawMessage `json:"data,omitempty"`
	Error    string          `json:"error,omitempty"`
	FilePath string          `json:"-"`
	Filename string          `json:"-"`
	MimeType string          `json:"-"`
	SHA256   string          `json:"-"`
	FileSize int64           `json:"-"`
}

type hubStagedFile struct {
	path     string
	filename string
	size     int64
	sha256   string
}

type hubManagerOptions struct {
	configDir       string
	bindHost        string // optional override for tests (e.g. "127.0.0.1")
	allowZeroPort   bool   // allows ephemeral port 0 in tests
	advertiseHostFn func(context.Context) string
	pushHubTrustFn  func(context.Context, pairing.Invite, host.HubTrustPayload) error
	onBringToFront  func()
	localMCPAddr    string // defaults to mcp.DefaultLocalMCPAddr in prod, "127.0.0.1:0" in tests
	disableLocalMCP bool
}

type hubManager struct {
	parentCtx       context.Context
	desktopHost     *host.Desktop
	configDir       string
	bindHost        string
	allowZeroPort   bool
	advertiseHostFn func(context.Context) string
	pushHubTrustFn  func(context.Context, pairing.Invite, host.HubTrustPayload) error
	onBringToFront  func()
	localMCP        *mcp.LocalMCPBridge
	setupWakeCh     chan struct{}
	lastPromptID    string
	customConfigDir bool

	mu            sync.Mutex
	config        HubConfig
	cert          tls.Certificate
	fingerprint   string
	server        *http.Server
	listener      net.Listener
	listenAddr    string
	running       bool
	lastError     string
	closed        bool
	viewerOnline  bool
	viewerTabs    []hubViewerSession
	viewerDevices []hubViewerDevice
	viewerGroups  []string
	delegations   map[string]*hubDelegation // keyed by 12-hex ShortID
	terminated    map[string]hubTerminated  // keyed by 12-hex ShortID

	subMu       sync.Mutex
	nextSubID   uint64
	subscribers map[uint64]chan hubSSEEvent

	replyMu sync.Mutex
	pending map[string]chan hubReplyPayload

	stageMu     sync.Mutex
	stagedFiles map[string]*hubStagedFile

	auditMu      sync.Mutex
	auditEntries []HubAuditEntry

	reqSeq atomic.Uint64
}

func newHubManager(ctx context.Context, desktopHost *host.Desktop) *hubManager {
	return newHubManagerWithOptions(ctx, desktopHost, hubManagerOptions{})
}

func newHubManagerWithOptions(ctx context.Context, desktopHost *host.Desktop, opts hubManagerOptions) *hubManager {
	dir := opts.configDir
	customDir := dir != ""
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dir = filepath.Join(base, "Linzhuo")
		}
	}
	m := &hubManager{
		parentCtx:       ctx,
		desktopHost:     desktopHost,
		configDir:       dir,
		customConfigDir: customDir,
		bindHost:        opts.bindHost,
		allowZeroPort:   opts.allowZeroPort,
		advertiseHostFn: opts.advertiseHostFn,
		pushHubTrustFn:  opts.pushHubTrustFn,
		onBringToFront:  opts.onBringToFront,
		setupWakeCh:     make(chan struct{}, 1),
		config: HubConfig{
			Enabled:         false,
			Port:            defaultHubPort,
			Token:           generateHubToken(),
			ReadOnly:        false,
			AutoPause:       false,
			SensitiveGuard:  true,
			AuthorizedPeers: make(map[string]HubSyncedPeer),
		},
		delegations: make(map[string]*hubDelegation),
		terminated:  make(map[string]hubTerminated),
		subscribers: make(map[uint64]chan hubSSEEvent),
		pending:     make(map[string]chan hubReplyPayload),
		stagedFiles: make(map[string]*hubStagedFile),
	}
	if !opts.disableLocalMCP {
		mcpAddr := strings.TrimSpace(opts.localMCPAddr)
		if mcpAddr == "" {
			if customDir {
				mcpAddr = "127.0.0.1:0"
			} else {
				mcpAddr = mcp.DefaultLocalMCPAddr
			}
		}
		m.localMCP = mcp.NewLocalMCPBridge(mcp.LocalMCPBridgeOptions{
			ListenAddr: mcpAddr,
			Version:    update.BuildVersion,
			ResolveConfig: func() (mcp.HubConfig, error) {
				if customDir {
					return mcp.LoadHubConfig(filepath.Join(dir, mcpHubFileName))
				}
				return mcp.ResolveHubConfig("auto")
			},
		})
	}
	m.loadConfigFromDisk()
	m.loadAuditFromDisk()
	return m
}

func generateHubToken() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Errorf("generate hub token: %w", err))
	}
	return hex.EncodeToString(raw[:])
}

func isValidHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (m *hubManager) configPath() string {
	if m.configDir == "" {
		return ""
	}
	return filepath.Join(m.configDir, hubConfigFileName)
}

func (m *hubManager) loadConfigFromDisk() {
	path := m.configPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var loaded HubConfig
	if json.Unmarshal(data, &loaded) != nil {
		return
	}
	if loaded.Port == 0 && !m.allowZeroPort {
		loaded.Port = defaultHubPort
	}
	if !isValidHex64(loaded.Token) {
		loaded.Token = generateHubToken()
	} else {
		loaded.Token = strings.ToLower(loaded.Token)
	}
	normalizedPeers := make(map[string]HubSyncedPeer, len(loaded.AuthorizedPeers))
	for k, peer := range loaded.AuthorizedPeers {
		id := strings.ToLower(strings.TrimSpace(peer.ID))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(k))
		}
		if len(id) > 12 {
			id = id[:12]
		}
		if id == "" {
			continue
		}
		peer.ID = id
		normalizedPeers[id] = peer
	}
	loaded.AuthorizedPeers = normalizedPeers
	m.mu.Lock()
	m.config = loaded
	m.mu.Unlock()
}

func (m *hubManager) saveConfigLocked() error {
	path := m.configPath()
	if path == "" {
		return errors.New("无法确定配置目录")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.config, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hub-delegation-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		// Windows rename over existing file can occasionally fail if briefly held.
		_ = os.Remove(path)
		if retryErr := os.Rename(tmpName, path); retryErr != nil {
			return err
		}
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func (m *hubManager) ensureCertificateLocked() error {
	if len(m.cert.Certificate) > 0 && m.fingerprint != "" {
		return nil
	}
	if m.configDir == "" {
		return errors.New("无法确定证书目录")
	}
	hubPath := filepath.Join(m.configDir, hubIdentityFile)
	hostPath := filepath.Join(m.configDir, hostIdentityFile)
	identityPath := hubPath
	if _, err := os.Stat(hubPath); errors.Is(err, os.ErrNotExist) {
		if _, hostErr := os.Stat(hostPath); hostErr == nil {
			identityPath = hostPath
		}
	}
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), m.config.Port)
	if addr.Port() == 0 {
		addr = netip.AddrPortFrom(addr.Addr(), defaultHubPort)
	}
	_, cert, err := pairing.LoadIdentity(addr, identityPath)
	if err != nil && identityPath == hostPath {
		// Fall back to dedicated hub-identity.pem if host-identity.pem is unreadable/corrupt.
		_, cert, err = pairing.LoadIdentity(addr, hubPath)
	}
	if err != nil {
		return fmt.Errorf("加载 Hub TLS 证书失败: %w", err)
	}
	sum := sha256.Sum256(cert.Certificate[0])
	m.cert = cert
	m.fingerprint = hex.EncodeToString(sum[:])
	return nil
}

// StartIfEnabled starts the LAN TLS 1.3 server only when persisted config has enabled=true.
func (m *hubManager) StartIfEnabled() {
	m.mu.Lock()
	enabled := m.config.Enabled
	m.mu.Unlock()
	if !enabled {
		return
	}
	m.mu.Lock()
	if err := m.startLocked(); err != nil {
		m.lastError = err.Error()
		m.mu.Unlock()
		log.Printf("[hub] 自动启动 AI 跨机委派枢纽失败: %v", err)
		return
	}
	if err := m.saveLocalMCPHubLocked(); err != nil {
		log.Printf("[hub] 自动保存本机 mcp-hub.json 失败: %v", err)
	}
	m.mu.Unlock()
	m.syncLocalMCP()
}

// StartLocalMCPAndWatch starts the loopback Streamable HTTP MCP bridge if saved
// Hub credentials already exist on this machine, registers the desktop hub-trust
// callback, and watches for cross-process setup confirmation signals written by
// LinzhuoService.
func (m *hubManager) StartLocalMCPAndWatch() {
	go m.syncLocalMCP()
	if !m.customConfigDir {
		host.SetHubTrustCallback(func(ev host.HubTrustEvent) {
			m.syncLocalMCP()
			if !ev.Revoked && ev.PromptSetup {
				m.triggerSetupPromptCheck()
			}
		})
	}
	go m.watchSetupPrompt()
}

func (m *hubManager) syncLocalMCP() {
	if m.localMCP == nil {
		return
	}
	if err := m.localMCP.Sync(); err != nil {
		log.Printf("[mcp-http] 同步本机 MCP 接口失败: %v", err)
	}
}

func (m *hubManager) triggerSetupPromptCheck() {
	select {
	case m.setupWakeCh <- struct{}{}:
	default:
	}
}

func (m *hubManager) readPendingSetupPrompt() *HubSetupPromptPayload {
	var prompt *host.HubSetupPrompt
	var ok bool
	if m.customConfigDir {
		raw, err := os.ReadFile(filepath.Join(m.configDir, "hub-setup-prompt.json"))
		if err == nil {
			var p host.HubSetupPrompt
			if json.Unmarshal(raw, &p) == nil && strings.TrimSpace(p.ID) != "" {
				prompt = &p
				ok = true
			}
		}
	} else {
		prompt, ok = host.ReadHubSetupPrompt(m.configDir)
	}
	if !ok || prompt == nil {
		return nil
	}
	mcpURL := mcp.DefaultLocalMCPURL
	if m.localMCP != nil {
		mcpURL = m.localMCP.URL()
	}
	return &HubSetupPromptPayload{
		ID:      prompt.ID,
		HubName: prompt.HubName,
		HubID:   prompt.HubID,
		MCPURL:  mcpURL,
		Clients: mcp.DetectAIClients(mcpURL, defaultMCPCommand()),
	}
}

func (m *hubManager) watchSetupPrompt() {
	check := func() {
		payload := m.readPendingSetupPrompt()
		if payload == nil {
			return
		}
		m.mu.Lock()
		already := m.lastPromptID == payload.ID
		if !already {
			m.lastPromptID = payload.ID
		}
		closed := m.closed
		bringToFront := m.onBringToFront
		m.mu.Unlock()
		if already || closed {
			return
		}
		m.syncLocalMCP()
		if m.localMCP != nil {
			payload.MCPURL = m.localMCP.URL()
			payload.Clients = mcp.DetectAIClients(payload.MCPURL, defaultMCPCommand())
		}
		if bringToFront != nil {
			bringToFront()
		}
		m.broadcastEvent(hubSSEEvent{
			Type:        "setup-prompt",
			SetupPrompt: payload,
		})
	}

	check()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.parentCtx.Done():
			return
		case <-m.setupWakeCh:
			check()
		case <-ticker.C:
			m.mu.Lock()
			closed := m.closed
			m.mu.Unlock()
			if closed {
				return
			}
			check()
		}
	}
}

type localMCPHubCredential struct {
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
	Name        string `json:"name,omitempty"`
}

func (m *hubManager) localMCPHubPath() string {
	if m.configDir == "" {
		return ""
	}
	return filepath.Join(m.configDir, mcpHubFileName)
}

// localHubAddressLocked returns an address guaranteed to be reachable on this
// Hub's exact listener interface (127.0.0.1:<port> when listening on all NICs,
// or <bindHost>:<port> when pinned to a specific bind address).
func (m *hubManager) localHubAddressLocked() string {
	port := strconv.Itoa(int(m.actualPortLocked()))
	hostAddr := strings.TrimSpace(m.bindHost)
	if hostAddr == "" || hostAddr == "0.0.0.0" || hostAddr == "::" {
		hostAddr = "127.0.0.1"
	}
	return net.JoinHostPort(hostAddr, port)
}

func (m *hubManager) remoteHubAddressLocked() string {
	return net.JoinHostPort(m.preferredAdvertiseHost(), strconv.Itoa(int(m.actualPortLocked())))
}

func (m *hubManager) saveLocalMCPHubLocked() error {
	path := m.localMCPHubPath()
	if path == "" {
		return errors.New("无法确定本机 mcp-hub.json 路径")
	}
	if m.fingerprint == "" || m.config.Token == "" {
		return errors.New("Hub 凭据尚未初始化")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	cred := localMCPHubCredential{
		Address:     m.localHubAddressLocked(),
		Fingerprint: strings.ToLower(m.fingerprint),
		Token:       strings.ToLower(m.config.Token),
		Name:        m.hubName(),
	}
	data, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcp-hub-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(path)
		if retryErr := os.Rename(tmpName, path); retryErr != nil {
			return err
		}
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

// removeLocalMCPHubIfOwnedLocked removes local mcp-hub.json only when it points
// to this Hub's certificate fingerprint, preserving credentials pushed by other Hubs.
func (m *hubManager) removeLocalMCPHubIfOwnedLocked() {
	path := m.localMCPHubPath()
	if path == "" || m.fingerprint == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cred localMCPHubCredential
	if json.Unmarshal(raw, &cred) != nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(cred.Fingerprint), m.fingerprint) {
		_ = os.Remove(path)
	}
}

func (m *hubManager) isLocalMCPHubReadyLocked() bool {
	if !m.config.Enabled || !m.running || m.fingerprint == "" || m.config.Token == "" {
		return false
	}
	path := m.localMCPHubPath()
	if path == "" {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var cred localMCPHubCredential
	if json.Unmarshal(raw, &cred) != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(cred.Fingerprint), m.fingerprint) &&
		subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(cred.Token))), []byte(strings.ToLower(m.config.Token))) == 1 &&
		strings.TrimSpace(cred.Address) == m.localHubAddressLocked()
}

func defaultMCPCommand() string {
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	}
	switch runtime.GOOS {
	case "windows":
		if exe != "" && strings.EqualFold(filepath.Base(exe), "Linzhuo.exe") {
			return exe
		}
		return `C:\Program Files\Linzhuo\Linzhuo.exe`
	case "darwin":
		if exe != "" && strings.Contains(exe, ".app/Contents/MacOS/") {
			return exe
		}
		return "/Applications/Linzhuo.app/Contents/MacOS/Linzhuo"
	default:
		if exe != "" && (filepath.Base(exe) == "linzhuo" || filepath.Base(exe) == "lanremote") {
			return exe
		}
		return "linzhuo"
	}
}

func (m *hubManager) startLocked() error {
	if m.closed {
		return errors.New("Hub 已关闭")
	}
	if err := m.ensureCertificateLocked(); err != nil {
		return err
	}
	if m.running && m.listener != nil {
		if m.config.Port == 0 {
			m.lastError = ""
			return nil
		}
		if tcpAddr, ok := m.listener.Addr().(*net.TCPAddr); ok && uint16(tcpAddr.Port) == m.config.Port {
			m.lastError = ""
			return nil
		}
		m.stopServerLocked()
	}
	bindAddr := fmt.Sprintf(":%d", m.config.Port)
	if m.bindHost != "" {
		bindAddr = net.JoinHostPort(m.bindHost, strconv.Itoa(int(m.config.Port)))
	}
	rawListener, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return fmt.Errorf("无法监听 Hub 端口 %d: %w", m.config.Port, err)
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{m.cert},
	}
	tlsListener := tls.NewListener(rawListener, tlsCfg)
	srv := &http.Server{
		Handler:           m.lanHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	m.server = srv
	m.listener = tlsListener
	m.listenAddr = rawListener.Addr().String()
	m.running = true
	m.lastError = ""
	log.Printf("[hub] AI 跨机委派枢纽已启动 (%s, TLS 1.3)", m.listenAddr)
	go func(server *http.Server, listener net.Listener) {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Printf("[hub] 服务退出: %v", err)
			m.mu.Lock()
			if m.server == server {
				m.running = false
				m.listenAddr = ""
				m.lastError = err.Error()
			}
			m.mu.Unlock()
		}
	}(srv, tlsListener)
	return nil
}

func (m *hubManager) stopServerLocked() {
	srv := m.server
	ln := m.listener
	m.server = nil
	m.listener = nil
	m.listenAddr = ""
	m.running = false
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func (m *hubManager) activeDelegationCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.delegations)
}

func (m *hubManager) emergencyStopAll() int {
	if m == nil {
		return 0
	}
	const reason = "紧急断开已终止 AI 委派"
	m.mu.Lock()
	if len(m.delegations) == 0 {
		m.mu.Unlock()
		return 0
	}
	released := make([]hubCommandDevice, 0, len(m.delegations))
	now := time.Now().UTC()
	for id, deleg := range m.delegations {
		if deleg != nil {
			released = append(released, hubCommandDevice{
				ID:        deleg.DeviceID,
				RawID:     deleg.RawID,
				ViewerKey: deleg.ViewerKey,
				Name:      deleg.DeviceName,
			})
		}
		delete(m.delegations, id)
		m.terminated[id] = hubTerminated{Reason: reason, At: now}
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	for _, dev := range released {
		devCopy := dev
		m.recordAudit(HubAuditEntry{
			Caller:     "human",
			DeviceID:   devCopy.ID,
			DeviceName: devCopy.Name,
			Action:     "emergency_lockdown",
			Summary:    reason,
			Outcome:    "ok",
		})
		m.broadcastEvent(hubSSEEvent{
			Type:   "release",
			Device: &devCopy,
			Reason: reason,
		})
	}
	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})
	return len(released)
}

func (m *hubManager) Close() {
	m.mu.Lock()
	m.closed = true
	m.stopServerLocked()
	m.delegations = make(map[string]*hubDelegation)
	m.terminated = make(map[string]hubTerminated)
	m.mu.Unlock()

	if !m.customConfigDir {
		host.SetHubTrustCallback(nil)
	}
	if m.localMCP != nil {
		_ = m.localMCP.Close()
	}

	m.subMu.Lock()
	for id, ch := range m.subscribers {
		close(ch)
		delete(m.subscribers, id)
	}
	m.subMu.Unlock()

	m.replyMu.Lock()
	for id, ch := range m.pending {
		close(ch)
		delete(m.pending, id)
	}
	m.replyMu.Unlock()

	m.stageMu.Lock()
	for id, st := range m.stagedFiles {
		if st != nil && st.path != "" {
			_ = os.Remove(st.path)
		}
		delete(m.stagedFiles, id)
	}
	m.stageMu.Unlock()
}

func (m *hubManager) hubName() string {
	if m.desktopHost != nil {
		if name := strings.TrimSpace(m.desktopHost.Status().Name); name != "" {
			return name
		}
	}
	if name, err := os.Hostname(); err == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return "Linzhuo-Hub"
}

func (m *hubManager) preferredAdvertiseHost() string {
	if m.advertiseHostFn != nil {
		if h := strings.TrimSpace(m.advertiseHostFn(m.parentCtx)); h != "" {
			return h
		}
	}
	if m.bindHost != "" {
		return m.bindHost
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if choice, _ := netinfo.Preferred(ctx); choice.Addr.IsValid() {
		return choice.Addr.Unmap().WithZone("").String()
	}
	return "127.0.0.1"
}

func (m *hubManager) actualPortLocked() uint16 {
	if m.listener != nil {
		if addr, ok := m.listener.Addr().(*net.TCPAddr); ok && addr.Port > 0 {
			return uint16(addr.Port)
		}
	}
	if m.config.Port > 0 {
		return m.config.Port
	}
	return defaultHubPort
}

func (m *hubManager) buildHubLinkLocked() string {
	if !m.config.Enabled || !m.running || m.fingerprint == "" || m.config.Token == "" {
		return ""
	}
	hostAddr := m.preferredAdvertiseHost()
	port := m.actualPortLocked()
	return fmt.Sprintf("linzhuo-hub://%s/%s#%s", net.JoinHostPort(hostAddr, strconv.Itoa(int(port))), m.fingerprint, m.config.Token)
}

func (m *hubManager) snapshotDelegationsLocked() []HubDelegationSession {
	out := make([]HubDelegationSession, 0, len(m.delegations))
	for _, d := range m.delegations {
		out = append(out, HubDelegationSession{
			DeviceID:     d.DeviceID,
			DeviceName:   d.DeviceName,
			Caller:       d.Caller,
			Paused:       d.Paused,
			PausedReason: d.PausedReason,
			LastAction:   d.LastAction,
			UpdatedAt:    d.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeviceName == out[j].DeviceName {
			return out[i].DeviceID < out[j].DeviceID
		}
		return out[i].DeviceName < out[j].DeviceName
	})
	return out
}

func (m *hubManager) loadOwnerInvitesFromDisk() map[[32]byte]pairing.Invite {
	if m.configDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(m.configDir, ownerInvitesFileName))
	if err != nil {
		return nil
	}
	var links []string
	if json.Unmarshal(raw, &links) != nil {
		return nil
	}
	out := make(map[[32]byte]pairing.Invite, len(links))
	for _, item := range links {
		inv, err := pairing.Parse(item)
		if err != nil || strings.TrimSpace(inv.Token) == "" {
			continue
		}
		if _, exists := out[inv.Fingerprint]; !exists {
			out[inv.Fingerprint] = inv
		}
	}
	return out
}

func (m *hubManager) collectOwnerPairedPeers() []host.HubSyncPeerInfo {
	if m.desktopHost != nil {
		return m.desktopHost.OwnerPairedPeers()
	}
	invites := m.loadOwnerInvitesFromDisk()
	if len(invites) == 0 {
		return nil
	}
	out := make([]host.HubSyncPeerInfo, 0, len(invites))
	for fp, inv := range invites {
		fpHex := hex.EncodeToString(fp[:])
		addr := inv.Authority()
		out = append(out, host.HubSyncPeerInfo{
			ID:             fpHex[:12],
			FullID:         fpHex,
			Name:           addr,
			Address:        addr,
			HasOwnerInvite: true,
		})
	}
	return out
}

func (m *hubManager) findOwnerInvite(idPrefix, liveAddress string) (pairing.Invite, bool) {
	prefix := strings.ToLower(strings.TrimSpace(idPrefix))
	if len(prefix) < 8 {
		return pairing.Invite{}, false
	}
	if m.desktopHost != nil {
		if inv, ok := m.desktopHost.OwnerInviteForPeer(prefix, liveAddress); ok {
			return inv, true
		}
	}
	invites := m.loadOwnerInvitesFromDisk()
	var matched pairing.Invite
	var matchedFP string
	count := 0
	for fp, inv := range invites {
		fpHex := hex.EncodeToString(fp[:])
		if fpHex == prefix {
			matched = inv
			matchedFP = fpHex
			count = 1
			break
		}
		if strings.HasPrefix(fpHex, prefix) {
			matched = inv
			matchedFP = fpHex
			count++
		}
	}
	if count != 1 || strings.TrimSpace(matched.Token) == "" {
		return pairing.Invite{}, false
	}
	endpoint := strings.TrimSpace(liveAddress)
	if endpoint == "" {
		for _, dev := range m.collectDevices() {
			if strings.EqualFold(dev.FullID, matchedFP) || strings.EqualFold(dev.ShortID, matchedFP[:12]) {
				if strings.TrimSpace(dev.Address) != "" {
					endpoint = strings.TrimSpace(dev.Address)
					break
				}
			}
		}
	}
	if endpoint != "" {
		if updated, err := matched.WithEndpoint(endpoint); err == nil {
			matched = updated
		}
	}
	return matched, true
}

func (m *hubManager) pushHubTrust(ctx context.Context, inv pairing.Invite, payload host.HubTrustPayload) error {
	if m.pushHubTrustFn != nil {
		return m.pushHubTrustFn(ctx, inv, payload)
	}
	return host.PushHubTrust(ctx, inv, payload)
}

func (m *hubManager) mergeSyncablePeersLocked(ownerPeers []host.HubSyncPeerInfo, resolved []hubResolvedDevice) (map[string]HubSyncedPeer, []HubSyncablePeer) {
	selfShort := ""
	if len(m.fingerprint) >= 12 {
		selfShort = strings.ToLower(m.fingerprint[:12])
	}
	authCopy := make(map[string]HubSyncedPeer, len(m.config.AuthorizedPeers))
	for k, v := range m.config.AuthorizedPeers {
		id := strings.ToLower(strings.TrimSpace(v.ID))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(k))
		}
		if id == "" || (selfShort != "" && id == selfShort) {
			continue
		}
		v.ID = id
		authCopy[id] = v
	}

	byID := make(map[string]*HubSyncablePeer)
	upsert := func(shortID string) *HubSyncablePeer {
		shortID = strings.ToLower(strings.TrimSpace(shortID))
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		if shortID == "" || (selfShort != "" && shortID == selfShort) {
			return nil
		}
		cur, ok := byID[shortID]
		if !ok {
			cur = &HubSyncablePeer{ID: shortID}
			byID[shortID] = cur
		}
		return cur
	}

	for _, op := range ownerPeers {
		entry := upsert(op.ID)
		if entry == nil {
			continue
		}
		if op.FullID != "" {
			entry.FullID = op.FullID
		}
		if op.Name != "" {
			entry.Name = op.Name
		}
		if op.OS != "" {
			entry.OS = op.OS
		}
		if op.Address != "" {
			entry.Address = op.Address
		}
		if op.Online {
			entry.Online = true
		}
		if op.HasOwnerInvite {
			entry.HasOwnerInvite = true
		}
	}

	for _, d := range resolved {
		entry := upsert(d.ShortID)
		if entry == nil {
			continue
		}
		if len(d.FullID) > len(entry.FullID) {
			entry.FullID = d.FullID
		}
		if d.Name != "" && (entry.Name == "" || entry.Name == entry.Address) {
			entry.Name = d.Name
		} else if d.Name != "" {
			entry.Name = d.Name
		}
		if d.OS != "" {
			entry.OS = d.OS
		}
		if d.Address != "" {
			entry.Address = d.Address
		}
		entry.Online = true
		if d.Connected {
			entry.Connected = true
		}
	}

	for id, synced := range authCopy {
		entry := upsert(id)
		if entry == nil {
			continue
		}
		entry.Authorized = true
		entry.SyncedAt = synced.SyncedAt
		if entry.Name == "" || entry.Name == entry.Address {
			if synced.Name != "" {
				entry.Name = synced.Name
			}
		}
		if entry.OS == "" && synced.OS != "" {
			entry.OS = synced.OS
		}
		if entry.Address == "" && synced.Address != "" {
			entry.Address = synced.Address
		}
	}

	peers := make([]HubSyncablePeer, 0, len(byID))
	for _, entry := range byID {
		entry.CanSync = entry.HasOwnerInvite || entry.Connected
		if entry.Name == "" {
			if entry.Address != "" {
				entry.Name = entry.Address
			} else {
				entry.Name = entry.ID
			}
		}
		peers = append(peers, *entry)
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Authorized != peers[j].Authorized {
			return peers[i].Authorized
		}
		if peers[i].CanSync != peers[j].CanSync {
			return peers[i].CanSync
		}
		if peers[i].Connected != peers[j].Connected {
			return peers[i].Connected
		}
		if peers[i].HasOwnerInvite != peers[j].HasOwnerInvite {
			return peers[i].HasOwnerInvite
		}
		if peers[i].Online != peers[j].Online {
			return peers[i].Online
		}
		if peers[i].Name != peers[j].Name {
			return peers[i].Name < peers[j].Name
		}
		return peers[i].ID < peers[j].ID
	})
	return authCopy, peers
}

func (m *hubManager) configSnapshot() HubConfigSnapshot {
	ownerPeers := m.collectOwnerPairedPeers()
	resolved := m.collectDevices()

	m.mu.Lock()
	defer m.mu.Unlock()
	authCopy, syncable := m.mergeSyncablePeersLocked(ownerPeers, resolved)
	extraApps := append([]string(nil), m.config.SensitiveExtraApps...)
	if extraApps == nil {
		extraApps = []string{}
	}
	allowApps := append([]string(nil), m.config.SensitiveAllowApps...)
	if allowApps == nil {
		allowApps = []string{}
	}
	return HubConfigSnapshot{
		Enabled:            m.config.Enabled,
		Port:               m.config.Port,
		ReadOnly:           m.config.ReadOnly,
		AutoPause:          m.config.AutoPause,
		SensitiveGuard:     m.config.SensitiveGuard,
		SensitiveExtraApps: extraApps,
		SensitiveAllowApps: allowApps,
		HubLink:            m.buildHubLinkLocked(),
		Fingerprint:        m.fingerprint,
		Running:            m.running,
		ListenAddr:         m.listenAddr,
		HubName:            m.hubName(),
		Platform:           runtime.GOOS,
		DefaultCommand:     defaultMCPCommand(),
		LocalSaved:         m.isLocalMCPHubReadyLocked(),
		AuthorizedPeers:    authCopy,
		SyncablePeers:      syncable,
		ActiveDelegations:  m.snapshotDelegationsLocked(),
		Error:              m.lastError,
	}
}

type hubConfigUpdateRequest struct {
	Enabled            *bool     `json:"enabled"`
	Port               *uint16   `json:"port"`
	ReadOnly           *bool     `json:"readOnly"`
	AutoPause          *bool     `json:"autoPause"`
	SensitiveGuard     *bool     `json:"sensitiveGuard"`
	SensitiveExtraApps *[]string `json:"sensitiveExtraApps"`
	SensitiveAllowApps *[]string `json:"sensitiveAllowApps"`
	RotateToken        bool      `json:"rotateToken"`
}

func isReservedLinzhuoPort(port uint16) bool {
	return (port >= 48731 && port <= 48735) || port == mcp.DefaultLocalMCPPort
}

func (m *hubManager) updateConfig(req hubConfigUpdateRequest) (HubConfigSnapshot, error) {
	m.mu.Lock()
	prev := m.config
	next := m.config
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.Port != nil {
		if (*req.Port == 0 && !m.allowZeroPort) || isReservedLinzhuoPort(*req.Port) {
			m.mu.Unlock()
			return m.configSnapshot(), errors.New("Hub 端口需在 1–65535 之间，且需避开邻桌保留端口 48731–48735 与 48738")
		}
		next.Port = *req.Port
	}
	if req.ReadOnly != nil {
		next.ReadOnly = *req.ReadOnly
	}
	if req.AutoPause != nil {
		next.AutoPause = *req.AutoPause
	}
	if req.SensitiveGuard != nil {
		next.SensitiveGuard = *req.SensitiveGuard
	}
	if req.SensitiveExtraApps != nil {
		next.SensitiveExtraApps = host.NormalizeForegroundKeywords(*req.SensitiveExtraApps)
	}
	if req.SensitiveAllowApps != nil {
		next.SensitiveAllowApps = host.NormalizeForegroundKeywords(*req.SensitiveAllowApps)
	}
	if req.RotateToken || !isValidHex64(next.Token) {
		next.Token = generateHubToken()
	}
	portChanged := prev.Port != next.Port
	tokenRotated := req.RotateToken || prev.Token != next.Token

	m.config = next
	var releasedDevices []hubCommandDevice
	var startErr error
	if next.Enabled {
		if prev.Port != next.Port && m.running {
			m.stopServerLocked()
		}
		if err := m.startLocked(); err != nil {
			startErr = err
			m.lastError = err.Error()
			// Roll back enabled state if the new port failed to bind while previously stopped.
			if !prev.Enabled {
				m.config.Enabled = false
			} else if prev.Port != next.Port {
				m.config.Port = prev.Port
				_ = m.startLocked()
			}
		}
	} else {
		if m.running {
			m.stopServerLocked()
			log.Printf("[hub] AI 跨机委派枢纽已关闭")
		}
		for _, d := range m.delegations {
			releasedDevices = append(releasedDevices, hubCommandDevice{
				ID:        d.DeviceID,
				RawID:     d.RawID,
				ViewerKey: d.ViewerKey,
				Name:      d.DeviceName,
			})
		}
		m.delegations = make(map[string]*hubDelegation)
		m.terminated = make(map[string]hubTerminated)
		m.lastError = ""
	}
	if startErr == nil {
		if err := m.saveConfigLocked(); err != nil {
			m.lastError = err.Error()
			startErr = err
		}
	}
	if startErr == nil {
		if m.config.Enabled {
			if err := m.saveLocalMCPHubLocked(); err != nil {
				log.Printf("[hub] 自动保存本机 mcp-hub.json 失败: %v", err)
			}
		} else {
			m.removeLocalMCPHubIfOwnedLocked()
		}
	}

	var peersToRepush []HubSyncedPeer
	var repushPayload host.HubTrustPayload
	if startErr == nil && m.config.Enabled && (tokenRotated || portChanged) && len(m.config.AuthorizedPeers) > 0 {
		for _, p := range m.config.AuthorizedPeers {
			peersToRepush = append(peersToRepush, p)
		}
		repushPayload = host.HubTrustPayload{
			Address:     m.remoteHubAddressLocked(),
			Fingerprint: m.fingerprint,
			Token:       m.config.Token,
			Name:        m.hubName(),
		}
	}

	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	if startErr == nil {
		m.syncLocalMCP()
		if m.localMCP != nil && (prev.ReadOnly != next.ReadOnly || prev.Enabled != next.Enabled) {
			m.localMCP.NotifyToolsChanged()
		}
	}

	for _, dev := range releasedDevices {
		devCopy := dev
		m.broadcastEvent(hubSSEEvent{
			Type:   "release",
			Device: &devCopy,
			Reason: "Hub 已关闭",
		})
	}
	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})

	var syncWarnings []string
	if len(peersToRepush) > 0 {
		syncWarnings = m.repushAuthorizedPeers(peersToRepush, repushPayload)
	}

	snap := m.configSnapshot()
	if len(syncWarnings) > 0 {
		snap.SyncWarnings = syncWarnings
	}
	return snap, startErr
}

func (m *hubManager) findConnectedPeer(shortID string) (hubResolvedDevice, bool) {
	shortID = strings.ToLower(strings.TrimSpace(shortID))
	if shortID == "" {
		return hubResolvedDevice{}, false
	}
	for _, dev := range m.collectDevices() {
		if dev.Connected && strings.EqualFold(dev.ShortID, shortID) {
			return dev, true
		}
	}
	return hubResolvedDevice{}, false
}

func (m *hubManager) pushHubTrustViaSession(ctx context.Context, dev hubResolvedDevice, payload host.HubTrustPayload) error {
	rawParams, err := json.Marshal(payload)
	if err != nil {
		return errors.New("编码 AI 枢纽凭据失败")
	}
	reply, err := m.dispatchToViewer(ctx, hubSSEEvent{
		Type: "hub-trust",
		Device: &hubCommandDevice{
			ID:        dev.ShortID,
			RawID:     dev.FullID,
			ViewerKey: dev.ViewerKey,
			Name:      dev.Name,
			Address:   dev.Address,
		},
		Params: rawParams,
	}, hubTrustSyncTimeout)
	if err != nil {
		return err
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "通过当前远控通道同步 AI 枢纽凭据失败"
		}
		return errors.New(msg)
	}
	return nil
}

func (m *hubManager) validateRemoteHubAddress(addr string) error {
	if m.advertiseHostFn != nil || m.bindHost != "" {
		return nil
	}
	ap, err := netip.ParseAddrPort(strings.TrimSpace(addr))
	if err != nil || ap.Port() == 0 {
		return errors.New("无法获取本机局域网 IP 地址，请检查局域网连接后重试")
	}
	ip := ap.Addr().Unmap()
	if ip.IsLoopback() || !pairing.IsLocal(ip) {
		return errors.New("无法获取本机局域网 IP 地址，请检查局域网连接后重试")
	}
	return nil
}

func (m *hubManager) syncHubTrustToPeer(ctx context.Context, shortID, liveAddress string, payload host.HubTrustPayload) (pushedAddr string, status int, err error) {
	if !payload.Revoke {
		if addrErr := m.validateRemoteHubAddress(payload.Address); addrErr != nil {
			return "", http.StatusConflict, addrErr
		}
	}

	inv, hasOwner := m.findOwnerInvite(shortID, liveAddress)
	connectedDev, hasConnected := m.findConnectedPeer(shortID)

	if hasOwner {
		pushCtx, cancel := context.WithTimeout(ctx, hubTrustSyncTimeout)
		pushErr := m.pushHubTrust(pushCtx, inv, payload)
		cancel()
		if pushErr == nil {
			return inv.Authority(), http.StatusOK, nil
		}
		if hasConnected {
			sessCtx, sessCancel := context.WithTimeout(ctx, hubTrustSyncTimeout)
			sessErr := m.pushHubTrustViaSession(sessCtx, connectedDev, payload)
			sessCancel()
			if sessErr == nil {
				addr := strings.TrimSpace(connectedDev.Address)
				if addr == "" {
					addr = inv.Authority()
				}
				return addr, http.StatusOK, nil
			}
			return "", http.StatusBadGateway, sessErr
		}
		return "", http.StatusBadGateway, pushErr
	}

	if hasConnected {
		sessCtx, sessCancel := context.WithTimeout(ctx, hubTrustSyncTimeout)
		sessErr := m.pushHubTrustViaSession(sessCtx, connectedDev, payload)
		sessCancel()
		if sessErr != nil {
			return "", http.StatusBadGateway, sessErr
		}
		addr := strings.TrimSpace(connectedDev.Address)
		if addr == "" {
			addr = strings.TrimSpace(liveAddress)
		}
		return addr, http.StatusOK, nil
	}

	return "", http.StatusConflict, errors.New("请先在首页连接该设备（或用配对链接配对），再点击一键授权")
}

func (m *hubManager) repushAuthorizedPeers(peers []HubSyncedPeer, payload host.HubTrustPayload) []string {
	ctx, cancel := context.WithTimeout(m.parentCtx, hubTrustSyncTimeout)
	defer cancel()

	type outcome struct {
		peer HubSyncedPeer
		err  error
	}
	results := make([]outcome, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Add(1)
		go func(idx int, peer HubSyncedPeer) {
			defer wg.Done()
			_, _, err := m.syncHubTrustToPeer(ctx, peer.ID, peer.Address, payload)
			results[idx] = outcome{peer: peer, err: err}
		}(i, p)
	}
	wg.Wait()

	now := time.Now().UTC().Format(time.RFC3339)
	updatedAny := false
	var warnings []string

	m.mu.Lock()
	for _, res := range results {
		if res.err == nil {
			if cur, exists := m.config.AuthorizedPeers[res.peer.ID]; exists {
				cur.SyncedAt = now
				m.config.AuthorizedPeers[res.peer.ID] = cur
				updatedAny = true
			}
			continue
		}
		label := res.peer.Name
		if label == "" {
			label = res.peer.ID
		}
		warnings = append(warnings, fmt.Sprintf("%s 离线或未响应，未能同步新凭据，上线后请点击「重新同步」", label))
	}
	if updatedAny {
		_ = m.saveConfigLocked()
	}
	m.mu.Unlock()

	sort.Strings(warnings)
	return warnings
}

type hubSyncPeerRequest struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	OS          string `json:"os"`
	Revoke      bool   `json:"revoke"`
	PromptSetup *bool  `json:"promptSetup,omitempty"`
}

func (m *hubManager) syncPeer(ctx context.Context, req hubSyncPeerRequest) (HubConfigSnapshot, int, error) {
	shortID, _ := canonicalDeviceID(req.ID, "", "")
	shortID = strings.ToLower(strings.TrimSpace(shortID))
	if len(shortID) < 8 {
		return m.configSnapshot(), http.StatusBadRequest, errors.New("设备标识无效")
	}

	if req.Revoke {
		var warnings []string
		_, _, err := m.syncHubTrustToPeer(ctx, shortID, req.Address, host.HubTrustPayload{Revoke: true})
		if err != nil {
			label := strings.TrimSpace(req.Name)
			if label == "" {
				label = shortID
			}
			warnings = append(warnings, fmt.Sprintf("%s 当前离线或未连接，已从本机列表移除；如需立即作废旧凭据，可在高级设置中轮换加密凭据。", label))
		}
		m.mu.Lock()
		delete(m.config.AuthorizedPeers, shortID)
		saveErr := m.saveConfigLocked()
		m.mu.Unlock()
		snap := m.configSnapshot()
		snap.SyncWarnings = warnings
		if saveErr != nil {
			return snap, http.StatusInternalServerError, saveErr
		}
		return snap, http.StatusOK, nil
	}

	promptSetup := true
	if req.PromptSetup != nil {
		promptSetup = *req.PromptSetup
	}
	m.mu.Lock()
	enabled := m.config.Enabled && m.running && m.fingerprint != "" && m.config.Token != ""
	var payload host.HubTrustPayload
	if enabled {
		payload = host.HubTrustPayload{
			Address:     m.remoteHubAddressLocked(),
			Fingerprint: m.fingerprint,
			Token:       m.config.Token,
			Name:        m.hubName(),
			PromptSetup: promptSetup,
		}
	}
	m.mu.Unlock()

	if !enabled {
		return m.configSnapshot(), http.StatusConflict, errors.New("请先开启 AI 跨机枢纽后再授权设备")
	}

	pushedAddr, status, err := m.syncHubTrustToPeer(ctx, shortID, req.Address, payload)
	if err != nil {
		return m.configSnapshot(), status, err
	}

	name := strings.TrimSpace(req.Name)
	osName := strings.TrimSpace(req.OS)
	if name == "" || osName == "" {
		for _, dev := range m.collectDevices() {
			if strings.EqualFold(dev.ShortID, shortID) {
				if name == "" {
					name = dev.Name
				}
				if osName == "" {
					osName = dev.OS
				}
				break
			}
		}
	}
	if name == "" {
		if pushedAddr != "" {
			name = pushedAddr
		} else {
			name = shortID
		}
	}

	m.mu.Lock()
	if m.config.AuthorizedPeers == nil {
		m.config.AuthorizedPeers = make(map[string]HubSyncedPeer)
	}
	m.config.AuthorizedPeers[shortID] = HubSyncedPeer{
		ID:       shortID,
		Name:     name,
		Address:  pushedAddr,
		OS:       osName,
		SyncedAt: time.Now().UTC().Format(time.RFC3339),
	}
	saveErr := m.saveConfigLocked()
	m.mu.Unlock()

	snap := m.configSnapshot()
	if saveErr != nil {
		return snap, http.StatusInternalServerError, saveErr
	}
	return snap, http.StatusOK, nil
}

// --- Device Merging & Canonical Resolution ---

func canonicalDeviceID(rawID, fingerprint, key string) (shortID, fullID string) {
	pickHex := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if len(s) < 12 {
			return ""
		}
		if _, err := hex.DecodeString(s); err != nil {
			return ""
		}
		return s
	}
	if h := pickHex(fingerprint); h != "" {
		return h[:12], h
	}
	if h := pickHex(rawID); h != "" {
		return h[:12], h
	}
	if h := pickHex(key); h != "" {
		return h[:12], h
	}
	raw := strings.TrimSpace(rawID)
	if raw == "" {
		raw = strings.TrimSpace(key)
	}
	if raw == "" {
		return "", ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:6]), raw
}

func (m *hubManager) collectDevices() []hubResolvedDevice {
	var hostDevices []hubViewerDevice
	if m.desktopHost != nil {
		st := m.desktopHost.Status()
		for _, dev := range st.Devices {
			hostDevices = append(hostDevices, hubViewerDevice{
				ID:      dev.ID,
				Name:    dev.Name,
				RawName: dev.Name,
				OS:      dev.OS,
				Address: dev.Address,
				Paired:  dev.Paired,
			})
		}
	}

	m.mu.Lock()
	tabs := append([]hubViewerSession(nil), m.viewerTabs...)
	vDevs := append([]hubViewerDevice(nil), m.viewerDevices...)
	m.mu.Unlock()

	byID := make(map[string]*hubResolvedDevice)
	upsert := func(shortID, fullID string) *hubResolvedDevice {
		if shortID == "" {
			return nil
		}
		cur, ok := byID[shortID]
		if !ok {
			cur = &hubResolvedDevice{ShortID: shortID, FullID: fullID, InputSupported: true}
			byID[shortID] = cur
		} else if len(fullID) > len(cur.FullID) {
			cur.FullID = fullID
		}
		return cur
	}

	for _, d := range hostDevices {
		shortID, fullID := canonicalDeviceID(d.ID, "", "")
		entry := upsert(shortID, fullID)
		if entry == nil {
			continue
		}
		if d.Name != "" {
			entry.Name = d.Name
			entry.RawName = d.Name
		}
		if d.OS != "" {
			entry.OS = d.OS
		}
		if d.Address != "" {
			entry.Address = d.Address
		}
		if d.Paired {
			entry.Paired = true
		}
	}

	for _, d := range vDevs {
		shortID, fullID := canonicalDeviceID(d.ID, "", "")
		entry := upsert(shortID, fullID)
		if entry == nil {
			continue
		}
		if d.Name != "" {
			entry.Name = d.Name
		}
		if d.RawName != "" {
			entry.RawName = d.RawName
		} else if entry.RawName == "" && d.Name != "" {
			entry.RawName = d.Name
		}
		if d.OS != "" {
			entry.OS = d.OS
		}
		if d.Address != "" {
			entry.Address = d.Address
		}
		if g := sanitizeGroupName(d.Group); g != "" {
			entry.Group = g
		}
		if d.Paired {
			entry.Paired = true
		}
	}

	for _, t := range tabs {
		shortID, fullID := canonicalDeviceID(t.DeviceID, t.Fingerprint, t.Key)
		entry := upsert(shortID, fullID)
		if entry == nil {
			continue
		}
		entry.ViewerKey = t.Key
		if t.Name != "" {
			entry.Name = t.Name
		}
		if t.RawName != "" {
			entry.RawName = t.RawName
		} else if entry.RawName == "" && t.Name != "" {
			entry.RawName = t.Name
		}
		if t.OS != "" {
			entry.OS = t.OS
		}
		if t.Address != "" {
			entry.Address = t.Address
		}
		if g := sanitizeGroupName(t.Group); g != "" {
			entry.Group = g
		}
		entry.Connected = t.Connected
		entry.ActiveTab = t.ActiveTab
		if t.InputSupported != nil {
			entry.InputSupported = *t.InputSupported
		}
		entry.ClipboardSupported = t.ClipboardSupported
		entry.ClipboardWriteOnlySupported = t.ClipboardWriteOnlySupported
		entry.ForegroundGuardSupported = t.ForegroundGuardSupported
		entry.MCPFilesSupported = t.MCPFilesSupported
		entry.MCPFileStreamSupported = t.MCPFileStreamSupported
		entry.MCPWindowsSupported = t.MCPWindowsSupported
		entry.MultiDisplaySupported = t.MultiDisplaySupported
		if t.Connected {
			entry.Paired = true
		}
	}

	out := make([]hubResolvedDevice, 0, len(byID))
	for _, entry := range byID {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Connected != out[j].Connected {
			return out[i].Connected
		}
		if out[i].Name == out[j].Name {
			return out[i].ShortID < out[j].ShortID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *hubManager) toPublicDeviceLocked(d hubResolvedDevice) HubDevice {
	state := "online"
	if d.Connected {
		state = "connected"
	} else if d.Paired {
		state = "paired"
	}
	deleg := m.delegations[d.ShortID]
	pub := HubDevice{
		ID:        d.ShortID,
		Name:      d.Name,
		OS:        d.OS,
		Address:   d.Address,
		Group:     d.Group,
		Paired:    d.Paired,
		Connected: d.Connected,
		ActiveTab: d.ActiveTab,
		State:     state,
	}
	if deleg != nil {
		pub.Delegated = true
		pub.Paused = deleg.Paused
		pub.Caller = deleg.Caller
	}
	return pub
}

func (m *hubManager) resolveDevice(query string) (hubResolvedDevice, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return hubResolvedDevice{}, errors.New("device is required")
	}
	qLow := strings.ToLower(q)
	devices := m.collectDevices()

	// 1. Exact ID / full fingerprint / viewer key match
	for _, d := range devices {
		if strings.EqualFold(d.ShortID, q) || strings.EqualFold(d.FullID, q) || (d.ViewerKey != "" && d.ViewerKey == q) {
			return d, nil
		}
	}
	// 2. Prefix match on hex ID / fingerprint (>= 4 chars)
	if len(qLow) >= 4 {
		var prefixMatches []hubResolvedDevice
		for _, d := range devices {
			if strings.HasPrefix(strings.ToLower(d.ShortID), qLow) || strings.HasPrefix(strings.ToLower(d.FullID), qLow) {
				prefixMatches = append(prefixMatches, d)
			}
		}
		if len(prefixMatches) == 1 {
			return prefixMatches[0], nil
		}
		if len(prefixMatches) > 1 {
			return hubResolvedDevice{}, fmt.Errorf("ambiguous device id prefix %q", q)
		}
	}
	// 3. Exact display name or raw name match (case-insensitive)
	var exactName []hubResolvedDevice
	for _, d := range devices {
		if strings.EqualFold(d.Name, q) || (d.RawName != "" && strings.EqualFold(d.RawName, q)) {
			exactName = append(exactName, d)
		}
	}
	if len(exactName) == 1 {
		return exactName[0], nil
	}
	if len(exactName) > 1 {
		return hubResolvedDevice{}, fmt.Errorf("multiple devices named %q; specify device id", q)
	}
	// 4. Unique substring match on name
	var subMatches []hubResolvedDevice
	for _, d := range devices {
		if strings.Contains(strings.ToLower(d.Name), qLow) || strings.Contains(strings.ToLower(d.RawName), qLow) {
			subMatches = append(subMatches, d)
		}
	}
	if len(subMatches) == 1 {
		return subMatches[0], nil
	}
	if len(subMatches) > 1 {
		names := make([]string, 0, len(subMatches))
		for _, d := range subMatches {
			names = append(names, fmt.Sprintf("%s (%s)", d.Name, d.ShortID))
		}
		return hubResolvedDevice{}, fmt.Errorf("ambiguous device %q; matches: %s", q, strings.Join(names, ", "))
	}
	return hubResolvedDevice{}, fmt.Errorf("device not found on Hub: %s", q)
}

func (m *hubManager) resolveDelegationIDLocked(query string) string {
	q := strings.TrimSpace(query)
	if q == "" {
		return ""
	}
	qLow := strings.ToLower(q)
	if _, ok := m.delegations[qLow]; ok {
		return qLow
	}
	for id, d := range m.delegations {
		if strings.EqualFold(d.DeviceID, q) || strings.EqualFold(d.RawID, q) || d.ViewerKey == q ||
			strings.EqualFold(d.DeviceName, q) ||
			(len(qLow) >= 4 && (strings.HasPrefix(strings.ToLower(d.DeviceID), qLow) || strings.HasPrefix(strings.ToLower(d.RawID), qLow))) {
			return id
		}
	}
	return ""
}

// --- SSE & Command Dispatch Bridge ---

func (m *hubManager) addSubscriber() (uint64, chan hubSSEEvent) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	m.nextSubID++
	id := m.nextSubID
	ch := make(chan hubSSEEvent, 64)
	m.subscribers[id] = ch
	return id, ch
}

func (m *hubManager) removeSubscriber(id uint64) {
	m.subMu.Lock()
	if ch, ok := m.subscribers[id]; ok {
		delete(m.subscribers, id)
		close(ch)
	}
	m.subMu.Unlock()
}

func (m *hubManager) broadcastEvent(ev hubSSEEvent) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	for _, ch := range m.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (m *hubManager) dispatchToViewer(ctx context.Context, ev hubSSEEvent, timeout time.Duration) (hubReplyPayload, error) {
	reqID := fmt.Sprintf("hub-%d-%d", time.Now().UnixMilli(), m.reqSeq.Add(1))
	ev.ReqID = reqID
	replyCh := make(chan hubReplyPayload, 1)

	m.replyMu.Lock()
	m.pending[reqID] = replyCh
	m.replyMu.Unlock()
	defer func() {
		m.replyMu.Lock()
		delete(m.pending, reqID)
		m.replyMu.Unlock()
	}()

	// Send only to the newest active subscriber to prevent duplicate input execution during reload.
	m.subMu.Lock()
	var targetID uint64
	var targetCh chan hubSSEEvent
	for id, ch := range m.subscribers {
		if id >= targetID {
			targetID = id
			targetCh = ch
		}
	}
	var dispatched bool
	if targetCh != nil {
		select {
		case targetCh <- ev:
			dispatched = true
		default:
		}
	}
	m.subMu.Unlock()

	if targetCh == nil {
		return hubReplyPayload{}, errors.New("Host desktop viewer UI is not connected")
	}
	if !dispatched {
		return hubReplyPayload{}, errors.New("Host desktop viewer event queue is busy")
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply, ok := <-replyCh:
		if !ok {
			return hubReplyPayload{}, errors.New("Hub shutting down")
		}
		return reply, nil
	case <-timer.C:
		return hubReplyPayload{}, errors.New("Timed out waiting for Host desktop viewer response")
	case <-ctx.Done():
		return hubReplyPayload{}, ctx.Err()
	}
}

func (m *hubManager) deliverReply(reply hubReplyPayload) {
	if reply.ReqID == "" {
		if reply.FilePath != "" {
			_ = os.Remove(reply.FilePath)
		}
		return
	}
	m.replyMu.Lock()
	ch := m.pending[reply.ReqID]
	m.replyMu.Unlock()
	if ch != nil {
		select {
		case ch <- reply:
			return
		default:
		}
	}
	if reply.FilePath != "" {
		_ = os.Remove(reply.FilePath)
	}
}

// --- LAN HTTPS Server (/hub/v1/*) ---

func (m *hubManager) lanHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hub/v1/devices", m.handleLANDevices)
	mux.HandleFunc("GET /hub/v1/status", m.handleLANStatus)
	mux.HandleFunc("POST /hub/v1/connect", m.handleLANConnect)
	mux.HandleFunc("POST /hub/v1/disconnect", m.handleLANDisconnect)
	mux.HandleFunc("POST /hub/v1/command", m.handleLANCommand)
	mux.HandleFunc("POST /hub/v1/send-file", m.handleLANSendFile)
	mux.HandleFunc("POST /hub/v1/fetch-file", m.handleLANFetchFile)
	return m.requireLANAndAuth(mux)
}

func (m *hubManager) requireLANAndAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !pairing.IsLocal(remote.Addr()) {
			signaling.JSON(w, http.StatusForbidden, map[string]any{
				"ok":    false,
				"error": "Hub only accepts private LAN or local requests",
			})
			return
		}
		auth := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(auth, "Bearer ")
		m.mu.Lock()
		expected := m.config.Token
		enabled := m.config.Enabled
		m.mu.Unlock()
		if !enabled {
			signaling.JSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok":    false,
				"error": "Hub delegation is disabled",
			})
			return
		}
		if !ok || expected == "" || len(token) != len(expected) ||
			subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
			signaling.JSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"error": "Unauthorized",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sanitizeGroupName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	count := 0
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= 32 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func normalizeGroupNames(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		clean := sanitizeGroupName(item)
		if clean == "" {
			continue
		}
		low := strings.ToLower(clean)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, clean)
		if len(out) >= 64 {
			break
		}
	}
	sort.Strings(out)
	return out
}

func (m *hubManager) handleLANDevices(w http.ResponseWriter, r *http.Request) {
	resolved := m.collectDevices()
	m.mu.Lock()
	readOnly := m.config.ReadOnly
	devices := make([]HubDevice, 0, len(resolved))
	groupPool := append([]string(nil), m.viewerGroups...)
	for _, d := range resolved {
		pub := m.toPublicDeviceLocked(d)
		if pub.Group != "" {
			groupPool = append(groupPool, pub.Group)
		}
		devices = append(devices, pub)
	}
	m.mu.Unlock()
	groups := normalizeGroupNames(groupPool)
	if groups == nil {
		groups = []string{}
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"hubName":  m.hubName(),
		"readOnly": readOnly,
		"groups":   groups,
		"devices":  devices,
	})
}

func (m *hubManager) handleLANStatus(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	readOnly := m.config.ReadOnly
	autoPause := m.config.AutoPause
	sensitiveGuard := m.config.SensitiveGuard
	sessions := m.snapshotDelegationsLocked()
	m.mu.Unlock()
	signaling.JSON(w, http.StatusOK, map[string]any{
		"hubName":        m.hubName(),
		"readOnly":       readOnly,
		"autoPause":      autoPause,
		"sensitiveGuard": sensitiveGuard,
		"sessions":       sessions,
	})
}

func sanitizeCaller(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "ai-agent"
	}
	if len(s) > 64 {
		s = s[:64]
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	res := strings.TrimSpace(b.String())
	if res == "" {
		return "ai-agent"
	}
	return res
}

func (m *hubManager) handleLANConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device   string `json:"device"`
		Caller   string `json:"caller"`
		ReadOnly bool   `json:"readOnly"`
	}
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	target, err := m.resolveDevice(req.Device)
	if err != nil {
		status := http.StatusNotFound
		if strings.Contains(err.Error(), "ambiguous") || strings.Contains(err.Error(), "multiple") {
			status = http.StatusConflict
		}
		signaling.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	caller := sanitizeCaller(req.Caller)
	reply, err := m.dispatchToViewer(r.Context(), hubSSEEvent{
		Type: "connect",
		Device: &hubCommandDevice{
			ID:        target.ShortID,
			RawID:     target.FullID,
			ViewerKey: target.ViewerKey,
			Name:      target.Name,
			Address:   target.Address,
		},
		Caller:   caller,
		ReadOnly: req.ReadOnly,
	}, hubConnectTimeout)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Timed out") {
			status = http.StatusGatewayTimeout
		}
		signaling.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !reply.OK {
		msg := reply.Error
		if msg == "" {
			msg = "Failed to connect target device"
		}
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": msg})
		return
	}

	var connectData struct {
		ViewerKey    string `json:"viewerKey"`
		DeviceName   string `json:"deviceName"`
		OS           string `json:"os"`
		Address      string `json:"address"`
		ActiveTab    bool   `json:"activeTab"`
		Capabilities struct {
			Clipboard          bool `json:"clipboard"`
			ClipboardWriteOnly bool `json:"clipboardWriteOnly"`
			Input              bool `json:"input"`
			ForegroundGuard    bool `json:"foregroundGuard"`
			MCPFiles           bool `json:"mcpFiles"`
			MCPFileStream      bool `json:"mcpFileStream"`
			MCPWindows         bool `json:"mcpWindows"`
			MultiDisplay       bool `json:"multiDisplay"`
		} `json:"capabilities"`
	}
	connectData.Capabilities.Input = target.InputSupported
	connectData.Capabilities.Clipboard = target.ClipboardSupported
	connectData.Capabilities.ClipboardWriteOnly = target.ClipboardWriteOnlySupported
	connectData.Capabilities.ForegroundGuard = target.ForegroundGuardSupported
	connectData.Capabilities.MCPFiles = target.MCPFilesSupported
	connectData.Capabilities.MCPFileStream = target.MCPFileStreamSupported
	connectData.Capabilities.MCPWindows = target.MCPWindowsSupported
	connectData.Capabilities.MultiDisplay = target.MultiDisplaySupported
	if len(reply.Data) > 0 {
		_ = json.Unmarshal(reply.Data, &connectData)
	}
	if connectData.ViewerKey != "" {
		target.ViewerKey = connectData.ViewerKey
	}
	if connectData.DeviceName != "" {
		target.Name = connectData.DeviceName
	}
	if connectData.OS != "" {
		target.OS = connectData.OS
	}
	if connectData.Address != "" {
		target.Address = connectData.Address
	}
	target.Connected = true
	target.ActiveTab = connectData.ActiveTab
	target.ClipboardWriteOnlySupported = target.ClipboardWriteOnlySupported || connectData.Capabilities.ClipboardWriteOnly
	target.ForegroundGuardSupported = target.ForegroundGuardSupported || connectData.Capabilities.ForegroundGuard
	target.MCPFilesSupported = target.MCPFilesSupported || connectData.Capabilities.MCPFiles
	target.MCPFileStreamSupported = target.MCPFileStreamSupported || connectData.Capabilities.MCPFileStream
	target.MCPWindowsSupported = target.MCPWindowsSupported || connectData.Capabilities.MCPWindows
	target.MultiDisplaySupported = target.MultiDisplaySupported || connectData.Capabilities.MultiDisplay

	m.mu.Lock()
	delete(m.terminated, target.ShortID)
	paused := m.config.AutoPause
	pausedReason := ""
	if paused {
		pausedReason = "新委派已默认暂停"
	}
	deleg := &hubDelegation{
		DeviceID:                 target.ShortID,
		RawID:                    target.FullID,
		ViewerKey:                target.ViewerKey,
		DeviceName:               target.Name,
		Caller:                   caller,
		ReadOnly:                 req.ReadOnly,
		Paused:                   paused,
		PausedReason:             pausedReason,
		ForegroundGuardSupported: target.ForegroundGuardSupported,
		LastAction:               "connected",
		UpdatedAt:                time.Now().UTC(),
	}
	m.delegations[target.ShortID] = deleg
	pubDev := m.toPublicDeviceLocked(target)
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})

	m.recordAudit(HubAuditEntry{
		Caller:     caller,
		DeviceID:   target.ShortID,
		DeviceName: target.Name,
		Action:     "connect_device",
		Summary:    fmt.Sprintf("connected (readOnly=%v, paused=%v)", req.ReadOnly, paused),
		Outcome:    "ok",
	})

	inputCap := connectData.Capabilities.Input && !readOnly && !req.ReadOnly
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"device":       pubDev,
		"paused":       paused,
		"pausedReason": pausedReason,
		"capabilities": map[string]bool{
			"clipboard":          connectData.Capabilities.Clipboard,
			"clipboardWriteOnly": target.ClipboardWriteOnlySupported,
			"input":              inputCap,
			"foregroundGuard":    target.ForegroundGuardSupported,
			"mcpFiles":           target.MCPFilesSupported,
			"mcpFileStream":      target.MCPFileStreamSupported,
			"mcpWindows":         target.MCPWindowsSupported,
			"multiDisplay":       target.MultiDisplaySupported,
		},
	})
}

func (m *hubManager) handleLANDisconnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device string `json:"device"`
		Caller string `json:"caller"`
	}
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	m.mu.Lock()
	shortID := m.resolveDelegationIDLocked(req.Device)
	var cmdDev hubCommandDevice
	if shortID != "" {
		if d := m.delegations[shortID]; d != nil {
			cmdDev = hubCommandDevice{ID: d.DeviceID, RawID: d.RawID, ViewerKey: d.ViewerKey, Name: d.DeviceName}
		}
		delete(m.delegations, shortID)
		delete(m.terminated, shortID)
	}
	m.mu.Unlock()

	if shortID == "" {
		if target, err := m.resolveDevice(req.Device); err == nil {
			shortID = target.ShortID
			cmdDev = hubCommandDevice{ID: target.ShortID, RawID: target.FullID, ViewerKey: target.ViewerKey, Name: target.Name, Address: target.Address}
			m.mu.Lock()
			delete(m.delegations, shortID)
			delete(m.terminated, shortID)
			m.mu.Unlock()
		}
	}

	m.mu.Lock()
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	if cmdDev.ID != "" {
		m.recordAudit(HubAuditEntry{
			Caller:     sanitizeCaller(req.Caller),
			DeviceID:   cmdDev.ID,
			DeviceName: cmdDev.Name,
			Action:     "disconnect_device",
			Summary:    "disconnected",
			Outcome:    "ok",
		})
		// Best-effort notify Viewer to release remote keys and restore bgPaused without closing user's tab.
		_, _ = m.dispatchToViewer(r.Context(), hubSSEEvent{
			Type:   "disconnect",
			Device: &cmdDev,
			Caller: sanitizeCaller(req.Caller),
		}, hubDisconnectTimeout)
	}
	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})
	signaling.JSON(w, http.StatusOK, map[string]any{"ok": true})
}

func isValidHubAction(action string) bool {
	switch action {
	case "capture_screen", "wait_for_change", "mouse_action", "keyboard_action",
		"clipboard_read", "clipboard_write",
		"list_displays", "switch_display",
		"list_windows", "focus_window",
		"list_files":
		return true
	default:
		return false
	}
}

func isMutatingHubAction(action string) bool {
	switch action {
	case "mouse_action", "keyboard_action", "clipboard_write", "switch_display", "focus_window":
		return true
	default:
		return false
	}
}

// sanitizeHubAction produces a human-readable summary that NEVER includes raw typed text or clipboard contents.
func sanitizeHubAction(action string, params json.RawMessage, replyData json.RawMessage) string {
	switch action {
	case "capture_screen":
		var out struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		}
		if json.Unmarshal(replyData, &out) == nil && out.Width > 0 && out.Height > 0 {
			return fmt.Sprintf("capture_screen (%dx%d)", out.Width, out.Height)
		}
		return "capture_screen"
	case "wait_for_change":
		var out struct {
			Changed   bool `json:"changed"`
			ElapsedMs int  `json:"elapsedMs"`
		}
		if json.Unmarshal(replyData, &out) == nil {
			return fmt.Sprintf("wait_for_change (changed=%v, %dms)", out.Changed, out.ElapsedMs)
		}
		return "wait_for_change"
	case "mouse_action":
		var p struct {
			Op     string  `json:"op"`
			X      float64 `json:"x"`
			Y      float64 `json:"y"`
			DeltaX float64 `json:"deltaX"`
			DeltaY float64 `json:"deltaY"`
		}
		_ = json.Unmarshal(params, &p)
		op := sanitizeSafeToken(p.Op, "mouse")
		if op == "scroll" {
			return fmt.Sprintf("scroll (%.0f, %.0f)", p.DeltaX, p.DeltaY)
		}
		return fmt.Sprintf("%s (%.0f, %.0f)", op, p.X, p.Y)
	case "keyboard_action":
		var p struct {
			Op   string   `json:"op"`
			Text string   `json:"text"`
			Key  string   `json:"key"`
			Keys []string `json:"keys"`
		}
		_ = json.Unmarshal(params, &p)
		switch p.Op {
		case "type_text":
			return fmt.Sprintf("type_text (%d chars)", utf8.RuneCountInString(p.Text))
		case "press_key":
			return "press_key " + sanitizeSafeToken(p.Key, "key")
		case "hotkey":
			safeKeys := make([]string, 0, min(len(p.Keys), 6))
			for _, k := range p.Keys {
				if len(safeKeys) >= 6 {
					break
				}
				safeKeys = append(safeKeys, sanitizeSafeToken(k, "key"))
			}
			if len(safeKeys) == 0 {
				return "hotkey"
			}
			return "hotkey " + strings.Join(safeKeys, "+")
		default:
			return "keyboard_action"
		}
	case "clipboard_read":
		return "clipboard_read"
	case "clipboard_write":
		var p struct {
			Text  string `json:"text"`
			Paste *bool  `json:"paste"`
		}
		_ = json.Unmarshal(params, &p)
		if p.Paste != nil && !*p.Paste {
			return fmt.Sprintf("clipboard_write (%d bytes, writeOnly)", len(p.Text))
		}
		return fmt.Sprintf("clipboard_write (%d bytes)", len(p.Text))
	case "list_displays":
		return "list_displays"
	case "switch_display":
		var p struct {
			Display string `json:"display"`
		}
		_ = json.Unmarshal(params, &p)
		return "switch_display " + sanitizeSafeToken(p.Display, "display")
	case "list_windows":
		return "list_windows"
	case "focus_window":
		var out struct {
			Window *struct {
				App string `json:"app"`
			} `json:"window"`
		}
		if json.Unmarshal(replyData, &out) == nil && out.Window != nil && out.Window.App != "" {
			return "focus_window " + sanitizeSafeToken(out.Window.App, "window")
		}
		return "focus_window"
	case "list_files":
		return "list_files"
	default:
		return "action"
	}
}

func sanitizeSafeToken(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	if len(raw) > 24 {
		raw = raw[:24]
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '+' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

func (m *hubManager) handleLANCommand(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device string          `json:"device"`
		Caller string          `json:"caller"`
		Action string          `json:"action"`
		Params json.RawMessage `json:"params"`
	}
	if err := readHubJSON(w, r, maxHubCommandBody, &req); err != nil {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !isValidHubAction(req.Action) {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": "Unsupported command action",
		})
		return
	}
	target, err := m.resolveDevice(req.Device)
	if err != nil {
		// Also check if the query matches a recently terminated device ID/name directly.
		m.mu.Lock()
		_, termHit := m.terminated[strings.ToLower(strings.TrimSpace(req.Device))]
		m.mu.Unlock()
		if termHit {
			signaling.JSON(w, http.StatusConflict, map[string]any{
				"ok":         false,
				"terminated": true,
				"error":      "Host operator terminated AI delegation",
			})
			return
		}
		signaling.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	mutating := isMutatingHubAction(req.Action)
	m.mu.Lock()
	if _, terminated := m.terminated[target.ShortID]; terminated {
		m.mu.Unlock()
		signaling.JSON(w, http.StatusConflict, map[string]any{
			"ok":         false,
			"terminated": true,
			"error":      "Host operator terminated AI delegation",
		})
		return
	}
	deleg := m.delegations[target.ShortID]
	hubReadOnly := m.config.ReadOnly
	autoPause := m.config.AutoPause
	sensitiveGuard := m.config.SensitiveGuard
	if mutating && (hubReadOnly || (deleg != nil && deleg.ReadOnly)) {
		m.mu.Unlock()
		signaling.JSON(w, http.StatusForbidden, map[string]any{
			"ok":       false,
			"readOnly": true,
			"error":    "Hub is in read-only mode",
		})
		return
	}
	if deleg == nil {
		if !target.Connected {
			m.mu.Unlock()
			signaling.JSON(w, http.StatusConflict, map[string]any{
				"ok":    false,
				"error": "Device is not connected; call /hub/v1/connect first",
			})
			return
		}
		// Auto-register delegation for an already-open tab while strictly respecting AutoPause.
		pausedReason := ""
		if autoPause {
			pausedReason = "新委派已默认暂停"
		}
		deleg = &hubDelegation{
			DeviceID:                 target.ShortID,
			RawID:                    target.FullID,
			ViewerKey:                target.ViewerKey,
			DeviceName:               target.Name,
			Caller:                   sanitizeCaller(req.Caller),
			Paused:                   autoPause,
			PausedReason:             pausedReason,
			ForegroundGuardSupported: target.ForegroundGuardSupported,
			LastAction:               "attached",
			UpdatedAt:                time.Now().UTC(),
		}
		m.delegations[target.ShortID] = deleg
	}
	if mutating && deleg.Paused {
		pausedErr := strings.TrimSpace(deleg.PausedReason)
		if pausedErr == "" {
			pausedErr = "Host operator paused AI control"
		}
		m.mu.Unlock()
		signaling.JSON(w, http.StatusConflict, map[string]any{
			"ok":     false,
			"paused": true,
			"error":  pausedErr,
		})
		return
	}
	caller := deleg.Caller
	if strings.TrimSpace(req.Caller) != "" {
		caller = sanitizeCaller(req.Caller)
	}
	fgSupported := target.ForegroundGuardSupported || deleg.ForegroundGuardSupported
	m.mu.Unlock()

	if mutating && sensitiveGuard && fgSupported {
		if pausedResp := m.checkSensitiveForeground(r.Context(), target, caller); pausedResp != nil {
			signaling.JSON(w, http.StatusConflict, pausedResp)
			return
		}
	}

	params := req.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	if req.Action == "list_windows" || req.Action == "focus_window" {
		m.mu.Lock()
		extra := append([]string(nil), m.config.SensitiveExtraApps...)
		allow := append([]string(nil), m.config.SensitiveAllowApps...)
		m.mu.Unlock()
		if len(extra) > 0 || len(allow) > 0 {
			var obj map[string]any
			if json.Unmarshal(params, &obj) != nil || obj == nil {
				obj = map[string]any{}
			}
			if len(extra) > 0 {
				obj["extraKeywords"] = extra
			}
			if len(allow) > 0 {
				obj["allowKeywords"] = allow
			}
			if merged, err := json.Marshal(obj); err == nil {
				params = merged
			}
		}
	}
	cmdTimeout := hubCommandTimeout
	if req.Action == "wait_for_change" {
		cmdTimeout = hubWaitChangeTimeout
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(cmdTimeout + 5*time.Second))
	}
	reply, err := m.dispatchToViewer(r.Context(), hubSSEEvent{
		Type: "command",
		Device: &hubCommandDevice{
			ID:        target.ShortID,
			RawID:     target.FullID,
			ViewerKey: target.ViewerKey,
			Name:      target.Name,
			Address:   target.Address,
		},
		Caller: caller,
		Action: req.Action,
		Params: params,
	}, cmdTimeout)
	if err != nil {
		m.recordAudit(HubAuditEntry{
			Caller:     caller,
			DeviceID:   target.ShortID,
			DeviceName: target.Name,
			Action:     req.Action,
			Outcome:    "error",
			Detail:     err.Error(),
		})
		status := http.StatusServiceUnavailable
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Timed out") {
			status = http.StatusGatewayTimeout
		}
		signaling.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !reply.OK {
		msg := reply.Error
		if msg == "" {
			msg = "Viewer failed to execute command"
		}
		m.recordAudit(HubAuditEntry{
			Caller:     caller,
			DeviceID:   target.ShortID,
			DeviceName: target.Name,
			Action:     req.Action,
			Outcome:    "error",
			Detail:     msg,
		})
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": msg})
		return
	}

	summary := sanitizeHubAction(req.Action, params, reply.Data)
	m.recordAudit(HubAuditEntry{
		Caller:     caller,
		DeviceID:   target.ShortID,
		DeviceName: target.Name,
		Action:     req.Action,
		Summary:    summary,
		Outcome:    "ok",
	})
	m.mu.Lock()
	if cur := m.delegations[target.ShortID]; cur != nil {
		cur.LastAction = summary
		cur.UpdatedAt = time.Now().UTC()
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})

	var data any = map[string]any{}
	if len(reply.Data) > 0 && json.Valid(reply.Data) {
		data = reply.Data
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"data": data,
	})
}

// checkSensitiveForeground queries the connected target's foreground app guard
// before mutating AI input. It fails open if the target does not support
// foregroundGuard or times out, and auto-pauses the delegation if an
// unapproved sensitive application is in the foreground.
func (m *hubManager) checkSensitiveForeground(ctx context.Context, target hubResolvedDevice, caller string) map[string]any {
	m.mu.Lock()
	extra := append([]string(nil), m.config.SensitiveExtraApps...)
	allow := append([]string(nil), m.config.SensitiveAllowApps...)
	m.mu.Unlock()
	var fgParams json.RawMessage
	if len(extra) > 0 || len(allow) > 0 {
		fgParams, _ = json.Marshal(map[string]any{
			"extraKeywords": extra,
			"allowKeywords": allow,
		})
	}
	reply, err := m.dispatchToViewer(ctx, hubSSEEvent{
		Type: "foreground-check",
		Device: &hubCommandDevice{
			ID:        target.ShortID,
			RawID:     target.FullID,
			ViewerKey: target.ViewerKey,
			Name:      target.Name,
			Address:   target.Address,
		},
		Params: fgParams,
	}, hubForegroundCheckTimeout)
	if err != nil || !reply.OK || len(reply.Data) == 0 {
		return nil
	}
	var fg struct {
		Supported *bool  `json:"supported,omitempty"`
		Sensitive bool   `json:"sensitive"`
		App       string `json:"app"`
		Category  string `json:"category"`
	}
	if json.Unmarshal(reply.Data, &fg) != nil {
		return nil
	}
	if fg.Supported != nil && !*fg.Supported {
		return nil
	}
	if !fg.Sensitive {
		return nil
	}

	app := strings.TrimSpace(fg.App)
	if app == "" {
		app = "敏感应用"
	}
	if len(app) > 64 {
		app = app[:64]
	}
	appKey := strings.ToLower(app)
	reason := fmt.Sprintf("检测到敏感应用（%s），已自动暂停 AI 保护账号安全，请机主接管确认", app)

	m.mu.Lock()
	cur := m.delegations[target.ShortID]
	if cur != nil && cur.ApprovedApps[appKey] {
		m.mu.Unlock()
		return nil
	}
	var cmdDev hubCommandDevice
	if cur != nil {
		cur.Paused = true
		cur.PausedApp = app
		cur.PausedReason = reason
		cur.UpdatedAt = time.Now().UTC()
		cmdDev = hubCommandDevice{
			ID:        cur.DeviceID,
			RawID:     cur.RawID,
			ViewerKey: cur.ViewerKey,
			Name:      cur.DeviceName,
		}
	} else {
		cmdDev = hubCommandDevice{
			ID:        target.ShortID,
			RawID:     target.FullID,
			ViewerKey: target.ViewerKey,
			Name:      target.Name,
		}
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	m.broadcastEvent(hubSSEEvent{
		Type:   "release",
		Device: &cmdDev,
		Reason: reason,
	})
	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})
	m.recordAudit(HubAuditEntry{
		Caller:     caller,
		DeviceID:   target.ShortID,
		DeviceName: target.Name,
		Action:     "sensitive_guard",
		Summary:    "auto-paused on " + app,
		Outcome:    "paused",
		Detail:     strings.TrimSpace(fg.Category),
	})
	return map[string]any{
		"ok":           false,
		"paused":       true,
		"sensitiveApp": app,
		"category":     strings.TrimSpace(fg.Category),
		"error":        reason,
	}
}

func sanitizeHubFilenameForLog(name string) string {
	base := strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	if base == "" || base == "." || base == "/" {
		return "file"
	}
	if len(base) > 64 {
		base = base[:64]
	}
	return base
}

func (m *hubManager) resolveDelegationForFileOp(deviceQuery, callerRaw string, mutating bool) (hubResolvedDevice, string, int, map[string]any) {
	target, err := m.resolveDevice(deviceQuery)
	if err != nil {
		m.mu.Lock()
		_, termHit := m.terminated[strings.ToLower(strings.TrimSpace(deviceQuery))]
		m.mu.Unlock()
		if termHit {
			return hubResolvedDevice{}, "", http.StatusConflict, map[string]any{
				"ok":         false,
				"terminated": true,
				"error":      "Host operator terminated AI delegation",
			}
		}
		return hubResolvedDevice{}, "", http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, terminated := m.terminated[target.ShortID]; terminated {
		return hubResolvedDevice{}, "", http.StatusConflict, map[string]any{
			"ok":         false,
			"terminated": true,
			"error":      "Host operator terminated AI delegation",
		}
	}
	deleg := m.delegations[target.ShortID]
	if mutating && (m.config.ReadOnly || (deleg != nil && deleg.ReadOnly)) {
		return hubResolvedDevice{}, "", http.StatusForbidden, map[string]any{
			"ok":       false,
			"readOnly": true,
			"error":    "Hub is in read-only mode",
		}
	}
	if deleg == nil {
		if !target.Connected {
			return hubResolvedDevice{}, "", http.StatusConflict, map[string]any{
				"ok":    false,
				"error": "Device is not connected; call /hub/v1/connect first",
			}
		}
		pausedReason := ""
		if m.config.AutoPause {
			pausedReason = "新委派已默认暂停"
		}
		deleg = &hubDelegation{
			DeviceID:                 target.ShortID,
			RawID:                    target.FullID,
			ViewerKey:                target.ViewerKey,
			DeviceName:               target.Name,
			Caller:                   sanitizeCaller(callerRaw),
			Paused:                   m.config.AutoPause,
			PausedReason:             pausedReason,
			ForegroundGuardSupported: target.ForegroundGuardSupported,
			LastAction:               "attached",
			UpdatedAt:                time.Now().UTC(),
		}
		m.delegations[target.ShortID] = deleg
	}
	if mutating && deleg.Paused {
		pausedErr := strings.TrimSpace(deleg.PausedReason)
		if pausedErr == "" {
			pausedErr = "Host operator paused AI control"
		}
		return hubResolvedDevice{}, "", http.StatusConflict, map[string]any{
			"ok":     false,
			"paused": true,
			"error":  pausedErr,
		}
	}
	caller := deleg.Caller
	if strings.TrimSpace(callerRaw) != "" {
		caller = sanitizeCaller(callerRaw)
	}
	return target, caller, 0, nil
}

func (m *hubManager) handleLANSendFile(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid Content-Type"})
		return
	}

	var (
		deviceQuery string
		callerRaw   string
		filename    string
		tmpPath     string
		size        int64
		sha256Hex   string
	)
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	switch mediaType {
	case "application/octet-stream":
		deviceQuery = strings.TrimSpace(r.Header.Get("X-Linzhuo-Device"))
		callerRaw = strings.TrimSpace(r.Header.Get("X-Linzhuo-Caller"))
		rawName := strings.TrimSpace(r.Header.Get("X-Linzhuo-Filename"))
		parsedName, nameErr := transfer.ParseName(rawName)
		if nameErr != nil {
			signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": nameErr.Error()})
			return
		}
		filename = parsedName
		target, caller, errStatus, errBody := m.resolveDelegationForFileOp(deviceQuery, callerRaw, true)
		if errStatus != 0 {
			signaling.JSON(w, errStatus, errBody)
			return
		}
		tmpFile, createErr := os.CreateTemp("", "linzhuo-hub-send-*.part")
		if createErr != nil {
			signaling.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Failed to stage file"})
			return
		}
		tmpPath = tmpFile.Name()
		_ = tmpFile.Chmod(0o600)
		hasher := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(r.Body, maxHubSendFileBytes+1))
		closeErr := tmpFile.Close()
		if copyErr != nil || closeErr != nil {
			signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Failed to read uploaded file"})
			return
		}
		if written > maxHubSendFileBytes {
			signaling.JSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": fmt.Sprintf("File exceeds maximum %d MiB limit", maxHubSendFileBytes>>20)})
			return
		}
		size = written
		sha256Hex = hex.EncodeToString(hasher.Sum(nil))
		m.dispatchStagedSendFile(w, r, target, caller, filename, tmpPath, size, sha256Hex)
		return

	case "application/json":
		var req struct {
			Device        string `json:"device"`
			Caller        string `json:"caller"`
			Filename      string `json:"filename"`
			ContentBase64 string `json:"contentBase64"`
		}
		if err := readHubJSON(w, r, maxHubSendJSONBody, &req); err != nil {
			signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		parsedName, nameErr := transfer.ParseName(url.PathEscape(strings.TrimSpace(req.Filename)))
		if nameErr != nil {
			signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": nameErr.Error()})
			return
		}
		filename = parsedName
		target, caller, errStatus, errBody := m.resolveDelegationForFileOp(req.Device, req.Caller, true)
		if errStatus != 0 {
			signaling.JSON(w, errStatus, errBody)
			return
		}
		rawBytes, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ContentBase64))
		if decErr != nil {
			signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid base64 contentBase64"})
			return
		}
		if len(rawBytes) > maxHubSendFileBytes {
			signaling.JSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": fmt.Sprintf("File exceeds maximum %d MiB limit", maxHubSendFileBytes>>20)})
			return
		}
		tmpFile, createErr := os.CreateTemp("", "linzhuo-hub-send-*.part")
		if createErr != nil {
			signaling.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Failed to stage file"})
			return
		}
		tmpPath = tmpFile.Name()
		_ = tmpFile.Chmod(0o600)
		if _, wErr := tmpFile.Write(rawBytes); wErr != nil {
			_ = tmpFile.Close()
			signaling.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Failed to stage file"})
			return
		}
		if cErr := tmpFile.Close(); cErr != nil {
			signaling.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Failed to stage file"})
			return
		}
		sum := sha256.Sum256(rawBytes)
		size = int64(len(rawBytes))
		sha256Hex = hex.EncodeToString(sum[:])
		m.dispatchStagedSendFile(w, r, target, caller, filename, tmpPath, size, sha256Hex)
		return

	default:
		signaling.JSON(w, http.StatusUnsupportedMediaType, map[string]any{"ok": false, "error": "Expected application/octet-stream or application/json"})
	}
}

func (m *hubManager) dispatchStagedSendFile(w http.ResponseWriter, r *http.Request, target hubResolvedDevice, caller, filename, tmpPath string, size int64, sha256Hex string) {
	transferID := "sf-" + rand.Text()
	m.stageMu.Lock()
	if m.stagedFiles == nil {
		m.stagedFiles = make(map[string]*hubStagedFile)
	}
	m.stagedFiles[transferID] = &hubStagedFile{
		path:     tmpPath,
		filename: filename,
		size:     size,
		sha256:   sha256Hex,
	}
	m.stageMu.Unlock()
	defer func() {
		m.stageMu.Lock()
		delete(m.stagedFiles, transferID)
		m.stageMu.Unlock()
	}()

	paramsRaw, _ := json.Marshal(map[string]any{
		"transferId": transferID,
		"filename":   filename,
		"size":       size,
		"sha256":     sha256Hex,
	})
	reply, err := m.dispatchToViewer(r.Context(), hubSSEEvent{
		Type: "send-file",
		Device: &hubCommandDevice{
			ID:        target.ShortID,
			RawID:     target.FullID,
			ViewerKey: target.ViewerKey,
			Name:      target.Name,
			Address:   target.Address,
		},
		Caller: caller,
		Action: "send_file",
		Params: paramsRaw,
	}, hubFileTransferTimeout)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Timed out") {
			status = http.StatusGatewayTimeout
		}
		signaling.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "Failed to send file to remote device"
		}
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": msg})
		return
	}

	var viewerRes struct {
		SavedName string `json:"savedName"`
		Filename  string `json:"filename"`
		Size      int64  `json:"size"`
		RemoteDir string `json:"remoteDir"`
	}
	if len(reply.Data) > 0 {
		_ = json.Unmarshal(reply.Data, &viewerRes)
	}
	savedName := strings.TrimSpace(viewerRes.SavedName)
	if savedName == "" {
		savedName = strings.TrimSpace(viewerRes.Filename)
	}
	if savedName == "" {
		savedName = filename
	}
	remoteDir := strings.TrimSpace(viewerRes.RemoteDir)
	if remoteDir == "" {
		remoteDir = "Downloads/Linzhuo"
	}
	finalSize := size
	if viewerRes.Size > 0 {
		finalSize = viewerRes.Size
	}

	summary := fmt.Sprintf("send_file %s (%d bytes)", sanitizeHubFilenameForLog(savedName), finalSize)
	m.recordAudit(HubAuditEntry{
		Caller:     caller,
		DeviceID:   target.ShortID,
		DeviceName: target.Name,
		Action:     "send_file",
		Summary:    summary,
		Outcome:    "ok",
	})
	m.mu.Lock()
	if cur := m.delegations[target.ShortID]; cur != nil {
		cur.LastAction = summary
		cur.UpdatedAt = time.Now().UTC()
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"data": map[string]any{
			"filename":  savedName,
			"size":      finalSize,
			"sha256":    sha256Hex,
			"remoteDir": remoteDir,
		},
	})
}

func (m *hubManager) handleLANFetchFile(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))

	var req struct {
		Device string `json:"device"`
		Caller string `json:"caller"`
		Path   string `json:"path"`
	}
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	remotePath := strings.TrimSpace(req.Path)
	if remotePath == "" {
		signaling.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "path is required"})
		return
	}

	target, caller, errStatus, errBody := m.resolveDelegationForFileOp(req.Device, req.Caller, false)
	if errStatus != 0 {
		signaling.JSON(w, errStatus, errBody)
		return
	}

	paramsRaw, _ := json.Marshal(map[string]any{"path": remotePath})
	reply, err := m.dispatchToViewer(r.Context(), hubSSEEvent{
		Type: "fetch-file",
		Device: &hubCommandDevice{
			ID:        target.ShortID,
			RawID:     target.FullID,
			ViewerKey: target.ViewerKey,
			Name:      target.Name,
			Address:   target.Address,
		},
		Caller: caller,
		Action: "fetch_file",
		Params: paramsRaw,
	}, hubFileTransferTimeout)
	if reply.FilePath != "" {
		defer os.Remove(reply.FilePath)
	}
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Timed out") {
			status = http.StatusGatewayTimeout
		}
		signaling.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "Failed to fetch file from remote device"
		}
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": msg})
		return
	}

	// Fast path: Viewer returned loopback-only stream credentials so Hub can
	// stream directly from Host's GET /mcp/file without buffering in WebView JS.
	if reply.FilePath == "" && len(reply.Data) > 0 {
		var streamHint struct {
			Stream    bool   `json:"stream"`
			Invite    string `json:"invite"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(reply.Data, &streamHint) == nil && streamHint.Stream && streamHint.Invite != "" && streamHint.SessionID != "" {
			m.serveStreamedHostFetchFile(w, r, target, caller, remotePath, streamHint.Invite, streamHint.SessionID)
			return
		}
	}

	var (
		filename  string
		mimeType  string
		sha256Hex string
		size      int64
		rawBytes  []byte
	)
	if reply.FilePath != "" {
		filename = reply.Filename
		mimeType = reply.MimeType
		sha256Hex = reply.SHA256
		size = reply.FileSize
	} else {
		var payload struct {
			Filename      string `json:"filename"`
			MimeType      string `json:"mimeType"`
			SHA256        string `json:"sha256"`
			Size          int64  `json:"size"`
			ContentBase64 string `json:"contentBase64"`
		}
		if err := json.Unmarshal(reply.Data, &payload); err != nil {
			signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "Viewer returned invalid fetch_file payload"})
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.ContentBase64))
		if err != nil {
			signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "Viewer returned invalid base64 file content"})
			return
		}
		if len(decoded) > maxHubFetchFileBytes {
			signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "Fetched file exceeded size limit"})
			return
		}
		rawBytes = decoded
		filename = payload.Filename
		mimeType = payload.MimeType
		sha256Hex = payload.SHA256
		size = int64(len(decoded))
		if sha256Hex == "" {
			sum := sha256.Sum256(decoded)
			sha256Hex = hex.EncodeToString(sum[:])
		}
	}
	if filename == "" {
		filename = "fetched-file"
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	summary := fmt.Sprintf("fetch_file %s (%d bytes)", sanitizeHubFilenameForLog(filename), size)
	m.recordAudit(HubAuditEntry{
		Caller:     caller,
		DeviceID:   target.ShortID,
		DeviceName: target.Name,
		Action:     "fetch_file",
		Summary:    summary,
		Outcome:    "ok",
	})
	m.mu.Lock()
	if cur := m.delegations[target.ShortID]; cur != nil {
		cur.LastAction = summary
		cur.UpdatedAt = time.Now().UTC()
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})

	if strings.Contains(r.Header.Get("Accept"), "application/octet-stream") {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Linzhuo-Filename", url.PathEscape(filename))
		w.Header().Set("X-Linzhuo-Mime-Type", mimeType)
		w.Header().Set("X-Linzhuo-Sha256", sha256Hex)
		w.Header().Set("X-Linzhuo-Size", strconv.FormatInt(size, 10))
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		if reply.FilePath != "" {
			if f, err := os.Open(reply.FilePath); err == nil {
				_, _ = io.CopyN(w, f, size)
				_ = f.Close()
			}
		} else {
			_, _ = w.Write(rawBytes)
		}
		return
	}

	if reply.FilePath != "" {
		data, err := os.ReadFile(reply.FilePath)
		if err != nil {
			signaling.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Failed to read staged fetch reply"})
			return
		}
		rawBytes = data
		size = int64(len(data))
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"data": map[string]any{
			"filename":      filename,
			"size":          size,
			"sha256":        sha256Hex,
			"mimeType":      mimeType,
			"contentBase64": base64.StdEncoding.EncodeToString(rawBytes),
		},
	})
}

func (m *hubManager) serveStreamedHostFetchFile(
	w http.ResponseWriter,
	r *http.Request,
	target hubResolvedDevice,
	caller, remotePath, rawInvite, sessionID string,
) {
	invite, err := pairing.Parse(rawInvite)
	if err != nil || strings.TrimSpace(sessionID) == "" || len(sessionID) > 128 {
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "Invalid host stream credentials"})
		return
	}
	hostReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://"+invite.Authority()+host.MCPFileDownloadPath, nil)
	if err != nil {
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "Invalid remote host file URL"})
		return
	}
	hostReq.Header.Set("Authorization", "Bearer "+invite.Token)
	hostReq.Header.Set(transfer.SessionHeader, sessionID)
	hostReq.Header.Set(host.MCPFilePathHeader, url.PathEscape(remotePath))

	hostResp, err := peerClient(invite, 0).Do(hostReq)
	if err != nil {
		msg := "Failed to stream file from remote host"
		if errors.Is(err, pairing.ErrFingerprint) {
			msg = pairing.ErrFingerprint.Error()
		}
		m.recordAudit(HubAuditEntry{
			Caller:     caller,
			DeviceID:   target.ShortID,
			DeviceName: target.Name,
			Action:     "fetch_file",
			Outcome:    "error",
			Detail:     msg,
		})
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": msg})
		return
	}
	defer hostResp.Body.Close()

	if hostResp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(hostResp.Body, 16<<10))
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rawErr, &errBody)
		msg := strings.TrimSpace(errBody.Error)
		if msg == "" {
			msg = fmt.Sprintf("Remote host rejected file fetch (HTTP %d)", hostResp.StatusCode)
		}
		m.recordAudit(HubAuditEntry{
			Caller:     caller,
			DeviceID:   target.ShortID,
			DeviceName: target.Name,
			Action:     "fetch_file",
			Outcome:    "error",
			Detail:     msg,
		})
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": msg})
		return
	}

	rawName := strings.TrimSpace(hostResp.Header.Get("X-Linzhuo-Filename"))
	filename, err := url.PathUnescape(rawName)
	if err != nil || strings.TrimSpace(filename) == "" {
		filename = "fetched-file"
	}
	mimeType := strings.TrimSpace(hostResp.Header.Get("X-Linzhuo-Mime-Type"))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	if hostResp.ContentLength > maxHubFetchFileBytes {
		signaling.JSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "Fetched file exceeded size limit"})
		return
	}

	if strings.Contains(r.Header.Get("Accept"), "application/octet-stream") {
		summary := fmt.Sprintf("fetch_file %s (stream)", sanitizeHubFilenameForLog(filename))
		if hostResp.ContentLength >= 0 {
			summary = fmt.Sprintf("fetch_file %s (%d bytes)", sanitizeHubFilenameForLog(filename), hostResp.ContentLength)
		}
		m.recordAudit(HubAuditEntry{
			Caller:     caller,
			DeviceID:   target.ShortID,
			DeviceName: target.Name,
			Action:     "fetch_file",
			Summary:    summary,
			Outcome:    "ok",
		})
		m.mu.Lock()
		if cur := m.delegations[target.ShortID]; cur != nil {
			cur.LastAction = summary
			cur.UpdatedAt = time.Now().UTC()
		}
		sessions := m.snapshotDelegationsLocked()
		readOnly := m.config.ReadOnly
		enabled := m.config.Enabled
		m.mu.Unlock()
		m.broadcastEvent(hubSSEEvent{
			Type:     "delegations",
			Sessions: sessions,
			ReadOnly: readOnly,
			Enabled:  &enabled,
		})

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Linzhuo-Filename", url.PathEscape(filename))
		w.Header().Set("X-Linzhuo-Mime-Type", mimeType)
		if hostResp.ContentLength >= 0 {
			w.Header().Set("X-Linzhuo-Size", strconv.FormatInt(hostResp.ContentLength, 10))
			w.Header().Set("Content-Length", strconv.FormatInt(hostResp.ContentLength, 10))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, io.LimitReader(hostResp.Body, maxHubFetchFileBytes))
		return
	}

	// Legacy JSON fallback: cap at 32 MiB to keep base64 JSON bounded.
	data, err := io.ReadAll(io.LimitReader(hostResp.Body, host.MaxMCPFetchFileBytes+1))
	if err != nil {
		signaling.JSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "Failed to read remote file stream"})
		return
	}
	if int64(len(data)) > host.MaxMCPFetchFileBytes {
		signaling.JSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "JSON fetch_file response limited to 32 MiB; request Accept: application/octet-stream"})
		return
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	summary := fmt.Sprintf("fetch_file %s (%d bytes)", sanitizeHubFilenameForLog(filename), len(data))
	m.recordAudit(HubAuditEntry{
		Caller:     caller,
		DeviceID:   target.ShortID,
		DeviceName: target.Name,
		Action:     "fetch_file",
		Summary:    summary,
		Outcome:    "ok",
	})
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"data": map[string]any{
			"filename":      filename,
			"size":          int64(len(data)),
			"sha256":        shaHex,
			"mimeType":      mimeType,
			"contentBase64": base64.StdEncoding.EncodeToString(data),
		},
	})
}

// --- Local Loopback Handlers (/api/hub/*, wrapped by d.authorized) ---

func (m *hubManager) handleLocalGetConfig(w http.ResponseWriter, r *http.Request) {
	signaling.JSON(w, http.StatusOK, m.configSnapshot())
}

func (m *hubManager) handleLocalPostConfig(w http.ResponseWriter, r *http.Request) {
	var req hubConfigUpdateRequest
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := m.updateConfig(req)
	if err != nil {
		signaling.JSON(w, http.StatusConflict, snap)
		return
	}
	signaling.JSON(w, http.StatusOK, snap)
}

func (m *hubManager) localMCPSnapshot(ctx context.Context) LocalMCPSnapshot {
	var health mcp.LocalMCPHealth
	if m.localMCP != nil {
		health = m.localMCP.Health(ctx)
		if !health.OK {
			// Best-effort sync in case credentials were just written by another process.
			m.syncLocalMCP()
			health = m.localMCP.Health(ctx)
		}
	} else {
		health = mcp.LocalMCPHealth{OK: false, URL: mcp.DefaultLocalMCPURL}
	}
	mcpURL := strings.TrimSpace(health.URL)
	if mcpURL == "" {
		mcpURL = mcp.DefaultLocalMCPURL
	}
	snap := LocalMCPSnapshot{
		Ready:         health.OK,
		URL:           mcpURL,
		HubName:       health.HubName,
		HubID:         health.HubID,
		Clients:       mcp.DetectAIClients(mcpURL, defaultMCPCommand()),
		PendingPrompt: m.readPendingSetupPrompt(),
	}
	if snap.PendingPrompt != nil {
		snap.PendingPrompt.MCPURL = mcpURL
		snap.PendingPrompt.Clients = snap.Clients
	}
	return snap
}

func (m *hubManager) dismissSetupPrompt() {
	if m.customConfigDir {
		_ = os.Remove(filepath.Join(m.configDir, "hub-setup-prompt.json"))
	} else {
		host.DismissHubSetupPrompt(m.configDir)
	}
	m.mu.Lock()
	m.lastPromptID = ""
	m.mu.Unlock()
}

func (m *hubManager) handleLocalMCPStatus(w http.ResponseWriter, r *http.Request) {
	signaling.JSON(w, http.StatusOK, m.localMCPSnapshot(r.Context()))
}

func (m *hubManager) handleLocalClientsApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs           []string `json:"ids"`
		DismissPrompt bool     `json:"dismissPrompt"`
	}
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.IDs) == 0 {
		signaling.Error(w, http.StatusBadRequest, "请至少勾选一个 AI 客户端")
		return
	}
	m.syncLocalMCP()
	mcpURL := mcp.DefaultLocalMCPURL
	if m.localMCP != nil {
		mcpURL = m.localMCP.URL()
	}
	results := mcp.ConfigureAIClients(req.IDs, mcpURL, defaultMCPCommand())
	if req.DismissPrompt {
		m.dismissSetupPrompt()
	}
	snap := m.localMCPSnapshot(r.Context())
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"results":  results,
		"localMcp": snap,
	})
}

func (m *hubManager) handleLocalClientRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	res := mcp.RemoveAIClient(req.ID)
	snap := m.localMCPSnapshot(r.Context())
	if !res.OK {
		signaling.JSON(w, http.StatusConflict, map[string]any{
			"ok":       false,
			"error":    res.Error,
			"result":   res,
			"localMcp": snap,
		})
		return
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"result":   res,
		"localMcp": snap,
	})
}

func (m *hubManager) handleLocalDismissSetupPrompt(w http.ResponseWriter, r *http.Request) {
	m.dismissSetupPrompt()
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"localMcp": m.localMCPSnapshot(r.Context()),
	})
}

func (m *hubManager) handleLocalSyncPeer(w http.ResponseWriter, r *http.Request) {
	var req hubSyncPeerRequest
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, status, err := m.syncPeer(r.Context(), req)
	if err != nil {
		snap.Error = err.Error()
		signaling.JSON(w, status, snap)
		return
	}
	signaling.JSON(w, status, snap)
}

func (m *hubManager) handleLocalEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		signaling.Error(w, http.StatusInternalServerError, "SSE 不受支持")
		return
	}
	// Clear server WriteTimeout so this SSE stream stays open indefinitely.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	subID, ch := m.addSubscriber()
	defer m.removeSubscriber(subID)

	m.mu.Lock()
	m.viewerOnline = true
	initSessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	writeEvent := func(ev hubSSEEvent) bool {
		payload, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !writeEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: initSessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	}) {
		return
	}
	if pending := m.readPendingSetupPrompt(); pending != nil {
		if !writeEvent(hubSSEEvent{
			Type:        "setup-prompt",
			SetupPrompt: pending,
		}) {
			return
		}
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-m.parentCtx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if !writeEvent(ev) {
				return
			}
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (m *hubManager) handleLocalState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sessions []hubViewerSession `json:"sessions"`
		Devices  []hubViewerDevice  `json:"devices"`
		Groups   []string           `json:"groups"`
	}
	if err := readHubJSON(w, r, 512<<10, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	liveIDs := make(map[string]hubViewerSession, len(req.Sessions))
	for _, s := range req.Sessions {
		shortID, _ := canonicalDeviceID(s.DeviceID, s.Fingerprint, s.Key)
		if shortID != "" {
			liveIDs[shortID] = s
		}
	}

	m.mu.Lock()
	m.viewerOnline = true
	m.viewerTabs = req.Sessions
	m.viewerDevices = req.Devices
	m.viewerGroups = normalizeGroupNames(req.Groups)
	changed := false
	for id, d := range m.delegations {
		sess, alive := liveIDs[id]
		if !alive {
			delete(m.delegations, id)
			changed = true
			continue
		}
		if sess.Key != "" && d.ViewerKey != sess.Key {
			d.ViewerKey = sess.Key
		}
		if sess.Name != "" && d.DeviceName != sess.Name {
			d.DeviceName = sess.Name
			changed = true
		}
		d.ForegroundGuardSupported = sess.ForegroundGuardSupported
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	if changed {
		m.broadcastEvent(hubSSEEvent{
			Type:     "delegations",
			Sessions: sessions,
			ReadOnly: readOnly,
			Enabled:  &enabled,
		})
	}
	signaling.JSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *hubManager) handleLocalReply(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(90 * time.Second))
	var reply hubReplyPayload
	if err := readHubJSON(w, r, maxHubReplyBody, &reply); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	m.deliverReply(reply)
	signaling.JSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *hubManager) handleLocalStagedFile(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		signaling.Error(w, http.StatusBadRequest, "缺少暂存文件标识")
		return
	}
	m.stageMu.Lock()
	staged := m.stagedFiles[id]
	m.stageMu.Unlock()
	if staged == nil || staged.path == "" {
		signaling.Error(w, http.StatusNotFound, "暂存文件已过期或不存在")
		return
	}
	f, err := os.Open(staged.path)
	if err != nil {
		signaling.Error(w, http.StatusNotFound, "无法读取暂存文件")
		return
	}
	defer f.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(staged.size, 10))
	w.Header().Set("X-Linzhuo-Filename", url.PathEscape(staged.filename))
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, f, staged.size)
}

func (m *hubManager) handleLocalReplyFile(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))

	reqID := strings.TrimSpace(r.Header.Get("X-Hub-Req-Id"))
	if reqID == "" {
		signaling.Error(w, http.StatusBadRequest, "缺少请求 ID")
		return
	}
	rawName := strings.TrimSpace(r.Header.Get("X-Hub-Filename"))
	filename, err := url.PathUnescape(rawName)
	if err != nil || strings.TrimSpace(filename) == "" {
		filename = "fetched-file"
	}
	mimeType := strings.TrimSpace(r.Header.Get("X-Hub-Mime-Type"))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	declaredSHA := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Hub-Sha256")))

	tmpFile, err := os.CreateTemp("", "linzhuo-hub-fetch-*.part")
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法暂存远端文件")
		return
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Chmod(0o600)
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(r.Body, maxHubFetchFileBytes+1))
	closeErr := tmpFile.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		signaling.Error(w, http.StatusBadRequest, "读取远端文件内容失败")
		return
	}
	if written > maxHubFetchFileBytes {
		_ = os.Remove(tmpPath)
		signaling.Error(w, http.StatusRequestEntityTooLarge, "远端文件超过大小上限")
		return
	}
	computedSHA := hex.EncodeToString(hasher.Sum(nil))
	if declaredSHA != "" && declaredSHA != computedSHA {
		_ = os.Remove(tmpPath)
		signaling.Error(w, http.StatusBadRequest, "远端文件 SHA-256 校验不一致")
		return
	}
	m.deliverReply(hubReplyPayload{
		ReqID:    reqID,
		OK:       true,
		FilePath: tmpPath,
		Filename: filename,
		MimeType: mimeType,
		SHA256:   computedSHA,
		FileSize: written,
	})
	signaling.JSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *hubManager) handleLocalIntervene(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"deviceId"`
		Action   string `json:"action"`
		Reason   string `json:"reason"`
	}
	if err := readHubJSON(w, r, maxHubSmallBody, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" && req.Action != "terminate" {
		signaling.Error(w, http.StatusBadRequest, "无效的干预操作")
		return
	}

	m.mu.Lock()
	id := m.resolveDelegationIDLocked(req.DeviceID)
	if id == "" {
		// Try canonicalizing directly in case full fingerprint was passed.
		shortID, _ := canonicalDeviceID(req.DeviceID, "", "")
		if _, ok := m.delegations[shortID]; ok {
			id = shortID
		}
	}
	deleg := m.delegations[id]
	if deleg == nil {
		m.mu.Unlock()
		signaling.Error(w, http.StatusNotFound, "未找到该设备的活跃 AI 委派任务")
		return
	}
	cmdDev := hubCommandDevice{
		ID:        deleg.DeviceID,
		RawID:     deleg.RawID,
		ViewerKey: deleg.ViewerKey,
		Name:      deleg.DeviceName,
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > 120 {
		reason = reason[:120]
	}
	sendRelease := false
	switch req.Action {
	case "pause":
		if reason == "" {
			reason = "机主已暂停 AI 控制"
		}
		deleg.Paused = true
		deleg.PausedApp = ""
		deleg.PausedReason = reason
		deleg.UpdatedAt = time.Now().UTC()
		sendRelease = true
	case "resume":
		if deleg.PausedApp != "" {
			if deleg.ApprovedApps == nil {
				deleg.ApprovedApps = make(map[string]bool)
			}
			deleg.ApprovedApps[strings.ToLower(deleg.PausedApp)] = true
			deleg.PausedApp = ""
		}
		deleg.Paused = false
		deleg.PausedReason = ""
		deleg.UpdatedAt = time.Now().UTC()
	case "terminate":
		if reason == "" {
			reason = "机主已终止 AI 委派"
		}
		delete(m.delegations, id)
		m.terminated[id] = hubTerminated{Reason: reason, At: time.Now().UTC()}
		sendRelease = true
	}
	sessions := m.snapshotDelegationsLocked()
	readOnly := m.config.ReadOnly
	enabled := m.config.Enabled
	m.mu.Unlock()

	m.recordAudit(HubAuditEntry{
		Caller:     "human",
		DeviceID:   cmdDev.ID,
		DeviceName: cmdDev.Name,
		Action:     "intervene_" + req.Action,
		Summary:    reason,
		Outcome:    "ok",
	})
	if sendRelease {
		m.broadcastEvent(hubSSEEvent{
			Type:   "release",
			Device: &cmdDev,
			Reason: reason,
		})
	}
	m.broadcastEvent(hubSSEEvent{
		Type:     "delegations",
		Sessions: sessions,
		ReadOnly: readOnly,
		Enabled:  &enabled,
	})
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"sessions": sessions,
	})
}

func readHubJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, value any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("请求须使用 JSON 格式")
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	if err := decoder.Decode(value); err != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		return errors.New("请求内容无效")
	}
	return nil
}
