package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/transfer"
)

// Simulate copying back exactly the paths offered to the native paste API.
type folderClipboard struct{ pasteBatchClipboard }

type backgroundClipboard struct {
	folderClipboard
	staged []string
	seq    uint64
}

func (c *backgroundClipboard) ClipboardWriteFiles(_ context.Context, paths []string) error {
	c.staged = paths
	return nil
}
func (c *backgroundClipboard) ClipboardSeq() uint64 { return c.seq }
func (*backgroundClipboard) ClipboardSendPaste(context.Context) error {
	panic("unexpected native paste")
}

func TestClipboardBackgroundUploadPreservesFocusAndNewerClipboard(t *testing.T) {
	s, _, _ := newFolderClipboardServer(t)
	device := &backgroundClipboard{seq: 42}
	s.recordClipboardSnapshot("original", device.seq)
	for _, changed := range []bool{false, true} {
		folder := filepath.Join(t.TempDir(), "项目")
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
		batch, err := s.clipFiles.beginPasteUpload(s.ctx, "background")
		if err != nil || !s.clipFiles.finishPasteUpload(batch, folder) {
			t.Fatalf("staging: %v", err)
		}
		if changed {
			device.seq++
		}
		device.staged = nil
		var result clipboardResult
		s.runClipboard(device, "clipboard-paste-files", []byte(`{"fileBatch":"background","fileCount":1,"anchor":"original","clipboardOnly":true}`), &result)
		if len(device.paths) != 0 || result.UsedRemote {
			t.Fatal("background upload injected paste")
		}
		if changed {
			if result.Error == "" || len(device.staged) > 0 {
				t.Fatal("overwrote newer clipboard")
			}
			if _, err := os.Stat(folder); !os.IsNotExist(err) {
				t.Fatalf("discarded folder still present: %v", err)
			}
		} else if !result.ClipboardOnly || len(device.staged) != 1 || device.staged[0] != folder {
			t.Fatalf("clipboard-only upload failed: %+v", result)
		}
	}
}

func (c *folderClipboard) ClipboardCopyAny(context.Context) (string, []string, error) {
	return "", c.paths, nil
}

func newFolderClipboardServer(t *testing.T) (*session, *httptest.Server, context.CancelFunc) {
	t.Helper()
	h, s, cancel := newClipboardTestSession(t)
	h.options.approvals = true
	s.host = h
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ClipboardUploadPath, h.clipboardUpload)
	mux.HandleFunc("DELETE "+ClipboardUploadPath, h.clipboardDiscardBatch)
	mux.HandleFunc("GET "+ClipboardManifestPath, h.clipboardManifest)
	mux.HandleFunc("GET "+ClipboardDownloadPath, h.clipboardDownload)
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	server.Client().Timeout = 10 * time.Second
	return s, server, cancel
}

func folderClipboardResponse(t *testing.T, server *httptest.Server, req *http.Request, want int) (http.Header, []byte) {
	t.Helper()
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d, read error %v, body %.256q", req.Method, req.URL.Path, resp.StatusCode, want, err, data)
	}
	return resp.Header, data
}

