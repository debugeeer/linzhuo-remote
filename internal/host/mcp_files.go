package host

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	// MaxMCPFetchFileBytes caps files transferred over the legacy control DataChannel.
	MaxMCPFetchFileBytes = 32 << 20 // 32 MiB

	// MaxMCPStreamFetchFileBytes caps files streamed over the HTTPS /mcp/file endpoint.
	MaxMCPStreamFetchFileBytes = 128 << 20 // 128 MiB

	// MCPFileDownloadPath is the session-bound HTTPS endpoint for streaming MCP fetch_file downloads.
	MCPFileDownloadPath = "/mcp/file"

	// MCPFilePathHeader carries the URL-escaped remote path for GET /mcp/file.
	MCPFilePathHeader = "X-Linzhuo-Path"

	// mcpFetchRawChunkBytes is 36 KiB raw -> exactly 48 KiB base64, comfortably
	// below Pion's 64 KiB SCTP max message size after JSON envelope overhead.
	mcpFetchRawChunkBytes = 36 << 10

	maxMCPFetchRequestBytes = 8 << 10
	maxMCPFetchPathLen      = 4096
	maxMCPFetchIDLen        = 128
	defaultMCPListFilesCap  = 100
	maxMCPListFilesCap      = 200

	mcpFetchBufferedHighWater = 512 << 10
)

// Test hooks for resolving console user directories and symlinks.
var (
	resolveMCPDownloadsDirFunc = platformMCPDownloadsDir
	resolveMCPHomeDirFunc      = platformMCPHomeDir
	evalMCPSymlinksFunc        = filepath.EvalSymlinks
)

type mcpFetchFileRequest struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Path string `json:"path"`
}

type mcpFetchFileChunk struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Seq   int    `json:"seq"`
	Total int    `json:"total"`
	Data  string `json:"data"`
}

