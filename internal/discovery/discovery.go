// Package discovery announces listening LAN Remote hosts over IPv4 broadcast.
package discovery

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

const (
	// Port carries discovery announcements only.
	Port = 48732

	protocol      = "lanremote"
	version       = 1
	interval      = 2 * time.Second
	expiry        = 14 * time.Second
	lanStickyAge  = 6 * time.Second
	probeExpiry   = 18 * time.Second
	maxPacketSize = 768
	maxNameRunes  = 64
	maxDevices    = 64
	maxProbes     = 128
)

var probePacket = []byte(`{"protocol":"lanremote","version":1,"probe":true}`)

var appVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z]+(?:[.-][0-9A-Za-z]+)*)?$`)

func cleanAppVersion(value string) string {
	value = strings.TrimPrefix(value, "v")
	if len(value) > 24 || !appVersionPattern.MatchString(value) {
		return ""
	}
	return value
}

func cleanPlatform(value string) string {
	switch value {
	case "windows", "linux", "darwin", "android", "ios", "harmony":
		return value
	}
	return ""
}

func cleanProxyPort(port, control uint16) uint16 {
	if port == control || (port >= 48731 && port <= 48735) {
		return 0
	}
	return port
}

// Options customizes multi-interface broadcast and unicast overlay discovery.
type Options struct {
	ProxyPort    func(netip.Addr) uint16
	AllowLocal   func(netip.Addr) bool
	AllowPeer    func(netip.Addr) bool
	ProbeTargets func() []netip.Addr
	repliesOnly  bool
}

// Device describes a host and its advertised TLS certificate fingerprint.
// The fingerprint from discovery still needs verification during pairing.
type Device struct {
	Paired      bool   `json:"paired,omitempty"` // local annotation, never taken from announcements
	OS          string `json:"os,omitempty"`
	Version     string `json:"appVersion,omitempty"`
	ProxyPort   uint16 `json:"proxyPort,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	MAC         string `json:"mac,omitempty"`
	Link        string `json:"link,omitempty"`
	Fingerprint string `json:"-"`
}

