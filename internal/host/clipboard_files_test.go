package host

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lanremote/internal/transfer"
)

func newClipboardTestSession(t *testing.T) (*host, *session, context.CancelFunc) {
	t.Helper()
	cache := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LOCALAPPDATA", "ProgramData"} {
		t.Setenv(key, cache)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := &session{ctx: ctx, connected: make(chan struct{}), source: netip.MustParseAddr("127.0.0.1"), id: "session", token: "token"}
	close(s.connected)
	h := &host{active: s}
	return h, s, cancel
}

type clipboardTestZeros struct{}

func (clipboardTestZeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func clipboardTestRequest(t *testing.T, method, url string, body io.Reader, size int64, s *session) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set(transfer.SessionHeader, s.id)
	if method == http.MethodPost {
		req.ContentLength = size
		req.Header.Set("Content-Type", sharedMediaType)
		req.Header.Set(transfer.NameHeader, "clipboard.bin")
	}
	return req
}

func TestClipboardUploadRejectsInsufficientDiskSpace(t *testing.T) {
	h, s, _ := newClipboardTestSession(t)
	server := httptest.NewTLSServer(http.HandlerFunc(h.clipboardUpload))
	defer server.Close()
	const hugeSize = 1 << 60
	req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, io.LimitReader(clipboardTestZeros{}, hugeSize), hugeSize, s)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("expected HTTP 507 on oversized upload, got %d", resp.StatusCode)
	}
}

func TestClipboardHTTPSStreamsAboveFormerLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("streams a large file over HTTPS in both directions")
	}
	h, s, _ := newClipboardTestSession(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ClipboardUploadPath, h.clipboardUpload)
	mux.HandleFunc("GET "+ClipboardDownloadPath, h.clipboardDownload)
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	client := server.Client()
	client.Timeout = time.Minute

	const size = 513 << 20
	const tail = "end of clipboard file"
	body := io.MultiReader(io.LimitReader(clipboardTestZeros{}, size-int64(len(tail))), strings.NewReader(tail))
	req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, body, size, s)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var file clipboardFileMeta
	decodeErr := json.NewDecoder(resp.Body).Decode(&file)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || decodeErr != nil || file.Size != size {
		t.Fatalf("upload status %d, metadata %+v, decode error %v", resp.StatusCode, file, decodeErr)
	}
	paths, err := s.clipFiles.resolvePasted([]string{file.ID})
	if err != nil {
		t.Fatal(err)
	}
	copyResult := clipboardResult{}
	s.setCopiedFiles(s.ctx, &copyResult, paths, clipboardCopyOptions{}, 0)
	if copyResult.Error != "" || len(copyResult.Files) != 1 {
		t.Fatalf("clipboard copy metadata = %+v", copyResult)
	}
	req = clipboardTestRequest(t, http.MethodGet, server.URL+ClipboardDownloadPath+"?id="+copyResult.Files[0].ID, nil, 0, s)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength != size {
		t.Fatalf("download status %d, content length %d", resp.StatusCode, resp.ContentLength)
	}
	if _, err := io.CopyN(io.Discard, resp.Body, size-int64(len(tail))); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(tail)+1)))
	if err != nil || string(data) != tail {
		t.Fatalf("download tail = %q, %v", data, err)
	}
}

type clipboardReadNotify struct {
	io.ReadCloser
	read chan struct{}
	once sync.Once
}

func (b *clipboardReadNotify) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.once.Do(func() { close(b.read) })
	}
	return n, err
}

func TestClipboardUploadCancellationRemovesPartialFile(t *testing.T) {
	h, s, cancel := newClipboardTestSession(t)
	probe, _, err := clipboardPasteDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Dir(probe)
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{})
	finished := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		r.Body = &clipboardReadNotify{ReadCloser: r.Body, read: read}
		h.clipboardUpload(w, r)
	}))
	defer server.Close()
	reader, writer := io.Pipe()
	defer writer.Close()
	client := server.Client()
	client.Timeout = 10 * time.Second
	req := clipboardTestRequest(t, http.MethodPost, server.URL+ClipboardUploadPath, reader, 100, s)
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	go func() { _, _ = io.WriteString(writer, "partial file") }()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("host did not start reading the upload")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt the host read")
	}
	_ = writer.Close()
	<-requestDone
	files, err := os.ReadDir(cache)
	if err != nil || len(files) != 0 {
		t.Fatalf("canceled file left in staging directory: %v, %v", files, err)
	}
}

