//go:build windows

package main

import (
	"testing"

	"lanremote/internal/diag"
)

func TestDesktopRestartPrompt(t *testing.T) {
	for _, tc := range []struct {
		report diag.ConsoleReport
		want   bool
	}{
		{diag.ConsoleReport{State: "replaced"}, true},
		{diag.ConsoleReport{State: "candidate", ImageVersion: "1.0.68.0"}, true},
		{diag.ConsoleReport{State: "candidate", ImageVersion: "1.0.69.0"}, false},
		{diag.ConsoleReport{State: "candidate", ImageVersion: "1.0.70.0"}, false},
		{diag.ConsoleReport{State: "multiple"}, false},
		{diag.ConsoleReport{State: "unknown-image"}, false},
		{diag.ConsoleReport{State: "replaced", RelayAdvertised: true}, false},
		{diag.ConsoleReport{State: "replaced", RelayStatusRead: true}, false},
	} {
		if needsDesktopRestart(&tc.report, "1.0.69") != tc.want {
			t.Errorf("unexpected decision for %+v", tc.report)
		}
	}
}
