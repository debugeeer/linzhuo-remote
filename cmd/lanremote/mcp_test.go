package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/mcp"
)

func TestRunMCPFlagsAndStdioIsolation(t *testing.T) {
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"agent_status","arguments":{}}}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	err := runMCPWithIO(
		context.Background(),
		[]string{"--monitor-addr", "127.0.0.1:0", "--allow-device", "Office-PC", "--start-paused", "--read-only"},
		strings.NewReader(in),
		&stdout,
		&stderr,
	)
	if err != nil {
		t.Fatalf("runMCPWithIO failed: %v (stderr=%s)", err, stderr.String())
	}

	// Local monitor URL must be printed strictly to stderr, never stdout.
	if !strings.Contains(stderr.String(), "http://127.0.0.1:") {
		t.Errorf("expected local monitor URL on stderr, got: %q", stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 JSON-RPC lines on stdout, got %d:\n%s", len(lines), stdout.String())
	}
	for i, line := range lines {
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatalf("stdout line %d is not valid JSON: %v (%q)", i, err, line)
		}
		if raw["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line %d missing jsonrpc=2.0: %q", i, line)
		}
	}
	if !strings.Contains(lines[1], `\"paused\": true`) || !strings.Contains(lines[1], `\"read_only\": true`) || !strings.Contains(lines[1], `\"allowlist_active\": true`) {
		t.Errorf("agent_status did not reflect CLI flags: %s", lines[1])
	}
	if !strings.Contains(lines[1], `\"connect_device\"`) || !strings.Contains(lines[1], `\"disconnect_device\"`) {
		t.Errorf("agent_status read-only allowed_tools missing connect_device/disconnect_device: %s", lines[1])
	}
}

func TestRunMCPRejectsNonLoopbackMonitorAddr(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runMCPWithIO(
		context.Background(),
		[]string{"--monitor-addr", "0.0.0.0:48739"},
		strings.NewReader(""),
		&stdout,
		&stderr,
	)
	if err == nil {
		t.Fatal("expected non-loopback --monitor-addr to fail")
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout on startup failure, got: %q", stdout.String())
	}
}

