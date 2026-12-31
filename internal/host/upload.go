package host

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"

	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

func (h *host) upload(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	session := h.active
	h.mu.Unlock()
	if session == nil || session.source != source || session.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), session.token) {
		signaling.Error(w, http.StatusUnauthorized, "请在当前远控会话中发送文件")
		return
	}
	select {
	case <-session.connected:
	default:
		signaling.Error(w, http.StatusConflict, "请等待远控连接建立后再发送文件")
		return
	}
	if !h.allowFiles() {
		signaling.Error(w, http.StatusForbidden, "被控端已关闭文件传输")
		return
	}
	if r.ContentLength < 0 || r.ContentLength > transfer.MaxStreamBytes {
		signaling.Error(w, http.StatusBadRequest, "无法确定文件大小")
		return
	}
	if r.ContentLength > transfer.MaxFileBytes && r.Header.Get(transfer.StreamHeader) != "1" {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "请升级主控端以发送超过 512 MiB 的文件")
		return
	}
	contentType, _, typeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typeErr != nil || contentType != "application/octet-stream" {
		signaling.Error(w, http.StatusUnsupportedMediaType, "文件传输请求格式无效")
		return
	}
	name, err := transfer.ParseName(r.Header.Get(transfer.NameHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var relPath string
	if rawRel := r.Header.Get(transfer.RelPathHeader); rawRel != "" {
		relPath, err = transfer.ParseRelPath(rawRel)
		if err != nil || path.Base(relPath) != name {
			signaling.Error(w, http.StatusBadRequest, "文件路径无效")
			return
		}
	}
	if !session.uploadMu.TryLock() {
		signaling.Error(w, http.StatusConflict, "当前已有文件正在传输")
		return
	}
	defer session.uploadMu.Unlock()
	if session.ctx.Err() != nil {
		signaling.Error(w, http.StatusConflict, "远控会话已断开，文件未保存")
		return
	}
	parent, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(session.ctx, cancel)()
	ctx, track, stop, err := transfer.HTTPStream(parent, w)
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法启动文件传输")
		return
	}
	defer stop()

	downloads := h.options.downloads
	if downloads == "" {
		downloads, err = resolveMCPDownloadsDirFunc(h.options.serviceMode)
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法打开被控设备的下载文件夹")
			return
		}
	}
	var result transfer.Result
	if relPath != "" {
		result, err = transfer.ReceiveRel(ctx, downloads, relPath, track(r.Body), r.ContentLength)
	} else {
		result, err = transfer.Receive(ctx, downloads, name, track(r.Body), r.ContentLength)
	}
	if err != nil {
		switch {
		case errors.Is(err, transfer.ErrInsufficientSpace):
			signaling.Error(w, http.StatusInsufficientStorage, err.Error())
		case ctx.Err() != nil:
			signaling.Error(w, http.StatusConflict, "文件传输已取消，文件未保存")
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			signaling.Error(w, http.StatusBadRequest, "文件传输未完成，文件未保存")
		default:
			signaling.Error(w, http.StatusInternalServerError, "无法保存文件。请检查下载文件夹权限和剩余空间。")
		}
		return
	}
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "file",
		Peer:    source.String(),
		Action:  "file_upload",
		Outcome: "ok",
		Detail:  result.Name,
	})
	signaling.JSON(w, http.StatusOK, result)
}
