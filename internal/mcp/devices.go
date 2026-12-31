package mcp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/host"
	"lanremote/internal/pairing"
)

const (
	// DeviceIDPrefixLen is the safe 12-character lowercase hex fingerprint prefix
	// exposed to MCP clients and the local supervision dashboard.
	DeviceIDPrefixLen = 12

	defaultScanDuration = 2 * time.Second
	snapshotFreshWindow = 2 * time.Minute
)

var (
	rePrivateKeyPEM = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reQuerySecret   = regexp.MustCompile(`([?&](?:token|fp)=)[A-Za-z0-9._~+/=-]+`)
	reHubURI        = regexp.MustCompile(`linzhuo-hub://[^\s"'<>]+`)
)

// PublicDevice is the secret-isolated device descriptor safe to expose to an
// LLM via MCP tools or to the local supervision web dashboard. It intentionally
// omits raw pairing URLs, Bearer tokens, and full TLS certificate secrets.
type PublicDevice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	OS      string `json:"os,omitempty"`
	Address string `json:"address"`
	Paired  bool   `json:"paired"`
	State   string `json:"state"`
}

// ResolvedTarget pairs a public device view with the internal-only pairing
// invite containing the pinned SHA-256 certificate fingerprint and Bearer token.
// ResolvedTarget must never be serialized to MCP responses or logs.
type ResolvedTarget struct {
	Public PublicDevice
	Invite pairing.Invite
	source string
}

// SecretRedactor scrubs Linzhuo pairing links, Bearer tokens, PEM private keys,
// and any registered runtime secret tokens from text before it leaves the process.
type SecretRedactor struct {
	mu      sync.RWMutex
	secrets map[string]struct{}
}

// NewSecretRedactor creates a secret redactor instance.
func NewSecretRedactor() *SecretRedactor {
	return &SecretRedactor{secrets: make(map[string]struct{})}
}

// Register remembers a sensitive credential (such as a pairing Bearer token) so
// Redact strips even bare occurrences that lack a "Bearer " prefix.
func (r *SecretRedactor) Register(secret string) {
	secret = strings.TrimSpace(secret)
	if r == nil || len(secret) < 12 {
		return
	}
	r.mu.Lock()
	r.secrets[secret] = struct{}{}
	if upper := strings.ToUpper(secret); upper != secret && isHexString(strings.ToLower(secret)) {
		r.secrets[upper] = struct{}{}
	}
	if lower := strings.ToLower(secret); lower != secret && isHexString(lower) {
		r.secrets[lower] = struct{}{}
	}
	r.mu.Unlock()
}

