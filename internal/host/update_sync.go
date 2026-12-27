package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/update"
)

// UpdateStatus mirrors the local desktop updater state for UI and LAN sync.
type UpdateStatus struct {
	// Only a successful query to the pinned update endpoint attests these
	// runtime fields. Older peers omit them and require manual verification.
	DesktopVersion   string `json:"desktopVersion,omitempty"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	ServiceVersion   string `json:"serviceVersion,omitempty"`
	ServiceInstalled bool   `json:"serviceInstalled,omitempty"`
	ServiceMode      bool   `json:"serviceMode,omitempty"`
	HostState        string `json:"hostState,omitempty"`
	InstanceID       string `json:"instanceId,omitempty"`
	State            string `json:"state"`
	Channel          string `json:"channel,omitempty"`
	CurrentVersion   string `json:"currentVersion"`
	Version          string `json:"version,omitempty"`
	Notes            string `json:"notes,omitempty"`
	Message          string `json:"message,omitempty"`
	ReceivedBytes    int64  `json:"receivedBytes"`
	TotalBytes       int64  `json:"totalBytes"`
	CanReveal        bool   `json:"canReveal,omitempty"`
	AutoInstall      bool   `json:"autoInstall,omitempty"`
}

// UpdateController bridges the platform desktop updater into the host LAN server.
type UpdateController interface {
	UpdateStatus() UpdateStatus
	TriggerRemoteUpdate(install bool) (UpdateStatus, error)
}

type updateChannelSetter interface {
	SetUpdateChannel(channel string) (UpdateStatus, error)
}

type localUpdateTrigger interface {
	TriggerLocalUpdate(baseURL string, install bool) (UpdateStatus, error)
}

// PeerUpdateResult reports the update state of one discovered LAN device.
type PeerUpdateResult struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Address   string        `json:"address"`
	Status    *UpdateStatus `json:"status,omitempty"`
	Error     string        `json:"error,omitempty"`
	ErrorCode string        `json:"errorCode,omitempty"`
}

// A per-process generation distinguishes a restart from a stalled or
// temporarily unreachable updater. The peer identity remains its TLS pin.
var updateInstanceID = rand.Text()

func (h *host) updateSnapshot(st UpdateStatus) UpdateStatus {
	st.InstanceID = updateInstanceID
	st.ServiceMode = h.options.serviceMode
	if st.ServiceMode {
		st.ServiceInstalled = true
		st.ServiceVersion = st.CurrentVersion
	} else {
		st.DesktopVersion = st.CurrentVersion
	}
	h.mu.Lock()
	st.HostState = "waiting"
	if active := h.active; active != nil {
		st.HostState = "connecting"
		if ch := active.controlDC.Load(); ch != nil && ch.ReadyState() == webrtc.DataChannelStateOpen && active.ctx.Err() == nil {
			st.HostState = "connected"
		}
	}
	h.mu.Unlock()
	return st
}

type peerUpdateError struct {
	code    string
	message string
}

func (e *peerUpdateError) Error() string { return e.message }

func updateErrorCode(err error) string {
	var failure *peerUpdateError
	if errors.As(err, &failure) {
		return failure.code
	}
	return "invalid-response"
}

func (h *host) currentUpdater() UpdateController {
	if h.options.updater == nil {
		return nil
	}
	return h.options.updater()
}

// updateRequest authorizes signed update queries/triggers from:
//  1. An owner pairing link Bearer token (always allowed, including elevated services/overlay).
//  2. A remembered controller TLS client certificate (owner previously clicked "允许并记住").
//  3. A direct physical LAN peer on discovery-enabled desktop hosts and Windows
//     unattended services (no confirmRequests).
//
// Update payloads themselves remain strictly verified against the pinned Ed25519
// release public key, origin, and SHA-256 digest before installation.
func (h *host) updateRequest(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
	policy := h.options.policy.read()
	if policy.DenyUpdates {
		signaling.Error(w, http.StatusForbidden, "机主已关闭此项管理权限")
		return netip.Addr{}, false
	}
	source, ok := localRequester(w, r)
	if !ok {
		return netip.Addr{}, false
	}
	if tokenEqual(bearer(r), h.invite.Token) {
		return source, true
	}
	if policy.Mode != "strict" && h.options.remembered != "" && h.options.remembered.contains(requestDeviceFingerprint(r)) {
		return source, true
	}
	if policy.Mode == "lan" && h.options.approvals && (!h.options.requireInvite || h.options.serviceMode) && !h.options.confirmRequests && !h.options.restrictedHost {
		local := requestLocalAddress(r)
		if !local.IsValid() {
			local = h.invite.Address
		}
		directLANCheck := h.options.isDirectLAN
		if directLANCheck == nil {
			directLANCheck = netinfo.IsDirectLANPeer
		}
		if directLANCheck(local.Addr(), source) {
			return source, true
		}
	}
	signaling.Error(w, http.StatusUnauthorized, "此设备的同步更新需要机主配对链接或先通过「允许并记住」授权")
	return netip.Addr{}, false
}

func (h *host) getUpdate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.updateRequest(w, r); !ok {
		return
	}
	ctrl := h.currentUpdater()
	if ctrl == nil {
		signaling.JSON(w, http.StatusOK, UpdateStatus{
			State:          "unconfigured",
			CurrentVersion: update.BuildVersion,
			Message:        "当前设备不支持自动更新",
		})
		return
	}
	signaling.JSON(w, http.StatusOK, h.updateSnapshot(ctrl.UpdateStatus()))
}

func (h *host) postUpdate(w http.ResponseWriter, r *http.Request) {
	source, ok := h.updateRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Install      bool   `json:"install"`
		Channel      string `json:"channel,omitempty"`
		ChannelOnly  bool   `json:"channelOnly,omitempty"`
		LocalBaseURL string `json:"localBaseUrl,omitempty"`
	}
	if r.Body == nil || signaling.ReadJSON(w, r, &req) != nil {
		signaling.Error(w, http.StatusBadRequest, "更新参数无效")
		return
	}
	ctrl := h.currentUpdater()
	if ctrl == nil {
		signaling.JSON(w, http.StatusOK, UpdateStatus{
			State:          "unconfigured",
			CurrentVersion: update.BuildVersion,
			Message:        "当前设备不支持自动更新",
		})
		return
	}
	// Only an owner-authenticated request may switch the release channel.
	if req.Channel != "" {
		if !tokenEqual(bearer(r), h.invite.Token) {
			signaling.Error(w, http.StatusUnauthorized, "切换更新通道需要机主配对链接")
			return
		}
		if setter, ok := ctrl.(updateChannelSetter); ok {
			status, err := setter.SetUpdateChannel(req.Channel)
			if err != nil {
				signaling.Error(w, http.StatusConflict, err.Error())
				return
			}
			if h.logger != nil {
				h.logger.Printf("[update] 机主 %s 已将本机更新通道切换为 %s", source, status.Channel)
			}
			if req.ChannelOnly {
				signaling.JSON(w, http.StatusOK, status)
				return
			}
		}
	}
	if req.LocalBaseURL != "" {
		trigger, ok := ctrl.(localUpdateTrigger)
		if !ok {
			signaling.Error(w, http.StatusConflict, "当前设备不支持局域网本地测试源")
			return
		}
		if h.logger != nil {
			h.logger.Printf("[update] 收到局域网设备 %s 的本地测试源更新请求 (source=%s install=%v)", source, req.LocalBaseURL, req.Install)
		}
		status, err := trigger.TriggerLocalUpdate(req.LocalBaseURL, req.Install)
		if err != nil {
			if h.logger != nil {
				h.logger.Printf("[update] 触发局域网本地测试源更新失败: %v", err)
			}
			signaling.Error(w, http.StatusConflict, err.Error())
			return
		}
		signaling.JSON(w, http.StatusOK, status)
		return
	}
	if h.logger != nil {
		h.logger.Printf("[update] 收到局域网设备 %s 的同步更新请求 (install=%v)", source, req.Install)
	}
	status, err := ctrl.TriggerRemoteUpdate(req.Install)
	if err != nil {
		if h.logger != nil {
			h.logger.Printf("[update] 触发同步更新失败: %v", err)
		}
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, h.updateSnapshot(status))
}

// SetUpdater attaches the platform updater so LAN peers can query or trigger
// signed updates on this desktop host.
func (d *Desktop) SetUpdater(u UpdateController) {
	d.mu.Lock()
	d.updater = u
	d.mu.Unlock()
}

// NotifyUpdating informs any currently connected controller over the control
// DataChannel that this host is about to disconnect briefly to install an update
// and restart, allowing the controller to automatically reconnect once back online.
func (d *Desktop) NotifyUpdating(version string) {
	d.mu.Lock()
	var listener *host
	if d.run != nil && d.run.ctx.Err() == nil {
		listener = d.run.host
	}
	d.mu.Unlock()
	if listener == nil {
		return
	}
	listener.mu.Lock()
	active := listener.active
	listener.mu.Unlock()
	if active == nil {
		return
	}
	if ch := active.controlDC.Load(); ch != nil {
		payload, _ := json.Marshal(struct {
			Type    string `json:"type"`
			Version string `json:"version,omitempty"`
		}{"host-updating", version})
		_ = ch.SendText(string(payload))
		log.Printf("[update] 已通知当前主控端：本机即将安装 v%s 并自动重启", version)
	}
}

// QueryPeerUpdates fetches update status from all discovered LAN/overlay peers
// and hosts paired through owner links.
func (d *Desktop) QueryPeerUpdates(ctx context.Context) []PeerUpdateResult {
	return d.syncPeerUpdates(ctx, nil, http.MethodGet, false)
}

// QuerySelectedPeerUpdates never substitutes other devices for an unavailable pin.
func (d *Desktop) QuerySelectedPeerUpdates(ctx context.Context, targetIDs []string) []PeerUpdateResult {
	if len(targetIDs) == 0 {
		return []PeerUpdateResult{}
	}
	return d.syncPeerUpdates(ctx, targetIDs, http.MethodGet, false)
}

// TriggerPeerUpdates sends POST /update concurrently to the specified peer IDs
// (or all discovered LAN/overlay peers plus owner-paired hosts when targetIDs is empty).
func (d *Desktop) TriggerPeerUpdates(ctx context.Context, targetIDs []string, install bool) []PeerUpdateResult {
	return d.syncPeerUpdates(ctx, targetIDs, http.MethodPost, install)
}

// LocalServiceInvite returns the locally running LocalSystem LinzhuoService
// endpoint and owner-authorized invite when readable by the signed-in owner.
func LocalServiceInvite() (name, address string, invite pairing.Invite, ok bool) {
	snap, found := readServiceStatusSnapshot()
	if !found || snap.Invite == "" {
		return "", "", pairing.Invite{}, false
	}
	inv, err := pairing.Parse(snap.Invite)
	if err != nil {
		return "", "", pairing.Invite{}, false
	}
	addr := snap.Address
	if addr == "" {
		addr = inv.Authority()
	}
	label := snap.Name
	if label == "" {
		label = addr
	}
	return label, addr, inv, true
}

// TriggerLocalServiceUpdate asks the locally running LocalSystem LinzhuoService
// (discovered via ProgramData\Linzhuo\service-status.json) to check, download,
// verify, and install the latest signed release + refresh firewall rules with
// zero UAC prompts.
func (d *Desktop) TriggerLocalServiceUpdate(ctx context.Context) (UpdateStatus, error) {
	snap, ok := readServiceStatusSnapshot()
	if !ok || snap.Invite == "" {
		return UpdateStatus{}, errors.New("未读取到本地无人值守服务连接信息")
	}
	inv, err := pairing.Parse(snap.Invite)
	if err != nil {
		return UpdateStatus{}, fmt.Errorf("解析本地服务连接信息失败：%w", err)
	}
	return FetchPeerUpdate(ctx, inv, http.MethodPost, true)
}

// SyncLocalServiceChannel asks the local LocalSystem LinzhuoService (if running
// and owned by this user) to switch its update channel without UAC prompts.
func (d *Desktop) SyncLocalServiceChannel(ctx context.Context, channel string) error {
	snap, ok := readServiceStatusSnapshot()
	if !ok || snap.Invite == "" {
		return nil
	}
	inv, err := pairing.Parse(snap.Invite)
	if err != nil {
		return err
	}
	_, err = postPeerUpdateBody(ctx, inv, struct {
		Channel     string `json:"channel"`
		ChannelOnly bool   `json:"channelOnly"`
	}{Channel: update.NormalizeChannel(channel), ChannelOnly: true})
	return err
}

func (d *Desktop) syncPeerUpdates(ctx context.Context, targetIDs []string, method string, install bool) []PeerUpdateResult {
	devices := d.syncUpdatePeers()
	if len(devices) == 0 && len(targetIDs) == 0 {
		return []PeerUpdateResult{}
	}

	var want map[string]bool
	if len(targetIDs) > 0 {
		want = make(map[string]bool, len(targetIDs))
		for _, id := range targetIDs {
			want[id] = true
		}
	}

	var selected []managementPeer
	for _, dev := range devices {
		if want == nil || want[dev.ID] {
			selected = append(selected, dev)
		}
	}

	results := make([]PeerUpdateResult, len(selected))
	var wg sync.WaitGroup
	for i, dev := range selected {
		wg.Add(1)
		go func(idx int, device managementPeer) {
			defer wg.Done()
			res := PeerUpdateResult{
				ID:      device.ID,
				Name:    device.Name,
				Address: device.Address,
			}
			st, err := FetchPeerUpdate(ctx, device.invite, method, install)
			if err != nil {
				res.Error = err.Error()
				res.ErrorCode = updateErrorCode(err)
				results[idx] = res
				return
			}
			res.Status = &st
			results[idx] = res
		}(i, dev)
	}
	wg.Wait()
	if want != nil {
		for _, dev := range selected {
			delete(want, dev.ID)
		}
		for id := range want {
			results = append(results, PeerUpdateResult{ID: id, ErrorCode: "offline", Error: "未找到原设备，请确认被控端在线"})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Name == results[j].Name {
			return results[i].Address < results[j].Address
		}
		return results[i].Name < results[j].Name
	})
	return results
}

// FetchPeerUpdate calls GET /update or POST /update on a LAN peer over TLS 1.3
// with certificate SHA-256 fingerprint pinning.
func FetchPeerUpdate(ctx context.Context, peer pairing.Invite, method string, install bool) (UpdateStatus, error) {
	if method != http.MethodPost {
		return fetchPeerUpdateRequest(ctx, peer, http.MethodGet, nil)
	}
	return postPeerUpdateBody(ctx, peer, struct {
		Install bool `json:"install"`
	}{Install: install})
}

// TriggerPeerLocalUpdate asks a peer that has opted into the Beta test channel
// to fetch and install an Ed25519-signed test release directly from a LAN HTTP
// server base URL.
func TriggerPeerLocalUpdate(ctx context.Context, peer pairing.Invite, localBaseURL string, install bool) (UpdateStatus, error) {
	return postPeerUpdateBody(ctx, peer, struct {
		Install      bool   `json:"install"`
		LocalBaseURL string `json:"localBaseUrl"`
	}{Install: install, LocalBaseURL: localBaseURL})
}

func postPeerUpdateBody(ctx context.Context, peer pairing.Invite, payload any) (UpdateStatus, error) {
	data, _ := json.Marshal(payload)
	return fetchPeerUpdateRequest(ctx, peer, http.MethodPost, bytes.NewReader(data))
}

func fetchPeerUpdateRequest(ctx context.Context, peer pairing.Invite, method string, body io.Reader) (UpdateStatus, error) {
	req, err := http.NewRequestWithContext(ctx, method, "https://"+peer.Authority()+"/update", body)
	if err != nil {
		return UpdateStatus{}, err
	}
	if peer.Token != "" {
		req.Header.Set("Authorization", "Bearer "+peer.Token)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	tlsConfig := peer.TLSConfig()
	tlsConfig.GetClientCertificate = discoveryClientCertificate
	transport := &http.Transport{
		DialContext:         peer.DialContext,
		TLSClientConfig:     tlsConfig,
		TLSHandshakeTimeout: 3 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return UpdateStatus{}, &peerUpdateError{"identity", "设备证书指纹已变化，请核对设备并重新配对"}
		}
		return UpdateStatus{}, &peerUpdateError{"unreachable", fmt.Sprintf("无法连接该设备：%v", err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return UpdateStatus{}, &peerUpdateError{"unsupported", "设备未提供同步更新接口，请在该机检查版本"}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return UpdateStatus{}, err
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusForbidden {
			return UpdateStatus{}, &peerUpdateError{"permission", "机主已限制更新权限，请在该设备核对设置"}
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return UpdateStatus{}, &peerUpdateError{"permission", "没有更新权限，请由机主授权或提供配对链接"}
		}
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &errPayload) == nil && errPayload.Error != "" {
			return UpdateStatus{}, &peerUpdateError{"rejected", errPayload.Error}
		}
		return UpdateStatus{}, fmt.Errorf("同步更新请求失败 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var status UpdateStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return UpdateStatus{}, fmt.Errorf("解析更新状态失败：%w", err)
	}
	return status, nil
}
