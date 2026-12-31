package host

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/netinfo"
	"lanremote/internal/signaling"
)

const (
	lanApprovalHeader  = "X-Linzhuo-LAN-Approval"
	interactiveHeader  = "X-Linzhuo-Interactive"
	interactiveDesktop = "desktop"
	approvalWait       = 22 * time.Second
	grantWindow        = 15 * time.Second
)

var errInteractiveDenied = errors.New("机主已拒绝本次连接")

type ApprovalRequest struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	Link        string `json:"link,omitempty"`
	CanRemember bool   `json:"canRemember,omitempty"`
}

type pendingApproval struct {
	info             ApprovalRequest
	source           netip.Addr
	fingerprint      string
	curtainPrincipal string
	deadline         time.Time
	canceled         <-chan struct{}
	result           chan approvalResult
}

type approvalResult struct {
	token    string
	occupied bool
}

type approvalGrant struct {
	requestID             string
	token                 string
	source                netip.Addr
	expires               time.Time
	approved              bool // issued only after explicit consent at the desktop
	rememberedFingerprint string
	curtainPrincipal      string // never used to skip connection approval
}

// The viewer proves its identity on /request. Its subsequent /connect only
// presents the single-use ticket. Never infer screen permission from the
// connection mode, address or device name.
func (h *host) requestCurtainPrincipal(r *http.Request, policy AccessReport) string {
	target := policy.CurtainFor
	if target == "" || policy.Invalid || h.options.serviceMode || !h.curtainIdentityAllowed() ||
		r.TLS == nil || !r.TLS.HandshakeComplete {
		return ""
	}
	if target == "owner" {
		if tokenEqual(bearer(r), h.invite.Token) {
			return target
		}
		return ""
	}
	if policy.Mode != "strict" && requestDeviceFingerprint(r) == target && h.options.remembered.contains(target) {
		return target
	}
	return ""
}

// validGrant is called with the host mutex held.
func (h *host) validGrant(source netip.Addr, token string) bool {
	return h.grant != nil && h.grant.source == source && tokenEqual(token, h.grant.token) && h.liveGrant()
}

func (h *host) liveGrant() bool {
	g := h.grant
	return g != nil && time.Now().Before(g.expires) &&
		(g.rememberedFingerprint == "" || h.options.remembered.contains(g.rememberedFingerprint))
}

// issueGrant is called with the host mutex held.
func (h *host) issueGrant(id string, source netip.Addr) (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", errors.New("无法生成配对授权，请重试")
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	h.grant = &approvalGrant{requestID: id, token: token, source: source, expires: time.Now().Add(grantWindow)}
	return token, nil
}

func (h *host) pendingRequest() *ApprovalRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	if pending := h.pending; h.ctx.Err() == nil && pending != nil && pending.valid() {
		info := pending.info
		return &info
	}
	return nil
}

func (p *pendingApproval) valid() bool {
	select {
	case <-p.canceled:
		return false
	default:
		return time.Now().Before(p.deadline)
	}
}

func (h *host) approve(id string, allow, remember bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	pending := h.pending
	if h.ctx.Err() != nil || pending == nil || pending.info.ID != id || !pending.valid() {
		return errors.New("该连接请求已失效，请让主控设备重新发起请求")
	}
	var result approvalResult
	if remember && (!allow || !pending.info.CanRemember) {
		return errors.New("此请求无法记住设备，请选择仅允许本次或拒绝")
	}
	if allow {
		var err error
		if result.token, err = h.issueGrant(id, pending.source); err != nil {
			return err
		}
		h.grant.approved = true
		h.grant.curtainPrincipal = pending.curtainPrincipal
		if remember {
			if err := h.options.remembered.add(pending.fingerprint); err != nil {
				h.grant = nil
				return fmt.Errorf("无法记住设备，可选择仅允许本次：%w", err)
			}
			h.grant.rememberedFingerprint = pending.fingerprint
			h.recordPeerHint(pending.fingerprint, pending.info.Name, pending.source.String())
			detail := shortFingerprint(pending.fingerprint)
			if pending.info.Name != "" {
				detail = pending.info.Name + " (" + detail + ")"
			}
			h.recordSecurityAudit(SecurityAuditEntry{
				Kind:    "trust",
				Peer:    pending.source.String(),
				Action:  "peer_remembered",
				Outcome: "ok",
				Detail:  detail,
			})
		}
	}
	h.pending = nil
	pending.result <- result
	return nil
}

// Determine the physical route from the socket, never from forwarded headers.
// Use the same check at both ticket issuance and consumption.
func (h *host) approvalRoute(r *http.Request, source netip.Addr) (netip.AddrPort, bool) {
	local := requestLocalAddress(r)
	if !local.IsValid() {
		local = h.invite.Address
	}
	directLANCheck := h.options.isDirectLAN
	if directLANCheck == nil {
		directLANCheck = netinfo.IsDirectLANPeer
	}
	return local, directLANCheck(local.Addr(), source)
}

