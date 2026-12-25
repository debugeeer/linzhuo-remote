//go:build relaytrial

package netrelay

// Called under the same desktop mutex as Tick. Never apply, recover or
// rewrite settings. Machine WinHTTP remains an independent observation.
func (m *Manager) TrialChecks(prefs Config) map[string]string {
	if m.Active() {
		prefs = m.config
	}
	machine, _ := machineStatus(prefs.endpoint().String())
	status := Status{Config: prefs, MachineProxy: machine}
	if !m.Active() {
		status.Config.Mode = "off"
	}
	status.Paused = m.suspended || m.frozen
	fillFollow(&status, prefs.endpoint().String())
	if status.MachineFollow == "" {
		status.MachineFollow = "unmanaged"
	}
	out := map[string]string{"machineWinHTTP": status.MachineProxy, "machineFollow": status.MachineFollow, "source": "off"}
	for _, key := range []string{"system", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "userWinHTTP"} {
		out[key] = "unmanaged"
	}
	if !m.Active() {
		return out
	}
	if m.suspended || m.frozen {
		out["source"] = "paused"
		return out
	}
	p, ok := m.proxy.(*SystemProxy)
	if !ok {
		return map[string]string{"machineWinHTTP": machine}
	}
	out["source"] = p.systemSource()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.journal == nil || p.suspended {
		return map[string]string{"machineWinHTTP": machine}
	}
	for _, e := range p.journal.Entries {
		key := e.Key
		if key == "wininet" {
			key = "system"
		}
		if _, exists := out[key]; !exists {
			continue
		}
		value, err := p.backend.read(e.Key)
		switch {
		case err != nil:
			out[key] = "unavailable"
		case value != e.After:
			out[key] = "different"
		default:
			out[key] = "match"
		}
	}
	if p.journal.Request.WinHTTP {
		out["userWinHTTP"] = "match"
		if p.backend.confirm(p.journal.Request, p.journal.Entries) != nil {
			out["userWinHTTP"] = "unavailable"
		}
	}
	return out
}
