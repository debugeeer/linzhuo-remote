package host

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const ClipboardDirectPath = "/files/clipboard/direct"

// The controller can only request a pull from a different machine on the
// listener's physical subnet. Bind the outbound socket to that same interface.
func (h *host) allowDirectClipboardSource(local netip.Addr, source pairing.Invite) bool {
	peer := source.Address.Addr()
	if !h.options.approvals || peer.Is4In6() || peer == h.invite.Address.Addr() || source.Fingerprint == h.invite.Fingerprint ||
		(h.options.NetworkScope == pairing.ScopeCustom && !pairing.IsAllowedPeer(peer, h.options.AllowedCIDRs)) {
		return false
	}
	return h.clipboardStreamPeer(local, peer)
}

func (h *host) clipboardDirect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		signaling.Error(w, http.StatusMethodNotAllowed, "直传接收仅支持 POST 请求")
		return
	}
	s := h.clipboardSession(w, r, "请在当前远控会话中粘贴文件")
	if s == nil || !requireShareConnection(w, s) {
		return
	}
	var req transfer.DirectClipboardRequest
	if signaling.ReadJSON(w, r, &req) != nil || req.FullSpeed == nil || req.ExpectedCount <= 0 ||
		req.ExpectedCount > transfer.MaxClipboardEntries || !validClipboardID(req.Grant) ||
		tokenEqual(req.Grant, s.token) || tokenEqual(req.Grant, s.id) || tokenEqual(req.Grant, h.invite.Token) {
		signaling.Error(w, http.StatusBadRequest, "直传请求无效，请重新复制并选择传输速度")
		return
	}
	source, err := diag.PeerInvite(req.SourceAddress, req.SourceFingerprint)
	local := requestLocalAddress(r).Addr()
	if err != nil || !h.allowDirectClipboardSource(local, source) {
		signaling.Error(w, http.StatusForbidden, "请确认来源设备与目标设备在同一局域网内并可直接连接")
		return
	}
	s.receiveDirectClipboard(w, r, local, source, req)
}

// Only the handler writes the progress stream. The receiver owns the staging
// area until it exits. Keep the controller informed even while the source is
// scanning a large tree or the connection is being paced.
func (s *session) receiveDirectClipboard(w http.ResponseWriter, r *http.Request, local netip.Addr, source pairing.Invite, req transfer.DirectClipboardRequest) {
	controller := http.NewResponseController(w)
	if controller.SetReadDeadline(time.Time{}) != nil || controller.SetWriteDeadline(time.Time{}) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动剪贴板文件直传")
		return
	}
	batch, err := s.clipFiles.beginPasteUpload(s.ctx, rand.Text())
	if err != nil {
		signaling.Error(w, http.StatusConflict, "另一次剪贴板文件传输正在进行")
		return
	}
	published, delivered := false, false
	progress := transfer.ClipboardProgress{Scanning: true, Total: req.ExpectedCount}
	if s.host != nil && s.host.logger != nil {
		started := time.Now()
		s.host.logger.Printf("[clipboard-direct] 目标设备开始接收 fullSpeed=%t items=%d", *req.FullSpeed, req.ExpectedCount)
		defer func() {
			status := "失败"
			if delivered {
				status = "完成"
			}
			s.host.logger.Printf("[clipboard-direct] 目标设备接收%s bytes=%d elapsed=%s", status, progress.Bytes, time.Since(started).Round(time.Millisecond))
		}()
	}
	defer func() {
		if !delivered {
			s.clipFiles.discardPastedBatch(batch.id)
			if !published {
				// While uploading, discardPastedBatch only cancels the writer.
				batch.discard()
			}
		}
	}()
	ctx, track, stop := transfer.WithActivityTimeout(batch.ctx)
	defer stop()
	defer context.AfterFunc(r.Context(), stop)()

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	send := func(value any) bool {
		return controller.SetWriteDeadline(time.Now().Add(20*time.Second)) == nil &&
			encoder.Encode(value) == nil && controller.Flush() == nil
	}
	if !send(progress) {
		return
	}
	updates := make(chan transfer.ClipboardProgress)
	done := make(chan error, 1)
	go func() {
		done <- s.pullDirectClipboard(ctx, batch, local, source, req, track, func(p transfer.ClipboardProgress) error {
			select {
			case updates <- p:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	heartbeat := time.NewTicker(2 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case progress = <-updates:
		case <-heartbeat.C:
		case err := <-done:
			if err == nil && ctx.Err() == nil && r.Context().Err() == nil {
				published = s.clipFiles.publishDirectBatch(batch)
			}
			if !published {
				send(transfer.ClipboardBatchResult{Done: true, Error: directClipboardError(err)})
				return
			}
			// The controller may close its HTTP response immediately after
			// reading done. A successful flush hands the batch to the session.
			delivered = send(transfer.ClipboardBatchResult{Done: true, Batch: batch.id, Count: progress.Total,
				Folders: progress.Folders, FilesTotal: progress.FilesTotal}) && s.ctx.Err() == nil
			return
		}
		if !send(progress) {
			stop()
			<-done
			return
		}
	}
}

func (store *clipboardFileStore) publishDirectBatch(batch *clipboardPasteBatch) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.pasting != batch || batch.ctx.Err() != nil {
		return false
	}
	batch.count = len(batch.paths)
	batch.uploading = false
	return true
}

var (
	errDirectClipboardRead = errors.New("设备间直传数据不完整，请重新复制")
	errDirectGrantExpired  = errors.New("来源设备的直传授权已失效，请重新复制")
	errDirectSourceScan    = errors.New("来源设备无法读取文件清单，请检查文件和访问权限后重新复制")
	errDirectSourceLAN     = errors.New("来源设备的局域网连接已变化，请重新连接后再复制")
)

// Never relay text returned by a peer, transport errors, or local paths.
func directClipboardError(err error) string {
	switch {
	case errors.Is(err, transfer.ErrInsufficientSpace):
		return "目标设备磁盘空间不足，请清理后重新复制"
	case errors.Is(err, pairing.ErrFingerprint):
		return "来源设备身份验证失败，请重新连接后再复制"
	case err == errDirectGrantExpired, err == errDirectSourceScan, err == errDirectSourceLAN, err == errDirectClipboardRead:
		return err.Error()
	default:
		return "设备间直传未完成，请检查连接和磁盘空间后重新复制"
	}
}

func (s *session) pullDirectClipboard(ctx context.Context, batch *clipboardPasteBatch, local netip.Addr, source pairing.Invite, req transfer.DirectClipboardRequest, track func(io.Reader) io.Reader, report func(transfer.ClipboardProgress) error) error {
	dialer := net.Dialer{Timeout: 5 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(local, 0))}
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dialer.DialContext(ctx, network, address)
				if tcp, ok := conn.(*net.TCPConn); ok && !*req.FullSpeed {
					_ = tcp.SetReadBuffer(32 << 10)
				}
				return conn, err
			},
			TLSClientConfig:       source.TLSConfig(),
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: transfer.Timeout,
			DisableKeepAlives:     true,
			DisableCompression:    true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// Construct a fresh request so the controller's pairing and session
	// credentials cannot reach the source, including through redirects.
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+source.Authority()+ClipboardStreamPath, nil)
	if err != nil {
		return err
	}
	get.Header.Set("Authorization", "Bearer "+req.Grant)
	resp, err := client.Do(get)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errDirectGrantExpired
	case http.StatusConflict:
		return errDirectSourceScan
	case http.StatusForbidden:
		return errDirectSourceLAN
	}
	contentType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || resp.StatusCode != http.StatusOK || contentType != transfer.DirectClipboardContentType {
		return errDirectClipboardRead
	}
	body, release := s.paceDirectClipboard(ctx, resp.Body, *req.FullSpeed)
	defer release()
	return batch.readDirectClipboard(ctx, track(body), req.ExpectedCount, report)
}

