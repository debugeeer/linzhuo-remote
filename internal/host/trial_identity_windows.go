//go:build relaytrial

package host

import (
	"crypto/tls"
	"os"
	"path/filepath"
)

// Use only this profile's existing controller identity. The server still
// requires an explicit remembered-device grant for this public key.
func TrialClientCertificate(req *tls.CertificateRequestInfo) (*tls.Certificate, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "Linzhuo", "discovery.key")); err != nil {
		return nil, err
	}
	return discoveryClientCertificate(req)
}
