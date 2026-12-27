package host

import "testing"

func TestDisconnectLockUser(t *testing.T) {
	if !matchesLockUser(`PC\Owner`, "pc", "owner") ||
		matchesLockUser(`PC\Admin`, "PC", "Owner") ||
		matchesLockUser(`PC\Owner`, "OTHER", "Owner") ||
		matchesLockUser(`\Owner`, "", "Owner") ||
		matchesLockUser(`PC\`, "PC", "") {
		t.Fatal("a secondary login must not lock the console owner's session")
	}
}
