//go:build relaytrial

package host

import (
	"context"
	"lanremote/internal/diag"
	"lanremote/internal/signaling"
	"lanremote/internal/update"
	"net/http"
	"strings"
	"time"
)

func (h *host) registerTrialChecks(routes *http.ServeMux) {
	if h.options.serviceMode && !h.options.restrictedHost && strings.HasPrefix(update.BuildID, "trial-") {
		routes.HandleFunc("GET /trial/check/{kind}", h.trialCheck)
	}
}

var trialBusy = make(chan struct{}, 1)

func (h *host) trialCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := localRequester(w, r); !ok {
		return
	}
	policy := h.options.policy.read()
	if policy.DenyLogs {
		signaling.Error(w, 403, "机主已关闭此项管理权限")
		return
	}
	// Ordinary LAN log access does not grant access to trial checks.
	if !tokenEqual(bearer(r), h.invite.Token) && !(policy.Mode != "strict" && h.options.remembered != "" && requestDeviceFingerprint(r) != "" && h.options.remembered.contains(requestDeviceFingerprint(r))) {
		signaling.Error(w, 401, "请使用配对凭据")
		return
	}
	kind := r.PathValue("kind")
	if r.Method != "GET" || r.ContentLength != 0 || r.URL.RawQuery != "" || (kind != "version" && kind != "proxy") {
		signaling.Error(w, 400, "不支持的检查")
		return
	}
	select {
	case trialBusy <- struct{}{}:
		defer func() { <-trialBusy }()
	default:
		signaling.Error(w, 429, "检查进行中")
		return
	}
	c, _ := diag.ReadConsole(update.BuildVersion, update.BuildID)
	result := map[string]any{"version": update.BuildVersion, "desktop": c.ImageVersion, "state": c.State}
	if kind == "proxy" {
		if c.State != "candidate" || c.ImageVersion != update.BuildVersion+".0" {
			signaling.Error(w, 409, "当前桌面不可用")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
		defer cancel()
		checks := diag.RequestTrialChecks(ctx, c.PID, update.BuildVersion, update.BuildID)
		if checks == nil {
			signaling.Error(w, 503, "未收到当前桌面回执")
			return
		}
		result["checks"] = checks
	}
	signaling.JSON(w, 200, result)
}
