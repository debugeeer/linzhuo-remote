package netinfo

import (
	"bufio"
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NetworkDiagnostics captures read-only local wireless and OS radio state
// useful for diagnosing LAN remote-desktop packet loss and jitter.
// No administrator/sudo privileges are required.
type NetworkDiagnostics struct {
	Interface   string  `json:"interface,omitempty"`
	WiFiBand    string  `json:"wifiBand,omitempty"`    // "2.4GHz", "5GHz", "6GHz", ""
	Channel     int     `json:"channel,omitempty"`     // e.g. 11, 36, 149
	RSSI        int     `json:"rssi,omitempty"`        // dBm, e.g. -65 (0 if unknown)
	Noise       int     `json:"noise,omitempty"`       // dBm, e.g. -92 (0 if unknown)
	TxRateMbps  float64 `json:"txRateMbps,omitempty"`  // negotiated PHY rate in Mbps
	AirDrop     string  `json:"airDrop,omitempty"`     // "off", "contacts", "everyone", ""
	Handoff     *bool   `json:"handoff,omitempty"`     // nil if unknown
	AWDLUp      *bool   `json:"awdlUp,omitempty"`      // true if awdl0 is UP/RUNNING or active
	AWDLActive  *bool   `json:"awdlActive,omitempty"`  // true if awdl0 reports status: active
	WiredBackup bool    `json:"wiredBackup,omitempty"` // true if a wired NIC also has a private IPv4
	PowerSource string  `json:"powerSource,omitempty"` // "ac", "battery", ""
	LowPower    bool    `json:"lowPower,omitempty"`    // macOS Low Power Mode
	Summary     string  `json:"summary,omitempty"`     // compact human-readable one-liner
	Hint        string  `json:"hint,omitempty"`        // actionable optimization suggestion (empty if healthy)
}

var (
	diagMu      sync.Mutex
	diagCached  *NetworkDiagnostics
	diagFetched time.Time
)

const diagCacheTTL = 20 * time.Second

// ProbeNetworkDiagnostics returns read-only host radio/Wi-Fi diagnostics on
// platforms that support it (currently macOS). Results are cached briefly so
// repeated calls from /logs or adaptive congestion hooks never stall video.
func ProbeNetworkDiagnostics(ctx context.Context) *NetworkDiagnostics {
	diagMu.Lock()
	if diagCached != nil && time.Since(diagFetched) < diagCacheTTL {
		cp := *diagCached
		diagMu.Unlock()
		return &cp
	}
	diagMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	d := platformNetworkDiagnostics(probeCtx)
	if d == nil {
		return nil
	}
	d.Summary = d.FormatSummary()
	d.Hint = d.BuildHint()

	diagMu.Lock()
	cp := *d
	diagCached = &cp
	diagFetched = time.Now()
	diagMu.Unlock()
	return d
}

// FormatSummary renders a concise single-line summary for logs and reports.
func (d *NetworkDiagnostics) FormatSummary() string {
	if d == nil {
		return ""
	}
	var parts []string
	if d.WiFiBand != "" {
		if d.Channel > 0 {
			parts = append(parts, fmt.Sprintf("Wi-Fi=%s(ch%d)", d.WiFiBand, d.Channel))
		} else {
			parts = append(parts, "Wi-Fi="+d.WiFiBand)
		}
	} else if d.Channel > 0 {
		parts = append(parts, fmt.Sprintf("ch=%d", d.Channel))
	}
	if d.RSSI != 0 {
		if d.Noise != 0 {
			parts = append(parts, fmt.Sprintf("RSSI=%d/%ddBm", d.RSSI, d.Noise))
		} else {
			parts = append(parts, fmt.Sprintf("RSSI=%ddBm", d.RSSI))
		}
	}
	if d.TxRateMbps > 0 {
		parts = append(parts, fmt.Sprintf("Tx=%.0fMbps", d.TxRateMbps))
	}
	if d.AirDrop != "" {
		parts = append(parts, "AirDrop="+d.AirDrop)
	}
	if d.Handoff != nil {
		if *d.Handoff {
			parts = append(parts, "Handoff=on")
		} else {
			parts = append(parts, "Handoff=off")
		}
	}
	if d.AWDLUp != nil {
		state := "down"
		if *d.AWDLUp {
			state = "up"
			if d.AWDLActive != nil && *d.AWDLActive {
				state = "active"
			}
		}
		parts = append(parts, "awdl0="+state)
	}
	if d.WiredBackup {
		parts = append(parts, "wiredBackup=true")
	}
	if d.PowerSource != "" {
		p := d.PowerSource
		if d.LowPower {
			p += "+lowpower"
		}
		parts = append(parts, "power="+p)
	} else if d.LowPower {
		parts = append(parts, "lowpower=true")
	}
	return strings.Join(parts, " ")
}

// BuildHint returns an actionable Chinese optimization tip if any high-risk
// wireless setting is detected, or "" when the local radio environment looks clean.
func (d *NetworkDiagnostics) BuildHint() string {
	if d == nil {
		return ""
	}
	var tips []string
	if d.WiredBackup {
		tips = append(tips, "检测到 Mac 已连接有线网口，建议在网络设置中将有线移到 Wi-Fi 之前")
	}
	if d.WiFiBand == "2.4GHz" {
		if d.Channel > 0 {
			tips = append(tips, fmt.Sprintf("Mac 当前连在 2.4GHz Wi-Fi（信道 %d），易丢包卡顿，建议切换 5GHz Wi-Fi 或插网线", d.Channel))
		} else {
			tips = append(tips, "Mac 当前连在 2.4GHz Wi-Fi，易丢包卡顿，建议切换 5GHz Wi-Fi 或插网线")
		}
	} else if d.RSSI != 0 && d.RSSI <= -72 {
		tips = append(tips, fmt.Sprintf("Mac Wi-Fi 信号较弱（%d dBm），易引发丢包卡顿，建议靠近路由器或换有线", d.RSSI))
	}
	airDropOn := d.AirDrop == "everyone" || d.AirDrop == "contacts"
	handoffOn := d.Handoff != nil && *d.Handoff
	awdlActive := d.AWDLActive != nil && *d.AWDLActive
	if airDropOn || handoffOn {
		tips = append(tips, "检测到 Mac 隔空投送（AirDrop）/ 接力处于开启状态，易引起 Wi-Fi 间歇断流，建议临时关闭")
	} else if awdlActive && d.WiFiBand == "5GHz" && d.Channel > 0 && d.Channel != 149 && d.Channel != 44 {
		tips = append(tips, fmt.Sprintf("Mac 底层无线直连（awdl0）处于活跃状态且当前 5GHz 信道为 %d，若仍偶发抖动建议将路由器 5GHz 信道改为 149 或插网线", d.Channel))
	} else if awdlActive && d.AirDrop == "" && d.Handoff == nil {
		tips = append(tips, "检测到 Mac 隔空投送（AirDrop）/ 接力处于开启状态，易引起 Wi-Fi 间歇断流，建议临时关闭")
	}
	if d.LowPower && len(tips) < 2 {
		tips = append(tips, "检测到 Mac 开启了低电量模式，可能限制 Wi-Fi 与编解码性能")
	}
	if len(tips) > 2 {
		tips = tips[:2]
	}
	return strings.Join(tips, "；")
}

func channelBand(ch int) string {
	switch {
	case ch >= 1 && ch <= 14:
		return "2.4GHz"
	case ch >= 32 && ch <= 177:
		return "5GHz"
	default:
		return ""
	}
}

// parseAirportOutput parses `/System/.../airport -I` output (macOS <= 14.3).
func parseAirportOutput(out string, d *NetworkDiagnostics) {
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "agrCtlRSSI":
			if n, err := strconv.Atoi(v); err == nil && n < 0 {
				d.RSSI = n
			}
		case "agrCtlNoise":
			if n, err := strconv.Atoi(v); err == nil && n < 0 {
				d.Noise = n
			}
		case "lastTxRate":
			if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
				d.TxRateMbps = f
			}
		case "channel":
			// Format: "149,80" or "11" or "36,+1"
			chStr, _, _ := strings.Cut(v, ",")
			if n, err := strconv.Atoi(strings.TrimSpace(chStr)); err == nil && n > 0 {
				d.Channel = n
				if b := channelBand(n); b != "" {
					d.WiFiBand = b
				}
			}
		}
	}
}