func TestClipboardFolderMixedRoundTripHTTPS(t *testing.T) {
	s, server, _ := newFolderClipboardServer(t)
	src := t.TempDir()
	paths := []string{filepath.Join(src, "项目"), filepath.Join(src, "说明.txt"), filepath.Join(src, "空文件夹")}
	for _, path := range []string{filepath.Join(paths[0], "相册", "空目录"), paths[2]} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	nested := strings.Repeat("跨设备", 32000)
	contents := func(items []string) map[string]string {
		return map[string]string{
			filepath.Join(items[0], "相册", "说明.txt"): nested,
			filepath.Join(items[0], "零字节"):          "",
			items[1]:                                "单独选择的文件",
		}
	}
	for path, content := range contents(paths) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	checkTree := func(items []string) {
		t.Helper()
		if len(items) != len(paths) {
			t.Fatalf("received %d top-level items, want %d", len(items), len(paths))
		}
		for i, path := range items {
			if filepath.Base(path) != filepath.Base(paths[i]) {
				t.Fatalf("wrong entry %d: %q", i, filepath.Base(path))
			}
		}
		for _, dir := range []string{filepath.Join(items[0], "相册", "空目录"), items[2]} {
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("expected empty folder: %v, %v", entries, err)
			}
		}
		for path, want := range contents(items) {
			if data, err := os.ReadFile(path); err != nil || string(data) != want {
				t.Fatalf("bad file %s (%d bytes), %v", path, len(data), err)
			}
		}
	}

	var sent []clipboardFileMeta
	for _, path := range paths {
		source, err := transfer.InspectClipboardSource(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := source.Prepare(t.Context()); err != nil {
			t.Fatal(err)
		}
		body, err := source.Open(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		item := source.Item
		req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, body, item.ContentLength(), s)
		req.Header.Set(transfer.NameHeader, url.PathEscape(item.Name))
		req.Header.Set(transfer.ClipboardBatchHeader, "mixed")
		req.Header.Set("Content-Type", item.ContentType())
		_, data := folderClipboardResponse(t, server, req, http.StatusOK)
		var got clipboardFileMeta
		if err := json.Unmarshal(data, &got); err != nil || got.ID == "" {
			t.Fatalf("upload response %q, %v", data, err)
		}
		got.ID = ""
		if got != item {
			t.Fatalf("upload metadata %+v, want %+v", got, item)
		}
		sent = append(sent, item)
	}
	if !sent[0].Folder || sent[0].Files != 2 || sent[0].Size != int64(len(nested)) || sent[1].Folder ||
		!sent[2].Folder || sent[2].Files != 0 || sent[2].WireSize <= 0 {
		t.Fatalf("incorrect item counts: %+v", sent)
	}
	device := &folderClipboard{}
	var paste clipboardResult
	s.runClipboard(device, "clipboard-paste-files", []byte(`{"fileBatch":"mixed","fileCount":3}`), &paste)
	if paste.Error != "" {
		t.Fatal(paste.Error)
	}
	checkTree(device.paths)

	var copied clipboardResult
	s.runClipboard(device, "clipboard-copy", []byte(`{"fileBatches":true,"folders":true}`), &copied)
	if copied.Error != "" || copied.FileBatch == "" || copied.FileCount != 3 || copied.Folders != 2 || copied.Name != "项目" || len(copied.Files) != 0 {
		t.Fatalf("unexpected control response: %+v", copied)
	}
	if s.clipFiles.copied.prepared || s.clipFiles.copied.manifest[0].WireSize != 0 {
		t.Fatal("folder scanned before the manifest request")
	}
	req := clipboardTestRequest(t, http.MethodGet, server.URL+ClipboardManifestPath+"?batch="+copied.FileBatch, nil, 0, s)
	_, data := folderClipboardResponse(t, server, req, http.StatusOK)
	var manifest []clipboardFileMeta
	if err := json.Unmarshal(data, &manifest); err != nil || len(manifest) != len(sent) {
		t.Fatalf("invalid manifest: %q, %v", data, err)
	}
	dest := t.TempDir()
	var pulled []string
	for i, item := range manifest {
		want := sent[i]
		want.ID = item.ID
		if item.ID == "" || item != want {
			t.Fatalf("manifest entry %+v, want %+v", item, want)
		}
		req := clipboardTestRequest(t, http.MethodGet, server.URL+ClipboardDownloadPath+"?id="+item.ID, nil, 0, s)
		header, data := folderClipboardResponse(t, server, req, http.StatusOK)
		if header.Get("Content-Type") != item.ContentType() || int64(len(data)) != item.ContentLength() {
			t.Fatalf("wrong wire type/size: %s, %d", header.Get("Content-Type"), len(data))
		}
		target := filepath.Join(dest, item.Name)
		n, count, err := transfer.ReceiveClipboard(t.Context(), target, 0o600, bytes.NewReader(data), item.ContentLength(), item.Folder, nil)
		if err != nil || n != item.Size || (item.Folder && count != item.Files) {
			t.Fatalf("downloaded %d bytes, %d files, %v", n, count, err)
		}
		pulled = append(pulled, target)
	}
	checkTree(pulled)
}

