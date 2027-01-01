package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	// MaxFSListEntries caps the number of directory entries returned by /fs/list.
	MaxFSListEntries = 2000
	// MaxFSPreviewImageBytes caps raster image previews served by /fs/preview.
	MaxFSPreviewImageBytes = 4 << 20
	// MaxFSPreviewTextBytes caps UTF-8 text/code/log previews served by /fs/preview.
	MaxFSPreviewTextBytes = 512 << 10
	// maxFSReadDirScan bounds directory reads in huge directories while still
	// discovering subdirectories before sorting and truncating to MaxFSListEntries.
	maxFSReadDirScan    = 10000
	maxFSPathLen        = 4096
	fsCopyBufSize       = 256 << 10
	fsPreviewSniffBytes = 8 << 10
)

// FSRoot describes a quick-access folder or logical volume root.
type FSRoot struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // "quick" or "drive"
	Path  string `json:"path"`
}

// FSRootsResponse is returned by GET /fs/roots and GET /api/fs/local/roots.
type FSRootsResponse struct {
	OS        string   `json:"os"`
	Separator string   `json:"separator"`
	Roots     []FSRoot `json:"roots"`
}

// FSEntry describes one file or directory entry inside a listed directory.
type FSEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
	Ext     string `json:"ext"`
}

// FSListResponse is returned by GET /fs/list and GET /api/fs/local/list.
type FSListResponse struct {
	Path      string    `json:"path"`
	Parent    string    `json:"parent"`
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated"`
}

// FSUploadResponse is returned by POST /fs/upload.
type FSUploadResponse struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FSNodeResponse is returned by POST /fs/mkdir and POST /fs/rename.
type FSNodeResponse struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// FSDeleteResponse is returned by POST /fs/delete.
type FSDeleteResponse struct {
	Deleted bool   `json:"deleted"`
	Path    string `json:"path"`
}

// FSError pairs a user-visible message with an HTTP status code.
type FSError struct {
	Status  int
	Message string
}

func (e *FSError) Error() string { return e.Message }

func fsErr(status int, msg string) error {
	return &FSError{Status: status, Message: msg}
}

// FSErrorStatus extracts the HTTP status code from err (defaulting to 500).
func FSErrorStatus(err error) int {
	var fe *FSError
	if errors.As(err, &fe) && fe.Status > 0 {
		return fe.Status
	}
	return http.StatusInternalServerError
}

func (h *host) registerFSBrowseRoutes(routes *http.ServeMux) {
	routes.HandleFunc("GET /fs/roots", h.handleFSRoots)
	routes.HandleFunc("GET /fs/list", h.handleFSList)
	routes.HandleFunc("GET /fs/download", h.handleFSDownload)
	routes.HandleFunc("GET /fs/preview", h.handleFSPreview)
	routes.HandleFunc("POST /fs/upload", h.handleFSUpload)
	routes.HandleFunc("POST /fs/mkdir", h.handleFSMkdir)
	routes.HandleFunc("POST /fs/rename", h.handleFSRename)
	routes.HandleFunc("POST /fs/delete", h.handleFSDelete)
}

// NewFSBrowseHandler constructs an HTTP handler exposing the host /fs/* routes
// with the same owner Bearer auth, restrictedHost, and DenyFiles enforcement.
func NewFSBrowseHandler(invite pairing.Invite, denyFiles bool, restricted bool) http.Handler {
	p := &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "lan", DenyFiles: denyFiles}}}
	h := &host{
		ctx:    context.Background(),
		invite: invite,
		options: Options{
			policy:         p,
			restrictedHost: restricted,
		},
	}
	mux := http.NewServeMux()
	h.registerFSBrowseRoutes(mux)
	return mux
}

func (h *host) fsAuthorize(w http.ResponseWriter, r *http.Request) (netip.Addr, bool) {
	if h.options.restrictedHost {
		signaling.Error(w, http.StatusForbidden, "当前被控模式不允许文件管理")
		return netip.Addr{}, false
	}
	source, ok := h.trustedToolRequest(w, r)
	if !ok {
		return netip.Addr{}, false
	}
	if !h.allowFiles() {
		signaling.Error(w, http.StatusForbidden, "机主已关闭文件传输权限")
		return netip.Addr{}, false
	}
	return source, true
}

func (h *host) handleFSRoots(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.fsAuthorize(w, r); !ok {
		return
	}
	signaling.JSON(w, http.StatusOK, FSListRoots(h.options.serviceMode))
}

func (h *host) handleFSList(w http.ResponseWriter, r *http.Request) {
	source, ok := h.fsAuthorize(w, r)
	if !ok {
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		roots := FSListRoots(h.options.serviceMode)
		if len(roots.Roots) > 0 {
			rawPath = roots.Roots[0].Path
		}
	}
	resp, err := FSListDir(rawPath)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "file",
		Peer:    source.String(),
		Action:  "file_browse",
		Outcome: "ok",
		Detail:  filepath.Base(resp.Path),
	})
	signaling.JSON(w, http.StatusOK, resp)
}

