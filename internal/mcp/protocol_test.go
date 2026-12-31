package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPProtocolLifecycleAndStdioSeparation(t *testing.T) {
	var stderr bytes.Buffer
	srv, err := NewServer(ServerConfig{
		Version:     "1.2.3-test",
		MonitorAddr: "127.0.0.1:0",
		LogOut:      &stderr,
		Resolver:    &DeviceResolver{Redactor: NewSecretRedactor()},
		StepDelay:   -1,
		KeyDelay:    -1,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.Close()

	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"test-client","version":"0.1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"unknown/method"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nonexistent_tool","arguments":{}}}`,
		`{not valid json`,
		`{"jsonrpc":"2.0","method":"notifications/unknown_ignored"}`,
	}, "\n") + "\n"

	var stdout bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(inputLines), &stdout); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	rawLines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	// Expect exactly 6 responses (initialize, ping, tools/list, unknown/method, nonexistent_tool, parse error).
	// The two notifications must produce ZERO stdout lines.
	if len(rawLines) != 6 {
		t.Fatalf("expected 6 JSON-RPC responses on stdout, got %d:\n%s", len(rawLines), stdout.String())
	}

	var resps []RPCResponse
	for i, line := range rawLines {
		var r RPCResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("stdout line %d is not valid JSON-RPC: %v (line=%q)", i, err, line)
		}
		if r.JSONRPC != "2.0" {
			t.Fatalf("stdout line %d has jsonrpc=%q, want 2.0", i, r.JSONRPC)
		}
		resps = append(resps, r)
	}

	// 1. initialize
	initBytes, _ := json.Marshal(resps[0].Result)
	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Tools map[string]any `json:"tools"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(initBytes, &initRes); err != nil {
		t.Fatalf("unmarshal initialize result: %v", err)
	}
	if initRes.ProtocolVersion != "2024-11-05" {
		t.Errorf("protocolVersion=%q, want 2024-11-05", initRes.ProtocolVersion)
	}
	if initRes.ServerInfo.Name != "linzhuo-mcp" || initRes.ServerInfo.Version != "1.2.3-test" {
		t.Errorf("unexpected serverInfo: %+v", initRes.ServerInfo)
	}
	if initRes.Capabilities.Tools == nil {
		t.Errorf("expected capabilities.tools to be present")
	}

	// 2. ping
	if resps[1].Error != nil {
		t.Errorf("ping returned unexpected error: %+v", resps[1].Error)
	}

	// 3. tools/list
	listBytes, _ := json.Marshal(resps[2].Result)
	var listRes struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if err := json.Unmarshal(listBytes, &listRes); err != nil {
		t.Fatalf("unmarshal tools/list result: %v", err)
	}
	wantTools := []string{
		"list_devices",
		"connect_device",
		"disconnect_device",
		"agent_status",
		"capture_screen",
		"wait_for_change",
		"mouse_action",
		"keyboard_action",
		"clipboard_read",
		"clipboard_write",
		"send_file",
		"fetch_file",
		"list_files",
		"list_displays",
		"switch_display",
		"list_windows",
		"focus_window",
		"group_action",
	}
	if len(listRes.Tools) != len(wantTools) {
		t.Fatalf("tools/list returned %d tools, want %d", len(listRes.Tools), len(wantTools))
	}
	gotNames := make(map[string]bool, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		gotNames[tool.Name] = true
		if tool.InputSchema == nil || tool.InputSchema["type"] != "object" {
			t.Errorf("tool %q missing valid object inputSchema", tool.Name)
		}
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint == nil {
			t.Errorf("tool %q missing MCP annotations", tool.Name)
		}
	}
	for _, want := range wantTools {
		if !gotNames[want] {
			t.Errorf("tools/list missing required tool %q", want)
		}
	}

	// 4. unknown method
	if resps[3].Error == nil || resps[3].Error.Code != errCodeMethodNotFound {
		t.Errorf("unknown method error = %+v, want code %d", resps[3].Error, errCodeMethodNotFound)
	}

	// 5. unknown tool
	if resps[4].Error == nil || resps[4].Error.Code != errCodeInvalidParams {
		t.Errorf("unknown tool error = %+v, want code %d", resps[4].Error, errCodeInvalidParams)
	}

	// 6. parse error
	if resps[5].Error == nil || resps[5].Error.Code != errCodeParseError {
		t.Errorf("parse error = %+v, want code %d", resps[5].Error, errCodeParseError)
	}
}
