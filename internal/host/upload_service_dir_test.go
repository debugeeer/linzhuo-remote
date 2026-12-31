package host

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lanremote/internal/transfer"
)

func TestUploadUsesConsoleDownloadsDirInServiceMode(t *testing.T) {
	fakeDownloads := t.TempDir()
	orig := resolveMCPDownloadsDirFunc
	var gotServiceMode bool
	resolveMCPDownloadsDirFunc = func(serviceMode bool) (string, error) {
		gotServiceMode = serviceMode
		return fakeDownloads, nil
	}
	t.Cleanup(func() {
		resolveMCPDownloadsDirFunc = orig
	})

	connected := make(chan struct{})
	close(connected)
	s := &session{
		ctx:       t.Context(),
		id:        "sess-svc-upload",
		token:     "tok-svc-upload",
		source:    netip.MustParseAddr("127.0.0.1"),
		connected: connected,
	}
	h := &host{
		ctx:     t.Context(),
		options: Options{serviceMode: true},
		active:  s,
	}

	srv := httptest.NewServer(http.HandlerFunc(h.upload))
	defer srv.Close()

	const payload = "service-mode-upload-verification"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+transfer.UploadPath, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set(transfer.SessionHeader, s.id)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(transfer.NameHeader, "hello.txt")

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do upload: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	if !gotServiceMode {
		t.Fatalf("expected resolveMCPDownloadsDirFunc to be called with serviceMode=true")
	}
	saved, err := os.ReadFile(filepath.Join(fakeDownloads, "Linzhuo", "hello.txt"))
	if err != nil {
		t.Fatalf("expected uploaded file under console user Downloads/Linzhuo: %v", err)
	}
	if string(saved) != payload {
		t.Fatalf("saved content = %q, want %q", string(saved), payload)
	}
}