func (h *host) handleFSDownload(w http.ResponseWriter, r *http.Request) {
	source, ok := h.fsAuthorize(w, r)
	if !ok {
		return
	}
	rawPath := r.URL.Query().Get("path")
	file, info, resolved, err := FSOpenDownload(rawPath)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	defer file.Close()

	streamCtx, wrapReader, stop := beginFSStream(r.Context(), w)
	defer stop()

	filename := filepath.Base(resolved)
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "file",
		Peer:    source.String(),
		Action:  "file_download",
		Outcome: "ok",
		Detail:  filename,
	})
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	rs := &fsActivityReadSeeker{
		file:   file,
		reader: wrapReader(file),
		ctx:    streamCtx,
	}
	http.ServeContent(w, r.WithContext(streamCtx), filename, info.ModTime(), rs)
}

func (h *host) handleFSPreview(w http.ResponseWriter, r *http.Request) {
	source, ok := h.fsAuthorize(w, r)
	if !ok {
		return
	}
	rawPath := r.URL.Query().Get("path")
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "file",
		Peer:    source.String(),
		Action:  "file_preview",
		Outcome: "ok",
		Detail:  filepath.Base(strings.TrimSpace(rawPath)),
	})
	FSServePreview(w, r, rawPath)
}

func (h *host) handleFSUpload(w http.ResponseWriter, r *http.Request) {
	source, ok := h.fsAuthorize(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	dir := q.Get("dir")
	name := q.Get("name")
	overwrite := q.Get("overwrite") == "1" || strings.EqualFold(q.Get("overwrite"), "true")

	if r.ContentLength > transfer.MaxStreamBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "文件大小超过传输上限")
		return
	}

	streamCtx, wrapReader, stop := beginFSStream(r.Context(), w)
	defer stop()

	res, err := FSReceiveUpload(streamCtx, dir, name, overwrite, wrapReader(r.Body), r.ContentLength)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "file",
		Peer:    source.String(),
		Action:  "file_upload",
		Outcome: "ok",
		Detail:  res.Name,
	})
	signaling.JSON(w, http.StatusOK, res)
}

func (h *host) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.fsAuthorize(w, r); !ok {
		return
	}
	var req struct {
		Dir  string `json:"dir"`
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "新建文件夹参数无效")
		return
	}
	res, err := FSMkdir(req.Dir, req.Name)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, res)
}

func (h *host) handleFSRename(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.fsAuthorize(w, r); !ok {
		return
	}
	var req struct {
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "重命名参数无效")
		return
	}
	res, err := FSRename(req.Path, req.NewName)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, res)
}

func (h *host) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	source, ok := h.fsAuthorize(w, r)
	if !ok {
		return
	}
	var req struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "删除参数无效")
		return
	}
	home, _ := resolveMCPHomeDirFunc(h.options.serviceMode)
	res, err := FSDeleteWithHome(req.Path, req.Recursive, home)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	h.recordSecurityAudit(SecurityAuditEntry{
		Kind:    "file",
		Peer:    source.String(),
		Action:  "file_delete",
		Outcome: "ok",
		Detail:  filepath.Base(res.Path),
	})
	signaling.JSON(w, http.StatusOK, res)
}

// beginFSStream clears short signaling deadlines for streaming file I/O,
// falling back to activity-only timeouts when w is a test recorder.
func beginFSStream(parent context.Context, w http.ResponseWriter) (context.Context, func(io.Reader) io.Reader, func()) {
	ctx, wrap, stop, err := transfer.HTTPStream(parent, w)
	if err == nil {
		return ctx, wrap, stop
	}
	return transfer.WithActivityTimeout(parent)
}

type fsActivityReadSeeker struct {
	file   *os.File
	reader io.Reader
	ctx    context.Context
}

func (s *fsActivityReadSeeker) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.reader.Read(p)
}

func (s *fsActivityReadSeeker) Seek(offset int64, whence int) (int64, error) {
	return s.file.Seek(offset, whence)
}

// IsBlockedFSPath checks whether rawPath targets Linzhuo credentials/config,
// OS-sensitive paths, UNC shares, alternate data streams, or NUL bytes.
func IsBlockedFSPath(rawPath string) (bool, string) {
	return IsBlockedMCPFetchPath(rawPath)
}

// ValidateSingleName validates a single path component (filename or folder name)
// against traversal, separators, reserved device names, and blocked credential names.
func ValidateSingleName(name string) (string, error) {
	if name == "" || len(name) > 240 || !utf8.ValidString(name) {
		return "", fsErr(http.StatusBadRequest, "名称无效或过长")
	}
	if strings.ContainsRune(name, 0) {
		return "", fsErr(http.StatusBadRequest, "名称包含非法字符")
	}
	if strings.TrimSpace(name) != name || name == "." || name == ".." || strings.HasSuffix(name, ".") {
		return "", fsErr(http.StatusBadRequest, "名称格式无效")
	}
	if strings.ContainsAny(name, `<>:"/\|?*`) {
		return "", fsErr(http.StatusBadRequest, "名称不能包含路径分隔符或特殊字符")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", fsErr(http.StatusBadRequest, "名称包含非法控制字符")
		}
	}
	stem, _, _ := strings.Cut(name, ".")
	upperStem := strings.ToUpper(strings.TrimSpace(stem))
	switch upperStem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return "", fsErr(http.StatusBadRequest, "名称不能使用系统保留文件名")
	}
	if len(upperStem) > 3 && (strings.HasPrefix(upperStem, "COM") || strings.HasPrefix(upperStem, "LPT")) {
		digit, size := utf8.DecodeRuneInString(upperStem[3:])
		if size == len(upperStem[3:]) && strings.ContainsRune("123456789¹²³", digit) {
			return "", fsErr(http.StatusBadRequest, "名称不能使用系统保留文件名")
		}
	}
	lower := strings.ToLower(name)
	if reason, blocked := blockedMCPFetchExactFilenames[lower]; blocked {
		return "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止操作受保护文件（%s）", reason))
	}
	if reason, blocked := blockedMCPFetchSegments[lower]; blocked {
		return "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止操作受保护目录（%s）", reason))
	}
	return name, nil
}

