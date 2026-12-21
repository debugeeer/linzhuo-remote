//go:build windows

package input

import (
	"errors"
	"os"
	"testing"
)

func TestProcessIntegrityComparisonAndUIPIBlockedErrors(t *testing.T) {
	selfRID, _ := currentProcessIntegrity()
	if selfRID == 0 {
		t.Fatal("expected nonzero self integrity RID")
	}
	if processHasHigherIntegrity(uint32(os.Getpid()), selfRID) {
		t.Fatal("current process must not be classified as higher integrity than itself")
	}
	// PID 4 (System) is always higher integrity than a standard user process (and equal to System).
	if selfRID < securityMandatoryHighRID && !processHasHigherIntegrity(4, selfRID) {
		t.Fatal("expected System process (PID 4) to report higher integrity than non-elevated process")
	}

	var acceptedErr error = uipiBlockedError{accepted: true}
	if !errors.Is(acceptedErr, ErrUIPIBlocked) {
		t.Fatal("expected uipiBlockedError to unwrap to ErrUIPIBlocked")
	}
	var acc uipiAccepted
	if !errors.As(acceptedErr, &acc) || !acc.uipiInputAccepted() {
		t.Fatal("expected accepted uipiBlockedError to mark button/key transition accepted")
	}

	var rejectedErr error = uipiBlockedError{accepted: false}
	if !errors.As(rejectedErr, &acc) || acc.uipiInputAccepted() {
		t.Fatal("expected rejected uipiBlockedError to report input not accepted")
	}

	var avErr error = SelfProtectedError{App: "腾讯电脑管家", Accepted: true}
	if !errors.Is(avErr, ErrSelfProtectedInput) {
		t.Fatal("expected SelfProtectedError to unwrap to ErrSelfProtectedInput")
	}
	if !errors.As(avErr, &acc) || !acc.uipiInputAccepted() {
		t.Fatal("expected SelfProtectedError with Accepted=true to preserve button/key tracking")
	}
}

func TestSecuritySuiteDisplayName(t *testing.T) {
	cases := map[string]string{
		"QQPCTray.exe":      "腾讯电脑管家",
		"qqpcmgr.exe":       "腾讯电脑管家",
		"QMDeskTopGC.exe":   "腾讯电脑管家",
		"360Tray.exe":       "360安全卫士",
		"zhudongfangyu.exe": "360安全卫士",
		"360sd.exe":         "360杀毒",
		"HipsTray.exe":      "火绒安全",
		"kxetray.exe":       "金山毒霸",
		"explorer.exe":      "",
		"douyin.exe":        "",
	}
	for exe, want := range cases {
		if got := securitySuiteDisplayName(exe); got != want {
			t.Fatalf("securitySuiteDisplayName(%q) = %q, want %q", exe, got, want)
		}
	}
}
