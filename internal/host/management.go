package host

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
)

const maxStoredOwnerInvites = 24

// RememberOwnerInvite keeps a manually supplied pairing link for reconnection,
// diagnostics and signed updates. Never persist one-time discovery grants.
func (d *Desktop) RememberOwnerInvite(raw string) (int, error) {
	invite, err := pairing.Parse(raw)
	if err != nil {
		return 0, err
	}
	if invite.Address.IsValid() {
		d.rememberOverlayPeer(invite.Address.Addr())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ownerInvitesPath == "" {
		if d.ownerInvites == nil {
			d.ownerInvites = make(map[[32]byte]pairing.Invite)
		}
		d.ownerInvites[invite.Fingerprint] = invite
		return len(d.ownerInvites), nil
	}

	// The original JSON array doubles as the recency list. Keep the entire
	// read-modify-write under the lock so a slower save cannot undo a newer one.
	previous, err := readOwnerInvites(d.ownerInvitesPath)
	if err != nil {
		return 0, fmt.Errorf("无法读取已保存的机主配对链接：%w", err)
	}
	invites, snapshot := parseOwnerInvites(append([]string{invite.String()}, previous...))
	if err := saveOwnerInvites(d.ownerInvitesPath, snapshot); err != nil {
		return 0, fmt.Errorf("无法保存机主配对链接：%w", err)
	}
	d.ownerInvites = invites
	return len(invites), nil
}

func loadOwnerInvites(path string) map[[32]byte]pairing.Invite {
	raw, err := readOwnerInvites(path)
	if err != nil {
		return nil
	}
	invites, _ := parseOwnerInvites(raw)
	return invites
}

func readOwnerInvites(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var raw []string
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// The first link for a fingerprint is the most recently supplied one.
func parseOwnerInvites(raw []string) (map[[32]byte]pairing.Invite, []string) {
	invites := make(map[[32]byte]pairing.Invite)
	var snapshot []string
	for _, item := range raw {
		inv, err := pairing.Parse(item)
		if err != nil {
			continue
		}
		if _, exists := invites[inv.Fingerprint]; exists {
			continue
		}
		invites[inv.Fingerprint] = inv
		snapshot = append(snapshot, inv.String())
		if len(invites) >= maxStoredOwnerInvites {
			break
		}
	}
	if len(invites) == 0 {
		return nil, nil
	}
	return invites, snapshot
}

func saveOwnerInvites(path string, invites []string) error {
	data, err := json.Marshal(invites)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".owner-invites-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

type managementPeer struct {
	discovery.Device
	invite pairing.Invite
}

// managementPeers returns only hosts explicitly paired via owner pairing links
// (used by diagnostic log collection, which always requires owner capability).
func (d *Desktop) managementPeers() []managementPeer {
	discovered := d.discoveredDevices()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.managementPeersLocked(discovered)
}

func (d *Desktop) managementPeersLocked(discovered []discovery.Device) []managementPeer {
	peers := make([]managementPeer, 0, len(d.ownerInvites))
	for _, invite := range d.ownerInvites {
		id := hex.EncodeToString(invite.Fingerprint[:])
		address := invite.Authority()
		dev := discovery.Device{ID: id, Fingerprint: id, Name: address, Address: address}
		for _, nearby := range discovered {
			fp := nearby.Fingerprint
			if fp == "" {
				fp = nearby.ID
			}
			if fp == id {
				dev = nearby
				if dev.Fingerprint == "" {
					dev.Fingerprint = id
				}
				// A matching pin also lets updates and diagnostics follow an
				// address change without replacing the manually saved link.
				if current, err := invite.WithEndpoint(dev.Address); err == nil {
					invite = current
				} else {
					dev.Address = address
				}
				break
			}
		}
		peers = append(peers, managementPeer{Device: dev, invite: invite})
	}
	return peers
}

// syncUpdatePeers returns the deduplicated set of peers eligible for bulk
// signed update synchronization: all owner-paired hosts (keeping their owner
// Bearer token) plus all currently discovered LAN/overlay peers.
func (d *Desktop) syncUpdatePeers() []managementPeer {
	discovered := d.discoveredDevices()
	d.mu.Lock()
	peers := d.managementPeersLocked(discovered)
	d.mu.Unlock()

	seen := make(map[string]struct{}, len(peers)+len(discovered))
	for _, p := range peers {
		if p.ID != "" {
			seen[p.ID] = struct{}{}
		}
	}
	for _, dev := range discovered {
		fp := dev.Fingerprint
		if fp == "" {
			fp = dev.ID
		}
		if fp == "" {
			continue
		}
		if _, exists := seen[fp]; exists {
			continue
		}
		inv, err := diag.PeerInvite(dev.Address, fp)
		if err != nil {
			continue
		}
		if dev.ID == "" {
			dev.ID = fp
		}
		if dev.Fingerprint == "" {
			dev.Fingerprint = fp
		}
		seen[fp] = struct{}{}
		peers = append(peers, managementPeer{Device: dev, invite: inv})
	}
	return peers
}

func (d *Desktop) countSyncUpdatePeers(discovered []discovery.Device) int {
	d.mu.Lock()
	seen := make(map[string]struct{}, len(d.ownerInvites)+len(discovered))
	for fp := range d.ownerInvites {
		seen[hex.EncodeToString(fp[:])] = struct{}{}
	}
	d.mu.Unlock()

	for _, dev := range discovered {
		fp := dev.Fingerprint
		if fp == "" {
			fp = dev.ID
		}
		if fp == "" {
			continue
		}
		if _, exists := seen[fp]; exists {
			continue
		}
		if _, err := diag.PeerInvite(dev.Address, fp); err != nil {
			continue
		}
		seen[fp] = struct{}{}
	}
	return len(seen)
}
