package netrelay

import (
	"context"
	"errors"
	"time"

	"lanremote/internal/discovery"
)

// Compare only the desktop entries. An environment override does not
// establish ownership of the original desktop proxy.
func (p *SystemProxy) systemSource() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.journal == nil || p.suspended {
		return ""
	}
	if p.journal.Adopted {
		return "adopted"
	}
	changed := false
	for _, e := range p.journal.Entries {
		if e.Key == "wininet" {
			changed = e.Before != e.After
			break
		}
		if e.Key != "environment.d" && e.Before != e.After {
			changed = true
		}
	}
	if changed {
		return "managed"
	}
	return "existing"
}

func (m *Manager) clearVerification() {
	m.verification, m.verifiedAt, m.verificationError = "", 0, ""
}

func (m *Manager) recordVerification(err error) {
	m.verifiedAt = time.Now().UnixMilli()
	if err != nil {
		m.verification, m.verificationError = "failed", err.Error()
		return
	}
	m.verification, m.verificationError = "ok", ""
}

// Verify never changes system configuration. Check the desktop user's actual
// settings before and after a certificate-validated CONNECT to the selected
// LAN endpoint. No fallback to the default route or a different proxy.
func (m *Manager) Verify(ctx context.Context, devices []discovery.Device, nets []Network) error {
	if !m.Active() || m.frozen || m.suspended {
		return errors.New("当前未接入可验证的网络出口，请先检查接管状态")
	}
	ep := m.config.endpoint()
	n, ok := directNetwork(ep.Addr(), nets)
	if !ok || n.ID != m.config.Network || !matchesDevice(m.config, LANDevices(devices, nets), false) {
		m.clearVerification()
		return errors.New("网络或主机地址已变化，请重新选择")
	}
	err := m.proxy.Check()
	if err == nil {
		start := time.Now()
		probeErr := m.probe(ctx, ep, n.Address, true)
		elapsed := time.Since(start)
		if ctx.Err() != nil {
			m.clearVerification()
			return ctx.Err()
		}
		current, same := directNetwork(ep.Addr(), m.networks())
		if !same || current.ID != n.ID || current.Address != n.Address {
			m.clearVerification()
			return errors.New("本机网络已变化，请重新选择")
		}
		err = m.proxy.Check()
		if err == nil {
			m.recordVerification(probeErr)
			if probeErr == nil {
				m.online, m.latency, m.problem, m.failures = true, max(int64(1), elapsed.Milliseconds()), "", 0
				m.portCheckedAt = m.verifiedAt
			}
			return nil
		}
	}
	// Preserve an external edit until the user explicitly chooses a new
	// takeover or disconnect. A read-only verification must never restore it.
	m.recordVerification(err)
	m.rememberProxyChange(err)
	m.online, m.frozen, m.changed, m.problem = false, true, errors.Is(err, errProxyChanged), err.Error()
	return nil
}
