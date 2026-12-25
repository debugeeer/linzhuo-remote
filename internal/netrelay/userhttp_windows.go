package netrelay

import (
	"context"
	"encoding/json"
	"net/netip"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

var userHTTPCapability struct {
	sync.Mutex
	checked   time.Time
	available bool
}

// This cache controls only whether the option is offered. The actual operation
// checks policy and the active scope again without relying on cached state.
func userHTTPAvailable() bool {
	c := &userHTTPCapability
	c.Lock()
	defer c.Unlock()
	if time.Since(c.checked) > time.Minute {
		c.available = checkProxyPolicy() == nil && userWinHTTP("") == nil
		c.checked = time.Now()
	}
	return c.available
}

func userHTTPSettings(e proxyEntry, address string) (string, error) {
	ep, err := netip.ParseAddrPort(address)
	if err != nil || !validLANProxy(ep) || ep.String() != address || e.Key != "wininet" {
		return "", errProxyWinHTTP
	}
	var desired inetSetting
	if json.Unmarshal([]byte(e.After), &desired) != nil || desired != (inetSetting{Flags: inetManual | inetDirect, Server: address, Bypass: proxyBypassWindows()}) {
		return "", errProxyWinHTTP
	}
	data, err := json.Marshal(struct {
		Proxy, ProxyBypass, AutoconfigUrl string
		AutoDetect                        bool
	}{address, desired.Bypass, "", false})
	return string(data), err
}

// WinHTTP user scope and Internet Settings share the user's connection.
// Journal the latter once, before either API writes. A non-elevated netsh
// may be denied even when the ordinary WinINet operation is allowed. In that
// case use the existing writer only if the pre-image is still exactly intact.
// The transaction re-reads both consumers and rolls back on divergence.
func (n *nativeProxy) writeUserHTTP(e proxyEntry, address string) error {
	settings, err := userHTTPSettings(e, address)
	if err != nil {
		// A reconnect after a suspension can have a pre-existing custom
		// bypass list. Preserve it and verify the resulting WinHTTP view.
		if adoptedSetting(&proxyJournal{Adopted: true, Request: proxyRequest{Address: address}}, e) {
			return n.write(e.Key, e.Before, e.After)
		}
		return err
	}
	if checkProxyPolicy() != nil || userWinHTTP("") != nil {
		return errProxyWinHTTP
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return errProxyWinHTTP
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "netsh.exe"), "winhttp", "set", "advproxy", "setting-scope=user", "settings="+settings)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if current, err := n.read(e.Key); err != nil || current != e.Before {
		return errProxyChanged
	}
	_ = cmd.Run()
	current, err := n.read(e.Key)
	if err != nil {
		return err
	}
	if current == e.After {
		return nil
	}
	if current != e.Before {
		return errProxyChanged
	}
	return n.write(e.Key, e.Before, e.After)
}
