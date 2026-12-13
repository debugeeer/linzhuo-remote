//go:build windows

package main

import (
	"context"
	"testing"
	"time"

	"lanremote/internal/host"
)

func TestServiceInstallCanRetryAfterHandoffFailure(t *testing.T) {
	u := &serviceUpdater{
		ctx:         context.Background(),
		autoInstall: true,
		status:      host.UpdateStatus{State: "installing", AutoInstall: true},
	}
	u.applyServiceInstall() // no staged file, no helper or service invoked
	if st := u.UpdateStatus(); st.State != "error" || st.AutoInstall || st.Message == "" {
		t.Fatalf("failed handoff left service updater busy: %+v", st)
	}
}

func TestServiceSyncAfterUpgrade(t *testing.T) {
	now := time.Now()
	ready := host.DesktopStatus{
		ServiceManaged: true, State: "waiting", AppVersion: "1.0.10",
		ServiceVersion: "1.0.9", Invite: "owner",
	}
	next := now.Add(5 * time.Minute)
	if !shouldSyncLocalService(ready, time.Time{}, now) || shouldSyncLocalService(ready, next, now) ||
		!shouldSyncLocalService(ready, next, next) {
		t.Fatal("an accepted download must allow a later retry if the version is still old")
	}
	for name, change := range map[string]func(*host.DesktopStatus){
		"local desktop": func(st *host.DesktopStatus) { st.ServiceManaged = false },
		"no pairing":    func(st *host.DesktopStatus) { st.Invite = "" },
		"connected":     func(st *host.DesktopStatus) { st.State = "connected" },
		"starting":      func(st *host.DesktopStatus) { st.State = "starting" },
		"current":       func(st *host.DesktopStatus) { st.ServiceVersion = st.AppVersion },
		"newer":         func(st *host.DesktopStatus) { st.ServiceVersion = "1.1.0" },
	} {
		st := ready
		change(&st)
		if shouldSyncLocalService(st, time.Time{}, now) {
			t.Errorf("unexpected automatic sync: %s", name)
		}
	}
}