type mcpFetchFileDone struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	OK       bool   `json:"ok"`
	Filename string `json:"filename,omitempty"`
	Size     int64  `json:"size,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Error    string `json:"error,omitempty"`
}

var blockedMCPFetchExactFilenames = map[string]string{
	"mcp-hub.json":                "Linzhuo credential file",
	"hub-delegation.json":         "Linzhuo credential file",
	"owner-invites.json":          "Linzhuo credential file",
	"host-identity.pem":           "Linzhuo identity key",
	"hub-identity.pem":            "Linzhuo identity key",
	"peers.json":                  "Linzhuo internal state",
	"service-access.json":         "Linzhuo internal policy",
	"hub-setup-prompt.json":       "Linzhuo internal state",
	"remembered-controllers.json": "Linzhuo internal state",
	".git-credentials":            "Git credentials",
	".npmrc":                      "npm credentials",
	".netrc":                      "netrc credentials",
	"_netrc":                      "netrc credentials",
	".pypirc":                     "PyPI credentials",
	"id_rsa":                      "SSH private key",
	"id_ed25519":                  "SSH private key",
	"id_ecdsa":                    "SSH private key",
	"id_dsa":                      "SSH private key",
	"authorized_keys":             "SSH authorized keys",
	"known_hosts":                 "SSH known hosts",
	"key4.db":                     "browser credential database",
	"logins.json":                 "browser credential database",
	"login data":                  "browser credential database",
	"cookies":                     "browser cookie database",
	"local state":                 "browser encryption state",
	"ntds.dit":                    "Active Directory database",
}

var blockedMCPFetchSegments = map[string]string{
	".ssh":      "SSH directory",
	".gnupg":    "GnuPG directory",
	".aws":      "AWS credentials directory",
	".kube":     "Kubernetes credentials directory",
	".azure":    "Azure credentials directory",
	".gcloud":   "Google Cloud credentials directory",
	".docker":   "Docker credentials directory",
	"keychains": "OS keychain directory",
}

var blockedMCPFetchSubtrees = []struct {
	needle string
	reason string
}{
	{"appdata/roaming/linzhuo", "Linzhuo application data"},
	{"appdata/local/linzhuo", "Linzhuo application data"},
	{"programdata/linzhuo", "Linzhuo service data"},
	{"library/application support/linzhuo", "Linzhuo application data"},
	{".config/linzhuo", "Linzhuo application data"},
	{"windows/system32/config", "Windows registry hive"},
	{"windows/system32", "Windows system directory"},
	{"windows/syswow64", "Windows system directory"},
	{"windows/ntds", "Windows directory service"},
	{"microsoft/credentials", "Windows Credential Manager"},
	{"microsoft/protect", "Windows DPAPI keys"},
	{"microsoft/vault", "Windows Vault"},
	{"/etc/shadow", "system password file"},
	{"/etc/gshadow", "system password file"},
	{"/etc/sudoers", "system sudoers policy"},
	{"/etc/sudoers.d", "system sudoers policy"},
	{"/etc/master.passwd", "system password file"},
	{"/etc/security", "system security config"},
	{"/etc/ssh", "SSH host keys"},
	{"/private/etc/shadow", "system password file"},
	{"/private/etc/sudoers", "system sudoers policy"},
	{"/private/etc/sudoers.d", "system sudoers policy"},
	{"/private/etc/master.passwd", "system password file"},
	{"/private/var/db/dslocal", "macOS local directory database"},
	{"/proc/", "kernel proc filesystem"},
	{"/sys/", "kernel sysfs filesystem"},
	{"/dev/", "device filesystem"},
}

// IsBlockedMCPFetchPath evaluates whether rawPath targets a sensitive
// credential, key, Linzhuo internal config, or OS-protected path.
func IsBlockedMCPFetchPath(rawPath string) (bool, string) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return true, "empty path"
	}
	if strings.ContainsRune(trimmed, 0) {
		return true, "NUL byte in path"
	}

	// Block UNC / network share paths (prevents NTLM auth leaks).
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		if !strings.HasPrefix(trimmed, `\\?\`) && !strings.HasPrefix(trimmed, "//?/") {
			return true, "network UNC path"
		}
	}

	// Normalize separators for cross-platform consistent matching.
	norm := strings.ReplaceAll(trimmed, "\\", "/")
	// Strip Windows extended-length prefix \\?\ (or //?/)
	if strings.HasPrefix(norm, "//?/") {
		norm = strings.TrimPrefix(norm, "//?/")
		if strings.HasPrefix(strings.ToLower(norm), "unc/") {
			return true, "network UNC path"
		}
	}
	// Reject Windows Alternate Data Streams (any ':' after drive letter C:).
	checkColon := norm
	if len(checkColon) >= 2 && checkColon[1] == ':' &&
		((checkColon[0] >= 'a' && checkColon[0] <= 'z') || (checkColon[0] >= 'A' && checkColon[0] <= 'Z')) {
		checkColon = checkColon[2:]
	}
	if strings.ContainsRune(checkColon, ':') {
		return true, "alternate data stream"
	}

	cleaned := path.Clean(norm)
	lower := strings.ToLower(cleaned)

	// Check exact filename blocklist.
	base := path.Base(lower)
	if reason, blocked := blockedMCPFetchExactFilenames[base]; blocked {
		return true, reason
	}

	// Check directory/path segment blocklist.
	for _, seg := range strings.Split(lower, "/") {
		if seg == "" {
			continue
		}
		if reason, blocked := blockedMCPFetchSegments[seg]; blocked {
			return true, reason
		}
	}

	// Check sensitive subtrees (enforce path boundaries around needles).
	for _, rule := range blockedMCPFetchSubtrees {
		if matchesSubtree(lower, rule.needle) {
			return true, rule.reason
		}
	}
	return false, ""
}

func matchesSubtree(lowerPath, needle string) bool {
	if strings.HasSuffix(needle, "/") {
		return strings.HasPrefix(lowerPath, needle) || strings.Contains(lowerPath, needle)
	}
	if strings.HasPrefix(needle, "/") {
		if lowerPath == needle || strings.HasPrefix(lowerPath, needle+"/") {
			return true
		}
		return false
	}
	// Relative subtree needle (e.g. "windows/system32" or "appdata/roaming/linzhuo"):
	// require either start of path or preceding '/', and end of path or trailing '/'.
	start := 0
	for {
		idx := strings.Index(lowerPath[start:], needle)
		if idx < 0 {
			return false
		}
		abs := start + idx
		end := abs + len(needle)
		leftOK := abs == 0 || lowerPath[abs-1] == '/'
		rightOK := end == len(lowerPath) || lowerPath[end] == '/'
		if leftOK && rightOK {
			return true
		}
		start = abs + 1
	}
}

// ResolveMCPFetchFile validates rawPath (or shorthand "latest-download"),
// resolves symlinks, enforces the security blocklist on both input and resolved
// paths, and opens the target regular file if within MaxMCPFetchFileBytes.
func ResolveMCPFetchFile(rawPath string, downloadsOverride string, serviceMode bool) (*os.File, os.FileInfo, string, error) {
	return ResolveMCPFetchFileWithLimit(rawPath, downloadsOverride, serviceMode, MaxMCPFetchFileBytes)
}

// ResolveMCPFetchFileWithLimit validates rawPath (or shorthand "latest-download")
// and opens the target regular file if its size does not exceed maxBytes.
func ResolveMCPFetchFileWithLimit(rawPath string, downloadsOverride string, serviceMode bool, maxBytes int64) (*os.File, os.FileInfo, string, error) {
	if maxBytes <= 0 {
		maxBytes = MaxMCPFetchFileBytes
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(trimmed) > maxMCPFetchPathLen || strings.ContainsRune(trimmed, 0) {
		return nil, nil, "", errors.New("远程文件路径无效")
	}

	if strings.EqualFold(trimmed, "latest-download") || strings.EqualFold(trimmed, "latest_download") {
		return openLatestDownloadFile(downloadsOverride, serviceMode, maxBytes)
	}

	candidate := trimmed
	if candidate == "~" || strings.HasPrefix(candidate, "~/") || strings.HasPrefix(candidate, `~\`) {
		home, err := resolveMCPHomeDirFunc(serviceMode)
		if err != nil || strings.TrimSpace(home) == "" {
			return nil, nil, "", errors.New("无法定位远程用户主目录")
		}
		rest := strings.TrimLeft(candidate[1:], `/\`)
		candidate = filepath.Join(home, rest)
	}

	if !filepath.IsAbs(candidate) {
		return nil, nil, "", errors.New("请提供远程文件的绝对路径，或使用 latest-download 获取最新下载文件")
	}

	if blocked, reason := IsBlockedMCPFetchPath(candidate); blocked {
		return nil, nil, "", fmt.Errorf("安全策略拒绝读取敏感路径（%s）", reason)
	}

	cleaned := filepath.Clean(candidate)
	if blocked, reason := IsBlockedMCPFetchPath(cleaned); blocked {
		return nil, nil, "", fmt.Errorf("安全策略拒绝读取敏感路径（%s）", reason)
	}

	resolved, err := evalMCPSymlinksFunc(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, "", errors.New("远程文件不存在")
		}
		return nil, nil, "", errors.New("无法访问目标远程文件")
	}

	if blocked, reason := IsBlockedMCPFetchPath(resolved); blocked {
		return nil, nil, "", fmt.Errorf("安全策略拒绝读取敏感目标路径（%s）", reason)
	}

	linfo, err := os.Lstat(resolved)
	if err != nil {
		return nil, nil, "", errors.New("无法读取远程文件属性")
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, "", errors.New("仅允许读取普通文件，不支持目录或特殊文件")
	}
	if linfo.Size() > maxBytes {
		return nil, nil, "", fmt.Errorf("文件大小超过单次读取上限（最大 %d MiB）", maxBytes>>20)
	}

	f, err := os.Open(resolved)
	if err != nil {
		return nil, nil, "", errors.New("无法打开目标远程文件")
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, "", errors.New("无法验证目标远程文件")
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, "", errors.New("仅允许读取普通文件")
	}
	if finfo.Size() > maxBytes {
		_ = f.Close()
		return nil, nil, "", fmt.Errorf("文件大小超过单次读取上限（最大 %d MiB）", maxBytes>>20)
	}
	return f, finfo, filepath.Base(resolved), nil
}

func isIgnoredDownloadEntry(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	low := strings.ToLower(name)
	switch low {
	case "desktop.ini", "thumbs.db", ".ds_store":
		return true
	}
	for _, suffix := range []string{".crdownload", ".part", ".tmp", ".download", ".opdownload"} {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	return false
}

func openLatestDownloadFile(downloadsOverride string, serviceMode bool, maxBytes int64) (*os.File, os.FileInfo, string, error) {
	dir := strings.TrimSpace(downloadsOverride)
	if dir == "" {
		var err error
		dir, err = resolveMCPDownloadsDirFunc(serviceMode)
		if err != nil || strings.TrimSpace(dir) == "" {
			dir, err = transfer.Downloads()
			if err != nil || strings.TrimSpace(dir) == "" {
				return nil, nil, "", errors.New("无法定位远程 Downloads 目录")
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, "", errors.New("无法读取远程 Downloads 目录")
	}

	var bestPath string
	var bestMod time.Time
	for _, entry := range entries {
		if entry.IsDir() || isIgnoredDownloadEntry(entry.Name()) {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		if blocked, _ := IsBlockedMCPFetchPath(full); blocked {
			continue
		}
		resolved, err := evalMCPSymlinksFunc(full)
		if err != nil {
			continue
		}
		if blocked, _ := IsBlockedMCPFetchPath(resolved); blocked {
			continue
		}
		info, err := os.Lstat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
			continue
		}
		if bestPath == "" || info.ModTime().After(bestMod) {
			bestPath = resolved
			bestMod = info.ModTime()
		}
	}
	if bestPath == "" {
		return nil, nil, "", errors.New("远程 Downloads 目录中没有可读取的最新文件")
	}
	return ResolveMCPFetchFileWithLimit(bestPath, downloadsOverride, serviceMode, maxBytes)
}

// MCPFileEntry describes one safe entry returned by mcp-list-files.
type MCPFileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

type mcpListFilesRequest struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Dir   string `json:"dir,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

