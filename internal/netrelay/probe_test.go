package netrelay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestRelayProbeRejectsNonProxy(t *testing.T) {
	ep := netip.MustParseAddrPort("192.168.1.6:7890")
	for _, tc := range []struct {
		status string
		want   error
	}{
		{"407 Proxy Authentication Required", errProxyAuthentication},
		{"403 Forbidden", errProxyProtocol},
		{"200 OK", errProxyProtocol}, // a web server is not a working CONNECT tunnel
	} {
		t.Run(tc.status, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			a.SetDeadline(time.Now().Add(time.Second))
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer b.Close()
				req, err := http.ReadRequest(bufio.NewReader(b))
				if err != nil || req.Method != "CONNECT" || req.Host != "www.example.com:443" || req.Header.Get("Proxy-Authorization") != "" {
					t.Error("unexpected proxy request")
					return
				}
				io.WriteString(b, "HTTP/1.1 "+tc.status+"\r\nContent-Length: 0\r\n\r\n")
			}()
			err := testHTTPS(t.Context(), ep, func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr != ep.String() || network != "tcp4" {
					t.Error("dialed an unselected endpoint")
				}
				return a, nil
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			<-done
		})
	}
}

// Explicit opt-in to verify an existing HTTP proxy on this computer's LAN
// address without touching system settings or needing a second machine.
func TestRelayLocalHTTPProxy(t *testing.T) {
	raw := os.Getenv("LINZHUO_CHECK_LOCAL_HTTP_PROXY")
	if raw == "" {
		t.Skip("no local HTTP proxy specified")
	}
	ep, err := netip.ParseAddrPort(raw)
	if err != nil || !validLANProxy(ep) {
		t.Fatal("expected a private IPv4 proxy")
	}
	for _, n := range Networks() {
		if n.Address == ep.Addr().String() {
			if err := checkProxy(t.Context(), ep, n.Address, true); err != nil {
				t.Fatal(err)
			}
			t.Log("CONNECT and verified HTTPS via the selected LAN address succeeded")
			return
		}
	}
	t.Fatal("test only accepts an address assigned to this machine")
}
