package viewer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	maxFSRemoteProxyBody  = 4 << 20 // 4 MiB allows full 2000-entry directory listings
	maxFSSelectionPaths   = 500
	maxFSTransferFiles    = 20000
	maxFSTransferDepth    = 32
	maxRetainedTransfers  = 24
	fsRemoteProxyTimeout  = 15 * time.Second
	fsSpeedSampleInterval = 200 * time.Millisecond
)

// FileTransferSnapshot describes the live state of one file transfer job.
type FileTransferSnapshot struct {
	ID          string `json:"id"`
	DeviceID    string `json:"deviceId"`
	DeviceName  string `json:"deviceName"`
	Direction   string `json:"direction"`
	CurrentFile string `json:"currentFile"`
	DoneFiles   int    `json:"doneFiles"`
	TotalFiles  int    `json:"totalFiles"`
	BytesDone   int64  `json:"bytesDone"`
	BytesTotal  int64  `json:"bytesTotal"`
	SpeedBps    int64  `json:"speedBps"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
}

type fileManagerOptions struct {
	configDir   string
	resolvePeer func(deviceID string) (pairing.Invite, string, bool)
	clientCert  func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

type fileManager struct {
	ctx         context.Context
	cancel      context.CancelFunc
	desktopHost *host.Desktop
	configDir   string
	opts        fileManagerOptions
	clientCert  func(*tls.CertificateRequestInfo) (*tls.Certificate, error)

	mu    sync.Mutex
	jobs  []*fileTransferJob
	queue chan *fileTransferJob
	wg    sync.WaitGroup
}

type fileTransferRequest struct {
	DeviceID    string   `json:"deviceId"`
	DeviceName  string   `json:"deviceName,omitempty"`
	Direction   string   `json:"direction"`
	SourcePaths []string `json:"sourcePaths"`
	TargetDir   string   `json:"targetDir"`
	Overwrite   bool     `json:"overwrite,omitempty"`
}

type fileTransferJob struct {
	id          string
	deviceID    string
	deviceName  string
	direction   string
	sourcePaths []string
	targetDir   string
	overwrite   bool
	invite      pairing.Invite

	ctx    context.Context
	cancel context.CancelFunc

	mu              sync.Mutex
	currentFile     string
	doneFiles       int
	totalFiles      int
	bytesDone       int64
	bytesTotal      int64
	speedBps        int64
	status          string
	errMsg          string
	startedAt       time.Time
	lastSampleAt    time.Time
	lastSampleBytes int64
}

func newFileManager(parent context.Context, desktopHost *host.Desktop) *fileManager {
	return newFileManagerWithOptions(parent, desktopHost, fileManagerOptions{})
}

func newFileManagerWithOptions(parent context.Context, desktopHost *host.Desktop, opts fileManagerOptions) *fileManager {
	if parent == nil {
		parent = context.Background()
	}
	dir := opts.configDir
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dir = filepath.Join(base, "Linzhuo")
		}
	}
	clientCert := opts.clientCert
	if clientCert == nil {
		clientCert = host.ClientCertificate
	}
	ctx, cancel := context.WithCancel(parent)
	m := &fileManager{
		ctx:         ctx,
		cancel:      cancel,
		desktopHost: desktopHost,
		configDir:   dir,
		opts:        opts,
		clientCert:  clientCert,
		queue:       make(chan *fileTransferJob, 64),
	}
	m.wg.Add(1)
	go m.worker()
	return m
}

// Close cancels all active and queued transfers and waits for the worker to exit.
func (m *fileManager) Close() {
	if m == nil {
		return
	}
	m.cancel()
	m.mu.Lock()
	for _, job := range m.jobs {
		job.cancelWithStatus()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

func (m *fileManager) worker() {
	defer m.wg.Done()
	for {
		select {
		case <-m.ctx.Done():
			return
		case job := <-m.queue:
			if job == nil {
				continue
			}
			m.runJob(job)
		}
	}
}

func sanitizeFSDeviceID(raw string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	if len(id) < 8 || len(id) > 64 {
		return ""
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return id
}

func (m *fileManager) loadOwnerInvitesFromDisk() map[[32]byte]pairing.Invite {
	if m.configDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(m.configDir, ownerInvitesFileName))
	if err != nil {
		return nil
	}
	var links []string
	if json.Unmarshal(raw, &links) != nil {
		return nil
	}
	out := make(map[[32]byte]pairing.Invite, len(links))
	for _, item := range links {
		inv, err := pairing.Parse(item)
		if err != nil || strings.TrimSpace(inv.Token) == "" {
			continue
		}
		if _, exists := out[inv.Fingerprint]; !exists {
			out[inv.Fingerprint] = inv
		}
	}
	return out
}

func (m *fileManager) resolvePeer(deviceID string) (pairing.Invite, string, error) {
	id := sanitizeFSDeviceID(deviceID)
	if id == "" {
		return pairing.Invite{}, "", &host.FSError{Status: http.StatusBadRequest, Message: "设备编号无效"}
	}
	if m.opts.resolvePeer != nil {
		inv, name, ok := m.opts.resolvePeer(id)
		if !ok || strings.TrimSpace(inv.Authority()) == "" {
			return pairing.Invite{}, "", &host.FSError{Status: http.StatusNotFound, Message: "未找到该设备，请确认对方在线或先用配对链接连接一次"}
		}
		if name == "" {
			name = inv.Authority()
		}
		return inv, name, nil
	}

	var inv pairing.Invite
	var ok bool
	if m.desktopHost != nil {
		inv, ok = m.desktopHost.ToolInviteForPeer(id, "")
	}
	if !ok {
		invites := m.loadOwnerInvitesFromDisk()
		var matched pairing.Invite
		count := 0
		for fp, candidate := range invites {
			fpHex := hex.EncodeToString(fp[:])
			if fpHex == id {
				inv = candidate
				ok = true
				break
			}
			if strings.HasPrefix(fpHex, id) {
				matched = candidate
				count++
			}
		}
		if !ok && count == 1 {
			inv = matched
			ok = true
		}
	}
	if !ok || strings.TrimSpace(inv.Authority()) == "" {
		return pairing.Invite{}, "", &host.FSError{Status: http.StatusNotFound, Message: "未找到该设备，请确认对方在线或先用配对链接连接一次"}
	}

	name := inv.Authority()
	if m.desktopHost != nil {
		for _, peer := range m.desktopHost.ToolEligiblePeers() {
			full := strings.ToLower(peer.FullID)
			short := strings.ToLower(peer.ID)
			if full == id || short == id || strings.HasPrefix(full, id) {
				if trimmed := strings.TrimSpace(peer.Name); trimmed != "" {
					name = trimmed
				}
				break
			}
		}
	}
	return inv, name, nil
}

func setOptionalBearer(req *http.Request, token string) {
	if tok := strings.TrimSpace(token); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
}

func (m *fileManager) newFSPeerClient(inv pairing.Invite, timeout time.Duration) *http.Client {
	tlsCfg := inv.TLSConfig()
	if m.clientCert != nil {
		tlsCfg.GetClientCertificate = m.clientCert
	}
	transport := &http.Transport{
		DialContext:         inv.DialContext,
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: 4 * time.Second,
		DisableKeepAlives:   true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// --- Local pane handlers ---

func (m *fileManager) handleLocalRoots(w http.ResponseWriter, r *http.Request) {
	signaling.JSON(w, http.StatusOK, host.FSListRoots(false))
}

func (m *fileManager) handleLocalList(w http.ResponseWriter, r *http.Request) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		roots := host.FSListRoots(false)
		if len(roots.Roots) > 0 {
			rawPath = roots.Roots[0].Path
		}
	}
	resp, err := host.FSListDir(rawPath)
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, resp)
}

func (m *fileManager) handleLocalMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir  string `json:"dir"`
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "新建文件夹参数无效")
		return
	}
	res, err := host.FSMkdir(req.Dir, req.Name)
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, res)
}

func (m *fileManager) handleLocalPreview(w http.ResponseWriter, r *http.Request) {
	host.FSServePreview(w, r, r.URL.Query().Get("path"))
}

// --- Remote pane proxy handlers ---

func (m *fileManager) handleRemoteRoots(w http.ResponseWriter, r *http.Request) {
	inv, _, err := m.resolvePeer(r.URL.Query().Get("deviceId"))
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	m.proxyRemoteJSON(w, r.Context(), inv, http.MethodGet, "/fs/roots", nil)
}

func (m *fileManager) handleRemoteList(w http.ResponseWriter, r *http.Request) {
	inv, _, err := m.resolvePeer(r.URL.Query().Get("deviceId"))
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	endpoint := "/fs/list"
	if p := r.URL.Query().Get("path"); p != "" {
		endpoint += "?path=" + url.QueryEscape(p)
	}
	m.proxyRemoteJSON(w, r.Context(), inv, http.MethodGet, endpoint, nil)
}

func (m *fileManager) handleRemoteMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"deviceId"`
		Dir      string `json:"dir"`
		Name     string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "新建文件夹参数无效")
		return
	}
	inv, _, err := m.resolvePeer(req.DeviceID)
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	m.proxyRemoteJSON(w, r.Context(), inv, http.MethodPost, "/fs/mkdir", map[string]any{
		"dir":  req.Dir,
		"name": req.Name,
	})
}