// IsProtectedDeletePath refuses deletion of drive roots, user home root, OS
// system roots/subtrees, Linzhuo appdata, and config containers holding Linzhuo data.
func IsProtectedDeletePath(rawPath, homeDir string) (bool, string) {
	if blocked, reason := IsBlockedFSPath(rawPath); blocked {
		return true, reason
	}
	norm, ok := normalizeForProtection(rawPath)
	if !ok {
		return true, "invalid path"
	}

	// Root slash "/" or Windows drive root "c:/" or "c:".
	if norm == "/" {
		return true, "filesystem root"
	}
	if isWindowsDriveRoot(norm) {
		return true, "drive root"
	}

	normNoTrail := strings.TrimRight(norm, "/")
	if normNoTrail == "" {
		return true, "filesystem root"
	}

	// Protect user home root and every ancestor above it (e.g. C:\Users, /Users, /home).
	if homeNorm, ok := normalizeForProtection(homeDir); ok {
		homeNoTrail := strings.TrimRight(homeNorm, "/")
		if homeNoTrail != "" && homeNoTrail != "/" {
			if normNoTrail == homeNoTrail {
				return true, "user home directory"
			}
			if strings.HasPrefix(homeNoTrail, normNoTrail+"/") {
				return true, "ancestor of user home"
			}
		}
	}

	// Protect user config containers that store Linzhuo application data so
	// recursive deletion cannot wipe Linzhuo credentials via parent directories.
	for _, container := range []string{
		"/appdata",
		"/appdata/roaming",
		"/appdata/local",
		"/library",
		"/library/application support",
		"/.config",
	} {
		if strings.HasSuffix(normNoTrail, container) {
			return true, "application configuration root"
		}
	}

	withoutDrive := stripDrivePrefix(normNoTrail)

	// Exact-match top-level OS roots (subdirectories such as /tmp/foo remain deletable).
	switch withoutDrive {
	case "/", "/users", "/home", "/volumes", "/mnt", "/media", "/tmp", "/var",
		"/private", "/private/var", "/opt", "/srv", "/root", "/run",
		"/applications", "/library", "/cores",
		"/programdata", "/program files", "/program files (x86)", "/perflogs":
		return true, "operating system root directory"
	}

	// Protected OS subtrees (neither the directory nor anything inside may be deleted).
	for _, prefix := range []string{
		"/windows",
		"/system",
		"/etc",
		"/private/etc",
		"/bin",
		"/sbin",
		"/usr",
		"/boot",
		"/lib",
		"/lib64",
		"/proc",
		"/sys",
		"/dev",
		"/system volume information",
		"/recovery",
	} {
		if withoutDrive == prefix || strings.HasPrefix(withoutDrive, prefix+"/") {
			return true, "operating system directory"
		}
	}

	return false, ""
}

func normalizeForProtection(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", false
	}
	norm := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(norm, "//?/") {
		norm = strings.TrimPrefix(norm, "//?/")
	}
	cleaned := path.Clean(norm)
	lower := strings.ToLower(cleaned)
	if len(lower) == 2 && isASCIIAlpha(lower[0]) && lower[1] == ':' {
		lower += "/"
	}
	return lower, true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsDriveRoot(lowerClean string) bool {
	if len(lowerClean) == 2 && isASCIIAlpha(lowerClean[0]) && lowerClean[1] == ':' {
		return true
	}
	if len(lowerClean) == 3 && isASCIIAlpha(lowerClean[0]) && lowerClean[1] == ':' && lowerClean[2] == '/' {
		return true
	}
	return false
}

func stripDrivePrefix(lowerNoTrail string) string {
	if len(lowerNoTrail) >= 2 && isASCIIAlpha(lowerNoTrail[0]) && lowerNoTrail[1] == ':' {
		rest := lowerNoTrail[2:]
		if rest == "" {
			return "/"
		}
		if !strings.HasPrefix(rest, "/") {
			return "/" + rest
		}
		return rest
	}
	return lowerNoTrail
}

// FSListRoots returns quick user directories and logical drives/volumes.
func FSListRoots(serviceMode bool) FSRootsResponse {
	quick := platformFSQuickRoots(serviceMode)
	drives := platformFSDriveRoots()
	roots := make([]FSRoot, 0, len(quick)+len(drives))
	roots = append(roots, quick...)
	roots = append(roots, drives...)
	return FSRootsResponse{
		OS:        runtime.GOOS,
		Separator: string(os.PathSeparator),
		Roots:     roots,
	}
}

