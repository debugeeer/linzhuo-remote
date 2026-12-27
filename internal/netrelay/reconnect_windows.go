package netrelay

import "bytes"

// CanResumeUpgrade is read-only. The desktop that owns the lease still
// restores its settings during normal shutdown. Startup must independently
// validate the same authorization and baseline before applying anything.
func CanResumeUpgrade(dir string, c Config) bool {
	if c.Mode != "client" || !c.System || !c.AutoReconnect || c.Validate() != nil || c.endpoint() != CurrentLANProxy() {
		return false
	}
	network, ok := directNetwork(c.endpoint().Addr(), Networks())
	if !ok || c.Network != network.ID {
		return false
	}
	p := NewSystemProxy(dir)
	if p.load() != nil || p.journal == nil || p.journal.Version != 2 || p.journal.Request.Address != c.endpoint().String() {
		return false
	}
	return p.checkGrant(c, p.journal.Entries) == nil && p.Check() == nil
}

// Existing Windows grants use DPAPI and already bind the expected baseline.
// Keep them readable across upgrades. Check the envelope before probing.
func (m *Manager) validStartupTarget(c Config) bool {
	original, err := unprotectProxy([]byte(c.ReconnectGrant))
	return err == nil && len(original) == 32
}

func (*SystemProxy) sealGrant(c Config, entries []proxyEntry) (string, error) {
	digest := grantDigest(c, entries)
	data, err := protectProxy(digest[:])
	return string(data), err
}

func (*SystemProxy) verifyGrant(c Config, entries []proxyEntry) error {
	original, err := unprotectProxy([]byte(c.ReconnectGrant))
	now := grantDigest(c, entries)
	if err != nil || !bytes.Equal(original, now[:]) {
		return ErrReconnectChanged
	}
	return nil
}
