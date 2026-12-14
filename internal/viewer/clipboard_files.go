package viewer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

type clipboardFileItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	RelPath string `json:"relPath,omitempty"`
	IsDir   bool   `json:"isDir,omitempty"`
	Size    int64  `json:"size"`
}

// Clipboard transfers report file counts as they finish. Legacy shells can
// still request an ordinary single JSON response.
type clipboardBatchReply struct {
	w      http.ResponseWriter
	stream bool
	sent   bool
}

type clipboardBatchResult struct {
	Done    bool     `json:"done,omitempty"`
	Empty   bool     `json:"empty,omitempty"`
	Skipped bool     `json:"skipped,omitempty"`
	Error   string   `json:"error,omitempty"`
	Batch   string   `json:"batch,omitempty"`
	Files   []string `json:"files,omitempty"`
	Count   int      `json:"count"`
	Seq     uint64   `json:"seq"`
}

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
	return reply.event(struct {
		Completed int `json:"completed"`
		Total     int `json:"total"`
	}{completed, total})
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
		Invite   string `json:"invite"`
		Session  string `json:"session"`
		UseBatch bool   `json:"useBatch,omitempty"`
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
	paths, err := device.ClipboardReadFiles(r.Context())
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	reply := clipboardBatchReply{w: w, stream: r.Header.Get("Accept") == "application/x-ndjson"}
	if len(paths) == 0 {
		_ = reply.finish(clipboardBatchResult{Empty: true})
		return
	}
	entries, err := transfer.ExpandClipboardPaths(r.Context(), paths)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	hasFolder := false
	for _, entry := range entries {
		if entry.IsDir || strings.Contains(entry.RelPath, "/") {
			hasFolder = true
			break
		}
	}
	if hasFolder && !req.UseBatch {
		signaling.Error(w, http.StatusBadRequest, "对方邻桌版本过旧，请升级后再直接复制粘贴文件夹")
		return
	}

	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动剪贴板文件传输")
		return
	}
	client := peerClient(invite, 0)
	var result clipboardBatchResult
	if req.UseBatch {
		result.Batch = rand.Text()
		defer func() {
			if result.Batch != "" {
				discardClipboardBatch(r.Context(), client, invite, req.Session, result.Batch)
			}
		}()
	} else {
		result.Files = make([]string, 0, len(entries))
	}
	if reply.progress(0, len(entries)) != nil {
		return
	}
	for i, entry := range entries {
		id, uploadErr := uploadLocalClipboardEntry(r, client, invite, req.Session, entry, result.Batch)
		if uploadErr != nil {
			reply.fail(http.StatusBadGateway, uploadErr.Error())
			return
		}
		if !req.UseBatch {
			result.Files = append(result.Files, id)
		}
		if reply.progress(i+1, len(entries)) != nil {
			return
		}
	}
	result.Count, result.Seq = len(entries), device.ClipboardSeq()
	if r.Context().Err() == nil && reply.finish(result) == nil {
		result.Batch = ""
	}
}

func uploadLocalClipboardFile(r *http.Request, client *http.Client, invite pairing.Invite, sessionID, path, batch string) (string, error) {
	return uploadLocalClipboardEntry(r, client, invite, sessionID, transfer.ClipboardEntry{
		Path: path,
		Name: filepath.Base(path),
	}, batch)
}

