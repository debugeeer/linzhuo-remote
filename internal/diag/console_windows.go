//go:build windows

package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Session-local, lifetime-bound diagnostic markers. They carry no commands,
// paths, proxy configuration or credentials. Never use them for authorization.
type RelayReport struct {
	version, build                      string
	mu                                  sync.Mutex
	closed                              bool
	advertised, read, detail, freshness relayMarker
}

type relayMarker struct {
	stage  int
	handle windows.Handle
}

func NewRelayReport(version, build string) *RelayReport {
	return &RelayReport{version: version, build: build}
}

func markerName(pid uint32, version, build string, stage int) (*uint16, error) {
	return windows.UTF16PtrFromString(fmt.Sprintf(`Local\Linzhuo-Relay-%d-%s-%s-%d`, pid, version, build, stage))
}

func (r *RelayReport) Record(statusRead bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if statusRead {
		r.mark(&r.read, 1)
	} else {
		r.mark(&r.advertised, 0)
	}
}

func (r *RelayReport) mark(m *relayMarker, stage int) bool {
	if m.handle != 0 && m.stage == stage {
		return true
	}
	m.clear()
	name, err := markerName(uint32(os.Getpid()), r.version, r.build, stage)
	if err != nil {
		return false
	}
	handle, err := windows.CreateEvent(nil, 1, 1, name)
	if err != nil {
		if handle != 0 {
			windows.CloseHandle(handle)
		}
		return false
	}
	*m = relayMarker{stage, handle}
	return true
}

func (m *relayMarker) clear() {
	if m.handle != 0 {
		// A concurrent reader can still hold a reference when our handle closes.
		windows.ResetEvent(m.handle)
		windows.CloseHandle(m.handle)
		*m = relayMarker{}
	}
}

// Use one event for the entire tuple so readers never combine different polls.
// A separate coarse, monotonic heartbeat expires even if the GUI is suspended.
var relayStates = [...]string{"off", "online", "paused", "offline"}
var relayChecks = [...]string{"untested", "ok", "failed"}

const (
	relayHeartbeat     = 4 * time.Second
	relayHeartbeatBase = 32 // stages 0..1 are receipts, 2..25 are the state tuples
)

func relayStage(state, verification int, app bool) int {
	code := 2 + (state*len(relayChecks)+verification)*2
	if app {
		code++
	}
	return code
}

func (r *RelayReport) RecordState(state, verification string, app bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	i, j := slices.Index(relayStates[:], state), slices.Index(relayChecks[:], verification)
	if i < 0 || j < 0 || !r.mark(&r.detail, relayStage(i, j, app)) ||
		!r.mark(&r.freshness, relayHeartbeatBase+int(windows.DurationSinceBoot()/relayHeartbeat)) {
		r.clearStatus()
	}
}

func (r *RelayReport) clearStatus() {
	r.freshness.clear()
	r.detail.clear()
	r.read.clear()
}

// Close after the desktop HTTP server has stopped handling requests.
func (r *RelayReport) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.clearStatus()
	r.advertised.clear()
}

func reported(pid uint32, version, build string, stage int) bool {
	name, err := markerName(pid, version, build, stage)
	if err != nil {
		return false
	}
	h, err := windows.OpenEvent(windows.SYNCHRONIZE, false, name)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	state, err := windows.WaitForSingleObject(h, 0)
	return err == nil && state == windows.WAIT_OBJECT_0
}

func (c *ConsoleReport) readRelay(version, build string, uptime time.Duration) {
	c.RelayAdvertised = reported(c.PID, version, build, 0)
	c.RelayStatusRead = false
	c.RelayState, c.RelayVerification, c.ProxyAppRunning = "unknown", "unknown", nil
	if !reported(c.PID, version, build, 1) {
		return
	}
	// Accept at most the current and previous four buckets (16–20 seconds).
	tick := int(uptime / relayHeartbeat)
	for age := 0; age < 5 && age <= tick; age++ {
		if reported(c.PID, version, build, relayHeartbeatBase+tick-age) {
			c.RelayStatusRead = true
			break
		}
	}
	if !c.RelayStatusRead {
		return
	}
	for i, state := range relayStates {
		for j, verification := range relayChecks {
			for _, app := range []bool{false, true} {
				if reported(c.PID, version, build, relayStage(i, j, app)) {
					c.RelayState, c.RelayVerification, c.ProxyAppRunning = state, verification, &app
					return
				}
			}
		}
	}
}

