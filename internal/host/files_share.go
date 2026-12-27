package host

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	FileInboxPath    = "/files/inbox"
	FileDownloadPath = "/files/download"
	sharedMediaType  = "application/octet-stream"
)

type sharedFileInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type sharedFile struct {
	info        sharedFileInfo
	file        *os.File
	stopCleanup func() bool
	offered     bool
}

type fileShare struct {
	mu          sync.Mutex
	pending     []*sharedFile
	staging     bool
	downloading bool
	stream      bool
	lastAck     string
}

type sharedFileResponse struct {
	File  *sharedFileInfo `json:"file,omitempty"`
	Count int             `json:"count,omitempty"`
}

// ShareFile stages only the bytes explicitly selected on the target desktop.
// Its route is guarded by the loopback desktop capability.
func (d *Desktop) ShareFile(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	var h *host
	if d.run != nil && d.run.ctx.Err() == nil {
		h = d.run.host
	}
	d.mu.Unlock()
	if h == nil {
		signaling.Error(w, http.StatusConflict, "请在远控连接建立后再分享文件")
		return
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if !requireShareConnection(w, s) {
		return
	}
	if !h.allowFiles() {
		signaling.Error(w, http.StatusForbidden, "本机已关闭文件传输")
		return
	}
	if s.id != r.Header.Get(transfer.SessionHeader) {
		signaling.Error(w, http.StatusConflict, "主控会话已变更，请重新选择文件")
		return
	}
	if r.ContentLength < 0 || r.ContentLength > transfer.MaxStreamBytes {
		signaling.Error(w, http.StatusLengthRequired, "无法确定所选文件的大小")
		return
	}
	if r.ContentLength > transfer.MaxFileBytes && !s.shared.canStream() {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "主控端尚未启用大文件接收，请连接新版桌面主控后重试")
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != sharedMediaType {
		signaling.Error(w, http.StatusUnsupportedMediaType, "文件分享请求格式无效")
		return
	}
	name, err := transfer.ParseName(r.Header.Get(transfer.NameHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.shared.beginStage() {
		signaling.Error(w, http.StatusConflict, "发送队列已满或正在准备其他文件，请稍后重试")
		return
	}
	defer s.shared.endStage()
	parent, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	ctx, track, stop, err := transfer.HTTPStream(parent, w)
	if err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动文件分享")
		return
	}
	defer stop()
	file, err := s.shared.stage(s.ctx, ctx, name, track(r.Body), r.ContentLength)
	if err != nil {
		switch {
		case errors.Is(err, transfer.ErrInsufficientSpace):
			signaling.Error(w, http.StatusInsufficientStorage, err.Error())
		case s.ctx.Err() != nil || r.Context().Err() != nil:
			signaling.Error(w, http.StatusConflict, "远控会话或分享已取消")
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			signaling.Error(w, http.StatusBadRequest, "文件分享未完成，请重新选择")
		default:
			signaling.Error(w, http.StatusInternalServerError, "无法暂存文件，请检查磁盘空间后重试")
		}
		return
	}
	s.notifyFileInbox()
	signaling.JSON(w, http.StatusOK, sharedFileResponse{File: &file})
}

// The control channel only invalidates the current view. File metadata and
// every byte still require a separately authenticated, session-bound request.
func (s *session) notifyFileInbox() {
	if ch := s.controlDC.Load(); ch != nil {
		_ = ch.SendText(`{"type":"file-inbox-changed"}`)
	}
}

func (h *host) fileInbox(w http.ResponseWriter, r *http.Request) {
	s := h.shareSession(w, r)
	if s != nil {
		signaling.JSON(w, http.StatusOK, s.shared.info(r.Header.Get(transfer.StreamHeader) == "1"))
	}
}

func (h *host) fileDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		signaling.Error(w, http.StatusMethodNotAllowed, "文件下载须使用 GET")
		return
	}
	s := h.shareSession(w, r)
	if s == nil {
		return
	}
	file := s.shared.beginDownload(r.URL.Query().Get("id"))
	if file == nil {
		signaling.Error(w, http.StatusConflict, "共享文件已下载、失效或正在传输")
		return
	}
	stream := r.Header.Get(transfer.StreamHeader) == "1"
	sent := false
	defer func() {
		// A streaming receiver confirms only after publishing the complete file.
		// Keep the same immutable snapshot for an interrupted range request.
		s.shared.endDownload(file, sent && !stream, sent && stream)
		if !stream {
			s.notifyFileInbox()
		}
	}()
	offset, err := downloadOffset(r.Header.Get("Range"), file.info.Size)
	if err != nil || (!stream && offset != 0) {
		signaling.Error(w, http.StatusRequestedRangeNotSatisfiable, "文件续传位置无效")
		return
	}
	controller := http.NewResponseController(w)
	parent, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	_, track, stop, err := transfer.HTTPStream(parent, w)
	if err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动文件下载")
		return
	}
	defer stop()
	if !requireShareConnection(w, s) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", sharedMediaType)
	remaining := file.info.Size - offset
	w.Header().Set("Content-Length", strconv.FormatInt(remaining, 10))
	w.Header().Set(transfer.NameHeader, url.PathEscape(file.info.Name))
	w.Header().Set("ETag", strconv.Quote(file.info.ID))
	if offset > 0 {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, file.info.Size-1, file.info.Size))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_, err = io.CopyN(w, track(io.NewSectionReader(file.file, offset, remaining)), remaining)
	if err == nil {
		err = controller.Flush()
	}
	sent = err == nil && s.ctx.Err() == nil && (stream || r.Context().Err() == nil)
}

