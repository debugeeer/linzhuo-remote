package host

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"lanremote/internal/input"
	"lanremote/internal/kvm"
	"lanremote/internal/pairing"
)

type fakeKVMHostInput struct {
	mu       sync.Mutex
	events   []input.Event
	releases int
}

func (f *fakeKVMHostInput) Apply(ev input.Event) error {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
	return nil
}

func (f *fakeKVMHostInput) ReleaseAll() {
	f.mu.Lock()
	f.releases++
	f.mu.Unlock()
}

func TestHandleKVMAuthUpgradeAndTLSStream(t *testing.T) {
	invite, cert, err := pairing.New(netip.MustParseAddrPort("127.0.0.1:48731"))
	if err != nil {
		t.Fatalf("pairing.New: %v", err)
	}

	fakeIn := &fakeKVMHostInput{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h := &host{
		ctx:    ctx,
		invite: invite,
		input:  fakeIn,
	}

	// 1. Restricted host rejects with 403.
	restricted := &host{ctx: ctx, invite: invite, input: fakeIn, options: Options{restrictedHost: true}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, kvm.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	restricted.handleKVM(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted host status = %d, want 403", rec.Code)
	}

	// 2. Missing input device rejects with 503.
	noInput := &host{ctx: ctx, invite: invite}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, kvm.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	noInput.handleKVM(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil input status = %d, want 503", rec.Code)
	}

	// 3. Invalid Bearer token rejects with 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, kvm.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer wrong-token")
	h.handleKVM(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", rec.Code)
	}

	// 4. Missing Upgrade header rejects with 426.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, kvm.StreamPath, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	h.handleKVM(rec, req)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("missing upgrade status = %d, want 426", rec.Code)
	}

	// 5. Full pinned TLS 1.3 HTTP/1.1 hijack stream round-trip via kvm.DialStream!
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+kvm.StreamPath, h.handleKVM)
	ts := httptest.NewUnstartedServer(mux)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	ts.StartTLS()
	defer ts.Close()

	liveInvite, err := invite.WithEndpoint(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("WithEndpoint: %v", err)
	}

	client, err := kvm.DialStream(ctx, liveInvite, kvm.StreamOptions{
		Caller:            "TestController",
		HeartbeatInterval: 100 * time.Millisecond,
		HeartbeatTimeout:  600 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("DialStream: %v", err)
	}

	if err := client.Send(kvm.Message{Type: kvm.TypeEnter, Edge: kvm.EdgeLeft, Ratio: 0.5}); err != nil {
		t.Fatalf("Send enter: %v", err)
	}
	if err := client.Send(kvm.Message{Type: kvm.TypeKey, Code: "KeyK", Down: true}); err != nil {
		t.Fatalf("Send key: %v", err)
	}
	if err := client.Send(kvm.Message{Type: kvm.TypeLeave, Reason: "done"}); err != nil {
		t.Fatalf("Send leave: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fakeIn.mu.Lock()
		rel := fakeIn.releases
		evCount := len(fakeIn.events)
		fakeIn.mu.Unlock()
		if rel >= 1 && evCount >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	fakeIn.mu.Lock()
	defer fakeIn.mu.Unlock()
	if fakeIn.releases < 1 {
		t.Fatalf("expected ReleaseAll on leave, got %d", fakeIn.releases)
	}
	hasKey := false
	for _, ev := range fakeIn.events {
		if ev.Type == "key" && ev.Code == "KeyK" && ev.Down {
			hasKey = true
		}
	}
	if !hasKey {
		t.Fatalf("expected KeyK down event, got %+v", fakeIn.events)
	}

	_ = client.Close()
}
