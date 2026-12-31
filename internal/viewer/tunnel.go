package viewer

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/tunnel"
)

// TunnelPeerInfo summarizes one eligible device selectable in Port Forwarding settings.
// Contains zero secrets or pairing tokens.
type TunnelPeerInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	OS         string `json:"os,omitempty"`
	Address    string `json:"address,omitempty"`
	Online     bool   `json:"online"`
	Paired     bool   `json:"paired"`
	TrustedLAN bool   `json:"trustedLan,omitempty"`
}

// TunnelsResponse is returned by GET/POST/DELETE /api/tunnels endpoints.
type TunnelsResponse struct {
	Rule  *tunnel.RuleStatus  `json:"rule,omitempty"`
	Rules []tunnel.RuleStatus `json:"rules"`
	Peers []TunnelPeerInfo    `json:"peers"`
}

type tunnelEndpointsOptions struct {
	configDir     string
	resolveInvite func(deviceID string) (pairing.Invite, bool)
	listPeers     func() []host.HubSyncPeerInfo
	dialFn        func(ctx context.Context, inv pairing.Invite, remotePort uint16) (net.Conn, error)
	clientCert    func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

type tunnelEndpoints struct {
	desktopHost *host.Desktop
	configDir   string
	opts        tunnelEndpointsOptions
	manager     *tunnel.Manager
}

func newTunnelEndpoints(ctx context.Context, desktopHost *host.Desktop) *tunnelEndpoints {
	return newTunnelEndpointsWithOptions(ctx, desktopHost, tunnelEndpointsOptions{})
}

func newTunnelEndpointsWithOptions(ctx context.Context, desktopHost *host.Desktop, opts tunnelEndpointsOptions) *tunnelEndpoints {
	dir := opts.configDir
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dir = filepath.Join(base, "Linzhuo")
		}
	}
	clientCert := opts.clientCert
	if clientCert == nil {
		clientCert = host.ClientCertificate
	}
	t := &tunnelEndpoints{
		desktopHost: desktopHost,
		configDir:   dir,
		opts:        opts,
	}
	t.manager = tunnel.NewManager(ctx, tunnel.ManagerOptions{
		ConfigDir:            dir,
		ResolveInvite:        t.resolvePeerInvite,
		GetClientCertificate: clientCert,
		DialFn:               opts.dialFn,
		Logger:               log.Default(),
	})
	return t
}

func (t *tunnelEndpoints) StartEnabled() {
	if t == nil || t.manager == nil {
		return
	}
	t.manager.StartEnabled()
}

func (t *tunnelEndpoints) Close() {
	if t == nil || t.manager == nil {
		return
	}
	t.manager.Close()
}

func (t *tunnelEndpoints) activeCount() int {
	if t == nil || t.manager == nil {
		return 0
	}
	total := 0
	for _, r := range t.manager.List() {
		if r.ActiveConns > 0 {
			total += int(r.ActiveConns)
		} else if r.Listening {
			total++
		}
	}
	return total
}

func (t *tunnelEndpoints) stopAllForLockdown() int {
	if t == nil || t.manager == nil {
		return 0
	}
	return t.manager.StopAllForLockdown()
}

func (t *tunnelEndpoints) loadOwnerInvitesFromDisk() map[[32]byte]pairing.Invite {
	if t.configDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(t.configDir, ownerInvitesFileName))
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

func (t *tunnelEndpoints) resolvePeerInvite(deviceID string) (pairing.Invite, bool) {
	if t.opts.resolveInvite != nil {
		return t.opts.resolveInvite(deviceID)
	}
	id := strings.ToLower(strings.TrimSpace(deviceID))
	if len(id) < 8 {
		return pairing.Invite{}, false
	}
	if t.desktopHost != nil {
		if inv, ok := t.desktopHost.ToolInviteForPeer(id, ""); ok {
			return inv, true
		}
	}
	invites := t.loadOwnerInvitesFromDisk()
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

func (t *tunnelEndpoints) listPairedPeers() []TunnelPeerInfo {
	var rawPeers []host.HubSyncPeerInfo
	if t.opts.listPeers != nil {
		rawPeers = t.opts.listPeers()
	} else if t.desktopHost != nil {
		rawPeers = t.desktopHost.ToolEligiblePeers()
	} else {
		for fp, inv := range t.loadOwnerInvitesFromDisk() {
			fpHex := hex.EncodeToString(fp[:])
			rawPeers = append(rawPeers, host.HubSyncPeerInfo{
				ID:             fpHex[:12],
				FullID:         fpHex,
				Name:           inv.Authority(),
				Address:        inv.Authority(),
				HasOwnerInvite: true,
			})
		}
	}

	out := make([]TunnelPeerInfo, 0, len(rawPeers))
	seen := make(map[string]bool, len(rawPeers))
	for _, p := range rawPeers {
		if !p.HasOwnerInvite && !p.TrustedLAN {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(p.ID))
		if len(id) < 8 || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = p.Address
		}
		if name == "" {
			name = id
		}
		out = append(out, TunnelPeerInfo{
			ID:         id,
			Name:       name,
			OS:         p.OS,
			Address:    p.Address,
			Online:     p.Online,
			Paired:     p.HasOwnerInvite,
			TrustedLAN: p.TrustedLAN,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (t *tunnelEndpoints) snapshot(rule *tunnel.RuleStatus) TunnelsResponse {
	rules := t.manager.List()
	if rules == nil {
		rules = []tunnel.RuleStatus{}
	}
	peers := t.listPairedPeers()
	if peers == nil {
		peers = []TunnelPeerInfo{}
	}
	return TunnelsResponse{
		Rule:  rule,
		Rules: rules,
		Peers: peers,
	}
}

func (t *tunnelEndpoints) handleList(w http.ResponseWriter, _ *http.Request) {
	signaling.JSON(w, http.StatusOK, t.snapshot(nil))
}

func (t *tunnelEndpoints) handleCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req tunnel.CreateRequest
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "端口转发规则参数无效")
		return
	}
	if strings.TrimSpace(req.DeviceName) == "" {
		targetID := strings.ToLower(strings.TrimSpace(req.DeviceID))
		for _, p := range t.listPairedPeers() {
			if p.ID == targetID {
				req.DeviceName = p.Name
				break
			}
		}
	}
	created, err := t.manager.Create(req)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "占用") || strings.Contains(err.Error(), "无法监听") {
			status = http.StatusConflict
		}
		signaling.Error(w, status, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, t.snapshot(&created))
}

func (t *tunnelEndpoints) handleToggle(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req struct {
		ID      string `json:"id"`
		Enabled *bool  `json:"enabled"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" || req.Enabled == nil {
		signaling.Error(w, http.StatusBadRequest, "端口转发开关参数无效")
		return
	}
	updated, err := t.manager.Toggle(req.ID, *req.Enabled)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, t.snapshot(&updated))
}

func (t *tunnelEndpoints) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		signaling.Error(w, http.StatusBadRequest, "缺少要删除的规则编号")
		return
	}
	if err := t.manager.Delete(id); err != nil {
		signaling.Error(w, http.StatusNotFound, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, t.snapshot(nil))
}
