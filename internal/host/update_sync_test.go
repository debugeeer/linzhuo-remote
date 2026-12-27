package host

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/discovery"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

func TestRemoteUpdateAuthByLinkAndTrust(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	t.Run("direct LAN desktop accepts tokenless signed update", func(t *testing.T) {
		ctrl := &testUpdateController{
			status: UpdateStatus{State: "available", CurrentVersion: "1.0.0", Version: "1.0.1"},
		}
		ready := make(chan pairing.Invite, 1)
		stopped := make(chan error, 1)
		device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
		options := Options{
			Listen:      netip.MustParseAddrPort("127.0.0.1:0"),
			approvals:   true,
			isDirectLAN: func(netip.Addr, netip.Addr) bool { return true },
			routing:     func() func() { return func() {} },
			updater:     func() UpdateController { return ctrl },
		}
		go func() {
			stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(inv pairing.Invite, _ *host) {
				ready <- inv
			})
		}()
		t.Cleanup(func() {
			cancel()
			<-stopped
		})
		invite := <-ready

		discovered := invite
		discovered.Token = ""
		got, err := FetchPeerUpdate(ctx, discovered, http.MethodGet, false)
		if err != nil {
			t.Fatalf("direct LAN GET /update failed: %v", err)
		}
		if got.Version != "1.0.1" {
			t.Fatalf("unexpected GET /update status: %+v", got)
		}
		if got.InstanceID == "" || got.DesktopVersion != got.CurrentVersion || got.ServiceMode || got.HostState != "waiting" {
			t.Fatalf("missing runtime status: %+v", got)
		}
		wrongPin := discovered
		wrongPin.Fingerprint[0] ^= 1
		if _, err := FetchPeerUpdate(ctx, wrongPin, http.MethodGet, false); updateErrorCode(err) != "identity" {
			t.Fatalf("identity change should be terminal, got %v", err)
		}
		triggered, err := FetchPeerUpdate(ctx, discovered, http.MethodPost, true)
		if err != nil {
			t.Fatalf("direct LAN POST /update failed: %v", err)
		}
		if triggered.State != "installing" || !ctrl.install {
			t.Fatalf("direct LAN POST /update did not trigger install: %+v", triggered)
		}
	})

	t.Run("overlay peer requires remembered client cert or owner token", func(t *testing.T) {
		subCtx, subCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer subCancel()

		ctrl := &testUpdateController{
			status: UpdateStatus{State: "available", CurrentVersion: "1.0.0", Version: "1.0.1"},
		}
		remembered := rememberedDevices(filepath.Join(t.TempDir(), "remembered"))
		ready := make(chan pairing.Invite, 1)
		stopped := make(chan error, 1)
		device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
		options := Options{
			Listen:      netip.MustParseAddrPort("127.0.0.1:0"),
			approvals:   true,
			remembered:  remembered,
			isDirectLAN: func(netip.Addr, netip.Addr) bool { return false },
			routing:     func() func() { return func() {} },
			updater:     func() UpdateController { return ctrl },
		}
		go func() {
			stopped <- serve(subCtx, options, device, testVideo, log.New(io.Discard, "", 0), func(inv pairing.Invite, _ *host) {
				ready <- inv
			})
		}()
		t.Cleanup(func() {
			subCancel()
			<-stopped
		})
		invite := <-ready

		// 1. Unknown overlay peer without owner token is rejected.
		discovered := invite
		discovered.Token = ""
		if _, err := FetchPeerUpdate(subCtx, discovered, http.MethodPost, true); updateErrorCode(err) != "permission" || ctrl.install {
			t.Fatal("untrusted overlay peer must not trigger /update")
		}

		// 2. After trusting this controller's TLS client certificate ("允许并记住"),
		// tokenless FetchPeerUpdate succeeds over mTLS.
		cert, err := discoveryClientCertificate(&tls.CertificateRequestInfo{
			SignatureSchemes: []tls.SignatureScheme{tls.Ed25519},
		})
		if err != nil || cert == nil || len(cert.Certificate) == 0 {
			t.Fatalf("discoveryClientCertificate failed: %v", err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatalf("ParseCertificate failed: %v", err)
		}
		sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
		fp := hex.EncodeToString(sum[:])
		if err := remembered.add(fp); err != nil {
			t.Fatalf("remembered.add failed: %v", err)
		}

		triggered, err := FetchPeerUpdate(subCtx, discovered, http.MethodPost, true)
		if err != nil {
			t.Fatalf("remembered overlay peer POST /update failed: %v", err)
		}
		if triggered.State != "installing" || !ctrl.install {
			t.Fatalf("remembered overlay peer POST /update did not trigger install: %+v", triggered)
		}

		// 3. Clearing remembered controllers immediately revokes access again.
		if err := remembered.clear(); err != nil {
			t.Fatal(err)
		}
		if _, err := FetchPeerUpdate(subCtx, discovered, http.MethodGet, false); err == nil {
			t.Fatal("revoked overlay controller should be rejected")
		}
	})

	t.Run("elevated service still requires owner token even on direct LAN", func(t *testing.T) {
		subCtx, subCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer subCancel()

		ctrl := &testUpdateController{
			status: UpdateStatus{State: "available", CurrentVersion: "1.0.0", Version: "1.0.1"},
		}
		ready := make(chan pairing.Invite, 1)
		stopped := make(chan error, 1)
		device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
		options := Options{
			Listen:        netip.MustParseAddrPort("127.0.0.1:0"),
			approvals:     true,
			requireInvite: true,
			isDirectLAN:   func(netip.Addr, netip.Addr) bool { return true },
			routing:       func() func() { return func() {} },
			updater:       func() UpdateController { return ctrl },
		}
		go func() {
			stopped <- serve(subCtx, options, device, testVideo, log.New(io.Discard, "", 0), func(inv pairing.Invite, _ *host) {
				ready <- inv
			})
		}()
		t.Cleanup(func() {
			subCancel()
			<-stopped
		})
		invite := <-ready

		discovered := invite
		discovered.Token = ""
		if _, err := FetchPeerUpdate(subCtx, discovered, http.MethodPost, true); err == nil || ctrl.install {
			t.Fatal("elevated requireInvite host must reject tokenless /update")
		}
		if _, err := FetchPeerUpdate(subCtx, invite, http.MethodPost, true); err != nil {
			t.Fatalf("elevated requireInvite host rejected valid owner token: %v", err)
		}
	})

	t.Run("direct LAN unattended service allows signed update without pairing token", func(t *testing.T) {
		h := &host{
			options: Options{
				approvals:     true,
				requireInvite: true,
				serviceMode:   true,
				isDirectLAN:   func(netip.Addr, netip.Addr) bool { return true },
			},
			invite: pairing.Invite{
				Address: netip.MustParseAddrPort("192.168.10.48:48731"),
				Token:   "secret-owner-token",
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://192.168.10.48:48731/update", nil)
		req.RemoteAddr = "192.168.10.39:55555"
		rec := httptest.NewRecorder()
		if _, ok := h.updateRequest(rec, req); !ok {
			t.Fatalf("direct LAN service host rejected tokenless signed update: status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestOwnerInvitesPersistenceAndSyncPeerCount(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "owner-invites.json")
	var fpA [32]byte
	for i := range fpA {
		fpA[i] = 0xaa
	}
	fpAHex := hex.EncodeToString(fpA[:])
	fpBHex := strings.Repeat("bb", 32)
	tokenA := strings.Repeat("A", 43)
	invA := pairing.Invite{
		Address:     netip.MustParseAddrPort("192.168.10.20:48731"),
		Token:       tokenA,
		Fingerprint: fpA,
	}

	d1 := &Desktop{ownerInvitesPath: storePath}
	count, err := d1.RememberOwnerInvite(invA.String())
	if err != nil || count != 1 {
		t.Fatalf("RememberOwnerInvite = (%d, %v), want (1, nil)", count, err)
	}

	loaded := loadOwnerInvites(storePath)
	if len(loaded) != 1 {
		t.Fatalf("loadOwnerInvites len = %d, want 1", len(loaded))
	}

	d2 := &Desktop{ownerInvitesPath: storePath, ownerInvites: loaded}
	discovered := []discovery.Device{
		{ID: fpAHex, Fingerprint: fpAHex, Name: "Office-PC", Address: "192.168.10.20:48731"},
		{ID: fpBHex, Fingerprint: fpBHex, Name: "MacBook-Air", Address: "192.168.10.25:48731"},
	}
	if got := d2.countSyncUpdatePeers(discovered); got != 2 {
		t.Fatalf("countSyncUpdatePeers = %d, want 2 (deduplicated owner + nearby)", got)
	}
	peers := d2.managementPeersLocked(discovered)
	if len(peers) != 1 || peers[0].Name != "Office-PC" || peers[0].invite.Token != tokenA {
		t.Fatalf("managementPeersLocked did not preserve owner token + discovered name: %+v", peers)
	}
}

func TestSelectedUpdateIdentityAndReceipt(t *testing.T) {
	h := &host{options: Options{serviceMode: true}}
	st := h.updateSnapshot(UpdateStatus{CurrentVersion: "2", DesktopVersion: "1"})
	if !st.ServiceInstalled || !st.ServiceMode || st.ServiceVersion != "2" || st.DesktopVersion != "1" || st.HostState != "waiting" {
		t.Fatalf("desktop and service must be distinct: %+v", st)
	}
	h.active = &session{}
	if next := h.updateSnapshot(st); next.HostState != "connecting" || next.InstanceID != st.InstanceID {
		t.Fatalf("negotiation is not an active session: %+v", next)
	}
	missing := strings.Repeat("f1", 32)
	d := &Desktop{}
	for _, peers := range [][]PeerUpdateResult{
		d.QuerySelectedPeerUpdates(context.Background(), []string{missing}),
		d.TriggerPeerUpdates(context.Background(), []string{missing}, true),
	} {
		if len(peers) != 1 || peers[0].ID != missing || peers[0].Status != nil || peers[0].ErrorCode != "offline" {
			t.Fatalf("lost selected peer: %+v", peers)
		}
	}
}

func TestDiscoveryRetryClassification(t *testing.T) {
	server, invite, _ := newApprovalTestServer(t)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	server.StartTLS()
	if _, err := requestConnection(context.Background(), invite, "controller"); !RetryableDiscoveryError(err) {
		t.Fatalf("409 must permit a bounded retry: %v", err)
	}
	if !RetryableDiscoveryError(temporaryDiscoveryError("busy")) ||
		!RetryableDiscoveryError(&requestStatusError{status: http.StatusServiceUnavailable}) {
		t.Fatal("temporary discovery errors must allow limited retries")
	}
	for _, status := range []int{http.StatusForbidden, http.StatusUnauthorized, http.StatusRequestTimeout} {
		if RetryableDiscoveryError(&requestStatusError{status: status}) {
			t.Fatalf("status %d must stop automatic requests", status)
		}
	}
}