// ReadConsole only observes this agent's interactive session. Report ambiguity
// rather than guessing when an updater, shortcut or second launch is in flight.
func ReadConsole(version, build string) (*ConsoleReport, bool) {
	unavailable := &ConsoleReport{State: "unavailable"}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return unavailable, false
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	var session uint32
	if windows.ProcessIdToSessionId(uint32(os.Getpid()), &session) != nil {
		return unavailable, false
	}
	var candidates []ConsoleReport
	inaccessible := false
	dwm := false
	for err = windows.Process32First(snap, &p); err == nil; err = windows.Process32Next(snap, &p) {
		if p.ProcessID == uint32(os.Getpid()) {
			continue
		}
		name := strings.ToLower(windows.UTF16ToString(p.ExeFile[:]))
		if imageState(name) == "unknown-image" && name != "dwm.exe" {
			continue
		}
		var sid uint32
		if windows.ProcessIdToSessionId(p.ProcessID, &sid) != nil || sid != session {
			continue
		}
		if name == "dwm.exe" {
			dwm = true
			continue
		}
		c := consoleCandidate(p.ProcessID)
		if c.State == "inaccessible" {
			inaccessible = true
			continue
		}
		if c.State == "system" {
			continue
		}
		c.readRelay(version, build, windows.DurationSinceBoot())
		candidates = append(candidates, c)
	}
	if err != windows.ERROR_NO_MORE_FILES || (len(candidates) == 0 && inaccessible) {
		return unavailable, dwm
	}
	return selectConsole(candidates), dwm
}

func selectConsole(candidates []ConsoleReport) *ConsoleReport {
	if len(candidates) == 0 {
		return &ConsoleReport{State: "not-running"}
	}
	if len(candidates) == 1 {
		return &candidates[0]
	}
	var primary *ConsoleReport
	for i := range candidates {
		if candidates[i].RelayAdvertised || candidates[i].RelayStatusRead {
			if primary != nil {
				return &ConsoleReport{State: "multiple"}
			}
			primary = &candidates[i]
		}
	}
	if primary != nil {
		return primary
	}
	return &ConsoleReport{State: "multiple"}
}

func consoleCandidate(pid uint32) ConsoleReport {
	c := ConsoleReport{PID: pid, State: "inaccessible"}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return c
	}
	defer windows.CloseHandle(proc)
	// A launcher in the user session also sees the service agent and
	// transient installer helpers. Neither is a desktop application.
	var token windows.Token
	if windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &token) != nil {
		return c
	}
	defer token.Close()
	owner, err := token.GetTokenUser()
	if err != nil {
		return c
	}
	if owner.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		c.State = "system"
		return c
	}
	c.State = "unknown-image"
	var path [1024]uint16
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(proc, 0, &path[0], &n) != nil {
		return c
	}
	file := windows.UTF16ToString(path[:n])
	file = strings.TrimPrefix(file, "\\\\?\\")
	file = strings.TrimPrefix(file, "\\??\\")
	c.State = imageState(file)
	if c.State == "candidate" || c.State == "replaced" {
		if v := DesktopBinaryVersion(file); v != "" && v[0] >= '0' && v[0] <= '9' {
			c.ImageVersion = v
		}
	}
	return c
}

func imageState(file string) string {
	name := strings.ToLower(filepath.Base(file))
	if strings.HasPrefix(name, "linzhuo.exe.old-.linzhuo-replace-") && strings.HasSuffix(name, ".tmp") {
		return "replaced"
	}
	switch name {
	case "linzhuo.exe.old":
		return "replaced"
	case "linzhuo.exe":
		return "candidate"
	}
	return "unknown-image"
}

func DesktopBinaryVersion(file string) string {
	return binaryVersion(file, false)
}
func ArchivedBinaryVersion(file string) string { return binaryVersion(file, true) }
func binaryVersion(file string, archived bool) string {
	if len(file) < 4 || file[1:3] != ":\\" {
		return "no-drive-letter"
	}
	if imageState(file) == "unknown-image" && !(archived && filepath.Base(file) == "Linzhuo-1.0.15.exe.disabled") {
		return "exe-renamed"
	}
	drive, err := windows.UTF16PtrFromString(file[:3])
	if err != nil || windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return "nonlocal"
	}
	canonical, err := filepath.EvalSymlinks(file)
	if err != nil || !strings.EqualFold(canonical, file) {
		return "unavailable"
	}
	size, err := windows.GetFileVersionInfoSize(file, nil)
	if err != nil || size == 0 || size > 1<<20 {
		return "unversioned"
	}
	buf := make([]byte, size)
	if windows.GetFileVersionInfo(file, 0, size, unsafe.Pointer(&buf[0])) != nil {
		return "no-version-resource"
	}
	var v *windows.VS_FIXEDFILEINFO
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&buf[0]), "\\", unsafe.Pointer(&v), &n) != nil || v == nil || n < uint32(unsafe.Sizeof(*v)) || v.Signature != 0xFEEF04BD {
		return "invalid-version-resource"
	}
	return fmt.Sprintf("%d.%d.%d.%d", v.FileVersionMS>>16, v.FileVersionMS&65535, v.FileVersionLS>>16, v.FileVersionLS&65535)
}
