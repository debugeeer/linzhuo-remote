//go:build !windows

package diag

func ReadConsole(version, build string) (*ConsoleReport, bool) { return nil, false }
