package terminal

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lanremote/internal/pairing"
)

// ErrHeartbeatTimeout indicates the remote terminal failed to answer heartbeats.
var ErrHeartbeatTimeout = errors.New("terminal heartbeat timed out")

// DialError reports a structured HTTP rejection from POST /terminal/stream.
type DialError struct {
	Status  int
	Message string
}

func (e *DialError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("terminal stream rejected (HTTP %d)", e.Status)
}

// ServeOptions customizes host-side ServeStream execution.
type ServeOptions struct {
	StartPTY    func(StartOptions) (PTY, error)
	ReadTimeout time.Duration
	Logger      *log.Logger
}

// ServeStream handles one authenticated hijacked NDJSON terminal stream on the host.
// It waits for the initial open frame, spawns the native PTY, relays stdin/stdout
// and resize frames, answers ping heartbeats, and guarantees PTY teardown on EOF.
func ServeStream(ctx context.Context, conn net.Conn, rw *bufio.ReadWriter, opts ServeOptions) error {
	if conn == nil {
		return errors.New("terminal receiver requires non-nil connection")
	}
	if rw == nil {
		rw = bufio.NewReadWriter(bufio.NewReaderSize(conn, 16<<10), bufio.NewWriterSize(conn, 16<<10))
	}
	startPTY := opts.StartPTY
	if startPTY == nil {
		startPTY = Start
	}
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = HostReadTimeout
	}

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopCancel := context.AfterFunc(streamCtx, func() {
		_ = conn.Close()
	})
	defer stopCancel()
	defer conn.Close()

	var writeMu sync.Mutex
	sendFrame := func(frame Frame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := EncodeFrame(rw.Writer, frame); err != nil {
			return err
		}
		return rw.Writer.Flush()
	}

	// Wait for the initial open frame carrying initial cols/rows.
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	openFrame, err := DecodeFrame(rw.Reader)
	if err != nil {
		return fmt.Errorf("read terminal open frame: %w", err)
	}
	if openFrame.Type != TypeOpen {
		_ = sendFrame(Frame{Type: TypeExit, Code: 1, Error: "expected open frame"})
		return fmt.Errorf("expected terminal open frame, got %q", openFrame.Type)
	}

	cols, rows := ClampSize(openFrame.Cols, openFrame.Rows)
	pty, err := startPTY(StartOptions{Cols: cols, Rows: rows})
	if err != nil {
		_ = sendFrame(Frame{Type: TypeExit, Code: 1, Error: err.Error()})
		return fmt.Errorf("start terminal pty: %w", err)
	}
	defer pty.Close()

	var exitSent atomic.Bool
	sendExitOnce := func(code int, errMsg string) {
		if exitSent.CompareAndSwap(false, true) {
			_ = sendFrame(Frame{
				Type:  TypeExit,
				Code:  code,
				Error: errMsg,
			})
		}
	}

	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		buf := make([]byte, 16<<10)
		for {
			n, readErr := pty.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if err := sendFrame(MakeDataFrame(TypeStdout, chunk)); err != nil {
					cancel()
					return
				}
			}
			if readErr != nil {
				break
			}
		}
		code, waitErr := pty.Wait()
		errMsg := ""
		if waitErr != nil && streamCtx.Err() == nil {
			errMsg = waitErr.Error()
		}
		sendExitOnce(code, errMsg)
		cancel()
	}()

	var loopErr error
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		frame, err := DecodeFrame(rw.Reader)
		if err != nil {
			if streamCtx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				break
			}
			loopErr = err
			break
		}

		switch frame.Type {
		case TypeStdin:
			raw, decErr := frame.PayloadBytes()
			if decErr != nil {
				loopErr = decErr
				break
			}
			if len(raw) > 0 {
				if _, writeErr := pty.Write(raw); writeErr != nil {
					cancel()
					break
				}
			}
		case TypeResize:
			c, r := ClampSize(frame.Cols, frame.Rows)
			_ = pty.Resize(c, r)
		case TypePing:
			if err := sendFrame(Frame{Type: TypePong, Seq: frame.Seq}); err != nil {
				loopErr = err
			}
		case TypeExit:
			cancel()
		}
		if loopErr != nil || streamCtx.Err() != nil {
			break
		}
	}

	cancel()
	_ = pty.Close()
	<-stdoutDone
	return loopErr
}

