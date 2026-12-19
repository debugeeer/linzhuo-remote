// Package update verifies packaged Linzhuo releases and downloads signed executables.
package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lanremote/internal/pairing"
)

var (
	// BuildVersion and PublicKey are provided at build time for published releases.
	BuildVersion = "0.0.0-dev"
	// BuildID identifies a local trial without changing semantic version ordering.
	BuildID            string
	ManifestURL        = "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64.json"
	ServiceManifestURL = "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64-service.json"
	PublicKey          string
)

const (
	maxManifestBytes   = 32 * 1024
	maxExecutableBytes = 128 * 1024 * 1024
	manifestTimeout    = 8 * time.Second
	downloadTimeout    = 20 * time.Minute
	downloadIdleLimit  = 35 * time.Second
)

// ErrDownloadStalled means the connection stopped producing data during a download.
var ErrDownloadStalled = errors.New("no data received from the update server")

type DownloadPhase string

const (
	DownloadTransferring DownloadPhase = "downloading"
	DownloadVerifying    DownloadPhase = "verifying"
)

// DownloadProgress reports bytes received against the size in the signed manifest.
type DownloadProgress struct {
	Phase    DownloadPhase
	Received int64
	Total    int64
}

type version [3]uint64

type manifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Notes   string `json:"notes,omitempty"`
}

type envelope struct {
	Manifest  json.RawMessage `json:"manifest"`
	Signature string          `json:"signature"`
}

// Client checks the configured release endpoint without following redirects.
type Client struct {
	manifestURL     *url.URL
	downloadsPrefix string
	channel         string
	allowLocalHTTP  bool
	key             ed25519.PublicKey
	current         version
	http            *http.Client
	downloadIdle    time.Duration
}

// Release holds metadata that has passed signature and origin validation.
type Release struct {
	version  version
	assetURL *url.URL
	size     int64
	digest   [sha256.Size]byte
	notes    string
	envelope []byte
}

func defaultManifestURL() string {
	if runtime.GOOS == "darwin" {
		return "https://yl.zj-ai.cn/linzhuo/updates/darwin-universal.json"
	}
	if runtime.GOOS == "windows" && runtime.GOARCH == "386" {
		return "https://yl.zj-ai.cn/linzhuo/updates/windows-386.json"
	}
	return "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64.json"
}

func defaultServiceManifestURL() string {
	if runtime.GOOS == "windows" && runtime.GOARCH == "386" {
		return "https://yl.zj-ai.cn/linzhuo/updates/windows-386-service.json"
	}
	return "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64-service.json"
}

func NewClient() (*Client, error) {
	return NewClientForChannel(LoadChannel())
}

// NewClientForChannel creates a desktop update client for the requested channel
// ("stable" or "beta").
func NewClientForChannel(channel string) (*Client, error) {
	u := ManifestURL
	if u == "" || ((runtime.GOOS == "darwin" || runtime.GOARCH == "386") && u == "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64.json") {
		u = defaultManifestURL()
	}
	return newClient(BuildVersion, ChannelManifestURL(u, channel), PublicKey, nil)
}

// NewServiceClient creates an update client targeting the direct signed
// Linzhuo.exe binary manifest used by LinzhuoService for unattended upgrades
// without invoking the interactive/Inno Setup wrapper.
func NewServiceClient() (*Client, error) {
	return NewServiceClientForChannel(LoadServiceChannel())
}

// NewServiceClientForChannel creates a service update client for the requested
// channel ("stable" or "beta").
func NewServiceClientForChannel(channel string) (*Client, error) {
	u := ServiceManifestURL
	if u == "" || (runtime.GOARCH == "386" && u == "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64-service.json") {
		u = defaultServiceManifestURL()
	}
	return newClient(BuildVersion, ChannelManifestURL(u, channel), PublicKey, nil)
}

// NewLocalClient creates an update client for an opt-in LAN test server
// serving Ed25519-signed manifests from a private IP address.
func NewLocalClient(manifestURL string) (*Client, error) {
	return newLocalClient(BuildVersion, manifestURL, PublicKey, nil)
}

func newLocalClient(current, manifestURL, publicKey string, transport http.RoundTripper) (*Client, error) {
	version, err := parseVersion(current)
	if err != nil {
		return nil, fmt.Errorf("invalid updater build version: %w", err)
	}
	location, err := parseLocalURL(manifestURL)
	if err != nil {
		return nil, err
	}
	updatesDir := path.Dir(location.Path)
	if path.Base(updatesDir) == ChannelBeta && path.Base(path.Dir(updatesDir)) == "updates" {
		updatesDir = path.Dir(updatesDir)
	}
	if path.Base(updatesDir) != "updates" {
		return nil, errors.New("invalid LAN update manifest location")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("missing or invalid Ed25519 update verification key")
	}
	return &Client{
		manifestURL:     location,
		downloadsPrefix: path.Join(path.Dir(updatesDir), "downloads") + "/",
		channel:         ChannelBeta,
		allowLocalHTTP:  true,
		key:             ed25519.PublicKey(key),
		current:         version,
		downloadIdle:    downloadIdleLimit,
		http: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("update redirects are not allowed")
			},
		},
	}, nil
}