func validateAbsoluteDir(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(trimmed) > maxFSPathLen || strings.ContainsRune(trimmed, 0) {
		return "", fsErr(http.StatusBadRequest, "目录路径无效")
	}
	if !filepath.IsAbs(trimmed) {
		return "", fsErr(http.StatusBadRequest, "请提供绝对路径")
	}
	if blocked, reason := IsBlockedFSPath(trimmed); blocked {
		return "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止访问该路径（%s）", reason))
	}
	cleaned := filepath.Clean(trimmed)
	if blocked, reason := IsBlockedFSPath(cleaned); blocked {
		return "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止访问该路径（%s）", reason))
	}
	resolved, err := evalMCPSymlinksFunc(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fsErr(http.StatusNotFound, "目标路径不存在")
		}
		if errors.Is(err, os.ErrPermission) {
			return "", fsErr(http.StatusForbidden, "没有权限访问该目录")
		}
		return "", fsErr(http.StatusBadRequest, "无法访问目标路径")
	}
	if blocked, reason := IsBlockedFSPath(resolved); blocked {
		return "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止访问该路径（%s）", reason))
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fsErr(http.StatusNotFound, "目标目录不存在")
		}
		if errors.Is(err, os.ErrPermission) {
			return "", fsErr(http.StatusForbidden, "没有权限访问该目录")
		}
		return "", fsErr(http.StatusBadRequest, "无法读取目标目录信息")
	}
	if !info.IsDir() {
		return "", fsErr(http.StatusBadRequest, "目标路径不是文件夹")
	}
	return resolved, nil
}

func parentDirOf(cleanPath string) string {
	parent := filepath.Dir(cleanPath)
	if parent == cleanPath || parent == "." {
		return ""
	}
	return parent
}

// FSListDir reads and sorts entries in rawPath (directories first, then files
// alphabetically, case-insensitive) capped at MaxFSListEntries.
func FSListDir(rawPath string) (FSListResponse, error) {
	resolved, err := validateAbsoluteDir(rawPath)
	if err != nil {
		return FSListResponse{}, err
	}
	f, err := os.Open(resolved)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return FSListResponse{}, fsErr(http.StatusForbidden, "没有权限打开该目录")
		}
		return FSListResponse{}, fsErr(http.StatusInternalServerError, "打开目录失败")
	}
	defer f.Close()

	rawEntries, readErr := f.ReadDir(maxFSReadDirScan + 1)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		if errors.Is(readErr, os.ErrPermission) {
			return FSListResponse{}, fsErr(http.StatusForbidden, "没有权限读取该目录")
		}
		return FSListResponse{}, fsErr(http.StatusInternalServerError, "读取目录失败")
	}
	truncated := len(rawEntries) > maxFSReadDirScan
	if truncated {
		rawEntries = rawEntries[:maxFSReadDirScan]
	}

	type rawItem struct {
		entry os.DirEntry
		name  string
		lower string
		isDir bool
	}
	items := make([]rawItem, 0, len(rawEntries))
	for _, entry := range rawEntries {
		name := entry.Name()
		if name == "" {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if st, statErr := os.Stat(filepath.Join(resolved, name)); statErr == nil {
				isDir = st.IsDir()
			}
		}
		items = append(items, rawItem{
			entry: entry,
			name:  name,
			lower: strings.ToLower(name),
			isDir: isDir,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].isDir != items[j].isDir {
			return items[i].isDir
		}
		if items[i].lower != items[j].lower {
			return items[i].lower < items[j].lower
		}
		return items[i].name < items[j].name
	})

	if len(items) > MaxFSListEntries {
		items = items[:MaxFSListEntries]
		truncated = true
	}

	entries := make([]FSEntry, 0, len(items))
	for _, item := range items {
		fullPath := filepath.Join(resolved, item.name)
		var size int64
		var modTime string
		if info, infoErr := item.entry.Info(); infoErr == nil {
			if !item.isDir {
				size = info.Size()
			}
			modTime = info.ModTime().UTC().Format(time.RFC3339)
		}
		ext := ""
		if !item.isDir {
			ext = strings.ToLower(filepath.Ext(item.name))
		}
		entries = append(entries, FSEntry{
			Name:    item.name,
			Path:    fullPath,
			IsDir:   item.isDir,
			Size:    size,
			ModTime: modTime,
			Ext:     ext,
		})
	}

	return FSListResponse{
		Path:      resolved,
		Parent:    parentDirOf(resolved),
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

// FSOpenDownload validates rawPath against the security blocklist and opens the
// target regular file for streaming download without a small file size cap.
func FSOpenDownload(rawPath string) (*os.File, os.FileInfo, string, error) {
	return fsOpenRegularFile(rawPath, "下载")
}

func fsOpenRegularFile(rawPath, verb string) (*os.File, os.FileInfo, string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(trimmed) > maxFSPathLen || strings.ContainsRune(trimmed, 0) {
		return nil, nil, "", fsErr(http.StatusBadRequest, "文件路径无效")
	}
	if !filepath.IsAbs(trimmed) {
		return nil, nil, "", fsErr(http.StatusBadRequest, "请提供文件的绝对路径")
	}
	if blocked, reason := IsBlockedFSPath(trimmed); blocked {
		return nil, nil, "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止%s敏感文件（%s）", verb, reason))
	}
	cleaned := filepath.Clean(trimmed)
	if blocked, reason := IsBlockedFSPath(cleaned); blocked {
		return nil, nil, "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止%s敏感文件（%s）", verb, reason))
	}
	resolved, err := evalMCPSymlinksFunc(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, "", fsErr(http.StatusNotFound, "文件不存在")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, nil, "", fsErr(http.StatusForbidden, "没有权限访问目标文件")
		}
		return nil, nil, "", fsErr(http.StatusBadRequest, "无法访问目标文件")
	}
	if blocked, reason := IsBlockedFSPath(resolved); blocked {
		return nil, nil, "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止%s敏感文件（%s）", verb, reason))
	}
	linfo, err := os.Lstat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, "", fsErr(http.StatusNotFound, "文件不存在")
		}
		return nil, nil, "", fsErr(http.StatusBadRequest, "无法读取文件属性")
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, "", fsErr(http.StatusBadRequest, fmt.Sprintf("仅支持%s普通文件，不支持直接%s目录或特殊文件", verb, verb))
	}
	f, err := os.Open(resolved)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, nil, "", fsErr(http.StatusForbidden, "没有权限读取目标文件")
		}
		return nil, nil, "", fsErr(http.StatusInternalServerError, "无法打开目标文件")
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, "", fsErr(http.StatusBadRequest, fmt.Sprintf("仅支持%s普通文件", verb))
	}
	return f, finfo, resolved, nil
}