func (h *host) requestApproval(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	local, directLAN := h.approvalRoute(r, source)
	policy := h.options.policy.read()
	forceLAN := directLAN && policy.RequireLANApproval
	// A local proxy is not the remote controller. Never treat forwarding
	// headers as proof of LAN membership or use their contents as an address.
	if h.options.serviceMode && (local.Addr().IsLoopback() || source.IsLoopback() ||
		local.Addr().Unmap() == source.Unmap() || r.Header.Get("Forwarded") != "" ||
		r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "") {
		directLAN = false
	}
	// A host that already required the owner link must still verify it
	// before offering local confirmation.
	ownerRequired := h.options.requireInvite && !(h.options.serviceMode && directLAN)
	ownerRequired = ownerRequired || h.options.serviceMode && policy.Mode == "known"
	if ownerRequired && !(forceLAN && directLAN && tokenEqual(bearer(r), h.invite.Token)) {
		if h.options.serviceMode && !directLAN && h.logger != nil {
			h.logger.Printf("[host] /request mode=owner-link local=%s peer=%s 未识别为物理局域网直连", local.Addr(), source)
		}
		signaling.Error(w, http.StatusForbidden, "此设备需要机主提供的配对链接")
		return
	}
	if forceLAN {
		w.Header().Set(lanApprovalHeader, "required")
	}
	if h.options.serviceMode && (policy.Mode != "lan" || forceLAN) {
		h.requestInteractive(w, r, local, source)
		return
	}
	needsConfirm := forceLAN || h.options.confirmRequests || !directLAN || policy.Mode != "lan"
	peerLink := ""
	if !directLAN {
		peerLink = string(netinfo.PeerLink(local.Addr(), source))
		if peerLink == "" || peerLink == string(netinfo.Wired) || peerLink == string(netinfo.WiFi) {
			peerLink = string(netinfo.Routed)
		}
	}
	var request struct {
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil || !validComputerName(request.Name) {
		signaling.Error(w, http.StatusBadRequest, "请求中的设备名称无效")
		return
	}
	requestID := rand.Text()

	h.mu.Lock()
	current := h.options.policy.read()
	if current.Mode != policy.Mode || current.RequireLANApproval != policy.RequireLANApproval {
		h.mu.Unlock()
		signaling.Error(w, http.StatusConflict, "被控权限已更新，请重试")
		return
	}
	if h.ctx.Err() != nil {
		h.mu.Unlock()
		signaling.Error(w, http.StatusServiceUnavailable, "对方设备已停止接受连接")
		return
	}
	if h.active != nil {
		existing := h.active.source
		h.mu.Unlock()
		if h.logger != nil {
			h.logger.Printf("[host] /request 冲突: 来自 %s(%s) 的请求被拒，当前已被 %s 占用", request.Name, source, existing)
		}
		signaling.Error(w, http.StatusConflict, "对方设备已接入另一台主控设备")
		return
	}
	var token string
	var fingerprint string
	if needsConfirm {
		if (h.pending != nil && h.pending.valid()) || h.liveGrant() {
			h.mu.Unlock()
			signaling.Error(w, http.StatusConflict, "对方设备正在处理另一项连接")
			return
		}
		if !forceLAN && h.options.remembered != "" && policy.Mode != "strict" {
			fingerprint = requestDeviceFingerprint(r)
		}
	}
	principal := h.requestCurtainPrincipal(r, current)
	mode := "direct-lan"
	if needsConfirm && (forceLAN || !h.options.remembered.contains(fingerprint)) {
		mode = "confirmed"
		pending := &pendingApproval{
			info: ApprovalRequest{
				ID:          requestID,
				Name:        request.Name,
				Address:     source.String(),
				Link:        peerLink,
				CanRemember: validDeviceFingerprint(fingerprint),
			},
			fingerprint:      fingerprint,
			curtainPrincipal: principal,
			source:           source, deadline: time.Now().Add(approvalWait), canceled: r.Context().Done(),
			result: make(chan approvalResult, 1),
		}
		h.pending = pending
		h.mu.Unlock()
		token = h.awaitApproval(w, pending)
		if token == "" {
			return
		}
	} else {
		if needsConfirm {
			mode = "remembered"
			if fingerprint != "" {
				h.options.remembered.touch(fingerprint)
				h.recordPeerHint(fingerprint, request.Name, source.String())
			}
		}
		var err error
		token, err = h.issueGrant(requestID, source)
		if err == nil {
			h.grant.rememberedFingerprint = fingerprint
			h.grant.curtainPrincipal = principal
		}
		h.mu.Unlock()
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	invite := h.invite
	invite.Address = local
	invite.Token = token
	if h.logger != nil {
		h.logger.Printf("[host] /request 已签发一次性连接授权: 来自 %s(%s) service=%t mode=%s local=%s", request.Name, source, h.options.serviceMode, mode, local.Addr())
	}

	signaling.JSON(w, http.StatusOK, struct {
		Invite string `json:"invite"`
	}{Invite: invite.String()})
}

func (h *host) awaitApproval(w http.ResponseWriter, p *pendingApproval) (token string) {
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.pending == p {
			h.pending = nil
		}
		if token == "" && h.grant != nil && h.grant.requestID == p.info.ID {
			h.grant = nil
		}
	}()
	timer := time.NewTimer(time.Until(p.deadline))
	defer timer.Stop()
	select {
	case result := <-p.result:
		if result.occupied {
			signaling.Error(w, http.StatusConflict, "对方设备已接入另一台主控设备")
		} else if result.token == "" {
			signaling.Error(w, http.StatusForbidden, "对方已拒绝连接请求")
		}
		return result.token
	case <-timer.C:
		signaling.Error(w, http.StatusRequestTimeout, "对方未在规定时间内确认连接")
	case <-h.ctx.Done():
		signaling.Error(w, http.StatusServiceUnavailable, "对方设备已停止接受连接")
	case <-p.canceled:
	}
	return ""
}

func validComputerName(name string) bool {
	if name == "" || len(name) > 128 || strings.TrimSpace(name) != name || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 {
		return false
	}
	for _, character := range name {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return false
		}
	}
	return true
}
