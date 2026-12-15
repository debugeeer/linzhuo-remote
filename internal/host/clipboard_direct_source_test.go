package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lanremote/internal/pairing"
	"lanremote/internal/transfer"
)

const (
	sourceTestLocal = "192.168.45.10"
	sourceTestPeer  = "192.168.45.11"
)

type sourceTestEnv struct {
	h      *host
	s      *session
	cancel context.CancelFunc
	req    transfer.DirectClipboardGrantRequest
}

func newSourceTest(t *testing.T, paths ...string) *sourceTestEnv {
	t.Helper()
	h, s, cancel := newClipboardTestSession(t)
	h.options.approvals = true
	h.options.isDirectLAN = func(local, peer netip.Addr) bool {
		return local.String() == sourceTestLocal && peer.String() == sourceTestPeer
	}
	if len(paths) == 0 {
		paths = []string{t.TempDir()}
	}
	batch, err := prepareClipboardCopy(s.ctx, paths, true)
	if err != nil {
		t.Fatal(err)
	}
	s.clipFiles.setCopied(batch)
	return &sourceTestEnv{h, s, cancel, transfer.DirectClipboardGrantRequest{FileBatch: batch.id, ExpectedCount: len(paths), TargetIP: sourceTestPeer}}
}

func sourceTestAddr(r *http.Request, remote string) *http.Request {
	r.RemoteAddr = remote + ":4567"
	local := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(sourceTestLocal + ":5555"))
	return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
}

func (e *sourceTestEnv) grantRequest(t *testing.T) *http.Request {
	t.Helper()
	data, err := json.Marshal(e.req)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, ClipboardGrantPath, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+e.s.token)
	r.Header.Set(transfer.SessionHeader, e.s.id)
	return sourceTestAddr(r, e.s.source.String())
}

func (e *sourceTestEnv) grant(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.clipboardGrant(w, e.grantRequest(t))
	var resp transfer.DirectClipboardGrant
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Grant == "" || resp.Grant == e.s.token {
		t.Fatalf("invalid grant response, status %d", w.Code)
	}
	return resp.Grant
}

func sourceTestStreamRequest(key string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, ClipboardStreamPath, nil)
	r.Header.Set("Authorization", "Bearer "+key)
	return sourceTestAddr(r, sourceTestPeer)
}

func (e *sourceTestEnv) rejectStream(t *testing.T, r *http.Request) {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.clipboardStream(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid stream request status %d", w.Code)
	}
}

func TestClipboardDirectSourceGrantPermissions(t *testing.T) {
	e := newSourceTest(t)
	for _, test := range []struct {
		name   string
		change func(*http.Request)
		status int
	}{
		{"missing session", func(r *http.Request) { r.Header.Del(transfer.SessionHeader) }, http.StatusUnauthorized},
		{"wrong controller", func(r *http.Request) { r.RemoteAddr = "192.168.45.12:3210" }, http.StatusUnauthorized},
		{"missing auth", func(r *http.Request) { r.Header.Del("Authorization") }, http.StatusUnauthorized},
		{"bad batch", func(r *http.Request) {
			r.Body = io.NopCloser(bytes.NewBufferString(`{"fileBatch":"stale","expectedCount":1,"targetIP":"192.168.45.11"}`))
		}, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := e.grantRequest(t)
			test.change(r)
			w := httptest.NewRecorder()
			e.h.clipboardGrant(w, r)
			if w.Code != test.status {
				t.Fatalf("status %d", w.Code)
			}
		})
	}
	for _, target := range []string{sourceTestLocal, "10.99.1.5", "127.0.0.1", "8.8.8.8", "::1", "fe80::1", "localhost"} {
		e.req.TargetIP = target
		w := httptest.NewRecorder()
		e.h.clipboardGrant(w, e.grantRequest(t))
		if w.Code != http.StatusForbidden {
			t.Fatalf("target %q status %d", target, w.Code)
		}
	}
	e.req.TargetIP = sourceTestPeer
	e.h.options.NetworkScope = pairing.ScopeCustom
	e.h.options.AllowedCIDRs = []netip.Prefix{netip.MustParsePrefix("10.10.0.0/16")}
	denied := httptest.NewRecorder()
	e.h.clipboardGrant(denied, e.grantRequest(t))
	if denied.Code != http.StatusForbidden {
		t.Fatalf("peer outside allowed network status %d", denied.Code)
	}
	e.h.options.NetworkScope = pairing.ScopeLAN
	e.req.ExpectedCount++
	w := httptest.NewRecorder()
	e.h.clipboardGrant(w, e.grantRequest(t))
	if w.Code != http.StatusConflict || e.s.clipFiles.direct != nil {
		t.Fatalf("wrong count status %d", w.Code)
	}
}

func TestClipboardDirectSourceGrantLifetime(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*sourceTestEnv)
	}{
		{"expired", func(e *sourceTestEnv) { e.s.clipFiles.direct.expires = time.Now().Add(-time.Second) }},
		{"session removed", func(e *sourceTestEnv) { e.h.active = nil }},
		{"disconnected", func(e *sourceTestEnv) { e.cancel() }},
		{"new batch", func(e *sourceTestEnv) { e.s.clipFiles.setCopied(&clipboardCopiedBatch{id: "next"}) }},
		{"new copy", func(e *sourceTestEnv) { e.s.cancelClipboardCopy() }},
		{"reissued", func(e *sourceTestEnv) { e.grant(t) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newSourceTest(t)
			key := e.grant(t)
			test.change(e)
			e.rejectStream(t, sourceTestStreamRequest(key))
		})
	}
}

