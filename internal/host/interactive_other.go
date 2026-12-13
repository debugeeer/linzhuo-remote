//go:build !windows

package host

func platformDesktopBroker() *desktopBroker { return nil }
