package viewer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

type clipboardFileItem = transfer.ClipboardItem

// Clipboard transfers report file counts as they finish. Legacy shells can
// still request an ordinary single JSON response.
type clipboardBatchReply struct {
	w          http.ResponseWriter
	stream     bool
	sent       bool
	state      clipboardProgress
	nextUpdate time.Time
}

type clipboardProgress transfer.ClipboardProgress

func (p *clipboardProgress) include(item clipboardFileItem) error {
	if item.RelPath != "" || item.IsDir {
		if _, err := transfer.ValidateRelPath(item.RelPath); err != nil || item.Folder || (item.IsDir && item.Size != 0) {
			return errors.New("远端剪贴板文件夹路径无效")
		}
		if item.IsDir {
			return nil
		}
	}
	files := 1
	if item.Folder {
		p.Folders++
		files = item.Files
		if item.WireSize <= item.Size || files < 0 {
			return errors.New("文件夹清单无效，请重新复制")
		}
	}
	if item.Size < 0 || item.Size > math.MaxInt64-p.TotalBytes || files > math.MaxInt-p.FilesTotal {
		return errors.New("剪贴板文件大小或数量无效")
	}
	p.FilesTotal += files
	p.TotalBytes += item.Size
	return nil
}

type clipboardBatchResult = transfer.ClipboardBatchResult

func (reply *clipboardBatchReply) event(value any) error {
	if !reply.sent {
		reply.w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		reply.sent = true
	}
	controller := http.NewResponseController(reply.w)
	_ = controller.SetWriteDeadline(time.Now().Add(20 * time.Second))
	defer controller.SetWriteDeadline(time.Time{})
	if err := json.NewEncoder(reply.w).Encode(value); err != nil {
		return err
	}
	return controller.Flush()
}

func (reply *clipboardBatchReply) progress(completed, total int) error {
	if !reply.stream {
		return nil
	}
	reply.state.Completed, reply.state.Total = completed, total
	reply.nextUpdate = time.Now().Add(150 * time.Millisecond)
	return reply.event(reply.state)
}

func (reply *clipboardBatchReply) advance(bytes int64, files int) error {
	reply.state.Bytes += bytes
	reply.state.FilesDone += files
	if !reply.stream || time.Now().Before(reply.nextUpdate) {
		return nil
	}
	return reply.progress(reply.state.Completed, reply.state.Total)
}

func (reply *clipboardBatchReply) startItem(i, total int, item clipboardFileItem) error {
	reply.state.Name = item.Name
	return reply.progress(i, total)
}

func (reply *clipboardBatchReply) endItem(i, total int, item clipboardFileItem) error {
	if !item.Folder && !item.IsDir {
		reply.state.FilesDone++
	}
	if i+1 == total {
		return reply.progress(total, total)
	}
	return nil
}

func (reply *clipboardBatchReply) finish(result clipboardBatchResult) error {
	if reply.stream {
		result.Done = true
		return reply.event(result)
	}
	reply.w.Header().Set("Content-Type", "application/json; charset=utf-8")
	return json.NewEncoder(reply.w).Encode(result)
}

func (reply *clipboardBatchReply) fail(status int, message string) {
	if reply.sent {
		_ = reply.finish(clipboardBatchResult{Error: message})
		return
	}
	signaling.Error(reply.w, status, message)
}