func (m *fileManager) handleRemoteRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"deviceId"`
		Path     string `json:"path"`
		NewName  string `json:"newName"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "重命名参数无效")
		return
	}
	inv, _, err := m.resolvePeer(req.DeviceID)
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	m.proxyRemoteJSON(w, r.Context(), inv, http.MethodPost, "/fs/rename", map[string]any{
		"path":    req.Path,
		"newName": req.NewName,
	})
}

func (m *fileManager) handleRemoteDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID  string `json:"deviceId"`
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "删除参数无效")
		return
	}
	inv, _, err := m.resolvePeer(req.DeviceID)
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	m.proxyRemoteJSON(w, r.Context(), inv, http.MethodPost, "/fs/delete", map[string]any{
		"path":      req.Path,
		"recursive": req.Recursive,
	})
}

func sanitizeFSPreviewContentType(raw string) (string, string, bool) {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", "", false
	}
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp", "image/x-icon":
		return strings.ToLower(strings.TrimSpace(mediaType)), "image", true
	case "text/plain":
		return "text/plain; charset=utf-8", "text", true
	default:
		return "", "", false
	}
}

func (m *fileManager) handleRemotePreview(w http.ResponseWriter, r *http.Request) {
	inv, _, err := m.resolvePeer(r.URL.Query().Get("deviceId"))
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		signaling.Error(w, http.StatusBadRequest, "文件路径无效")
		return
	}
	endpoint := "https://" + inv.Authority() + "/fs/preview?path=" + url.QueryEscape(rawPath)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return
	}
	setOptionalBearer(req, inv.Token)
	resp, err := m.newFSPeerClient(inv, fsRemoteProxyTimeout).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			signaling.Error(w, http.StatusBadGateway, pairing.ErrFingerprint.Error())
			return
		}
		signaling.Error(w, http.StatusBadGateway, "无法连接目标设备，请确认对方在线且已开启被控")
		return
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, host.MaxFSPreviewImageBytes+1))
	if readErr != nil {
		signaling.Error(w, http.StatusBadGateway, "读取远端预览内容中断")
		return
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound && !json.Valid(data) {
			signaling.Error(w, http.StatusNotImplemented, "对方设备的邻桌版本过旧，暂不支持在线预览")
			return
		}
		if json.Valid(data) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(data)
			return
		}
		signaling.Error(w, resp.StatusCode, parseRemoteErrorBytes(data, resp.StatusCode, "无法预览远端文件"))
		return
	}
	if len(data) > host.MaxFSPreviewImageBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "文件过大，暂不支持预览，请直接下载")
		return
	}
	contentType, kind, ok := sanitizeFSPreviewContentType(resp.Header.Get("Content-Type"))
	if !ok {
		signaling.Error(w, http.StatusUnsupportedMediaType, "暂不支持预览此文件类型")
		return
	}
	if kind == "text" && len(data) > host.MaxFSPreviewTextBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "文件过大，暂不支持预览，请直接下载")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Linzhuo-Preview-Kind", kind)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead && len(data) > 0 {
		_, _ = w.Write(data)
	}
}

