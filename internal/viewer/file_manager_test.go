package viewer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
)

func startTestTLSFSHost(t *testing.T, denyFiles bool, wrapHandler func(http.Handler) http.Handler) (pairing.Invite, string) {
	t.Helper()
	inv, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	h := host.NewFSBrowseHandler(inv, denyFiles, false)
	if wrapHandler != nil {
		h = wrapHandler(h)
	}
	ts := httptest.NewUnstartedServer(h)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)

	live, err := inv.WithEndpoint(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}
	fpHex := hex.EncodeToString(live.Fingerprint[:])
	return live, fpHex
}

func waitForTransferDone(t *testing.T, fm *fileManager, jobID string, timeout time.Duration) FileTransferSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/fs/transfers", nil)
		fm.handleTransferList(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/fs/transfers = %d", rec.Code)
		}
		var payload struct {
			Transfers []FileTransferSnapshot `json:"transfers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal transfers: %v", err)
		}
		for _, snap := range payload.Transfers {
			if snap.ID == jobID && snap.Status != "queued" && snap.Status != "running" {
				return snap
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("transfer %s did not finish within %v", jobID, timeout)
	return FileTransferSnapshot{}
}

func TestFileManagerLocalAndRemoteProxyRoutes(t *testing.T) {
	liveInv, fpHex := startTestTLSFSHost(t, false, nil)
	shortID := fpHex[:12]

	fm := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{
		configDir: t.TempDir(),
		resolvePeer: func(deviceID string) (pairing.Invite, string, bool) {
			if deviceID == shortID || deviceID == fpHex {
				return liveInv, "Studio-PC", true
			}
			return pairing.Invite{}, "", false
		},
	})
	defer fm.Close()

	// 1. Local roots, mkdir, list.
	rec := httptest.NewRecorder()
	fm.handleLocalRoots(rec, httptest.NewRequest(http.MethodGet, "/api/fs/local/roots", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("local roots = %d", rec.Code)
	}
	var localRoots host.FSRootsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &localRoots); err != nil || len(localRoots.Roots) == 0 {
		t.Fatalf("unexpected local roots: %s", rec.Body.String())
	}

	localWork := t.TempDir()
	mkBody, _ := json.Marshal(map[string]string{"dir": localWork, "name": "LocalSub"})
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/fs/local/mkdir", bytes.NewReader(mkBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleLocalMkdir(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("local mkdir = %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	fm.handleLocalList(rec, httptest.NewRequest(http.MethodGet, "/api/fs/local/list?path="+url.QueryEscape(localWork), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "LocalSub") {
		t.Fatalf("local list = %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Remote roots, mkdir, rename, list, delete over pinned TLS 1.3 without leaking secrets.
	rec = httptest.NewRecorder()
	fm.handleRemoteRoots(rec, httptest.NewRequest(http.MethodGet, "/api/fs/remote/roots?deviceId="+shortID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("remote roots = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), liveInv.Token) || strings.Contains(rec.Body.String(), "lanremote://") {
		t.Fatalf("remote roots leaked token: %s", rec.Body.String())
	}

	remoteWork := t.TempDir()
	rmkBody, _ := json.Marshal(map[string]string{"deviceId": shortID, "dir": remoteWork, "name": "FolderA"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/fs/remote/mkdir", bytes.NewReader(rmkBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleRemoteMkdir(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("remote mkdir = %d: %s", rec.Code, rec.Body.String())
	}

	rrenBody, _ := json.Marshal(map[string]string{
		"deviceId": shortID,
		"path":     filepath.Join(remoteWork, "FolderA"),
		"newName":  "FolderB",
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/fs/remote/rename", bytes.NewReader(rrenBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleRemoteRename(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("remote rename = %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	fm.handleRemoteList(rec, httptest.NewRequest(http.MethodGet, "/api/fs/remote/list?deviceId="+shortID+"&path="+url.QueryEscape(remoteWork), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FolderB") {
		t.Fatalf("remote list = %d: %s", rec.Code, rec.Body.String())
	}

	rdelBody, _ := json.Marshal(map[string]any{
		"deviceId":  shortID,
		"path":      filepath.Join(remoteWork, "FolderB"),
		"recursive": true,
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/fs/remote/delete", bytes.NewReader(rdelBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleRemoteDelete(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("remote delete = %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Unknown deviceId -> 404.
	rec = httptest.NewRecorder()
	fm.handleRemoteRoots(rec, httptest.NewRequest(http.MethodGet, "/api/fs/remote/roots?deviceId=deadbeefcafe", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown device status = %d, want 404", rec.Code)
	}
}

func TestFileManagerEndToEndTLSRecursiveUploadAndDownload(t *testing.T) {
	liveInv, fpHex := startTestTLSFSHost(t, false, nil)
	shortID := fpHex[:12]

	fm := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{
		configDir: t.TempDir(),
		resolvePeer: func(deviceID string) (pairing.Invite, string, bool) {
			if deviceID == shortID {
				return liveInv, "RenderNode", true
			}
			return pairing.Invite{}, "", false
		},
	})
	defer fm.Close()

	// Build local source tree: single file + nested folder with empty subdir & binary payload.
	localSrcRoot := t.TempDir()
	singleFile := filepath.Join(localSrcRoot, "readme.txt")
	if err := os.WriteFile(singleFile, []byte("top-level-readme"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcFolder := filepath.Join(localSrcRoot, "ProjectTree")
	nestedDir := filepath.Join(srcFolder, "assets", "textures")
	emptySubDir := filepath.Join(srcFolder, "empty-sub")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptySubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bigBuf := make([]byte, 1<<20+777)
	if _, err := rand.Read(bigBuf); err != nil {
		t.Fatal(err)
	}
	bigHash := sha256.Sum256(bigBuf)
	if err := os.WriteFile(filepath.Join(nestedDir, "albedo.bin"), bigBuf, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcFolder, "manifest.json"), []byte(`{"v":1}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Recursive Upload (Local -> Remote) over TLS 1.3
	remoteTarget := t.TempDir()
	upReqBody, _ := json.Marshal(fileTransferRequest{
		DeviceID:    shortID,
		Direction:   "upload",
		SourcePaths: []string{singleFile, srcFolder},
		TargetDir:   remoteTarget,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/fs/transfer", bytes.NewReader(upReqBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleTransferStart(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start upload = %d: %s", rec.Code, rec.Body.String())
	}
	var upStarted FileTransferSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &upStarted); err != nil {
		t.Fatal(err)
	}

	upDone := waitForTransferDone(t, fm, upStarted.ID, 10*time.Second)
	if upDone.Status != "completed" || upDone.DoneFiles != 3 || upDone.TotalFiles != 3 {
		t.Fatalf("unexpected upload completion: %+v", upDone)
	}
	if upDone.DeviceName != "RenderNode" {
		t.Fatalf("deviceName = %q, want RenderNode", upDone.DeviceName)
	}

	// Verify remote files & tree structure.
	gotReadme, err := os.ReadFile(filepath.Join(remoteTarget, "readme.txt"))
	if err != nil || string(gotReadme) != "top-level-readme" {
		t.Fatalf("remote readme mismatch: %q err=%v", gotReadme, err)
	}
	gotBin, err := os.ReadFile(filepath.Join(remoteTarget, "ProjectTree", "assets", "textures", "albedo.bin"))
	if err != nil || sha256.Sum256(gotBin) != bigHash {
		t.Fatalf("remote binary hash mismatch: err=%v len=%d", err, len(gotBin))
	}
	if st, err := os.Stat(filepath.Join(remoteTarget, "ProjectTree", "empty-sub")); err != nil || !st.IsDir() {
		t.Fatalf("remote empty-sub missing: err=%v", err)
	}

	// 2. Recursive Download (Remote -> Local) over TLS 1.3
	localDownloadTarget := t.TempDir()
	dlReqBody, _ := json.Marshal(fileTransferRequest{
		DeviceID:  shortID,
		Direction: "download",
		SourcePaths: []string{
			filepath.Join(remoteTarget, "readme.txt"),
			filepath.Join(remoteTarget, "ProjectTree"),
		},
		TargetDir: localDownloadTarget,
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/fs/transfer", bytes.NewReader(dlReqBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleTransferStart(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start download = %d: %s", rec.Code, rec.Body.String())
	}
	var dlStarted FileTransferSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &dlStarted); err != nil {
		t.Fatal(err)
	}

	dlDone := waitForTransferDone(t, fm, dlStarted.ID, 10*time.Second)
	if dlDone.Status != "completed" || dlDone.DoneFiles != 3 || dlDone.TotalFiles != 3 {
		t.Fatalf("unexpected download completion: %+v", dlDone)
	}
	gotLocalBin, err := os.ReadFile(filepath.Join(localDownloadTarget, "ProjectTree", "assets", "textures", "albedo.bin"))
	if err != nil || sha256.Sum256(gotLocalBin) != bigHash {
		t.Fatalf("downloaded binary hash mismatch: err=%v len=%d", err, len(gotLocalBin))
	}
	gotLocalManifest, err := os.ReadFile(filepath.Join(localDownloadTarget, "ProjectTree", "manifest.json"))
	if err != nil || string(gotLocalManifest) != `{"v":1}` {
		t.Fatalf("downloaded manifest mismatch: %q err=%v", gotLocalManifest, err)
	}
	if st, err := os.Stat(filepath.Join(localDownloadTarget, "ProjectTree", "empty-sub")); err != nil || !st.IsDir() {
		t.Fatalf("downloaded empty-sub missing: err=%v", err)
	}
}

