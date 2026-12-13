//go:build windows

package host

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

func TestInteractiveTokenPolicy(t *testing.T) {
	const owner = "S-1-5-21-123-456-789-1000"
	ordinary := desktopTokenInfo{sid: owner, session: 3, kind: windows.TokenPrimary, elevationType: elevationDefault}
	limited := ordinary
	limited.elevationType = elevationLimited
	full := ordinary
	full.elevationType, full.elevated, full.admin = elevationFull, 1, true
	if !errors.Is(full.validate(owner, 3, false), errNeedLimitedToken) {
		t.Fatal("full primary token must require a linked limited token")
	}
	for _, err := range []error{full.validate(owner+"1", 3, false), full.validate(owner, 4, false)} {
		if err == nil || errors.Is(err, errNeedLimitedToken) {
			t.Fatal("must check the console account and session before requesting a linked token")
		}
	}
	for _, tc := range []struct {
		name   string
		info   desktopTokenInfo
		linked bool
		allow  bool
	}{
		{"standard user", ordinary, false, true},
		{"ordinary is not a linked limited token", ordinary, true, false},
		{"filtered token already in use", limited, false, true},
		{"verified limited half", limited, true, true},
		{"no elevation via linked token", full, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.info.validate(owner, 3, tc.linked)
			if (err == nil) != tc.allow || errors.Is(err, errNeedLimitedToken) {
				t.Fatal("unexpected token policy result", err)
			}
		})
	}
	for name, change := range map[string]func(*desktopTokenInfo){
		"other user":        func(t *desktopTokenInfo) { t.sid = owner + "1" },
		"wrong session":     func(t *desktopTokenInfo) { t.session = 4 },
		"impersonation":     func(t *desktopTokenInfo) { t.kind = windows.TokenImpersonation },
		"administrator":     func(t *desktopTokenInfo) { t.admin = true },
		"elevated":          func(t *desktopTokenInfo) { t.elevated = 1 },
		"unknown elevation": func(t *desktopTokenInfo) { t.elevationType = 0 },
		"UIAccess":          func(t *desktopTokenInfo) { t.uiAccess = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			bad := limited
			change(&bad)
			for _, linked := range []bool{false, true} {
				if err := bad.validate(owner, 3, linked); err == nil || errors.Is(err, errNeedLimitedToken) {
					t.Fatal("accepted unsafe token or tried another lookup")
				}
			}
		})
	}
}

func TestInteractiveAdminGroup(t *testing.T) {
	if !denyOnlyAdminGroup(windows.SE_GROUP_USE_FOR_DENY_ONLY) {
		t.Fatal("ordinary filtered administrators should be eligible")
	}
	for _, attributes := range []uint32{0, windows.SE_GROUP_ENABLED, windows.SE_GROUP_USE_FOR_DENY_ONLY | windows.SE_GROUP_ENABLED} {
		if denyOnlyAdminGroup(attributes) {
			t.Fatal("administrator access must be deny-only")
		}
	}
}

func TestInteractiveTokenInspection(t *testing.T) {
	// Query only the test process. Do not request any linked token.
	if _, err := inspectDesktopToken(0); err == nil {
		t.Fatal("token inspection accepted an invalid handle")
	}
	info, err := inspectDesktopToken(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		t.Fatal(err)
	}
	if info.session != session || info.kind != windows.TokenPrimary || info.sid == "" ||
		(info.elevated != 0) != windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("token metadata does not match test process")
	}
}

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