func beginViewerFSStream(parent context.Context, w http.ResponseWriter) (context.Context, func(io.Reader) io.Reader, func()) {
	ctx, wrap, stop, err := transfer.HTTPStream(parent, w)
	if err == nil {
		return ctx, wrap, stop
	}
	return transfer.WithActivityTimeout(parent)
}

func (m *fileManager) handleRemoteUploadDirect(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	inv, _, err := m.resolvePeer(q.Get("deviceId"))
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	dir := strings.TrimSpace(q.Get("dir"))
	if dir == "" {
		signaling.Error(w, http.StatusBadRequest, "请指定目标目录")
		return
	}
	cleanName, err := host.ValidateSingleName(q.Get("name"))
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	if r.ContentLength > transfer.MaxStreamBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "文件大小超过传输上限")
		return
	}

	overwriteVal := "0"
	if q.Get("overwrite") == "1" || strings.EqualFold(q.Get("overwrite"), "true") {
		overwriteVal = "1"
	}

	streamCtx, wrapReader, stop := beginViewerFSStream(r.Context(), w)
	defer stop()

	var body io.Reader = http.NoBody
	if r.ContentLength > 0 {
		body = wrapReader(r.Body)
	} else if r.ContentLength < 0 {
		body = io.LimitReader(wrapReader(r.Body), transfer.MaxStreamBytes+1)
	}

	targetURL := "https://" + inv.Authority() + "/fs/upload?dir=" + url.QueryEscape(dir) +
		"&name=" + url.QueryEscape(cleanName) + "&overwrite=" + overwriteVal
	upReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, targetURL, body)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return
	}
	if r.ContentLength >= 0 {
		upReq.ContentLength = r.ContentLength
	}
	setOptionalBearer(upReq, inv.Token)
	upReq.Header.Set("Content-Type", "application/octet-stream")

	client, closeIdle := newStreamingPeerClient(inv, m.clientCert)
	defer closeIdle()

	resp, err := client.Do(upReq)
	if err != nil {
		if streamCtx.Err() != nil {
			signaling.Error(w, http.StatusConflict, "文件上传已取消")
			return
		}
		if errors.Is(err, pairing.ErrFingerprint) {
			signaling.Error(w, http.StatusBadGateway, pairing.ErrFingerprint.Error())
			return
		}
		signaling.Error(w, http.StatusBadGateway, "无法连接目标设备，请确认对方在线且已开启被控")
		return
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if readErr != nil || len(data) > 64<<10 {
		signaling.Error(w, http.StatusBadGateway, "远端返回的数据过大或读取中断")
		return
	}
	if resp.StatusCode == http.StatusNotFound && !json.Valid(data) {
		signaling.Error(w, http.StatusNotImplemented, "对方设备的邻桌版本过旧，请升级后使用无画面文件管理")
		return
	}
	if !json.Valid(data) {
		signaling.Error(w, http.StatusBadGateway, "对方设备返回了无效的文件管理响应")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(data)
}

func (m *fileManager) proxyRemoteJSON(w http.ResponseWriter, ctx context.Context, inv pairing.Invite, method, remotePath string, payload any) {
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, "请求内容无效")
			return
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+inv.Authority()+remotePath, bodyReader)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return
	}
	setOptionalBearer(req, inv.Token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.newFSPeerClient(inv, fsRemoteProxyTimeout).Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			signaling.Error(w, http.StatusBadGateway, pairing.ErrFingerprint.Error())
			return
		}
		signaling.Error(w, http.StatusBadGateway, "无法连接目标设备，请确认对方在线且已开启被控")
		return
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxFSRemoteProxyBody+1))
	if readErr != nil || len(data) > maxFSRemoteProxyBody {
		signaling.Error(w, http.StatusBadGateway, "远端返回的数据过大或读取中断")
		return
	}
	if resp.StatusCode == http.StatusNotFound && !json.Valid(data) {
		signaling.Error(w, http.StatusNotImplemented, "对方设备的邻桌版本过旧，请升级后使用无画面文件管理")
		return
	}
	if !json.Valid(data) {
		signaling.Error(w, http.StatusBadGateway, "对方设备返回了无效的文件管理响应")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(data)
}