func downloadOffset(raw string, size int64) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(raw, "bytes="), "-"), 10, 64)
	if err != nil || n <= 0 || n >= size || raw != fmt.Sprintf("bytes=%d-", n) {
		return 0, errors.New("invalid range")
	}
	return n, nil
}

func (h *host) confirmFileDownload(w http.ResponseWriter, r *http.Request) {
	s := h.shareSession(w, r)
	if s == nil {
		return
	}
	if !s.shared.confirm(r.URL.Query().Get("id")) {
		signaling.Error(w, http.StatusConflict, "文件已移除或仍在传输")
		return
	}
	s.notifyFileInbox()
	w.WriteHeader(http.StatusNoContent)
}

func (h *host) shareSession(w http.ResponseWriter, r *http.Request) *session {
	source, ok := localRequester(w, r)
	if !ok {
		return nil
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if s == nil || s.source != source || s.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), s.token) {
		signaling.Error(w, http.StatusUnauthorized, "请在当前远控会话中接收文件")
		return nil
	}
	if !requireShareConnection(w, s) {
		return nil
	}
	if !h.allowFiles() {
		signaling.Error(w, http.StatusForbidden, "被控端已关闭文件传输")
		return nil
	}
	return s
}

func requireShareConnection(w http.ResponseWriter, s *session) bool {
	if s != nil && s.ctx.Err() == nil {
		select {
		case <-s.connected:
			return true
		default:
		}
	}
	signaling.Error(w, http.StatusConflict, "请在远控连接建立后再传输文件")
	return false
}

func interruptFileIO(ctx context.Context, setDeadline func(time.Time) error) func() {
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = setDeadline(time.Now())
	})
	return func() {
		if !stop() {
			<-interrupted
		}
	}
}

func (s *fileShare) beginStage() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) >= 16 || s.staging {
		return false
	}
	s.staging = true
	return true
}

func (s *fileShare) endStage() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staging = false
}

func (s *fileShare) stage(session, request context.Context, name string, body io.Reader, size int64) (sharedFileInfo, error) {
	if err := errors.Join(session.Err(), request.Err()); err != nil {
		return sharedFileInfo{}, err
	}
	if err := transfer.EnsureFreeSpace(os.TempDir(), size); err != nil {
		return sharedFileInfo{}, err
	}
	file, err := os.CreateTemp("", "lanremote-share-*.part")
	if err != nil {
		return sharedFileInfo{}, err
	}
	entry := &sharedFile{info: sharedFileInfo{ID: rand.Text(), Name: name, Size: size}, file: file}
	keep := false
	defer func() {
		if !keep {
			entry.remove()
		}
	}()
	if _, err := io.CopyN(file, body, size); err != nil {
		return sharedFileInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(session.Err(), request.Err()); err != nil {
		return sharedFileInfo{}, err
	}
	s.pending = append(s.pending, entry)
	entry.stopCleanup = context.AfterFunc(session, func() { s.endDownload(entry, true, false) })
	keep = true
	return entry.info, nil
}

func (s *fileShare) canStream() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream
}

func (s *fileShare) info(stream bool) sharedFileResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stream = stream
	if len(s.pending) == 0 || (!stream && s.downloading) {
		return sharedFileResponse{}
	}
	info := s.pending[0].info
	return sharedFileResponse{File: &info, Count: len(s.pending)}
}

func (s *fileShare) beginDownload(id string) *sharedFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 || s.pending[0].info.ID != id || s.downloading {
		return nil
	}
	s.downloading = true
	return s.pending[0]
}

// An acknowledgement may be repeated if the first response was lost.
// Never let it remove the next file or an item still waiting to be sent.
func (s *fileShare) confirm(id string) bool {
	s.mu.Lock()
	if id != "" && id == s.lastAck {
		s.mu.Unlock()
		return true
	}
	if len(s.pending) == 0 || s.downloading || s.pending[0].info.ID != id || !s.pending[0].offered {
		s.mu.Unlock()
		return false
	}
	file := s.pending[0]
	s.pending = slices.Delete(s.pending, 0, 1)
	s.lastAck = id
	s.mu.Unlock()
	file.stopCleanup()
	file.remove()
	return true
}

func (s *fileShare) endDownload(file *sharedFile, remove, offered bool) {
	s.mu.Lock()
	for i, item := range s.pending {
		if item != file {
			continue
		}
		if i == 0 {
			s.downloading = false
		}
		file.offered = file.offered || offered
		if remove {
			s.pending = slices.Delete(s.pending, i, i+1)
		}
		s.mu.Unlock()
		if remove {
			file.stopCleanup()
			file.remove()
		}
		return
	}
	s.mu.Unlock()
}

func (f *sharedFile) remove() {
	_ = f.file.Close()
	_ = os.Remove(f.file.Name())
}
