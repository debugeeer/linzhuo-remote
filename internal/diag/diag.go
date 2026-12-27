// Package diag provides local log storage/summarization and authenticated LAN
// diagnostic log retrieval across Linzhuo devices.
package diag

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

const (
	DefaultLines  = 300
	MaxLines      = 2000
	maxReadBytes  = 1 << 20 // 1 MiB tail window per device
	maxRespBytes  = 2 << 20 // 2 MiB HTTP response limit
	ringCapacity  = 2500
	tailTelemetry = 12
)

var (
	processStart = time.Now()

	reInvite  = regexp.MustCompile(`lanremote://[^\s"'<>]+`)
	reBearer  = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]+`)
	reDesktop = regexp.MustCompile(`([#?&](?:desktop|share)=)[A-Za-z0-9._~+/=-]+`)
)

// PeerInfo describes a discovered LAN Linzhuo peer.
type PeerInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint,omitempty"`
	MAC         string `json:"mac,omitempty"`
}

// ConsoleReport is a point-in-time observation in the service agent's session.
// A file version alone does not prove the corresponding GUI finished starting.
type ConsoleReport struct {
	State             string `json:"state"`
	PID               uint32 `json:"pid,omitempty"`
	ImageVersion      string `json:"imageVersion,omitempty"`
	RelayAdvertised   bool   `json:"relayAdvertised,omitempty"`
	RelayStatusRead   bool   `json:"relayStatusRead,omitempty"`
	RelayState        string `json:"relayState,omitempty"`
	RelayVerification string `json:"relayVerification,omitempty"`
	ProxyAppRunning   *bool  `json:"proxyAppRunning,omitempty"`
}

// RelayReadback is an in-memory summary, never a copy of the local proxy
// configuration. Keep credentials, addresses, service names and errors local.
type RelayReadback struct {
	State        string `json:"state"`
	Verification string `json:"verification,omitempty"`
	Change       string `json:"change,omitempty"`
}

// Safe also applies to older or untrusted peers before rendering CLI output.
func (r RelayReadback) Safe() RelayReadback {
	switch r.State {
	case "off", "active", "paused", "suspended", "pending", "failed":
	default:
		r.State = "unknown"
	}
	switch r.Verification {
	case "ok", "failed":
	default:
		r.Verification = ""
	}
	switch r.Change {
	case "http", "https", "socks", "pac", "auto-detect", "bypass", "auth", "service", "unknown":
	default:
		r.Change = ""
	}
	return r
}

// NodeReport is the diagnostic payload returned by GET /logs on any LAN node.
type NodeReport struct {
	Device      string                      `json:"device"`
	Version     string                      `json:"version"`
	BuildID     string                      `json:"buildId,omitempty"`
	OS          string                      `json:"os"`
	Arch        string                      `json:"arch"`
	PID         int                         `json:"pid"`
	Address     string                      `json:"address,omitempty"`
	Link        string                      `json:"link,omitempty"`
	Network     *netinfo.NetworkDiagnostics `json:"network,omitempty"`
	State       string                      `json:"state,omitempty"`
	ActivePeer  string                      `json:"activePeer,omitempty"`
	Display     string                      `json:"display,omitempty"`
	VDD         string                      `json:"vdd,omitempty"`
	ServiceMode bool                        `json:"serviceMode,omitempty"`
	Console     *ConsoleReport              `json:"console,omitempty"`
	Relay       *RelayReadback              `json:"relay,omitempty"`
	Paste       *PasteReport                `json:"paste,omitempty"`
	// Read-only eligibility and opt-in only. Never include the authorized identity.
	CurtainCheck    string     `json:"curtainCheck,omitempty"`
	CurtainOptIn    bool       `json:"curtainOptIn,omitempty"`
	MicDevice       string     `json:"micDevice,omitempty"`
	MicProblem      string     `json:"micProblem,omitempty"`
	MicRenderFrames uint64     `json:"micRenderFrames,omitempty"`
	MicRenderAgeMS  int64      `json:"micRenderAgeMs,omitempty"`
	UptimeSec       int64      `json:"uptimeSec"`
	Now             string     `json:"now"`
	LogPath         string     `json:"logPath,omitempty"`
	Mode            string     `json:"mode"`
	TotalLines      int        `json:"totalLines"`
	Peers           []PeerInfo `json:"peers,omitempty"`
	Lines           []string   `json:"lines"`
	Local           bool       `json:"local,omitempty"`
	Error           string     `json:"error,omitempty"`
}

