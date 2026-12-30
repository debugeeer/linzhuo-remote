package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMaybeRunMCPModeNonMCPArgs(t *testing.T) {
	cases := [][]string{
		nil,
		{},
		{"--minimized"},
		{"--install-service"},
		{"--finish-desktop-install"},
		{"MCP"},
		{"host"},
	}
	for _, args := range cases {
		handled, err := maybeRunMCPMode(args)
		if handled || err != nil {
			t.Errorf("maybeRunMCPMode(%v) = (%v, %v), want (false, nil)", args, handled, err)
		}
	}
}

func TestMaybeRunMCPModeStdioReadOnly(t *testing.T) {
	origIn, origOut, origErr := os.Stdin, os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdin, os.Stdout, os.Stderr = origIn, origOut, origErr
	})

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		t.Fatal(err)
	}

	os.Stdin = inR
	os.Stdout = outW
	os.Stderr = errW

	rpcInput := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"

	go func() {
		_, _ = io.WriteString(inW, rpcInput)
		_ = inW.Close()
	}()

	var outBuf, errBuf bytes.Buffer
	outDone := make(chan struct{})
	errDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(&outBuf, outR)
		_ = outR.Close()
		close(outDone)
	}()
	go func() {
		_, _ = io.Copy(&errBuf, errR)
		_ = errR.Close()
		close(errDone)
	}()

	handled, runErr := maybeRunMCPMode([]string{"mcp", "--read-only"})

	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()
	<-outDone
	<-errDone

	if !handled {
		t.Fatalf("expected handled=true, got false (err=%v)", runErr)
	}
	if runErr != nil {
		t.Fatalf("maybeRunMCPMode(mcp --read-only) failed: %v (stderr=%s)", runErr, errBuf.String())
	}

	if !strings.Contains(errBuf.String(), "[linzhuo-mcp]") || !strings.Contains(errBuf.String(), "mode=read-only") {
		t.Errorf("expected read-only monitor notice on stderr, got: %q", errBuf.String())
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 JSON-RPC lines on stdout (zero pollution), got %d:\n%s", len(lines), outBuf.String())
	}

	var initResp map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatalf("initialize response is not valid JSON: %v (%q)", err, lines[0])
	}
	if initResp["jsonrpc"] != "2.0" {
		t.Errorf("initialize response missing jsonrpc=2.0: %q", lines[0])
	}

	var listResp struct {
		JSONRPC string `json:"jsonrpc"`
		Result  struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("tools/list response is not valid JSON: %v (%q)", err, lines[1])
	}
	if listResp.JSONRPC != "2.0" || len(listResp.Result.Tools) == 0 {
		t.Fatalf("unexpected tools/list response: %s", lines[1])
	}
	seenCapture := false
	for _, tool := range listResp.Result.Tools {
		if tool.Name == "capture_screen" {
			seenCapture = true
			break
		}
	}
	if !seenCapture {
		t.Errorf("tools/list missing capture_screen: %s", lines[1])
	}
}

func TestWindowsGUIBinaryMCPStdio(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows -H=windowsgui binary stdio check")
	}

	binPath := filepath.Join(t.TempDir(), "Linzhuo.exe")
	buildCtx, buildCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer buildCancel()
	buildCmd := exec.CommandContext(buildCtx, "go", "build", "-ldflags", "-H=windowsgui", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build -H=windowsgui failed: %v\n%s", err, string(out))
	}

	t.Run("initialize + tools/list + agent_status over stdio pipes", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		rpcInput := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agent_status","arguments":{}}}`,
		}, "\n") + "\n"

		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, binPath, "mcp", "--read-only")
		cmd.Stdin = strings.NewReader(rpcInput)
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("Linzhuo.exe mcp --read-only failed: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
		}

		if !strings.Contains(stderr.String(), "[linzhuo-mcp]") || !strings.Contains(stderr.String(), "mode=read-only") {
			t.Errorf("expected monitor summary on stderr, got: %q", stderr.String())
		}

		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("expected exactly 3 JSON-RPC lines on stdout, got %d:\n%s", len(lines), stdout.String())
		}
		for i, line := range lines {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(line), &parsed); err != nil {
				t.Fatalf("stdout line %d is not valid JSON: %v (%q)", i, err, line)
			}
			if parsed["jsonrpc"] != "2.0" {
				t.Fatalf("stdout line %d missing jsonrpc=2.0: %q", i, line)
			}
		}
		if !strings.Contains(lines[2], `\"read_only\": true`) {
			t.Errorf("agent_status did not report read_only=true: %s", lines[2])
		}
	})

	t.Run("missing hub credentials writes error strictly to stderr without GUI popup", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		emptyRoot := t.TempDir()
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, binPath, "mcp", "--hub", "auto")
		cmd.Stdin = strings.NewReader("")
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		cmd.Env = append(os.Environ(),
			"APPDATA="+emptyRoot,
			"ProgramData="+emptyRoot,
		)
		err := cmd.Run()
		if err == nil {
			t.Fatalf("expected non-zero exit when mcp-hub.json is missing; stderr=%q", stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("expected empty stdout on error, got: %q", stdout.String())
		}
		wantErr := "no saved Linzhuo Hub credentials found; open Linzhuo -> Settings -> AI Hub on your controller PC, enable AI Hub, and click Authorize for this device"
		if !strings.Contains(stderr.String(), wantErr) {
			t.Errorf("stderr = %q, want substring %q", stderr.String(), wantErr)
		}
	})
}