// --- Direct streaming transfer queue handlers ---

func (m *fileManager) handleTransferStart(w http.ResponseWriter, r *http.Request) {
	var req fileTransferRequest
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "文件传输请求参数无效")
		return
	}
	if req.Direction != "upload" && req.Direction != "download" {
		signaling.Error(w, http.StatusBadRequest, "传输方向无效")
		return
	}
	if len(req.SourcePaths) == 0 || len(req.SourcePaths) > maxFSSelectionPaths {
		signaling.Error(w, http.StatusBadRequest, "请选择要传输的文件或文件夹")
		return
	}
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		signaling.Error(w, http.StatusBadRequest, "请指定目标目录")
		return
	}

	inv, peerName, err := m.resolvePeer(req.DeviceID)
	if err != nil {
		signaling.Error(w, host.FSErrorStatus(err), err.Error())
		return
	}
	if customName := strings.TrimSpace(req.DeviceName); customName != "" && len(customName) <= 80 {
		peerName = customName
	}

	if req.Direction == "download" {
		if _, err := host.FSListDir(targetDir); err != nil {
			signaling.Error(w, host.FSErrorStatus(err), err.Error())
			return
		}
	}

	cleanSources := make([]string, 0, len(req.SourcePaths))
	for _, s := range req.SourcePaths {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || strings.ContainsRune(trimmed, 0) {
			signaling.Error(w, http.StatusBadRequest, "源文件路径无效")
			return
		}
		cleanSources = append(cleanSources, trimmed)
	}

	jobCtx, jobCancel := context.WithCancel(m.ctx)
	job := &fileTransferJob{
		id:          rand.Text(),
		deviceID:    sanitizeFSDeviceID(req.DeviceID),
		deviceName:  peerName,
		direction:   req.Direction,
		sourcePaths: cleanSources,
		targetDir:   targetDir,
		overwrite:   req.Overwrite,
		invite:      inv,
		ctx:         jobCtx,
		cancel:      jobCancel,
		status:      "queued",
	}

	m.mu.Lock()
	m.jobs = append(m.jobs, job)
	m.trimHistoryLocked()
	m.mu.Unlock()

	select {
	case m.queue <- job:
	default:
		job.fail("当前传输队列已满，请稍后再试")
		signaling.Error(w, http.StatusTooManyRequests, "当前传输队列已满，请稍后再试")
		return
	}

	signaling.JSON(w, http.StatusOK, job.snapshot())
}

func (m *fileManager) handleTransferList(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	list := make([]FileTransferSnapshot, 0, len(m.jobs))
	for i := len(m.jobs) - 1; i >= 0; i-- {
		list = append(list, m.jobs[i].snapshot())
	}
	m.mu.Unlock()
	signaling.JSON(w, http.StatusOK, struct {
		Transfers []FileTransferSnapshot `json:"transfers"`
	}{Transfers: list})
}

func (m *fileManager) handleTransferCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
		signaling.Error(w, http.StatusBadRequest, "传输任务编号无效")
		return
	}
	id := strings.TrimSpace(req.ID)
	m.mu.Lock()
	var target *fileTransferJob
	for _, job := range m.jobs {
		if job.id == id {
			target = job
			break
		}
	}
	m.mu.Unlock()
	if target == nil {
		signaling.Error(w, http.StatusNotFound, "未找到对应的传输任务")
		return
	}
	target.cancelWithStatus()
	signaling.JSON(w, http.StatusOK, struct {
		OK       bool                 `json:"ok"`
		Transfer FileTransferSnapshot `json:"transfer"`
	}{OK: true, Transfer: target.snapshot()})
}