// PeersSnapshot is written locally by a running desktop instance so CLI tools
// on the same machine can discover peers without conflicting on UDP port 48732.
type PeersSnapshot struct {
	OwnerPID  int        `json:"ownerPid"`
	UpdatedAt time.Time  `json:"updatedAt"`
	Version   string     `json:"version"`
	Self      PeerInfo   `json:"self"`
	Peers     []PeerInfo `json:"peers"`
}

// UptimeSeconds returns seconds elapsed since this process started.
func UptimeSeconds() int64 {
	return max(int64(time.Since(processStart).Seconds()), 0)
}

// Sanitize strips pairing links, bearer tokens, and desktop capability keys
// from a log line so diagnostic sharing never leaks credentials.
func Sanitize(line string) string {
	line = reInvite.ReplaceAllString(line, "lanremote://[REDACTED]")
	line = reBearer.ReplaceAllString(line, "Bearer [REDACTED]")
	line = reDesktop.ReplaceAllString(line, "${1}[REDACTED]")
	return line
}

var (
	storeMu sync.Mutex
	logPath string
	ring    = newLineRing(ringCapacity)
)

type lineRing struct {
	lines []string
	head  int
	count int
	part  bytes.Buffer
}

func newLineRing(capLines int) *lineRing {
	return &lineRing{lines: make([]string, capLines)}
}

func (r *lineRing) Write(p []byte) (int, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	for _, b := range p {
		if b == '\n' {
			line := strings.TrimRight(r.part.String(), "\r")
			r.part.Reset()
			if line != "" {
				r.push(line)
			}
			continue
		}
		if r.part.Len() < 8192 {
			r.part.WriteByte(b)
		}
	}
	return len(p), nil
}

func (r *lineRing) push(line string) {
	if len(r.lines) == 0 {
		return
	}
	if r.count < len(r.lines) {
		r.lines[(r.head+r.count)%len(r.lines)] = line
		r.count++
		return
	}
	r.lines[r.head] = line
	r.head = (r.head + 1) % len(r.lines)
}

func (r *lineRing) snapshot() []string {
	storeMu.Lock()
	defer storeMu.Unlock()
	out := make([]string, 0, r.count+1)
	for i := range r.count {
		out = append(out, r.lines[(r.head+i)%len(r.lines)])
	}
	if r.part.Len() > 0 {
		if tail := strings.TrimRight(r.part.String(), "\r"); tail != "" {
			out = append(out, tail)
		}
	}
	return out
}

// CaptureWriter tees log output into both downstream (when non-nil) and the
// in-memory diagnostic ring buffer.
func CaptureWriter(downstream io.Writer) io.Writer {
	if downstream == nil {
		return ring
	}
	return io.MultiWriter(downstream, ring)
}

// SetLogFile records the rotating log file path used by ReadLines.
func SetLogFile(path string) {
	storeMu.Lock()
	logPath = path
	storeMu.Unlock()
}

// LogFile returns the configured local log file path, if any.
func LogFile() string {
	storeMu.Lock()
	defer storeMu.Unlock()
	return logPath
}

// DefaultLogFile returns the standard desktop log path under os.UserCacheDir.
func DefaultLogFile() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cache, "Linzhuo", "logs", "linzhuo.log")
}

// PeersSnapshotPath returns the standard peers snapshot path under os.UserCacheDir.
func PeersSnapshotPath() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cache, "Linzhuo", "peers.json")
}

