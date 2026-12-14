//go:build darwin

package netinfo

import (
	"context"
	"os/exec"
	"strings"
)

const macAirportBin = "/System/Library/PrivateFrameworks/Apple80211.framework/Versions/Current/Resources/airport"

func platformNetworkDiagnostics(ctx context.Context) *NetworkDiagnostics {
	d := &NetworkDiagnostics{}
	ifaces := platformInterfaces()
	for _, iface := range ifaces {
		if iface.Link == WiFi && d.Interface == "" {
			d.Interface = iface.Name
		}
		if iface.Link == Wired && iface.Addr.IsValid() && iface.Addr.Is4() && !iface.Addr.IsLinkLocalUnicast() {
			d.WiredBackup = true
		}
	}

	// 1. Wi-Fi band, channel, RSSI, noise, TxRate (airport -I fast path, system_profiler fallback).
	if out, err := exec.CommandContext(ctx, macAirportBin, "-I").Output(); err == nil {
		parseAirportOutput(string(out), d)
	}
	if d.WiFiBand == "" && d.RSSI == 0 {
		if out, err := exec.CommandContext(ctx, "/usr/sbin/system_profiler", "SPAirPortDataType").Output(); err == nil {
			parseSystemProfilerAirPort(string(out), d)
		}
	}

	// 2. AirDrop discoverable mode (read-only user defaults, no sudo).
	if out, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "com.apple.sharingd", "DiscoverableMode").Output(); err == nil {
		d.AirDrop = parseAirDropMode(string(out))
	}

	// 3. Handoff advertising preference (read-only user defaults, no sudo).
	if out, err := exec.CommandContext(ctx, "/usr/bin/defaults", "-currentHost", "read", "com.apple.coreservices.useractivityd", "ActivityAdvertisingAllowed").Output(); err == nil {
		val := strings.TrimSpace(string(out))
		if val == "1" || strings.EqualFold(val, "true") {
			v := true
			d.Handoff = &v
		} else if val == "0" || strings.EqualFold(val, "false") {
			v := false
			d.Handoff = &v
		}
	}

	// 4. AWDL interface status (awdl0).
	if out, err := exec.CommandContext(ctx, "/sbin/ifconfig", "awdl0").Output(); err == nil {
		if up, active, ok := parseAWDLOutput(string(out)); ok {
			d.AWDLUp = &up
			d.AWDLActive = &active
		}
	}

	// 5. Power source and Low Power Mode.
	if out, err := exec.CommandContext(ctx, "/usr/bin/pmset", "-g", "batt").Output(); err == nil {
		d.PowerSource = parsePMSetBatt(string(out))
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/pmset", "-g").Output(); err == nil {
		d.LowPower = parsePMSetLowPower(string(out))
	}

	return d
}