func TestClipboardFolderRequiresNegotiation(t *testing.T) {
	s, server, cancel := newFolderClipboardServer(t)
	file := filepath.Join(t.TempDir(), "item")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	device := &folderClipboard{}
	device.paths = []string{file, t.TempDir()}
	for _, raw := range []string{`{}`, `{"folders":true}`} {
		var result clipboardResult
		s.runClipboard(device, "clipboard-copy", []byte(raw), &result)
		if result.Error != "" || result.FileBatch != "" || len(result.Files) != 2 || !result.Files[1].IsDir || result.Files[1].Folder {
			t.Fatalf("legacy request %s silently lost a folder: %+v", raw, result)
		}
	}
	device.paths = []string{file}
	var legacy clipboardResult
	s.runClipboard(device, "clipboard-copy", []byte(`{}`), &legacy)
	if legacy.Error != "" || len(legacy.Files) != 1 || legacy.Files[0].Folder {
		t.Fatalf("legacy file copy failed: %+v", legacy)
	}
	upload := func() *http.Request {
		req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, bytes.NewReader(make([]byte, 10)), 10, s)
		req.Header.Set("Content-Type", transfer.FolderContentType)
		return req
	}
	folderClipboardResponse(t, server, upload(), http.StatusBadRequest)
	req := upload()
	req.Header.Set(transfer.ClipboardBatchHeader, "ambiguous")
	req.Header.Set(transfer.RelPathHeader, "dir/file")
	folderClipboardResponse(t, server, req, http.StatusBadRequest)
	req = upload()
	req.Header.Set(transfer.ClipboardBatchHeader, "unauthorized")
	req.Header.Del("Authorization")
	folderClipboardResponse(t, server, req, http.StatusUnauthorized)
	cancel()
	req = upload()
	req.Header.Set(transfer.ClipboardBatchHeader, "disconnected")
	folderClipboardResponse(t, server, req, http.StatusUnauthorized)
}

func TestClipboardLegacyFolderRoundTripHTTPS(t *testing.T) {
	s, server, _ := newFolderClipboardServer(t)
	for _, entry := range []struct{ path, body string }{
		{"项目/文档/内容.txt", "legacy"},
		{"项目/空目录", ""},
	} {
		req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, strings.NewReader(entry.body), int64(len(entry.body)), s)
		req.Header.Set(transfer.ClipboardBatchHeader, "legacy")
		req.Header.Set(transfer.RelPathHeader, transfer.EncodeRelPath(entry.path))
		req.Header.Set(transfer.NameHeader, url.PathEscape(filepath.Base(entry.path)))
		if entry.body == "" {
			req.Header.Set(transfer.EntryKindHeader, "dir")
		}
		_, data := folderClipboardResponse(t, server, req, http.StatusOK)
		var meta clipboardFileMeta
		if err := json.Unmarshal(data, &meta); err != nil || meta.RelPath != entry.path || meta.IsDir != (entry.body == "") || meta.Folder {
			t.Fatalf("invalid legacy upload metadata: %s, %v", data, err)
		}
	}
	device := &folderClipboard{}
	var paste, copied clipboardResult
	s.runClipboard(device, "clipboard-paste-files", []byte(`{"fileBatch":"legacy","fileCount":2}`), &paste)
	if paste.Error != "" || len(device.paths) != 1 || filepath.Base(device.paths[0]) != "项目" {
		t.Fatalf("paste paths %q, error %q", device.paths, paste.Error)
	}
	s.runClipboard(device, "clipboard-copy", []byte(`{"fileBatches":true}`), &copied)
	if copied.Error != "" || copied.FileCount != 2 || copied.FileBatch == "" || copied.Folders != 0 {
		t.Fatalf("legacy batch: %+v", copied)
	}
	req := clipboardTestRequest(t, http.MethodGet, server.URL+ClipboardManifestPath+"?batch="+copied.FileBatch, nil, 0, s)
	_, raw := folderClipboardResponse(t, server, req, http.StatusOK)
	var manifest []clipboardFileMeta
	if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest) != 2 ||
		manifest[0].RelPath != "项目/文档/内容.txt" || manifest[0].IsDir || manifest[0].Folder ||
		manifest[1].RelPath != "项目/空目录" || !manifest[1].IsDir || manifest[1].Folder {
		t.Fatalf("legacy manifest: %s, %v", raw, err)
	}
	req = clipboardTestRequest(t, http.MethodGet, server.URL+ClipboardDownloadPath+"?id="+manifest[0].ID, nil, 0, s)
	header, data := folderClipboardResponse(t, server, req, http.StatusOK)
	if header.Get("Content-Type") != sharedMediaType || string(data) != "legacy" {
		t.Fatalf("wrong legacy file content type or data: %s, %q", header.Get("Content-Type"), data)
	}
}