// ServiceDataDir returns the shared ProgramData directory used by the Windows
// unattended LinzhuoService (readable by both LocalSystem and normal users).
func ServiceDataDir() string {
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "Linzhuo")
	}
	return ""
}

// ServicePeersSnapshotPath returns the shared peers.json written by LinzhuoService.
func ServicePeersSnapshotPath() string {
	dir := ServiceDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "peers.json")
}

// ServiceStatusPath returns the shared service-status.json written by LinzhuoService.
func ServiceStatusPath() string {
	dir := ServiceDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "service-status.json")
}

// NormalizeMode clamps the requested log mode to "summary" or "raw".
func NormalizeMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "raw") {
		return "raw"
	}
	return "summary"
}

// NormalizeLimit clamps the requested line count to [1, MaxLines].
func NormalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultLines
	}
	if limit > MaxLines {
		return MaxLines
	}
	return limit
}

// ReadLines is for the running process. A slow disk can be many records
// behind the live ring. Keep pre-launch history, never duplicate its tail.
func ReadLines(mode string, limit int) ([]string, int) {
	path := LogFile()
	live := ring.snapshot()
	if path != "" && len(live) < ringCapacity &&
		(NormalizeMode(mode) != "raw" || len(live) < NormalizeLimit(limit)) {
		disk, _ := readFileTailLines(path, maxReadBytes)
		// Snapshot again since the worker may have flushed during the read.
		live = withLiveTail(disk, ring.snapshot())
	}
	for i, remaining := len(live)-1, maxReadBytes; i >= 0; i-- {
		remaining -= len(live[i]) + 1
		if remaining < 0 {
			live = live[i+1:]
			break
		}
	}
	return FilterLines(live, mode, limit), len(live)
}

func withLiveTail(disk, live []string) []string {
	if len(live) == 0 {
		return disk
	}
	// The first timestamped startup record marks the current run. If a
	// rotation has already discarded it, look for the newest flushed record.
	for i := len(disk) - 1; i >= 0; i-- {
		if disk[i] == live[0] {
			return append(disk[:i], live...)
		}
	}
	if len(disk) > 0 {
		for j := len(live) - 1; j >= 0; j-- {
			if disk[len(disk)-1] == live[j] {
				return append(disk, live[j+1:]...)
			}
		}
	}
	return append(disk, live...)
}

// ReadLinesFromFile reads sanitized recent log lines from path (or the
// in-memory ring when path is empty).
func ReadLinesFromFile(path, mode string, limit int) ([]string, int) {
	mode = NormalizeMode(mode)
	limit = NormalizeLimit(limit)
	var all []string
	if path != "" {
		if lines, ok := readFileTailLines(path, maxReadBytes); ok {
			all = lines
		}
	}
	if len(all) == 0 {
		all = ring.snapshot()
	}
	return FilterLines(all, mode, limit), len(all)
}

func isTelemetryLine(line string) bool {
	return strings.Contains(line, "[video-tx]") || strings.Contains(line, "[viewer-rx]")
}

// FilterLines selects either raw tail lines or a diagnostic summary that keeps
// all non-telemetry events plus the latest telemetry heartbeats in order.
func FilterLines(all []string, mode string, limit int) []string {
	mode = NormalizeMode(mode)
	limit = NormalizeLimit(limit)
	if len(all) == 0 {
		return []string{}
	}
	if mode == "raw" {
		start := max(len(all)-limit, 0)
		out := make([]string, 0, len(all)-start)
		for _, line := range all[start:] {
			out = append(out, Sanitize(line))
		}
		return out
	}

	type indexed struct {
		idx  int
		text string
	}
	var events []indexed
	var tele []indexed
	for i, line := range all {
		if isTelemetryLine(line) {
			tele = append(tele, indexed{idx: i, text: line})
		} else {
			events = append(events, indexed{idx: i, text: line})
		}
	}
	teleLimit := min(tailTelemetry, max(limit/3, 1))
	if len(tele) > teleLimit {
		tele = tele[len(tele)-teleLimit:]
	}
	eventBudget := max(limit-len(tele), 0)
	if len(events) > eventBudget {
		events = events[len(events)-eventBudget:]
	}
	out := make([]string, 0, len(events)+len(tele))
	ei, ti := 0, 0
	for ei < len(events) || ti < len(tele) {
		if ti >= len(tele) || (ei < len(events) && events[ei].idx < tele[ti].idx) {
			out = append(out, Sanitize(events[ei].text))
			ei++
		} else {
			out = append(out, Sanitize(tele[ti].text))
			ti++
		}
	}
	return out
}

