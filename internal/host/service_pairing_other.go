//go:build !windows

package host

func publishServiceInvite(string) (string, func(), error) { return "", func() {}, nil }
func readServiceInvite(string, string) string             { return "" }
func serviceOwnerMissing() bool                           { return false }