func TestRunMCPSaveHubAndHubModeCLI(t *testing.T) {
	// Start a minimal TLS 1.3 pinned mock Hub on 127.0.0.1.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(der)
	fpHex := hex.EncodeToString(fpSum[:])
	token := strings.Repeat("5a", 32)
	hubAddr := ln.Addr().String()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /hub/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(tok), []byte(token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(mcp.HubDevicesResponse{
			HubName: "DeskHost",
			Devices: []mcp.HubDevice{{ID: "112233445566", Name: "pc2", OS: "windows", Address: "192.168.1.20:48731", Paired: true, State: "ready"}},
		})
	})
	mux.HandleFunc("GET /hub/v1/status", func(w http.ResponseWriter, r *http.Request) {
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(tok), []byte(token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(mcp.HubStatusResponse{HubName: "DeskHost", AutoPause: true})
	})
	srv := &http.Server{
		Handler: mux,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		},
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })

	// Isolate UserConfigDir and ProgramData so --save-hub and --hub auto never touch real config.
	cfgRoot := t.TempDir()
	t.Setenv("APPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	t.Setenv("HOME", cfgRoot)
	t.Setenv("ProgramData", cfgRoot)

	uri := "linzhuo-hub://" + hubAddr + "/" + fpHex + "#" + token

	// 1. --save-hub saves to default mcp-hub.json, prints safe confirmation to stderr, and NEVER echoes token.
	var saveOut, saveErr bytes.Buffer
	if err := runMCPWithIO(context.Background(), []string{"--save-hub", uri}, strings.NewReader(""), &saveOut, &saveErr); err != nil {
		t.Fatalf("--save-hub failed: %v (stderr=%s)", err, saveErr.String())
	}
	if saveOut.Len() != 0 {
		t.Errorf("--save-hub wrote unexpected stdout: %q", saveOut.String())
	}
	wantConfirm := "Saved Linzhuo Hub config for " + hubAddr + " (id=" + fpHex[:12] + ") to "
	if !strings.Contains(saveErr.String(), wantConfirm) {
		t.Errorf("--save-hub stderr = %q, want prefix %q", saveErr.String(), wantConfirm)
	}
	if strings.Contains(saveErr.String(), token) || strings.Contains(saveErr.String(), fpHex) {
		t.Errorf("--save-hub stderr leaked token or full fingerprint: %q", saveErr.String())
	}

	// Verify saved file exists and parses cleanly.
	defaultPath, err := mcp.DefaultHubConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(defaultPath); err != nil {
		t.Fatalf("saved mcp-hub.json missing at %s: %v", defaultPath, err)
	}

	// 2. --hub auto + --caller eagle runs MCP stdio JSON-RPC against the mock Hub without leaking secrets.
	rpcIn := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_devices","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agent_status","arguments":{}}}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	if err := runMCPWithIO(
		context.Background(),
		[]string{"--hub", "auto", "--caller", "eagle", "--monitor-addr", "127.0.0.1:0"},
		strings.NewReader(rpcIn),
		&stdout,
		&stderr,
	); err != nil {
		t.Fatalf("--hub auto failed: %v (stderr=%s)", err, stderr.String())
	}
	if strings.Contains(stdout.String(), token) || strings.Contains(stderr.String(), token) {
		t.Fatalf("Hub token leaked into stdout/stderr")
	}
	if !strings.Contains(stderr.String(), "hub="+hubAddr) || !strings.Contains(stderr.String(), "caller=eagle") {
		t.Errorf("stderr missing hub summary: %q", stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC lines, got %d:\n%s", len(lines), stdout.String())
	}
	if !strings.Contains(lines[1], `\"pc2\"`) || !strings.Contains(lines[1], `\"DeskHost\"`) {
		t.Errorf("list_devices via --hub auto missing expected device: %s", lines[1])
	}
	if !strings.Contains(lines[2], `\"caller\": \"eagle\"`) || !strings.Contains(lines[2], `\"mode\": \"hub\"`) {
		t.Errorf("agent_status via --hub auto missing expected metadata: %s", lines[2])
	}

	// 3. --hub <custom.json> also works when saved via --save-hub + --hub <custom.json>.
	customPath := filepath.Join(t.TempDir(), "custom-hub.json")
	var cOut, cErr bytes.Buffer
	if err := runMCPWithIO(context.Background(), []string{"--save-hub", uri, "--hub", customPath}, strings.NewReader(""), &cOut, &cErr); err != nil {
		t.Fatalf("--save-hub custom path failed: %v", err)
	}
	var runOut, runErr bytes.Buffer
	if err := runMCPWithIO(context.Background(), []string{"--hub", customPath, "--monitor-addr", "127.0.0.1:0"}, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_devices","arguments":{}}}`+"\n"), &runOut, &runErr); err != nil {
		t.Fatalf("--hub custom.json failed: %v", err)
	}
	if !strings.Contains(runOut.String(), `\"pc2\"`) {
		t.Errorf("--hub custom.json list_devices failed: %s", runOut.String())
	}

	// 4. --hub <host:port> overrides saved address while reusing fingerprint and token from default mcp-hub.json.
	// Save a config with a stale port first, then override via --hub <live hubAddr>.
	staleURI := "linzhuo-hub://127.0.0.1:1/" + fpHex + "#" + token
	var staleOut, staleErr bytes.Buffer
	if err := runMCPWithIO(context.Background(), []string{"--save-hub", staleURI}, strings.NewReader(""), &staleOut, &staleErr); err != nil {
		t.Fatalf("--save-hub stale failed: %v", err)
	}
	var overrideOut, overrideErr bytes.Buffer
	if err := runMCPWithIO(
		context.Background(),
		[]string{"--hub", hubAddr, "--caller", "override-box", "--monitor-addr", "127.0.0.1:0"},
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_devices","arguments":{}}}`+"\n"),
		&overrideOut,
		&overrideErr,
	); err != nil {
		t.Fatalf("--hub <host:port> override failed: %v (stderr=%s)", err, overrideErr.String())
	}
	if !strings.Contains(overrideOut.String(), `\"pc2\"`) || !strings.Contains(overrideErr.String(), "caller=override-box") {
		t.Errorf("--hub <host:port> override unexpected output: stdout=%s stderr=%s", overrideOut.String(), overrideErr.String())
	}
	if strings.Contains(overrideOut.String(), token) || strings.Contains(overrideErr.String(), token) {
		t.Fatalf("--hub <host:port> leaked token")
	}

	// 5. Passing raw linzhuo-hub:// directly to --hub must fail without leaking token.
	var badOut, badErr bytes.Buffer
	if err := runMCPWithIO(context.Background(), []string{"--hub", uri}, strings.NewReader(""), &badOut, &badErr); err == nil {
		t.Fatal("expected raw URI in --hub to fail")
	} else if strings.Contains(err.Error(), token) {
		t.Fatalf("--hub raw URI error leaked token: %v", err)
	}
}
