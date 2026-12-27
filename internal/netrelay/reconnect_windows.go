package netrelay

import "bytes"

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
