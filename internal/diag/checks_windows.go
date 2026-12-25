//go:build relaytrial

package diag

import (
	"context"
	"golang.org/x/sys/windows"
	"os"
	"slices"
	"strings"
	"time"
)

// A sample is immutable in its time slot. No user strings cross the session
// boundary. Only existing authenticated diagnostics may return the enums.
var checkFields = [...]string{"system", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "userWinHTTP", "machineWinHTTP", "reconnect", "source", "machineFollow"}
var checkValues = [...]string{"unknown", "match", "different", "unmanaged", "unavailable", "direct", "matching", "other", "armed", "off", "waiting", "existing", "managed", "adopted", "paused", "legacy", "pending", "active", "approval", "idle", "foreign", "blocked"}

const checkPeriod = 12 * time.Second

type TrialChecks struct {
	report  *RelayReport
	markers [len(checkFields) + 1]relayMarker
	slot    int
	request windows.Handle
}

func NewTrialChecks(version, build string) *TrialChecks {
	t := &TrialChecks{report: NewRelayReport(version, build), slot: -1}
	if strings.HasPrefix(build, "trial-") {
		if name, err := markerName(uint32(os.Getpid()), version, build, -255); err == nil {
			h, err := windows.CreateEvent(nil, 0, 0, name)
			if err == nil {
				t.request = h
			} else if h != 0 {
				windows.CloseHandle(h)
			}
		}
	}
	return t
}
func (t *TrialChecks) Close() {
	if t.request != 0 {
		windows.CloseHandle(t.request)
		t.request = 0
	}
	t.clear()
}
func (t *TrialChecks) clear() {
	for i := range t.markers {
		t.markers[i].clear()
	}
}
func (t *TrialChecks) Due() bool {
	if t.request == 0 {
		return false
	}
	state, err := windows.WaitForSingleObject(t.request, 0)
	return err == nil && state == windows.WAIT_OBJECT_0 && t.slot != int(windows.DurationSinceBoot()/checkPeriod)
}
func checkStage(slot, field, value int) int {
	return -1 - slot*512 - field*32 - value
}
func (t *TrialChecks) Publish(data map[string]string) {
	if t.request == 0 {
		return
	}
	t.clear()
	t.slot = int(windows.DurationSinceBoot() / checkPeriod)
	for i, key := range checkFields {
		v := max(0, slices.Index(checkValues[:], data[key]))
		if !t.report.mark(&t.markers[i], checkStage(t.slot, i, v)) {
			t.clear()
			return
		}
	}
	if !t.report.mark(&t.markers[len(checkFields)], checkStage(t.slot, len(checkFields), 0)) {
		t.clear()
	}
}
func RequestTrialChecks(ctx context.Context, pid uint32, version, build string) map[string]string {
	if !strings.HasPrefix(build, "trial-") {
		return nil
	}
	name, err := markerName(pid, version, build, -255)
	if err != nil {
		return nil
	}
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	lastSlot := -1
	ticker := time.NewTicker(160 * time.Millisecond)
	defer ticker.Stop()
	for {
		now := windows.DurationSinceBoot()
		if result := readTrialChecks(pid, version, build, now); result != nil {
			return result
		}
		if slot := int(now / checkPeriod); slot != lastSlot {
			if windows.SetEvent(h) != nil {
				return nil
			}
			lastSlot = slot
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
func readTrialChecks(pid uint32, version, build string, uptime time.Duration) map[string]string {
	if !strings.HasPrefix(build, "trial-") {
		return nil
	}
	slot := int(uptime / checkPeriod)
	ready := checkStage(slot, len(checkFields), 0)
	if !reported(pid, version, build, ready) {
		return nil
	}
	out := map[string]string{}
	for i, key := range checkFields {
		for v, value := range checkValues {
			if reported(pid, version, build, checkStage(slot, i, v)) {
				out[key] = value
				break
			}
		}
	}
	if len(out) == len(checkFields) && reported(pid, version, build, ready) {
		return out
	}
	return nil
}
