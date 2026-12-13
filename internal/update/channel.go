package update

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"lanremote/internal/diag"
)

const (
	ChannelStable = "stable"
	ChannelBeta   = "beta"
)

// NormalizeChannel maps any unknown or empty value to ChannelStable.
func NormalizeChannel(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), ChannelBeta) {
		return ChannelBeta
	}
	return ChannelStable
}

// ChannelManifestURL derives the manifest URL for the given release channel
// without changing the HTTPS host or the parent /updates/ hierarchy.
// For example:
//
//	.../updates/windows-amd64.json -> .../updates/beta/windows-amd64.json
func ChannelManifestURL(baseURL, channel string) string {
	channel = NormalizeChannel(channel)
	u, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}
	clean := path.Clean(u.Path)
	dir := path.Dir(clean)
	file := path.Base(clean)
	if path.Base(dir) == ChannelBeta && path.Base(path.Dir(dir)) == "updates" {
		dir = path.Dir(dir)
	}
	if path.Base(dir) != "updates" {
		return baseURL
	}
	if channel == ChannelBeta {
		u.Path = path.Join(dir, ChannelBeta, file)
	} else {
		u.Path = path.Join(dir, file)
	}
	return u.String()
}

// LocalManifestURL resolves a LAN test server base URL (for example
// "http://192.168.10.39:58732") to this machine's platform manifest path under
// /updates/. It validates that the host is a private LAN IP.
func LocalManifestURL(baseURL string, service bool) (string, error) {
	base, err := parseLocalURL(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil {
		return "", err
	}
	target := defaultManifestURL()
	if service {
		target = defaultServiceManifestURL()
	}
	file := path.Base(target)
	u := *base
	if u.Path == "" || u.Path == "/" {
		u.Path = "/updates/" + file
	} else {
		u.Path = path.Join(u.Path, "updates", file)
	}
	return u.String(), nil
}

func userChannelPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Linzhuo", "update-channel"), nil
}

func serviceChannelPath() string {
	dir := diag.ServiceDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "update-channel")
}

// LoadChannel reads the current user's preferred update channel.
func LoadChannel() string {
	p, err := userChannelPath()
	if err != nil {
		return ChannelStable
	}
	return readChannelFile(p)
}

// SaveChannel persists the current user's preferred update channel.
func SaveChannel(channel string) error {
	p, err := userChannelPath()
	if err != nil {
		return err
	}
	return writeChannelFile(p, NormalizeChannel(channel), 0o700)
}

// LoadServiceChannel reads the Windows unattended service's update channel.
func LoadServiceChannel() string {
	p := serviceChannelPath()
	if p == "" {
		return ChannelStable
	}
	return readChannelFile(p)
}

// SaveServiceChannel persists the Windows unattended service's update channel.
func SaveServiceChannel(channel string) error {
	p := serviceChannelPath()
	if p == "" {
		return nil
	}
	return writeChannelFile(p, NormalizeChannel(channel), 0o755)
}

func readChannelFile(p string) string {
	data, err := os.ReadFile(p)
	if err != nil {
		return ChannelStable
	}
	return NormalizeChannel(string(data))
}

func writeChannelFile(p, channel string, dirPerm os.FileMode) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".update-channel-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(channel + "\n")
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), p)
}
