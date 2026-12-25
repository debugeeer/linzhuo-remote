//go:build !windows || !relaytrial

package host

import "net/http"

func (*host) registerTrialChecks(*http.ServeMux) {}

type trialChecks struct{}

func newTrialChecks() trialChecks        { return trialChecks{} }
func (trialChecks) close()               {}
func (trialChecks) sample(*relayRuntime) {}
