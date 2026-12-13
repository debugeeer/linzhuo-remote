package host

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

func testOwnerInvite(id int) pairing.Invite {
	return pairing.Invite{
		Address:     netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(48000+id)),
		Fingerprint: [32]byte{byte(id + 1)},
		Token:       strings.Repeat("A", 43),
	}
}

func TestOwnerInvitesUpgradeAndReconnect(t *testing.T) {
	// Start from the legacy, address-sorted preference file at capacity.
	path := filepath.Join(t.TempDir(), "owner-invites.json")
	var legacy []string
	for i := range maxStoredOwnerInvites {
		legacy = append(legacy, testOwnerInvite(i).String())
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	viewer := &Desktop{ownerInvitesPath: path, ownerInvites: loadOwnerInvites(path)}
	server, service, _ := newApprovalTestServer(t)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/request" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected request or credential sent before authorization")
		}
		signaling.Error(w, http.StatusForbidden, "当前无法在本机确认，请使用机主配对链接。如设备曾重新配对，请复制最新链接。")
	})
	server.StartTLS()

	// This new address sorts after every existing link. Then replace its
	// address and token without evicting any other pairing.
	latest, err := service.WithEndpoint("old-office.local:48731")
	if err != nil {
		t.Fatal(err)
	}
	older := service
	older.Address = netip.MustParseAddrPort("127.0.0.2:48730")
	older.Token = testOwnerInvite(0).Token
	for _, link := range []pairing.Invite{testOwnerInvite(maxStoredOwnerInvites - 1), older, latest} {
		if n, err := viewer.RememberOwnerInvite(link.String()); err != nil || n != maxStoredOwnerInvites {
			t.Fatalf("saving manual link: count=%d err=%v", n, err)
		}
	}
	restarted := &Desktop{ownerInvites: loadOwnerInvites(path)}
	if !maps.Equal(restarted.ownerInvites, viewer.ownerInvites) || restarted.ownerInvites[service.Fingerprint] != latest {
		t.Fatal("restart lost the latest manual pairing")
	}
	if _, ok := restarted.ownerInvites[testOwnerInvite(maxStoredOwnerInvites-1).Fingerprint]; !ok {
		t.Fatal("evicted a recently refreshed pairing")
	}
	if _, ok := restarted.ownerInvites[testOwnerInvite(maxStoredOwnerInvites-2).Fingerprint]; ok {
		t.Fatal("oldest pairing was not evicted")
	}

	// A v1.0.9 service replies 403 over pinned TLS at a different address.
	// The discovered IP and port must supersede the old hostname.
	peer := service
	peer.Token = ""
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := restarted.requestNearby(ctx, peer, "Office")
	if err != nil || got != service.String() {
		t.Fatalf("could not reuse saved authorization at the discovered address: %v", err)
	}
	unpaired := &Desktop{}
	got, err = unpaired.requestNearby(ctx, peer, "Office")
	if got != "" || err == nil || !strings.Contains(err.Error(), "复制本机链接") || !strings.Contains(err.Error(), "配对链接连接") {
		t.Fatalf("missing guidance for legacy service without matching authorization: %v", err)
	}
}

func TestOwnerInvitesConcurrentSaves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences", "owner-invites.json")
	viewer := &Desktop{ownerInvitesPath: path}
	var wg sync.WaitGroup
	for i := range maxStoredOwnerInvites {
		wg.Go(func() {
			if _, err := viewer.RememberOwnerInvite(testOwnerInvite(i).String()); err != nil {
				t.Errorf("save %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	loaded := loadOwnerInvites(path)
	if len(loaded) != maxStoredOwnerInvites || !maps.Equal(loaded, viewer.ownerInvites) {
		t.Fatalf("concurrent writes left %d persisted links", len(loaded))
	}
}

func TestManagementPeerFollowsMatchingFingerprint(t *testing.T) {
	saved := testOwnerInvite(0)
	id := hex.EncodeToString(saved.Fingerprint[:])
	viewer := &Desktop{ownerInvites: map[[32]byte]pairing.Invite{saved.Fingerprint: saved}}
	current, err := saved.WithEndpoint("127.0.0.2:48731")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fingerprint, address string
		want                 pairing.Invite
	}{
		{id, current.Authority(), current},
		{"other", current.Authority(), saved},
		{id, "", saved},
	} {
		peers := viewer.managementPeersLocked([]discovery.Device{{ID: id, Fingerprint: tc.fingerprint, Address: tc.address}})
		if len(peers) != 1 || peers[0].invite != tc.want || peers[0].Address != tc.want.Authority() {
			t.Fatal("management destination did not respect the saved pairing")
		}
	}
	if viewer.ownerInvites[saved.Fingerprint] != saved {
		t.Fatal("discovery must not overwrite the saved link")
	}
}

func TestOwnerInvitesReportStorageFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "owner-invites.json")
	if err := os.WriteFile(path, []byte("["), 0o600); err != nil {
		t.Fatal(err)
	}
	viewer := &Desktop{ownerInvitesPath: path}
	if _, err := viewer.RememberOwnerInvite(testOwnerInvite(0).String()); err == nil {
		t.Fatal("reported success despite unreadable prior pairings")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "[" || len(viewer.ownerInvites) != 0 {
		t.Fatal("failed save replaced previous state")
	}
	if err := saveOwnerInvites(dir, []string{testOwnerInvite(0).String()}); err == nil {
		t.Fatal("failed atomic replacement went unnoticed")
	}
}
