//go:build windows

package host

import (
	"errors"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPowerPlatformHooks(t *testing.T) {
	origActive := winActiveConsoleSessionID
	origProc := winCurrentProcessSession
	origInfo := winReadSessionInfo
	origDirect := winDirectLockStation
	origAsUser := winLockConsoleAsUser
	origShutdown := winRunShutdownCommand
	origIsSystem := winIsRunningAsSystemFn
	t.Cleanup(func() {
		winActiveConsoleSessionID = origActive
		winCurrentProcessSession = origProc
		winReadSessionInfo = origInfo
		winDirectLockStation = origDirect
		winLockConsoleAsUser = origAsUser
		winRunShutdownCommand = origShutdown
		winIsRunningAsSystemFn = origIsSystem
	})

	t.Run("interactive user session calls direct LockWorkStation", func(t *testing.T) {
		directCalls, asUserCalls := 0, 0
		winIsRunningAsSystemFn = func() bool { return false }
		winActiveConsoleSessionID = func() uint32 { return 1 }
		winCurrentProcessSession = func() (uint32, error) { return 1, nil }
		winReadSessionInfo = func(uint32) (sessionInfoPrefix, bool) {
			return sessionInfoPrefix{sessionID: 1, state: windows.WTSActive, flags: 1}, true
		}
		winDirectLockStation = func() error { directCalls++; return nil }
		winLockConsoleAsUser = func(uint32) error { asUserCalls++; return nil }

		if err := platformLockWorkstation(false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if directCalls != 1 || asUserCalls != 0 {
			t.Fatalf("directCalls=%d asUserCalls=%d, want 1 and 0", directCalls, asUserCalls)
		}
	})

	t.Run("already locked workstation returns nil without locking again", func(t *testing.T) {
		directCalls, asUserCalls := 0, 0
		winIsRunningAsSystemFn = func() bool { return false }
		winActiveConsoleSessionID = func() uint32 { return 1 }
		winCurrentProcessSession = func() (uint32, error) { return 1, nil }
		winReadSessionInfo = func(uint32) (sessionInfoPrefix, bool) {
			return sessionInfoPrefix{sessionID: 1, state: windows.WTSActive, flags: 0}, true
		}
		winDirectLockStation = func() error { directCalls++; return nil }
		winLockConsoleAsUser = func(uint32) error { asUserCalls++; return nil }

		if err := platformLockWorkstation(false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if directCalls != 0 || asUserCalls != 0 {
			t.Fatalf("expected 0 lock calls when already locked, got direct=%d asUser=%d", directCalls, asUserCalls)
		}
	})

	t.Run("SYSTEM in session 0 launches lock in active console user session", func(t *testing.T) {
		directCalls := 0
		var asUserSession uint32
		winIsRunningAsSystemFn = func() bool { return true }
		winActiveConsoleSessionID = func() uint32 { return 2 }
		winCurrentProcessSession = func() (uint32, error) { return 0, nil }
		winReadSessionInfo = func(uint32) (sessionInfoPrefix, bool) {
			return sessionInfoPrefix{sessionID: 2, state: windows.WTSActive, flags: 1}, true
		}
		winDirectLockStation = func() error { directCalls++; return nil }
		winLockConsoleAsUser = func(sid uint32) error { asUserSession = sid; return nil }

		if err := platformLockWorkstation(true); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if directCalls != 0 || asUserSession != 2 {
			t.Fatalf("expected session-0 SYSTEM to delegate to console session 2, got direct=%d asUser=%d", directCalls, asUserSession)
		}
	})

	t.Run("SYSTEM in active console falls back to user token when direct lock fails", func(t *testing.T) {
		directCalls := 0
		var asUserSession uint32
		winIsRunningAsSystemFn = func() bool { return true }
		winActiveConsoleSessionID = func() uint32 { return 1 }
		winCurrentProcessSession = func() (uint32, error) { return 1, nil }
		winReadSessionInfo = func(uint32) (sessionInfoPrefix, bool) {
			return sessionInfoPrefix{sessionID: 1, state: windows.WTSActive, flags: 1}, true
		}
		winDirectLockStation = func() error { directCalls++; return errors.New("access denied") }
		winLockConsoleAsUser = func(sid uint32) error { asUserSession = sid; return nil }

		if err := platformLockWorkstation(true); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if directCalls != 1 || asUserSession != 1 {
			t.Fatalf("expected fallback to user token after direct lock failure, got direct=%d asUser=%d", directCalls, asUserSession)
		}
	})

	t.Run("reboot and shutdown invoke shutdown.exe without force flag", func(t *testing.T) {
		var captured [][]string
		winRunShutdownCommand = func(args ...string) error {
			captured = append(captured, slices.Clone(args))
			return nil
		}
		if err := platformReboot(); err != nil {
			t.Fatalf("platformReboot failed: %v", err)
		}
		if err := platformShutdown(); err != nil {
			t.Fatalf("platformShutdown failed: %v", err)
		}
		wantReboot := []string{"/r", "/t", "1", "/c", "Linzhuo remote reboot"}
		wantShutdown := []string{"/s", "/t", "1", "/c", "Linzhuo remote shutdown"}
		if len(captured) != 2 || !slices.Equal(captured[0], wantReboot) || !slices.Equal(captured[1], wantShutdown) {
			t.Fatalf("unexpected shutdown.exe args: %#v", captured)
		}
	})
}
