//go:build darwin && cgo

package main

import (
	"context"
	"errors"
	"testing"

	"lanremote/internal/update"
)

func TestMacRestartWaitsForRelayBeforeHelper(t *testing.T) {
	for _, tc := range []string{"approved", "declined", "quit", "replaced"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stage := new(update.Stage)
			u := &desktopUpdater{ctx: ctx, stage: stage}
			u.status.State = "installing"
			denied := errors.New("cancelled at prompt")
			u.mu.Lock()
			_, err := u.prepareRestartLocked(stage, func(ctx context.Context) (func(), error) {
				// Model a delayed owner decision. LAN status must stay readable.
				if !u.mu.TryLock() {
					t.Fatal("update mutex held during system prompt")
				}
				defer u.mu.Unlock()
				if u.status.Message == "" || u.stage != stage {
					t.Fatal("missing preparation state")
				}
				switch tc {
				case "declined":
					return nil, denied
				case "quit":
					cancel()
				case "replaced":
					u.stage = new(update.Stage)
				}
				return nil, nil
			})
			u.mu.Unlock()
			var want error
			switch tc {
			case "declined":
				want = denied
			case "quit", "replaced":
				want = context.Canceled
			}
			if !errors.Is(err, want) {
				t.Fatalf("preparation returned %v, want %v", err, want)
			}
		})
	}
}
