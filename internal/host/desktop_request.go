package host

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"lanremote/internal/pairing"
)

// Automatic retries are restricted to temporary failures. Human refusals,
// approval timeouts and changes of identity must end the attempt.
type temporaryDiscoveryError string

func (e temporaryDiscoveryError) Error() string { return string(e) }

func RetryableDiscoveryError(err error) bool {
	var temporary temporaryDiscoveryError
	var status *requestStatusError
	return errors.As(err, &temporary) || (errors.As(err, &status) && status.status == http.StatusServiceUnavailable)
}

func (d *Desktop) RequestConnection(ctx context.Context, id string) (string, error) {
	invite, _, err := d.RequestConnectionWithIdentity(ctx, id)
	return invite, err
}

// RequestConnectionWithIdentity retains the pinned discovery identity when a
// service delegates this one connection to a separately certified desktop.
func (d *Desktop) RequestConnectionWithIdentity(ctx context.Context, id string) (string, string, error) {
	d.mu.Lock()
	run := d.run
	parentCtx := d.ctx
	if run != nil && run.ctx.Err() == nil {
		parentCtx = run.ctx
	}
	d.mu.Unlock()

	devices := d.discoveredDevices()
	if len(devices) == 0 {
		return "", "", temporaryDiscoveryError("自动发现当前不可用，请使用配对链接")
	}
	for _, device := range devices {
		if device.ID != id {
			continue
		}
		address, err := netip.ParseAddrPort(device.Address)
		fingerprint, fingerprintErr := hex.DecodeString(device.Fingerprint)
		var peer pairing.Invite
		if err != nil || !pairing.IsLocal(address.Addr()) || address.Port() == 0 || fingerprintErr != nil || len(fingerprint) != len(peer.Fingerprint) {
			log.Printf("[viewer] 请求连接 %s(%s) 失败: 设备地址或证书指纹无效", device.Name, device.Address)
			break
		}
		peer.Address = address
		copy(peer.Fingerprint[:], fingerprint)
		log.Printf("[viewer] 发起连接请求 -> %s (%s)", device.Name, device.Address)
		ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		stop := context.AfterFunc(parentCtx, cancel)
		defer stop()
		invite, reqErr := d.requestNearby(ctx, peer, d.DeviceName())
		if reqErr != nil {
			log.Printf("[viewer] 请求连接 %s (%s) 失败: %v", device.Name, device.Address, reqErr)
		} else {
			log.Printf("[viewer] 已获得 %s (%s) 连接授权", device.Name, device.Address)
		}
		return invite, hex.EncodeToString(peer.Fingerprint[:]), reqErr
	}
	log.Printf("[viewer] 找不到待连接设备 id=%s（当前已发现 %d 台设备）", id, len(devices))
	return "", "", temporaryDiscoveryError("找不到该设备，请确认对方仍在同一局域网内开启应用")
}

func (d *Desktop) requestNearby(ctx context.Context, peer pairing.Invite, name string) (string, error) {
	invite, err := requestConnection(ctx, peer, name)
	var status *requestStatusError
	if errors.As(err, &status) && status.requireLANApproval && status.interactive {
		return postConnectionRequest(ctx, peer, name, true)
	}
	if status == nil || !status.canFallbackToOwnerInvite() {
		return invite, err
	}
	if saved, ok := d.savedOwnerInvite(peer.Fingerprint, peer.Address); ok {
		log.Printf("[viewer] 目标设备要求配对链接，已自动复用本机保存的配对链接 -> %s", peer.Address)
		return saved, nil
	}
	if !status.interactive {
		// Earlier Windows services use one response for every condition
		// that prevents a prompt. Only the viewer knows its cache missed.
		if status.status == http.StatusForbidden && (strings.HasPrefix(status.message, "当前无法在本机确认，请使用机主配对链接") ||
			strings.HasPrefix(status.message, "请机主在被控电脑上登录并解锁普通桌面后重试")) {
			return "", errors.New("对方的无人值守服务暂时无法弹窗确认，本机也没有匹配的机主授权。请在被控端点击「复制本机链接」，再在这里选择「配对链接连接」。")
		}
		return "", err
	}
	// Only ask the person at the desktop if this service offered to do so.
	// Their answer is final, including a refusal, timeout or intervening lock.
	return postConnectionRequest(ctx, peer, name, true)
}

func (d *Desktop) savedOwnerInvite(fingerprint [32]byte, address netip.AddrPort) (string, bool) {
	d.mu.Lock()
	saved, ok := d.ownerInvites[fingerprint]
	d.mu.Unlock()
	if !ok || saved.Token == "" {
		return "", false
	}
	if address.IsValid() {
		var err error
		saved, err = saved.WithEndpoint(address.String())
		if err != nil {
			return "", false
		}
	}
	return saved.String(), true
}

type requestStatusError struct {
	status             int
	message            string
	requireLANApproval bool
	requireInvite      bool
	interactive        bool
}

