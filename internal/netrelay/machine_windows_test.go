package netrelay

import (
	"errors"
	"slices"
	"testing"
)

func TestMachineWindowsStateAndPlan(t *testing.T) {
	const target = "192.168.1.6:7890"
	bypass := proxyBypassWindows()
	for _, tc := range []struct {
		value machineProxy
		state string
	}{
		{machineProxy{}, "unavailable"},
		{machineProxy{access: 4}, "unavailable"},
		{machineProxy{access: winHTTPDirect}, "direct"},
		{machineProxy{winHTTPDirect, "", "custom"}, "other"},
		{machineProxy{winHTTPDirect, target, ""}, "other"},
		{machineProxy{winHTTPNamed, target, ""}, "matching"},
		{machineProxy{winHTTPNamed, target, bypass}, "matching"},
		{machineProxy{winHTTPNamed, target, "*.private"}, "other"},
		{machineProxy{winHTTPNamed, "192.168.1.9:7890", ""}, "other"},
		{machineProxy{winHTTPNamed, "user:secret@" + target, ""}, "other"},
		{machineProxy{winHTTPNamed, "http=" + target + ";https=" + target, ""}, "other"},
	} {
		state, endpoint := tc.value.status(target)
		if state != tc.state || (state == "matching" && endpoint != target) || (state != "matching" && endpoint != "") {
			t.Errorf("unexpected status for %s", tc.state)
		}
		for _, action := range []string{"sync", "clear", "reset", ""} {
			var want []string
			if tc.state == "direct" && action == "sync" {
				want = []string{"winhttp", "set", "proxy", "proxy-server=" + target, "bypass-list=" + bypass}
			}
			if tc.state == "matching" && action == "clear" {
				want = []string{"winhttp", "reset", "proxy"}
			}
			got, err := tc.value.plan(action, target)
			if !slices.Equal(got, want) || (err == nil) != (want != nil) {
				t.Errorf("invalid decision for %s in %s", action, tc.state)
			}
		}
	}
}

func TestMachineWindowsRejectMalformedTarget(t *testing.T) {
	for _, target := range []string{"", "127.0.0.1:7890", "8.8.8.8:443", "[::1]:7890", "[fd00::1]:7890",
		"10.0.0.2:48731", "10.0.0.2:00080", "172.32.0.1:7890", "10.0.0.2:0", "10.0.0.2:65536",
		"10.0.0.2:7890\x00", "10.0.0.2:7890 & whoami", "10.0.0.2:7890\nreset", "http://10.0.0.2:7890"} {
		named := machineProxy{winHTTPNamed, target, ""}
		if state, endpoint := named.status(target); state == "matching" || endpoint != "" {
			t.Error("untrusted endpoint disclosed")
		}
		if _, err := named.plan("clear", target); err != machineInvalid {
			t.Error("invalid reset endpoint accepted")
		}
		if _, err := (machineProxy{access: winHTTPDirect}).plan("sync", target); err != machineInvalid {
			t.Error("invalid sync endpoint accepted")
		}
	}
}

func TestMachineWindowsHelperResult(t *testing.T) {
	if MachineProxyExitCode(nil) != 0 || MachineProxyExitCode(errors.New("internal")) != 1 {
		t.Fatal("invalid helper exit code")
	}
	for _, code := range []machineResult{machineCanceled, machineChanged, machineIdentity, machinePolicy, machineInstall, machineInvalid, machineUnreadable} {
		if MachineProxyExitCode(code) != int(code) {
			t.Fatal("lost helper result category")
		}
	}
}