// Send one chunk over TLS, then apply deterministic backpressure. Waiting for
// HTTP headers alone does not establish that a write is blocked on the host.
type stalledDownload struct {
	http.ResponseWriter
	blocked chan struct{}
	pipe    net.Conn
	sent    bool
}

func (w *stalledDownload) SetWriteDeadline(t time.Time) error {
	return w.pipe.SetWriteDeadline(t)
}

func (w *stalledDownload) Write(p []byte) (int, error) {
	if !w.sent {
		w.sent = true
		n, err := w.ResponseWriter.Write(p)
		w.ResponseWriter.(http.Flusher).Flush()
		return n, err
	}
	close(w.blocked)
	return w.pipe.Write(p)
}

func TestClipboardDownloadCancellationInterruptsWrite(t *testing.T) {
	h, s, cancel := newClipboardTestSession(t)
	path := filepath.Join(t.TempDir(), "clipboard.bin")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(64 << 20)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatalf("create source: truncate %v, close %v", err, closeErr)
	}
	copyResult := clipboardResult{}
	s.setCopiedFiles(s.ctx, &copyResult, []string{path}, clipboardCopyOptions{}, 0)
	if copyResult.Error != "" || len(copyResult.Files) != 1 {
		t.Fatalf("clipboard copy metadata = %+v", copyResult)
	}
	finished := make(chan struct{})
	pipe, peer := net.Pipe()
	blocked := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		h.clipboardDownload(&stalledDownload{ResponseWriter: w, pipe: pipe, blocked: blocked}, r)
	}))
	defer server.Close()
	defer pipe.Close()
	defer peer.Close()
	client := server.Client()
	client.Timeout = 10 * time.Second
	req := clipboardTestRequest(t, http.MethodGet, server.URL+ClipboardDownloadPath+"?id="+copyResult.Files[0].ID, nil, 0, s)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download status %d", resp.StatusCode)
	}
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("download did not reach the stalled write")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt the host write")
	}
	if n, err := io.Copy(io.Discard, resp.Body); err == nil || n >= resp.ContentLength {
		t.Fatalf("canceled download read %d of %d bytes, error %v", n, resp.ContentLength, err)
	}
}