func (d *desktopEndpoints) clipboardPasteFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite      string `json:"invite"`
		Session     string `json:"session"`
		UseBatch    bool   `json:"useBatch,omitempty"`
		Folders     bool   `json:"folders,omitempty"`
		Probe       bool   `json:"probe,omitempty"`
		FullSpeed   *bool  `json:"fullSpeed"`
		ExpectedSeq uint64 `json:"expectedSeq,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 {
		signaling.Error(w, http.StatusBadRequest, "远控会话信息无效")
		return
	}
	invite, err := pairing.Parse(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	device, err := input.New()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法读取本机剪贴板")
		return
	}
	defer device.Close()
	seq := device.ClipboardSeq()
	paths, err := device.ClipboardReadFiles(r.Context())
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if seq != device.ClipboardSeq() || (req.ExpectedSeq != 0 && seq != req.ExpectedSeq) {
		signaling.Error(w, http.StatusConflict, "本机剪贴板已变化，请重新选择要复制的文件或文件夹")
		return
	}
	// A probe only reads local metadata. It must never upload a payload or
	// start a remote batch before a transfer mode has been explicitly chosen.
	if req.Probe || req.FullSpeed == nil {
		sources, folders, err := inspectClipboardSelection(r.Context(), paths, req.UseBatch && req.Folders)
		if err != nil {
			signaling.Error(w, http.StatusConflict, err.Error())
			return
		}
		result := clipboardBatchResult{Count: len(paths), Empty: len(paths) == 0, Seq: seq, Folders: folders}
		if len(sources) > 0 {
			result.Name = sources[0].Item.Name
		}
		signaling.JSON(w, http.StatusOK, result)
		return
	}
	reply := clipboardBatchReply{w: w, stream: r.Header.Get("Accept") == "application/x-ndjson"}
	if len(paths) == 0 {
		_ = reply.finish(clipboardBatchResult{Empty: true})
		return
	}

	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动剪贴板文件传输")
		return
	}
	sources, err := reply.prepareUpload(r.Context(), paths, req.UseBatch && req.Folders)
	if err != nil {
		reply.fail(http.StatusConflict, err.Error())
		return
	}
	client, release := d.clipboardClient(invite, *req.FullSpeed)
	defer release()
	result := clipboardBatchResult{Folders: reply.state.Folders, FilesTotal: reply.state.FilesTotal}
	if req.UseBatch {
		result.Batch = rand.Text()
		defer func() {
			if result.Batch != "" {
				discardClipboardBatch(r.Context(), client, invite, req.Session, result.Batch)
			}
		}()
	} else {
		result.Files = make([]string, 0, len(paths))
	}
	for i, src := range sources {
		if reply.startItem(i, len(paths), src.Item) != nil {
			return
		}
		id, uploadErr := uploadLocalClipboardFile(r, client, invite, req.Session, src, result.Batch, reply.advance)
		if uploadErr != nil {
			reply.fail(http.StatusBadGateway, uploadErr.Error())
			return
		}
		if !req.UseBatch {
			result.Files = append(result.Files, id)
		}
		if reply.endItem(i, len(paths), src.Item) != nil {
			return
		}
	}
	result.Count, result.Seq = len(paths), seq
	if r.Context().Err() == nil && reply.finish(result) == nil {
		result.Batch = ""
	}
}

const clipboardFolderUnsupported = "对方的邻桌版本不支持文件夹，请更新对方电脑的邻桌后重新粘贴"

// Validate the entire selection before sending anything. An old host must
// never receive just the loose files from a mixed selection.
func inspectClipboardSelection(ctx context.Context, paths []string, allowFolders bool) ([]transfer.ClipboardSource, int, error) {
	sources := make([]transfer.ClipboardSource, len(paths))
	folders := 0
	for i, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		src, err := transfer.InspectClipboardSource(path)
		if err != nil {
			return nil, 0, err
		}
		if src.Item.Folder {
			if !allowFolders {
				return nil, 0, errors.New(clipboardFolderUnsupported)
			}
			folders++
		}
		sources[i] = src
	}
	return sources, folders, nil
}

func (reply *clipboardBatchReply) prepareUpload(ctx context.Context, paths []string, allowFolders bool) ([]transfer.ClipboardSource, error) {
	sources, folders, err := inspectClipboardSelection(ctx, paths, allowFolders)
	if err != nil {
		return nil, err
	}
	reply.state.Folders = folders
	var totals clipboardProgress
	for i := range sources {
		src := &sources[i]
		if src.Item.Folder {
			reply.state.Scanning, reply.state.Name = true, src.Item.Name
			if err := reply.progress(0, len(paths)); err != nil {
				return nil, err
			}
			if err := src.Prepare(ctx); err != nil {
				return nil, err
			}
		}
		if err := totals.include(src.Item); err != nil {
			return nil, err
		}
	}
	reply.state = totals
	return sources, nil
}

func uploadLocalClipboardFile(r *http.Request, client *http.Client, invite pairing.Invite, sessionID string, src transfer.ClipboardSource, batch string, progress func(int64, int) error) (string, error) {
	streamCtx, track, stop := transfer.WithActivityTimeout(r.Context())
	defer stop()
	reader, err := src.Open(streamCtx, progress)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	item := src.Item
	var body io.Reader = http.NoBody
	if item.ContentLength() > 0 {
		body = track(reader)
	}
	req, err := http.NewRequestWithContext(streamCtx, http.MethodPost, "https://"+invite.Authority()+host.ClipboardUploadPath, body)
	if err != nil {
		return "", errors.New("被控端地址无效")
	}
	req.ContentLength = item.ContentLength()
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set("Content-Type", item.ContentType())
	req.Header.Set(transfer.SessionHeader, sessionID)
	req.Header.Set(transfer.NameHeader, url.PathEscape(item.Name))
	if batch != "" {
		req.Header.Set(transfer.ClipboardBatchHeader, batch)
	}

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return "", pairing.ErrFingerprint
		}
		return "", errors.New("剪贴板文件传输中断，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
		if errBody.Error != "" {
			return "", errors.New(errBody.Error)
		}
		return "", errors.New("对方未能接收剪贴板文件")
	}
	var meta clipboardFileItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&meta); err != nil || meta.ID == "" || meta.Size != item.Size ||
		meta.Folder != item.Folder || (item.Folder && (meta.Files != item.Files || meta.WireSize != item.WireSize || meta.Name != item.Name)) {
		return "", errors.New("对方返回的文件响应无效")
	}
	return meta.ID, nil
}

func discardClipboardBatch(parent context.Context, client *http.Client, invite pairing.Invite, session, batch string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "https://"+invite.Authority()+host.ClipboardUploadPath, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(transfer.SessionHeader, session)
	req.Header.Set(transfer.ClipboardBatchHeader, batch)
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

func (d *desktopEndpoints) clipboardPullFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite        string              `json:"invite"`
		Session       string              `json:"session"`
		Files         []clipboardFileItem `json:"files"`
		FileBatch     string              `json:"fileBatch,omitempty"`
		ExpectedCount int                 `json:"expectedCount,omitempty"`
		FullSpeed     *bool               `json:"fullSpeed"`
		ExpectedSeq   uint64              `json:"expectedSeq,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 ||
		req.FullSpeed == nil || req.ExpectedCount < 0 || len(req.FileBatch) > 128 || (req.FileBatch == "") == (len(req.Files) == 0) {
		signaling.Error(w, http.StatusBadRequest, "剪贴板文件请求无效")
		return
	}
	invite, err := pairing.Parse(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	device, err := input.New()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法访问本机剪贴板")
		return
	}
	defer device.Close()
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动剪贴板文件传输")
		return
	}
	if req.ExpectedSeq != 0 && device.ClipboardSeq() != req.ExpectedSeq {
		signaling.JSON(w, http.StatusOK, clipboardBatchResult{Skipped: true, Seq: device.ClipboardSeq()})
		return
	}
	client, release := d.clipboardClient(invite, *req.FullSpeed)
	defer release()
	reply := clipboardBatchReply{w: w, stream: r.Header.Get("Accept") == "application/x-ndjson"}
	items := req.Files
	if req.FileBatch != "" {
		reply.state.Scanning = true
		if reply.progress(0, req.ExpectedCount) != nil {
			return
		}
		items, err = fetchClipboardManifest(r, client, invite, req.Session, req.FileBatch)
		if err != nil {
			reply.fail(http.StatusBadGateway, err.Error())
			return
		}
		reply.state.Scanning = false
	}
	if req.ExpectedCount > 0 && len(items) != req.ExpectedCount {
		reply.fail(http.StatusConflict, "远端剪贴板清单不完整，请重新复制")
		return
	}
	for _, item := range items {
		if _, err := transfer.ParseName(url.PathEscape(item.Name)); err != nil || item.ID == "" || len(item.ID) > 128 ||
			(item.Folder && req.FileBatch == "") || reply.state.include(item) != nil {
			reply.fail(http.StatusBadRequest, "远端剪贴板文件或文件夹信息无效，请重新复制")
			return
		}
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		reply.fail(http.StatusInternalServerError, "无法定位本机缓存目录")
		return
	}
	batchDir := filepath.Join(cache, "Linzhuo", "ClipboardPull", rand.Text())
	if err := os.MkdirAll(batchDir, 0o700); err != nil {
		reply.fail(http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
		return
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(batchDir)
		}
	}()

	if err := transfer.EnsureFreeSpace(batchDir, reply.state.TotalBytes); err != nil {
		reply.fail(http.StatusInsufficientStorage, err.Error())
		return
	}
	localPaths := make([]string, 0, len(items))
	legacyRoots := make(map[string]bool)
	for i, item := range items {
		if reply.startItem(i, len(items), item) != nil {
			return
		}
		var target string
		if item.RelPath != "" {
			// 1.0.22 expands a directory into files and empty directories.
			// All relative paths were validated by include before creating anything.
			root := transfer.TopLevelSegment(item.RelPath)
			target = filepath.Join(batchDir, "legacy", filepath.FromSlash(item.RelPath))
			dir := filepath.Dir(target)
			if item.IsDir {
				dir = target
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				reply.fail(http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
				return
			}
			if !legacyRoots[root] {
				legacyRoots[root] = true
				localPaths = append(localPaths, filepath.Join(batchDir, "legacy", root))
				reply.state.Folders++
			}
		} else {
			// Files copied from different directories may share a basename.
			dir, err := os.MkdirTemp(batchDir, "file-")
			if err != nil {
				reply.fail(http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
				return
			}
			target = filepath.Join(dir, item.Name)
			localPaths = append(localPaths, target)
		}
		if !item.IsDir {
			if err := downloadRemoteClipboardFile(r, client, invite, req.Session, item, target, reply.advance); err != nil {
				reply.fail(http.StatusBadGateway, err.Error())
				return
			}
		}
		if reply.endItem(i, len(items), item) != nil {
			return
		}
	}
	if r.Context().Err() != nil {
		return
	}
	if req.ExpectedSeq != 0 && device.ClipboardSeq() != req.ExpectedSeq {
		_ = reply.finish(clipboardBatchResult{Skipped: true, Seq: device.ClipboardSeq()})
		return
	}
	if err := device.ClipboardWriteFiles(r.Context(), localPaths); err != nil {
		reply.fail(http.StatusInternalServerError, "无法将文件写入本机剪贴板")
		return
	}
	keep = true
	_ = reply.finish(clipboardBatchResult{Count: len(localPaths), Seq: device.ClipboardSeq(), Folders: reply.state.Folders, FilesTotal: reply.state.FilesTotal})
}

func fetchClipboardManifest(r *http.Request, client *http.Client, invite pairing.Invite, session, batch string) ([]clipboardFileItem, error) {
	ctx, track, stop := transfer.WithActivityTimeout(r.Context())
	defer stop()
	endpoint := "https://" + invite.Authority() + host.ClipboardManifestPath + "?batch=" + url.QueryEscape(batch)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("被控端地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(transfer.SessionHeader, session)
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return nil, pairing.ErrFingerprint
		}
		return nil, errors.New("读取远端剪贴板文件列表失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, errors.New("远端剪贴板文件列表已失效，请重新复制")
	}
	invalid := errors.New("远端剪贴板文件列表无效或传输中断")
	decoder := json.NewDecoder(track(resp.Body))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil, invalid
	}
	var files []clipboardFileItem
	for decoder.More() {
		var item clipboardFileItem
		if err := decoder.Decode(&item); err != nil {
			return nil, invalid
		}
		files = append(files, item)
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') || len(files) == 0 {
		return nil, invalid
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalid
	}
	return files, nil
}

