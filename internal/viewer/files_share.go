package viewer

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

func fileInbox(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Invite  string `json:"invite"`
		Session string `json:"session"`
		Stream  bool   `json:"stream,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil {
		signaling.Error(w, http.StatusBadRequest, "文件列表请求无效")
		return
	}
	response := requestSharedFile(w, r, request.Invite, request.Session, host.FileInboxPath, 8*time.Second, request.Stream)
	if response != nil {
		writePeerResponse(w, response)
	}
}

func downloadFile(w http.ResponseWriter, r *http.Request) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		signaling.Error(w, http.StatusBadRequest, "文件下载请求无效")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		signaling.Error(w, http.StatusBadRequest, "文件下载请求无效")
		return
	}
	id := r.PostForm.Get("id")
	if id == "" || len(id) > 128 {
		signaling.Error(w, http.StatusBadRequest, "共享文件编号无效")
		return
	}
	ctx, track, stop, err := transfer.HTTPStream(r.Context(), w)
	if err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动文件下载")
		return
	}
	defer stop()
	if r.PostForm.Get("stream") == "1" {
		size, err := strconv.ParseInt(r.PostForm.Get("size"), 10, 64)
		req := receiveRequest{
			Invite: r.PostForm.Get("invite"), Session: r.PostForm.Get("session"),
			ID: id, Name: r.PostForm.Get("name"), Size: size,
		}
		if err != nil || !req.valid() {
			signaling.Error(w, http.StatusBadRequest, "文件信息无效")
			return
		}
		source, err := req.open(ctx)
		if err != nil {
			signaling.Error(w, http.StatusBadGateway, err.Error())
			return
		}
		defer source.closeBody()
		// The browser owns the destination. Stream directly through the local
		// proxy and resume an interrupted peer read without buffering the file.
		attachmentHeaders(w, req.Name, req.Size)
		if _, err := io.CopyN(w, track(source), req.Size); err != nil || http.NewResponseController(w).Flush() != nil {
			panic(http.ErrAbortHandler)
		}
		source.closeBody()
		source.confirm()
		return
	}
	response := requestSharedFile(w, r.WithContext(ctx), r.PostForm.Get("invite"), r.PostForm.Get("session"), host.FileDownloadPath+"?id="+url.QueryEscape(id), 0, false)
	if response == nil {
		return
	}
	if response.StatusCode != http.StatusOK {
		writePeerResponse(w, response)
		return
	}
	defer response.Body.Close()
	name, err := transfer.ParseName(response.Header.Get(transfer.NameHeader))
	if err != nil || response.Header.Get("Content-Type") != fileContentType || response.ContentLength < 0 || response.ContentLength > transfer.MaxFileBytes {
		signaling.Error(w, http.StatusBadGateway, "被控端返回的文件信息无效")
		return
	}
	attachmentHeaders(w, name, response.ContentLength)
	if _, err := io.CopyN(w, track(response.Body), response.ContentLength); err != nil {
		panic(http.ErrAbortHandler) // Do not finish an incomplete attachment response.
	}
}

func attachmentHeaders(w http.ResponseWriter, name string, size int64) {
	w.Header().Set("Content-Type", fileContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'")
	w.WriteHeader(http.StatusOK)
}

func requestSharedFile(w http.ResponseWriter, r *http.Request, rawInvite, session, path string, timeout time.Duration, stream bool) *http.Response {
	if session == "" || len(session) > 128 {
		signaling.Error(w, http.StatusBadRequest, "远控会话无效")
		return nil
	}
	invite, err := pairing.Parse(rawInvite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return nil
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://"+invite.Authority()+path, nil)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return nil
	}
	request.Header.Set("Authorization", "Bearer "+invite.Token)
	request.Header.Set(transfer.SessionHeader, session)
	if stream {
		request.Header.Set(transfer.StreamHeader, "1")
	}
	response, err := peerClient(invite, timeout).Do(request)
	if err == nil {
		return response
	}
	if errors.Is(err, pairing.ErrFingerprint) {
		signaling.Error(w, http.StatusBadGateway, pairing.ErrFingerprint.Error())
		return nil
	}
	signaling.Error(w, http.StatusBadGateway, "无法读取共享文件，请保持远控连接后重试")
	return nil
}
