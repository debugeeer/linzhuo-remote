package capture

import "testing"

func TestBackgroundFrameLimitKeepsForegroundTarget(t *testing.T) {
	updates := NewFrameRateUpdates(60)
	updates.SetLimit(8)
	if got := updates.currentOr(30); got != 30 {
		t.Fatalf("replacement backend should open at foreground target, got %d", got)
	}
	var applied int
	stop := updates.bind(func(fps int) { applied = fps })
	if applied != 8 {
		t.Fatalf("expected background limit at bind, got %d", applied)
	}
	updates.SetLimit(0)
	if applied != 30 {
		t.Fatalf("lost initial adaptive rate on resume: %d", applied)
	}
	updates.SetLimit(8)
	if !updates.TrySet(60) || applied != 8 {
		t.Fatal("adaptive change overrode background cap")
	}
	stop()
	if updates.currentOr(30) != 60 {
		t.Fatal("temporary cap leaked into replacement backend")
	}
	stop = updates.bind(func(fps int) { applied = fps })
	defer stop()
	updates.SetLimit(0)
	if applied != 60 {
		t.Fatalf("resume lost updated foreground rate: %d", applied)
	}
}

func TestFrameRateUpdatesOnlyChangeActiveBackend(t *testing.T) {
	updates := NewFrameRateUpdates(60)
	if updates.TrySet(30) {
		t.Fatal("accepted a frame rate without an active backend")
	}
	var applied int
	stop := updates.bind(func(fps int) { applied = fps })
	defer stop()
	if !updates.TrySet(30) || applied != 30 {
		t.Fatalf("live frame rate = %d, want 30", applied)
	}
	if updates.TrySet(90) || updates.TrySet(0) || applied != 30 {
		t.Fatal("accepted a frame rate outside the active capture range")
	}
	if !updates.TrySet(60) || applied != 60 {
		t.Fatalf("failed to restore the preset frame rate, live = %d", applied)
	}
	stop()
	if updates.TrySet(30) {
		t.Fatal("updated a stopped backend")
	}
	if got := updates.currentOr(45); got != 60 {
		t.Fatalf("replacement backend rate = %d, want 60", got)
	}
}
