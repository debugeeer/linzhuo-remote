package viewer

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"lanremote/internal/host"
	"lanremote/internal/kvm"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

const kvmConfigFileName = "kvm-config.json"

// KVMPeerStatus describes one eligible peer selectable in Borderless KVM settings.
// Contains zero secrets, tokens, or pairing links.
type KVMPeerStatus struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	OS         string `json:"os,omitempty"`
	Address    string `json:"address,omitempty"`
	Online     bool   `json:"online"`
	Paired     bool   `json:"paired"`
	TrustedLAN bool   `json:"trustedLan,omitempty"`
	LinkState  string `json:"linkState"`
	LastError  string `json:"lastError,omitempty"`
}

// KVMStatusResponse is returned by GET /api/kvm/status, POST /api/kvm/config,
// POST /api/kvm/pause, and POST /api/kvm/return over loopback only.
type KVMStatusResponse struct {
	Supported          bool              `json:"supported"`
	Platform           string            `json:"platform"`
	LocalName          string            `json:"localName"`
	Enabled            bool              `json:"enabled"`
	Paused             bool              `json:"paused"`
	Mode               string            `json:"mode"`
	ActiveDeviceID     string            `json:"activeDeviceId,omitempty"`
	ActiveName         string            `json:"activeName,omitempty"`
	ActiveEdge         string            `json:"activeEdge,omitempty"`
	Edges              map[string]string `json:"edges"`
	EdgeDelayMs        int               `json:"edgeDelayMs"`
	SyncClipboard      bool              `json:"syncClipboard"`
	CornerDeadZone     bool              `json:"cornerDeadZone"`
	BlockWhileDragging bool              `json:"blockWhileDragging"`
	RequireModifier    string            `json:"requireModifier"`
	Peers              []KVMPeerStatus   `json:"peers"`
	Error              string            `json:"error,omitempty"`
}

type kvmConfigUpdateRequest struct {
	Enabled            *bool             `json:"enabled,omitempty"`
	Edges              map[string]string `json:"edges,omitempty"`
	EdgeDelayMs        *int              `json:"edgeDelayMs,omitempty"`
	SyncClipboard      *bool             `json:"syncClipboard,omitempty"`
	CornerDeadZone     *bool             `json:"cornerDeadZone,omitempty"`
	BlockWhileDragging *bool             `json:"blockWhileDragging,omitempty"`
	RequireModifier    *string           `json:"requireModifier,omitempty"`
}

type kvmManagerOptions struct {
	configDir     string
	supported     *bool
	startHookFn   func(kvm.HookCallbacks) (kvm.InputHook, error)
	dialPeerFn    func(ctx context.Context, deviceID string, inv pairing.Invite, opts kvm.StreamOptions) (*kvm.StreamClient, error)
	boundsFn      func() kvm.ScreenBounds
	clipboard     kvm.ClipboardProvider
	resolveInvite func(deviceID string) (pairing.Invite, bool)
	listPeers     func() []host.HubSyncPeerInfo
	clientCert    func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

type kvmManager struct {
	desktopHost *host.Desktop
	configDir   string
	opts        kvmManagerOptions
	ctrl        *kvm.Controller

	mu     sync.Mutex
	config kvm.Config
}

func newKVMManager(ctx context.Context, desktopHost *host.Desktop) *kvmManager {
	return newKVMManagerWithOptions(ctx, desktopHost, kvmManagerOptions{})
}

func newKVMManagerWithOptions(ctx context.Context, desktopHost *host.Desktop, opts kvmManagerOptions) *kvmManager {
	dir := opts.configDir
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dir = filepath.Join(base, "Linzhuo")
		}
	}
	m := &kvmManager{
		desktopHost: desktopHost,
		configDir:   dir,
		opts:        opts,
		config:      kvm.DefaultConfig(),
	}
	m.loadConfigFromDisk()

	clip := opts.clipboard
	if clip == nil {
		clip = newLocalKVMClipboard()
	}
	clientCert := opts.clientCert
	if clientCert == nil {
		clientCert = host.ClientCertificate
	}
	caller := m.localDeviceName()
	m.ctrl = kvm.NewController(ctx, kvm.ControllerOptions{
		CallerName:           caller,
		ResolveInvite:        m.resolvePeerInvite,
		GetClientCertificate: clientCert,
		Clipboard:            clip,
		StartHookFn:          opts.startHookFn,
		DialPeerFn:           opts.dialPeerFn,
		BoundsFn:             opts.boundsFn,
		Supported:            opts.supported,
		Logger:               log.Default(),
	})
	return m
}

func (m *kvmManager) configPath() string {
	if m.configDir == "" {
		return ""
	}
	return filepath.Join(m.configDir, kvmConfigFileName)
}

func (m *kvmManager) loadConfigFromDisk() {
	path := m.configPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var loaded kvm.Config
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return
	}
	m.mu.Lock()
	m.config = kvm.NormalizeConfig(loaded)
	m.mu.Unlock()
}

