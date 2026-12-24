package host

import (
	"bytes"
	"context"
	"encoding/json"
	"lanremote/internal/pairing"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestUnattendedServiceUsesAdmittedSocket(t *testing.T) {
	primary := netip.MustParseAddrPort("100.83.4.1:48731")
	lan := netip.MustParseAddrPort("192.168.60.10:48731")
	owner, _, err := pairing.New(primary)
	if err != nil {
		t.Fatal(err)
	}
	usb := netip.MustParsePrefix("192.168.60.0/24")
	for _, tc := range []struct {
		name           string
		listen         netip.AddrPort
		remote, header string
		denyScope      bool
		want           int
	}{
		{"secondary LAN", lan, "192.168.60.20:54321", "", false, 200},
		{"mapped address", lan, "[::ffff:192.168.60.20]:54321", "", false, 200},
		{"routed", lan, "192.168.61.20:54321", "", false, 403},
		{"VPN", primary, "100.83.4.2:54321", "", false, 403},
		{"scope denied", lan, "192.168.60.20:54321", "", true, 403},
		{"local relay", lan, "192.168.60.10:54321", "", false, 403},
		{"forwarded request", lan, "192.168.60.20:54321", "Forwarded", false, 403},
		{"proxy header", lan, "192.168.60.20:54321", "X-Forwarded-For", false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			h := &host{ctx: t.Context(), invite: owner, logger: log.New(&logs, "", 0), options: Options{
				serviceMode: true, requireInvite: true, approvals: true,
				isDirectLAN: func(local, peer netip.Addr) bool { return local == lan.Addr() && usb.Contains(peer) },
				interactive: &desktopBroker{check: func() error { t.Fatal("unexpected consent dialog"); return nil }},
			}}
			n := &networkListeners{bindings: make(map[netip.AddrPort]*networkBinding)}
			if tc.denyScope {
				n.options.NetworkScope = pairing.ScopeCustom
				n.options.AllowedCIDRs = []netip.Prefix{netip.MustParsePrefix("192.168.60.128/25")}
			}
			b := &networkBinding{local: tc.listen, allows: n.admission(tc.listen.Addr(), func() netip.Prefix { return usb })}
			b.ready.Store(true)
			n.bindings[tc.listen] = b
			req := httptest.NewRequest(http.MethodPost, "/request", strings.NewReader("{\"name\":\"Host\"}"))
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, net.TCPAddrFromAddrPort(tc.listen)))
			req.RemoteAddr = tc.remote
			req.Header.Set("Content-Type", "application/json")
			if tc.header != "" {
				req.Header.Set(tc.header, "192.168.60.20")
			}
			resp := httptest.NewRecorder()
			n.requirePeer(http.HandlerFunc(h.requestApproval)).ServeHTTP(resp, req)
			if resp.Code != tc.want || h.pending != nil || h.interactive != nil || resp.Header().Get(interactiveHeader) != "" {
				t.Fatalf("invalid approval flow: %d", resp.Code)
			}
			if tc.want != 200 {
				if h.grant != nil {
					t.Fatal("unexpected authorization")
				}
				return
			}
			var reply struct{ Invite string }
			if json.Unmarshal(resp.Body.Bytes(), &reply) != nil {
				t.Fatal("invalid response")
			}
			got, e := pairing.Parse(reply.Invite)
			if e != nil || got.Address != lan || got.Fingerprint != owner.Fingerprint || got.Token == owner.Token || !h.validGrant(netip.MustParseAddr("192.168.60.20"), got.Token) {
				t.Fatal("wrong grant")
			}
			if !strings.Contains(logs.String(), "service=true mode=direct-lan") || strings.Contains(logs.String(), got.Token) {
				t.Fatal("missing or unsafe diagnostic")
			}
		})
	}
}
