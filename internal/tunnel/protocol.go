package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanremote/internal/pairing"
)

const (
	// ConnectPath is the host HTTPS endpoint upgraded to a raw TCP tunnel stream.
	ConnectPath = "/tunnel/connect"

	// UpgradeHeaderValue identifies the encrypted TCP port forwarding upgrade protocol.
	UpgradeHeaderValue = "linzhuo-tunnel"

	// PortHeader carries the target loopback port on the remote host (1..65535).
	PortHeader = "X-Linzhuo-Tunnel-Port"

	// BlockedLocalMCPPort is Linzhuo's local Streamable HTTP MCP bridge port.
	BlockedLocalMCPPort uint16 = 48738

	// BlockedDesktopUIPort is Linzhuo's preferred local desktop UI loopback port.
	BlockedDesktopUIPort uint16 = 48733
)

// DialError reports a structured HTTP rejection from POST /tunnel/connect.
type DialError struct {
	Status  int
	Message string
}

func (e *DialError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("tunnel rejected (HTTP %d)", e.Status)
}

// IsBlockedTargetPort reports whether port must never be dialed by a host tunnel
// endpoint to protect Linzhuo's own local privileged loopback listeners.
func IsBlockedTargetPort(port uint16, extraBlocked []uint16) bool {
	if port == 0 || port == BlockedLocalMCPPort || port == BlockedDesktopUIPort {
		return true
	}
	for _, blocked := range extraBlocked {
		if port == blocked {
			return true
		}
	}
	return false
}

// ParseTargetPort strictly parses a decimal TCP port header in the range 1..65535.
func ParseTargetPort(raw string) (uint16, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 5 {
		return 0, errors.New("目标端口无效")
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("目标端口必须是 1 到 65535 之间的整数")
		}
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("目标端口必须是 1 到 65535 之间的整数")
	}
	return uint16(n), nil
}

// bufferedConn ensures any bytes prefetched into bufio.Reader during the HTTP
// 101 handshake are read before reading directly from the underlying net.Conn.
type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

func (c *bufferedConn) CloseWrite() error {
	return CloseWriteConn(c.Conn)
}

// CloseWriteConn performs a TCP/TLS half-close when supported by conn.
func CloseWriteConn(conn net.Conn) error {
	if conn == nil {
		return nil
	}
	type writeCloser interface {
		CloseWrite() error
	}
	type netConnUnwrapper interface {
		NetConn() net.Conn
	}
	cur := conn
	for range 4 {
		if wc, ok := cur.(writeCloser); ok {
			return wc.CloseWrite()
		}
		u, ok := cur.(netConnUnwrapper)
		if !ok {
			return nil
		}
		cur = u.NetConn()
	}
	return nil
}

// EnableTCPNoDelay disables Nagle's algorithm on the underlying TCP socket.
func EnableTCPNoDelay(conn net.Conn) {
	type netConnUnwrapper interface {
		NetConn() net.Conn
	}
	cur := conn
	for range 4 {
		if tc, ok := cur.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			return
		}
		u, ok := cur.(netConnUnwrapper)
		if !ok {
			return
		}
		cur = u.NetConn()
	}
}

