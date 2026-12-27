//go:build linux || darwin

package netrelay

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// A grant is not just a checksum of the user's editable preferences. Only
// manual connection while holding the proxy lease may create the local key.
// Do not accept keys through links, inherited from another user, or in a
// directory another account can modify.
func (p *SystemProxy) grantKey(create bool) ([]byte, error) {
	info, err := os.Lstat(p.dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 || !ownedByUser(info) {
		return nil, errProxySnapshot
	}
	path := filepath.Join(p.dir, "netrelay-reconnect.key")
	if create {
		// O_EXCL protects existing keys, including unexpected files or links.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			var key [32]byte
			rand.Read(key[:])
			_, err = f.Write(key[:])
			if err == nil {
				err = f.Sync()
			}
			if closeErr := f.Close(); err != nil || closeErr != nil {
				_ = os.Remove(path)
				return nil, errProxySnapshot
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, errProxySnapshot
		}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errProxySnapshot
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || !ownedByUser(info) || info.Size() != 32 {
		return nil, errProxySnapshot
	}
	var key [32]byte
	if _, err := io.ReadFull(f, key[:]); err != nil {
		return nil, errProxySnapshot
	}
	return key[:], nil
}

func ownedByUser(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid())
}

// The first MAC authorizes the probe target and its network, the second
// authorizes the exact native settings read again under the proxy lease.
func grantMAC(key []byte, c Config, entries []proxyEntry) []byte {
	digest := grantDigest(c, entries)
	mac := hmac.New(sha256.New, key)
	mac.Write(digest[:])
	return mac.Sum(nil)
}

func (p *SystemProxy) sealGrant(c Config, entries []proxyEntry) (string, error) {
	key, err := p.grantKey(true)
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(append(grantMAC(key, c, nil), grantMAC(key, c, entries)...)), nil
}

func (p *SystemProxy) verifyGrant(c Config, entries []proxyEntry) error {
	raw, err := base64.RawStdEncoding.Strict().DecodeString(c.ReconnectGrant)
	if err != nil || len(raw) != 2*sha256.Size {
		return ErrReconnectChanged
	}
	key, err := p.grantKey(false)
	if err != nil || !hmac.Equal(raw[:sha256.Size], grantMAC(key, c, nil)) ||
		(entries != nil && !hmac.Equal(raw[sha256.Size:], grantMAC(key, c, entries))) {
		return ErrReconnectChanged
	}
	return nil
}

func (m *Manager) validStartupTarget(c Config) bool {
	p, ok := m.proxy.(*SystemProxy)
	return ok && p.checkGrant(c, nil) == nil
}