func TestFileManagerTransferCancelAndDenyFilesPropagation(t *testing.T) {
	// 1. Slow download handler to deterministically test cancellation mid-stream.
	startedDownload := make(chan struct{}, 1)
	liveInv, fpHex := startTestTLSFSHost(t, false, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/fs/download" {
				select {
				case startedDownload <- struct{}{}:
				default:
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", "10485760")
				w.WriteHeader(http.StatusOK)
				chunk := bytes.Repeat([]byte("A"), 32<<10)
				flusher, _ := w.(http.Flusher)
				for i := 0; i < 320; i++ {
					if r.Context().Err() != nil {
						return
					}
					if _, err := w.Write(chunk); err != nil {
						return
					}
					if flusher != nil {
						flusher.Flush()
					}
					select {
					case <-r.Context().Done():
						return
					case <-time.After(15 * time.Millisecond):
					}
				}
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	shortID := fpHex[:12]

	fm := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{
		configDir: t.TempDir(),
		resolvePeer: func(deviceID string) (pairing.Invite, string, bool) {
			if deviceID == shortID {
				return liveInv, "SlowPeer", true
			}
			return pairing.Invite{}, "", false
		},
	})
	defer fm.Close()

	remoteSrcDir := t.TempDir()
	remoteFile := filepath.Join(remoteSrcDir, "huge.bin")
	if err := os.WriteFile(remoteFile, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	localDest := t.TempDir()

	dlBody, _ := json.Marshal(fileTransferRequest{
		DeviceID:    shortID,
		Direction:   "download",
		SourcePaths: []string{remoteFile},
		TargetDir:   localDest,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/fs/transfer", bytes.NewReader(dlBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleTransferStart(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start cancelable download = %d: %s", rec.Code, rec.Body.String())
	}
	var started FileTransferSnapshot
	_ = json.Unmarshal(rec.Body.Bytes(), &started)

	select {
	case <-startedDownload:
	case <-time.After(5 * time.Second):
		t.Fatal("slow download did not start")
	}

	cancelBody, _ := json.Marshal(map[string]string{"id": started.ID})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/fs/transfer/cancel", bytes.NewReader(cancelBody))
	req.Header.Set("Content-Type", "application/json")
	fm.handleTransferCancel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel transfer = %d: %s", rec.Code, rec.Body.String())
	}

	done := waitForTransferDone(t, fm, started.ID, 5*time.Second)
	if done.Status != "canceled" {
		t.Fatalf("canceled job status = %q, want canceled", done.Status)
	}
	// Ensure no leaked .part or unpublished target file remains in localDest.
	entries, err := os.ReadDir(localDest)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 files after cancellation, found %d", len(entries))
	}

	// 2. DenyFiles propagation from remote host -> 403.
	denyInv, denyFP := startTestTLSFSHost(t, true, nil)
	denyID := denyFP[:12]
	fmDeny := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{
		configDir: t.TempDir(),
		resolvePeer: func(deviceID string) (pairing.Invite, string, bool) {
			if deviceID == denyID {
				return denyInv, "LockedPeer", true
			}
			return pairing.Invite{}, "", false
		},
	})
	defer fmDeny.Close()

	rec = httptest.NewRecorder()
	fmDeny.handleRemoteRoots(rec, httptest.NewRequest(http.MethodGet, "/api/fs/remote/roots?deviceId="+denyID, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DenyFiles proxy status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "机主已关闭文件传输权限") {
		t.Fatalf("DenyFiles proxy body = %q", rec.Body.String())
	}
}