// IsNewerVersion reports whether candidate is strictly newer than current (X.Y.Z).
func IsNewerVersion(candidate, current string) bool {
	cVer, err1 := parseVersion(candidate)
	curVer, err2 := parseVersion(current)
	if err1 != nil || err2 != nil {
		return false
	}
	return cVer.newerThan(curVer)
}

func newClient(current, manifestURL, publicKey string, transport http.RoundTripper) (*Client, error) {
	version, err := parseVersion(current)
	if err != nil {
		return nil, fmt.Errorf("invalid updater build version: %w", err)
	}
	location, err := parseHTTPS(manifestURL)
	if err != nil {
		return nil, errors.New("invalid HTTPS update manifest location")
	}
	updatesDir := path.Dir(location.Path)
	channel := ChannelStable
	if path.Base(updatesDir) == ChannelBeta && path.Base(path.Dir(updatesDir)) == "updates" {
		channel = ChannelBeta
		updatesDir = path.Dir(updatesDir)
	}
	if path.Base(updatesDir) != "updates" {
		return nil, errors.New("invalid HTTPS update manifest location")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("missing or invalid Ed25519 update verification key")
	}
	return &Client{
		manifestURL:     location,
		downloadsPrefix: path.Join(path.Dir(updatesDir), "downloads") + "/",
		channel:         channel,
		key:             ed25519.PublicKey(key),
		current:         version,
		downloadIdle:    downloadIdleLimit,
		http: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("update redirects are not allowed")
			},
		},
	}, nil
}

func (c *Client) Version() string { return c.current.String() }

func (c *Client) Channel() string {
	if c == nil || c.channel == "" {
		return ChannelStable
	}
	return c.channel
}

func (r *Release) Version() string { return r.version.String() }

func (r *Release) Size() int64 { return r.size }

func (r *Release) Notes() string { return r.notes }

func (r *Release) AssetName() string {
	if r.assetURL == nil {
		return ""
	}
	return path.Base(r.assetURL.Path)
}

