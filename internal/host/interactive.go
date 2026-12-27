package host

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

// A nearby request must never grant control of the LocalSystem agent. After
// explicit consent it can only introduce an independent, non-elevated desktop.
type desktopBroker struct {
	check   func() error
	confirm func(context.Context, ApprovalRequest) error
	serve   func(context.Context, netip.Addr, netip.Addr, chan<- pairing.Invite, func()) error
}

func (b *desktopBroker) available() bool { return b.check() == nil }

type interactiveRequest struct {
	cancel   context.CancelFunc
	reserved bool // protected by host.mu, only after consent
}

type interactiveDenyFilesKey struct{}
type interactiveLockOnDisconnectKey struct{}

func (h *host) requestInteractive(w http.ResponseWriter, r *http.Request, local netip.AddrPort, source netip.Addr) {
	mandatory := w.Header().Get(lanApprovalHeader) == "required"
	reject := func(message, required string) {
		if mandatory {
			message = required
		}
		signaling.Error(w, http.StatusForbidden, message)
	}
	broker := h.options.interactive
	direct := h.options.isDirectLAN
	if direct == nil {
		direct = netinfo.IsDirectLANPeer
	}
	if broker == nil {
		reject("被控服务不支持本次确认，请更新被控端或使用机主配对链接。", "被控服务无法确认本次局域网连接，请更新被控端。")
		return
	}
	if !direct(local.Addr(), source) {
		signaling.Error(w, http.StatusForbidden, "未识别为局域网直连。请让两台电脑接入同一有线或 Wi-Fi 网段，或使用机主配对链接。")
		return
	}
	if err := broker.check(); err != nil {
		// Log the cause locally. Do not disclose the console's lock state,
		// active account or privilege level to unpaired network peers.
		if h.logger != nil {
			h.logger.Printf("[host] 暂无法在机主桌面确认连接: %v", err)
		}
		reject("请机主在被控电脑上登录并解锁普通桌面后重试，或使用最新的机主配对链接。", "局域网连接需要机主本次确认，请在被控电脑登录并解锁普通桌面后重试。")
		return
	}
	// Existing viewers understand the pairing response. Updated viewers check
	// their saved owner links first, so paired connections never show a dialog.
	if r.Header.Get(interactiveHeader) != "1" {
		w.Header().Set(interactiveHeader, "1")
		reject("请使用机主配对链接，或更新主控端后从附近设备申请本次连接。", "局域网连接需要机主本次确认，请使用支持此功能的主控端申请连接。")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &body); err != nil || !validComputerName(body.Name) {
		signaling.Error(w, http.StatusBadRequest, "请求中的设备名称无效")
		return
	}
	h.mu.Lock()
	policy := h.options.policy.read()
	if h.options.policy != nil && (policy.RequireLANApproval != mandatory ||
		!mandatory && policy.Mode != "strict" ||
		policy.Mode == "known" && !tokenEqual(bearer(r), h.invite.Token)) {
		h.mu.Unlock()
		signaling.Error(w, http.StatusConflict, "被控权限已更新，请重新连接")
		return
	}
	if h.active != nil || h.interactive != nil || h.ctx.Err() != nil {
		h.mu.Unlock()
		signaling.Error(w, http.StatusConflict, "对方设备正在处理另一项连接")
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	slot := &interactiveRequest{cancel: cancel}
	h.interactive = slot
	h.mu.Unlock()
	release := func() {
		cancel()
		h.mu.Lock()
		h.interactive = nil
		h.mu.Unlock()
	}
	stopRequest := context.AfterFunc(r.Context(), cancel)
	defer stopRequest()
	deadline, stop := context.WithTimeout(ctx, approvalWait)
	defer stop()

	// Also revoke a pending prompt or a one-time session on lock/user switch.
	go watchInteractiveDesktop(ctx, broker.available, cancel)
	err := broker.confirm(deadline, ApprovalRequest{Name: body.Name, Address: source.String()})
	if err != nil || deadline.Err() != nil || r.Context().Err() != nil || !broker.available() {
		expired := errors.Is(err, context.DeadlineExceeded) || errors.Is(deadline.Err(), context.DeadlineExceeded)
		release()
		switch {
		case expired:
			signaling.Error(w, http.StatusRequestTimeout, "对方未在规定时间内确认连接")
		case errors.Is(err, errInteractiveDenied):
			signaling.Error(w, http.StatusForbidden, "对方已拒绝连接请求")
		default:
			if err != nil && !errors.Is(err, context.Canceled) && h.logger != nil {
				h.logger.Printf("[host] 在机主桌面确认连接失败: %v", err)
			}
			reject("本次确认已失效，请使用机主配对链接", "本次确认已失效，请重新申请连接")
		}
		return
	}
	h.mu.Lock()
	if h.active != nil || ctx.Err() != nil {
		h.mu.Unlock()
		release()
		signaling.Error(w, http.StatusConflict, "本次连接申请已失效")
		return
	}
	slot.reserved = true
	h.mu.Unlock()

	ready := make(chan pairing.Invite)
	go func() {
		defer release()
		connected := false
		workerCtx := context.WithValue(ctx, interactiveDenyFilesKey{}, policy.DenyFiles)
		workerCtx = context.WithValue(workerCtx, interactiveLockOnDisconnectKey{}, policy.LockOnDisconnect)
		err := broker.serve(workerCtx, local.Addr(), source, ready, func() {
			connected = true
			if h.options.onSession != nil {
				h.options.onSession(true, "")
			}
		})
		if connected && h.options.onSession != nil {
			h.options.onSession(false, "")
		}
		if err != nil && ctx.Err() == nil && h.logger != nil {
			h.logger.Printf("[host] 本次普通桌面共享失败: %v", err)
		}
	}()
	// Give the freshly launched user desktop its own startup budget after the
	// owner clicks Yes, rather than sharing the dialog timeout.
	startDeadline, stopStart := context.WithTimeout(ctx, 10*time.Second)
	defer stopStart()
	select {
	case invite := <-ready:
		origin := h.invite
		origin.Address = local
		if validDesktopDelegation(origin, invite) && broker.available() && startDeadline.Err() == nil && stopRequest() && r.Context().Err() == nil {
			w.Header().Set(interactiveHeader, interactiveDesktop)
			signaling.JSON(w, http.StatusOK, struct {
				Invite string `json:"invite"`
			}{invite.String()})
			return
		}
	case <-startDeadline.Done():
	}
	cancel()
	reject("普通桌面连接未就绪，请重试或使用机主配对链接", "普通桌面连接未就绪，请重新申请连接")
}

func watchInteractiveDesktop(ctx context.Context, available func() bool, cancel context.CancelFunc) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !available() {
				cancel()
				return
			}
		}
	}
}
