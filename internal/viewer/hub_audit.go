package viewer

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lanremote/internal/signaling"
)

const (
	hubAuditFileName     = "mcp-hub-audit.jsonl"
	maxHubAuditEntries   = 200
	maxHubAuditFileBytes = 2 << 20 // 2 MiB rolling cap
)

// HubAuditEntry records one sanitized AI Hub event. Raw typed text, clipboard
// contents, window titles, pairing links, and tokens are NEVER recorded.
type HubAuditEntry struct {
	Timestamp  string `json:"timestamp"`
	Caller     string `json:"caller,omitempty"`
	DeviceID   string `json:"deviceId,omitempty"`
	DeviceName string `json:"deviceName,omitempty"`
	Action     string `json:"action"`
	Summary    string `json:"summary,omitempty"`
	Outcome    string `json:"outcome"` // "ok", "blocked", "paused", "error"
	Detail     string `json:"detail,omitempty"`
}

func (m *hubManager) auditFilePath() string {
	if strings.TrimSpace(m.configDir) == "" {
		return ""
	}
	return filepath.Join(m.configDir, hubAuditFileName)
}

func (m *hubManager) loadAuditFromDisk() {
	path := m.auditFilePath()
	if path == "" {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	var loaded []HubAuditEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16<<10), 64<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry HubAuditEntry
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Action != "" {
			loaded = append(loaded, entry)
			if len(loaded) > maxHubAuditEntries {
				loaded = loaded[len(loaded)-maxHubAuditEntries:]
			}
		}
	}
	if len(loaded) == 0 {
		return
	}
	m.auditMu.Lock()
	m.auditEntries = loaded
	m.auditMu.Unlock()
}

func (m *hubManager) recordAudit(entry HubAuditEntry) {
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if len(entry.Summary) > 160 {
		entry.Summary = entry.Summary[:160]
	}
	if len(entry.Detail) > 160 {
		entry.Detail = entry.Detail[:160]
	}
	if entry.Outcome == "" {
		entry.Outcome = "ok"
	}

	m.auditMu.Lock()
	m.auditEntries = append(m.auditEntries, entry)
	if len(m.auditEntries) > maxHubAuditEntries {
		m.auditEntries = append([]HubAuditEntry(nil), m.auditEntries[len(m.auditEntries)-maxHubAuditEntries:]...)
	}
	path := m.auditFilePath()
	m.appendAuditFileLocked(path, entry)
	m.auditMu.Unlock()
}

func (m *hubManager) appendAuditFileLocked(path string, entry HubAuditEntry) {
	if path == "" {
		return
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line)) > maxHubAuditFileBytes {
		m.compactAuditFileLocked(path)
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

func (m *hubManager) compactAuditFileLocked(path string) {
	var buf strings.Builder
	for _, e := range m.auditEntries {
		if raw, err := json.Marshal(e); err == nil {
			buf.Write(raw)
			buf.WriteByte('\n')
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(buf.String()), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (m *hubManager) recentAudit(limit int) []HubAuditEntry {
	if limit <= 0 || limit > maxHubAuditEntries {
		limit = 50
	}
	m.auditMu.Lock()
	defer m.auditMu.Unlock()
	total := len(m.auditEntries)
	if total == 0 {
		return []HubAuditEntry{}
	}
	start := 0
	if total > limit {
		start = total - limit
	}
	// Return newest-first for UI convenience.
	slice := m.auditEntries[start:]
	out := make([]HubAuditEntry, len(slice))
	for i := range slice {
		out[i] = slice[len(slice)-1-i]
	}
	return out
}

func (m *hubManager) handleLocalAudit(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	signaling.JSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"entries": m.recentAudit(limit),
	})
}