func (batch *clipboardPasteBatch) readDirectClipboard(ctx context.Context, body io.Reader, expectedCount int, report func(transfer.ClipboardProgress) error) error {
	items, err := transfer.ReadDirectClipboardManifest(body, expectedCount)
	if err != nil {
		return err
	}
	progress := transfer.ClipboardProgress{Total: len(items)}
	var wireBytes int64
	for _, item := range items {
		wireBytes += item.ContentLength()
		progress.TotalBytes += item.Size
		if item.Folder {
			progress.Folders++
			progress.FilesTotal += item.Files
		} else {
			progress.FilesTotal++
		}
	}
	batch.rootDir, batch.fileMode, err = clipboardPasteDir()
	if err != nil {
		return err
	}
	if err := transfer.EnsureFreeSpace(batch.rootDir, wireBytes); err != nil {
		return err
	}
	dirMode := batch.fileMode | (batch.fileMode&0o444)>>2
	var next time.Time
	advance := func(n int64, files int) error {
		if n > progress.TotalBytes-progress.Bytes || files > progress.FilesTotal-progress.FilesDone {
			return errDirectClipboardRead
		}
		progress.Bytes += n
		progress.FilesDone += files
		if time.Now().Before(next) {
			return ctx.Err()
		}
		next = time.Now().Add(150 * time.Millisecond)
		return report(progress)
	}
	for i, item := range items {
		progress.Name = item.Name
		if err := advance(0, 0); err != nil {
			return err
		}
		// Distinct top-level selections can have identical names.
		dir := filepath.Join(batch.rootDir, strconv.Itoa(i))
		if err := os.Mkdir(dir, dirMode); err != nil {
			return err
		}
		target := filepath.Join(dir, item.Name)
		part := &io.LimitedReader{R: body, N: item.ContentLength()}
		written, files, err := transfer.ReceiveClipboard(ctx, target, batch.fileMode, part, part.N, item.Folder, advance)
		if err != nil {
			return err
		}
		if part.N != 0 || written != item.Size || (item.Folder && files != item.Files) {
			return errDirectClipboardRead
		}
		if !item.Folder {
			progress.FilesDone++
		}
		progress.Completed++
		batch.paths = append(batch.paths, target)
	}
	var tail [1]byte
	if _, err := io.ReadFull(body, tail[:]); err != io.EOF || ctx.Err() != nil ||
		progress.Bytes != progress.TotalBytes || progress.FilesDone != progress.FilesTotal {
		return errDirectClipboardRead
	}
	return report(progress)
}
