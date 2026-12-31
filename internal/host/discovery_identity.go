package host

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// The TLS 1.3 handshake checks the client's CertificateVerify signature.
// Trust the public key rather than mutable certificate fields or the LAN address.
func requestDeviceFingerprint(r *http.Request) string {
	if r.TLS == nil || !r.TLS.HandshakeComplete || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	spki := r.TLS.PeerCertificates[0].RawSubjectPublicKeyInfo
	if len(spki) == 0 {
		return ""
	}
	sum := sha256.Sum256(spki)
	return hex.EncodeToString(sum[:])
}

// ClientCertificate returns the local device's persistent discovery/controller
// TLS client certificate for mutually authenticated LAN requests.
func ClientCertificate(request *tls.CertificateRequestInfo) (*tls.Certificate, error) {
	return discoveryClientCertificate(request)
}

// Called only when a pinned nearby host asks for a client certificate. If
// this profile cannot save or read its identity, fall back to local approval.
func discoveryClientCertificate(request *tls.CertificateRequestInfo) (*tls.Certificate, error) {
	dir, err := os.UserConfigDir()
	if runtime.GOOS == "windows" {
		dir, err = os.UserCacheDir() // LocalAppData, outside the roaming profile
	}
	if err == nil {
		var cert *tls.Certificate
		cert, err = loadDiscoveryCertificate(filepath.Join(dir, "Linzhuo", "discovery.key"))
		if err == nil {
			if request.SupportsCertificate(cert) == nil {
				return cert, nil
			}
			return &tls.Certificate{}, nil
		}
	}
	log.Printf("[viewer] 无法加载本机连接身份，无法复用记住设备的授权：%v", err)
	return &tls.Certificate{}, nil
}

func loadDiscoveryCertificate(path string) (*tls.Certificate, error) {
	seed, err := readDiscoverySeed(path)
	if errors.Is(err, os.ErrNotExist) {
		seed, err = createDiscoverySeed(path)
	}
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid discovery identity")
	}
	key := ed25519.NewKeyFromSeed(seed)
	now := time.Now()
	template := &x509.Certificate{
		NotBefore:   now.Add(-time.Hour),
		NotAfter:    now.AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func readDiscoverySeed(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 ||
		(runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("invalid discovery key file or permissions")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) > 8192 {
		return nil, errors.New("invalid discovery key size")
	}
	return protectDiscoverySeed(raw, false)
}

func createDiscoverySeed(path string) ([]byte, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	raw, err := protectDiscoverySeed(seed, true)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".discovery-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// Publish only complete files. A simultaneous first launch that wins this
	// race owns the identity, even when it belongs to another process.
	if err := os.Link(f.Name(), path); errors.Is(err, os.ErrExist) {
		return readDiscoverySeed(path)
	} else if err != nil {
		return nil, fmt.Errorf("persist discovery identity: %w", err)
	}
	return seed, nil
}
