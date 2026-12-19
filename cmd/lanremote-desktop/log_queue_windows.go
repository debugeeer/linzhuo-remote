package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"lanremote/internal/diag"
)

// The video sender and the input channel both call log.Printf inline. Never
// hold their shared logger lock while waiting for an append to the log file.
// Only the disk branch is best effort: diag.CaptureWriter still updates its
// in-memory history synchronously. Limit queued data to 2 MiB plus overhead.
const (
	desktopLogDepth     = 128
	desktopLogMaxRecord = 16 << 10
	logRotateBytes      = 2 << 20
	logDrainTimeout     = 1500 * time.Millisecond
)

type desktopLogWriter struct {
	mu      sync.Mutex
	closed  bool
	dropped uint64
	queue   chan []byte
	done    chan struct{}
}

func newDesktopLogWriter(dst io.Writer) *desktopLogWriter {
	w := &desktopLogWriter{queue: make(chan []byte, desktopLogDepth), done: make(chan struct{})}
	go w.run(dst)
	return w
}

func (w *desktopLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	// The queue has one consumer and all producers hold mu. If a slot is
	// available it cannot disappear before we send. Copy pooled slog buffers.
	if len(p) > desktopLogMaxRecord || len(w.queue) == cap(w.queue) {
		w.dropped++
	} else {
		w.queue <- bytes.Clone(p)
	}
	return len(p), nil
}

func (w *desktopLogWriter) run(dst io.Writer) {
	defer close(w.done)
	if closer, ok := dst.(io.Closer); ok {
		defer closer.Close()
	}
	for record := range w.queue {
		start := time.Now()
		n, err := dst.Write(record)
		if err != nil || n != len(record) {
			w.mu.Lock()
			w.dropped++
			w.mu.Unlock()
			continue
		}
		elapsed := time.Since(start)
		w.mu.Lock()
		dropped := w.dropped
		w.dropped = 0
		w.mu.Unlock()
		if elapsed >= 100*time.Millisecond || dropped > 0 {
			// Do not send these diagnostics back through the logger.
			fmt.Fprintf(io.MultiWriter(diag.CaptureWriter(nil), dst), "time=%s level=WARN msg=\"[log-io] writeMs=%d omitted=%d\"\n",
				time.Now().Format(time.RFC3339Nano), elapsed.Milliseconds(), dropped)
		}
	}
}

func (w *desktopLogWriter) drain(timeout time.Duration) bool {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()
	// The worker owns the file even after a timeout. Never close its handle
	// from the caller while a slow write or rename is still in progress.
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-w.done:
		return true
	case <-timer.C:
		return false
	}
}

// A single worker owns the file. Never truncate a previous log if rotation
// fails (for example while a second process has the log open on Windows).
type rotatingLog struct {
	path    string
	mode    os.FileMode
	file    *os.File
	size    int64
	retryAt time.Time
}

func (r *rotatingLog) Close() error {
	if r.file == nil {
		return nil
	}
	f := r.file
	r.file = nil
	return f.Close()
}

func (r *rotatingLog) Write(p []byte) (int, error) {
	if r.file == nil {
		if time.Now().Before(r.retryAt) {
			return 0, io.ErrShortWrite
		}
		if err := r.open(); err != nil {
			r.retryAt = time.Now().Add(time.Second)
			return 0, err
		}
	}
	if r.size+int64(len(p)) > logRotateBytes {
		err := r.Close()
		if err == nil {
			err = os.Rename(r.path, r.path+".old")
		}
		if err == nil {
			err = r.open()
		}
		if err != nil {
			r.retryAt = time.Now().Add(time.Second)
			return 0, err
		}
	}
	n, err := r.file.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingLog) open() error {
	file, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, r.mode)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	r.file, r.size = file, info.Size()
	return nil
}