func TestFileManagerDesktopAuthEnforcement(t *testing.T) {
	fm := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{configDir: t.TempDir()})
	defer fm.Close()

	d := &desktopEndpoints{
		key:   "secret-desktop-key",
		files: fm,
	}
	mux := http.NewServeMux()
	origin := "http://127.0.0.1:48733"
	mux.HandleFunc("GET /api/fs/local/roots", d.authorized(origin, d.files.handleLocalRoots))

	// Missing X-LanRemote-Desktop header -> 403.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fs/local/roots", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized status = %d, want 403", rec.Code)
	}

	// Valid X-LanRemote-Desktop header -> 200.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/fs/local/roots", nil)
	req.Header.Set("X-LanRemote-Desktop", "secret-desktop-key")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		raw, _ := io.ReadAll(rec.Body)
		t.Fatalf("authorized status = %d: %s", rec.Code, raw)
	}
}

func TestFileManagerCloseCancelsActiveTransfer(t *testing.T) {
	started := make(chan struct{}, 1)
	liveInv, fpHex := startTestTLSFSHost(t, false, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/fs/download" {
				select {
				case started <- struct{}{}:
				default:
				}
				w.Header().Set("Content-Length", "1048576")
				w.WriteHeader(http.StatusOK)
				<-r.Context().Done()
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	shortID := fpHex[:12]

	fm := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{
		configDir: t.TempDir(),
		resolvePeer: func(deviceID string) (pairing.Invite, string, bool) {
			if deviceID == shortID {
				return liveInv, "ClosingPeer", true
			}
			return pairing.Invite{}, "", false
		},
	})

	remoteDir := t.TempDir()
	remoteFile := filepath.Join(remoteDir, "stream.bin")
	if err := os.WriteFile(remoteFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	localDir := t.TempDir()
	body, _ := json.Marshal(fileTransferRequest{
		DeviceID:    shortID,
		Direction:   "download",
		SourcePaths: []string{remoteFile},
		TargetDir:   localDir,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/fs/transfer", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	fm.handleTransferStart(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body.String())
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download did not begin")
	}

	closed := make(chan struct{})
	go func() {
		fm.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("fileManager.Close hung on active transfer")
	}
}

func TestFileManagerTokenlessMutualTLSForTrustedLANPeer(t *testing.T) {
	inv, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	var gotAuthHeader string
	var gotClientCert bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fs/roots", func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		gotClientCert = r.TLS != nil && len(r.TLS.PeerCertificates) > 0
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"os":"windows","separator":"\\","roots":[{"id":"home","label":"主目录","kind":"quick","path":"C:\\Users\\Test"}]}`))
	})
	ts := httptest.NewUnstartedServer(mux)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequestClientCert,
	}
	ts.StartTLS()
	defer ts.Close()

	liveInv, err := inv.WithEndpoint(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}
	lanInv := liveInv
	lanInv.Token = "" // Tokenless pinned LAN peer
	fpHex := hex.EncodeToString(lanInv.Fingerprint[:])
	shortID := fpHex[:12]

	fm := newFileManagerWithOptions(context.Background(), nil, fileManagerOptions{
		configDir: t.TempDir(),
		resolvePeer: func(deviceID string) (pairing.Invite, string, bool) {
			if deviceID == shortID {
				return lanInv, "pc2-lan", true
			}
			return pairing.Invite{}, "", false
		},
		clientCert: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &cert, nil
		},
	})
	defer fm.Close()

	rec := httptest.NewRecorder()
	fm.handleRemoteRoots(rec, httptest.NewRequest(http.MethodGet, "/api/fs/remote/roots?deviceId="+shortID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("tokenless LAN remote roots = %d: %s", rec.Code, rec.Body.String())
	}
	if gotAuthHeader != "" {
		t.Fatalf("expected no Authorization header for empty token, got %q", gotAuthHeader)
	}
	if !gotClientCert {
		t.Fatal("expected mutual TLS client certificate to be sent on /fs/* request")
	}
}