// ClientOptions configures a viewer-side terminal stream connection.
type ClientOptions struct {
	Cols                 uint16
	Rows                 uint16
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	HeartbeatInterval    time.Duration
	HeartbeatTimeout     time.Duration
	OnStdout             func([]byte)
	OnExit               func(code int, errMsg string)
}

// Client manages a single upgraded TLS 1.3 NDJSON remote terminal stream.
type Client struct {
	conn   net.Conn
	br     *bufio.Reader
	bw     *bufio.Writer
	opts   ClientOptions
	ctx    context.Context
	cancel context.CancelFunc

	writeMu          sync.Mutex
	lastPongUnixNano atomic.Int64
	pingSeq          atomic.Uint64

	closeOnce sync.Once
	exitOnce  sync.Once
	done      chan struct{}
}

// DialStream establishes a pinned TLS 1.3 HTTP/1.1 Upgrade connection to
// POST /terminal/stream using a pinned pairing invite (with optional Bearer
// token and mutual TLS client identity certificate).
func DialStream(ctx context.Context, inv pairing.Invite, opts ClientOptions) (*Client, error) {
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
	if tcpConn, ok := rawConn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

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

	br := bufio.NewReaderSize(tlsConn, 16<<10)
	bw := bufio.NewWriterSize(tlsConn, 16<<10)

	_ = tlsConn.SetDeadline(time.Now().Add(5 * time.Second))
	var reqBuilder strings.Builder
	fmt.Fprintf(&reqBuilder, "POST %s HTTP/1.1\r\nHost: %s\r\n", StreamPath, authority)
	if token := strings.TrimSpace(inv.Token); token != "" {
		fmt.Fprintf(&reqBuilder, "Authorization: Bearer %s\r\n", token)
	}
	fmt.Fprintf(
		&reqBuilder,
		"Connection: Upgrade\r\nUpgrade: %s\r\nContent-Type: %s\r\nX-Linzhuo-Terminal-Version: %d\r\n\r\n",
		UpgradeHeaderValue, ContentTypeNDJSON, ProtocolVersion,
	)
	if _, err := bw.WriteString(reqBuilder.String()); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("发送终端升级请求失败：%w", err)
	}
	if err := bw.Flush(); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("刷新终端升级请求失败：%w", err)
	}

	dummyReq, _ := http.NewRequest(http.MethodPost, "https://"+authority+StreamPath, nil)
	resp, err := http.ReadResponse(br, dummyReq)
	if err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("读取终端升级响应失败：%w", err)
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
				msg = "被控端拒绝了远程终端连接"
			case http.StatusNotFound:
				msg = "对方邻桌版本暂不支持远程终端，请先更新对方客户端"
			case http.StatusTooManyRequests:
				msg = "被控端远程终端会话数量已达上限"
			default:
				msg = fmt.Sprintf("被控端拒绝了远程终端升级 (HTTP %d)", resp.StatusCode)
			}
		}
		return nil, &DialError{Status: resp.StatusCode, Message: msg}
	}
	_ = tlsConn.SetDeadline(time.Time{})

	return AttachClient(ctx, tlsConn, br, bw, opts)
}

