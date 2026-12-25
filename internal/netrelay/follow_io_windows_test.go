package netrelay

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// No HKLM handle and no subprocess. Exercise the service transaction, including
// the exact argument sequence and journal reload, against the PC2 baseline.
func TestMachineWindowsPC2Cycle(t *testing.T) {
	const eagle = "192.168.1.6:7890"
	const second = "192.168.1.20:8080"
	old := machineSetting{eagle, legacyTrayBypass}
	direct := machineSetting{}
	g := followGrant{Owner: "test", Original: old, Applied: old, Approved: []string{eagle}}
	var persisted []byte
	current := machineProxy{winHTTPNamed, eagle, legacyTrayBypass}
	var calls int
	io := followIO{
		read:   func() machineProxy { return current },
		policy: func() error { return nil },
		save:   func(s followGrant) error { var err error; persisted, err = json.Marshal(s); return err },
		run: func(args []string) error {
			var journal followGrant
			if json.Unmarshal(persisted, &journal) != nil || journal.Pending == nil {
				t.Fatal("no pending state before write")
			}
			calls++
			switch {
			case slices.Equal(args, []string{"winhttp", "reset", "proxy"}):
				current = machineProxy{access: winHTTPDirect}
			case slices.Equal(args, []string{"winhttp", "set", "proxy", "proxy-server=" + eagle, "bypass-list=" + legacyTrayBypass}):
				current = machineProxy{winHTTPNamed, eagle, legacyTrayBypass}
			case slices.Equal(args, []string{"winhttp", "set", "proxy", "proxy-server=" + second, "bypass-list=" + proxyBypassWindows()}):
				current = machineProxy{winHTTPNamed, second, proxyBypassWindows()}
			default:
				t.Fatal("unexpected command")
			}
			return nil
		}}
	check := func(label string, want machineSetting, count int) {
		t.Helper()
		if err := applyFollow(&g, want, io); err != nil {
			t.Fatal(label, err)
		}
		g = followGrant{}
		if json.Unmarshal(persisted, &g) != nil || !g.valid() || g.Pending != nil || g.Applied != want || g.Original != old || calls != count {
			t.Fatal(label, "unexpected journal or command count")
		}
		if actual, ok := current.known(); !ok || actual != want {
			t.Fatal(label, "readback")
		}
		t.Log(label, "OK")
	}
	check("adopt existing without rewriting", g.target(eagle), 0)
	check("manual disconnect", g.target(""), 1)
	check("reconnect with original exceptions", g.target(eagle), 2)
	if applyFollow(&g, machineSetting{second, proxyBypassWindows()}, io) != machineInvalid || calls != 2 {
		t.Fatal("unapproved target")
	}
	check("unapproved host leaves system direct", g.target(second), 3)
	g.Approved = append(g.Approved, second)
	check("approved switch", g.target(second), 4)
	check("restore original", g.Original, 5)
	current = machineProxy{winHTTPNamed, second, proxyBypassWindows()}
	if applyFollow(&g, direct, io) != machineChanged || !g.Blocked || calls != 5 {
		t.Fatal("external edit overwritten")
	}
}

func TestMachineWindowsFollowFailures(t *testing.T) {
	const addr = "192.168.1.6:7890"
	for _, fault := range []string{"save", "policy", "race", "command", "readback"} {
		t.Run(fault, func(t *testing.T) {
			g := followGrant{Owner: "test", Approved: []string{addr}}
			var reads, writes int
			io := followIO{
				read: func() machineProxy {
					reads++
					if fault == "race" && reads > 1 {
						return machineProxy{winHTTPNamed, addr, proxyBypassWindows()}
					}
					return machineProxy{access: winHTTPDirect}
				},
				policy: func() error {
					if fault == "policy" {
						return machinePolicy
					}
					return nil
				},
				save: func(followGrant) error {
					if fault == "save" {
						return errors.New("disk unavailable")
					}
					return nil
				},
				run: func([]string) error {
					writes++
					if fault == "command" {
						return errors.New("denied")
					}
					return nil
				},
			}
			want := 0
			if fault == "readback" || fault == "command" {
				want = 1
			}
			if applyFollow(&g, g.target(addr), io) == nil || writes != want || g.Applied.Address != "" {
				t.Fatal("unexpected success or mutation")
			}
			if (fault == "race" || want == 1) && !g.Blocked {
				t.Fatal("failed to block")
			}
		})
	}
}
