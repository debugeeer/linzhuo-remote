package kvm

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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lanremote/internal/pairing"
)

// ErrHeartbeatTimeout indicates the peer failed to answer heartbeats within HeartbeatTimeout.
var ErrHeartbeatTimeout = errors.New("kvm peer heartbeat timed out")

// StreamOptions configures a Borderless KVM StreamClient session.
type StreamOptions struct {
	Caller               string
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	HelloTimeout         time.Duration
	HeartbeatInterval    time.Duration
	HeartbeatTimeout     time.Duration
	OnReturn             func(Message)
	OnClipboard          func(text string)
	OnClipboardImage     func(Message)
	OnDisconnect         func(error)
}

// StreamClient manages a single upgraded TLS 1.3 NDJSON stream to a KVM receiver.
type StreamClient struct {
	conn                   net.Conn
	br                     *bufio.Reader
	bw                     *bufio.Writer
	opts                   StreamOptions
	remoteScreen           ScreenBounds
	remoteOS               string
	supportsClipboardImage bool

	ctx    context.Context
	cancel context.CancelFunc

	writeMu          sync.Mutex
	lastPongUnixNano atomic.Int64
	pingSeq          atomic.Uint64

	closeOnce      sync.Once
	disconnectOnce sync.Once
	done           chan struct{}
}

// DialStream establishes a pinned TLS 1.3 HTTP/1.1 Upgrade connection to POST /kvm/stream
// using a pinned pairing invite (with optional owner Bearer token and client identity cert).
// Never logs invite tokens.
func DialStream(ctx context.Context, inv pairing.Invite, opts StreamOptions) (*StreamClient, error) {
	authority := strings.TrimSpace(inv.Authority())
	if authority == "" {
		return nil, errors.New("invalid peer endpoint address")
	}

	dialCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	dialAddr := authority
	if inv.Address.IsValid() {
		dialAddr = inv.Address.String()
	}
	rawConn, err := inv.DialContext(dialCtx, "tcp", dialAddr)
	if err != nil {
		return nil, fmt.Errorf("connect peer tcp: %w", err)
	}
	if tcpConn, ok := rawConn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	tlsCfg := inv.TLSConfig()
	tlsCfg.MinVersion = tls.VersionTLS13
	// Force HTTP/1.1 ALPN so net/http on the host can hijack the connection.
	tlsCfg.NextProtos = []string{"http/1.1"}
	if opts.GetClientCertificate != nil {
		tlsCfg.GetClientCertificate = opts.GetClientCertificate
	}

	tlsConn := tls.Client(rawConn, tlsCfg)
	if err := tlsConn.HandshakeContext(dialCtx); err != nil {
		_ = rawConn.Close()
		if errors.Is(err, pairing.ErrFingerprint) {
			return nil, errors.New("peer certificate fingerprint mismatch; re-pair device")
		}
		return nil, fmt.Errorf("tls handshake failed: %w", err)
	}

	br := bufio.NewReaderSize(tlsConn, 16<<10)
	bw := bufio.NewWriterSize(tlsConn, 16<<10)

	_ = tlsConn.SetDeadline(time.Now().Add(4 * time.Second))
	var reqBuilder strings.Builder
	fmt.Fprintf(&reqBuilder, "POST %s HTTP/1.1\r\nHost: %s\r\n", StreamPath, authority)
	if token := strings.TrimSpace(inv.Token); token != "" {
		fmt.Fprintf(&reqBuilder, "Authorization: Bearer %s\r\n", token)
	}
	fmt.Fprintf(
		&reqBuilder,
		"Connection: Upgrade\r\nUpgrade: %s\r\nContent-Type: %s\r\nX-Linzhuo-KVM-Version: %d\r\n\r\n",
		UpgradeHeaderValue, ContentTypeNDJSON, ProtocolVersion,
	)
	if _, err := bw.WriteString(reqBuilder.String()); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("write kvm upgrade request: %w", err)
	}
	if err := bw.Flush(); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("flush kvm upgrade request: %w", err)
	}

	dummyReq, _ := http.NewRequest(http.MethodPost, "https://"+authority+StreamPath, nil)
	resp, err := http.ReadResponse(br, dummyReq)
	if err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("read kvm upgrade response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		_ = tlsConn.Close()
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rawBody, &errPayload) == nil && strings.TrimSpace(errPayload.Error) != "" {
			return nil, errors.New(strings.TrimSpace(errPayload.Error))
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return nil, errors.New("此操作需要机主配对链接，或在目标设备上先通过「允许并记住」授权")
		case http.StatusForbidden:
			return nil, errors.New("peer rejected kvm stream")
		case http.StatusNotFound:
			return nil, errors.New("peer version does not support borderless kvm")
		case http.StatusServiceUnavailable:
			return nil, errors.New("peer desktop input is unavailable")
		default:
			return nil, fmt.Errorf("peer rejected kvm upgrade (HTTP %d)", resp.StatusCode)
		}
	}
	_ = tlsConn.SetDeadline(time.Time{})

	return AttachStream(ctx, tlsConn, br, bw, opts)
}

