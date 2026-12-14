package host

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	ClipboardUploadPath   = "/files/clipboard/upload"
	ClipboardDownloadPath = "/files/clipboard/download"
	ClipboardManifestPath = "/files/clipboard/manifest"
)

type clipboardFileMeta struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	RelPath string `json:"relPath,omitempty"`
	IsDir   bool   `json:"isDir,omitempty"`
	Size    int64  `json:"size"`
}

type copiedClipboardFile struct {
	meta clipboardFileMeta
	path string
}

type clipboardCopiedBatch struct {
	id       string
	files    map[string]copiedClipboardFile
	manifest []clipboardFileMeta
}

type clipboardPasteBatch struct {
	id        string
	ctx       context.Context
	cancel    context.CancelFunc
	rootDir   string
	fileMode  os.FileMode
	paths     []string
	topSeen   map[string]struct{}
	count     int
	uploading bool
}

type clipboardFileStore struct {
	mu      sync.Mutex
	pasted  map[string]string
	pasting *clipboardPasteBatch
	copied  *clipboardCopiedBatch
}

func (s *clipboardFileStore) addPasted(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pasted == nil {
		s.pasted = make(map[string]string)
	}
	id := rand.Text()
	s.pasted[id] = path
	return id
}

func (s *clipboardFileStore) resolvePasted(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New("没有可粘贴的文件")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := make([]string, 0, len(ids))
	for _, id := range ids {
		p, ok := s.pasted[id]
		if !ok {
			return nil, errors.New("待粘贴的文件已失效，请重新粘贴")
		}
		paths = append(paths, p)
	}
	return paths, nil
}

func (s *clipboardFileStore) beginPasteUpload(ctx context.Context, id string) (*clipboardPasteBatch, error) {
	var replaced *clipboardPasteBatch
	defer func() {
		if replaced != nil {
			replaced.discard()
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.pasting != nil && s.pasting.uploading {
		return nil, errors.New("另一次剪贴板文件传输正在进行")
	}
	if s.pasting != nil && s.pasting.id != id {
		replaced, s.pasting = s.pasting, nil
	}
	if s.pasting == nil {
		batchCtx, cancel := context.WithCancel(ctx)
		s.pasting = &clipboardPasteBatch{id: id, ctx: batchCtx, cancel: cancel}
	}
	s.pasting.uploading = true
	return s.pasting, nil
}

func (s *clipboardFileStore) finishPasteUpload(batch *clipboardPasteBatch, topPath string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pasting != batch {
		return false
	}
	batch.uploading = false
	if batch.ctx.Err() != nil || topPath == "" {
		return false
	}
	batch.count++
	if batch.topSeen == nil {
		batch.topSeen = make(map[string]struct{})
	}
	if _, exists := batch.topSeen[topPath]; !exists {
		batch.topSeen[topPath] = struct{}{}
		batch.paths = append(batch.paths, topPath)
	}
	return true
}

func (s *clipboardFileStore) takePastedBatch(id string, count int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	batch := s.pasting
	if batch == nil || batch.id != id || batch.uploading || batch.count == 0 || len(batch.paths) == 0 ||
		(count != 0 && batch.count != count) {
		return nil, errors.New("这批文件尚未传完或已失效，请重新粘贴")
	}
	s.pasting = nil
	batch.cancel()
	return batch.paths, nil
}

func (s *clipboardFileStore) discardPastedBatch(id string) {
	s.mu.Lock()
	batch := s.pasting
	if batch == nil || (id != "" && id != batch.id) {
		s.mu.Unlock()
		return
	}
	s.pasting = nil
	s.mu.Unlock()
	batch.discard()
}

func (batch *clipboardPasteBatch) discard() {
	batch.cancel()
	if batch.rootDir != "" {
		_ = os.RemoveAll(batch.rootDir)
	}
	for _, path := range batch.paths {
		_ = os.RemoveAll(path)
		_ = os.Remove(filepath.Dir(path))
	}
}

func prepareClipboardCopy(ctx context.Context, paths []string) (*clipboardCopiedBatch, error) {
	entries, err := transfer.ExpandClipboardPaths(ctx, paths)
	if err != nil {
		return nil, err
	}
	batch := &clipboardCopiedBatch{
		id:       rand.Text(),
		files:    make(map[string]copiedClipboardFile, len(entries)),
		manifest: make([]clipboardFileMeta, 0, len(entries)),
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := rand.Text()
		meta := clipboardFileMeta{
			ID:      id,
			Name:    entry.Name,
			RelPath: entry.RelPath,
			IsDir:   entry.IsDir,
			Size:    entry.Size,
		}
		batch.manifest = append(batch.manifest, meta)
		batch.files[id] = copiedClipboardFile{meta: meta, path: entry.Path}
	}
	if len(batch.manifest) == 0 {
		return nil, errors.New("未找到可复制的文件或文件夹")
	}
	return batch, nil
}

func (s *clipboardFileStore) setCopied(batch *clipboardCopiedBatch) {
	s.mu.Lock()
	s.copied = batch
	s.mu.Unlock()
}

func (s *clipboardFileStore) copiedManifest(id string) []clipboardFileMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.copied == nil || id != s.copied.id {
		return nil
	}
	return s.copied.manifest
}

func (s *clipboardFileStore) getCopied(id string) (copiedClipboardFile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.copied == nil {
		return copiedClipboardFile{}, false
	}
	entry, ok := s.copied.files[id]
	return entry, ok
}

func clipboardPasteDir() (string, os.FileMode, error) {
	if capture.IsRunningAsSystem() {
		if svcDir := diag.ServiceDataDir(); svcDir != "" {
			dir := filepath.Join(svcDir, "ClipboardPaste", rand.Text())
			if err := os.MkdirAll(dir, 0o755); err == nil {
				return dir, 0o644, nil
			}
		}
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", 0, err
	}
	dir := filepath.Join(cache, "Linzhuo", "ClipboardPaste", rand.Text())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	return dir, 0o600, nil
}

// CleanupClipboardCache removes old temporary clipboard paste/pull files on startup.
func CleanupClipboardCache() {
	if svcDir := diag.ServiceDataDir(); svcDir != "" && capture.IsRunningAsSystem() {
		_ = os.RemoveAll(filepath.Join(svcDir, "ClipboardPaste"))
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return
	}
	for _, sub := range []string{"ClipboardPaste", "ClipboardPull"} {
		_ = os.RemoveAll(filepath.Join(cache, "Linzhuo", sub))
	}
}

func (h *host) clipboardSession(w http.ResponseWriter, r *http.Request, problem string) *session {
	source, ok := localRequester(w, r)
	if !ok {
		return nil
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if s == nil || s.ctx.Err() != nil || s.source != source || s.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), s.token) {
		signaling.Error(w, http.StatusUnauthorized, problem)
		return nil
	}
	return s
}

