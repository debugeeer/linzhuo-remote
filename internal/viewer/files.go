package viewer

import (
	"errors"
	"net/http"
	"path"

	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	inviteHeader    = "X-LanRemote-Invite"
	fileContentType = "application/octet-stream"
)

func uploadFile(w http.ResponseWriter, r *http.Request) {
	stream := r.Header.Get(transfer.StreamHeader) == "1"
	if r.ContentLength < 0 || r.ContentLength > transfer.MaxStreamBytes {
		signaling.Error(w, http.StatusBadRequest, "无法确定文件大小")
		return
	}
	if !stream && (r.ContentLength == 0 || r.ContentLength > transfer.MaxFileBytes) {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "旧版被控端仅支持不超过 512 MiB 的非空文件")
		return
	}
	name, session := r.Header.Get(transfer.NameHeader), r.Header.Get(transfer.SessionHeader)
	parsedName, nameErr := transfer.ParseName(name)
	if nameErr != nil || session == "" || len(session) > 128 || r.Header.Get("Content-Type") != fileContentType {
		signaling.Error(w, http.StatusBadRequest, "文件名或远控会话无效")
		return
	}
	rawRel := r.Header.Get(transfer.RelPathHeader)
	if rawRel != "" {
		relPath, err := transfer.ParseRelPath(rawRel)
		if err != nil || path.Base(relPath) != parsedName {
			signaling.Error(w, http.StatusBadRequest, "文件路径无效")
			return
		}
	}
	invite, err := pairing.Parse(r.Header.Get(inviteHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, track, stop, err := transfer.HTTPStream(r.Context(), w)
	if err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法建立文件传输，请重新连接")
		return
	}
	defer stop()
	body := track(r.Body)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Authority()+transfer.UploadPath, body)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return
	}
	request.ContentLength = r.ContentLength
	if r.ContentLength == 0 {
		request.Body = http.NoBody
	}
	if stream {
		request.Header.Set(transfer.StreamHeader, "1")
	}
	request.Header.Set("Authorization", "Bearer "+invite.Token)
	request.Header.Set("Content-Type", fileContentType)
	request.Header.Set(transfer.SessionHeader, session)
	request.Header.Set(transfer.NameHeader, name)
	if rawRel != "" {
		request.Header.Set(transfer.RelPathHeader, rawRel)
	}
	response, err := peerClient(invite, 0).Do(request)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			signaling.Error(w, http.StatusBadGateway, pairing.ErrFingerprint.Error())
			return
		}
		signaling.Error(w, http.StatusBadGateway, "文件传输中断，请保持远控连接后重试")
		return
	}
	writePeerResponse(w, response)
}
