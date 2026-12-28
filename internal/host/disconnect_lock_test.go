package host

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestDisconnectLockLifecycle(t *testing.T) {
	for _, reason := range []string{"disabled", "negotiation", "local", "failed", "timeout", "stale"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, device := newRecoverySession()
				s.done = make(chan struct{})
				s.host.active = s
				s.host.options.serviceMode = true
				s.host.options.policy = &policyStore{report: AccessReport{LockOnDisconnect: reason != "disabled"}}
				calls := 0
				bind := func(service bool) (func() error, error) {
					if !service || reason == "disabled" {
						t.Fatal("unexpected lock binding")
					}
					return func() error {
						if s.ctx.Err() == nil || device.held || s.host.active != s {
							t.Fatal("lock must run after input release while the slot is reserved")
						}
						calls++
						return nil
					}, nil
				}
				if reason != "negotiation" {
					s.observeConnection(webrtc.PeerConnectionStateConnected)
					s.armDisconnectLock(bind)
				}
				switch reason {
				case "timeout":
					s.observeConnection(webrtc.PeerConnectionStateDisconnected)
					time.Sleep(connectionRecoveryGrace / 2)
					s.observeConnection(webrtc.PeerConnectionStateConnected)
					time.Sleep(connectionRecoveryGrace)
					synctest.Wait()
					if s.ctx.Err() != nil || calls != 0 {
						t.Fatal("temporary loss must not lock")
					}
					s.observeConnection(webrtc.PeerConnectionStateDisconnected)
					time.Sleep(connectionRecoveryGrace)
					synctest.Wait()
					if s.ctx.Err() == nil {
						t.Fatal("expected timeout")
					}
				case "failed":
					s.observeConnection(webrtc.PeerConnectionStateFailed)
				case "stale":
					s.host.active = &session{}
					s.cancel()
					s.lockAfterDisconnect()
					if calls != 0 {
						t.Fatal("stale session locked the new one")
					}
					return
				default:
					s.cancel()
				}
				device.held = true
				s.close()
				s.armDisconnectLock(bind)
				s.lockAfterDisconnect()
				want := 1
				if reason == "negotiation" || reason == "disabled" {
					want = 0
				}
				if calls != want {
					t.Fatalf("lock calls %d want %d", calls, want)
				}
			})
		})
	}
}

func TestDisconnectLockPolicy(t *testing.T) {
	p := accessTestProfile(t)
	report, err := p.manage(nil, "")
	if err != nil || report.LockOnDisconnect {
		t.Fatal("lock must default off")
	}
	const prefix = `{"mode":"lan","denyLogs":false,"denyUpdates":false,"denyFiles":false,"service":false,"proxyPort":0`
	var change AccessChange
	for _, bad := range []string{`null`, `"true"`, `true,"lockOnDisconnect":false`} {
		if json.Unmarshal([]byte(prefix+`,"lockOnDisconnect":`+bad+"}"), &change) == nil {
			t.Fatal("accepted invalid lock setting", bad)
		}
	}
	if err := json.Unmarshal([]byte(prefix+`,"lockOnDisconnect":true}`), &change); err != nil {
		t.Fatal(err)
	}
	_, err = p.manage(&change, "")
	if !report.CanLock {
		if err == nil {
			t.Fatal("unsupported host accepted lock setting")
		}
		return
	}
	if err != nil || !newPolicyStore(false).read().LockOnDisconnect {
		t.Fatal("failed to persist preference", err)
	}
	if json.Unmarshal([]byte(prefix+"}"), &change) != nil || change.LockOnDisconnect != nil {
		t.Fatal("legacy policy rejected")
	}
	if _, err := p.manage(&change, ""); err != nil || !newPolicyStore(false).read().LockOnDisconnect {
		t.Fatal("legacy save cleared lock preference", err)
	}
	change.LockOnDisconnect = new(bool)
	if _, err := p.manage(&change, ""); err != nil || newPolicyStore(false).read().LockOnDisconnect {
		t.Fatal("explicit opt-out lost", err)
	}
}

func TestDisconnectLockLivePolicyChange(t *testing.T) {
	t.Run("disable during active session skips lock", func(t *testing.T) {
		s, _ := newRecoverySession()
		s.done = make(chan struct{})
		s.host.active = s
		s.host.options.policy = &policyStore{report: AccessReport{LockOnDisconnect: true}}
		calls := 0
		s.controlArmed.Store(true)
		s.armDisconnectLock(func(bool) (func() error, error) {
			return func() error { calls++; return nil }, nil
		})
		s.host.options.policy.report.LockOnDisconnect = false
		s.syncDisconnectLock(func(bool) (func() error, error) {
			t.Fatal("unexpected bind when lock disabled")
			return nil, nil
		})
		s.cancel()
		s.close()
		if calls != 0 {
			t.Fatalf("lock called %d times after disabling mid-session", calls)
		}
	})

	t.Run("enable during active session arms lock after control channel open", func(t *testing.T) {
		s, _ := newRecoverySession()
		s.done = make(chan struct{})
		s.host.active = s
		s.host.options.policy = &policyStore{report: AccessReport{LockOnDisconnect: false}}
		calls := 0
		bind := func(bool) (func() error, error) {
			return func() error { calls++; return nil }, nil
		}
		// Before control channel opens, enabling lock must not arm prematurely.
		s.host.options.policy.report.LockOnDisconnect = true
		s.syncDisconnectLock(bind)
		if s.lockOnEnd != nil {
			t.Fatal("armed before control channel opened")
		}
		// Once control channel is open, syncing policy arms disconnect lock.
		s.controlArmed.Store(true)
		s.syncDisconnectLock(bind)
		s.cancel()
		s.close()
		if calls != 1 {
			t.Fatalf("lock called %d times, want 1", calls)
		}
	})
}
