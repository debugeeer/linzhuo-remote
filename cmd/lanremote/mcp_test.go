package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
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
