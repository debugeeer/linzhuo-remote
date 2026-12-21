//go:build windows

package input

import (
	"errors"
	"os"
	"testing"
)

func TestProcessIntegrityComparisonAndUIPIAcceptedError(t *testing.T) {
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

	var err error = uipiAcceptedError{}
	if !errors.Is(err, ErrUIPIBlocked) {
		t.Fatal("expected uipiAcceptedError to unwrap to ErrUIPIBlocked")
	}
	var acc uipiAccepted
	if !errors.As(err, &acc) || !acc.uipiInputAccepted() {
		t.Fatal("expected uipiAcceptedError to mark button transition accepted")
	}
}
