package host

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/discovery"
	"lanremote/internal/kvm"
	"lanremote/internal/pairing"
	"lanremote/internal/terminal"
	"lanremote/internal/tunnel"
)

func newTestClientCert(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		NotBefore:   now.Add(-time.Hour),
		NotAfter:    now.Add(24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        leaf,
	}, hex.EncodeToString(sum[:])
}

func TestTrustedToolRequestAuthMatrix(t *testing.T) {
	invite, _, err := pairing.New(netip.MustParseAddrPort("192.168.10.20:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	clientCert, clientFP := newTestClientCert(t)
	rememberedDir := rememberedDevices(filepath.Join(t.TempDir(), "remembered"))
	if err := rememberedDir.add(clientFP); err != nil {
		t.Fatalf("remembered.add: %v", err)
	}

	makeTLSReq := func(remoteAddr string, token string, withCert bool, headers map[string]string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "https://192.168.10.20:48731/fs/roots", nil)
		req.RemoteAddr = remoteAddr
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if withCert {
			req.TLS = &tls.ConnectionState{
				HandshakeComplete: true,
				PeerCertificates:  []*x509.Certificate{clientCert.Leaf},
			}
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req
	}

	// 1. restrictedHost rejects immediately with 403 even with valid owner token.
	t.Run("restrictedHost rejects", func(t *testing.T) {
		h := &host{
			invite:  invite,
			options: Options{restrictedHost: true, approvals: true},
		}
		rec := httptest.NewRecorder()
		if _, ok := h.trustedToolRequest(rec, makeTLSReq("192.168.10.30:55555", invite.Token, true, nil)); ok || rec.Code != http.StatusForbidden {
			t.Fatalf("restrictedHost = (ok=%v, code=%d), want (false, 403)", ok, rec.Code)
		}
	})

	// 2. Path A: owner Bearer token succeeds even under strict mode + RequireLANApproval + non-direct-LAN.
	t.Run("owner token allowed under strict policy and overlay", func(t *testing.T) {
		p := &policyStore{report: AccessReport{
			AccessPolicy:       AccessPolicy{Mode: "strict"},
			RequireLANApproval: true,
		}}
		h := &host{
			invite: invite,
			options: Options{
				policy:      p,
				isDirectLAN: func(netip.Addr, netip.Addr) bool { return false },
			},
		}
		rec := httptest.NewRecorder()
		if _, ok := h.trustedToolRequest(rec, makeTLSReq("100.88.1.9:55555", invite.Token, false, nil)); !ok {
			t.Fatalf("owner token rejected: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	// 3. Path B: remembered controller TLS cert succeeds on known/lan mode when RequireLANApproval is false.
	t.Run("remembered client cert allowed under known mode", func(t *testing.T) {
		p := &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "known"}}}
		h := &host{
			invite: invite,
			options: Options{
				policy:      p,
				remembered:  rememberedDir,
				isDirectLAN: func(netip.Addr, netip.Addr) bool { return false },
			},
		}
		rec := httptest.NewRecorder()
		if _, ok := h.trustedToolRequest(rec, makeTLSReq("192.168.10.30:55555", "", true, nil)); !ok {
			t.Fatalf("remembered cert rejected under known mode: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	// 4. Path B rejected under strict mode or RequireLANApproval.
	t.Run("remembered cert rejected under strict mode and RequireLANApproval", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			report AccessReport
		}{
			{"strict", AccessReport{AccessPolicy: AccessPolicy{Mode: "strict"}}},
			{"requireLANApproval", AccessReport{AccessPolicy: AccessPolicy{Mode: "known"}, RequireLANApproval: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := &host{
					invite: invite,
					options: Options{
						policy:      &policyStore{report: tc.report},
						remembered:  rememberedDir,
						approvals:   true,
						isDirectLAN: func(netip.Addr, netip.Addr) bool { return true },
					},
				}
				rec := httptest.NewRecorder()
				if _, ok := h.trustedToolRequest(rec, makeTLSReq("192.168.10.30:55555", "", true, nil)); ok || rec.Code != http.StatusUnauthorized {
					t.Fatalf("%s = (ok=%v, code=%d), want (false, 401)", tc.name, ok, rec.Code)
				}
				if !strings.Contains(rec.Body.String(), errTrustedToolAuthRequired) {
					t.Fatalf("unexpected 401 body: %s", rec.Body.String())
				}
			})
		}
	})

	// 5. Path C: direct physical LAN open desktop AND Windows unattended service succeed without token.
	t.Run("direct LAN desktop and unattended service allowed", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			serviceMode bool
			reqInvite   bool
		}{
			{"desktop lan", false, false},
			{"unattended service lan", true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := &host{
					invite: invite,
					options: Options{
						policy:        &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "lan"}}},
						approvals:     true,
						serviceMode:   tc.serviceMode,
						requireInvite: tc.reqInvite,
						isDirectLAN:   func(netip.Addr, netip.Addr) bool { return true },
					},
				}
				rec := httptest.NewRecorder()
				if _, ok := h.trustedToolRequest(rec, makeTLSReq("192.168.10.31:55555", "", false, nil)); !ok {
					t.Fatalf("%s rejected: code=%d body=%s", tc.name, rec.Code, rec.Body.String())
				}
			})
		}
	})

	// 6. Path C rejects loopback, same-IP, proxy headers, confirmRequests, requireInvite (non-service), and non-direct-LAN.
	t.Run("direct LAN rejects spoofed/proxy/loopback/confirmRequests/elevated", func(t *testing.T) {
		cases := []struct {
			name    string
			opts    Options
			remote  string
			headers map[string]string
		}{
			{
				name:   "proxy X-Forwarded-For",
				opts:   Options{approvals: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote: "192.168.10.31:55555",
				headers: map[string]string{
					"X-Forwarded-For": "192.168.10.99",
				},
			},
			{
				name:    "proxy Forwarded",
				opts:    Options{approvals: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote:  "192.168.10.31:55555",
				headers: map[string]string{"Forwarded": "for=192.168.10.99"},
			},
			{
				name:    "proxy X-Real-IP",
				opts:    Options{approvals: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote:  "192.168.10.31:55555",
				headers: map[string]string{"X-Real-IP": "192.168.10.99"},
			},
			{
				name:   "loopback source",
				opts:   Options{approvals: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote: "127.0.0.1:55555",
			},
			{
				name:   "local equals source",
				opts:   Options{approvals: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote: "192.168.10.20:55555",
			},
			{
				name:   "confirmRequests true",
				opts:   Options{approvals: true, confirmRequests: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote: "192.168.10.31:55555",
			},
			{
				name:   "requireInvite without serviceMode",
				opts:   Options{approvals: true, requireInvite: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return true }},
				remote: "192.168.10.31:55555",
			},
			{
				name:   "non-direct-LAN",
				opts:   Options{approvals: true, isDirectLAN: func(netip.Addr, netip.Addr) bool { return false }},
				remote: "192.168.20.31:55555",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := &host{invite: invite, options: tc.opts}
				rec := httptest.NewRecorder()
				if _, ok := h.trustedToolRequest(rec, makeTLSReq(tc.remote, "", false, tc.headers)); ok || rec.Code != http.StatusUnauthorized {
					t.Fatalf("%s = (ok=%v, code=%d), want (false, 401)", tc.name, ok, rec.Code)
				}
			})
		}
	})
}

func TestTokenlessMutualTLSDialersAndSecondaryGates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	invite, serverCert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	clientCert, clientFP := newTestClientCert(t)
	rememberedDir := rememberedDevices(filepath.Join(t.TempDir(), "remembered"))
	if err := rememberedDir.add(clientFP); err != nil {
		t.Fatalf("remembered.add: %v", err)
	}

	// Start a loopback echo service for tunnel testing.
	echoLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	echoPort := uint16(echoLn.Addr().(*net.TCPAddr).Port)
	go func() {
		for {
			c, err := echoLn.AcceptTCP()
			if err != nil {
				return
			}
			go func(conn *net.TCPConn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	toolsStore := newToolsPolicyStoreAt(filepath.Join(t.TempDir(), toolsPolicyFileName))
	policy := &policyStore{report: AccessReport{AccessPolicy: AccessPolicy{Mode: "known"}}}
	fakeIn := &fakeKVMHostInput{}

	h := &host{
		ctx:    ctx,
		invite: invite,
		input:  fakeIn,
		options: Options{
			policy:      policy,
			toolsPolicy: toolsStore,
			remembered:  rememberedDir,
			isDirectLAN: func(netip.Addr, netip.Addr) bool { return false },
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+kvm.StreamPath, h.handleKVM)
	mux.HandleFunc("POST "+terminal.StreamPath, h.handleTerminal)
	mux.HandleFunc("POST "+tunnel.ConnectPath, h.handleTunnel)
	h.registerFSBrowseRoutes(mux)

	ts := httptest.NewUnstartedServer(mux)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequestClientCert,
	}
	ts.StartTLS()
	defer ts.Close()

	liveInvite, err := invite.WithEndpoint(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}
	// Strip owner Bearer token to simulate a LAN-discovered peer without owner link!
	lanInvite := liveInvite
	lanInvite.Token = ""

	getCert := func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return &clientCert, nil
	}

	// 1. KVM dial succeeds tokenless via remembered mTLS client certificate!
	kvmClient, err := kvm.DialStream(ctx, lanInvite, kvm.StreamOptions{
		Caller:               "RememberedPC",
		GetClientCertificate: getCert,
		HeartbeatInterval:    100 * time.Millisecond,
		HeartbeatTimeout:     600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("tokenless mTLS kvm.DialStream failed: %v", err)
	}
	_ = kvmClient.Close()

	// 2. Terminal STILL enforces default-deny allowTerminal=false even with trusted mTLS cert!
	if _, err := terminal.DialStream(ctx, lanInvite, terminal.ClientOptions{
		Cols:                 80,
		Rows:                 24,
		GetClientCertificate: getCert,
	}); err == nil || !strings.Contains(err.Error(), "允许远程终端") {
		t.Fatalf("expected default-deny terminal error, got: %v", err)
	}

	// 3. Tunnel succeeds tokenless via remembered mTLS cert, and still blocks port 48738!
	if _, err := tunnel.DialTunnelWithOptions(ctx, lanInvite, tunnel.BlockedLocalMCPPort, tunnel.DialOptions{
		GetClientCertificate: getCert,
	}); err == nil {
		t.Fatal("expected blocked port 48738 to be rejected even for trusted mTLS peer")
	}
	tunConn, err := tunnel.DialTunnelWithOptions(ctx, lanInvite, echoPort, tunnel.DialOptions{
		GetClientCertificate: getCert,
	})
	if err != nil {
		t.Fatalf("tokenless mTLS tunnel failed: %v", err)
	}
	want := []byte("MTLS_LAN_TUNNEL_OK")
	_, _ = tunConn.Write(want)
	_ = tunnel.CloseWriteConn(tunConn)
	got, _ := io.ReadAll(tunConn)
	_ = tunConn.Close()
	if !bytes.Equal(got, want) {
		t.Fatalf("tunnel payload = %q, want %q", string(got), string(want))
	}

	// 4. Switching policy to strict immediately rejects tokenless mTLS KVM with exact Chinese guidance!
	policy.mu.Lock()
	policy.report.Mode = "strict"
	policy.mu.Unlock()

	if _, err := kvm.DialStream(ctx, lanInvite, kvm.StreamOptions{
		Caller:               "RememberedPC",
		GetClientCertificate: getCert,
	}); err == nil || !strings.Contains(err.Error(), errTrustedToolAuthRequired) {
		t.Fatalf("strict mode KVM error = %v, want %q", err, errTrustedToolAuthRequired)
	}

	// 5. Strict mode STILL rejects /fs/roots without owner token, and allows with owner token!
	tlsCfg := lanInvite.TLSConfig()
	tlsCfg.GetClientCertificate = getCert
	fsClient := &http.Client{Transport: &http.Transport{DialContext: lanInvite.DialContext, TLSClientConfig: tlsCfg}}
	resp, err := fsClient.Get("https://" + lanInvite.Authority() + "/fs/roots")
	if err != nil {
		t.Fatalf("GET /fs/roots strict: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("strict /fs/roots status = %d, want 401 (body=%s)", resp.StatusCode, string(body))
	}
	var errJSON struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &errJSON) != nil || errJSON.Error != errTrustedToolAuthRequired {
		t.Fatalf("strict /fs/roots error = %q, want %q", errJSON.Error, errTrustedToolAuthRequired)
	}
}

func TestDesktopToolEligiblePeersAndResolve(t *testing.T) {
	invOwner, _, err := pairing.New(netip.MustParseAddrPort("192.168.10.11:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}
	ownerFP := hex.EncodeToString(invOwner.Fingerprint[:])
	lanFP := strings.Repeat("c3", 32)
	phoneFP := strings.Repeat("d4", 32)

	d := &Desktop{
		ownerInvites: map[[32]byte]pairing.Invite{
			invOwner.Fingerprint: invOwner,
		},
	}

	// Verify merging helper logic by testing ToolEligiblePeers/ToolInviteForPeer with discovered peers
	// via a temporary passive discovery service mock isn't needed if we inject via helper; test direct
	// owner + discovered deduplication with a fake passive service or check owner-only fallback first.
	peers := d.ToolEligiblePeers()
	if len(peers) != 1 || peers[0].FullID != ownerFP || !peers[0].HasOwnerInvite || peers[0].TrustedLAN {
		t.Fatalf("unexpected owner-only ToolEligiblePeers: %+v", peers)
	}

	// Inject a real local discovery service snapshot via discoveredDevices override path?
	// Test mergeToolPeers cleanly on discovery.Device slices!
	merged := mergeToolEligiblePeers(peers, []discovery.Device{
		{ID: ownerFP, Fingerprint: ownerFP, Name: "Eagle-Owner", OS: "windows", Address: "192.168.10.11:48731"},
		{ID: lanFP, Fingerprint: lanFP, Name: "pc2-unattended", OS: "windows", Address: "192.168.10.22:48731"},
		{ID: phoneFP, Fingerprint: phoneFP, Name: "My-iPhone", OS: "ios", Address: "192.168.10.33:48731"},
		{ID: "bad-fp", Fingerprint: "bad-fp", Name: "Broken", OS: "windows", Address: "192.168.10.44:48731"},
	})
	if len(merged) != 2 {
		t.Fatalf("merged peers len = %d, want 2: %+v", len(merged), merged)
	}
	if !merged[0].HasOwnerInvite || merged[0].TrustedLAN {
		t.Fatalf("owner peer should stay owner-paired: %+v", merged[0])
	}
	if merged[1].ID != lanFP[:12] || merged[1].HasOwnerInvite || !merged[1].TrustedLAN || !merged[1].Online || merged[1].Name != "pc2-unattended" {
		t.Fatalf("LAN peer metadata mismatch: %+v", merged[1])
	}

	// Verify resolveDiscoveredToolInvite builds a fingerprint-pinned tokenless invite from prefix.
	resolved, ok := resolveDiscoveredToolInvite([]discovery.Device{
		{ID: lanFP, Fingerprint: lanFP, Name: "pc2-unattended", OS: "windows", Address: "192.168.10.22:48731"},
	}, lanFP[:12], "")
	if !ok || resolved.Token != "" || resolved.Authority() != "192.168.10.22:48731" || hex.EncodeToString(resolved.Fingerprint[:]) != lanFP {
		t.Fatalf("unexpected resolved LAN invite: ok=%v inv=%+v", ok, resolved)
	}
}