func (h *host) clipboardUpload(w http.ResponseWriter, r *http.Request) {
	s := h.clipboardSession(w, r, "请在当前远控会话中粘贴文件")
	if s == nil {
		return
	}
	select {
	case <-s.connected:
	default:
		signaling.Error(w, http.StatusConflict, "请等待远控连接建立后再粘贴文件")
		return
	}
	if r.ContentLength < 0 {
		signaling.Error(w, http.StatusLengthRequired, "无法确定剪贴板文件大小")
		return
	}
	contentType, _, typeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typeErr != nil || contentType != sharedMediaType {
		signaling.Error(w, http.StatusUnsupportedMediaType, "剪贴板文件传输请求格式无效")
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
		if err != nil {
			signaling.Error(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	isDir := r.Header.Get(transfer.EntryKindHeader) == "dir"
	if isDir && relPath == "" {
		relPath = name
	}
	batchID := r.Header.Get(transfer.ClipboardBatchHeader)
	if batchID != "" && !validClipboardID(batchID) {
		signaling.Error(w, http.StatusBadRequest, "剪贴板传输批次无效")
		return
	}
	controller := http.NewResponseController(w)
	if controller.SetReadDeadline(time.Time{}) != nil || controller.SetWriteDeadline(time.Time{}) != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法启动剪贴板文件传输")
		return
	}
	parent := s.ctx
	var batch *clipboardPasteBatch
	defer func() {
		if batch != nil {
			s.clipFiles.finishPasteUpload(batch, "")
		}
	}()
	if batchID != "" {
		batch, err = s.clipFiles.beginPasteUpload(s.ctx, batchID)
		if err != nil {
			signaling.Error(w, http.StatusConflict, err.Error())
			return
		}
		parent = batch.ctx
	}
	streamCtx, track, stop := transfer.WithActivityTimeout(parent)
	defer stop()
	defer interruptFileIO(streamCtx, controller.SetReadDeadline)()

	var (
		dir      string
		fileMode os.FileMode
		dirMode  os.FileMode = 0o700
		ownedDir bool
		target   string
		topPath  string
	)
	if batch != nil && relPath != "" {
		if batch.rootDir == "" {
			rootDir, mode, dErr := clipboardPasteDir()
			if dErr != nil {
				signaling.Error(w, http.StatusInternalServerError, "无法创建剪贴板文件暂存目录")
				return
			}
			batch.rootDir = rootDir
			batch.fileMode = mode
		}
		dir = batch.rootDir
		fileMode = batch.fileMode
		if fileMode&0o044 != 0 {
			dirMode = 0o755
		}
		target = filepath.Join(dir, filepath.FromSlash(relPath))
		topPath = filepath.Join(dir, transfer.TopLevelSegment(relPath))
	} else {
		dir, fileMode, err = clipboardPasteDir()
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法创建剪贴板文件暂存目录")
			return
		}
		ownedDir = true
		if fileMode&0o044 != 0 {
			dirMode = 0o755
		}
		if relPath != "" {
			target = filepath.Join(dir, filepath.FromSlash(relPath))
			topPath = filepath.Join(dir, transfer.TopLevelSegment(relPath))
		} else {
			target = filepath.Join(dir, name)
			topPath = target
		}
	}
	keep := false
	defer func() {
		if !keep {
			if ownedDir {
				_ = os.RemoveAll(dir)
			} else if target != "" && !isDir {
				_ = os.Remove(target)
			}
		}
	}()

	var written int64
	if isDir {
		if err := os.MkdirAll(target, dirMode); err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法创建剪贴板文件夹")
			return
		}
	} else {
		if spaceErr := transfer.EnsureFreeSpace(dir, r.ContentLength); spaceErr != nil {
			signaling.Error(w, http.StatusInsufficientStorage, spaceErr.Error())
			return
		}
		if err := os.MkdirAll(filepath.Dir(target), dirMode); err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法创建剪贴板子目录")
			return
		}
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法保存剪贴板文件")
			return
		}
		var copyErr error
		written, copyErr = io.CopyN(file, track(r.Body), r.ContentLength)
		if copyErr == nil {
			copyErr = file.Sync()
		}
		closeErr := file.Close()
		if err := errors.Join(copyErr, closeErr, streamCtx.Err(), r.Context().Err()); err != nil {
			signaling.Error(w, http.StatusBadRequest, "剪贴板文件传输未完成，请检查连接与磁盘空间")
			return
		}
	}
	_ = controller.SetWriteDeadline(time.Now().Add(20 * time.Second))
	var id string
	if batch == nil {
		id = s.clipFiles.addPasted(topPath)
	} else {
		stored := s.clipFiles.finishPasteUpload(batch, topPath)
		batch = nil
		if !stored {
			signaling.Error(w, http.StatusConflict, "剪贴板文件传输已取消")
			return
		}
		id = rand.Text()
	}
	keep = true
	signaling.JSON(w, http.StatusOK, clipboardFileMeta{
		ID:      id,
		Name:    name,
		RelPath: relPath,
		IsDir:   isDir,
		Size:    written,
	})
}

