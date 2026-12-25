package netrelay

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

var (
	errProxyUnavailable    = errors.New("连不上这个端口，请确认主机已允许局域网连接，并核对 IP 和端口")
	errProxyProtocol       = errors.New("代理验证失败，请填写支持 HTTPS CONNECT 的 HTTP 或混合端口，并确认主机能联网")
	errProxyAuthentication = errors.New("这个代理需要账号认证，暂不支持自动切换")
)

// Check only the chosen proxy. Never inherit the machine's existing proxy,
// follow redirects, send credentials, or contact an arbitrary test URL.
func checkProxy(ctx context.Context, ep netip.AddrPort, local string, verify bool) error {
	ip, err := netip.ParseAddr(local)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || !validLANProxy(ep) {
		return errProxyUnavailable
	}
	d := net.Dialer{Timeout: 2 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 0))}
	if !verify {
		c, err := d.DialContext(ctx, "tcp4", ep.String())
		if err != nil {
			return errProxyUnavailable
		}
		c.Close()
		return nil
	}
	return testHTTPS(ctx, ep, d.DialContext)
}

func testHTTPS(ctx context.Context, ep netip.AddrPort, dial func(context.Context, string, string) (net.Conn, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	tr := &http.Transport{
		Proxy:                  http.ProxyURL(&url.URL{Scheme: "http", Host: ep.String()}),
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 32 << 10,
		DialContext: func(ctx context.Context, _ string, address string) (net.Conn, error) {
			if address != ep.String() {
				return nil, errProxyUnavailable
			}
			c, err := dial(ctx, "tcp4", address)
			if err != nil {
				return nil, errProxyUnavailable
			}
			return c, nil
		},
		OnProxyConnectResponse: func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
			if resp.StatusCode == http.StatusProxyAuthRequired {
				return errProxyAuthentication
			}
			return nil
		},
	}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://www.example.com/", nil)
	if err != nil {
		return errProxyProtocol
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		if errors.Is(err, errProxyAuthentication) {
			return errProxyAuthentication
		}
		if errors.Is(err, errProxyUnavailable) {
			return errProxyUnavailable
		}
		return errProxyProtocol
	}
	defer resp.Body.Close()
	// Any HTTP status over authenticated TLS confirms CONNECT. An error
	// page at the test site is not a failure of the local proxy.
	if resp.TLS == nil || len(resp.TLS.VerifiedChains) == 0 {
		return errProxyProtocol
	}
	return nil
}
