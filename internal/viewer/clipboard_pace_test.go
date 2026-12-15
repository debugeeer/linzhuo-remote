package viewer

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"lanremote/internal/pairing"
)

func TestClipboardSpeedChoiceTLS(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 64<<10)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(data, b) {
				t.Errorf("bad upload: %d bytes, %v", len(b), err)
			}
			w.WriteHeader(http.StatusNoContent)
		} else {
			_, _ = w.Write(data)
		}
	}))
	defer server.Close()
	invite := pairing.Invite{Address: netip.MustParseAddrPort(server.Listener.Addr().String()), Fingerprint: sha256.Sum256(server.Certificate().Raw)}
	d := &desktopEndpoints{}
	for _, full := range []bool{false, true} {
		client, release := d.clipboardClient(invite, full)
		client.Timeout = 5 * time.Second
		if _, paced := client.Transport.(pacedClipboardTransport); paced == full {
			t.Fatalf("fullSpeed=%t set transport to %T", full, client.Transport)
		}
		start := time.Now()
		resp, err := client.Post(server.URL, fileContentType, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		up := time.Since(start)
		start = time.Now()
		resp, err = client.Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		down := time.Since(start)
		release()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("bad download: %d bytes, %v", len(got), err)
		}
		t.Logf("64 KiB loopback fullSpeed=%v, upload %v, download %v", full, up, down)
		if !full && (up < 240*time.Millisecond || down < 240*time.Millisecond) {
			t.Fatal("priority transfer bypassed pacing")
		}
	}
}
