package netrelay

import (
	"encoding/json"
	"testing"
)

func TestMachineWindowsFollowScope(t *testing.T) {
	const first = "192.168.1.6:7890"
	const second = "192.168.1.20:8080"
	initial, ok := (machineProxy{winHTTPNamed, first, legacyTrayBypass}).known()
	if !ok {
		t.Fatal("legacy bypass not recognised")
	}
	g := followGrant{Owner: "owner", Original: initial, Applied: initial, Approved: []string{first}}
	if !g.valid() || g.target(first) != initial || g.target(second) != (machineSetting{}) || g.target("") != (machineSetting{}) {
		t.Fatal("scope")
	}
	if g.accepts(machineSetting{}) {
		t.Fatal("external reset permitted")
	}
	direct := machineSetting{}
	g.Pending = &direct
	data, _ := json.Marshal(g)
	var recovered followGrant
	if json.Unmarshal(data, &recovered) != nil || !recovered.valid() || !recovered.accepts(direct) || !recovered.accepts(initial) || recovered.accepts(machineSetting{first, "unrelated"}) {
		t.Fatal("pending rollback")
	}
	recovered.Approved = append(recovered.Approved, second)
	if !recovered.valid() || recovered.target(second) != (machineSetting{second, proxyBypassWindows()}) || recovered.Original != initial {
		t.Fatal("scope expansion")
	}
	for _, bad := range []string{"", "8.8.8.8:80", "127.0.0.1:7890", "192.168.1.6:48731", first + " /extra"} {
		g.Approved = []string{first, bad}
		if g.valid() {
			t.Fatal("unsafe target")
		}
	}
	for _, b := range []string{"*.corp", legacyTrayBypass + ";*.corp", "*"} {
		if _, ok := (machineProxy{winHTTPNamed, first, b}).known(); ok {
			t.Fatal("custom bypass")
		}
	}
}
func TestMachineWindowsOwnerEvent(t *testing.T) {
	if !machineInteractive(false) {
		t.Skip("no interactive console")
	}
	cfg := Config{Mode: "client", Host: "192.168.251.252", Port: 65412, System: true}
	m := &Manager{config: cfg, online: true, verification: "ok"}
	var sig FollowSignal
	defer sig.Publish(nil)
	addr := cfg.endpoint().String()
	sig.Publish(m)
	if sig.h == 0 || !followSelected(followSID(), addr) || followSelected("different-owner", addr) {
		t.Fatal("owner isolation")
	}
	m.frozen = true
	sig.Publish(m)
	if followSelected(followSID(), addr) {
		t.Fatal("stale request")
	}
}