// ServiceLogTail reads only the service file, never the GUI ring buffer.
func ServiceLogTail(path string) ([]string, bool) {
	return readFileTailLines(path, maxReadBytes)
}

func readFileTailLines(path string, maxBytes int64) ([]string, bool) {
	cur, ok := readTailBytes(path, maxBytes)
	if !ok {
		return nil, false
	}
	var combined []byte
	if int64(len(cur)) < maxBytes/4 {
		if old, oldOK := readTailBytes(path+".old", maxBytes-int64(len(cur))); oldOK && len(old) > 0 {
			combined = append(combined, old...)
			if len(combined) > 0 && combined[len(combined)-1] != '\n' {
				combined = append(combined, '\n')
			}
		}
	}
	combined = append(combined, cur...)
	raw := strings.Split(strings.ReplaceAll(string(combined), "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, true
}

func readTailBytes(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false
	}
	size := info.Size()
	if size == 0 {
		return nil, true
	}
	truncated := false
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, false
		}
		truncated = true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, false
	}
	if truncated {
		// Drop the potentially partial leading line after seeking mid-file.
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	return data, true
}

// WritePeersSnapshot atomically persists the current discovery snapshot.
func WritePeersSnapshot(path string, snap PeersSnapshot) error {
	if path == "" {
		return nil
	}
	dirMode := os.FileMode(0o700)
	fileMode := os.FileMode(0o600)
	if svcDir := ServiceDataDir(); svcDir != "" && strings.HasPrefix(strings.ToLower(path), strings.ToLower(svcDir)) {
		dirMode = 0o755
		fileMode = 0o644
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, fileMode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(path, data, 0o600)
	}
	return nil
}

// ReadPeersSnapshot loads the local discovery snapshot written by a running app.
func ReadPeersSnapshot(path string) (PeersSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return PeersSnapshot{}, err
	}
	var snap PeersSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return PeersSnapshot{}, err
	}
	return snap, nil
}

// RemovePeersSnapshotIfOwner removes the snapshot file only if owned by pid.
func RemovePeersSnapshotIfOwner(path string, pid int) {
	if path == "" || pid <= 0 {
		return
	}
	snap, err := ReadPeersSnapshot(path)
	if err == nil && snap.OwnerPID == pid {
		_ = os.Remove(path)
	}
}

// PeerInvite builds a fingerprint-pinned pairing.Invite from a discovery address and hex fingerprint.
func PeerInvite(address, fingerprintHex string) (pairing.Invite, error) {
	addr, err := netip.ParseAddrPort(strings.TrimSpace(address))
	if err != nil || !pairing.IsLocal(addr.Addr()) || addr.Port() == 0 {
		return pairing.Invite{}, fmt.Errorf("invalid LAN address %q", address)
	}
	fp, err := hex.DecodeString(strings.TrimSpace(fingerprintHex))
	var invite pairing.Invite
	if err != nil || len(fp) != len(invite.Fingerprint) {
		return pairing.Invite{}, errors.New("invalid peer TLS fingerprint")
	}
	invite.Address = addr
	copy(invite.Fingerprint[:], fp)
	return invite, nil
}