type mcpListFilesResponse struct {
	Type      string         `json:"type"`
	ID        string         `json:"id"`
	OK        bool           `json:"ok"`
	Dir       string         `json:"dir,omitempty"`
	Entries   []MCPFileEntry `json:"entries,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// ListMCPFiles safely lists non-sensitive entries inside rawDir (or shorthands
// "" / "downloads" / "linzhuo"), enforcing the same path and symlink blocklist
// as ResolveMCPFetchFile.
func ListMCPFiles(rawDir, downloadsOverride string, serviceMode bool, limit int) (string, []MCPFileEntry, bool, error) {
	if limit <= 0 {
		limit = defaultMCPListFilesCap
	}
	if limit > maxMCPListFilesCap {
		limit = maxMCPListFilesCap
	}
	trimmed := strings.TrimSpace(rawDir)
	if len(trimmed) > maxMCPFetchPathLen || strings.ContainsRune(trimmed, 0) {
		return "", nil, false, errors.New("远程目录路径无效")
	}

	resolveDownloads := func() (string, error) {
		if d := strings.TrimSpace(downloadsOverride); d != "" {
			return d, nil
		}
		if d, err := resolveMCPDownloadsDirFunc(serviceMode); err == nil && strings.TrimSpace(d) != "" {
			return d, nil
		}
		return transfer.Downloads()
	}

	var candidate string
	switch strings.ToLower(trimmed) {
	case "", "downloads":
		d, err := resolveDownloads()
		if err != nil || strings.TrimSpace(d) == "" {
			return "", nil, false, errors.New("无法定位远程 Downloads 目录")
		}
		candidate = d
	case "linzhuo", "downloads/linzhuo":
		d, err := resolveDownloads()
		if err != nil || strings.TrimSpace(d) == "" {
			return "", nil, false, errors.New("无法定位远程 Downloads 目录")
		}
		candidate = filepath.Join(d, "Linzhuo")
	default:
		candidate = trimmed
		if candidate == "~" || strings.HasPrefix(candidate, "~/") || strings.HasPrefix(candidate, `~\`) {
			home, err := resolveMCPHomeDirFunc(serviceMode)
			if err != nil || strings.TrimSpace(home) == "" {
				return "", nil, false, errors.New("无法定位远程用户主目录")
			}
			candidate = filepath.Join(home, strings.TrimLeft(candidate[1:], `/\`))
		}
	}

	if !filepath.IsAbs(candidate) {
		return "", nil, false, errors.New("请提供远程目录的绝对路径，或使用 \"downloads\" / \"linzhuo\"")
	}
	if blocked, reason := IsBlockedMCPFetchPath(candidate); blocked {
		return "", nil, false, fmt.Errorf("安全策略拒绝访问敏感目录（%s）", reason)
	}
	cleaned := filepath.Clean(candidate)
	if blocked, reason := IsBlockedMCPFetchPath(cleaned); blocked {
		return "", nil, false, fmt.Errorf("安全策略拒绝访问敏感目录（%s）", reason)
	}
	resolvedDir, err := evalMCPSymlinksFunc(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, false, errors.New("远程目录不存在")
		}
		return "", nil, false, errors.New("无法访问目标远程目录")
	}
	if blocked, reason := IsBlockedMCPFetchPath(resolvedDir); blocked {
		return "", nil, false, fmt.Errorf("安全策略拒绝访问敏感目标目录（%s）", reason)
	}
	dinfo, err := os.Stat(resolvedDir)
	if err != nil || !dinfo.IsDir() {
		return "", nil, false, errors.New("目标路径不是目录")
	}

	dirEntries, err := os.ReadDir(resolvedDir)
	if err != nil {
		return "", nil, false, errors.New("无法读取远程目录内容")
	}

	type sortableEntry struct {
		entry   MCPFileEntry
		modTime time.Time
	}
	items := make([]sortableEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if isIgnoredDownloadEntry(name) {
			continue
		}
		full := filepath.Join(resolvedDir, name)
		if blocked, _ := IsBlockedMCPFetchPath(full); blocked {
			continue
		}
		resolvedEntry, err := evalMCPSymlinksFunc(full)
		if err != nil {
			continue
		}
		if blocked, _ := IsBlockedMCPFetchPath(resolvedEntry); blocked {
			continue
		}
		info, err := os.Lstat(resolvedEntry)
		if err != nil {
			continue
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			continue
		}
		items = append(items, sortableEntry{
			entry: MCPFileEntry{
				Name:    name,
				Path:    full,
				IsDir:   info.IsDir(),
				Size:    info.Size(),
				ModTime: info.ModTime().UTC().Format(time.RFC3339),
			},
			modTime: info.ModTime(),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].modTime.Equal(items[j].modTime) {
			return items[i].modTime.After(items[j].modTime)
		}
		return strings.ToLower(items[i].entry.Name) < strings.ToLower(items[j].entry.Name)
	})

	truncated := false
	if len(items) > limit {
		items = items[:limit]
		truncated = true
	}
	out := make([]MCPFileEntry, len(items))
	for i := range items {
		out[i] = items[i].entry
	}
	return resolvedDir, out, truncated, nil
}

func (s *session) handleMCPListFiles(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	if msgType != "mcp-list-files" {
		return false
	}
	if channel == nil || channel != s.controlDC.Load() || s.ctx.Err() != nil {
		return true
	}
	sendResp := func(resp mcpListFilesResponse) {
		resp.Type = "mcp-list-files-result"
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		const maxListFilesFrameBytes = 56 << 10
		raw, err := json.Marshal(resp)
		if err != nil {
			return
		}
		for len(raw) > maxListFilesFrameBytes && len(resp.Entries) > 1 {
			cut := len(resp.Entries) * 3 / 4
			if cut == len(resp.Entries) {
				cut--
			}
			resp.Entries = resp.Entries[:cut]
			resp.Truncated = true
			raw, err = json.Marshal(resp)
			if err != nil {
				return
			}
		}
		_ = channel.SendText(string(raw))
	}
	if len(data) > maxMCPFetchRequestBytes {
		sendResp(mcpListFilesResponse{OK: false, Error: "目录查询请求过大"})
		return true
	}
	var req mcpListFilesRequest
	if json.Unmarshal(data, &req) != nil {
		sendResp(mcpListFilesResponse{OK: false, Error: "目录查询参数无效"})
		return true
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || len(id) > maxMCPFetchIDLen {
		sendResp(mcpListFilesResponse{OK: false, Error: "目录查询请求 ID 无效"})
		return true
	}
	if s.host == nil || s.host.options.restrictedHost || !s.host.allowFiles() {
		sendResp(mcpListFilesResponse{ID: id, OK: false, Error: "被控端已关闭文件传输或当前模式不允许读取目录"})
		return true
	}
	if s.restrictedInput || s.browserShare {
		sendResp(mcpListFilesResponse{ID: id, OK: false, Error: "当前会话模式不允许查看目录"})
		return true
	}
	if s.curtainPending() {
		sendResp(mcpListFilesResponse{ID: id, OK: false, Error: "请先完成当前桌面连接后再查看目录"})
		return true
	}

	go func() {
		dir, entries, truncated, err := ListMCPFiles(req.Dir, s.host.options.downloads, s.host.options.serviceMode, req.Limit)
		if err != nil {
			sendResp(mcpListFilesResponse{ID: id, OK: false, Error: err.Error()})
			return
		}
		sendResp(mcpListFilesResponse{
			ID:        id,
			OK:        true,
			Dir:       dir,
			Entries:   entries,
			Truncated: truncated,
		})
	}()
	return true
}

// mcpFileDownload streams a validated remote file directly over HTTPS for MCP
// fetch_file (up to MaxMCPStreamFetchFileBytes), avoiding WebRTC DataChannel
// Base64 overhead and control-channel contention.
func (h *host) mcpFileDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		signaling.Error(w, http.StatusMethodNotAllowed, "文件下载须使用 GET")
		return
	}
	s := h.shareSession(w, r)
	if s == nil {
		return
	}
	if s.restrictedInput || s.browserShare {
		signaling.Error(w, http.StatusForbidden, "当前会话模式不允许读取远端文件")
		return
	}
	if s.curtainPending() {
		signaling.Error(w, http.StatusConflict, "请先完成当前桌面连接后再读取文件")
		return
	}

	rawPath := strings.TrimSpace(r.Header.Get(MCPFilePathHeader))
	if rawPath != "" {
		if unescaped, err := url.PathUnescape(rawPath); err == nil {
			rawPath = unescaped
		}
	} else {
		rawPath = strings.TrimSpace(r.URL.Query().Get("path"))
	}

	f, info, filename, err := ResolveMCPFetchFileWithLimit(rawPath, h.options.downloads, h.options.serviceMode, MaxMCPStreamFetchFileBytes)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	defer f.Close()

	size := info.Size()
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	var sniffBuf [512]byte
	if mimeType == "" && size > 0 {
		n, _ := f.ReadAt(sniffBuf[:], 0)
		if n > 0 {
			mimeType = http.DetectContentType(sniffBuf[:n])
		}
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	controller := http.NewResponseController(w)
	parent, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	_, track, stop, err := transfer.HTTPStream(parent, w)
	if err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动流式文件传输")
		return
	}
	defer stop()

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Linzhuo-Filename", url.PathEscape(filename))
	w.Header().Set("X-Linzhuo-Mime-Type", mimeType)
	w.WriteHeader(http.StatusOK)

	if size > 0 {
		_, _ = io.CopyN(w, track(f), size)
	}
	_ = controller.Flush()
}

func (s *session) handleMCPFetchFile(channel *webrtc.DataChannel, msgType string, data []byte) bool {
	if msgType != "mcp-fetch-file" {
		return false
	}
	if channel == nil || channel != s.controlDC.Load() || s.ctx.Err() != nil {
		return true
	}
	sendDone := func(done mcpFetchFileDone) {
		done.Type = "mcp-fetch-file-done"
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		if raw, err := json.Marshal(done); err == nil {
			_ = channel.SendText(string(raw))
		}
	}
	if len(data) > maxMCPFetchRequestBytes {
		sendDone(mcpFetchFileDone{OK: false, Error: "文件读取请求过大"})
		return true
	}
	var req mcpFetchFileRequest
	if json.Unmarshal(data, &req) != nil {
		sendDone(mcpFetchFileDone{OK: false, Error: "文件读取参数无效"})
		return true
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || len(id) > maxMCPFetchIDLen {
		sendDone(mcpFetchFileDone{OK: false, Error: "文件读取请求 ID 无效"})
		return true
	}
	if s.host == nil || s.host.options.restrictedHost || !s.host.allowFiles() {
		sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "被控端已关闭文件传输或当前模式不允许读取文件"})
		return true
	}
	if s.restrictedInput || s.browserShare {
		sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "当前会话模式不允许读取远端文件"})
		return true
	}
	if s.curtainPending() {
		sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "请先完成当前桌面连接后再读取文件"})
		return true
	}
	if !s.mcpFetchMu.TryLock() {
		sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "当前已有文件正在传输，请稍后重试"})
		return true
	}

	go func() {
		defer s.mcpFetchMu.Unlock()
		s.serveMCPFetchFile(channel, id, req.Path, sendDone)
	}()
	return true
}

func (s *session) serveMCPFetchFile(channel *webrtc.DataChannel, id, rawPath string, sendDone func(mcpFetchFileDone)) {
	f, info, filename, err := ResolveMCPFetchFile(rawPath, s.host.options.downloads, s.host.options.serviceMode)
	if err != nil {
		sendDone(mcpFetchFileDone{ID: id, OK: false, Error: err.Error()})
		return
	}
	defer f.Close()

	size := info.Size()
	totalChunks := 0
	if size > 0 {
		totalChunks = int((size + mcpFetchRawChunkBytes - 1) / mcpFetchRawChunkBytes)
	}

	hasher := sha256.New()
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	buf := make([]byte, mcpFetchRawChunkBytes)
	var written int64
	seq := 0

	for written < size {
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		// Backpressure: wait briefly if SCTP send buffer is full so control input never stalls.
		if !s.waitControlChannelDrain(channel) {
			return
		}
		toRead := len(buf)
		if rem := size - written; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, readErr := io.ReadFull(f, buf[:toRead])
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "读取远程文件失败"})
			return
		}
		if n == 0 {
			break
		}
		chunkBytes := buf[:n]
		if seq == 0 && mimeType == "" {
			sniff := chunkBytes
			if len(sniff) > 512 {
				sniff = sniff[:512]
			}
			mimeType = http.DetectContentType(sniff)
		}
		_, _ = hasher.Write(chunkBytes)
		frame := mcpFetchFileChunk{
			Type:  "mcp-fetch-file-chunk",
			ID:    id,
			Seq:   seq,
			Total: totalChunks,
			Data:  base64.StdEncoding.EncodeToString(chunkBytes),
		}
		rawFrame, marshalErr := json.Marshal(frame)
		if marshalErr != nil {
			sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "编码文件分片失败"})
			return
		}
		if err := channel.SendText(string(rawFrame)); err != nil {
			sendDone(mcpFetchFileDone{ID: id, OK: false, Error: "发送文件分片失败"})
			return
		}
		written += int64(n)
		seq++
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
	}

	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	sendDone(mcpFetchFileDone{
		ID:       id,
		OK:       true,
		Filename: filename,
		Size:     written,
		SHA256:   hex.EncodeToString(hasher.Sum(nil)),
		MimeType: mimeType,
	})
}

func (s *session) waitControlChannelDrain(channel *webrtc.DataChannel) bool {
	if channel.BufferedAmount() <= mcpFetchBufferedHighWater {
		return true
	}
	deadline := time.Now().Add(10 * time.Second)
	for channel.BufferedAmount() > mcpFetchBufferedHighWater {
		if s.ctx.Err() != nil || channel.ReadyState() != webrtc.DataChannelStateOpen || time.Now().After(deadline) {
			return false
		}
		select {
		case <-s.ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return true
}
