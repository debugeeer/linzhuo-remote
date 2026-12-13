//go:build windows

package host

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestInteractiveOwnerDesktopPolicy(t *testing.T) {
	const owner = "S-1-5-21-123-456-789-1000"
	for _, tt := range []struct {
		name                  string
		console, state, flags uint32
		owner, user, desktop  string
		allow                 bool
	}{
		{"owner present", 1, windows.WTSActive, 1, owner, owner, "Default", true},
		{"owner present lowercase", 1, windows.WTSActive, 1, owner, owner, "default", true},
		{"other console", 2, windows.WTSActive, 1, owner, owner, "Default", false},
		{"console changing", ^uint32(0), windows.WTSActive, 1, owner, owner, "Default", false},
		{"disconnected", 1, windows.WTSDisconnected, 1, owner, owner, "Default", false},
		{"locked", 1, windows.WTSActive, 0, owner, owner, "Default", false},
		{"unknown state", 1, windows.WTSActive, ^uint32(0), owner, owner, "Default", false},
		{"secure desktop", 1, windows.WTSActive, 1, owner, owner, "Winlogon", false},
		{"screen saver", 1, windows.WTSActive, 1, owner, owner, "Screen-saver", false},
		{"inaccessible desktop", 1, windows.WTSActive, 1, owner, owner, "", false},
		{"other user", 1, windows.WTSActive, 1, owner, owner + "1", "Default", false},
		{"legacy service", 1, windows.WTSActive, 1, "", "", "Default", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			info := sessionInfoPrefix{level: 1, sessionID: 1, state: tt.state, flags: tt.flags}
			if got := info.allowsApproval(tt.console, tt.owner, tt.user, tt.desktop); got != tt.allow {
				t.Fatalf("allowsApproval = %v, want %v", got, tt.allow)
			}
		})
	}
}

func TestInteractiveSessionInfoLayout(t *testing.T) {
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil ||
		session == 0 || session != windows.WTSGetActiveConsoleSessionId() {
		t.Skip("test process is outside the active console")
	}
	if _, ok := readSessionInfo(session); !ok {
		t.Fatal("WTSInfoEx did not report the current console session")
	}
}