// DialOptions configures optional mutual-TLS identity for DialTunnelWithOptions.
type DialOptions struct {
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

// DialTunnel establishes a pinned TLS 1.3 HTTP/1.1 Upgrade connection to
// POST /tunnel/connect for remotePort on the peer's loopback interface.
func DialTunnel(ctx context.Context, inv pairing.Invite, remotePort uint16) (net.Conn, error) {
	return DialTunnelWithOptions(ctx, inv, remotePort, DialOptions{})
}

// DialTunnelWithOptions establishes a pinned TLS 1.3 HTTP/1.1 Upgrade connection
// to POST /tunnel/connect with optional mutual-TLS client identity and optional
// owner Bearer token.
func DialTunnelWithOptions(ctx context.Context, inv pairing.Invite, remotePort uint16, opts DialOptions) (net.Conn, error) {
	if remotePort == 0 {
		return nil, &DialError{Status: http.StatusBadRequest, Message: "目标端口无效"}
	}
	authority := strings.TrimSpace(inv.Authority())
	if authority == "" {
		return nil, &DialError{Status: http.StatusBadRequest, Message: "被控端地址无效"}
	}

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	dialAddr := authority
	if inv.Address.IsValid() {
		dialAddr = inv.Address.String()
	}
	rawConn, err := inv.DialContext(dialCtx, "tcp", dialAddr)
	if err != nil {
		return nil, fmt.Errorf("无法连接被控端 %s：%w", authority, err)
	}
	EnableTCPNoDelay(rawConn)

	tlsCfg := inv.TLSConfig()
	tlsCfg.MinVersion = tls.VersionTLS13
	tlsCfg.NextProtos = []string{"http/1.1"}
	if opts.GetClientCertificate != nil {
		tlsCfg.GetClientCertificate = opts.GetClientCertificate
	}

	tlsConn := tls.Client(rawConn, tlsCfg)
	if err := tlsConn.HandshakeContext(dialCtx); err != nil {
		_ = rawConn.Close()
		if errors.Is(err, pairing.ErrFingerprint) {
			return nil, &DialError{Status: http.StatusBadGateway, Message: "设备证书指纹不匹配，请重新配对"}
		}
		return nil, fmt.Errorf("TLS 握手失败：%w", err)
	}

	br := bufio.NewReaderSize(tlsConn, 32<<10)
	bw := bufio.NewWriterSize(tlsConn, 16<<10)

	_ = tlsConn.SetDeadline(time.Now().Add(6 * time.Second))
	var reqBuilder strings.Builder
	fmt.Fprintf(&reqBuilder, "POST %s HTTP/1.1\r\nHost: %s\r\n", ConnectPath, authority)
	if token := strings.TrimSpace(inv.Token); token != "" {
		fmt.Fprintf(&reqBuilder, "Authorization: Bearer %s\r\n", token)
	}
	fmt.Fprintf(
		&reqBuilder,
		"Connection: Upgrade\r\nUpgrade: %s\r\n%s: %d\r\n\r\n",
		UpgradeHeaderValue, PortHeader, remotePort,
	)
	if _, err := bw.WriteString(reqBuilder.String()); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("发送端口转发握手请求失败：%w", err)
	}
	if err := bw.Flush(); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("刷新端口转发握手请求失败：%w", err)
	}

	dummyReq, _ := http.NewRequest(http.MethodPost, "https://"+authority+ConnectPath, nil)
	resp, err := http.ReadResponse(br, dummyReq)
	if err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("读取端口转发握手响应失败：%w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		_ = tlsConn.Close()
		var errPayload struct {
			Error string `json:"error"`
		}
		msg := ""
		if json.Unmarshal(rawBody, &errPayload) == nil {
			msg = strings.TrimSpace(errPayload.Error)
		}
		if msg == "" {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				msg = "此操作需要机主配对链接，或在目标设备上先通过「允许并记住」授权"
			case http.StatusForbidden:
				msg = "被控端已禁止端口转发或该目标端口受限"
			case http.StatusBadGateway:
				msg = fmt.Sprintf("被控端 127.0.0.1:%d 未启动或拒绝连接", remotePort)
			case http.StatusNotFound:
				msg = "对方邻桌版本暂不支持加密端口转发，请先更新对方客户端"
			default:
				msg = fmt.Sprintf("被控端拒绝了端口转发连接 (HTTP %d)", resp.StatusCode)
			}
		}
		return nil, &DialError{Status: resp.StatusCode, Message: msg}
	}

	_ = tlsConn.SetDeadline(time.Time{})
	return &bufferedConn{Conn: tlsConn, br: br}, nil
}

type countingWriter struct {
	w       io.Writer
	onWrite func(int64)
}

func (cw countingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	if n > 0 && cw.onWrite != nil {
		cw.onWrite(int64(n))
	}
	return n, err
}

// ProxyBidirectional copies bytes between localReader/localConn and remoteConn
// until both sides complete half-close or ctx is canceled.
func ProxyBidirectional(ctx context.Context, localReader io.Reader, localConn, remoteConn net.Conn, onOut, onIn func(int64)) {
	stopCancel := context.AfterFunc(ctx, func() {
		_ = localConn.Close()
		_ = remoteConn.Close()
	})
	defer stopCancel()

	var wg sync.WaitGroup
	wg.Add(2)

	// local -> remote
	go func() {
		defer wg.Done()
		var dst io.Writer = remoteConn
		if onOut != nil {
			dst = countingWriter{w: remoteConn, onWrite: onOut}
		}
		_, _ = io.Copy(dst, localReader)
		_ = CloseWriteConn(remoteConn)
	}()

	// remote -> local
	go func() {
		defer wg.Done()
		var dst io.Writer = localConn
		if onIn != nil {
			dst = countingWriter{w: localConn, onWrite: onIn}
		}
		_, _ = io.Copy(dst, remoteConn)
		_ = CloseWriteConn(localConn)
	}()

	wg.Wait()
	_ = localConn.Close()
	_ = remoteConn.Close()
}
