package netinfo

import (
	"strings"
	"testing"
)

func TestParseAirportOutput(t *testing.T) {
	sample := `
     agrCtlRSSI: -76
     agrExtRSSI: 0
    agrCtlNoise: -91
    agrExtNoise: 0
          state: running
        op mode: station
     lastTxRate: 144
        maxRate: 217
lastAssocStatus: 0
    802.11 auth: open
      link auth: wpa2-psk
          BSSID: aa:bb:cc:dd:ee:ff
           SSID: HomeWiFi
            MCS: 15
  guardInterval: 400
            NSS: 2
        channel: 11,20
`
	var d NetworkDiagnostics
	parseAirportOutput(sample, &d)
	if d.RSSI != -76 || d.Noise != -91 || d.TxRateMbps != 144 || d.Channel != 11 || d.WiFiBand != "2.4GHz" {
		t.Fatalf("unexpected parsed airport output: %+v", d)
	}
	hint := d.BuildHint()
	if !strings.Contains(hint, "2.4GHz") {
		t.Fatalf("expected 2.4GHz hint, got %q", hint)
	}
}

func TestParseSystemProfilerAirPort(t *testing.T) {
	sample := `Wi-Fi:
      Interfaces:
        en0:
          Card Type: Wi-Fi
          Current Network Information:
            Home5G:
              PHY Mode: 802.11ac
              Channel: 149 (5GHz, 80MHz)
              Signal / Noise: -58 dBm / -94 dBm
              Transmit Rate: 866
          Other Local Wi-Fi Networks:
            Neighbor:
              Channel: 6 (2GHz, 20MHz)
              Signal / Noise: -85 dBm / -90 dBm
`
	var d NetworkDiagnostics
	parseSystemProfilerAirPort(sample, &d)
	if d.WiFiBand != "5GHz" || d.Channel != 149 || d.RSSI != -58 || d.Noise != -94 || d.TxRateMbps != 866 {
		t.Fatalf("unexpected parsed system_profiler output: %+v", d)
	}
	if got := d.BuildHint(); got != "" {
		t.Fatalf("healthy 5GHz link should have no hint, got %q", got)
	}
}

func TestParseAWDLAndAirDropHints(t *testing.T) {
	up, active, ok := parseAWDLOutput("awdl0: flags=8943<UP,BROADCAST,RUNNING,PROMISC,SIMPLEX,MULTICAST> mtu 1500\n\tstatus: active\n")
	if !ok || !up || !active {
		t.Fatalf("parseAWDLOutput = up=%v active=%v ok=%v", up, active, ok)
	}
	if got := parseAirDropMode("Contacts Only\n"); got != "contacts" {
		t.Fatalf("parseAirDropMode = %q", got)
	}
	if got := parseAirDropMode("Off\n"); got != "off" {
		t.Fatalf("parseAirDropMode = %q", got)
	}
	d := NetworkDiagnostics{
		WiFiBand:   "5GHz",
		Channel:    36,
		RSSI:       -60,
		Noise:      -92,
		TxRateMbps: 866,
		AirDrop:    "everyone",
		AWDLUp:     &up,
		AWDLActive: &active,
	}
	hint := d.BuildHint()
	if !strings.Contains(hint, "AirDrop") {
		t.Fatalf("expected AirDrop/AWDL hint, got %q", hint)
	}
	summary := d.FormatSummary()
	if !strings.Contains(summary, "Wi-Fi=5GHz(ch36)") || !strings.Contains(summary, "AirDrop=everyone") || !strings.Contains(summary, "awdl0=active") {
		t.Fatalf("unexpected summary: %q", summary)
	}
}

func TestParsePMSet(t *testing.T) {
	if got := parsePMSetBatt("Now drawing from 'AC Power'\n"); got != "ac" {
		t.Fatalf("parsePMSetBatt = %q", got)
	}
	if got := parsePMSetBatt("Now drawing from 'Battery Power'\n"); got != "battery" {
		t.Fatalf("parsePMSetBatt = %q", got)
	}
	if !parsePMSetLowPower("System-wide power settings:\n lowpowermode         1\n") {
		t.Fatal("expected lowpowermode=true")
	}
	if parsePMSetLowPower("System-wide power settings:\n lowpowermode         0\n") {
		t.Fatal("expected lowpowermode=false")
	}
}