var safeFSPreviewImageExt = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".bmp":  "image/bmp",
	".ico":  "image/x-icon",
}

var safeFSPreviewTextExt = map[string]struct{}{
	".txt": {}, ".log": {}, ".md": {}, ".markdown": {},
	".json": {}, ".jsonl": {}, ".yaml": {}, ".yml": {},
	".toml": {}, ".ini": {}, ".conf": {}, ".cfg": {},
	".env": {}, ".csv": {}, ".tsv": {}, ".go": {},
	".js": {}, ".mjs": {}, ".cjs": {}, ".ts": {},
	".tsx": {}, ".jsx": {}, ".py": {}, ".sh": {},
	".bash": {}, ".zsh": {}, ".ps1": {}, ".bat": {},
	".cmd": {}, ".css": {}, ".scss": {}, ".less": {},
	".html": {}, ".htm": {}, ".xml": {}, ".svg": {},
	".sql": {}, ".c": {}, ".h": {}, ".cc": {},
	".cpp": {}, ".hpp": {}, ".rs": {}, ".java": {},
	".kt": {}, ".swift": {}, ".rb": {}, ".php": {},
	".lua": {}, ".vue": {}, ".svelte": {}, ".diff": {},
	".patch": {}, ".properties": {}, ".mod": {}, ".sum": {},
	".lock": {}, ".gitignore": {}, ".gitattributes": {}, ".editorconfig": {},
}

var nonPreviewableFSBinaryExt = map[string]struct{}{
	".pdf": {}, ".zip": {}, ".gz": {}, ".tgz": {}, ".tar": {},
	".7z": {}, ".rar": {}, ".bz2": {}, ".xz": {}, ".zst": {},
	".exe": {}, ".dll": {}, ".so": {}, ".dylib": {}, ".msi": {},
	".dmg": {}, ".iso": {}, ".apk": {}, ".ipa": {}, ".deb": {}, ".rpm": {},
	".mp3": {}, ".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {},
	".webm": {}, ".wav": {}, ".flac": {}, ".ogg": {}, ".m4a": {},
	".woff": {}, ".woff2": {}, ".ttf": {}, ".otf": {}, ".eot": {},
	".doc": {}, ".docx": {}, ".xls": {}, ".xlsx": {}, ".ppt": {}, ".pptx": {},
	".psd": {}, ".ai": {}, ".blend": {}, ".obj": {}, ".fbx": {},
	".wasm": {}, ".pyc": {}, ".class": {}, ".jar": {}, ".sqlite": {}, ".db": {}, ".bin": {},
}

func sniffSafeFSImageMIME(sample []byte) string {
	if len(sample) == 0 {
		return ""
	}
	detected := http.DetectContentType(sample)
	switch detected {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp", "image/x-icon":
		return detected
	case "image/vnd.microsoft.icon":
		return "image/x-icon"
	default:
		return ""
	}
}

func isValidFSPreviewUTF8(sample []byte, truncated bool) bool {
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	check := sample
	if truncated && len(check) > 0 {
		for trim := 0; trim < 3 && len(check) > 0 && !utf8.Valid(check); trim++ {
			check = check[:len(check)-1]
		}
	}
	return utf8.Valid(check)
}

