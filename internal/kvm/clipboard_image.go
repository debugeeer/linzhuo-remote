package kvm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

const clipboardImageOpTimeout = 3 * time.Second

func hashClipboardText(text string) string {
	if text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

type imageWriteJob struct {
	b64      string
	hash     string
	deviceID string
}

type imageSendJob struct {
	deviceID  string
	client    *StreamClient
	textEmpty bool
}

const (
	clipJobIdle uint8 = iota
	clipJobWrite
	clipJobSend
)

// clipboardImageWorker serializes async PNG clipboard writes and reads/sends on
// a single worker goroutine with latest-wins coalescing and bounded timeouts so
// rapid edge crossings never block low-level input hooks or pile up goroutines.
type clipboardImageWorker struct {
	mu           sync.Mutex
	pendingWrite *imageWriteJob
	pendingSend  *imageSendJob
	activeKind   uint8
	activeCancel context.CancelFunc

	notify chan struct{}
	done   chan struct{}

	handleWrite func(ctx context.Context, job imageWriteJob)
	handleSend  func(ctx context.Context, job imageSendJob)
}

func newClipboardImageWorker(
	ctx context.Context,
	handleWrite func(ctx context.Context, job imageWriteJob),
	handleSend func(ctx context.Context, job imageSendJob),
) *clipboardImageWorker {
	w := &clipboardImageWorker{
		notify:      make(chan struct{}, 1),
		done:        make(chan struct{}),
		handleWrite: handleWrite,
		handleSend:  handleSend,
	}
	go w.run(ctx)
	return w
}

func (w *clipboardImageWorker) signal() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *clipboardImageWorker) enqueueWrite(job imageWriteJob) {
	w.mu.Lock()
	w.pendingWrite = &job
	if w.activeKind == clipJobWrite && w.activeCancel != nil {
		w.activeCancel()
	}
	w.mu.Unlock()
	w.signal()
}

func (w *clipboardImageWorker) enqueueSend(job imageSendJob) {
	w.mu.Lock()
	w.pendingSend = &job
	if w.activeKind == clipJobSend && w.activeCancel != nil {
		w.activeCancel()
	}
	w.mu.Unlock()
	w.signal()
}

func (w *clipboardImageWorker) cancelPendingSend() {
	w.mu.Lock()
	w.pendingSend = nil
	if w.activeKind == clipJobSend && w.activeCancel != nil {
		w.activeCancel()
	}
	w.mu.Unlock()
}

func (w *clipboardImageWorker) Done() <-chan struct{} {
	return w.done
}

func (w *clipboardImageWorker) run(ctx context.Context) {
	defer close(w.done)
	for {
		w.mu.Lock()
		var (
			wJob *imageWriteJob
			sJob *imageSendJob
		)
		// Prioritize inbound writes over outbound sends so an inbound image write
		// followed immediately by a boundary crossing updates lastImageHash first
		// and prevents echo loops.
		if w.pendingWrite != nil {
			wJob = w.pendingWrite
			w.pendingWrite = nil
		} else if w.pendingSend != nil {
			sJob = w.pendingSend
			w.pendingSend = nil
		}
		if wJob == nil && sJob == nil {
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-w.notify:
				continue
			}
		}
		if ctx.Err() != nil {
			w.mu.Unlock()
			return
		}
		opCtx, cancel := context.WithTimeout(ctx, clipboardImageOpTimeout)
		if wJob != nil {
			w.activeKind = clipJobWrite
		} else {
			w.activeKind = clipJobSend
		}
		w.activeCancel = cancel
		w.mu.Unlock()

		if wJob != nil && w.handleWrite != nil {
			w.handleWrite(opCtx, *wJob)
		} else if sJob != nil && w.handleSend != nil {
			w.handleSend(opCtx, *sJob)
		}

		cancel()
		w.mu.Lock()
		w.activeKind = clipJobIdle
		w.activeCancel = nil
		w.mu.Unlock()
	}
}
