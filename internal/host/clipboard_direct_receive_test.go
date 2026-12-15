package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/pairing"
	"lanremote/internal/transfer"
)

func TestDirectClipboardReceiverAdmission(t *testing.T) {
	h, s, _ := newClipboardTestSession(t)
	h.options.approvals = true
	h.options.isDirectLAN = func(local, peer netip.Addr) bool {
		return netip.MustParsePrefix("192.168.4.0/24").Contains(peer)
	}
	h.invite.Address = netip.MustParseAddrPort("192.168.4.2:48731")
	local := netip.MustParseAddr("192.168.4.1")
	peer := pairing.Invite{Fingerprint: [32]byte{1}}
	for _, addr := range []string{"192.168.4.1", "192.168.4.2", "192.168.7.3", "127.0.0.1", "100.66.0.1", "8.8.8.8", "192.168.4.3"} {
		peer.Address = netip.AddrPortFrom(netip.MustParseAddr(addr), 48731)
		if h.allowDirectClipboardSource(local, peer) != (addr == "192.168.4.3") {
			t.Fatalf("unexpected LAN admission for %s", addr)
		}
	}
	peer.Fingerprint = h.invite.Fingerprint
	if h.allowDirectClipboardSource(local, peer) {
		t.Fatal("accepted this device on a second interface")
	}

	full := true
	request := transfer.DirectClipboardRequest{SourceAddress: "127.0.0.1:48731", SourceFingerprint: strings.Repeat("a", 64),
		Grant: "short-lived-grant", ExpectedCount: 1, FullSpeed: &full}
	call := func(req transfer.DirectClipboardRequest, authorized bool, want int) {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		r := clipboardTestRequest(t, http.MethodPost, ClipboardDirectPath, bytes.NewReader(raw), int64(len(raw)), s)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Content-Type", "application/json")
		if !authorized {
			r.Header.Del("Authorization")
		}
		w := httptest.NewRecorder()
		h.clipboardDirect(w, r)
		if w.Code != want {
			t.Errorf("status %d, want %d", w.Code, want)
		}
	}
	call(request, false, http.StatusUnauthorized)
	call(request, true, http.StatusForbidden)
	request.Grant = s.token
	call(request, true, http.StatusBadRequest)
	request.Grant = "another-grant"
	request.FullSpeed = nil
	call(request, true, http.StatusBadRequest)
}

// The admission test above rejects loopback. Start at the post-admission
// boundary so the complete pinned HTTPS stream stays inside a test process.
func clipboardReceiverServer(t *testing.T, s *session, handler http.HandlerFunc, count int, fullSpeed, wrongPin bool) *httptest.Server {
	t.Helper()
	src := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wrongPin || r.Method != http.MethodGet || r.URL.RequestURI() != ClipboardStreamPath ||
			r.Header.Get("Authorization") != "Bearer one-time" || r.Header.Get(transfer.SessionHeader) != "" {
			t.Error("unexpected outbound request or leaked credentials")
			http.Error(w, "rejected", http.StatusForbidden)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(src.Close)
	source := pairing.Invite{Address: src.Listener.Addr().(*net.TCPAddr).AddrPort(), Fingerprint: sha256.Sum256(src.Certificate().Raw)}
	if wrongPin {
		source.Fingerprint[0] ^= 0xff
	}
	req := transfer.DirectClipboardRequest{Grant: "one-time", FullSpeed: &fullSpeed, ExpectedCount: count}
	dst := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.receiveDirectClipboard(w, r, requestLocalAddress(r).Addr(), source, req)
	}))
	dst.Client().Timeout = 8 * time.Second
	t.Cleanup(dst.Close)
	return dst
}

func clipboardDirectReply(t *testing.T, s *session, dst *httptest.Server) (transfer.ClipboardProgress, transfer.ClipboardBatchResult) {
	t.Helper()
	r := clipboardTestRequest(t, http.MethodPost, dst.URL+ClipboardDirectPath, nil, 0, s)
	header, data := folderClipboardResponse(t, dst, r, http.StatusOK)
	if !strings.HasPrefix(header.Get("Content-Type"), "application/x-ndjson") ||
		bytes.Contains(data, []byte("DO_NOT_LEAK")) || bytes.Contains(data, []byte("one-time")) {
		t.Fatal("unsafe or invalid controller response")
	}
	var p transfer.ClipboardProgress
	var result transfer.ClipboardBatchResult
	events := bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
	for i, line := range events {
		if i == len(events)-1 {
			if json.Unmarshal(line, &result) != nil || !result.Done {
				t.Fatalf("invalid completion event %q", line)
			}
		} else {
			p = transfer.ClipboardProgress{}
			if json.Unmarshal(line, &p) != nil || (i == 0 && !p.Scanning) {
				t.Fatalf("unexpected progress event %q", line)
			}
		}
	}
	return p, result
}