// AttachClient sends the initial open frame on an upgraded terminal connection
// and starts the read and heartbeat loops.
func AttachClient(ctx context.Context, conn net.Conn, br *bufio.Reader, bw *bufio.Writer, opts ClientOptions) (*Client, error) {
	if conn == nil {
		return nil, errors.New("nil terminal stream connection")
	}
	if br == nil {
		br = bufio.NewReaderSize(conn, 16<<10)
	}
	if bw == nil {
		bw = bufio.NewWriterSize(conn, 16<<10)
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = HeartbeatInterval
	}
	if opts.HeartbeatTimeout <= 0 {
		opts.HeartbeatTimeout = HeartbeatTimeout
	}
	cols, rows := ClampSize(int(opts.Cols), int(opts.Rows))
	opts.Cols, opts.Rows = cols, rows

	sctx, cancel := context.WithCancel(ctx)
	c := &Client{
		conn:   conn,
		br:     br,
		bw:     bw,
		opts:   opts,
		ctx:    sctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	c.lastPongUnixNano.Store(time.Now().UnixNano())

	if err := c.Send(Frame{
		Type: TypeOpen,
		Cols: int(cols),
		Rows: int(rows),
	}); err != nil {
		_ = conn.Close()
		cancel()
		return nil, fmt.Errorf("send terminal open frame: %w", err)
	}

	go c.run()
	return c, nil
}

// Done is closed when the terminal stream terminates.
func (c *Client) Done() <-chan struct{} { return c.done }

// SendInput writes raw terminal input bytes (UTF-8 or control characters) to the host PTY.
func (c *Client) SendInput(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	for len(data) > 0 {
		n := len(data)
		if n > MaxChunkBytes {
			n = MaxChunkBytes
		}
		if err := c.Send(MakeDataFrame(TypeStdin, data[:n])); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// Resize requests a PTY window resize on the host.
func (c *Client) Resize(cols, rows uint16) error {
	cols, rows = ClampSize(int(cols), int(rows))
	return c.Send(Frame{
		Type: TypeResize,
		Cols: int(cols),
		Rows: int(rows),
	})
}

// Send encodes and flushes one NDJSON frame safely across goroutines.
func (c *Client) Send(frame Frame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.ctx.Err() != nil {
		return net.ErrClosed
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if err := EncodeFrame(c.bw, frame); err != nil {
		return err
	}
	return c.bw.Flush()
}

// Close closes the terminal connection and stops background loops.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		_ = c.Send(Frame{Type: TypeExit})
		c.cancel()
		err = c.conn.Close()
	})
	return err
}

func (c *Client) notifyExit(code int, errMsg string) {
	c.exitOnce.Do(func() {
		if c.opts.OnExit != nil {
			c.opts.OnExit(code, errMsg)
		}
	})
}

func (c *Client) run() {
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

	exitCode := 0
	exitErr := ""
	gotExitFrame := false

	for {
		frame, err := DecodeFrame(c.br)
		if err != nil {
			if !gotExitFrame && c.ctx.Err() == nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				exitCode = 1
				exitErr = err.Error()
			}
			break
		}
		c.lastPongUnixNano.Store(time.Now().UnixNano())
		switch frame.Type {
		case TypeStdout:
			raw, decErr := frame.PayloadBytes()
			if decErr == nil && len(raw) > 0 && c.opts.OnStdout != nil {
				c.opts.OnStdout(raw)
			}
		case TypeExit:
			gotExitFrame = true
			exitCode = frame.Code
			exitErr = frame.Error
			c.notifyExit(exitCode, exitErr)
			_ = c.Close()
		case TypePong:
			// Timestamp refreshed above.
		}
		if gotExitFrame {
			break
		}
	}

	_ = c.Close()
	<-hbDone
	c.notifyExit(exitCode, exitErr)
}

func (c *Client) heartbeatLoop() {
	ticker := time.NewTicker(c.opts.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case now := <-ticker.C:
			last := time.Unix(0, c.lastPongUnixNano.Load())
			if now.Sub(last) > c.opts.HeartbeatTimeout {
				c.notifyExit(1, ErrHeartbeatTimeout.Error())
				_ = c.Close()
				return
			}
			seq := c.pingSeq.Add(1)
			if err := c.Send(Frame{Type: TypePing, Seq: seq}); err != nil {
				_ = c.Close()
				return
			}
		}
	}
}