func (m *fileManager) trimHistoryLocked() {
	if len(m.jobs) <= maxRetainedTransfers {
		return
	}
	kept := make([]*fileTransferJob, 0, maxRetainedTransfers)
	excess := len(m.jobs) - maxRetainedTransfers
	for _, job := range m.jobs {
		snap := job.snapshot()
		if excess > 0 && snap.Status != "queued" && snap.Status != "running" {
			excess--
			continue
		}
		kept = append(kept, job)
	}
	m.jobs = kept
}

func (j *fileTransferJob) snapshot() FileTransferSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	speed := j.speedBps
	if j.status == "running" && speed == 0 && j.bytesDone > 0 && !j.startedAt.IsZero() {
		if elapsed := time.Since(j.startedAt).Seconds(); elapsed > 0 {
			speed = int64(float64(j.bytesDone) / elapsed)
		}
	}
	return FileTransferSnapshot{
		ID:          j.id,
		DeviceID:    j.deviceID,
		DeviceName:  j.deviceName,
		Direction:   j.direction,
		CurrentFile: j.currentFile,
		DoneFiles:   j.doneFiles,
		TotalFiles:  j.totalFiles,
		BytesDone:   j.bytesDone,
		BytesTotal:  j.bytesTotal,
		SpeedBps:    speed,
		Status:      j.status,
		Error:       j.errMsg,
	}
}

func (j *fileTransferJob) cancelWithStatus() {
	j.mu.Lock()
	if j.status == "queued" {
		j.status = "canceled"
		j.speedBps = 0
	} else if j.status == "running" {
		// Leave status as "running" until runJob finishes unwinding and removes any
		// temporary .part files, so callers polling for completion never race cleanup.
		j.speedBps = 0
	}
	j.mu.Unlock()
	j.cancel()
}

func (j *fileTransferJob) fail(msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status == "canceled" {
		return
	}
	j.status = "failed"
	j.errMsg = msg
	j.speedBps = 0
}

func (j *fileTransferJob) addBytes(n int64) {
	if n <= 0 {
		return
	}
	now := time.Now()
	j.mu.Lock()
	j.bytesDone += n
	if j.lastSampleAt.IsZero() {
		j.lastSampleAt = now
		j.lastSampleBytes = j.bytesDone
	} else if dt := now.Sub(j.lastSampleAt); dt >= fsSpeedSampleInterval {
		delta := j.bytesDone - j.lastSampleBytes
		inst := float64(delta) / dt.Seconds()
		if j.speedBps == 0 {
			j.speedBps = int64(inst)
		} else {
			j.speedBps = int64(0.65*inst + 0.35*float64(j.speedBps))
		}
		j.lastSampleAt = now
		j.lastSampleBytes = j.bytesDone
	}
	j.mu.Unlock()
}

type transferProgressReader struct {
	ctx context.Context
	r   io.Reader
	job *fileTransferJob
}

func (p *transferProgressReader) Read(buf []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(buf)
	if n > 0 {
		p.job.addBytes(int64(n))
	}
	return n, err
}

