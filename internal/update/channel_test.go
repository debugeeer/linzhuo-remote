package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"
)

func TestChannelManifestURL(t *testing.T) {
	stable := "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64.json"
	beta := "https://yl.zj-ai.cn/linzhuo/updates/beta/windows-amd64.json"

	if got := ChannelManifestURL(stable, ChannelBeta); got != beta {
		t.Fatalf("stable->beta = %q, want %q", got, beta)
	}
	if got := ChannelManifestURL(beta, ChannelBeta); got != beta {
		t.Fatalf("beta->beta = %q, want %q", got, beta)
	}
	if got := ChannelManifestURL(beta, ChannelStable); got != stable {
		t.Fatalf("beta->stable = %q, want %q", got, stable)
	}
	if got := ChannelManifestURL(stable, "unknown"); got != stable {
		t.Fatalf("unknown channel = %q, want %q", got, stable)
	}
}

func TestNewClientBetaChannelValidation(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	c, err := newClient("1.0.11", "https://yl.zj-ai.cn/linzhuo/updates/beta/windows-amd64.json", pubB64, nil)
	if err != nil {
		t.Fatalf("beta manifest rejected: %v", err)
	}
	if c.Channel() != ChannelBeta {
		t.Fatalf("Channel() = %q, want %q", c.Channel(), ChannelBeta)
	}
	if c.downloadsPrefix != "/linzhuo/downloads/" {
		t.Fatalf("downloadsPrefix = %q, want /linzhuo/downloads/", c.downloadsPrefix)
	}

	if _, err := newClient("1.0.11", "https://yl.zj-ai.cn/linzhuo/updates/other/windows-amd64.json", pubB64, nil); err == nil {
		t.Fatal("unexpectedly accepted arbitrary subdirectory under updates/")
	}
}

func TestChannelFileRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Linzhuo", "update-channel")
	if got := readChannelFile(p); got != ChannelStable {
		t.Fatalf("missing file = %q, want stable", got)
	}
	if err := writeChannelFile(p, ChannelBeta, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := readChannelFile(p); got != ChannelBeta {
		t.Fatalf("after write beta = %q, want beta", got)
	}
	if err := writeChannelFile(p, ChannelStable, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := readChannelFile(p); got != ChannelStable {
		t.Fatalf("after write stable = %q, want stable", got)
	}
}

func TestLocalClientValidation(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	u, err := LocalManifestURL("http://192.168.10.39:58732", false)
	if err != nil {
		t.Fatalf("LocalManifestURL rejected valid LAN IP: %v", err)
	}
	c, err := newLocalClient("1.0.11", u, pubB64, nil)
	if err != nil {
		t.Fatalf("newLocalClient rejected valid LAN manifest: %v", err)
	}
	if !c.allowLocalHTTP || c.downloadsPrefix != "/downloads/" {
		t.Fatalf("unexpected local client config: allowLocalHTTP=%v prefix=%q", c.allowLocalHTTP, c.downloadsPrefix)
	}

	for _, bad := range []string{
		"http://example.com/updates/windows-amd64.json",
		"http://8.8.8.8:8080/updates/windows-amd64.json",
		"http://127.0.0.1:8080/updates/windows-amd64.json",
		"http://192.168.10.39:58732/other/windows-amd64.json",
	} {
		if _, err := newLocalClient("1.0.11", bad, pubB64, nil); err == nil {
			t.Fatalf("newLocalClient unexpectedly accepted %q", bad)
		}
	}
}