func classifyFSPreview(filename string, size int64, sniff []byte) (string, string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	if mimeType, ok := safeFSPreviewImageExt[ext]; ok {
		if size > MaxFSPreviewImageBytes {
			return "", "", fsErr(http.StatusRequestEntityTooLarge, "文件过大，暂不支持预览，请直接下载")
		}
		return "image", mimeType, nil
	}
	if _, isBinaryExt := nonPreviewableFSBinaryExt[ext]; isBinaryExt {
		return "", "", fsErr(http.StatusUnsupportedMediaType, "暂不支持预览此文件类型")
	}
	if _, isTextExt := safeFSPreviewTextExt[ext]; isTextExt {
		if bytes.IndexByte(sniff, 0) >= 0 {
			return "", "", fsErr(http.StatusUnsupportedMediaType, "暂不支持预览此文件类型")
		}
		if size > MaxFSPreviewTextBytes {
			return "", "", fsErr(http.StatusRequestEntityTooLarge, "文件过大，暂不支持预览，请直接下载")
		}
		return "text", "text/plain; charset=utf-8", nil
	}
	if mimeType := sniffSafeFSImageMIME(sniff); mimeType != "" {
		if size > MaxFSPreviewImageBytes {
			return "", "", fsErr(http.StatusRequestEntityTooLarge, "文件过大，暂不支持预览，请直接下载")
		}
		return "image", mimeType, nil
	}
	if isValidFSPreviewUTF8(sniff, size > int64(len(sniff))) {
		if size > MaxFSPreviewTextBytes {
			return "", "", fsErr(http.StatusRequestEntityTooLarge, "文件过大，暂不支持预览，请直接下载")
		}
		return "text", "text/plain; charset=utf-8", nil
	}
	return "", "", fsErr(http.StatusUnsupportedMediaType, "暂不支持预览此文件类型")
}

// FSServePreview validates rawPath with the same security checks as FSOpenDownload
// and writes a safe, size-bounded raster image or UTF-8 text preview response.
func FSServePreview(w http.ResponseWriter, r *http.Request, rawPath string) {
	file, info, resolved, err := fsOpenRegularFile(rawPath, "预览")
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	defer file.Close()

	var sniffBuf [fsPreviewSniffBytes]byte
	n, readErr := io.ReadFull(file, sniffBuf[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		signaling.Error(w, http.StatusInternalServerError, "无法读取预览文件")
		return
	}
	sniff := sniffBuf[:n]

	kind, contentType, err := classifyFSPreview(filepath.Base(resolved), info.Size(), sniff)
	if err != nil {
		signaling.Error(w, FSErrorStatus(err), err.Error())
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法读取预览文件")
		return
	}

	filename := filepath.Base(resolved)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "inline; filename*=UTF-8''"+url.PathEscape(filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Linzhuo-Preview-Kind", kind)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead && info.Size() > 0 {
		_, _ = io.CopyN(w, file, info.Size())
	}
}

// FSReceiveUpload streams body to a temporary file inside dir and atomically
// publishes it under name (or an auto-suffixed name when overwrite is false).
func FSReceiveUpload(ctx context.Context, dir, name string, overwrite bool, body io.Reader, expectedSize int64) (FSUploadResponse, error) {
	if ctx.Err() != nil {
		return FSUploadResponse{}, fsErr(http.StatusConflict, "文件上传已取消")
	}
	resolvedDir, err := validateAbsoluteDir(dir)
	if err != nil {
		return FSUploadResponse{}, err
	}
	cleanName, err := ValidateSingleName(name)
	if err != nil {
		return FSUploadResponse{}, err
	}
	candidateTarget := filepath.Join(resolvedDir, cleanName)
	if blocked, reason := IsBlockedFSPath(candidateTarget); blocked {
		return FSUploadResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止写入受保护文件（%s）", reason))
	}
	if expectedSize > 0 {
		if err := transfer.EnsureFreeSpace(resolvedDir, expectedSize); err != nil {
			return FSUploadResponse{}, fsErr(http.StatusInsufficientStorage, err.Error())
		}
	}

	tmpFile, err := os.CreateTemp(resolvedDir, ".linzhuo-fs-*.part")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return FSUploadResponse{}, fsErr(http.StatusForbidden, "目标目录没有写入权限")
		}
		return FSUploadResponse{}, fsErr(http.StatusInternalServerError, "无法在目标目录创建临时文件")
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := make([]byte, fsCopyBufSize)
	written, copyErr := io.CopyBuffer(tmpFile, fsContextReader{ctx: ctx, r: body}, buf)
	if copyErr == nil && expectedSize >= 0 && written != expectedSize {
		copyErr = io.ErrUnexpectedEOF
	}
	if copyErr == nil && ctx.Err() == nil {
		copyErr = tmpFile.Sync()
	}
	closeErr := tmpFile.Close()
	if err := errors.Join(ctx.Err(), copyErr, closeErr); err != nil {
		if ctx.Err() != nil {
			return FSUploadResponse{}, fsErr(http.StatusConflict, "文件上传已取消")
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return FSUploadResponse{}, fsErr(http.StatusBadRequest, "文件上传未完成")
		}
		return FSUploadResponse{}, fsErr(http.StatusInternalServerError, "写入上传文件失败")
	}

	finalName, finalPath, pubErr := publishUploadedFile(ctx, resolvedDir, tmpPath, cleanName, overwrite)
	if pubErr != nil {
		return FSUploadResponse{}, pubErr
	}
	cleanupTmp = false
	return FSUploadResponse{
		Name: finalName,
		Path: finalPath,
		Size: written,
	}, nil
}

