package capture

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// DisplayInfo describes one active display available for remote capture.
type DisplayInfo struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	DeviceName string            `json:"deviceName,omitempty"`
	Primary    bool              `json:"primary"`
	Left       int               `json:"left"`
	Top        int               `json:"top"`
	Width      int               `json:"width"`
	Height     int               `json:"height"`
	Hz         int               `json:"hz,omitempty"`
	Scale      float64           `json:"scale,omitempty"`
	DisplayID  uint32            `json:"-"`
	Modes      []DisplayModeSpec `json:"modes,omitempty"`
}

// DisplayBounds describes the target display rectangle in desktop coordinates
// for mapping normalized [0, 1] pointer input onto a specific monitor.
type DisplayBounds struct {
	Left          int
	Top           int
	Width         int
	Height        int
	VirtualLeft   int
	VirtualTop    int
	VirtualWidth  int
	VirtualHeight int
	DisplayID     uint32
}

// FilterDisplayModes normalizes, deduplicates, and sorts candidate display modes.
// Modes smaller than 800x600, odd-dimensioned modes, or refresh rates below 24 Hz
// are excluded. For each unique Width x Height pair, the best refresh rate
// (preferring 60 Hz when available, otherwise highest <= 144 Hz) is kept.
func FilterDisplayModes(raw []DisplayModeSpec) []DisplayModeSpec {
	if len(raw) == 0 {
		return nil
	}
	type dim struct{ w, h int }
	best := make(map[dim]DisplayModeSpec, len(raw))
	preferHz := func(candidate, current int) bool {
		if current <= 0 {
			return true
		}
		// Prefer standard 60 Hz for remote desktop stability, otherwise higher <= 144 Hz.
		if candidate == 60 && current != 60 {
			return true
		}
		if current == 60 && candidate != 60 {
			return false
		}
		if candidate <= 144 && current > 144 {
			return true
		}
		if current <= 144 && candidate > 144 {
			return false
		}
		return candidate > current
	}
	for _, m := range raw {
		if m.Width < 800 || m.Height < 600 || m.Width > 7680 || m.Height > 4320 {
			continue
		}
		if m.Width%2 != 0 || m.Height%2 != 0 {
			continue
		}
		hz := m.Hz
		if hz == 0 {
			hz = 60
		}
		if hz < 24 || hz > 360 {
			continue
		}
		key := dim{m.Width, m.Height}
		prev, exists := best[key]
		if !exists || preferHz(hz, prev.Hz) {
			best[key] = DisplayModeSpec{Width: m.Width, Height: m.Height, Hz: hz}
		}
	}
	out := make([]DisplayModeSpec, 0, len(best))
	for _, m := range best {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		ai := out[i].Width * out[i].Height
		aj := out[j].Width * out[j].Height
		if ai != aj {
			return ai > aj
		}
		if out[i].Width != out[j].Width {
			return out[i].Width > out[j].Width
		}
		return out[i].Hz > out[j].Hz
	})
	const maxReportedModes = 24
	if len(out) > maxReportedModes {
		out = out[:maxReportedModes]
	}
	return out
}

// DisplayRestoreEntry stores the pre-session physical display mode for one monitor
// so it can be restored cleanly on disconnect or after an unexpected host crash.
type DisplayRestoreEntry struct {
	ID         string          `json:"id"`
	DeviceName string          `json:"deviceName,omitempty"`
	Original   DisplayModeSpec `json:"original"`
}

// DisplayModeGuard tracks temporary physical resolution changes during a session
// and mirrors the original modes to disk for crash-safe restoration.
type DisplayModeGuard struct {
	mu      sync.Mutex
	path    string
	entries map[string]DisplayRestoreEntry
}

// NewDisplayModeGuard creates a guard backed by path (defaults to the standard
// per-host state file when path is empty).
func NewDisplayModeGuard(path string) *DisplayModeGuard {
	if strings.TrimSpace(path) == "" {
		path = defaultDisplayRestorePath()
	}
	return &DisplayModeGuard{
		path:    path,
		entries: make(map[string]DisplayRestoreEntry),
	}
}

func defaultDisplayRestorePath() string {
	if runtime.GOOS == "windows" && IsRunningAsSystem() {
		progData := strings.TrimSpace(os.Getenv("ProgramData"))
		if progData == "" {
			progData = `C:\ProgramData`
		}
		return filepath.Join(progData, "Linzhuo", "display-restore.json")
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "Linzhuo", "display-restore.json")
	}
	return filepath.Join(os.TempDir(), "linzhuo-display-restore.json")
}

