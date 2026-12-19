package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lanremote/internal/diag"
)

// Reproduce one blocked disk append while the sender is logging [video-tx]
// and an input-channel callback is logging [viewer-rx] via the same logger.
type stalledLogFile struct {
	bytes.Buffer
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (w *stalledLogFile) Write(b []byte) (int, error) {
	w.once.Do(func() { close(w.entered); <-w.release })
	return w.Buffer.Write(b)
}

func TestDesktopLogMediaPath(t *testing.T) {
	disk := &stalledLogFile{entered: make(chan struct{}), release: make(chan struct{})}
	out := newDesktopLogWriter(disk)
	sink := diag.CaptureWriter(out)
	logger := log.New(sink, "", 0)
	done := make(chan time.Duration, 2)
	emit := func(event string) {
		at := time.Now()
		logger.Printf("%s test", event)
		done <- time.Since(at)
	}
	go emit("[video-tx]")
	select {
	case <-disk.entered:
	case <-time.After(4 * time.Second):
		close(disk.release)
		t.Fatal("no disk write")
	}
	go emit("[viewer-rx]")
	time.AfterFunc(4*time.Second, func() { close(disk.release) })
	a, b := <-done, <-done
	if !out.drain(6 * time.Second) {
		t.Fatal("drain timed out")
	}
	t.Logf("simulated disk stall=4s; two shared logger call durations=%s, %s; records on disk=%d", a, b, strings.Count(disk.String(), " test\n"))
	if s := disk.String(); !strings.HasPrefix(s, "[video-tx] test\n") || !strings.HasSuffix(s, "[viewer-rx] test\n") || !strings.Contains(s, "[log-io] writeMs=") {
		t.Errorf("records or disk warning missing: %q", s)
	}
	if max(a, b) > 500*time.Millisecond {
		t.Error("disk stall propagated to media or control goroutine")
	}
}

func TestDesktopLogBoundedAndOwned(t *testing.T) {
	disk := &stalledLogFile{entered: make(chan struct{}), release: make(chan struct{})}
	w := newDesktopLogWriter(disk)
	defer w.drain(logDrainTimeout)
	defer func() {
		select {
		case <-disk.release:
		default:
			close(disk.release)
		}
	}()
	_, _ = w.Write([]byte("first\n"))
	select {
	case <-disk.entered:
	case <-time.After(4 * time.Second):
		t.Fatal("worker not started")
	}
	b := []byte("original\n")
	for range desktopLogDepth + 2 {
		if n, err := w.Write(b); n != len(b) || err != nil {
			t.Fatal(n, err)
		}
	}
	b[0] = 'X'
	_, _ = w.Write(make([]byte, desktopLogMaxRecord+1))
	close(disk.release)
	if !w.drain(logDrainTimeout) {
		t.Fatal("drain timed out")
	}
	if s := disk.String(); strings.Count(s, "original\n") != desktopLogDepth || !strings.Contains(s, "omitted=3") {
		t.Errorf("disk output = %q", s)
	}
	if n, err := w.Write(b); err != io.ErrClosedPipe || n != 0 {
		t.Fatal(n, err)
	}
}

func TestDesktopLogConcurrentDrain(t *testing.T) {
	var buf bytes.Buffer
	w := newDesktopLogWriter(&buf)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_, _ = w.Write([]byte("a\n"))
			}
		})
	}
	wg.Go(func() { w.drain(logDrainTimeout) })
	wg.Wait()
	if !w.drain(logDrainTimeout) {
		t.Fatal("drain timed out")
	}
}

func TestLogDrainTimeoutAndRetry(t *testing.T) {
	disk := &stalledLogFile{entered: make(chan struct{}), release: make(chan struct{})}
	w := newDesktopLogWriter(disk)
	_, _ = w.Write([]byte("sample\n"))
	<-disk.entered
	if w.drain(time.Millisecond) {
		t.Fatal("drained while blocked")
	}
	close(disk.release)
	if !w.drain(logDrainTimeout) || !strings.Contains(disk.String(), "sample\n") {
		t.Fatal("lost queued record")
	}
}

func TestLiveRotationKeepsOnlyPreviousGeneration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.log")
	prev := []byte("older\n")
	if err := os.WriteFile(path+".old", prev, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &rotatingLog{path: path, mode: 0o600}
	defer f.Close()
	block := bytes.Repeat([]byte("a"), desktopLogMaxRecord)
	for range logRotateBytes / desktopLogMaxRecord {
		if _, err := f.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Write([]byte("newest\n")); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(path + ".old")
	if err != nil || len(old) != logRotateBytes || old[0] != 'a' {
		t.Fatal("bad previous generation", len(old), err)
	}
	cur, err := os.ReadFile(path)
	if err != nil || string(cur) != "newest\n" {
		t.Fatal("bad current generation", len(cur), err)
	}
}
