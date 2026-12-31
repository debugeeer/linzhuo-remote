package viewer

import (
	"context"
	"net/http"
	"time"

	"lanremote/internal/signaling"
)

func (d *desktopEndpoints) handleWebShareStatus(w http.ResponseWriter, _ *http.Request) {
	signaling.JSON(w, http.StatusOK, d.host.WebShareStatus())
}

func (d *desktopEndpoints) handleWebShareStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode       string `json:"mode"`
		AllowInput bool   `json:"allowInput"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "浏览器直连参数无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	status, err := d.host.StartWebShare(ctx, req.Mode, req.AllowInput)
	if err != nil {
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, status)
}

func (d *desktopEndpoints) handleWebShareStop(w http.ResponseWriter, r *http.Request) {
	var payload *struct{}
	if err := signaling.ReadJSON(w, r, &payload); err != nil || payload == nil {
		signaling.Error(w, http.StatusBadRequest, "请求内容无效")
		return
	}
	signaling.JSON(w, http.StatusOK, d.host.StopWebShare())
}