func publishUploadedFile(ctx context.Context, resolvedDir, tmpPath, cleanName string, overwrite bool) (string, string, error) {
	if overwrite {
		destPath := filepath.Join(resolvedDir, cleanName)
		if info, err := os.Lstat(destPath); err == nil {
			if info.IsDir() {
				return "", "", fsErr(http.StatusConflict, "目标位置已存在同名文件夹")
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if resolved, symErr := evalMCPSymlinksFunc(destPath); symErr == nil {
					if blocked, reason := IsBlockedFSPath(resolved); blocked {
						return "", "", fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止覆盖敏感目标（%s）", reason))
					}
				}
			}
		}
		if err := os.Rename(tmpPath, destPath); err != nil {
			if errors.Is(err, os.ErrPermission) {
				return "", "", fsErr(http.StatusForbidden, "没有权限覆盖目标文件")
			}
			return "", "", fsErr(http.StatusInternalServerError, "保存上传文件失败")
		}
		return cleanName, destPath, nil
	}

	ext := filepath.Ext(cleanName)
	if ext == cleanName {
		ext = ""
	}
	stem := strings.TrimSuffix(cleanName, ext)
	for attempt := 0; attempt <= 9999; attempt++ {
		if ctx.Err() != nil {
			return "", "", fsErr(http.StatusConflict, "文件上传已取消")
		}
		candidate := cleanName
		if attempt > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, attempt, ext)
		}
		destPath := filepath.Join(resolvedDir, candidate)
		if err := os.Link(tmpPath, destPath); err == nil {
			_ = os.Remove(tmpPath)
			return candidate, destPath, nil
		} else if errors.Is(err, os.ErrExist) {
			continue
		} else {
			// Fallback for filesystems without hard-link support (e.g. FAT32/exFAT).
			if _, statErr := os.Lstat(destPath); statErr == nil {
				continue
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return "", "", fsErr(http.StatusInternalServerError, "检查目标文件失败")
			}
			if renErr := os.Rename(tmpPath, destPath); renErr == nil {
				return candidate, destPath, nil
			} else if errors.Is(renErr, os.ErrExist) {
				continue
			} else if errors.Is(renErr, os.ErrPermission) {
				return "", "", fsErr(http.StatusForbidden, "目标目录没有写入权限")
			} else {
				return "", "", fsErr(http.StatusInternalServerError, "保存上传文件失败")
			}
		}
	}
	return "", "", fsErr(http.StatusConflict, "目标目录中同名文件过多")
}

// FSMkdir creates a new directory named name inside dir.
func FSMkdir(dir, name string) (FSNodeResponse, error) {
	resolvedDir, err := validateAbsoluteDir(dir)
	if err != nil {
		return FSNodeResponse{}, err
	}
	cleanName, err := ValidateSingleName(name)
	if err != nil {
		return FSNodeResponse{}, err
	}
	target := filepath.Join(resolvedDir, cleanName)
	if blocked, reason := IsBlockedFSPath(target); blocked {
		return FSNodeResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止创建受保护目录（%s）", reason))
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return FSNodeResponse{}, fsErr(http.StatusConflict, "同名文件或文件夹已存在")
		}
		if errors.Is(err, os.ErrPermission) {
			return FSNodeResponse{}, fsErr(http.StatusForbidden, "没有权限在此目录新建文件夹")
		}
		return FSNodeResponse{}, fsErr(http.StatusInternalServerError, "新建文件夹失败")
	}
	return FSNodeResponse{Name: cleanName, Path: target}, nil
}

// FSRename renames rawPath to newName within its existing parent directory.
func FSRename(rawPath, newName string) (FSNodeResponse, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(trimmed) > maxFSPathLen || strings.ContainsRune(trimmed, 0) {
		return FSNodeResponse{}, fsErr(http.StatusBadRequest, "原路径无效")
	}
	if !filepath.IsAbs(trimmed) {
		return FSNodeResponse{}, fsErr(http.StatusBadRequest, "请提供绝对路径")
	}
	home, _ := resolveMCPHomeDirFunc(false)
	if protected, reason := IsProtectedDeletePath(trimmed, home); protected {
		return FSNodeResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止重命名受保护路径（%s）", reason))
	}
	cleanNew, err := ValidateSingleName(newName)
	if err != nil {
		return FSNodeResponse{}, err
	}
	cleaned := filepath.Clean(trimmed)
	if protected, reason := IsProtectedDeletePath(cleaned, home); protected {
		return FSNodeResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止重命名受保护路径（%s）", reason))
	}
	parentRaw := filepath.Dir(cleaned)
	base := filepath.Base(cleaned)
	if parentRaw == cleaned || base == "" || base == "." || base == ".." {
		return FSNodeResponse{}, fsErr(http.StatusForbidden, "不允许重命名根目录")
	}
	parentResolved, err := validateAbsoluteDir(parentRaw)
	if err != nil {
		return FSNodeResponse{}, err
	}
	sourcePath := filepath.Join(parentResolved, base)
	if protected, reason := IsProtectedDeletePath(sourcePath, home); protected {
		return FSNodeResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止重命名受保护路径（%s）", reason))
	}
	if _, err := os.Lstat(sourcePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FSNodeResponse{}, fsErr(http.StatusNotFound, "目标文件或文件夹不存在")
		}
		return FSNodeResponse{}, fsErr(http.StatusBadRequest, "无法读取原文件信息")
	}
	destPath := filepath.Join(parentResolved, cleanNew)
	if blocked, reason := IsBlockedFSPath(destPath); blocked {
		return FSNodeResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止重命名为受保护名称（%s）", reason))
	}
	if base == cleanNew {
		return FSNodeResponse{Name: cleanNew, Path: destPath}, nil
	}
	// Allow case-only rename on case-insensitive OSes (Windows/macOS); otherwise reject collisions.
	caseOnlySame := (runtime.GOOS == "windows" || runtime.GOOS == "darwin") && strings.EqualFold(base, cleanNew)
	if !caseOnlySame {
		if _, err := os.Lstat(destPath); err == nil {
			return FSNodeResponse{}, fsErr(http.StatusConflict, "目标名称已存在")
		}
	}
	if err := os.Rename(sourcePath, destPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return FSNodeResponse{}, fsErr(http.StatusForbidden, "没有权限重命名目标项")
		}
		return FSNodeResponse{}, fsErr(http.StatusInternalServerError, "重命名失败")
	}
	return FSNodeResponse{Name: cleanNew, Path: destPath}, nil
}

