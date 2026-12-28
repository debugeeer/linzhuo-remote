package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestCurtainNoImplicitPermission(t *testing.T) {
	p := accessTestProfile(t)
	s, _ := newRecoverySession()
	defer s.cancel()
	h := s.host
	h.options.policy = p
	h.options.remembered = rememberedDevices(t.TempDir())
	id := strings.Repeat("a", 64)
	if err := h.options.remembered.add(id); err != nil {
		t.Fatal(err)
	}
	s.curtainPrincipal = "owner"
	if s.curtainAllowed() {
		t.Fatal("owner link is not itself a screen permission")
	}
	p.report.CurtainFor = id
	if s.curtainAllowed() {
		t.Fatal("wrong device")
	}
	s.curtainPrincipal = ""
	if s.curtainAllowed() {
		t.Fatal("discovery is not consent")
	}
	s.curtainPrincipal = id
	if !s.curtainAllowed() {
		t.Fatal("paired and allowed device")
	}
	change := &AccessChange{AccessPolicy: p.report.AccessPolicy}
	if _, err := p.manage(change, h.options.remembered); err != nil || newPolicyStore(false).read().CurtainFor != id {
		t.Fatal("legacy save dropped setting", err)
	}
	h.active = s
	clear := ""
	change.CurtainFor = &clear
	report, err := h.managePolicy(change)
	if err != nil || !report.ActiveSession || s.curtainAllowed() || newPolicyStore(false).read().CurtainFor != "" {
		t.Fatalf("active session failed to clear curtain permission: report=%+v err=%v", report, err)
	}
	h.active = nil
	p.report.CurtainFor = id
	if _, err := h.managePolicy(&AccessChange{Revoke: id}); err != nil {
		t.Fatal(err)
	}
	if s.curtainAllowed() || newPolicyStore(false).read().CurtainFor != "" {
		t.Fatal("revocation did not clear permission")
	}
	if err := json.Unmarshal([]byte(`{"mode":"lan","service":false,"denyLogs":false,"denyFiles":false,"denyUpdates":false,"proxyPort":0,"curtainFor":null}`), change); err == nil {
		t.Fatal("accepted null")
	}
}

func TestCurtainLifecycle(t *testing.T) {
	for _, scenario := range []string{"owner-stop", "network", "physical", "timeout", "surface", "identity", "auth"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, _ := newRecoverySession()
				s.host.options.policy = &policyStore{report: AccessReport{CurtainFor: "owner"}}
				s.curtainPrincipal = "owner"
				s.observeConnection(webrtc.PeerConnectionStateConnected)
				s.observeSurface(true)
				c := &curtainSession{done: make(chan struct{}), confirm: make(chan struct{}, 1)}
				s.curtain.Store(c)
				var stopped func(string)
				var events []string
				valid, locked, removed := true, false, false
				platform := curtainPlatform{
					valid: func() bool { return valid },
					run: func(ctx context.Context, source string, ready func(int), interrupt func(string)) error {
						stopped = interrupt
						ready(2)
						<-ctx.Done()
						if !locked {
							t.Error("removed before lock request")
						}
						removed = true
						return nil
					},
					lock: func() error {
						if locked || s.ctx.Err() == nil {
							t.Error("lock must run exactly once on exit")
						}
						locked = true
						return nil
					},
				}
				go s.guardCurtain(c, platform, func(state, msg string, n int) { events = append(events, state) })
				synctest.Wait()
				if !s.curtainPending() || !c.awaiting.Load() || strings.Join(events, ",") != "starting,verify" {
					t.Fatal(events)
				}
				if scenario == "timeout" {
					time.Sleep(21 * time.Second)
				} else {
					c.awaiting.Store(false)
					c.confirm <- struct{}{}
					synctest.Wait()
					if !c.active.Load() || s.curtainPending() {
						t.Fatal("not active")
					}
					switch scenario {
					case "owner-stop":
						s.cancel()
					case "network":
						s.observeConnection(webrtc.PeerConnectionStateDisconnected)
					case "physical":
						stopped("现场中止")
					case "surface":
						s.observeSurface(false)
					case "identity":
						valid = false
						time.Sleep(time.Second)
					case "auth":
						s.host.options.policy.report.CurtainFor = ""
						time.Sleep(time.Second)
					}
				}
				synctest.Wait()
				select {
				case <-c.done:
				default:
					t.Fatal("did not finish")
				}
				if !locked || !removed || c.active.Load() || events[len(events)-1] != "ending" {
					t.Fatal(events)
				}
			})
		})
	}
}