type announcement struct {
	OS          string `json:"os,omitempty"`
	AppVersion  string `json:"appVersion,omitempty"`
	ProxyPort   uint16 `json:"proxyPort,omitempty"`
	Protocol    string `json:"protocol"`
	Version     int    `json:"version"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Port        uint16 `json:"port"`
	MAC         string `json:"mac,omitempty"`
}

type probeMessage struct {
	Protocol string `json:"protocol"`
	Version  int    `json:"version"`
	Probe    bool   `json:"probe"`
}

type subnet struct {
	local     netip.Addr
	network   netip.Prefix
	broadcast netip.Addr
	mac       string
	link      netinfo.Link
}

type seenDevice struct {
	device Device
	link   netinfo.Link
	seen   time.Time
}

// Service receives and sends discovery announcements until closed.
type Service struct {
	conn        *net.UDPConn
	cancel      context.CancelFunc
	done        chan struct{}
	announceNow chan struct{}
	opts        Options
	advertise   announcement

	mu           sync.Mutex
	name         string
	devices      map[string]seenDevice
	subnets      []subnet
	probeTargets map[netip.Addr]time.Time
	probeReplied map[netip.Addr]time.Time
}

// Start discovers peers and advertises local on directly connected IPv4
// networks. Local's address must be the TLS listener address. A wildcard
// listener is advertised on every eligible network.
func Start(ctx context.Context, local Device) (*Service, error) {
	return start(ctx, local, Port, Options{})
}

// StartWithOptions starts discovery with multi-interface and overlay probe hooks.
func StartWithOptions(ctx context.Context, local Device, opts Options) (*Service, error) {
	return start(ctx, local, Port, opts)
}

// Listen receives nearby hosts' announcements without publishing a device or
// opening a remote-control listener on this computer.
func Listen(ctx context.Context) (*Service, error) {
	return listen(ctx, Port, netip.Addr{}, announcement{}, Options{})
}

// ListenWithOptions passively listens for announcements and optionally probes
// known L3 overlay peers without advertising this host.
func ListenWithOptions(ctx context.Context, opts Options) (*Service, error) {
	return listen(ctx, Port, netip.Addr{}, announcement{}, opts)
}

// ListenTailscale supplements a service that owns Port. The desktop uses an
// ephemeral reply port and never advertises or accepts unsolicited devices.
func ListenTailscale(ctx context.Context, allowed func(netip.Addr) bool) (*Service, error) {
	if !hasCGNATOverlayInterface() {
		return nil, nil
	}
	return listen(ctx, 0, netip.Addr{}, announcement{}, Options{
		repliesOnly: true,
		AllowPeer:   allowed,
	})
}

// Scan passively listens for LAN discovery announcements for duration without
// broadcasting its own presence. Used by CLI diagnostics when no desktop app
// is holding UDP port 48732.
func Scan(ctx context.Context, duration time.Duration) ([]Device, error) {
	if duration <= 0 {
		duration = 3 * time.Second
	}
	scanCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	conn, err := (&net.ListenConfig{}).ListenPacket(scanCtx, "udp4", ":"+strconv.Itoa(Port))
	if err != nil {
		return nil, fmt.Errorf("listen for LAN discovery on UDP port %d: %w", Port, err)
	}
	udpConn := conn.(*net.UDPConn)
	defer udpConn.Close()
	stop := context.AfterFunc(scanCtx, func() { _ = udpConn.Close() })
	defer stop()

	subnets := localSubnets()
	found := make(map[string]Device)
	buf := make([]byte, 65536)
	for {
		n, sender, err := udpConn.ReadFromUDPAddrPort(buf)
		if err != nil {
			break
		}
		addr := sender.Addr().Unmap()
		if !onSubnet(addr, subnets) {
			continue
		}
		if peer, ok := decode(buf[:n], addr, ""); ok {
			found[peer.ID] = peer
		}
	}
	devices := make([]Device, 0, len(found))
	for _, d := range found {
		devices = append(devices, d)
	}
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Name == devices[j].Name {
			return devices[i].ID < devices[j].ID
		}
		return devices[i].Name < devices[j].Name
	})
	return devices, nil
}

func start(ctx context.Context, local Device, port int, opts Options) (*Service, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	addr, err := netip.ParseAddrPort(local.Address)
	if err != nil || !addr.Addr().Is4() || addr.Port() == 0 {
		return nil, errors.New("discovery requires a local IPv4 listener address and port")
	}
	name, nameOK := deviceName(local.Name)
	fingerprint, fingerprintOK := deviceFingerprint(local.Fingerprint)
	if !nameOK || !fingerprintOK {
		return nil, errors.New("discovery requires a device name and a SHA-256 fingerprint")
	}
	msg := announcement{
		Protocol: protocol, Version: version, Name: name, Fingerprint: fingerprint, Port: addr.Port(),
		OS: cleanPlatform(local.OS), AppVersion: cleanAppVersion(local.Version),
	}
	return listen(ctx, port, addr.Addr(), msg, opts)
}

func listen(ctx context.Context, port int, bind netip.Addr, msg announcement, opts Options) (*Service, error) {
	listener := net.ListenConfig{Control: listenControl}
	conn, err := listener.ListenPacket(ctx, "udp4", ":"+strconv.Itoa(port))
	if err != nil {
		return nil, fmt.Errorf("listen for LAN discovery on UDP port %d: %w", port, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Service{
		conn:         conn.(*net.UDPConn),
		cancel:       cancel,
		done:         make(chan struct{}),
		announceNow:  make(chan struct{}, 1),
		opts:         opts,
		advertise:    msg,
		name:         msg.Name,
		devices:      make(map[string]seenDevice),
		probeTargets: make(map[netip.Addr]time.Time),
		probeReplied: make(map[netip.Addr]time.Time),
	}
	if !opts.repliesOnly {
		s.subnets = localSubnets()
	}
	go s.run(ctx, bind, msg)
	return s, nil
}

// SetName updates the advertised host name and immediately broadcasts a fresh
// LAN discovery packet so nearby devices reflect the new name within a second.
func (s *Service) SetName(raw string) bool {
	if s == nil {
		return false
	}
	name, ok := deviceName(raw)
	if !ok {
		return false
	}
	s.mu.Lock()
	s.name = name
	s.mu.Unlock()
	select {
	case s.announceNow <- struct{}{}:
	default:
	}
	return true
}

// Devices returns a snapshot of hosts heard from in the last seven seconds.
func (s *Service) Devices() []Device {
	s.mu.Lock()
	s.expire(time.Now())
	devices := make([]Device, 0, len(s.devices))
	for _, peer := range s.devices {
		devices = append(devices, peer.device)
	}
	s.mu.Unlock()

	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Name == devices[j].Name {
			return devices[i].ID < devices[j].ID
		}
		return devices[i].Name < devices[j].Name
	})
	return devices
}

// Close stops discovery. It is safe to call more than once.
func (s *Service) Close() error {
	s.cancel()
	<-s.done
	return nil
}

func (s *Service) run(ctx context.Context, bind netip.Addr, msg announcement) {
	defer close(s.done)
	readerDone := make(chan struct{})
	go func(fingerprint string) {
		defer close(readerDone)
		defer s.cancel()
		s.receive(fingerprint)
	}(msg.Fingerprint)
	defer func() {
		_ = s.conn.Close()
		<-readerDone
		s.mu.Lock()
		clear(s.devices)
		s.mu.Unlock()
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	port := s.conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	if s.opts.repliesOnly {
		port = Port
	}
	tickCount := 0
	for {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		networks := s.subnets
		msg.Name = s.name
		s.mu.Unlock()
		for _, network := range networks {
			if ctx.Err() != nil {
				return
			}
			allow := false
			if msg.Fingerprint != "" {
				if s.opts.AllowLocal != nil {
					allow = s.opts.AllowLocal(network.local)
				} else {
					allow = bind.IsValid() && (bind.IsUnspecified() || bind == network.local)
				}
			}
			if allow {
				msg.MAC = network.mac
				msg.ProxyPort = 0
				if s.opts.ProxyPort != nil && (network.link == netinfo.Wired || network.link == netinfo.WiFi) {
					msg.ProxyPort = cleanProxyPort(s.opts.ProxyPort(network.local), msg.Port)
				}
				packet, err := json.Marshal(msg)
				if err == nil && len(packet) <= maxPacketSize {
					_ = broadcast(network, port, packet)
				}
			}
		}
		if tickCount%2 == 0 {
			if s.opts.repliesOnly {
				s.sendProbes(ctx, TailscalePeerIPs(ctx), networks, port)
			} else if s.opts.ProbeTargets != nil {
				s.sendProbes(ctx, s.opts.ProbeTargets(), networks, port)
			}
		}
		tickCount++

		select {
		case <-ctx.Done():
			return
		case <-s.announceNow:
			continue
		case <-ticker.C:
		}
		if !s.opts.repliesOnly {
			networks = localSubnets()
		}
		s.mu.Lock()
		s.subnets = networks
		s.expire(time.Now())
		s.mu.Unlock()
	}
}

func (s *Service) sendProbes(ctx context.Context, targets []netip.Addr, networks []subnet, port uint16) {
	if len(targets) == 0 || ctx.Err() != nil {
		return
	}
	selfIPs := make(map[netip.Addr]bool)
	for _, nic := range netinfo.Interfaces() {
		if nic.Addr.Is4() {
			selfIPs[nic.Addr] = true
		}
	}
	now := time.Now()
	seen := make(map[netip.Addr]bool, len(targets))
	sent := 0
	for _, raw := range targets {
		if sent >= maxProbes || ctx.Err() != nil {
			break
		}
		ip := raw.Unmap()
		if !privateIPv4(ip) || selfIPs[ip] || seen[ip] {
			continue
		}
		if s.opts.AllowPeer != nil && !s.opts.AllowPeer(ip) {
			continue
		}
		if sub, ok := subnetFor(ip, networks); ok && sub.link != netinfo.Overlay {
			continue
		}
		seen[ip] = true
		s.mu.Lock()
		if s.probeTargets == nil {
			s.probeTargets = make(map[netip.Addr]time.Time)
		}
		s.probeTargets[ip] = now
		s.mu.Unlock()
		_, _ = s.conn.WriteToUDPAddrPort(probePacket, netip.AddrPortFrom(ip, port))
		sent++
	}
}

func (s *Service) receive(fingerprint string) {
	// A full UDP buffer also lets Windows discard oversized datagrams without
	// turning a truncated read into a socket error.
	buffer := make([]byte, 65536)
	for {
		n, sender, err := s.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			return
		}
		address := sender.Addr().Unmap()
		if s.opts.repliesOnly && (sender.Port() != Port || !pairing.IsOverlayAddress(address)) {
			continue
		}
		if isProbe(buffer[:n]) {
			s.replyProbe(sender, address)
			continue
		}
		peer, ok := decode(buffer[:n], address, fingerprint)
		if ok {
			s.record(peer, address, time.Now())
		}
	}
}

func isProbe(packet []byte) bool {
	if len(packet) == 0 || len(packet) > maxPacketSize || !utf8.Valid(packet) {
		return false
	}
	var msg probeMessage
	return json.Unmarshal(packet, &msg) == nil && msg.Protocol == protocol && msg.Version == version && msg.Probe
}

func (s *Service) replyProbe(sender netip.AddrPort, address netip.Addr) {
	if s.advertise.Fingerprint == "" || !privateIPv4(address) {
		return
	}
	if s.opts.AllowPeer != nil && !s.opts.AllowPeer(address) {
		return
	}
	now := time.Now()
	s.mu.Lock()
	if s.probeReplied == nil {
		s.probeReplied = make(map[netip.Addr]time.Time)
	}
	if last, ok := s.probeReplied[address]; ok && now.Sub(last) < time.Second {
		s.mu.Unlock()
		return
	}
	s.probeReplied[address] = now
	reply := s.advertise
	reply.Name = s.name
	reply.MAC = ""
	s.mu.Unlock()
	packet, err := json.Marshal(reply)
	if err == nil && len(packet) <= maxPacketSize {
		_, _ = s.conn.WriteToUDPAddrPort(packet, sender)
	}
}

func linkPriority(link netinfo.Link) int {
	switch link {
	case netinfo.Wired:
		return 4
	case netinfo.WiFi, "":
		return 3
	case netinfo.Overlay:
		return 2
	case netinfo.Routed:
		return 1
	default:
		return 1
	}
}

func (s *Service) isProbedTargetLocked(address netip.Addr, now time.Time) bool {
	if s.probeTargets == nil {
		return false
	}
	probedAt, ok := s.probeTargets[address]
	return ok && now.Sub(probedAt) < probeExpiry
}

func (s *Service) record(peer Device, address netip.Addr, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var link netinfo.Link
	if sub, ok := subnetFor(address, s.subnets); ok && !s.opts.repliesOnly {
		link = sub.link
	} else if s.isProbedTargetLocked(address, now) && (s.opts.AllowPeer == nil || s.opts.AllowPeer(address)) {
		if pairing.IsOverlayAddress(address) {
			link = netinfo.Overlay
		} else {
			link = netinfo.Routed
		}
	} else {
		return
	}
	if link != "" {
		peer.Link = string(link)
	}
	if link != netinfo.Wired && link != netinfo.WiFi {
		peer.ProxyPort = 0
		if s.opts.repliesOnly {
			peer.MAC = ""
		}
	}
	if prev, exists := s.devices[peer.ID]; exists {
		// Keep a fresh direct LAN route over a slower overlay/routed announcement
		// for the same host so devices in the same room never flap onto VPN.
		if now.Sub(prev.seen) < lanStickyAge && linkPriority(prev.link) > linkPriority(link) {
			// Re-check the old interface. Once Ethernet is unplugged, a
			// still-live Wi-Fi announcement must replace it immediately.
			if prev.link != netinfo.Wired && prev.link != netinfo.WiFi {
				return
			}
			if old, err := netip.ParseAddrPort(prev.device.Address); err == nil {
				if route, ok := subnetFor(old.Addr(), s.subnets); ok && route.link == prev.link {
					return
				}
			}
		}
	} else if len(s.devices) >= maxDevices {
		s.expire(now)
		if len(s.devices) >= maxDevices {
			return
		}
	}
	s.devices[peer.ID] = seenDevice{device: peer, link: link, seen: now}
}

func (s *Service) expire(now time.Time) {
	for id, peer := range s.devices {
		if now.Sub(peer.seen) >= expiry {
			delete(s.devices, id)
		}
	}
	for ip, at := range s.probeTargets {
		if now.Sub(at) >= probeExpiry {
			delete(s.probeTargets, ip)
		}
	}
	for ip, at := range s.probeReplied {
		if now.Sub(at) >= 10*time.Second {
			delete(s.probeReplied, ip)
		}
	}
}

func decode(packet []byte, address netip.Addr, self string) (Device, bool) {
	if len(packet) == 0 || len(packet) > maxPacketSize || !utf8.Valid(packet) || !privateIPv4(address) {
		return Device{}, false
	}
	// Optional hints must not make an otherwise valid v1 peer disappear.
	// In particular, ignore malformed values and never import pairing state.
	var wire struct {
		announcement
		OS         json.RawMessage `json:"os"`
		AppVersion json.RawMessage `json:"appVersion"`
		ProxyPort  json.RawMessage `json:"proxyPort"`
	}
	if err := json.Unmarshal(packet, &wire); err != nil {
		return Device{}, false
	}
	msg := wire.announcement
	if msg.Protocol != protocol || msg.Version != version || msg.Port == 0 {
		return Device{}, false
	}
	name, nameOK := deviceName(msg.Name)
	fingerprint, fingerprintOK := deviceFingerprint(msg.Fingerprint)
	if !nameOK || !fingerprintOK || fingerprint == self {
		return Device{}, false
	}
	mac, _ := parseWakeMAC(msg.MAC)
	if len(wire.OS) > 0 {
		_ = json.Unmarshal(wire.OS, &msg.OS)
	}
	if len(wire.AppVersion) > 0 {
		_ = json.Unmarshal(wire.AppVersion, &msg.AppVersion)
	}
	if len(wire.ProxyPort) > 0 {
		_ = json.Unmarshal(wire.ProxyPort, &msg.ProxyPort)
	}
	return Device{
		ID:          fingerprint,
		OS:          cleanPlatform(msg.OS),
		Version:     cleanAppVersion(msg.AppVersion),
		ProxyPort:   cleanProxyPort(msg.ProxyPort, msg.Port),
		Name:        name,
		Address:     netip.AddrPortFrom(address, msg.Port).String(),
		MAC:         mac.String(),
		Fingerprint: fingerprint,
	}, true
}

func deviceName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxNameRunes {
		return "", false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", false
		}
	}
	return value, true
}

func deviceFingerprint(value string) (string, bool) {
	if len(value) != 64 {
		return "", false
	}
	var digest [32]byte
	if _, err := hex.Decode(digest[:], []byte(value)); err != nil {
		return "", false
	}
	return strings.ToLower(value), true
}
