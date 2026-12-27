package viewer

import (
	"errors"
	"net/http"
	"time"

	"lanremote/internal/netrelay"
	"lanremote/internal/signaling"
)

func (d *desktopEndpoints) registerRelay(mux *http.ServeMux, origin string) {
	for _, pattern := range []string{"GET /api/host/relay/status", "POST /api/host/relay/config", "POST /api/host/relay/test", "POST /api/host/relay/verify", "POST /api/host/relay/restore-backup", "POST /api/host/relay/machine", "POST /api/host/relay/favorites"} {
		mux.HandleFunc(pattern, d.authorized(origin, d.relayAction))
	}
}

func (d *desktopEndpoints) relayAction(w http.ResponseWriter, r *http.Request) {
	var s netrelay.Status
	var err error
	var readID uint64
	if r.Method == http.MethodGet && d.reportRelayState != nil {
		d.relayReportMu.Lock()
		d.relayReadID++
		readID = d.relayReadID
		d.relayReportMu.Unlock()
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
	}
	switch r.URL.Path {
	case "/api/host/relay/favorites":
		var req netrelay.FavoriteEdit
		if signaling.ReadJSON(w, r, &req) != nil || len(req.ID) > 64 ||
			(req.Action != "add" && req.Action != "remove" && req.Action != "up" && req.Action != "down") {
			signaling.Error(w, http.StatusBadRequest, "请检查收藏操作")
			return
		}
		s, err = d.host.EditRelayFavorites(r.Context(), req)
	case "/api/host/relay/restore-backup":
		var req *struct{}
		if signaling.ReadJSON(w, r, &req) != nil || req == nil {
			signaling.Error(w, http.StatusBadRequest, "只能恢复当前用户的本机备份")
			return
		}
		s, err = d.host.RelayMaintenance(r.Context(), "restore", "")
	case "/api/host/relay/machine":
		var req struct {
			Action   string `json:"action"`
			Endpoint string `json:"endpoint"`
		}
		if signaling.ReadJSON(w, r, &req) != nil || (req.Action != "sync" && req.Action != "clear" && req.Action != "follow" && req.Action != "unfollow") || req.Endpoint == "" || len(req.Endpoint) > 24 {
			signaling.Error(w, http.StatusBadRequest, "请确认机器级代理操作和地址")
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(115 * time.Second))
		s, err = d.host.RelayMaintenance(r.Context(), req.Action, req.Endpoint)
	case "/api/host/relay/verify":
		var req *struct{}
		if signaling.ReadJSON(w, r, &req) != nil || req == nil {
			signaling.Error(w, http.StatusBadRequest, "验证仅使用当前已接入的代理")
			return
		}
		s, err = d.host.VerifyRelay(r.Context())
	case "/api/host/relay/config":
		var c struct {
			netrelay.Config
			Token    string `json:"confirmation"`
			Adoption bool   `json:"adopt"`
			Retry    bool   `json:"reclaim"`
			Favorite string `json:"favoriteId"`
			Previous string `json:"replace"`
		}
		if signaling.ReadJSON(w, r, &c) != nil || c.Validate() != nil || len(c.Token) > 128 ||
			len(c.Favorite) > 64 || len(c.Previous) > 24 ||
			(c.Mode != "client" && (c.Token != "" || c.Retry || c.Adoption || c.Favorite != "" || c.Previous != "")) ||
			(c.Retry && (c.Token != "" || c.Favorite != "" || c.Previous != "")) || (c.Token != "" && c.Previous != "") {
			signaling.Error(w, http.StatusBadRequest, "请检查网络出口配置")
			return
		}
		c.Config.Confirmation = c.Token
		c.Config.Adopt = c.Adoption
		c.Config.Reclaim = c.Retry
		c.Config.FavoriteID, c.Config.Replace = c.Favorite, c.Previous
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(110 * time.Second))
		s, err = d.host.Relay(r.Context(), &c.Config)
		var conflict *netrelay.ProxyConflict
		if errors.As(err, &conflict) {
			d.publishRelayState(0, nil)
			signaling.JSON(w, http.StatusConflict, map[string]any{
				"error": conflict.Error(), "confirmation": conflict.Token, "adoption": conflict.Adoption,
			})
			return
		}
	case "/api/host/relay/test":
		var req struct {
			DeviceID string `json:"deviceId"`
			Host     string `json:"host"`
			Port     uint16 `json:"port"`
		}
		if signaling.ReadJSON(w, r, &req) != nil {
			signaling.Error(w, http.StatusBadRequest, "请检查代理主机和端口")
			return
		}
		c := netrelay.Config{Mode: "client", System: true, Host: req.Host, Port: req.Port, DeviceID: req.DeviceID}
		if err := c.Validate(); err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		s, err = d.host.TestRelay(r.Context(), c)
	default:
		s, err = d.host.Relay(r.Context(), nil)
	}
	if r.Method == http.MethodPost || (err != nil && readID != 0) {
		d.publishRelayState(readID, nil)
	}
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, s)
	if r.Method == http.MethodGet && d.reportRelay != nil {
		d.reportRelay(true)
	}
	if readID != 0 {
		d.publishRelayState(readID, &s)
	}
}

// A slow GET must never republish an earlier result after a newer read or POST.
// Keep the lock out of HTTP writes, network checks and system proxy operations.
func (d *desktopEndpoints) publishRelayState(readID uint64, s *netrelay.Status) {
	if d.reportRelayState == nil {
		return
	}
	d.relayReportMu.Lock()
	defer d.relayReportMu.Unlock()
	if readID == 0 {
		d.relayReadID++
	} else if readID != d.relayReadID {
		return
	}
	if s == nil {
		d.reportRelayState("", "", false)
		return
	}
	state := "off"
	if s.Config.Mode == "client" {
		switch {
		case s.Paused:
			state = "paused"
		case s.Online:
			state = "online"
		default:
			state = "offline"
		}
	}
	verification := s.Verification
	if verification != "ok" && verification != "failed" {
		verification = "untested"
	}
	d.reportRelayState(state, verification, len(s.ProxyApps) > 0)
}