// FetchPeerLogs fetches GET /logs from a LAN peer over TLS 1.3 with certificate
// SHA-256 fingerprint pinning.
func FetchPeerLogs(ctx context.Context, peer pairing.Invite, mode string, lines int) (NodeReport, error) {
	mode = NormalizeMode(mode)
	lines = NormalizeLimit(lines)
	endpoint := "https://" + peer.Authority() + "/logs?mode=" + url.QueryEscape(mode) + "&lines=" + strconv.Itoa(lines)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return NodeReport{}, err
	}
	if peer.Token != "" {
		req.Header.Set("Authorization", "Bearer "+peer.Token)
	}
	transport := &http.Transport{
		DialContext:         peer.DialContext,
		TLSClientConfig:     peer.TLSConfig(),
		TLSHandshakeTimeout: 3 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return NodeReport{}, errors.New("设备证书指纹已变化，请刷新设备列表后重试")
		}
		return NodeReport{}, fmt.Errorf("无法拉取 %s 的日志：%w", peer.Authority(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return NodeReport{}, errors.New("此设备未提供远程日志（HTTP 404）")
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return NodeReport{}, fmt.Errorf("拉取日志失败 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes+1))
	if err != nil {
		return NodeReport{}, err
	}
	if len(data) > maxRespBytes {
		return NodeReport{}, errors.New("日志响应体积超出限制")
	}
	var report NodeReport
	if err := json.Unmarshal(data, &report); err != nil {
		return NodeReport{}, fmt.Errorf("解析日志响应失败：%w", err)
	}
	return report, nil
}

// FormatBundle formats multiple NodeReports into a unified plain-text diagnostic bundle.
func FormatBundle(reports []NodeReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== 邻桌 Linzhuo 局域网诊断日志 (%s, 共 %d 台设备) ===\n", time.Now().Format(time.RFC3339), len(reports))
	for _, r := range reports {
		role := "远端设备"
		if r.Local {
			role = "本机"
		}
		fmt.Fprintf(&b, "\n============================================================\n")
		fmt.Fprintf(&b, "[%s] %s (%s)\n", role, r.Device, r.Address)
		if r.Error != "" {
			fmt.Fprintf(&b, "状态: 拉取失败 -> %s\n", r.Error)
			continue
		}
		fmt.Fprintf(&b, "版本: v%s | 系统: %s/%s | 网络: %s | 状态: %s | PID: %d | 运行: %ds\n",
			r.Version, r.OS, r.Arch, r.Link, r.State, r.PID, r.UptimeSec)
		if r.ActivePeer != "" {
			fmt.Fprintf(&b, "当前接入主控: %s\n", r.ActivePeer)
		}
		if r.Display != "" {
			fmt.Fprintf(&b, "显示与桌面: %s\n", r.Display)
		}
		if r.Network != nil && r.Network.Summary != "" {
			fmt.Fprintf(&b, "无线与系统网络体检: %s\n", r.Network.Summary)
			if r.Network.Hint != "" {
				fmt.Fprintf(&b, "网络优化建议: %s\n", r.Network.Hint)
			}
		}
		if r.VDD != "" || r.ServiceMode {
			svcLabel := "普通用户模式"
			if r.ServiceMode {
				svcLabel = "无人值守系统服务 (LocalSystem)"
			}
			vddLabel := r.VDD
			if vddLabel == "" {
				vddLabel = "未安装"
			}
			fmt.Fprintf(&b, "运行模式: %s | 虚拟显示器: %s\n", svcLabel, vddLabel)
		}
		if r.MicDevice != "" || r.MicProblem != "" {
			fmt.Fprintf(&b, "虚拟麦克风: %s (问题: %s)\n", r.MicDevice, r.MicProblem)
		}
		if len(r.Peers) > 0 {
			var peerDesc []string
			for _, p := range r.Peers {
				peerDesc = append(peerDesc, fmt.Sprintf("%s(%s)", p.Name, p.Address))
			}
			fmt.Fprintf(&b, "已发现附近设备(%d): %s\n", len(r.Peers), strings.Join(peerDesc, ", "))
		}
		fmt.Fprintf(&b, "日志模式: %s | 显示 %d / 总读取 %d 行\n", r.Mode, len(r.Lines), r.TotalLines)
		fmt.Fprintf(&b, "------------------------------------------------------------\n")
		for _, line := range r.Lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