// parseSystemProfilerAirPort parses `system_profiler SPAirPortDataType` output
// (fallback for macOS 14.4+ where the airport CLI was removed).
func parseSystemProfilerAirPort(out string, d *NetworkDiagnostics) {
	inCurrent := false
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		raw := scanner.Text()
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "Current Network Information:") {
			inCurrent = true
			continue
		}
		if inCurrent && (strings.HasPrefix(line, "Other Local Wi-Fi Networks:") || strings.HasPrefix(line, "awdl0:")) {
			break
		}
		if !inCurrent {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "Channel":
			// Format: "149 (5GHz, 80MHz)" or "6 (2GHz, 20MHz)"
			fields := strings.Fields(v)
			if len(fields) > 0 {
				if n, err := strconv.Atoi(fields[0]); err == nil && n > 0 {
					d.Channel = n
					if b := channelBand(n); b != "" {
						d.WiFiBand = b
					}
				}
			}
			lower := strings.ToLower(v)
			switch {
			case strings.Contains(lower, "6ghz"):
				d.WiFiBand = "6GHz"
			case strings.Contains(lower, "5ghz"):
				d.WiFiBand = "5GHz"
			case strings.Contains(lower, "2ghz") || strings.Contains(lower, "2.4ghz"):
				d.WiFiBand = "2.4GHz"
			}
		case "Signal / Noise":
			// Format: "-65 dBm / -92 dBm"
			left, right, hasSlash := strings.Cut(v, "/")
			if hasSlash {
				if lf := strings.Fields(strings.TrimSpace(left)); len(lf) > 0 {
					if n, err := strconv.Atoi(lf[0]); err == nil && n < 0 {
						d.RSSI = n
					}
				}
				if rf := strings.Fields(strings.TrimSpace(right)); len(rf) > 0 {
					if n, err := strconv.Atoi(rf[0]); err == nil && n < 0 {
						d.Noise = n
					}
				}
			}
		case "Transmit Rate":
			if fields := strings.Fields(v); len(fields) > 0 {
				if f, err := strconv.ParseFloat(fields[0], 64); err == nil && f > 0 {
					d.TxRateMbps = f
				}
			}
		}
	}
}

