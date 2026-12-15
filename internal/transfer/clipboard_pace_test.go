package transfer

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestClipboardPrioritySharesBudgetAndReactsToFeedback(t *testing.T) {
	var p ClipboardPacer
	now := time.Now()
	endA := p.Begin()
	if wait := p.reserve(now, 16<<10); wait != time.Second/16 {
		t.Fatalf("unexpected initial wait %v", wait)
	}
	endB := p.Begin()
	if wait := p.reserve(now, 16<<10); wait != time.Second/8 {
		t.Fatalf("concurrent sessions used separate budgets: %v", wait)
	}
	endA()
	sample := func(data ClipboardQualitySample) {
		now = now.Add(1500 * time.Millisecond)
		p.Observe(now, data)
	}
	for range 3 {
		sample(ClipboardQualitySample{RTT: 6, Received: 150})
	}
	if p.rate <= clipboardStartRate {
		t.Fatal("did not recover after stable samples")
	}
	now = now.Add(6 * time.Second)
	p.reserve(now, 1)
	if p.rate != clipboardStartRate {
		t.Fatal("kept elevated rate after losing feedback")
	}
	sample(ClipboardQualitySample{RTT: 68})
	sample(ClipboardQualitySample{RTT: 3, Received: 96, Lost: 4})
	if p.rate != clipboardStartRate/4 {
		t.Fatalf("no backoff: %d", p.rate)
	}
	sample(ClipboardQualitySample{Stalled: true})
	if p.rate != clipboardMinRate || p.reserve(now, 1024) <= time.Second {
		t.Fatal("stall should pause and reduce to minimum")
	}
	for range 50 {
		sample(ClipboardQualitySample{RTT: 5})
	}
	if p.rate != clipboardMaxRate {
		t.Fatalf("unexpected ceiling %d", p.rate)
	}
	endB()
	p.Observe(now.Add(time.Minute), ClipboardQualitySample{Stalled: true})
	if p.rate != clipboardMaxRate || p.active != 0 {
		t.Fatal("idle feedback affected the next job")
	}
}

func TestClipboardPriorityCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &ClipboardPacer{rate: clipboardMinRate, next: time.Now().Add(5 * time.Second)}
	reader := pacedClipboardBody{io.NopCloser(strings.NewReader("bytes")), p, ctx}
	time.AfterFunc(15*time.Millisecond, cancel)
	start := time.Now()
	if n, err := reader.Read(make([]byte, 128)); n != 0 || !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Fatalf("rate wait did not cancel promptly: %d, %v", n, err)
	}
}
