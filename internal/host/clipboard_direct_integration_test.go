package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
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

// Exercise the two production HTTPS handlers together over loopback. Only
// the network identities are simulated. The controller sees progress only.
func TestClipboardDirectFolderBetweenHosts(t *testing.T) {
	size := int64(513 << 20)
	if testing.Short() {
		size = 512 << 10
	}
	testDirectFolder(t, size, true)
}

func TestClipboardDirectLongCopy(t *testing.T) {
	if testing.Short() {
		t.Skip("exercise an uninterrupted transfer beyond the signaling timeout")
	}
	start := time.Now()
	testDirectFolder(t, 6<<20, false)
	if time.Since(start) < 24*time.Second {
		t.Fatal("priority mode bypassed the initial bandwidth budget")
	}
}

func testDirectFolder(t *testing.T, size int64, full bool) {
	t.Helper()
	server := func(handler http.Handler) *httptest.Server {
		srv := httptest.NewUnstartedServer(handler)
		srv.Config.ReadTimeout = 20 * time.Second
		srv.Config.WriteTimeout = 20 * time.Second
		srv.StartTLS()
		return srv
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "素材")
	if err := os.MkdirAll(filepath.Join(root, "项目", "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "项目", "大文件.bin")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	marker := []byte("only the receiver should see this payload")
	if _, err = f.Write(marker); err == nil {
		_, err = f.WriteAt(marker, size-int64(len(marker)))
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatalf("write: %v %v", err, closeErr)
	}
	src := newSourceTest(t, root)
	grant := src.grant(t)
	a := server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ClipboardStreamPath || r.Header.Get("Authorization") != "Bearer "+grant || r.Header.Get(transfer.SessionHeader) != "" {
			t.Error("unexpected stream request")
			w.WriteHeader(403)
			return
		}
		src.h.clipboardStream(w, sourceTestAddr(r, sourceTestPeer))
	}))
	defer a.Close()
	invite := pairing.Invite{Address: netip.MustParseAddrPort(a.Listener.Addr().String()), Fingerprint: sha256.Sum256(a.Certificate().Raw)}
	_, dst, _ := newClipboardTestSession(t)
	b := server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dst.receiveDirectClipboard(w, r, netip.MustParseAddr("127.0.0.1"), invite, transfer.DirectClipboardRequest{Grant: grant, ExpectedCount: 1, FullSpeed: &full})
	}))
	defer b.Close()
	client := b.Client()
	client.Timeout = 2 * time.Minute
	resp, err := client.Post(b.URL+ClipboardDirectPath, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != 200 || len(events) >= 1<<20 || bytes.Contains(events, marker) || bytes.Contains(events, []byte(grant)) {
		t.Fatalf("unexpected controller response: %d, %d bytes, %v", resp.StatusCode, len(events), err)
	}
	lines := bytes.Split(bytes.TrimSpace(events), []byte("\n"))
	var result transfer.ClipboardBatchResult
	if len(lines) < 3 || json.Unmarshal(lines[len(lines)-1], &result) != nil || !result.Done || result.Error != "" || result.Batch == "" || result.Count != 1 || result.Folders != 1 || result.FilesTotal != 1 {
		t.Fatalf("bad direct result: %s", lines[len(lines)-1])
	}
	var progress transfer.ClipboardProgress
	if json.Unmarshal(lines[len(lines)-2], &progress) != nil || progress.Bytes != size || progress.FilesDone != 1 {
		t.Fatalf("incomplete progress %+v", progress)
	}
	paths, err := dst.clipFiles.takePastedBatch(result.Batch, result.Count)
	if err != nil || len(paths) != 1 || filepath.Base(paths[0]) != "素材" {
		t.Fatalf("invalid staging result: %v, %v", paths, err)
	}
	if _, err := dst.clipFiles.takePastedBatch(result.Batch, result.Count); err == nil {
		t.Fatal("accepted duplicate paste")
	}
	if children, err := os.ReadDir(filepath.Join(paths[0], "项目", "空目录")); err != nil || len(children) != 0 {
		t.Fatal("empty subdirectory lost")
	}
	digest := func(p string) string {
		data, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer data.Close()
		hash := sha256.New()
		if n, err := io.Copy(hash, data); err != nil || n != size {
			t.Fatalf("payload length %d: %v", n, err)
		}
		return string(hash.Sum(nil))
	}
	if digest(path) != digest(filepath.Join(paths[0], "项目", "大文件.bin")) {
		t.Fatal("payload corruption")
	}
	t.Logf("direct file data %d bytes, controller progress %d bytes, SHA-256 verified", size, len(events))
}

func TestClipboardDirectPriorityReactsToViewer(t *testing.T) {
	s := &session{}
	body := io.NopCloser(bytes.NewReader([]byte("data")))
	fast, release := s.paceDirectClipboard(t.Context(), body, true)
	if fast != body {
		t.Fatal("full speed was paced")
	}
	release()
	slow, release := s.paceDirectClipboard(t.Context(), body, false)
	defer release()
	if slow == body {
		t.Fatal("priority transfer bypassed pacing")
	}
	s.observeDirectClipboard(&viewerVideoStats{at: time.Now().Add(-2 * time.Second)}, &viewerVideoStats{at: time.Now(), freezes: 1}, 10)
	start := time.Now()
	if _, err := io.ReadAll(slow); err != nil || time.Since(start) < time.Second {
		t.Fatalf("did not pause on frozen video: %v", err)
	}
}
