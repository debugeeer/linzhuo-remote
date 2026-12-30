package host

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"lanremote/internal/transfer"
)

type fileRecorder struct{ *httptest.ResponseRecorder }

func (*fileRecorder) SetReadDeadline(time.Time) error  { return nil }
func (*fileRecorder) SetWriteDeadline(time.Time) error { return nil }

func testFileSession(t *testing.T) (*host, *session) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	connected := make(chan struct{})
	close(connected)
	s := &session{ctx: ctx, connected: connected, id: "test-session", source: netip.MustParseAddr("192.168.1.2"), token: "test-token"}
	h := &host{active: s, options: Options{approvals: true}}
	return h, s
}

func fileRequest(method, path string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = "192.168.1.2:5544"
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set(transfer.SessionHeader, "test-session")
	r.Header.Set(transfer.StreamHeader, "1")
	return r
}

func TestFileQueueSessionAndPermission(t *testing.T) {
	h, s := testFileSession(t)
	requests := []struct {
		handler      http.HandlerFunc
		method, path string
	}{
		{h.fileInbox, "GET", FileInboxPath},
		{h.fileDownload, "GET", FileDownloadPath},
		{h.confirmFileDownload, "POST", FileDownloadPath},
		{h.upload, "POST", transfer.UploadPath},
	}
	h.options.policy = &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{DenyFiles: true}}}
	for _, test := range requests {
		for _, c := range []struct {
			session string
			code    int
		}{{"wrong-session", 401}, {s.id, 403}} {
			req := fileRequest(test.method, test.path)
			req.Header.Set(transfer.SessionHeader, c.session)
			w := httptest.NewRecorder()
			test.handler(w, req)
			if w.Code != c.code {
				t.Errorf("%s %s returned %d want %d", test.method, test.path, w.Code, c.code)
			}
		}
	}
	d := &Desktop{run: &desktopRun{ctx: s.ctx, host: h}}
	w := httptest.NewRecorder()
	d.ShareFile(w, fileRequest("POST", "/api/host/files/share"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("forbidden share returned %d", w.Code)
	}
	h.options.policy = nil
	r := fileRequest("POST", "/api/host/files/share")
	r.Header.Set(transfer.SessionHeader, "previous-controller")
	w = httptest.NewRecorder()
	d.ShareFile(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale local selection returned %d", w.Code)
	}
}

func TestFileQueueRangeAndAcknowledgement(t *testing.T) {
	h, s := testFileSession(t)
	if s.shared.canStream() {
		t.Fatal("streaming enabled without negotiation")
	}
	h.fileInbox(httptest.NewRecorder(), fileRequest("GET", FileInboxPath))
	if !s.shared.canStream() {
		t.Fatal("missing negotiation")
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		if !s.shared.beginStage() {
			t.Fatal("stage already busy")
		}
		_, err := s.shared.stage(s.ctx, s.ctx, name, strings.NewReader("abcdef"), 6)
		s.shared.endStage()
		if err != nil {
			t.Fatal(err)
		}
	}
	first := s.shared.info(true)
	if first.Count != 2 || first.File.Name != "first.txt" {
		t.Fatalf("queue %+v", first)
	}
	if s.shared.confirm(first.File.ID) {
		t.Fatal("accepted ack before download")
	}
	path := FileDownloadPath + "?id=" + first.File.ID
	for _, raw := range []string{"bytes=0-", "bytes=4-5", "bytes=-1", "bytes=6-", "bytes=9223372036854775808-"} {
		w := &fileRecorder{httptest.NewRecorder()}
		r := fileRequest("GET", path)
		r.Header.Set("Range", raw)
		h.fileDownload(w, r)
		if w.Code != http.StatusRequestedRangeNotSatisfiable {
			t.Errorf("accepted %q", raw)
		}
	}
	w := &fileRecorder{httptest.NewRecorder()}
	r := fileRequest("GET", path)
	r.Header.Set("Range", "bytes=3-")
	h.fileDownload(w, r)
	if w.Code != 206 || w.Header().Get("Content-Range") != "bytes 3-5/6" || w.Body.String() != "def" {
		t.Fatalf("invalid range response %d %q", w.Code, w.Body.String())
	}
	if s.shared.info(true).Count != 2 {
		t.Fatal("removed file without ack")
	}
	for range 2 {
		resp := httptest.NewRecorder()
		h.confirmFileDownload(resp, fileRequest("POST", path))
		if resp.Code != 204 {
			t.Fatalf("ack %d", resp.Code)
		}
	}
	next := s.shared.info(false)
	if next.Count != 1 || next.File.Name != "second.txt" {
		t.Fatalf("unexpected queue %+v", next)
	}
	r = fileRequest("GET", FileDownloadPath+"?id="+next.File.ID)
	r.Header.Del(transfer.StreamHeader)
	w = &fileRecorder{httptest.NewRecorder()}
	h.fileDownload(w, r)
	if w.Code != 200 || w.Body.String() != "abcdef" || s.shared.info(false).Count != 0 {
		t.Fatal("legacy receiver did not finish")
	}
}

func TestFileQueueSessionCleanupAndLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var queue fileShare
	var names []string
	for range 16 {
		if !queue.beginStage() {
			t.Fatal("queue filled early")
		}
		_, err := queue.stage(ctx, ctx, "file.txt", strings.NewReader("x"), 1)
		queue.endStage()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, queue.pending[len(names)].file.Name())
	}
	if queue.beginStage() {
		t.Fatal("queue overflow accepted")
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for _, name := range names {
		for {
			if _, err := os.Stat(name); errors.Is(err, os.ErrNotExist) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("session left partial file")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestUploadWithRelPathSavesIntoSubfolderAndRejectsMismatch(t *testing.T) {
	h, _ := testFileSession(t)
	downloads := t.TempDir()
	h.options.downloads = downloads

	postUpload := func(filename, relPath, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, transfer.UploadPath, strings.NewReader(body))
		r.RemoteAddr = "192.168.1.2:5544"
		r.ContentLength = int64(len(body))
		r.Header.Set("Authorization", "Bearer test-token")
		r.Header.Set(transfer.SessionHeader, "test-session")
		r.Header.Set(transfer.StreamHeader, "1")
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set(transfer.NameHeader, filename)
		if relPath != "" {
			r.Header.Set(transfer.RelPathHeader, relPath)
		}
		w := &fileRecorder{httptest.NewRecorder()}
		h.upload(w, r)
		return w.ResponseRecorder
	}

	// Valid subfolder upload preserves relative directory structure under Downloads/Linzhuo.
	ok := postUpload("readme.md", transfer.EncodeRelPath("docs/sub/readme.md"), "hello")
	if ok.Code != http.StatusOK {
		t.Fatalf("valid subfolder upload returned %d: %s", ok.Code, ok.Body.String())
	}
	saved, err := os.ReadFile(downloads + "/Linzhuo/docs/sub/readme.md")
	if err != nil || string(saved) != "hello" {
		t.Fatalf("saved subfolder file = %q, %v", saved, err)
	}

	// Traversal or mismatched basename is rejected with 400.
	if w := postUpload("readme.md", "../readme.md", "bad"); w.Code != http.StatusBadRequest {
		t.Fatalf("traversal relPath returned %d, want 400", w.Code)
	}
	if w := postUpload("other.md", transfer.EncodeRelPath("docs/readme.md"), "bad"); w.Code != http.StatusBadRequest {
		t.Fatalf("mismatched basename returned %d, want 400", w.Code)
	}
}