func (h *host) clipboardDiscardBatch(w http.ResponseWriter, r *http.Request) {
	s := h.clipboardSession(w, r, "请在当前远控会话中取消文件传输")
	if s == nil {
		return
	}
	id := r.Header.Get(transfer.ClipboardBatchHeader)
	if !validClipboardID(id) {
		signaling.Error(w, http.StatusBadRequest, "剪贴板传输批次无效")
		return
	}
	s.clipFiles.discardPastedBatch(id)
	w.WriteHeader(http.StatusNoContent)
}

func (h *host) clipboardManifest(w http.ResponseWriter, r *http.Request) {
	s := h.clipboardSession(w, r, "请在当前远控会话中复制文件")
	if s == nil {
		return
	}
	id := r.URL.Query().Get("batch")
	manifest := s.clipFiles.copiedManifest(id)
	if len(manifest) == 0 {
		signaling.Error(w, http.StatusNotFound, "这批剪贴板文件已过期，请重新复制")
		return
	}
	controller := http.NewResponseController(w)
	now := time.Now()
	if err := controller.SetWriteDeadline(now.Add(transfer.Timeout)); err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法发送剪贴板文件清单")
		return
	}
	defer interruptFileIO(s.ctx, controller.SetWriteDeadline)()
	refreshAt := now.Add(time.Second)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.WriteString(w, "["); err != nil {
		return
	}
	encoder := json.NewEncoder(w)
	for i, file := range manifest {
		if now := time.Now(); !now.Before(refreshAt) {
			if controller.SetWriteDeadline(now.Add(transfer.Timeout)) != nil {
				return
			}
			refreshAt = now.Add(time.Second)
		}
		if r.Context().Err() != nil || s.ctx.Err() != nil {
			return
		}
		if i > 0 {
			if _, err := io.WriteString(w, ","); err != nil {
				return
			}
		}
		if err := encoder.Encode(file); err != nil {
			return
		}
	}
	_, _ = io.WriteString(w, "]")
}

func (h *host) clipboardDownload(w http.ResponseWriter, r *http.Request) {
	s := h.clipboardSession(w, r, "请在当前远控会话中复制文件")
	if s == nil {
		return
	}
	id := r.URL.Query().Get("id")
	entry, found := s.clipFiles.getCopied(id)
	if !found {
		signaling.Error(w, http.StatusNotFound, "剪贴板文件已过期，请重新复制")
		return
	}
	file, err := os.Open(entry.path)
	if err != nil {
		signaling.Error(w, http.StatusNotFound, "无法读取被控端剪贴板文件")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.meta.Size {
		signaling.Error(w, http.StatusBadRequest, "文件状态已变化，请重新复制")
		return
	}
	controller := http.NewResponseController(w)
	if controller.SetWriteDeadline(time.Time{}) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法发送剪贴板文件")
		return
	}
	streamCtx, track, stop := transfer.WithActivityTimeout(s.ctx)
	defer stop()
	defer interruptFileIO(streamCtx, controller.SetWriteDeadline)()

	w.Header().Set("Content-Type", sharedMediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, track(file), info.Size())
}