func TestClipboardManifestExceedsControlMessageLimit(t *testing.T) {
	h, s, _ := newClipboardTestSession(t)
	path := filepath.Join(t.TempDir(), strings.Repeat("x", 90)+".txt")
	if err := os.WriteFile(path, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	const count = 1200
	result := clipboardResult{Type: "clipboard-result", ID: "copy-request"}
	s.setCopiedFiles(s.ctx, &result, slices.Repeat([]string{path}, count), clipboardCopyOptions{FileBatches: true}, 0)
	if result.Error != "" || result.FileCount != count || result.FileBatch == "" || len(result.Files) != 0 {
		t.Fatalf("copy result = %+v", result)
	}
	if size := len(encodeClipboardResult(result)); size > clipboardMessageLimit {
		t.Fatalf("clipboard batch response occupies %d bytes", size)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(h.clipboardManifest))
	defer server.Close()
	endpoint := server.URL + ClipboardManifestPath + "?batch=" + result.FileBatch
	resp, err := server.Client().Get(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unpaired request status = %d", resp.StatusCode)
	}
	req := clipboardTestRequest(t, http.MethodGet, endpoint, nil, 0, s)
	resp, err = server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || err != nil || len(data) <= clipboardMessageLimit {
		t.Fatalf("manifest status %d, %d bytes, read error %v", resp.StatusCode, len(data), err)
	}
	var meta []clipboardFileMeta
	if err := json.Unmarshal(data, &meta); err != nil || len(meta) != count {
		t.Fatalf("manifest contained %d files, decode error %v", len(meta), err)
	}
	if last := meta[count-1]; last.ID == "" || last.Name != filepath.Base(path) || last.Size != 4 {
		t.Fatalf("last manifest entry = %+v", last)
	}
}

type pasteBatchClipboard struct {
	testClipboard
	paths []string
}

func (c *pasteBatchClipboard) ClipboardPasteFiles(_ context.Context, paths []string) error {
	c.paths = paths
	return nil
}

func (*pasteBatchClipboard) ClipboardCopyAny(context.Context) (string, []string, error) {
	return "", nil, nil
}

func (*pasteBatchClipboard) ClipboardReadFiles(context.Context) ([]string, error) {
	return nil, nil
}

func TestClipboardPasteBatchAboveFormerCountLimit(t *testing.T) {
	h, s, _ := newClipboardTestSession(t)
	h.options.approvals = true
	s.host = h
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ClipboardUploadPath, h.clipboardUpload)
	mux.HandleFunc("DELETE "+ClipboardUploadPath, h.clipboardDiscardBatch)
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	client := server.Client()
	call := func(method, batch, content string) int {
		t.Helper()
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader(content)
		}
		req := clipboardTestRequest(t, method, server.URL+ClipboardUploadPath, body, int64(len(content)), s)
		req.Header.Set(transfer.ClipboardBatchHeader, batch)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	const count = 27
	for i := range count {
		if code := call(http.MethodPost, "test-batch", strconv.Itoa(i)); code != http.StatusOK {
			t.Fatalf("upload %d status = %d", i, code)
		}
	}
	device := &pasteBatchClipboard{}
	result := clipboardResult{}
	s.runClipboard(device, "clipboard-paste-files", []byte(`{"fileBatch":"test-batch","fileCount":28}`), &result)
	if result.Error == "" || len(device.paths) != 0 {
		t.Fatal("accepted an incomplete batch")
	}
	result = clipboardResult{}
	s.runClipboard(device, "clipboard-paste-files", []byte(`{"fileBatch":"test-batch","fileCount":27}`), &result)
	if result.Error != "" || len(device.paths) != count {
		t.Fatalf("paste delivered %d files with error %q", len(device.paths), result.Error)
	}
	if code := call(http.MethodDelete, "test-batch", ""); code != http.StatusNoContent {
		t.Fatalf("late cancel status = %d", code)
	}
	for i, path := range device.paths {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != strconv.Itoa(i) {
			t.Fatalf("clipboard file %d = %q, %v", i, body, err)
		}
	}
	if code := call(http.MethodPost, "aborted-batch", "orphan"); code != http.StatusOK {
		t.Fatalf("upload status = %d", code)
	}
	orphan := s.clipFiles.pasting.paths[0]
	if code := call(http.MethodPost, "replacement-batch", "new file"); code != http.StatusOK {
		t.Fatalf("next paste could not replace a stale batch: HTTP %d", code)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("replaced batch file still present: %v", err)
	}
	orphan = s.clipFiles.pasting.paths[0]
	if code := call(http.MethodDelete, "replacement-batch", ""); code != http.StatusNoContent {
		t.Fatalf("cancel status = %d", code)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("discarded file still present: %v", err)
	}
}

func TestSupersededClipboardCopyCannotReplaceManifest(t *testing.T) {
	_, s, _ := newClipboardTestSession(t)
	dir := t.TempDir()
	old, current := filepath.Join(dir, "old.txt"), filepath.Join(dir, "current.txt")
	for _, path := range []string{old, current} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.clipCopyGeneration = 2
	result := clipboardResult{}
	if !s.setCopiedFiles(s.ctx, &result, []string{current}, clipboardCopyOptions{FileBatches: true}, 2) || result.FileBatch == "" {
		t.Fatalf("failed to publish current batch: %+v", result)
	}
	if s.setCopiedFiles(s.ctx, &clipboardResult{}, []string{old}, clipboardCopyOptions{FileBatches: true}, 1) {
		t.Fatal("superseded copy registered a manifest")
	}
	if manifest, err := s.clipFiles.copiedManifest(s.ctx, result.FileBatch); err != nil || len(manifest) != 1 || manifest[0].Name != "current.txt" {
		t.Fatalf("active manifest = %+v", manifest)
	}
}