func TestClipboardDirectSourceStreamHTTPS(t *testing.T) {
	src := t.TempDir()
	for _, path := range []string{"项目/空目录", "项目/子目录"} {
		if err := os.MkdirAll(filepath.Join(src, path), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{"项目/子目录/file": "nested", "top.txt": "top", "empty": ""} {
		if err := os.WriteFile(filepath.Join(src, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := newSourceTest(t, filepath.Join(src, "项目"), filepath.Join(src, "empty"), filepath.Join(src, "top.txt"))
	key := e.grant(t)
	e.s.recordClipboardSnapshot("switch", 42)
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.RemoteAddr = "192.168.45.12:4321" },
		func(r *http.Request) { r.Header.Set(transfer.SessionHeader, e.s.id) },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+e.s.token) },
		func(r *http.Request) { r.Header.Set("Authorization", key) },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") },
		func(r *http.Request) { r.URL.RawQuery = "session=x" },
		func(r *http.Request) { r.Method = http.MethodHead },
	} {
		r := sourceTestStreamRequest(key)
		change(r)
		e.rejectStream(t, r)
	}
	if e.s.clipFiles.copied.prepared {
		t.Fatal("unauthorized requests scanned the folder")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.h.clipboardStream(w, sourceTestAddr(r, sourceTestPeer))
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 10 * time.Second
	req, err := http.NewRequest(http.MethodGet, server.URL+ClipboardStreamPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != transfer.DirectClipboardContentType ||
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected stream response %d", resp.StatusCode)
	}
	items, err := transfer.ReadDirectClipboardManifest(resp.Body, 3)
	if err != nil || len(items) != 3 || !items[0].Folder || items[0].Name != "项目" || items[1].Name != "empty" || items[2].Name != "top.txt" {
		t.Fatalf("invalid manifest %+v, %v", items, err)
	}
	dest := t.TempDir()
	for _, item := range items {
		if item.ID != "" {
			t.Fatal("leaked per-file ID")
		}
		n, _, err := transfer.ReceiveClipboard(t.Context(), filepath.Join(dest, item.Name), 0600, resp.Body, item.ContentLength(), item.Folder, nil)
		if err != nil || n != item.Size {
			t.Fatalf("receive %q: %d, %v", item.Name, n, err)
		}
	}
	if tail, err := io.ReadAll(resp.Body); err != nil || len(tail) != 0 {
		t.Fatalf("unexpected trailing bytes: %d, %v", len(tail), err)
	}
	for path, body := range map[string]string{"项目/子目录/file": "nested", "top.txt": "top", "empty": ""} {
		if got, err := os.ReadFile(filepath.Join(dest, path)); err != nil || string(got) != body {
			t.Fatalf("file %q: %q, %v", path, got, err)
		}
	}
	if children, err := os.ReadDir(filepath.Join(dest, "项目", "空目录")); err != nil || len(children) != 0 {
		t.Fatal("empty folder missing")
	}
	e.rejectStream(t, sourceTestStreamRequest(key))
}

func TestClipboardDirectSourceChangedFileAbortsHTTPS(t *testing.T) {
	src := t.TempDir()
	first, last := filepath.Join(src, "first"), filepath.Join(src, "last")
	for _, file := range []string{first, last} {
		if err := os.WriteFile(file, make([]byte, 128<<10), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := newSourceTest(t, first, last)
	key := e.grant(t)
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.h.clipboardStream(w, sourceTestAddr(r, sourceTestPeer))
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 10 * time.Second
	req, err := http.NewRequest(http.MethodGet, server.URL+ClipboardStreamPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first file was not sent: %d", resp.StatusCode)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Fatal("missing file resulted in clean EOF")
	}
	e.rejectStream(t, sourceTestStreamRequest(key))
}

func TestClipboardDirectSourceCancellationAndReplay(t *testing.T) {
	for _, reason := range []string{"session", "request", "new batch"} {
		t.Run(reason, func(t *testing.T) {
			e := newSourceTest(t)
			key := e.grant(t)
			pipe, peer := net.Pipe()
			defer pipe.Close()
			defer peer.Close()
			blocked := make(chan struct{})
			finished := make(chan any, 1)
			r := sourceTestStreamRequest(key)
			reqCtx, cancel := context.WithCancel(r.Context())
			defer cancel()
			go func() {
				defer func() { finished <- recover() }()
				e.h.clipboardStream(&stalledDownload{ResponseWriter: httptest.NewRecorder(), pipe: pipe, blocked: blocked}, r.WithContext(reqCtx))
			}()
			select {
			case <-blocked:
			case <-time.After(5 * time.Second):
				t.Fatal("stream never reached blocked write")
			}
			e.rejectStream(t, sourceTestStreamRequest(key))
			e.rejectStream(t, sourceTestStreamRequest(""))
			if g := e.s.claimClipboardStream("", netip.MustParseAddr(sourceTestLocal), netip.MustParseAddr(sourceTestPeer), cancel); g != nil {
				t.Fatal("empty token reused a claimed stream")
			}
			switch reason {
			case "session":
				e.cancel()
			case "request":
				cancel()
			case "new batch":
				e.s.clipFiles.setCopied(nil)
			}
			select {
			case got := <-finished:
				if got != http.ErrAbortHandler {
					t.Fatalf("truncated response returned normally: %v", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("stream write did not stop")
			}
		})
	}
}