// FSDelete removes a file or directory using the current user's home directory
// for root protection checks.
func FSDelete(rawPath string, recursive bool) (FSDeleteResponse, error) {
	home, _ := resolveMCPHomeDirFunc(false)
	return FSDeleteWithHome(rawPath, recursive, home)
}

// FSDeleteWithHome removes a file or directory while strictly refusing drive
// roots, home root, OS system directories, and Linzhuo application data.
func FSDeleteWithHome(rawPath string, recursive bool, homeDir string) (FSDeleteResponse, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(trimmed) > maxFSPathLen || strings.ContainsRune(trimmed, 0) {
		return FSDeleteResponse{}, fsErr(http.StatusBadRequest, "删除路径无效")
	}
	if !filepath.IsAbs(trimmed) {
		return FSDeleteResponse{}, fsErr(http.StatusBadRequest, "请提供绝对路径")
	}
	if protected, reason := IsProtectedDeletePath(trimmed, homeDir); protected {
		return FSDeleteResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止删除受保护路径（%s）", reason))
	}
	cleaned := filepath.Clean(trimmed)
	if protected, reason := IsProtectedDeletePath(cleaned, homeDir); protected {
		return FSDeleteResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止删除受保护路径（%s）", reason))
	}
	parentRaw := filepath.Dir(cleaned)
	base := filepath.Base(cleaned)
	if parentRaw == cleaned || base == "" || base == "." || base == ".." {
		return FSDeleteResponse{}, fsErr(http.StatusForbidden, "不允许删除根目录")
	}
	parentResolved, err := validateAbsoluteDir(parentRaw)
	if err != nil {
		return FSDeleteResponse{}, err
	}
	targetPath := filepath.Join(parentResolved, base)
	if protected, reason := IsProtectedDeletePath(targetPath, homeDir); protected {
		return FSDeleteResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止删除受保护路径（%s）", reason))
	}
	linfo, err := os.Lstat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FSDeleteResponse{}, fsErr(http.StatusNotFound, "目标文件或文件夹不存在")
		}
		if errors.Is(err, os.ErrPermission) {
			return FSDeleteResponse{}, fsErr(http.StatusForbidden, "没有权限访问目标路径")
		}
		return FSDeleteResponse{}, fsErr(http.StatusBadRequest, "无法读取目标文件属性")
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		if resolved, symErr := evalMCPSymlinksFunc(targetPath); symErr == nil {
			if protected, reason := IsProtectedDeletePath(resolved, homeDir); protected {
				return FSDeleteResponse{}, fsErr(http.StatusForbidden, fmt.Sprintf("安全策略禁止删除指向受保护路径的符号链接（%s）", reason))
			}
		}
		if err := os.Remove(targetPath); err != nil {
			return FSDeleteResponse{}, fsErr(http.StatusInternalServerError, "删除符号链接失败")
		}
		return FSDeleteResponse{Deleted: true, Path: targetPath}, nil
	}
	if linfo.IsDir() {
		if recursive {
			if err := os.RemoveAll(targetPath); err != nil {
				if errors.Is(err, os.ErrPermission) {
					return FSDeleteResponse{}, fsErr(http.StatusForbidden, "没有权限删除目标文件夹")
				}
				return FSDeleteResponse{}, fsErr(http.StatusInternalServerError, "删除文件夹失败")
			}
		} else {
			if err := os.Remove(targetPath); err != nil {
				if errors.Is(err, os.ErrPermission) {
					return FSDeleteResponse{}, fsErr(http.StatusForbidden, "没有权限删除目标文件夹")
				}
				return FSDeleteResponse{}, fsErr(http.StatusConflict, "文件夹非空，请确认递归删除")
			}
		}
		return FSDeleteResponse{Deleted: true, Path: targetPath}, nil
	}
	if err := os.Remove(targetPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return FSDeleteResponse{}, fsErr(http.StatusForbidden, "没有权限删除目标文件")
		}
		return FSDeleteResponse{}, fsErr(http.StatusInternalServerError, "删除文件失败")
	}
	return FSDeleteResponse{Deleted: true, Path: targetPath}, nil
}

type fsContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c fsContextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