// Check returns the newest verified release only when it is newer than this build.
func (c *Client) Check(ctx context.Context) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	response, err := c.get(ctx, c.manifestURL)
	if err != nil {
		// When the opt-in beta channel has no online manifest yet (HTTP 404),
		// fall back to the stable manifest instead of surfacing a 404 error.
		if c.channel == ChannelBeta && !c.allowLocalHTTP && errors.Is(err, errHTTPNotFound) {
			stableURL, parseErr := parseHTTPS(ChannelManifestURL(c.manifestURL.String(), ChannelStable))
			if parseErr == nil {
				response, err = c.get(ctx, stableURL)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	defer response.Close()
	data, err := io.ReadAll(io.LimitReader(response, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read update manifest: %w", err)
	}
	release, err := c.verify(data)
	if err != nil {
		return nil, err
	}
	if !release.version.newerThan(c.current) {
		return nil, nil
	}
	return release, nil
}

func (c *Client) verify(data []byte) (*Release, error) {
	if len(data) > maxManifestBytes {
		return nil, errors.New("update manifest exceeded the size limit")
	}
	var signed envelope
	if err := decodeJSON(data, &signed); err != nil {
		return nil, fmt.Errorf("decode update envelope: %w", err)
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(signed.Signature)
	if err != nil || !ed25519.Verify(c.key, signed.Manifest, sig) {
		return nil, errors.New("invalid update manifest signature")
	}
	var metadata manifest
	if err := decodeJSON(signed.Manifest, &metadata); err != nil {
		return nil, fmt.Errorf("decode signed update manifest: %w", err)
	}
	next, err := parseVersion(metadata.Version)
	if err != nil {
		return nil, err
	}
	var asset *url.URL
	if c.allowLocalHTTP {
		asset, err = parseLocalURL(metadata.URL)
	} else {
		asset, err = parseHTTPS(metadata.URL)
	}
	if err != nil || asset.Scheme != c.manifestURL.Scheme || !strings.EqualFold(c.manifestURL.Host, asset.Host) ||
		!strings.HasPrefix(asset.Path, c.downloadsPrefix) ||
		(!strings.HasSuffix(asset.Path, ".exe") && !strings.HasSuffix(asset.Path, ".zip")) {
		return nil, errors.New("signed update executable is outside the configured download location")
	}
	if metadata.Size <= 0 || metadata.Size > maxExecutableBytes {
		return nil, errors.New("invalid update executable size")
	}
	var digest [sha256.Size]byte
	if len(metadata.SHA256) != hex.EncodedLen(len(digest)) {
		return nil, errors.New("invalid signed update executable SHA-256")
	}
	if count, err := hex.Decode(digest[:], []byte(metadata.SHA256)); err != nil || count != len(digest) {
		return nil, errors.New("invalid signed update executable SHA-256")
	}
	return &Release{
		version:  next,
		assetURL: asset,
		size:     metadata.Size,
		digest:   digest,
		notes:    strings.TrimSpace(metadata.Notes),
		envelope: bytes.Clone(data),
	}, nil
}

func (c *Client) download(ctx context.Context, release *Release, destination io.Writer, progress func(DownloadProgress)) error {
	// Re-verify the envelope with this client's key and origin before downloading.
	verified, err := c.verify(release.envelope)
	if err != nil {
		return err
	}
	if !verified.version.newerThan(c.current) {
		return errors.New("update executable is not a newer version")
	}
	ctx, deadline := context.WithTimeout(ctx, downloadTimeout)
	defer deadline()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(c.downloadIdle, func() { cancel(ErrDownloadStalled) })
	defer idle.Stop()
	response, err := c.get(ctx, verified.assetURL)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	}
	defer response.Close()
	idle.Reset(c.downloadIdle)

	report := func(phase DownloadPhase, received int64) {
		if progress != nil {
			progress(DownloadProgress{Phase: phase, Received: min(received, verified.size), Total: verified.size})
		}
	}
	report(DownloadTransferring, 0)
	source := &downloadReader{Reader: response, onRead: func(received int64) {
		idle.Reset(c.downloadIdle)
		report(DownloadTransferring, received)
	}}
	err = verified.copyAndVerify(destination, source, func() {
		idle.Stop()
		report(DownloadVerifying, verified.size)
	})
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
	}
	return err
}

type downloadReader struct {
	io.Reader
	onRead func(received int64)
	read   int64
}

func (r *downloadReader) Read(buffer []byte) (int, error) {
	n, err := r.Reader.Read(buffer)
	if n > 0 {
		r.read += int64(n)
		r.onRead(r.read)
	}
	return n, err
}

func (r *Release) copyAndVerify(destination io.Writer, input io.Reader, beforeVerify func()) error {
	checksum := sha256.New()
	n, err := io.Copy(io.MultiWriter(destination, checksum), io.LimitReader(input, r.size+1))
	if err != nil {
		return fmt.Errorf("read update executable: %w", err)
	}
	if n != r.size {
		return errors.New("update executable length does not match the signed manifest")
	}
	if beforeVerify != nil {
		beforeVerify()
	}
	if !bytes.Equal(checksum.Sum(nil), r.digest[:]) {
		return errors.New("update executable SHA-256 does not match the signed manifest")
	}
	return nil
}

var errHTTPNotFound = errors.New("HTTP 404")

func (c *Client) get(ctx context.Context, address *url.URL) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("request update server: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("update server returned %w", errHTTPNotFound)
		}
		return nil, fmt.Errorf("update server returned HTTP %d", response.StatusCode)
	}
	return response.Body, nil
}

func parseHTTPS(raw string) (*url.URL, error) {
	location, err := url.Parse(raw)
	if err != nil || location.Scheme != "https" || location.Hostname() == "" || location.User != nil ||
		location.Fragment != "" || location.Opaque != "" || location.RawQuery != "" || location.ForceQuery ||
		location.Path != path.Clean(location.Path) || strings.Contains(location.Path, "\\") || location.RawPath != "" {
		return nil, errors.New("update location must be an unambiguous HTTPS URL")
	}
	return location, nil
}

func parseLocalURL(raw string) (*url.URL, error) {
	location, err := url.Parse(raw)
	if err != nil || (location.Scheme != "http" && location.Scheme != "https") || location.Hostname() == "" || location.User != nil ||
		location.Fragment != "" || location.Opaque != "" || location.RawQuery != "" || location.ForceQuery ||
		(location.Path != "" && location.Path != path.Clean(location.Path)) || strings.Contains(location.Path, "\\") || location.RawPath != "" {
		return nil, errors.New("局域网测试更新源地址无效")
	}
	addr, err := netip.ParseAddr(location.Hostname())
	if err != nil || !pairing.IsLocal(addr.Unmap()) || addr.IsLoopback() {
		return nil, errors.New("局域网测试更新源必须使用局域网私网 IP 地址")
	}
	return location, nil
}

func decodeJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("unexpected data after update manifest")
	}
	return nil
}

func parseVersion(value string) (version, error) {
	var result version
	parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
	if len(parts) != len(result) {
		return result, errors.New("update versions must use X.Y.Z")
	}
	for i, part := range parts {
		partValue, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(partValue, 10) != part {
			return result, errors.New("invalid stable update version")
		}
		result[i] = partValue
	}
	return result, nil
}

func (v version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

func (v version) newerThan(other version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] > other[i]
		}
	}
	return false
}