func TestDirectClipboardReceiverMixedSelection(t *testing.T) {
	h, s, _ := newClipboardTestSession(t)
	var diagnostics bytes.Buffer
	h.logger = log.New(&diagnostics, "", 0)
	s.host = h
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "说明.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := transfer.ScanFolder(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	items := []transfer.ClipboardItem{
		{Name: "同名", Folder: true, Files: plan.Files, Size: plan.Bytes, WireSize: plan.WireSize},
		{Name: "同名", Size: 3}, {Name: "零字节"},
	}
	if err := transfer.WriteDirectClipboardManifest(&stream, items); err != nil {
		t.Fatal(err)
	}
	if err := plan.Write(t.Context(), &stream, nil); err != nil {
		t.Fatal(err)
	}
	stream.WriteString("abc")
	dst := clipboardReceiverServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", transfer.DirectClipboardContentType)
		_, _ = w.Write(stream.Bytes())
	}, 3, false, false)
	p, result := clipboardDirectReply(t, s, dst)
	if got := diagnostics.String(); !strings.Contains(got, "[clipboard-direct] 目标设备开始接收 fullSpeed=false items=3") ||
		!strings.Contains(got, "目标设备接收完成 bytes=8 elapsed=") || strings.Contains(got, "同名") || strings.Contains(got, "one-time") {
		t.Fatal("diagnostic summary missing or unsafe")
	}
	if result.Error != "" || result.Batch == "" || result.Folders != 1 || result.Count != 3 || result.FilesTotal != 3 ||
		p.Completed != 3 || p.Total != 3 || p.Bytes != 8 || p.TotalBytes != 8 || p.FilesDone != 3 {
		t.Fatalf("incomplete progress %+v, result %+v", p, result)
	}
	paths, err := s.clipFiles.takePastedBatch(result.Batch, 3)
	if err != nil || len(paths) != 3 || paths[0] == paths[1] || filepath.Base(paths[0]) != "同名" || filepath.Base(paths[1]) != "同名" {
		t.Fatalf("missing or merged selection %v, %v", paths, err)
	}
	if entries, err := os.ReadDir(filepath.Join(paths[0], "空目录")); err != nil || len(entries) != 0 {
		t.Fatal("lost empty folder")
	}
	for path, want := range map[string]string{filepath.Join(paths[0], "说明.txt"): "hello", paths[1]: "abc", paths[2]: ""} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("invalid file contents for %q", path)
		}
	}
}

func TestDirectClipboardReceiverRejectsIncompleteAndUntrustedSources(t *testing.T) {
	for _, kind := range []string{"short", "extra", "wrong-count", "space", "redirect", "wrong-pin", "scan", "expired", "content-type"} {
		t.Run(kind, func(t *testing.T) {
			_, s, _ := newClipboardTestSession(t)
			items := []transfer.ClipboardItem{{Name: "first", Size: 1}, {Name: "second", Size: 1}}
			if kind == "space" {
				items[1].Size = 1 << 60
			}
			var stream bytes.Buffer
			if err := transfer.WriteDirectClipboardManifest(&stream, items); err != nil {
				t.Fatal(err)
			}
			stream.WriteString("x")
			if kind != "short" {
				stream.WriteString("y")
			}
			if kind == "extra" {
				stream.WriteString("z")
			}
			count := 2
			if kind == "wrong-count" {
				count++
			}
			dst := clipboardReceiverServer(t, s, func(w http.ResponseWriter, r *http.Request) {
				switch kind {
				case "expired":
					http.Error(w, "DO_NOT_LEAK", http.StatusUnauthorized)
					return
				case "scan":
					http.Error(w, "DO_NOT_LEAK", http.StatusConflict)
					return
				case "redirect":
					http.Redirect(w, r, "/DO_NOT_LEAK", http.StatusFound)
					return
				case "content-type":
					w.Header().Set("Content-Type", "application/octet-stream")
				default:
					w.Header().Set("Content-Type", transfer.DirectClipboardContentType)
				}
				_, _ = w.Write(stream.Bytes())
			}, count, true, kind == "wrong-pin")
			_, result := clipboardDirectReply(t, s, dst)
			if result.Error == "" || result.Batch != "" {
				t.Fatal("published invalid batch")
			}
			want := map[string]string{"expired": "授权已失效", "scan": "无法读取文件清单", "space": "磁盘空间不足", "wrong-pin": "身份验证失败"}
			if !strings.Contains(result.Error, want[kind]) {
				t.Fatalf("incorrect diagnostic for %s: %s", kind, result.Error)
			}
			s.clipFiles.mu.Lock()
			defer s.clipFiles.mu.Unlock()
			if s.clipFiles.pasting != nil {
				t.Fatal("partial batch kept")
			}
			cache, _ := os.UserCacheDir()
			if entries, err := os.ReadDir(filepath.Join(cache, "Linzhuo", "ClipboardPaste")); len(entries) != 0 || err != nil && !os.IsNotExist(err) {
				t.Fatalf("partial data leaked: %v, %v", entries, err)
			}
		})
	}
}

func TestDirectClipboardReceiverCancelsExclusiveBatch(t *testing.T) {
	_, s, cancel := newClipboardTestSession(t)
	var payload bytes.Buffer
	if err := transfer.WriteDirectClipboardManifest(&payload, []transfer.ClipboardItem{{Name: "first", Size: 1}, {Name: "second", Size: 50}}); err != nil {
		t.Fatal(err)
	}
	payload.WriteString("x")
	dst := clipboardReceiverServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", transfer.DirectClipboardContentType)
		_, _ = w.Write(payload.Bytes())
		_ = http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("source never canceled")
		}
	}, 2, true, false)
	req := clipboardTestRequest(t, http.MethodPost, dst.URL+ClipboardDirectPath, nil, 0, s)
	resp, err := dst.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	decoder := json.NewDecoder(resp.Body)
	for {
		var p transfer.ClipboardProgress
		if err := decoder.Decode(&p); err != nil {
			t.Fatal(err)
		}
		if !p.Scanning {
			break
		}
	}
	s.clipFiles.mu.Lock()
	id := s.clipFiles.pasting.id
	s.clipFiles.mu.Unlock()
	if _, err := s.clipFiles.takePastedBatch(id, 1); err == nil {
		t.Fatal("accepted unfinished batch")
	}
	if _, err := s.clipFiles.beginPasteUpload(context.Background(), "other"); err == nil {
		t.Fatal("concurrent batch allowed")
	}
	cancel()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	s.clipFiles.mu.Lock()
	defer s.clipFiles.mu.Unlock()
	if s.clipFiles.pasting != nil {
		t.Fatal("disconnected batch remains")
	}
}
