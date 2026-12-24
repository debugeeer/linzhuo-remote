package capture

import (
	"context"
	"errors"
	"testing"
)

func TestRecoveryPreconditions(t *testing.T) {
	baseline := DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, WinStation: "Console", ConnectState: "active", DesktopName: "Default", WTSSessions: []string{"1:Console:active"}}
	if !headlessConsole(baseline) {
		t.Fatal("active console skipped")
	}
	lock := baseline
	lock.DesktopName = "Winlogon"
	lock.ConnectState = "connected"
	if !headlessConsole(lock) {
		t.Fatal("lock screen skipped")
	}
	for _, change := range []func(*DesktopDiag){
		func(d *DesktopDiag) { d.RemoteSession = true },
		func(d *DesktopDiag) { d.SessionID = 2 },
		func(d *DesktopDiag) { d.HasSessionIDs = false },
		func(d *DesktopDiag) { d.Disconnected = true },
		func(d *DesktopDiag) { d.WTSSessions = append(d.WTSSessions, "2:rdp:active") },
		func(d *DesktopDiag) { d.WTSSessions = nil },
		func(d *DesktopDiag) { d.DesktopName = "Unknown" },
		func(d *DesktopDiag) { d.ConnectState = "disconnected" },
	} {
		d := baseline
		change(&d)
		if headlessConsole(d) {
			t.Fatalf("unsafe console: %+v", d)
		}
	}
}

func TestRecoverySequence(t *testing.T) {
	failed := errors.New("blocked")
	for _, tc := range []struct {
		name     string
		affected bool
		topology uint32
		firstOK  bool
		blocked  string
		want     string
		success  bool
	}{
		{"healthy 616.56", true, 0, true, "", "idle mount ", true},
		{"healthy other GPU", false, 0, true, "", "mount ", true},
		{"other GPU error 31", false, 31, false, "", "mount close ", false},
		{"wrong error", true, 5, false, "", "idle mount close recover-vdd settle ", false},
		{"busy", true, 31, false, "idle", "idle ", false},
		{"fallback already used", true, 31, false, "consumed", "", false},
		{"monitor hotplug", true, 31, false, "hotplug", "idle mount close ", false},
		{"new compute task", true, 31, false, "new-task", "idle mount close idle recover-vdd settle ", false},
		{"already restarted", true, 31, false, "reset-nvidia", "idle mount close idle reset-nvidia recover-vdd settle ", false},
		{"persistent failure", true, 31, false, "retry", "idle mount close idle reset-nvidia settle mount close recover-vdd settle ", false},
		{"616.56 recovered", true, 31, false, "", "idle mount close idle reset-nvidia settle mount ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls string
			mounts := 0
			op := recoveryOps{
				canRecover: func() bool { return tc.blocked != "consumed" },
				eligible:   func() bool { return tc.blocked != "hotplug" || mounts == 0 },
				idle: func(context.Context) error {
					calls += "idle "
					if tc.blocked == "idle" || (tc.blocked == "new-task" && mounts == 1) {
						return failed
					}
					return nil
				},
				attach: func(context.Context, DisplayModeSpec) (*VirtualDisplayLease, error) {
					calls += "mount "
					mounts++
					return &VirtualDisplayLease{topologyError: tc.topology, Width: 2560, Height: 1440, Hz: 60}, nil
				},
				close: func(*VirtualDisplayLease) { calls += "close " },
				restart: func(_ context.Context, _ headlessHardware, kind string) error {
					calls += kind + " "
					if kind == tc.blocked {
						return failed
					}
					return nil
				},
				settle: func(context.Context) error { calls += "settle "; return nil },
				live:   func() bool { return tc.firstOK || mounts == 2 && tc.blocked != "retry" },
			}
			hw := headlessHardware{gpu: "gpu", vdd: "vdd", affected: tc.affected}
			lease, err := repairHeadless(t.Context(), hw, DisplayModeSpec{Width: 2560, Height: 1440, Hz: 60}, op)
			if calls != tc.want || (lease != nil) != tc.success || (err == nil) != tc.success {
				t.Fatalf("calls=%q success=%t error=%v", calls, lease != nil, err)
			}
		})
	}
}

func TestHeadlessWorkerDoesNotInterruptSession(t *testing.T) {
	a := &headlessAgent{ctx: t.Context(), gate: make(chan struct{}, 1)}
	if !a.tryHold() {
		t.Fatal("cannot reserve display")
	}
	if a.tryHold() {
		t.Fatal("double reservation")
	}
	a.release()
	if !a.tryHold() {
		t.Fatal("lost reservation")
	}
	a.release()

}
