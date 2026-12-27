package host

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestLinuxCurtainRequiresConfirmedLockAndPreservesLocalTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		locks := 0
		locked, video := false, true
		guard := isolatedCurtain(func() bool { return video }, func() (bool, error) { return locked, nil }, func() error {
			locks++
			locked = true
			return nil
		})
		if !guard.valid() {
			t.Fatal("initial preflight should permit an unlocked owner desktop")
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ready := make(chan int, 1)
		done := make(chan error, 1)
		go func() {
			done <- guard.run(ctx, "", func(n int) { ready <- n }, func(string) { t.Error("unexpected timeout") })
		}()
		if <-ready != 1 || !locked || locks != 1 || !guard.valid() {
			t.Fatal("virtual display was offered before the system confirmed lock")
		}
		video = false
		if guard.valid() {
			t.Fatal("continued after losing the bound video encoder")
		}
		video = true
		locked = false
		if guard.valid() || guard.lock() == nil || locks != 1 {
			t.Fatal("continued or relocked after the owner unlocked the seat")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestLinuxCurtainRejectsFailedLock(t *testing.T) {
	failure := errors.New("denied")
	guard := isolatedCurtain(func() bool { return true }, func() (bool, error) { return false, nil }, func() error { return failure })
	got := guard.run(context.Background(), "", func(int) { t.Fatal("offered unprotected session") }, func(string) {})
	if !errors.Is(got, failure) || !errors.Is(guard.lock(), failure) {
		t.Fatal("lock refusal must not be reported as success")
	}
}

func TestLinuxCurtainTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		guard := isolatedCurtain(func() bool { return true }, func() (bool, error) { return true, nil }, func() error { return nil })
		start := time.Now()
		stopped := false
		err := guard.run(context.Background(), "", func(int) {}, func(string) { stopped = true })
		if err != nil || !stopped || time.Since(start) != 15*time.Minute || guard.lock() != nil {
			t.Fatal("guard did not expire after 15 minutes with the physical seat still locked")
		}
	})
}
