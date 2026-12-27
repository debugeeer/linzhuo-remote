package capture

import (
	"testing"
	"time"
)

func TestMicRenderProgress(t *testing.T) {
	var progress micRenderProgress
	start := time.Unix(100, 0)
	// Repeated full buffers are tolerated briefly. No submitted PCM during
	// a speech pause must not advance the blocked interval.
	for _, offset := range []time.Duration{0, 5 * time.Second} {
		for i := range 15 {
			if progress.stalled(start.Add(offset + time.Duration(i)*100*time.Millisecond)) {
				t.Fatal("brief congestion or speech pause counted as failure")
			}
		}
	}
	start = start.Add(6500 * time.Millisecond)
	progress.written(1, start)
	for i := range 15 {
		if progress.stalled(start.Add(time.Duration(i) * 100 * time.Millisecond)) {
			t.Fatal("successful silent render did not reset congestion")
		}
	}
	if !progress.stalled(start.Add(1500 * time.Millisecond)) {
		t.Fatal("continuous full buffer did not trigger recovery")
	}
}

func TestMicRenderStats(t *testing.T) {
	var sink MicSink
	if frames, last := sink.RenderStats(); frames != 0 || !last.IsZero() {
		t.Fatal("reported progress before a successful render")
	}
	start := time.Unix(10, 0)
	sink.render.written(3, start)
	if frames, last := sink.RenderStats(); frames != 3 || !last.Equal(start) {
		t.Fatalf("incorrect frame counters: %d %v", frames, last)
	}
	next := start.Add(time.Second)
	sink.render.written(2, next)
	sink.render.stalled(next.Add(time.Second))
	if frames, last := sink.RenderStats(); frames != 5 || !last.Equal(next) {
		t.Fatalf("silent render or stall corrupted counters: %d %v", frames, last)
	}
}