// Redact removes all known credential patterns and registered secrets from s.
func (r *SecretRedactor) Redact(s string) string {
	out := RedactSecrets(s)
	if r == nil || out == "" {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for sec := range r.secrets {
		if strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}

// RedactSecrets strips pairing links, Bearer tokens, query secrets, desktop
// capability tokens, and PEM private keys from arbitrary strings.
func RedactSecrets(s string) string {
	if s == "" {
		return ""
	}
	out := diag.Sanitize(s)
	out = reHubURI.ReplaceAllString(out, "linzhuo-hub://[REDACTED]")
	out = rePrivateKeyPEM.ReplaceAllString(out, "[REDACTED PRIVATE KEY]")
	out = reQuerySecret.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}

// DeviceResolver discovers and resolves locally authorized Linzhuo devices
// without ever leaking pairing secrets to MCP callers.
type DeviceResolver struct {
	OwnerInvitesPath   string
	PeersSnapshotPaths []string
	LocalServiceInvite func() (name, address string, invite pairing.Invite, ok bool)
	DiscoveryScan      func(ctx context.Context, duration time.Duration) ([]discovery.Device, error)
	AllowDevices       []string
	Redactor           *SecretRedactor
}

// DefaultDeviceResolver builds a resolver wired to Linzhuo's standard local
// configuration, service snapshot, and LAN discovery sources.
func DefaultDeviceResolver(allowDevices []string, redactor *SecretRedactor) *DeviceResolver {
	ownerPath := ""
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		ownerPath = filepath.Join(cfgDir, "Linzhuo", "owner-invites.json")
	}
	if redactor == nil {
		redactor = NewSecretRedactor()
	}
	return &DeviceResolver{
		OwnerInvitesPath: ownerPath,
		PeersSnapshotPaths: []string{
			diag.ServicePeersSnapshotPath(),
			diag.PeersSnapshotPath(),
		},
		LocalServiceInvite: host.LocalServiceInvite,
		DiscoveryScan:      discovery.Scan,
		AllowDevices:       NormalizeAllowlist(allowDevices),
		Redactor:           redactor,
	}
}

// ParseAllowlist parses a comma-separated --allow-device flag value into clean
// allowlist patterns.
func ParseAllowlist(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	return NormalizeAllowlist(parts)
}

// NormalizeAllowlist trims, lowercases, and deduplicates device allowlist tokens.
func NormalizeAllowlist(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		clean := strings.ToLower(strings.TrimSpace(item))
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// AllowlistActive reports whether --allow-device restricts target devices.
func (r *DeviceResolver) AllowlistActive() bool {
	return r != nil && len(r.AllowDevices) > 0
}

// SafeDeviceID returns the 12-character lowercase hex prefix of a SHA-256
// certificate fingerprint.
func SafeDeviceID(fingerprint [32]byte) string {
	return hex.EncodeToString(fingerprint[:])[:DeviceIDPrefixLen]
}

func safeIDFromHex(fpHex string) string {
	fpHex = strings.ToLower(strings.TrimSpace(fpHex))
	if len(fpHex) >= DeviceIDPrefixLen {
		return fpHex[:DeviceIDPrefixLen]
	}
	return fpHex
}

// List returns safe public descriptors for devices visible to the MCP server.
// When --allow-device is configured, disallowed devices are excluded so the LLM
// cannot enumerate unauthorized LAN hosts.
func (r *DeviceResolver) List(ctx context.Context, scan bool, connectedID string) ([]PublicDevice, error) {
	all, err := r.loadTargets(ctx, scan)
	if err != nil {
		return nil, err
	}
	out := make([]PublicDevice, 0, len(all))
	for _, target := range all {
		if !r.isAllowed(target) {
			continue
		}
		pub := target.Public
		if connectedID != "" && pub.ID == connectedID {
			pub.State = "connected"
		}
		out = append(out, pub)
	}
	return out, nil
}

// isTrustedCircleTarget reports whether target is a locally paired,
// owner-trusted peer with both a non-empty Bearer token and a pinned non-zero
// SHA-256 TLS certificate fingerprint. Unauthenticated open LAN discovery
// strangers are strictly excluded.
func isTrustedCircleTarget(t ResolvedTarget) bool {
	if !t.Public.Paired || strings.TrimSpace(t.Invite.Token) == "" {
		return false
	}
	var zeroFP [32]byte
	return t.Invite.Fingerprint != zeroFP
}

// ListTrusted returns safe public descriptors ONLY for locally paired,
// owner-trusted peers (owner-invites.json or local trusted service invites
// with pinned SHA-256 fingerprints), enforcing --allow-device. Unpaired LAN
// discovery strangers are strictly excluded.
func (r *DeviceResolver) ListTrusted(ctx context.Context, scan bool, connectedID string) ([]PublicDevice, error) {
	all, err := r.loadTargets(ctx, scan)
	if err != nil {
		return nil, err
	}
	out := make([]PublicDevice, 0, len(all))
	for _, target := range all {
		if !isTrustedCircleTarget(target) || !r.isAllowed(target) {
			continue
		}
		pub := target.Public
		if connectedID != "" && pub.ID == connectedID {
			pub.State = "connected"
		}
		out = append(out, pub)
	}
	return out, nil
}

// ResolveTrustedForConnect resolves a device selector strictly against locally
// paired, owner-trusted peers with pinned SHA-256 TLS fingerprints and Bearer
// tokens. Unauthenticated LAN discovery strangers are never accepted and cannot
// shadow or cause ambiguity with a trusted peer.
func (r *DeviceResolver) ResolveTrustedForConnect(ctx context.Context, selector string) (ResolvedTarget, error) {
	query := strings.TrimSpace(selector)
	if query == "" {
		return ResolvedTarget{}, errors.New("device selector is required; pass a device id or name from list_devices")
	}
	lower := strings.ToLower(query)
	if strings.Contains(lower, "lanremote://") || strings.Contains(lower, "linzhuo-hub://") || strings.Contains(lower, "token=") {
		return ResolvedTarget{}, errors.New("raw pairing links and tokens are not accepted; pass a device id or name from list_devices")
	}

	all, err := r.loadTargets(ctx, false)
	if err != nil {
		return ResolvedTarget{}, err
	}
	filterTrusted := func(list []ResolvedTarget) []ResolvedTarget {
		out := make([]ResolvedTarget, 0, len(list))
		for _, t := range list {
			if isTrustedCircleTarget(t) {
				out = append(out, t)
			}
		}
		return out
	}

	trusted := filterTrusted(all)
	match, found, ambiguous := findMatchingTarget(trusted, lower)
	if !found && len(ambiguous) == 0 && r.DiscoveryScan != nil {
		if refreshed, scanErr := r.loadTargets(ctx, true); scanErr == nil {
			all = refreshed
			trusted = filterTrusted(all)
			match, found, ambiguous = findMatchingTarget(trusted, lower)
		}
	}
	if len(ambiguous) > 1 {
		labels := make([]string, 0, len(ambiguous))
		for _, t := range ambiguous {
			if r.isAllowed(t) {
				labels = append(labels, fmt.Sprintf("%s (%s)", t.Public.Name, t.Public.ID))
			}
		}
		if len(labels) == 0 {
			return ResolvedTarget{}, errors.New("target device is not permitted by --allow-device policy")
		}
		return ResolvedTarget{}, fmt.Errorf("ambiguous device selector %q matched multiple trusted devices: %s; specify the exact 12-char id", query, strings.Join(labels, ", "))
	}
	if !found {
		// Check whether an unpaired LAN stranger matched so the caller gets an honest security explanation.
		if unpaired, ok, _ := findMatchingTarget(all, lower); ok && !isTrustedCircleTarget(unpaired) {
			return ResolvedTarget{}, fmt.Errorf("direct fallback only connects to locally paired trusted-circle devices; %q (%s) is discovered on LAN but not paired in owner-invites.json", unpaired.Public.Name, unpaired.Public.ID)
		}
		return ResolvedTarget{}, fmt.Errorf("trusted device %q was not found in local owner-invites.json; call list_devices to see available trusted devices", query)
	}
	if !r.isAllowed(match) {
		return ResolvedTarget{}, fmt.Errorf("device %q (%s) is not permitted by --allow-device allowlist", match.Public.Name, match.Public.ID)
	}
	return match, nil
}

// ResolveForConnect resolves a device selector (safe ID prefix, device name, or
// host:port address) into an authorized ResolvedTarget with a pinned pairing
// invite. Raw lanremote:// URLs are explicitly rejected to preserve secret
// isolation.
func (r *DeviceResolver) ResolveForConnect(ctx context.Context, selector string) (ResolvedTarget, error) {
	query := strings.TrimSpace(selector)
	if query == "" {
		return ResolvedTarget{}, errors.New("device selector is required; pass a device id or name from list_devices")
	}
	lower := strings.ToLower(query)
	if strings.Contains(lower, "lanremote://") || strings.Contains(lower, "linzhuo-hub://") || strings.Contains(lower, "token=") {
		return ResolvedTarget{}, errors.New("raw pairing links and tokens are not accepted; pass a device id or name from list_devices")
	}

	all, err := r.loadTargets(ctx, false)
	if err != nil {
		return ResolvedTarget{}, err
	}
	match, found, ambiguous := findMatchingTarget(all, lower)
	if !found && len(ambiguous) == 0 && r.DiscoveryScan != nil {
		// Retry once with active LAN discovery if the device wasn't in local snapshots.
		if refreshed, scanErr := r.loadTargets(ctx, true); scanErr == nil {
			all = refreshed
			match, found, ambiguous = findMatchingTarget(all, lower)
		}
	}
	if len(ambiguous) > 1 {
		labels := make([]string, 0, len(ambiguous))
		for _, t := range ambiguous {
			if r.isAllowed(t) {
				labels = append(labels, fmt.Sprintf("%s (%s)", t.Public.Name, t.Public.ID))
			}
		}
		if len(labels) == 0 {
			return ResolvedTarget{}, errors.New("target device is not permitted by --allow-device policy")
		}
		return ResolvedTarget{}, fmt.Errorf("ambiguous device selector %q matched multiple devices: %s; specify the exact 12-char id", query, strings.Join(labels, ", "))
	}
	if !found {
		return ResolvedTarget{}, fmt.Errorf("device %q was not found; call list_devices to see available devices", query)
	}
	if !r.isAllowed(match) {
		return ResolvedTarget{}, fmt.Errorf("device %q (%s) is not permitted by --allow-device allowlist", match.Public.Name, match.Public.ID)
	}
	if !match.Public.Paired || match.Invite.Token == "" {
		return ResolvedTarget{}, fmt.Errorf("device %q (%s) is discovered on LAN but not yet paired with an owner invite; pair it in Linzhuo desktop first", match.Public.Name, match.Public.ID)
	}
	return match, nil
}

func findMatchingTarget(targets []ResolvedTarget, queryLower string) (ResolvedTarget, bool, []ResolvedTarget) {
	var exactMatches []ResolvedTarget
	var prefixMatches []ResolvedTarget
	for _, t := range targets {
		fullFP := hex.EncodeToString(t.Invite.Fingerprint[:])
		id := strings.ToLower(t.Public.ID)
		name := strings.ToLower(strings.TrimSpace(t.Public.Name))
		addr := strings.ToLower(strings.TrimSpace(t.Public.Address))
		hostOnly, _, _ := net.SplitHostPort(addr)

		if queryLower == id || queryLower == fullFP || queryLower == name || queryLower == addr || (hostOnly != "" && queryLower == hostOnly) {
			exactMatches = append(exactMatches, t)
			continue
		}
		if len(queryLower) >= 4 && isHexString(queryLower) && strings.HasPrefix(fullFP, queryLower) {
			prefixMatches = append(prefixMatches, t)
		}
	}
	if len(exactMatches) == 1 {
		return exactMatches[0], true, nil
	}
	if len(exactMatches) > 1 {
		return ResolvedTarget{}, false, exactMatches
	}
	if len(prefixMatches) == 1 {
		return prefixMatches[0], true, nil
	}
	if len(prefixMatches) > 1 {
		return ResolvedTarget{}, false, prefixMatches
	}
	return ResolvedTarget{}, false, nil
}

func isHexString(s string) bool {
	for _, ch := range s {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

func (r *DeviceResolver) isAllowed(t ResolvedTarget) bool {
	if r == nil || len(r.AllowDevices) == 0 {
		return true
	}
	fullFP := hex.EncodeToString(t.Invite.Fingerprint[:])
	id := strings.ToLower(t.Public.ID)
	name := strings.ToLower(strings.TrimSpace(t.Public.Name))
	addr := strings.ToLower(strings.TrimSpace(t.Public.Address))
	hostOnly, _, _ := net.SplitHostPort(addr)

	for _, rule := range r.AllowDevices {
		if rule == id || rule == fullFP || rule == name || rule == addr || (hostOnly != "" && rule == hostOnly) {
			return true
		}
		if len(rule) >= 4 && isHexString(rule) && strings.HasPrefix(fullFP, rule) {
			return true
		}
	}
	return false
}

func (r *DeviceResolver) loadTargets(ctx context.Context, forceScan bool) ([]ResolvedTarget, error) {
	byFP := make(map[string]*ResolvedTarget)
	order := make([]string, 0, 8)

	addOrMerge := func(fpHex string, inv pairing.Invite, name, osName, address, source string, paired bool) {
		fpHex = strings.ToLower(strings.TrimSpace(fpHex))
		if len(fpHex) != 64 {
			return
		}
		if r.Redactor != nil {
			r.Redactor.Register(fpHex)
			if inv.Token != "" {
				r.Redactor.Register(inv.Token)
				r.Redactor.Register(inv.String())
			}
		}
		cleanAddr := strings.TrimSpace(address)
		if cleanAddr == "" {
			cleanAddr = inv.Authority()
		}
		cleanName := strings.TrimSpace(name)
		if cleanName == "" {
			cleanName = cleanAddr
		}
		if r.Redactor != nil {
			cleanName = r.Redactor.Redact(cleanName)
		} else {
			cleanName = RedactSecrets(cleanName)
		}
		if existing, ok := byFP[fpHex]; ok {
			// Preserve paired credentials while enriching live name/OS/address.
			if paired && !existing.Public.Paired && inv.Token != "" {
				existing.Invite = inv
				existing.Public.Paired = true
				existing.Public.State = "ready"
				existing.source = source
			}
			if name != "" && (existing.Public.Name == existing.Public.Address || existing.Public.Name == "" || source == "peers-snapshot" || source == "lan-discovery") {
				existing.Public.Name = cleanName
			}
			if osName != "" && existing.Public.OS == "" {
				existing.Public.OS = osName
			}
			if cleanAddr != "" && cleanAddr != existing.Public.Address {
				if updated, err := existing.Invite.WithEndpoint(cleanAddr); err == nil {
					existing.Invite = updated
					existing.Public.Address = updated.Authority()
				}
			}
			return
		}

		state := "discovered_unpaired"
		if paired {
			state = "ready"
		}
		target := &ResolvedTarget{
			Public: PublicDevice{
				ID:      safeIDFromHex(fpHex),
				Name:    cleanName,
				OS:      strings.TrimSpace(osName),
				Address: cleanAddr,
				Paired:  paired,
				State:   state,
			},
			Invite: inv,
			source: source,
		}
		byFP[fpHex] = target
		order = append(order, fpHex)
	}

	// 1. Local unattended LinzhuoService invite (if running and readable by current owner).
	if r.LocalServiceInvite != nil {
		if name, addr, inv, ok := r.LocalServiceInvite(); ok {
			fpHex := hex.EncodeToString(inv.Fingerprint[:])
			addOrMerge(fpHex, inv, name, "", addr, "local-service", inv.Token != "")
		}
	}

	// 2. Owner-paired invites persisted by Linzhuo desktop (owner-invites.json).
	if r.OwnerInvitesPath != "" {
		if raw, err := os.ReadFile(r.OwnerInvitesPath); err == nil {
			var list []string
			if json.Unmarshal(raw, &list) == nil {
				for _, item := range list {
					inv, err := pairing.Parse(item)
					if err != nil {
						continue
					}
					fpHex := hex.EncodeToString(inv.Fingerprint[:])
					addOrMerge(fpHex, inv, inv.Authority(), "", inv.Authority(), "owner-invite", inv.Token != "")
				}
			}
		}
	}

	// 3. Fresh live peers snapshot written by running desktop/service instance.
	haveFreshSnapshot := false
	for _, snapPath := range r.PeersSnapshotPaths {
		if strings.TrimSpace(snapPath) == "" {
			continue
		}
		snap, err := diag.ReadPeersSnapshot(snapPath)
		if err != nil {
			continue
		}
		age := time.Since(snap.UpdatedAt)
		if age > snapshotFreshWindow || age < -30*time.Second {
			continue
		}
		haveFreshSnapshot = true
		candidates := make([]diag.PeerInfo, 0, len(snap.Peers)+1)
		if snap.Self.Address != "" && (snap.Self.Fingerprint != "" || snap.Self.ID != "") {
			candidates = append(candidates, snap.Self)
		}
		candidates = append(candidates, snap.Peers...)
		for _, p := range candidates {
			fpHex := strings.TrimSpace(p.Fingerprint)
			if fpHex == "" {
				fpHex = strings.TrimSpace(p.ID)
			}
			inv, err := diag.PeerInvite(p.Address, fpHex)
			if err != nil {
				continue
			}
			addOrMerge(fpHex, inv, p.Name, "", inv.Authority(), "peers-snapshot", false)
		}
		break
	}

	// 4. Optional on-demand UDP LAN discovery scan.
	if r.DiscoveryScan != nil && (forceScan || !haveFreshSnapshot) {
		scanCtx, cancel := context.WithTimeout(ctx, defaultScanDuration)
		peers, err := r.DiscoveryScan(scanCtx, defaultScanDuration)
		cancel()
		if err == nil {
			for _, p := range peers {
				fpHex := strings.TrimSpace(p.Fingerprint)
				if fpHex == "" {
					fpHex = strings.TrimSpace(p.ID)
				}
				inv, err := diag.PeerInvite(p.Address, fpHex)
				if err != nil {
					continue
				}
				addOrMerge(fpHex, inv, p.Name, p.OS, inv.Authority(), "lan-discovery", false)
			}
		}
	}

	out := make([]ResolvedTarget, 0, len(order))
	for _, fp := range order {
		out = append(out, *byFP[fp])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Public.Paired != out[j].Public.Paired {
			return out[i].Public.Paired
		}
		ni, nj := strings.ToLower(out[i].Public.Name), strings.ToLower(out[j].Public.Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].Public.ID < out[j].Public.ID
	})
	return out, nil
}
