package netrelay

import "time"

var localProxyOwner proxyOwnerCache

// RunningProxyApps reports only the current session's identifiable listener
// for the active manual proxy. The filename is a display hint for the local UI.
func RunningProxyApps() []string {
	setting, err := readInetSetting()
	if err != nil || setting.Flags&inetManual == 0 || setting.Flags&(inetPAC|inetAutoDetect) != 0 {
		return nil
	}
	target := parseLocalProxy(setting.Server)
	if target.port == 0 {
		return nil
	}
	if name := localProxyOwner.lookup(target, time.Now(), proxyOwnerName); name != "" {
		return []string{name}
	}
	return nil
}