// AttachStream performs the hello/ready handshake on an already-upgraded stream
// and starts the read and heartbeat loops.
func AttachStream(ctx context.Context, conn net.Conn, br *bufio.Reader, bw *bufio.Writer, opts StreamOptions) (*StreamClient, error) {
	if conn == nil {
		return nil, errors.New("nil stream connection")
	}
	if br == nil {
		br = bufio.NewReaderSize(conn, 16<<10)
	}
	if bw == nil {
		bw = bufio.NewWriterSize(conn, 16<<10)
	}
	if opts.HelloTimeout <= 0 {
		opts.HelloTimeout = 3 * time.Second
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = HeartbeatInterval
	}
	if opts.HeartbeatTimeout <= 0 {
		opts.HeartbeatTimeout = HeartbeatTimeout
	}

	sctx, cancel := context.WithCancel(ctx)
	c := &StreamClient{
		conn:   conn,
		br:     br,
		bw:     bw,
		opts:   opts,
		ctx:    sctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	_ = conn.SetDeadline(time.Now().Add(opts.HelloTimeout))
	if err := c.Send(Message{
		Type:                    TypeHello,
		Caller:                  opts.Caller,
		Version:                 ProtocolVersion,
		ClipboardImageSupported: true,
	}); err != nil {
		_ = conn.Close()
		cancel()
		return nil, fmt.Errorf("send kvm hello: %w", err)
	}

	readyMsg, err := DecodeMessage(br)
	if err != nil {
		_ = conn.Close()
		cancel()
		return nil, fmt.Errorf("read kvm ready: %w", err)
	}
	if readyMsg.Type != TypeReady {
		_ = conn.Close()
		cancel()
		return nil, fmt.Errorf("expected kvm ready frame, got %q", readyMsg.Type)
	}
	_ = conn.SetDeadline(time.Time{})

	c.remoteScreen = ScreenBounds{
		Left:   readyMsg.Left,
		Top:    readyMsg.Top,
		Width:  readyMsg.Width,
		Height: readyMsg.Height,
	}
	c.remoteOS = readyMsg.OS
	c.supportsClipboardImage = readyMsg.ClipboardImageSupported
	c.lastPongUnixNano.Store(time.Now().UnixNano())

	go c.run()
	return c, nil
}

// RemoteScreen returns the screen bounds advertised by the peer in ready.
func (c *StreamClient) RemoteScreen() ScreenBounds { return c.remoteScreen }

// RemoteOS returns the operating system reported by the peer in ready.
func (c *StreamClient) RemoteOS() string { return c.remoteOS }

// SupportsClipboardImage reports whether the remote peer advertised support for
// PNG image clipboard frames during hello/ready negotiation.
func (c *StreamClient) SupportsClipboardImage() bool { return c.supportsClipboardImage }

// Done is closed when the stream terminates.
func (c *StreamClient) Done() <-chan struct{} { return c.done }

// Send writes and flushes one NDJSON frame safely across goroutines.
func (c *StreamClient) Send(msg Message) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.ctx.Err() != nil {
		return net.ErrClosed
	}
	writeTimeout := 2 * time.Second
	if msg.hasImagePayload() {
		writeTimeout = 10 * time.Second
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := EncodeMessage(c.bw, msg); err != nil {
		return err
	}
	return c.bw.Flush()
}

// Close closes the underlying connection and stops background loops.
func (c *StreamClient) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.cancel()
		err = c.conn.Close()
	})
	return err
}

func (c *StreamClient) notifyDisconnect(err error) {
	c.disconnectOnce.Do(func() {
		if c.opts.OnDisconnect != nil {
			c.opts.OnDisconnect(err)
		}
	})
}

func (c *StreamClient) run() {
	defer close(c.done)

	stopCancel := context.AfterFunc(c.ctx, func() {
		_ = c.conn.Close()
	})
	defer stopCancel()

	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		c.heartbeatLoop()
	}()

	var readErr error
	for {
		msg, err := DecodeMessage(c.br)
		if err != nil {
			readErr = err
			break
		}
		c.lastPongUnixNano.Store(time.Now().UnixNano())
		switch msg.Type {
		case TypePong:
			// Timestamp already updated above.
		case TypeReturn:
			if c.opts.OnReturn != nil {
				c.opts.OnReturn(msg)
			}
		case TypeClipboard:
			if c.opts.OnClipboard != nil && msg.Text != "" {
				c.opts.OnClipboard(msg.Text)
			}
		case TypeClipboardImage:
			if c.opts.OnClipboardImage != nil && msg.ClipboardImage != "" {
				c.opts.OnClipboardImage(msg)
			}
		}
	}

	_ = c.Close()
	<-hbDone
	c.notifyDisconnect(readErr)
}

func (c *StreamClient) heartbeatLoop() {
	ticker := time.NewTicker(c.opts.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case now := <-ticker.C:
			last := time.Unix(0, c.lastPongUnixNano.Load())
			if now.Sub(last) > c.opts.HeartbeatTimeout {
				c.notifyDisconnect(ErrHeartbeatTimeout)
				_ = c.Close()
				return
			}
			seq := c.pingSeq.Add(1)
			if err := c.Send(Message{Type: TypePing, Seq: seq}); err != nil {
				c.notifyDisconnect(err)
				_ = c.Close()
				return
			}
		}
	}
}
