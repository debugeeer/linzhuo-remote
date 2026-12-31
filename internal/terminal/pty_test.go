package terminal

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFrameEncodeDecodeAndValidation(t *testing.T) {
	var buf bytes.Buffer
	frames := []Frame{
		{Type: TypeOpen, Cols: 120, Rows: 40},
		MakeDataFrame(TypeStdin, []byte("echo hello\r")),
		MakeDataFrame(TypeStdout, []byte{0xff, 0xfe, 0x00, 0x41}), // non-UTF8 uses base64
		{Type: TypeResize, Cols: 5, Rows: 999},                     // clamped safely
		{Type: TypePing, Seq: 7},
		{Type: TypePong, Seq: 7},
		{Type: TypeExit, Code: 0},
	}
	for _, f := range frames {
		if err := EncodeFrame(&buf, f); err != nil {
			t.Fatalf("EncodeFrame(%+v): %v", f, err)
		}
	}

	r := bufio.NewReader(&buf)
	for i, want := range frames {
		got, err := DecodeFrame(r)
		if err != nil {
			t.Fatalf("DecodeFrame[%d]: %v", i, err)
		}
		if got.Type != want.Type {
			t.Fatalf("frame[%d] type = %q, want %q", i, got.Type, want.Type)
		}
		if got.Type == TypeResize && (got.Cols != int(MinCols) || got.Rows != int(MaxRows)) {
			t.Fatalf("resize not clamped: got %dx%d", got.Cols, got.Rows)
		}
		if got.Type == TypeStdout {
			raw, err := got.PayloadBytes()
			if err != nil {
				t.Fatalf("PayloadBytes: %v", err)
			}
			if !bytes.Equal(raw, []byte{0xff, 0xfe, 0x00, 0x41}) {
				t.Fatalf("binary stdout roundtrip mismatch: %x", raw)
			}
		}
	}
}

func TestPTYInteractiveShellResizeAndCleanClose(t *testing.T) {
	pty, err := Start(StartOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start PTY: %v", err)
	}
	defer pty.Close()

	var (
		mu     sync.Mutex
		output bytes.Buffer
		doneCh = make(chan struct{})
	)
	go func() {
		defer close(doneCh)
		buf := make([]byte, 4096)
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				mu.Lock()
				output.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	if err := pty.Resize(100, 30); err != nil {
		t.Fatalf("Resize(100, 30): %v", err)
	}

	// Send an echo command and verify marker arrives.
	if _, err := pty.Write([]byte("echo LINZHUO_PTY_OK\r\n")); err != nil {
		t.Fatalf("Write echo: %v", err)
	}

	deadline := time.Now().Add(12 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		mu.Lock()
		text := output.String()
		mu.Unlock()
		if strings.Contains(text, "LINZHUO_PTY_OK") {
			found = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !found {
		mu.Lock()
		captured := output.String()
		mu.Unlock()
		t.Fatalf("expected LINZHUO_PTY_OK in PTY output, got %q", captured)
	}

	closeStart := time.Now()
	if err := pty.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(closeStart); elapsed > 4*time.Second {
		t.Fatalf("PTY Close took too long: %v", elapsed)
	}

	select {
	case <-doneCh:
	case <-time.After(4 * time.Second):
		t.Fatal("PTY Read goroutine hung after Close()")
	}
}

func TestPTYCloseWithoutActiveReaderDoesNotHang(t *testing.T) {
	pty, err := Start(StartOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Start PTY: %v", err)
	}
	// Let the shell emit initial banner into the unread pipe buffer, then close.
	time.Sleep(250 * time.Millisecond)

	closedCh := make(chan error, 1)
	go func() {
		closedCh <- pty.Close()
	}()
	select {
	case err := <-closedCh:
		if err != nil {
			t.Fatalf("Close without reader: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("PTY Close deadlocked when output pipe was not being drained")
	}
}

func TestStreamRoundTripOverPipe(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srvDone := make(chan error, 1)
	go func() {
		srvDone <- ServeStream(ctx, serverConn, nil, ServeOptions{
			ReadTimeout: 5 * time.Second,
		})
	}()

	var (
		mu     sync.Mutex
		outBuf bytes.Buffer
		exited = make(chan struct{})
	)
	client, err := AttachClient(ctx, clientConn, nil, nil, ClientOptions{
		Cols:              100,
		Rows:              30,
		HeartbeatInterval: 200 * time.Millisecond,
		HeartbeatTimeout:  2 * time.Second,
		OnStdout: func(chunk []byte) {
			mu.Lock()
			outBuf.Write(chunk)
			mu.Unlock()
		},
		OnExit: func(_ int, _ string) {
			select {
			case <-exited:
			default:
				close(exited)
			}
		},
	})
	if err != nil {
		t.Fatalf("AttachClient: %v", err)
	}

	if err := client.Resize(110, 32); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if err := client.SendInput([]byte("echo LINZHUO_STREAM_OK\r\n")); err != nil {
		t.Fatalf("SendInput: %v", err)
	}

	deadline := time.Now().Add(12 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		mu.Lock()
		text := outBuf.String()
		mu.Unlock()
		if strings.Contains(text, "LINZHUO_STREAM_OK") {
			found = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !found {
		mu.Lock()
		captured := outBuf.String()
		mu.Unlock()
		t.Fatalf("expected LINZHUO_STREAM_OK in stream output, got %q", captured)
	}

	_ = client.Close()
	select {
	case <-client.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("client.Done() hung after Close()")
	}
	select {
	case <-srvDone:
	case <-time.After(4 * time.Second):
		t.Fatal("ServeStream hung after client disconnect")
	}
}

func TestNormalizeStartOptionsFallsBackWhenHomeMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	t.Setenv("HOME", missing)
	t.Setenv("USERPROFILE", missing)
	got := normalizeStartOptions(StartOptions{Cols: 80, Rows: 24, Dir: missing})
	if got.Dir != "" {
		t.Fatalf("expected empty Dir fallback for non-existent home/dir, got %q", got.Dir)
	}
	existing := t.TempDir()
	got = normalizeStartOptions(StartOptions{Cols: 80, Rows: 24, Dir: existing})
	if got.Dir != existing {
		t.Fatalf("expected existing Dir %q to be preserved, got %q", existing, got.Dir)
	}
}
