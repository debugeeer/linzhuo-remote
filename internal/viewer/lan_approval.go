package viewer

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

const lanApprovalHeader = "X-Linzhuo-LAN-Approval"

// The browser can only continue an actual pinned /connect challenge once.
// It cannot supply another endpoint or certificate at the confirmation step.
type lanChallenge struct {
	peer    pairing.Invite
	expires time.Time
}

type lanApprovals struct {
	mu      sync.Mutex
	pending map[string]lanChallenge
	approve func(context.Context, pairing.Invite) (string, error)
}

func newLANApprovals(desktop *desktopEndpoints) *lanApprovals {
	return &lanApprovals{
		pending: make(map[string]lanChallenge),
		approve: func(ctx context.Context, peer pairing.Invite) (string, error) {
			name := "邻桌主控"
			if desktop != nil && desktop.host != nil {
				name = desktop.host.DeviceName()
			}
			return host.RequestManualLANApproval(ctx, peer, name)
		},
	}
}

func (a *lanApprovals) challenge(w http.ResponseWriter, response *http.Response, invite pairing.Invite, address *netip.AddrPort) bool {
	if response.StatusCode != http.StatusPreconditionRequired || response.Header.Get(lanApprovalHeader) != "required" {
		return false
	}
	defer response.Body.Close()
	if address == nil || !address.IsValid() || address.Port() == 0 || !pairing.IsLocal(address.Addr().Unmap()) {
		signaling.Error(w, http.StatusBadGateway, "无法核对被控端地址")
		return true
	}
	// Pin the numeric endpoint already verified by the TLS transport, even
	// when the pasted link used a hostname with multiple local addresses.
	peer, err := invite.WithEndpoint(address.String())
	if err != nil || (invite.Address.IsValid() && peer.Address != invite.Address) {
		signaling.Error(w, http.StatusBadGateway, "被控端地址已变化，请重新连接")
		return true
	}
	a.mu.Lock()
	if len(a.pending) >= 32 {
		a.mu.Unlock()
		signaling.Error(w, http.StatusTooManyRequests, "正在等待确认的连接过多，请稍后再试")
		return true
	}
	key := rand.Text()
	const ttl = 15 * time.Second
	a.pending[key] = lanChallenge{peer, time.Now().Add(ttl)}
	a.mu.Unlock()
	time.AfterFunc(ttl, func() { a.take(key) })
	w.Header().Set(lanApprovalHeader, "required")
	signaling.JSON(w, http.StatusPreconditionRequired, map[string]string{"challenge": key})
	return true
}

func (a *lanApprovals) take(key string) (pairing.Invite, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	item, ok := a.pending[key]
	delete(a.pending, key)
	if !ok || !time.Now().Before(item.expires) {
		return pairing.Invite{}, false
	}
	return item.peer, true
}

func (a *lanApprovals) request(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge string `json:"challenge"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Challenge == "" || len(req.Challenge) > 64 {
		signaling.Error(w, http.StatusBadRequest, "本次连接请求无效")
		return
	}
	peer, ok := a.take(req.Challenge)
	if !ok {
		signaling.Error(w, http.StatusForbidden, "本次连接请求已过期，请重新发起连接")
		return
	}
	// A manual prompt and Windows' delegated desktop startup have distinct
	// budgets. Extend only this local wait, not the ordinary signaling path.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(43 * time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	result, err := a.approve(ctx, peer)
	if r.Context().Err() != nil {
		return
	}
	if ctx.Err() != nil {
		signaling.Error(w, http.StatusRequestTimeout, "对方未在规定时间内确认连接")
		return
	}
	if err != nil {
		signaling.Error(w, http.StatusForbidden, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, map[string]string{"invite": result})
}
