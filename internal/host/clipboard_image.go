package host

import (
	"crypto/rand"
	"io"
	"mime"
	"net/http"
	"strconv"
	"sync"
	"time"

	"lanremote/internal/input"
	"lanremote/internal/signaling"
)

const ClipboardImagePath = "/files/clipboard/image"

type clipboardImageEntry struct {
	id  string
	png []byte
}

type clipboardImageStore struct {
	mu     sync.Mutex
	copied *clipboardImageEntry
	pasted *clipboardImageEntry
}

func (s *clipboardImageStore) setCopied(png []byte) (string, int) {
	if len(png) == 0 {
		return "", 0
	}
	id := rand.Text()
	s.mu.Lock()
	s.copied = &clipboardImageEntry{id: id, png: png}
	s.mu.Unlock()
	return id, len(png)
}

func (s *clipboardImageStore) getCopied(id string) ([]byte, bool) {
	if id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.copied == nil || s.copied.id != id {
		return nil, false
	}
	return s.copied.png, true
}

func (s *clipboardImageStore) setPasted(png []byte) (string, int) {
	id := rand.Text()
	s.mu.Lock()
	s.pasted = &clipboardImageEntry{id: id, png: png}
	s.mu.Unlock()
	return id, len(png)
}

func (s *clipboardImageStore) takePasted(id string) ([]byte, bool) {
	if id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pasted == nil || s.pasted.id != id {
		return nil, false
	}
	data := s.pasted.png
	s.pasted = nil
	return data, true
}

func (s *clipboardImageStore) clear() {
	s.mu.Lock()
	s.copied = nil
	s.pasted = nil
	s.mu.Unlock()
}

func (h *host) clipboardImageUpload(w http.ResponseWriter, r *http.Request) {
	s := h.clipboardSession(w, r, "请在当前远控会话中粘贴截图")
	if s == nil {
		return
	}
	select {
	case <-s.connected:
	default:
		signaling.Error(w, http.StatusConflict, "请等待远控连接建立后再粘贴截图")
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "image/png" {
		signaling.Error(w, http.StatusUnsupportedMediaType, "剪贴板图片格式无效")
		return
	}
	if r.ContentLength > input.MaxClipboardImageBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "剪贴板图片超过 20 MiB 上限")
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(20 * time.Second))
	_ = controller.SetWriteDeadline(time.Now().Add(20 * time.Second))

	raw, err := io.ReadAll(io.LimitReader(r.Body, input.MaxClipboardImageBytes+1))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "读取剪贴板图片失败")
		return
	}
	if len(raw) > input.MaxClipboardImageBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "剪贴板图片超过 20 MiB 上限")
		return
	}
	if err := input.ValidateClipboardPNG(raw); err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	id, n := s.clipImages.setPasted(raw)
	if h.logger != nil {
		h.logger.Printf("[clipboard] 收到待粘贴截图 bytes=%d", n)
	}
	signaling.JSON(w, http.StatusOK, struct {
		ImageID string `json:"imageId"`
		Bytes   int    `json:"bytes"`
	}{ImageID: id, Bytes: n})
}

func (h *host) clipboardImageDownload(w http.ResponseWriter, r *http.Request) {
	s := h.clipboardSession(w, r, "请在当前远控会话中复制截图")
	if s == nil {
		return
	}
	id := r.URL.Query().Get("id")
	if !validClipboardID(id) {
		signaling.Error(w, http.StatusBadRequest, "剪贴板图片编号无效")
		return
	}
	raw, ok := s.clipImages.getCopied(id)
	if !ok {
		signaling.Error(w, http.StatusNotFound, "剪贴板截图已过期，请重新截图")
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(20 * time.Second))
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