func parseAirDropMode(out string) string {
	v := strings.ToLower(strings.TrimSpace(out))
	switch {
	case v == "off":
		return "off"
	case strings.Contains(v, "everyone"):
		return "everyone"
	case strings.Contains(v, "contacts"):
		return "contacts"
	default:
		return ""
	}
}

func parseAWDLOutput(out string) (up, active bool, ok bool) {
	if strings.TrimSpace(out) == "" {
		return false, false, false
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 0 {
		// e.g. "awdl0: flags=8943<UP,BROADCAST,RUNNING,PROMISC,SIMPLEX,MULTICAST> mtu 1500"
		if start := strings.IndexByte(lines[0], '<'); start >= 0 {
			if end := strings.IndexByte(lines[0][start:], '>'); end > 0 {
				flags := lines[0][start+1 : start+end]
				for _, f := range strings.Split(flags, ",") {
					if f == "UP" {
						up = true
						break
					}
				}
				ok = true
			}
		}
	}
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "status:") {
			val := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "status:")))
			active = val == "active"
			ok = true
		}
	}
	return up, active, ok
}

func parsePMSetBatt(out string) string {
	lower := strings.ToLower(out)
	switch {
	case strings.Contains(lower, "ac power"):
		return "ac"
	case strings.Contains(lower, "battery power"):
		return "battery"
	default:
		return ""
	}
}

func parsePMSetLowPower(out string) bool {
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		fields := strings.Fields(strings.ToLower(scanner.Text()))
		if len(fields) >= 2 && fields[0] == "lowpowermode" && fields[1] == "1" {
			return true
		}
	}
	return false
}
