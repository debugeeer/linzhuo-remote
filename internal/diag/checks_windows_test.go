//go:build relaytrial

package diag

import (
	"context"
	"golang.org/x/sys/windows"
	"os"
	"testing"
	"time"
)

func TestTrialCheckReceipt(t *testing.T) {
	const ver, build = "test", "trial-test"
	d := NewTrialChecks(ver, build)
	defer d.Close()
	if d.Due() {
		t.Fatal("unsolicited sample")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pid := uint32(os.Getpid())
	done := make(chan map[string]string, 1)
	go func() { done <- RequestTrialChecks(ctx, pid, ver, build) }()
	for !d.Due() {
		if ctx.Err() != nil {
			t.Fatal("no request")
		}
		time.Sleep(time.Millisecond)
	}
	d.Publish(map[string]string{"system": "match", "ALL_PROXY": "secret", "reconnect": "armed"})
	got := <-done
	if got["system"] != "match" || got["ALL_PROXY"] != "unknown" || got["reconnect"] != "armed" {
		t.Fatal(got)
	}
	now := windows.DurationSinceBoot()
	if readTrialChecks(pid, ver, build, now+2*checkPeriod) != nil || readTrialChecks(pid, ver, "release-test", now) != nil {
		t.Fatal("invalid sample")
	}
	d.Close()
	if readTrialChecks(pid, ver, build, now) != nil {
		t.Fatal("leaked receipt")
	}
}
