package capture

import "sync"

// FrameRateUpdates allows a native capture backend to change its encode rate
// while continuing to capture at the preset's maximum rate.
type FrameRateUpdates struct {
	maxFPS int
	mu     sync.Mutex
	fps    int // foreground target; never pass a temporary limit to FFmpeg
	limit  int
	apply  func(int)
}

func NewFrameRateUpdates(maxFPS int) *FrameRateUpdates {
	return &FrameRateUpdates{maxFPS: maxFPS}
}

// TrySet updates the native frame gate while the backend is active. An
// accepted rate is retained if Start needs to select another backend.
func (r *FrameRateUpdates) TrySet(fps int) bool {
	if r == nil || fps < 1 || fps > r.maxFPS {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.apply == nil {
		return false
	}
	r.fps = fps
	r.apply(r.effectiveFPS())
	return true
}

// SetLimit caps a native backend before encoding, without dropping encoded
// frames or changing the target retained for a replacement backend. Zero
// restores the current foreground rate. A fixed-rate encoder is left alone.
func (r *FrameRateUpdates) SetLimit(fps int) {
	if r == nil || fps < 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.limit == fps {
		return
	}
	r.limit = fps
	if r.apply != nil {
		r.apply(r.effectiveFPS())
	}
}

func (r *FrameRateUpdates) effectiveFPS() int {
	fps := r.fps
	if fps == 0 {
		fps = r.maxFPS
	}
	if r.limit > 0 {
		return min(fps, r.limit)
	}
	return fps
}

func (r *FrameRateUpdates) currentOr(initialFPS int) int {
	if r == nil {
		return initialFPS
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fps == 0 {
		r.fps = initialFPS
	}
	return r.fps
}

func (r *FrameRateUpdates) bind(apply func(int)) func() {
	if r == nil {
		return func() {}
	}
	r.mu.Lock()
	r.apply = apply
	if r.limit > 0 {
		apply(r.effectiveFPS())
	}
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.apply = nil
		r.mu.Unlock()
	}
}