// RecordOriginal stores the display's original mode the first time it is altered
// in this session. Subsequent changes on the same display keep the original mode.
func (g *DisplayModeGuard) RecordOriginal(id, deviceName string, original DisplayModeSpec) error {
	if g == nil || id == "" || original.Width <= 0 || original.Height <= 0 {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.entries[id]; exists {
		return nil
	}
	g.entries[id] = DisplayRestoreEntry{
		ID:         id,
		DeviceName: deviceName,
		Original:   original,
	}
	return g.persistLocked()
}

// HasModified reports whether any display (or the specific display when id != "")
// currently has a temporary resolution awaiting restoration.
func (g *DisplayModeGuard) HasModified(id string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if id == "" {
		return len(g.entries) > 0
	}
	_, ok := g.entries[id]
	return ok
}

// OriginalMode returns the saved original mode for a modified display.
func (g *DisplayModeGuard) OriginalMode(id string) (DisplayRestoreEntry, bool) {
	if g == nil {
		return DisplayRestoreEntry{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.entries[id]
	return entry, ok
}

// ClearEntry removes a single display from the pending restore set after manual reset.
func (g *DisplayModeGuard) ClearEntry(id string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.entries[id]; !ok {
		return
	}
	delete(g.entries, id)
	_ = g.persistLocked()
}

// RestoreAll restores every modified display via applyFn and clears persisted state
// for entries that succeeded.
func (g *DisplayModeGuard) RestoreAll(applyFn func(entry DisplayRestoreEntry) error) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	snapshot := make([]DisplayRestoreEntry, 0, len(g.entries))
	for _, entry := range g.entries {
		snapshot = append(snapshot, entry)
	}
	g.mu.Unlock()

	if len(snapshot) == 0 {
		return nil
	}
	var errs []error
	restored := make([]string, 0, len(snapshot))
	for _, entry := range snapshot {
		if err := applyFn(entry); err != nil {
			errs = append(errs, err)
			continue
		}
		restored = append(restored, entry.ID)
	}
	g.mu.Lock()
	for _, id := range restored {
		delete(g.entries, id)
	}
	_ = g.persistLocked()
	g.mu.Unlock()
	return errors.Join(errs...)
}

func (g *DisplayModeGuard) persistLocked() error {
	if g.path == "" {
		return nil
	}
	if len(g.entries) == 0 {
		if err := os.Remove(g.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	list := make([]DisplayRestoreEntry, 0, len(g.entries))
	for _, e := range g.entries {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(g.path), 0o755); err != nil {
		return err
	}
	tmp := g.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, g.path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(g.path, data, 0o600)
	}
	return nil
}

// LoadPendingDisplayRestores reads any leftover display restore entries from a
// previous run that exited abnormally.
func LoadPendingDisplayRestores(path string) ([]DisplayRestoreEntry, error) {
	if strings.TrimSpace(path) == "" {
		path = defaultDisplayRestorePath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var entries []DisplayRestoreEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return entries, nil
}

// RecoverPendingDisplayRestore restores any display whose temporary resolution was
// left behind by an unclean process exit and removes the stale state file.
func RecoverPendingDisplayRestore(logger *log.Logger) {
	path := defaultDisplayRestorePath()
	entries, err := LoadPendingDisplayRestores(path)
	if err != nil || len(entries) == 0 {
		return
	}
	if !SupportsResolutionSwitch() {
		_ = os.Remove(path)
		return
	}
	for _, entry := range entries {
		if entry.Original.Width <= 0 || entry.Original.Height <= 0 {
			continue
		}
		if _, err := SetDisplayMode(entry.ID, entry.Original); err != nil {
			if logger != nil {
				logger.Printf("[display] 启动恢复原分辨率失败 (display=%s %dx%d@%dHz): %v",
					entry.ID, entry.Original.Width, entry.Original.Height, entry.Original.Hz, err)
			}
		} else if logger != nil {
			logger.Printf("[display] 已在启动时恢复上次异常中断前的原始分辨率 (display=%s %dx%d@%dHz)",
				entry.ID, entry.Original.Width, entry.Original.Height, entry.Original.Hz)
		}
	}
	_ = os.Remove(path)
}
