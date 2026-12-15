package viewer

import (
	"context"
	"net"
	"net/http"
	"time"

	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

func (d *desktopEndpoints) clipboardQuality(w http.ResponseWriter, r *http.Request) {
	var sample transfer.ClipboardQualitySample
	if signaling.ReadJSON(w, r, &sample) != nil || sample.Received < 0 || sample.Lost < 0 {
		signaling.Error(w, http.StatusBadRequest, "画面状态无效")
		return
	}
	d.clipboardPace.Observe(time.Now(), sample)
	w.WriteHeader(http.StatusNoContent)
}

type pacedClipboardTransport struct {
	base http.RoundTripper
	pace *transfer.ClipboardPacer
}

func (t pacedClipboardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && req.Body != nil && req.Body != http.NoBody {
		req = req.Clone(req.Context())
		req.Body = t.pace.Body(req.Context(), req.Body)
	}
	resp, err := t.base.RoundTrip(req)
	if err == nil && req.Method == http.MethodGet && resp.StatusCode == http.StatusOK {
		resp.Body = t.pace.Body(req.Context(), resp.Body)
	}
	return resp, err
}

func (d *desktopEndpoints) clipboardClient(invite pairing.Invite, fullSpeed bool) (*http.Client, func()) {
	client := peerClient(invite, 0)
	if fullSpeed {
		return client, func() {}
	}
	// Bound TCP read-ahead too. Merely sleeping after a large receive buffer
	// has filled would still allow bursts at the start of each download.
	transport := client.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetReadBuffer(32 << 10)
		}
		return conn, err
	}
	client.Transport = pacedClipboardTransport{transport, &d.clipboardPace}
	return client, d.clipboardPace.Begin()
}
