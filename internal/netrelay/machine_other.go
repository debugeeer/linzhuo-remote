//go:build !windows

package netrelay

type FollowSignal struct{}

func (*FollowSignal) Publish(*Manager) {}
func fillFollow(*Status, string)       {}

func machineStatus(_ string) (string, string) { return "unavailable", "" }
func setMachine(_, _ string) error            { return errProxyUnsupported }
