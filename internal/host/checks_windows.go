//go:build relaytrial

package host

import (
	"lanremote/internal/diag"
	"lanremote/internal/update"
)

type trialChecks struct{ *diag.TrialChecks }

func newTrialChecks() trialChecks {
	return trialChecks{diag.NewTrialChecks(update.BuildVersion, update.BuildID)}
}
func (t trialChecks) close() { t.Close() }
func (t trialChecks) sample(r *relayRuntime) {
	if !t.Due() {
		return
	}
	data := r.client.TrialChecks(r.prefs)
	data["reconnect"] = "off"
	if r.armed {
		data["reconnect"] = "armed"
	}
	if r.pending != nil {
		data["reconnect"] = "waiting"
	}
	t.Publish(data)
}