func newStreamingPeerClient(inv pairing.Invite, clientCert func(*tls.CertificateRequestInfo) (*tls.Certificate, error)) (*http.Client, func()) {
	tlsCfg := inv.TLSConfig()
	if clientCert != nil {
		tlsCfg.GetClientCertificate = clientCert
	}
	tr := &http.Transport{
		DialContext:         inv.DialContext,
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   0,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, tr.CloseIdleConnections
}

func (m *fileManager) runJob(job *fileTransferJob) {
	defer job.cancel()
	job.mu.Lock()
	if job.status == "canceled" || job.ctx.Err() != nil {
		job.status = "canceled"
		job.mu.Unlock()
		return
	}
	job.status = "running"
	now := time.Now()
	job.startedAt = now
	job.lastSampleAt = now
	job.mu.Unlock()

	var err error
	if job.direction == "upload" {
		err = m.runUpload(job)
	} else {
		err = m.runDownload(job)
	}

	job.mu.Lock()
	defer job.mu.Unlock()
	if job.ctx.Err() != nil || job.status == "canceled" {
		job.status = "canceled"
		job.errMsg = ""
		job.speedBps = 0
		return
	}
	if err != nil {
		job.status = "failed"
		job.errMsg = err.Error()
		job.speedBps = 0
		return
	}
	job.status = "completed"
	job.currentFile = ""
	if elapsed := time.Since(job.startedAt).Seconds(); elapsed > 0 && job.bytesDone > 0 {
		job.speedBps = int64(float64(job.bytesDone) / elapsed)
	}
}

type uploadDirTask struct {
	remoteDir string
	name      string
}

type uploadFileTask struct {
	localPath   string
	remoteDir   string
	remoteName  string
	displayName string
	size        int64
}

func remotePathSeparator(p string) string {
	if strings.Contains(p, `\`) {
		return `\`
	}
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) {
		return `\`
	}
	return "/"
}

func joinRemotePath(sep, base string, parts ...string) string {
	cur := base
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if strings.HasSuffix(cur, sep) {
			cur += part
		} else {
			cur += sep + part
		}
	}
	return cur
}

func remoteSplitParentBase(raw string) (string, string) {
	sep := remotePathSeparator(raw)
	trimmed := strings.TrimRight(raw, `/\`)
	if trimmed == "" {
		return "", ""
	}
	if sep == `\` && len(trimmed) == 2 && trimmed[1] == ':' {
		return "", trimmed + `\`
	}
	idx := strings.LastIndexAny(trimmed, `/\`)
	if idx < 0 {
		return "", trimmed
	}
	base := trimmed[idx+1:]
	if idx == 0 {
		return "/", base
	}
	parent := trimmed[:idx]
	if sep == `\` && len(parent) == 2 && parent[1] == ':' {
		parent += `\`
	}
	return parent, base
}

func (m *fileManager) runUpload(job *fileTransferJob) error {
	sep := remotePathSeparator(job.targetDir)
	var dirs []uploadDirTask
	var files []uploadFileTask
	var totalBytes int64

	for _, rawSrc := range job.sourcePaths {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		if blocked, reason := host.IsBlockedFSPath(rawSrc); blocked {
			return fmt.Errorf("安全策略禁止上传敏感路径（%s）", reason)
		}
		resolved, err := filepath.EvalSymlinks(filepath.Clean(rawSrc))
		if err != nil {
			return fmt.Errorf("无法访问本机路径：%s", filepath.Base(rawSrc))
		}
		if blocked, reason := host.IsBlockedFSPath(resolved); blocked {
			return fmt.Errorf("安全策略禁止上传敏感路径（%s）", reason)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return fmt.Errorf("无法读取本机文件属性：%s", filepath.Base(resolved))
		}
		baseName := filepath.Base(resolved)
		if _, err := host.ValidateSingleName(baseName); err != nil {
			return err
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				continue
			}
			files = append(files, uploadFileTask{
				localPath:   resolved,
				remoteDir:   job.targetDir,
				remoteName:  baseName,
				displayName: baseName,
				size:        info.Size(),
			})
			totalBytes += info.Size()
			continue
		}

		dirs = append(dirs, uploadDirTask{remoteDir: job.targetDir, name: baseName})
		walkErr := filepath.WalkDir(resolved, func(curPath string, d os.DirEntry, wErr error) error {
			if err := job.ctx.Err(); err != nil {
				return err
			}
			if wErr != nil {
				return nil
			}
			if curPath == resolved {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if blocked, _ := host.IsBlockedFSPath(curPath); blocked {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(resolved, curPath)
			if err != nil || rel == "." {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			parts := strings.Split(relSlash, "/")
			if len(parts) > maxFSTransferDepth {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			for _, part := range parts {
				if _, err := host.ValidateSingleName(part); err != nil {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			parentParts := append([]string{baseName}, parts[:len(parts)-1]...)
			remoteParent := joinRemotePath(sep, job.targetDir, parentParts...)
			if d.IsDir() {
				dirs = append(dirs, uploadDirTask{remoteDir: remoteParent, name: d.Name()})
				return nil
			}
			if len(files) >= maxFSTransferFiles {
				return errors.New("单次传输文件数量超过上限（20000 个）")
			}
			fInfo, statErr := d.Info()
			if statErr != nil || !fInfo.Mode().IsRegular() {
				return nil
			}
			files = append(files, uploadFileTask{
				localPath:   curPath,
				remoteDir:   remoteParent,
				remoteName:  d.Name(),
				displayName: path.Join(baseName, relSlash),
				size:        fInfo.Size(),
			})
			totalBytes += fInfo.Size()
			return nil
		})
		if walkErr != nil {
			return walkErr
		}
	}

	job.mu.Lock()
	job.totalFiles = len(files)
	job.bytesTotal = totalBytes
	job.mu.Unlock()

	client, closeIdle := newStreamingPeerClient(job.invite, m.clientCert)
	defer closeIdle()

	// Create target remote directories first; treat 409 Conflict (already exists) as non-fatal.
	for _, d := range dirs {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		if err := remoteMkdirIgnoreExist(job.ctx, client, job.invite, d.remoteDir, d.name); err != nil {
			return err
		}
	}

	overwriteVal := "0"
	if job.overwrite {
		overwriteVal = "1"
	}

	for _, task := range files {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		job.mu.Lock()
		job.currentFile = task.displayName
		job.mu.Unlock()

		if err := streamUploadOneFile(job, client, task, overwriteVal); err != nil {
			return err
		}

		job.mu.Lock()
		job.doneFiles++
		job.mu.Unlock()
	}
	return nil
}

func remoteMkdirIgnoreExist(ctx context.Context, client *http.Client, inv pairing.Invite, dir, name string) error {
	payload, _ := json.Marshal(map[string]string{"dir": dir, "name": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Authority()+"/fs/mkdir", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	setOptionalBearer(req, inv.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("创建远端文件夹失败：无法连接对方设备")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusConflict {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
		return nil
	}
	return errors.New(readRemoteErrorMessage(resp.Body, resp.StatusCode, "创建远端文件夹失败"))
}

func streamUploadOneFile(job *fileTransferJob, client *http.Client, task uploadFileTask, overwriteVal string) error {
	f, err := os.Open(task.localPath)
	if err != nil {
		return fmt.Errorf("无法读取本机文件：%s", task.displayName)
	}
	defer f.Close()

	var body io.Reader = http.NoBody
	if task.size > 0 {
		body = &transferProgressReader{ctx: job.ctx, r: f, job: job}
	}
	targetURL := "https://" + job.invite.Authority() + "/fs/upload?dir=" + url.QueryEscape(task.remoteDir) +
		"&name=" + url.QueryEscape(task.remoteName) + "&overwrite=" + overwriteVal
	req, err := http.NewRequestWithContext(job.ctx, http.MethodPost, targetURL, body)
	if err != nil {
		return err
	}
	req.ContentLength = task.size
	setOptionalBearer(req, job.invite.Token)
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := client.Do(req)
	if err != nil {
		if job.ctx.Err() != nil {
			return job.ctx.Err()
		}
		if errors.Is(err, pairing.ErrFingerprint) {
			return pairing.ErrFingerprint
		}
		return fmt.Errorf("上传 %s 中断，请检查网络连接", task.displayName)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(readRemoteErrorMessage(resp.Body, resp.StatusCode, "上传 "+task.displayName+" 失败"))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
	return nil
}

type downloadFileTask struct {
	remotePath  string
	localDir    string
	localName   string
	displayName string
	size        int64
}

func (m *fileManager) runDownload(job *fileTransferJob) error {
	client, closeIdle := newStreamingPeerClient(job.invite, m.clientCert)
	defer closeIdle()

	var localDirs []string
	var files []downloadFileTask
	var totalBytes int64
	parentCache := make(map[string]map[string]host.FSEntry)

	fetchRemoteList := func(remoteDir string) (host.FSListResponse, int, error) {
		endpoint := "https://" + job.invite.Authority() + "/fs/list?path=" + url.QueryEscape(remoteDir)
		req, err := http.NewRequestWithContext(job.ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return host.FSListResponse{}, 0, err
		}
		setOptionalBearer(req, job.invite.Token)
		resp, err := client.Do(req)
		if err != nil {
			if job.ctx.Err() != nil {
				return host.FSListResponse{}, 0, job.ctx.Err()
			}
			return host.FSListResponse{}, 0, errors.New("读取远端目录失败：无法连接对方设备")
		}
		defer resp.Body.Close()
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxFSRemoteProxyBody+1))
		if readErr != nil || len(raw) > maxFSRemoteProxyBody {
			return host.FSListResponse{}, resp.StatusCode, errors.New("远端目录数据过大或读取失败")
		}
		if resp.StatusCode != http.StatusOK {
			return host.FSListResponse{}, resp.StatusCode, errors.New(parseRemoteErrorBytes(raw, resp.StatusCode, "读取远端目录失败"))
		}
		var listed host.FSListResponse
		if err := json.Unmarshal(raw, &listed); err != nil {
			return host.FSListResponse{}, resp.StatusCode, errors.New("解析远端目录响应失败")
		}
		return listed, resp.StatusCode, nil
	}

	var collectRemoteDir func(remoteDir, localDir, displayPrefix string, depth int) error
	collectRemoteDir = func(remoteDir, localDir, displayPrefix string, depth int) error {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		if depth > maxFSTransferDepth {
			return nil
		}
		listed, _, err := fetchRemoteList(remoteDir)
		if err != nil {
			return err
		}
		localDirs = append(localDirs, localDir)
		for _, entry := range listed.Entries {
			if _, err := host.ValidateSingleName(entry.Name); err != nil {
				continue
			}
			if blocked, _ := host.IsBlockedFSPath(entry.Path); blocked {
				continue
			}
			nextDisplay := path.Join(displayPrefix, entry.Name)
			if entry.IsDir {
				if err := collectRemoteDir(entry.Path, filepath.Join(localDir, entry.Name), nextDisplay, depth+1); err != nil {
					return err
				}
				continue
			}
			if len(files) >= maxFSTransferFiles {
				return errors.New("单次传输文件数量超过上限（20000 个）")
			}
			files = append(files, downloadFileTask{
				remotePath:  entry.Path,
				localDir:    localDir,
				localName:   entry.Name,
				displayName: nextDisplay,
				size:        entry.Size,
			})
			totalBytes += entry.Size
		}
		return nil
	}

	for _, rawSrc := range job.sourcePaths {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		parent, base := remoteSplitParentBase(rawSrc)
		var entry host.FSEntry
		found := false
		if parent != "" {
			cached, ok := parentCache[parent]
			if !ok {
				if listed, status, listErr := fetchRemoteList(parent); listErr == nil && status == http.StatusOK {
					cached = make(map[string]host.FSEntry, len(listed.Entries))
					for _, e := range listed.Entries {
						cached[strings.ToLower(e.Path)] = e
						cached[strings.ToLower(e.Name)] = e
					}
					parentCache[parent] = cached
				} else {
					parentCache[parent] = nil
				}
			}
			if cached != nil {
				if e, ok := cached[strings.ToLower(rawSrc)]; ok {
					entry = e
					found = true
				} else if base != "" {
					if e, ok := cached[strings.ToLower(base)]; ok {
						entry = e
						found = true
					}
				}
			}
		}

		if found {
			if _, err := host.ValidateSingleName(entry.Name); err != nil {
				return err
			}
			if entry.IsDir {
				if err := collectRemoteDir(entry.Path, filepath.Join(job.targetDir, entry.Name), entry.Name, 1); err != nil {
					return err
				}
			} else {
				files = append(files, downloadFileTask{
					remotePath:  entry.Path,
					localDir:    job.targetDir,
					localName:   entry.Name,
					displayName: entry.Name,
					size:        entry.Size,
				})
				totalBytes += entry.Size
			}
			continue
		}

		// Fallback probe when parent listing was truncated or unavailable.
		if _, err := host.ValidateSingleName(base); err != nil {
			return err
		}
		if listed, status, probeErr := fetchRemoteList(rawSrc); probeErr == nil && status == http.StatusOK {
			localDir := filepath.Join(job.targetDir, base)
			localDirs = append(localDirs, localDir)
			for _, child := range listed.Entries {
				if _, err := host.ValidateSingleName(child.Name); err != nil {
					continue
				}
				if child.IsDir {
					if err := collectRemoteDir(child.Path, filepath.Join(localDir, child.Name), path.Join(base, child.Name), 2); err != nil {
						return err
					}
				} else {
					files = append(files, downloadFileTask{
						remotePath:  child.Path,
						localDir:    localDir,
						localName:   child.Name,
						displayName: path.Join(base, child.Name),
						size:        child.Size,
					})
					totalBytes += child.Size
				}
			}
		} else if status == http.StatusBadRequest {
			// Target is a regular file, not a directory.
			files = append(files, downloadFileTask{
				remotePath:  rawSrc,
				localDir:    job.targetDir,
				localName:   base,
				displayName: base,
				size:        0,
			})
		} else if probeErr != nil {
			return probeErr
		}
	}

	job.mu.Lock()
	job.totalFiles = len(files)
	job.bytesTotal = totalBytes
	job.mu.Unlock()

	for _, dir := range localDirs {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("无法在本机创建文件夹：%s", filepath.Base(dir))
		}
	}

	for _, task := range files {
		if err := job.ctx.Err(); err != nil {
			return err
		}
		job.mu.Lock()
		job.currentFile = task.displayName
		job.mu.Unlock()

		if err := streamDownloadOneFile(job, client, task); err != nil {
			return err
		}

		job.mu.Lock()
		job.doneFiles++
		job.mu.Unlock()
	}
	return nil
}

func streamDownloadOneFile(job *fileTransferJob, client *http.Client, task downloadFileTask) error {
	targetURL := "https://" + job.invite.Authority() + "/fs/download?path=" + url.QueryEscape(task.remotePath)
	req, err := http.NewRequestWithContext(job.ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	setOptionalBearer(req, job.invite.Token)

	resp, err := client.Do(req)
	if err != nil {
		if job.ctx.Err() != nil {
			return job.ctx.Err()
		}
		if errors.Is(err, pairing.ErrFingerprint) {
			return pairing.ErrFingerprint
		}
		return fmt.Errorf("下载 %s 中断，请检查网络连接", task.displayName)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(readRemoteErrorMessage(resp.Body, resp.StatusCode, "下载 "+task.displayName+" 失败"))
	}
	if task.size == 0 && resp.ContentLength > 0 {
		job.mu.Lock()
		job.bytesTotal += resp.ContentLength
		job.mu.Unlock()
	}
	reader := &transferProgressReader{ctx: job.ctx, r: resp.Body, job: job}
	if _, err := host.FSReceiveUpload(job.ctx, task.localDir, task.localName, job.overwrite, reader, resp.ContentLength); err != nil {
		return err
	}
	return nil
}

func readRemoteErrorMessage(r io.Reader, status int, fallback string) string {
	raw, _ := io.ReadAll(io.LimitReader(r, 8192))
	return parseRemoteErrorBytes(raw, status, fallback)
}

func parseRemoteErrorBytes(raw []byte, status int, fallback string) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.Error) != "" {
		return strings.TrimSpace(parsed.Error)
	}
	return fmt.Sprintf("%s (HTTP %d)", fallback, status)
}
