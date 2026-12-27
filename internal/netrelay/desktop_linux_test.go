package netrelay

import (
	"os"
	"path/filepath"
	"testing"
)

// Runs in a private profile on CI. No login session, desktop, D-Bus or
// live proxy required. Exercise the actual settings utilities and rollback.
func TestSystemProxyLinuxIsolatedProfile(t *testing.T) {
	if os.Getenv("LINZHUO_ISOLATED_PROXY_TEST") != "1" {
		t.Skip("opt-in on disposable Linux CI runners")
	}
	for _, name := range []string{"GNOME", "KDE"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("XDG_CONFIG_HOME", dir)
			t.Setenv("XDG_CONFIG_DIRS", dir)
			t.Setenv("XDG_CURRENT_DESKTOP", name)
			t.Setenv("DESKTOP_SESSION", "")
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "unused"))
			t.Setenv("GSETTINGS_BACKEND", "keyfile")
			desktop := linuxDesktop()
			if desktop == "" {
				t.Fatalf("missing %s config utilities", name)
			}
			p := NewSystemProxy(t.TempDir())
			defer p.release()
			before := map[string]string{}
			for _, e := range linuxDesktopEntries(desktop, testProxyEndpoint) {
				v, err := p.backend.read(e.Key)
				if err != nil {
					t.Fatalf("initial %s: %v", e.Key, err)
				}
				before[e.Key] = v
			}
			if err := p.Apply(testProxyEndpoint, true, false, false); err != nil {
				t.Fatalf("apply: %v", err)
			}
			for _, e := range linuxDesktopEntries(desktop, testProxyEndpoint) {
				if v, err := p.backend.read(e.Key); err != nil || v != e.After {
					t.Fatalf("%s = %q %v, want %q", e.Key, v, err, e.After)
				}
			}
			if err := p.Check(); err != nil {
				t.Fatal(err)
			}
			if err := p.Restore(); err != nil {
				t.Fatalf("restore: %v", err)
			}
			for key, want := range before {
				if v, err := p.backend.read(key); err != nil || v != want {
					t.Fatalf("restored %s = %q %v, want %q", key, v, err, want)
				}
			}
		})
	}
}
