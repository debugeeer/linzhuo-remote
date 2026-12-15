package viewer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"lanremote/internal/transfer"
)

func TestControllerDirectClipboardOnlyExchangesMetadata(t *testing.T) {
	for _, test := range []struct {
		name    string
		full    bool
		final   string
		failure bool
	}{
		{"priority", false, `{"done":true,"batch":"received","count":1,"folders":1,"filesTotal":8}`, false},
		{"full", true, `{"done":true,"batch":"received","count":1,"folders":1,"filesTotal":8}`, false},
		{"truncated", false, "", true},
		{"failed", false, `{"done":true,"error":"磁盘空间不足"}`, true},
		{"partial", true, `{"done":true,"batch":"received","count":0}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			makePeer := func(token, session, path string, handler func(http.ResponseWriter, []byte)) pairing.Invite {
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodPost || r.URL.Path != path || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get(transfer.SessionHeader) != session {
						t.Error("unexpected data route or wrong session credentials")
						w.WriteHeader(403)
						return
					}
					b, err := io.ReadAll(io.LimitReader(r.Body, 2048))
					if err != nil || len(b) >= 2048 {
						t.Error("unexpected controller payload")
						w.WriteHeader(400)
						return
					}
					handler(w, b)
				}))
				t.Cleanup(srv.Close)
				return pairing.Invite{Address: netip.MustParseAddrPort(srv.Listener.Addr().String()), Token: token, Fingerprint: sha256.Sum256(srv.Certificate().Raw)}
			}
			source := makePeer("source-private", "source-session", host.ClipboardGrantPath, func(w http.ResponseWriter, b []byte) {
				var q transfer.DirectClipboardGrantRequest
				if json.Unmarshal(b, &q) != nil || q.FileBatch != "selection" || q.TargetIP != "127.0.0.1" || q.ExpectedCount != 1 || bytes.Contains(b, []byte("target-private")) {
					t.Error("bad grant scope")
				}
				io.WriteString(w, `{"grant":"single-use-read"}`)
			})
			dest := makePeer("target-private", "target-session", host.ClipboardDirectPath, func(w http.ResponseWriter, b []byte) {
				var q transfer.DirectClipboardRequest
				if json.Unmarshal(b, &q) != nil || q.SourceAddress != source.Address.String() || q.SourceFingerprint != hex.EncodeToString(source.Fingerprint[:]) ||
					q.Grant != "single-use-read" || q.FullSpeed == nil || *q.FullSpeed != test.full || q.ExpectedCount != 1 ||
					bytes.Contains(b, []byte("source-private")) || bytes.Contains(b, []byte("source-session")) || bytes.Contains(b, []byte("selection")) {
					t.Error("invalid target instructions")
				}
				w.Header().Set("Content-Type", "application/x-ndjson")
				io.WriteString(w, `{"total":1,"name":"项目","bytes":524288,"totalBytes":1073741824,"filesTotal":8}`+"\n"+test.final)
			})
			w := httptest.NewRecorder()
			reply := clipboardBatchReply{w: w, stream: true}
			req := directCopyRequest{Session: "target-session", SourceSession: "source-session", ExpectedCount: 1, FileBatch: "selection", FullSpeed: &test.full}
			err := coordinateDirectCopy(t.Context(), source, dest, req, &reply)
			if (err != nil) != test.failure {
				t.Fatalf("unexpected result %v", err)
			}
			status := w.Body.String()
			if strings.Contains(status, "single-use-read") || strings.Contains(status, "private") || !strings.Contains(status, "项目") || strings.Contains(status, `"batch":"received"`) == test.failure {
				t.Fatalf("wrong progress: %s", status)
			}
		})
	}
}

func TestControllerDirectClipboardRequiresChoiceAndDistinctPeers(t *testing.T) {
	inv, _, err := pairing.New(netip.MustParseAddrPort("192.168.5.8:12345"))
	if err != nil {
		t.Fatal(err)
	}
	full := false
	for _, speed := range []*bool{nil, &full} {
		b, _ := json.Marshal(directCopyRequest{Invite: inv.String(), SourceInvite: inv.String(), Session: "session", SourceSession: "other", FileBatch: "batch", ExpectedCount: 1, FullSpeed: speed})
		r := httptest.NewRequest(http.MethodPost, "/api/host/clipboard/direct-files", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		new(desktopEndpoints).clipboardDirectFiles(w, r)
		if w.Code != http.StatusBadRequest || (speed == nil) != strings.Contains(w.Body.String(), "传输速度") {
			t.Fatalf("response %d %s", w.Code, w.Body.String())
		}
	}
}
