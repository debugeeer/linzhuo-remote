package host

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	ClipboardGrantPath  = "/files/clipboard/grant"
	ClipboardStreamPath = "/files/clipboard/stream"
	clipboardGrantTTL   = 45 * time.Second
)

// Each session owns its grant. Once claimed, only cancel remains usable.
type clipboardStreamGrant struct {
	key           string
	local, target netip.Addr
	batch         *clipboardCopiedBatch
	generation    uint64
	expires       time.Time
	cancel        context.CancelFunc
}

func (h *host) clipboardStreamPeer(local, target netip.Addr) bool {
	if !local.IsPrivate() || !target.IsPrivate() || local == target || target.Zone() != "" {
		return false
	}
	if direct := h.options.isDirectLAN; direct != nil {
		return direct(local, target)
	}
	// A second address on this machine is not a remote device.
	for _, nic := range netinfo.Interfaces() {
		if nic.Addr.Unmap() == target {
			return false
		}
	}
	return netinfo.IsDirectLANPeer(local, target)
}

func (s *session) grantClipboardStream(req transfer.DirectClipboardGrantRequest, local, target netip.Addr) string {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	store := &s.clipFiles
	store.mu.Lock()
	defer store.mu.Unlock()
	batch := store.copied
	if s.ctx.Err() != nil || batch == nil || batch.id != req.FileBatch || len(batch.manifest) != req.ExpectedCount ||
		(store.direct != nil && store.direct.cancel != nil) {
		return ""
	}
	for _, item := range batch.manifest {
		if item.RelPath != "" || item.IsDir {
			return ""
		}
	}
	store.direct = &clipboardStreamGrant{
		key: rand.Text(), local: local, target: target, batch: batch,
		generation: s.clipCopyGeneration, expires: time.Now().Add(clipboardGrantTTL),
	}
	return store.direct.key
}

func (h *host) clipboardGrant(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		signaling.Error(w, http.StatusMethodNotAllowed, "直传授权仅支持 POST 请求")
		return
	}
	s := h.clipboardSession(w, r, "请在当前远控会话中授权文件直传")
	if s == nil || !requireShareConnection(w, s) {
		return
	}
	var req transfer.DirectClipboardGrantRequest
	if signaling.ReadJSON(w, r, &req) != nil || !validClipboardID(req.FileBatch) ||
		req.ExpectedCount < 1 || req.ExpectedCount > transfer.MaxClipboardEntries {
		signaling.Error(w, http.StatusBadRequest, "直传文件批次无效")
		return
	}
	local := requestLocalAddress(r).Addr()
	target, err := netip.ParseAddr(req.TargetIP)
	target = target.Unmap()
	if err != nil || !h.options.approvals || (h.options.NetworkScope == pairing.ScopeCustom && !pairing.IsAllowedPeer(target, h.options.AllowedCIDRs)) ||
		!h.clipboardStreamPeer(local, target) {
		signaling.Error(w, http.StatusForbidden, "仅支持同一局域网内不同设备之间直传")
		return
	}
	key := s.grantClipboardStream(req, local, target)
	if key == "" {
		signaling.Error(w, http.StatusConflict, "这批剪贴板文件已变化或正在直传，请稍后重新复制")
		return
	}
	signaling.JSON(w, http.StatusOK, transfer.DirectClipboardGrant{Grant: key})
}

func (s *session) claimClipboardStream(key string, local, peer netip.Addr, cancel context.CancelFunc) *clipboardStreamGrant {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	store := &s.clipFiles
	store.mu.Lock()
	defer store.mu.Unlock()
	g := store.direct
	if s.ctx.Err() != nil || g == nil || g.key == "" || g.cancel != nil || g.batch != store.copied || g.generation != s.clipCopyGeneration ||
		g.local != local || g.target != peer || !time.Now().Before(g.expires) || !tokenEqual(key, g.key) {
		return nil
	}
	g.key, g.cancel = "", cancel
	return g
}

func (s *clipboardFileStore) finishClipboardStream(g *clipboardStreamGrant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.direct == g {
		s.direct = nil
	}
}

func (h *host) clipboardStream(w http.ResponseWriter, r *http.Request) {
	peer, ok := localRequester(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	key, bearerAuth := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	const denied = "文件直传授权无效或已过期，请重新复制"
	if r.Method != http.MethodGet || s == nil || !h.options.approvals || !bearerAuth || key == "" || len(r.Header.Values("Authorization")) != 1 ||
		len(r.Header.Values(transfer.SessionHeader)) != 0 || r.URL.RawQuery != "" || r.ContentLength != 0 {
		signaling.Error(w, http.StatusUnauthorized, denied)
		return
	}
	local := requestLocalAddress(r).Addr()
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	g := s.claimClipboardStream(key, local, peer, cancel)
	if g == nil {
		signaling.Error(w, http.StatusUnauthorized, denied)
		return
	}
	defer s.clipFiles.finishClipboardStream(g)
	if !h.clipboardStreamPeer(local, peer) {
		signaling.Error(w, http.StatusForbidden, "直传设备的局域网连接已变化")
		return
	}
	stopRequest := context.AfterFunc(r.Context(), cancel)
	defer stopRequest()

	// Replace the signaling server's short deadline with an inactivity timer.
	// The grant TTL limits when a stream can start, not its duration.
	controller := http.NewResponseController(w)
	if controller.SetWriteDeadline(time.Time{}) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动剪贴板文件直传")
		return
	}
	streamCtx, track, stop := transfer.WithActivityTimeout(ctx)
	defer stop()
	defer interruptFileIO(streamCtx, controller.SetWriteDeadline)()
	items, err := s.clipFiles.copiedManifest(streamCtx, g.batch.id)
	if err != nil || len(items) == 0 || streamCtx.Err() != nil {
		signaling.Error(w, http.StatusConflict, "无法读取来源设备文件清单，请重新复制")
		return
	}
	w.Header().Set("Content-Type", transfer.DirectClipboardContentType)
	w.Header().Set("Cache-Control", "no-store")
	// Once the manifest starts, an ordinary return could turn a short body
	// into a clean EOF. Abort the HTTP stream on every subsequent failure.
	if transfer.WriteDirectClipboardManifest(w, items) != nil {
		panic(http.ErrAbortHandler)
	}
	for _, item := range items {
		entry, found := g.batch.files[item.ID]
		if !found || streamCtx.Err() != nil {
			panic(http.ErrAbortHandler)
		}
		reader, err := entry.Open(streamCtx, nil)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		_, err = io.CopyN(w, track(reader), item.ContentLength())
		if closeErr := reader.Close(); err != nil || closeErr != nil || streamCtx.Err() != nil {
			panic(http.ErrAbortHandler)
		}
	}
}