func (m *kvmManager) saveConfigLocked() error {
	path := m.configPath()
	if path == "" {
		return errors.New("无法确定配置目录")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	clean := kvm.NormalizeConfig(m.config)
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".kvm-config-*")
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

// StartIfEnabled applies persisted KVM config at startup. When disabled (default),
// zero global hooks or peer connections are started.
func (m *kvmManager) StartIfEnabled() {
	m.mu.Lock()
	cfg := m.config.Clone()
	m.mu.Unlock()
	if !cfg.Enabled || !m.ctrl.Supported() {
		return
	}
	if err := m.ctrl.ApplyConfig(cfg); err != nil {
		m.mu.Lock()
		m.config.Enabled = false
		m.mu.Unlock()
		log.Printf("[kvm] 自动启动无界漫游失败: %v", err)
	}
}

// Close deterministically uninstalls OS hooks and closes all peer streams.
func (m *kvmManager) Close() {
	if m == nil || m.ctrl == nil {
		return
	}
	m.ctrl.Close()
}

func (m *kvmManager) activeCount() int {
	if m == nil || m.ctrl == nil {
		return 0
	}
	st := m.ctrl.Status()
	if st.ActiveDeviceID != "" {
		return 1
	}
	return 0
}

func (m *kvmManager) emergencyStop() int {
	if m == nil || m.ctrl == nil {
		return 0
	}
	st := m.ctrl.Status()
	stopped := 0
	if st.ActiveDeviceID != "" {
		stopped = 1
	}
	m.ctrl.ForceReturn("emergency_lockdown")

	m.mu.Lock()
	wasEnabled := m.config.Enabled
	next := m.config.Clone()
	next.Enabled = false
	if wasEnabled {
		_ = m.ctrl.ApplyConfig(next)
		m.config = next
		_ = m.saveConfigLocked()
	}
	m.mu.Unlock()
	if wasEnabled && stopped == 0 {
		stopped = 1
	}
	return stopped
}

func (m *kvmManager) localDeviceName() string {
	if m.desktopHost != nil {
		if name := strings.TrimSpace(m.desktopHost.DeviceName()); name != "" {
			return name
		}
	}
	if name, err := os.Hostname(); err == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return "本机"
}

func (m *kvmManager) loadOwnerInvitesFromDisk() map[[32]byte]pairing.Invite {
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

func (m *kvmManager) resolvePeerInvite(deviceID string) (pairing.Invite, bool) {
	if m.opts.resolveInvite != nil {
		return m.opts.resolveInvite(deviceID)
	}
	id := kvm.SanitizeDeviceID(deviceID)
	if len(id) < 8 {
		return pairing.Invite{}, false
	}
	if m.desktopHost != nil {
		if inv, ok := m.desktopHost.ToolInviteForPeer(id, ""); ok {
			return inv, true
		}
	}
	invites := m.loadOwnerInvitesFromDisk()
	var matched pairing.Invite
	count := 0
	for fp, inv := range invites {
		fpHex := hex.EncodeToString(fp[:])
		if fpHex == id {
			return inv, true
		}
		if strings.HasPrefix(fpHex, id) {
			matched = inv
			count++
		}
	}
	if count == 1 {
		return matched, true
	}
	return pairing.Invite{}, false
}

func (m *kvmManager) listPairedPeers() []host.HubSyncPeerInfo {
	if m.opts.listPeers != nil {
		return m.opts.listPeers()
	}
	if m.desktopHost != nil {
		return m.desktopHost.ToolEligiblePeers()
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

func (m *kvmManager) statusSnapshot() KVMStatusResponse {
	m.mu.Lock()
	cfg := m.config.Clone()
	m.mu.Unlock()

	ctrlStatus := m.ctrl.Status()
	paired := m.listPairedPeers()

	peerByID := make(map[string]KVMPeerStatus, len(paired)+len(cfg.Edges))
	for _, p := range paired {
		if !p.HasOwnerInvite && !p.TrustedLAN {
			continue
		}
		id := kvm.SanitizeDeviceID(p.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = p.Address
		}
		if name == "" {
			name = id
		}
		state := string(kvm.PeerStateIdle)
		lastErr := ""
		if live, ok := ctrlStatus.PeerStates[id]; ok {
			state = string(live.State)
			lastErr = live.LastError
		} else if !p.Online {
			state = string(kvm.PeerStateOffline)
		}
		peerByID[id] = KVMPeerStatus{
			ID:         id,
			Name:       name,
			OS:         p.OS,
			Address:    p.Address,
			Online:     p.Online,
			Paired:     p.HasOwnerInvite,
			TrustedLAN: p.TrustedLAN,
			LinkState:  state,
			LastError:  lastErr,
		}
	}

	// Ensure any persisted edge device that is currently offline/unlisted still appears cleanly.
	for _, devID := range cfg.Edges {
		if devID == "" {
			continue
		}
		if _, exists := peerByID[devID]; exists {
			continue
		}
		state := string(kvm.PeerStateOffline)
		lastErr := ""
		if live, ok := ctrlStatus.PeerStates[devID]; ok {
			state = string(live.State)
			lastErr = live.LastError
		}
		peerByID[devID] = KVMPeerStatus{
			ID:        devID,
			Name:      devID,
			Online:    false,
			LinkState: state,
			LastError: lastErr,
		}
	}

	peers := make([]KVMPeerStatus, 0, len(peerByID))
	for _, p := range peerByID {
		peers = append(peers, p)
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Online != peers[j].Online {
			return peers[i].Online
		}
		if peers[i].Name != peers[j].Name {
			return peers[i].Name < peers[j].Name
		}
		return peers[i].ID < peers[j].ID
	})

	edgesOut := make(map[string]string, len(cfg.Edges))
	for _, e := range kvm.AllEdges {
		if devID := cfg.Edges[e]; devID != "" {
			edgesOut[string(e)] = devID
		}
	}

	activeName := ""
	if ctrlStatus.ActiveDeviceID != "" {
		if p, ok := peerByID[ctrlStatus.ActiveDeviceID]; ok {
			activeName = p.Name
		} else {
			activeName = ctrlStatus.ActiveDeviceID
		}
	}

	return KVMStatusResponse{
		Supported:          ctrlStatus.Supported,
		Platform:           runtime.GOOS,
		LocalName:          m.localDeviceName(),
		Enabled:            cfg.Enabled && ctrlStatus.Supported,
		Paused:             ctrlStatus.Paused,
		Mode:               string(ctrlStatus.Mode),
		ActiveDeviceID:     ctrlStatus.ActiveDeviceID,
		ActiveName:         activeName,
		ActiveEdge:         string(ctrlStatus.ActiveEdge),
		Edges:              edgesOut,
		EdgeDelayMs:        cfg.EdgeDelayMs,
		SyncClipboard:      cfg.SyncClipboard,
		CornerDeadZone:     cfg.CornerDeadZone,
		BlockWhileDragging: cfg.BlockWhileDragging,
		RequireModifier:    cfg.RequireModifier,
		Peers:              peers,
		Error:              ctrlStatus.Error,
	}
}

func (m *kvmManager) handleLocalStatus(w http.ResponseWriter, _ *http.Request) {
	signaling.JSON(w, http.StatusOK, m.statusSnapshot())
}

func (m *kvmManager) handleLocalConfig(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req kvmConfigUpdateRequest
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "无界漫游配置参数无效")
		return
	}

	m.mu.Lock()
	next := m.config.Clone()
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.EdgeDelayMs != nil {
		next.EdgeDelayMs = *req.EdgeDelayMs
	}
	if req.SyncClipboard != nil {
		next.SyncClipboard = *req.SyncClipboard
	}
	if req.CornerDeadZone != nil {
		next.CornerDeadZone = *req.CornerDeadZone
	}
	if req.BlockWhileDragging != nil {
		next.BlockWhileDragging = *req.BlockWhileDragging
	}
	if req.RequireModifier != nil {
		next.RequireModifier = *req.RequireModifier
	}
	if req.Edges != nil {
		nextEdges := make(map[kvm.Edge]string, len(req.Edges))
		for rawEdge, rawID := range req.Edges {
			edge := kvm.Edge(strings.ToLower(strings.TrimSpace(rawEdge)))
			if !edge.Valid() {
				continue
			}
			cleanID := kvm.SanitizeDeviceID(rawID)
			if cleanID != "" {
				nextEdges[edge] = cleanID
			}
		}
		next.Edges = nextEdges
	}
	next = kvm.NormalizeConfig(next)

	if next.Enabled && !m.ctrl.Supported() {
		m.mu.Unlock()
		signaling.Error(w, http.StatusConflict, "当前系统暂不支持作为无界漫游主控端，本机仍可作为被控目标接收来自 Windows / macOS 主控的跨屏漫游")
		return
	}

	if err := m.ctrl.ApplyConfig(next); err != nil {
		m.mu.Unlock()
		snap := m.statusSnapshot()
		msg := strings.TrimSpace(err.Error())
		if msg == "" {
			msg = "应用无界漫游设置失败"
		} else if !strings.HasPrefix(msg, "需要") && !strings.HasPrefix(msg, "无法") && !strings.HasPrefix(msg, "当前") && !strings.HasPrefix(msg, "请") {
			msg = "应用无界漫游设置失败：" + msg
		}
		snap.Error = msg
		signaling.JSON(w, http.StatusConflict, snap)
		return
	}
	m.config = next
	saveErr := m.saveConfigLocked()
	m.mu.Unlock()

	snap := m.statusSnapshot()
	if saveErr != nil {
		snap.Error = "保存无界漫游配置失败：" + saveErr.Error()
	}
	signaling.JSON(w, http.StatusOK, snap)
}

func (m *kvmManager) handleLocalReturn(w http.ResponseWriter, r *http.Request) {
	var payload *struct{}
	if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	m.ctrl.ForceReturn("ui_return")
	signaling.JSON(w, http.StatusOK, m.statusSnapshot())
}

func (m *kvmManager) handleLocalPause(w http.ResponseWriter, r *http.Request) {
	var req *struct {
		Paused *bool `json:"paused,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	if req.Paused != nil {
		m.ctrl.SetPaused(*req.Paused)
	} else {
		m.ctrl.TogglePaused()
	}
	signaling.JSON(w, http.StatusOK, m.statusSnapshot())
}