func downloadRemoteClipboardFile(r *http.Request, client *http.Client, invite pairing.Invite, sessionID string, item clipboardFileItem, target string, progress func(int64, int) error) error {
	endpoint := "https://" + invite.Authority() + host.ClipboardDownloadPath + "?id=" + url.QueryEscape(item.ID)
	streamCtx, track, stop := transfer.WithActivityTimeout(r.Context())
	defer stop()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errors.New("被控端地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(transfer.SessionHeader, sessionID)

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return pairing.ErrFingerprint
		}
		return errors.New("拉取远端剪贴板文件失败，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
		if errBody.Error != "" {
			return errors.New(errBody.Error)
		}
		return errors.New("无法下载远端剪贴板文件")
	}
	if resp.ContentLength != item.ContentLength() || resp.Header.Get("Content-Type") != item.ContentType() {
		return errors.New("远端剪贴板文件信息已变化，请重新复制")
	}
	written, files, err := transfer.ReceiveClipboard(streamCtx, target, 0o600, track(resp.Body), resp.ContentLength, item.Folder, progress)
	if err != nil {
		return err
	}
	if written != item.Size || (item.Folder && files != item.Files) {
		_ = os.RemoveAll(target)
		return errors.New("接收的文件与清单不一致，请重新复制")
	}
	return nil
}
