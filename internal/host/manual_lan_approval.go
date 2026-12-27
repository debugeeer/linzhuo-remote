package host

import (
	"context"
	"errors"
	"net/http"

	"lanremote/internal/pairing"
)

// RequestManualLANApproval continues an authenticated /connect challenge on
// the exact endpoint that required it. Never use a cached link as a fallback.
func RequestManualLANApproval(ctx context.Context, peer pairing.Invite, name string) (string, error) {
	return requestManualLANApproval(ctx, peer, name, postConnectionRequest)
}

func requestManualLANApproval(ctx context.Context, peer pairing.Invite, name string, post func(context.Context, pairing.Invite, string, bool) (string, error)) (string, error) {
	if !peer.Address.IsValid() || !pairing.IsLocal(peer.Address.Addr()) || peer.Token == "" || !validComputerName(name) {
		return "", errors.New("本次配对请求无效")
	}
	raw, err := post(ctx, peer, name, false)
	var status *requestStatusError
	delegated := errors.As(err, &status) && status.status == http.StatusForbidden && status.requireLANApproval && status.interactive
	if delegated && ctx.Err() == nil {
		raw, err = post(ctx, peer, name, true)
	}
	if err != nil {
		if errors.As(err, &status) && status.status == http.StatusRequestTimeout {
			return "", errors.New("对方未在规定时间内确认连接")
		}
		return "", errors.New("对方未允许本次连接，请机主在被控电脑上登录并解锁后确认")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	grant, err := pairing.Parse(raw)
	if err != nil || grant.Token == peer.Token ||
		(delegated && !validDesktopDelegation(peer, grant)) ||
		(!delegated && (grant.Address != peer.Address || grant.Fingerprint != peer.Fingerprint)) {
		return "", errors.New("无法核实被控端返回的本次授权")
	}
	return grant.String(), nil
}