func uploadLocalClipboardEntry(r *http.Request, client *http.Client, invite pairing.Invite, sessionID string, entry transfer.ClipboardEntry, batch string) (string, error) {
	encodedName := url.PathEscape(entry.Name)
	if _, err := transfer.ParseName(encodedName); err != nil {
		return "", err
	}
	streamCtx, track, stop := transfer.WithActivityTimeout(r.Context())
	defer stop()

	var (
		body io.Reader = http.NoBody
		size int64
	)
	if !entry.IsDir {
		file, err := os.Open(entry.Path)
		if err != nil {
			return "", fmt.Errorf("无法读取本机文件 %s", entry.Name)
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("无法读取本机文件 %s", entry.Name)
		}
		size = info.Size()
		if size > 0 {
			body = track(io.NewSectionReader(file, 0, size))
		}
	}
	req, err := http.NewRequestWithContext(streamCtx, http.MethodPost, "https://"+invite.Authority()+host.ClipboardUploadPath, body)
	if err != nil {
		return "", errors.New("被控端地址无效")
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set("Content-Type", fileContentType)
	req.Header.Set(transfer.SessionHeader, sessionID)
	req.Header.Set(transfer.NameHeader, encodedName)
	if entry.RelPath != "" {
		req.Header.Set(transfer.RelPathHeader, transfer.EncodeRelPath(entry.RelPath))
	}
	if entry.IsDir {
		req.Header.Set(transfer.EntryKindHeader, "dir")
	}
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&meta); err != nil || meta.ID == "" || meta.Size != size {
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
		Invite      string              `json:"invite"`
		Session     string              `json:"session"`
		Files       []clipboardFileItem `json:"files"`
		FileBatch   string              `json:"fileBatch,omitempty"`
		ExpectedSeq uint64              `json:"expectedSeq,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 ||
		len(req.FileBatch) > 128 || (req.FileBatch == "") == (len(req.Files) == 0) {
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
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动剪贴板文件传输")
		return
	}
	client := peerClient(invite, 0)
	items := req.Files
	if req.FileBatch != "" {
		items, err = fetchClipboardManifest(r, client, invite, req.Session, req.FileBatch)
		if err != nil {
			signaling.Error(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	reply := clipboardBatchReply{w: w, stream: r.Header.Get("Accept") == "application/x-ndjson"}
	cache, err := os.UserCacheDir()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法定位本机缓存目录")
		return
	}
	batchDir := filepath.Join(cache, "Linzhuo", "ClipboardPull", rand.Text())
	if err := os.MkdirAll(batchDir, 0o700); err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
		return
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(batchDir)
		}
	}()

	localPaths := make([]string, 0, len(items))
	topSeen := make(map[string]struct{}, len(items))
	addTopPath := func(p string) {
		if _, ok := topSeen[p]; !ok {
			topSeen[p] = struct{}{}
			localPaths = append(localPaths, p)
		}
	}
	if reply.progress(0, len(items)) != nil {
		return
	}
	for i, item := range items {
		safeName, err := transfer.ParseName(url.PathEscape(item.Name))
		if err != nil || item.Size < 0 || item.ID == "" || len(item.ID) > 128 {
			reply.fail(http.StatusBadRequest, "远端剪贴板文件信息无效")
			return
		}
		if item.RelPath != "" {
			relPath, relErr := transfer.ValidateRelPath(item.RelPath)
			if relErr != nil {
				reply.fail(http.StatusBadRequest, "远端剪贴板文件夹路径无效")
				return
			}
			target := filepath.Join(batchDir, filepath.FromSlash(relPath))
			topPath := filepath.Join(batchDir, transfer.TopLevelSegment(relPath))
			if item.IsDir {
				if err := os.MkdirAll(target, 0o700); err != nil {
					reply.fail(http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
					return
				}
			} else {
				if spaceErr := transfer.EnsureFreeSpace(batchDir, item.Size); spaceErr != nil {
					reply.fail(http.StatusInsufficientStorage, spaceErr.Error())
					return
				}
				if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
					reply.fail(http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
					return
				}
				if err := downloadRemoteClipboardFile(r, client, invite, req.Session, item, target); err != nil {
					reply.fail(http.StatusBadGateway, err.Error())
					return
				}
			}
			addTopPath(topPath)
		} else {
			if spaceErr := transfer.EnsureFreeSpace(batchDir, item.Size); spaceErr != nil {
				reply.fail(http.StatusInsufficientStorage, spaceErr.Error())
				return
			}
			// Files copied from different directories may share a basename.
			dir, err := os.MkdirTemp(batchDir, "file-")
			if err != nil {
				reply.fail(http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
				return
			}
			target := filepath.Join(dir, safeName)
			if err := downloadRemoteClipboardFile(r, client, invite, req.Session, item, target); err != nil {
				reply.fail(http.StatusBadGateway, err.Error())
				return
			}
			addTopPath(target)
		}
		if reply.progress(i+1, len(items)) != nil {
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
	_ = reply.finish(clipboardBatchResult{Count: len(localPaths), Seq: device.ClipboardSeq()})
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

func downloadRemoteClipboardFile(r *http.Request, client *http.Client, invite pairing.Invite, sessionID string, item clipboardFileItem, target string) error {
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
	if resp.ContentLength != item.Size || resp.Header.Get("Content-Type") != fileContentType {
		return errors.New("远端剪贴板文件信息已变化，请重新复制")
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("无法在本机保存剪贴板文件")
	}
	_, copyErr := io.CopyN(out, track(resp.Body), item.Size)
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr, streamCtx.Err()); err != nil {
		_ = os.Remove(target)
		return errors.New("剪贴板文件下载未完成，请检查连接与磁盘空间")
	}
	return nil
}
