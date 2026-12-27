package netrelay

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRelayFavoritesBoundToSelection(t *testing.T) {
	f := newRelayManagerCase(t)
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	req := FavoriteEdit{Action: "add", Name: "办公室", Endpoint: f.status().Endpoint}
	list, err := f.m.EditFavorites(nil, req)
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	data, err := json.Marshal(list)
	if err != nil || strings.Contains(string(data), "Grant") {
		t.Fatal("invalid favorite record")
	}
	list, err = ParseFavorites(data)
	if err != nil || list[0].Name != req.Name {
		t.Fatal("favorite not persisted", err)
	}
	cfg := f.cfg
	cfg.FavoriteID = list[0].ID
	if BindFavorite(&cfg, list, f.devices, f.nets) != nil || cfg.Network != f.nets[0].ID {
		t.Fatal("saved tuple not usable")
	}
	cfg.Port++
	if BindFavorite(&cfg, list, f.devices, f.nets) == nil {
		t.Fatal("changed port accepted")
	}
	cfg.Port--
	if BindFavorite(&cfg, list, nil, f.nets) == nil {
		t.Fatal("device identity not checked")
	}
	f.nets[0].ID = strings.Repeat("d", 64)
	if BindFavorite(&cfg, list, f.devices, f.nets) == nil || FavoriteViews(list, f.devices, f.nets)[0].Unavailable == "" {
		t.Fatal("favorite escaped original LAN")
	}
	req.Endpoint = "192.168.13.42:1234"
	if _, err := f.m.EditFavorites(list, req); err == nil {
		t.Fatal("saved stale selection")
	}
	if _, err := ParseFavorites([]byte(`[{"host":"8.8.8.8"}]`)); err == nil {
		t.Fatal("bad row accepted")
	}
}

func TestRelayManualSwitchAndPriority(t *testing.T) {
	f := newRelayManagerCase(t)
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	first := f.status().Endpoint
	list, err := f.m.EditFavorites(nil, FavoriteEdit{Action: "add", Endpoint: first})
	if err != nil {
		t.Fatal(err)
	}
	f.cfg.Port = 10809
	f.cfg.Replace = "192.168.13.44:7890"
	if f.start() == nil || f.proxy.restores != 0 || f.probes != 1 {
		t.Fatal("stale replacement disconnected user")
	}
	f.cfg.Replace = first
	f.probeError = errors.New("offline")
	if f.start() == nil || f.proxy.restores != 0 || f.status().Endpoint != first {
		t.Fatal("preflight disconnected user")
	}
	f.probeError = nil
	if err := f.start(); err != nil || f.status().Endpoint == first || f.proxy.restores != 1 || f.status().Config.Replace != "" {
		t.Fatal("switch failed", err)
	}
	list, err = f.m.EditFavorites(list, FavoriteEdit{Action: "add", Endpoint: f.status().Endpoint})
	if err != nil || len(list) != 2 {
		t.Fatal(err)
	}
	moved, err := f.m.EditFavorites(list, FavoriteEdit{Action: "up", ID: list[1].ID})
	if err != nil || moved[0] != list[1] {
		t.Fatal("priority not respected")
	}
	left, err := f.m.EditFavorites(moved, FavoriteEdit{Action: "remove", ID: moved[0].ID})
	if err != nil || len(left) != 1 || !f.m.Active() || left[0] != list[0] {
		t.Fatal("removal affected connection")
	}
}

func TestRelayHealthSeparatesPortAndVerification(t *testing.T) {
	f := newRelayManagerCase(t)
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	f.probeError = errors.New("offline")
	f.tick()
	if s := f.status(); s.PortFailures != 1 || !s.Online || s.PortCheckedAt == 0 {
		t.Fatal("missing warning")
	}
	f.tick()
	if s := f.status(); !s.Suspended || s.Verification != "" {
		t.Fatal("stale verification after suspension")
	}
	f.probeError = nil
	f.tick()
	if s := f.status(); s.Suspended || s.Verification != "ok" || s.PortFailures != 0 || !f.full {
		t.Fatal("recovery missed full verification")
	}
}

func TestRelayStartupRetryBoundaries(t *testing.T) {
	for _, err := range []error{ErrReconnectWaiting, errProxyUnavailable, errProxyProtocol} {
		if !RetryStartup(err) {
			t.Errorf("should wait for %v", err)
		}
	}
	for _, err := range []error{ErrReconnectChanged, errProxyAuthentication, errProxyUnsupported, errProxyRestore, errProxyChanged} {
		if RetryStartup(err) {
			t.Errorf("needs user review: %v", err)
		}
	}
}