func TestClipboardDiscardWhileUploading(t *testing.T) {
	_, s, _ := newClipboardTestSession(t)
	batch, err := s.clipFiles.beginPasteUpload(s.ctx, "inflight")
	if err != nil {
		t.Fatal(err)
	}
	batch.rootDir = t.TempDir()
	s.clipFiles.discardPastedBatch(batch.id)
	if batch.ctx.Err() == nil {
		t.Fatal("discard did not cancel the upload")
	}
	if _, err := os.Stat(batch.rootDir); err != nil {
		t.Fatal("discard removed the working directory before the upload stopped")
	}
	if s.clipFiles.finishPasteUpload(batch, "") {
		t.Fatal("discarded upload published")
	}
	if _, err := os.Stat(batch.rootDir); !os.IsNotExist(err) {
		t.Fatalf("discarded upload directory still present: %v", err)
	}
}

func TestClipboardFolderRejectsInsufficientDiskSpace(t *testing.T) {
	s, server, _ := newFolderClipboardServer(t)
	const size = 1 << 60
	req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, io.LimitReader(clipboardTestZeros{}, size), size, s)
	req.Header.Set("Content-Type", transfer.FolderContentType)
	req.Header.Set(transfer.ClipboardBatchHeader, "oversize")
	folderClipboardResponse(t, server, req, http.StatusInsufficientStorage)
}

func TestClipboardFolderCancelAndFailureCleanStaging(t *testing.T) {
	s, server, _ := newFolderClipboardServer(t)
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "nested", "file"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := transfer.ScanFolder(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := plan.Write(t.Context(), &wire, nil); err != nil {
		t.Fatal(err)
	}
	upload := func(batch string, data []byte, status int) {
		t.Helper()
		req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, bytes.NewReader(data), int64(len(data)), s)
		req.Header.Set("Content-Type", transfer.FolderContentType)
		req.Header.Set(transfer.ClipboardBatchHeader, batch)
		folderClipboardResponse(t, server, req, status)
	}
	upload("staged", wire.Bytes(), http.StatusOK)
	s.clipFiles.mu.Lock()
	if s.clipFiles.pasting == nil || len(s.clipFiles.pasting.paths) != 1 {
		s.clipFiles.mu.Unlock()
		t.Fatal("uploaded folder missing from pending batch")
	}
	folder := s.clipFiles.pasting.paths[0]
	s.clipFiles.mu.Unlock()
	cache := filepath.Dir(filepath.Dir(folder))
	if _, err := os.Stat(filepath.Join(folder, "nested", "file")); err != nil {
		t.Fatal(err)
	}
	assertEmpty := func() {
		t.Helper()
		if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
			t.Fatalf("clipboard cache contains partial folders: %v, %v", entries, err)
		}
	}
	req := clipboardTestRequest(t, http.MethodDelete, server.URL+ClipboardUploadPath, nil, 0, s)
	req.Header.Set(transfer.ClipboardBatchHeader, "staged")
	folderClipboardResponse(t, server, req, http.StatusNoContent)
	assertEmpty()

	// Corrupt only the end marker, after all files have been received.
	data := wire.Bytes()
	data[len(data)-1] = 1
	upload("failed", data, http.StatusBadRequest)
	assertEmpty()
	for _, id := range []string{"staged", "failed"} {
		if _, err := s.clipFiles.takePastedBatch(id, 1); err == nil {
			t.Fatalf("allowed paste for discarded batch %s", id)
		}
	}
}