func (e *requestStatusError) Error() string {
	return e.message
}

func (e *requestStatusError) canFallbackToOwnerInvite() bool {
	return !e.requireLANApproval && (e.requireInvite || e.status == http.StatusNotFound)
}

func requestConnection(ctx context.Context, peer pairing.Invite, name string) (string, error) {
	return postConnectionRequest(ctx, peer, name, false)
}

func postConnectionRequest(ctx context.Context, peer pairing.Invite, name string, interactive bool) (string, error) {
	body, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: name})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+peer.Authority()+"/request", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	if peer.Token != "" {
		// Only an explicitly supplied owner link has a token here. The
		// connection is pinned to its certificate and redirects are disabled.
		request.Header.Set("Authorization", "Bearer "+peer.Token)
	}
	if interactive {
		request.Header.Set(interactiveHeader, "1")
	}
	tlsConfig := peer.TLSConfig()
	tlsConfig.GetClientCertificate = discoveryClientCertificate
	transport := &http.Transport{
		DialContext: (&net.Dialer{Timeout: 4 * time.Second}).DialContext, TLSClientConfig: tlsConfig,
		TLSHandshakeTimeout: 4 * time.Second, DisableKeepAlives: true,
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		log.Printf("[viewer] POST https://%s/request 网络错误: %v", peer.Address, err)
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return "", temporaryDiscoveryError("无法连接 " + peer.Address.String() + "。请确认对方仍在共享，并允许当前局域网访问该 TCP 端口。")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", errors.New("对方未在规定时间内确认连接，请重试")
		}
		if errors.Is(err, context.Canceled) {
			return "", errors.New("连接请求已取消")
		}
		if errors.Is(err, pairing.ErrFingerprint) {
			return "", errors.New("设备身份已改变，请刷新设备列表后重试")
		}
		return "", errors.New("无法请求连接。请确认两台设备在同一局域网，并允许应用通过专用网络防火墙。")
	}
	defer response.Body.Close()
	var rawBody []byte
	if response.StatusCode != http.StatusOK {
		rawBody, _ = io.ReadAll(io.LimitReader(response.Body, 512))
		log.Printf("[viewer] POST https://%s/request 返回 HTTP %d: %s", peer.Address, response.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	switch response.StatusCode {
	case http.StatusOK:
		var reply struct {
			Invite string `json:"invite"`
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 4097))
		if err != nil || len(data) > 4096 || json.Unmarshal(data, &reply) != nil {
			break
		}
		invite, err := pairing.Parse(reply.Invite)
		if err != nil {
			break
		}
		if interactive {
			// The pinned service may only delegate the approved request to a
			// separate desktop on the same machine. Never accept its own invite.
			if response.Header.Get(interactiveHeader) != interactiveDesktop || !validDesktopDelegation(peer, invite) {
				break
			}
			return invite.String(), nil
		}
		if invite.Address == peer.Address && invite.Fingerprint == peer.Fingerprint {
			return invite.String(), nil
		}
	case http.StatusForbidden:
		var payload struct {
			Error string `json:"error"`
		}
		if response.Header.Get(lanApprovalHeader) == "required" {
			if json.Unmarshal(rawBody, &payload) != nil || payload.Error == "" {
				payload.Error = "对方未确认本次局域网连接"
			}
			return "", &requestStatusError{
				status: response.StatusCode, message: payload.Error, requireLANApproval: true,
				interactive: response.Header.Get(interactiveHeader) == "1",
			}
		}
		if json.Unmarshal(rawBody, &payload) == nil && strings.Contains(payload.Error, "配对链接") {
			return "", &requestStatusError{
				status:        response.StatusCode,
				message:       payload.Error,
				requireInvite: true,
				interactive:   response.Header.Get(interactiveHeader) == "1",
			}
		}
		return "", &requestStatusError{
			status:  response.StatusCode,
			message: "对方未允许本次连接，可稍后从附近设备重新请求。",
		}
	case http.StatusConflict:
		return "", temporaryDiscoveryError("对方设备正在处理另一项连接，请稍后重试")
	case http.StatusRequestTimeout:
		return "", errors.New("对方未在规定时间内确认连接，请重试")
	case http.StatusNotFound, http.StatusServiceUnavailable:
		return "", &requestStatusError{
			status:  response.StatusCode,
			message: "对方设备当前未接受连接，可以使用配对链接手动连接",
		}
	}
	return "", errors.New("对方设备返回了无效的连接响应")
}

func validDesktopDelegation(peer, invite pairing.Invite) bool {
	return invite.Address.IsValid() && invite.Address.Addr() == peer.Address.Addr() &&
		invite.Address.Port() != 0 && invite.Address.Port() != peer.Address.Port() &&
		invite.Fingerprint != ([32]byte{}) && invite.Fingerprint != peer.Fingerprint &&
		invite.Token != "" && invite.Token != peer.Token
}
