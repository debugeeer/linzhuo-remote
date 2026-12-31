package viewer

import (
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"lanremote/internal/pairing"
)

func TestForwardDiagnosesSignalingStage(t *testing.T) {
	check := func(t *testing.T, invite pairing.Invite, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		forward(w, httptest.NewRequest(http.MethodPost, "/api/connect", nil), invite.String(), "/connect", struct{}{})
		var result struct{ Error string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusBadGateway || !strings.Contains(result.Error, want) || strings.Contains(result.Error, invite.Token) {
			t.Fatalf("status=%d message=%q", w.Code, result.Error)
		}
	}
	newInvite := func(t *testing.T, addr net.Addr) pairing.Invite {
		t.Helper()
		invite, _, err := pairing.New(netip.MustParseAddrPort(addr.String()))
		if err != nil {
			t.Fatal(err)
		}
		return invite
	}

	t.Run("TCP refused", func(t *testing.T) {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		invite := newInvite(t, l.Addr())
		l.Close()
		check(t, invite, invite.Address.String()+" 的 TCP 端口")
	})
	t.Run("plain HTTP on TLS port", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		defer server.Close()
		invite := newInvite(t, server.Listener.Addr())
		check(t, invite, invite.Address.String()+" 的 TCP 端口，TLS 握手未完成")
	})
	t.Run("fingerprint and signal response", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		}))
		defer server.Close()
		invite := newInvite(t, server.Listener.Addr())
		check(t, invite, pairing.ErrFingerprint.Error())
		invite.Fingerprint = sha256.Sum256(server.Certificate().Raw)
		check(t, invite, invite.Address.String()+" 完成 TLS 握手，未收到信令响应")
	})
}

func TestChangePairingAddressKeepsIdentity(t *testing.T) {
	inv, _, err := pairing.New(netip.MustParseAddrPort("192.168.10.5:48731"))
	if err != nil {
		t.Fatal(err)
	}
	change := func(address string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]string{"invite": inv.String(), "address": address})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/pairing/address", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		changePairingAddress(w, req)
		return w
	}
	for _, address := range []string{"mac.example.test:48731", "[fd00::2]:48731", "100.64.0.2:48731"} {
		w := change(address)
		var result struct{ Invite string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
			t.Fatalf("address %q produced status %d, decode error %v", address, w.Code, err)
		}
		updated, err := pairing.Parse(result.Invite)
		if err != nil || updated.Authority() != address || updated.Fingerprint != inv.Fingerprint || updated.Token != inv.Token {
			t.Fatalf("address %q did not preserve the pairing identity: %v", address, err)
		}
	}
	if w := change("8.8.8.8:48731"); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), inv.Token) {
		t.Fatalf("invalid address produced status %d", w.Code)
	}
}

func TestConnectForwardsPreferCodecHeader(t *testing.T) {
	var gotCodecHeader string
	var gotChromaHeader string
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCodecHeader = r.Header.Get("X-Linzhuo-Codec")
		gotChromaHeader = r.Header.Get("X-Linzhuo-Chroma")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session":"s1","answer":{"type":"answer","sdp":"v=0"}}`))
	}))
	defer peer.Close()

	invite, _, err := pairing.New(netip.MustParseAddrPort(peer.Listener.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	invite.Fingerprint = sha256.Sum256(peer.Certificate().Raw)

	server, listener, origin, err := localServer(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	postConnect := func(preferCodec string, prefer444 bool) int {
		t.Helper()
		payload := map[string]any{
			"invite": invite.String(),
			"preset": "wired",
			"offer":  map[string]any{"type": "offer", "sdp": "v=0"},
		}
		if preferCodec != "" {
			payload["preferCodec"] = preferCodec
		}
		if prefer444 {
			payload["prefer444"] = true
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/connect", strings.NewReader(string(raw)))
		req.Host = listener.Addr().String()
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, req)
		return w.Code
	}

	gotCodecHeader, gotChromaHeader = "", ""
	if status := postConnect("h265", true); status != http.StatusOK || gotCodecHeader != "h265" || gotChromaHeader != "444" {
		t.Fatalf("preferCodec=h265 prefer444=true -> status=%d codec=%q chroma=%q, want 200 h265 444", status, gotCodecHeader, gotChromaHeader)
	}

	gotCodecHeader, gotChromaHeader = "stale", "stale"
	if status := postConnect("", false); status != http.StatusOK || gotCodecHeader != "" || gotChromaHeader != "" {
		t.Fatalf("default connect -> status=%d codec=%q chroma=%q, want 200 empty empty", status, gotCodecHeader, gotChromaHeader)
	}
}
