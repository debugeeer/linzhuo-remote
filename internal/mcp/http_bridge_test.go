package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestLocalMCPBridgeLifecycleSecurityAndStreamableHTTP(t *testing.T) {
	var cfgMu sync.Mutex
	var currentCfg *HubConfig

	bridge := NewLocalMCPBridge(LocalMCPBridgeOptions{
		ListenAddr: "127.0.0.1:0",
		Version:    "1.0.107-test",
		Caller:     "eagle",
		ResolveConfig: func() (HubConfig, error) {
			cfgMu.Lock()
			defer cfgMu.Unlock()
			if currentCfg == nil {
				return HubConfig{}, os.ErrNotExist
			}
			return *currentCfg, nil
		},
	})
	defer bridge.Close()

	// 1. Without saved credentials, bridge MUST NOT bind any port.
	if err := bridge.Sync(); err != nil {
		t.Fatalf("Sync without credentials failed: %v", err)
	}
	if h := bridge.Health(context.Background()); h.OK {
		t.Fatalf("expected bridge stopped when no credentials exist, got %+v", h)
	}

	// 2. Save valid Hub config -> Sync binds loopback and exposes /health & /mcp.
	tok1 := strings.Repeat("aa", 32)
	fp1 := strings.Repeat("11", 32)
	cfgMu.Lock()
	currentCfg = &HubConfig{
		Address:     "192.168.1.5:48739",
		Fingerprint: fp1,
		Token:       tok1,
		Name:        "Studio-Host",
	}
	cfgMu.Unlock()

	if err := bridge.Sync(); err != nil {
		t.Fatalf("Sync with credentials failed: %v", err)
	}
	health := bridge.Health(context.Background())
	if !health.OK || health.HubName != "Studio-Host" || health.HubID != fp1[:12] {
		t.Fatalf("unexpected health after Sync: %+v", health)
	}
	mcpURL := health.URL
	healthURL := strings.TrimSuffix(mcpURL, "/mcp") + "/health"

	// 3. ProbeLocalMCPHealth succeeds over loopback and never leaks token.
	boundAddr := strings.TrimPrefix(strings.TrimSuffix(mcpURL, "/mcp"), "http://")
	probed, ok := ProbeLocalMCPHealth(context.Background(), boundAddr)
	if !ok || probed.HubName != "Studio-Host" || probed.HubID != fp1[:12] {
		t.Fatalf("ProbeLocalMCPHealth failed: ok=%v probed=%+v", ok, probed)
	}

	// 4. Security: browser Origin header MUST be rejected (403).
	originReq, _ := http.NewRequest(http.MethodPost, mcpURL, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	originReq.Header.Set("Content-Type", "application/json")
	originReq.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(originReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Origin header status = %d, want 403", resp.StatusCode)
	}

	// 5. Security: DNS-rebinding Host header MUST be rejected (403).
	rebindReq, _ := http.NewRequest(http.MethodGet, healthURL, nil)
	rebindReq.Host = "evil.example:48738"
	resp, err = http.DefaultClient.Do(rebindReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("DNS rebinding Host status = %d, want 403", resp.StatusCode)
	}

	// 6. GET /mcp returns 405 Method Not Allowed (per Streamable HTTP spec).
	getResp, err := http.Get(mcpURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp status = %d, want 405", getResp.StatusCode)
	}

	// 7. POST /mcp initialize -> returns Mcp-Session-Id + serverInfo.
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test-client","version":"1.0"}}}`
	initResp, err := http.Post(mcpURL, "application/json", strings.NewReader(initBody))
	if err != nil {
		t.Fatal(err)
	}
	defer initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d, want 200", initResp.StatusCode)
	}
	sid := initResp.Header.Get("Mcp-Session-Id")
	if !strings.HasPrefix(sid, "lz-") {
		t.Fatalf("expected Mcp-Session-Id header, got %q", sid)
	}
	var rpcInit RPCResponse
	if err := json.NewDecoder(initResp.Body).Decode(&rpcInit); err != nil {
		t.Fatal(err)
	}
	if rpcInit.Error != nil {
		t.Fatalf("initialize returned RPC error: %+v", rpcInit.Error)
	}

	// 8. POST /mcp notification -> 202 Accepted.
	notifReq, _ := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	notifReq.Header.Set("Content-Type", "application/json")
	notifReq.Header.Set("Mcp-Session-Id", sid)
	notifResp, err := http.DefaultClient.Do(notifReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = notifResp.Body.Close()
	if notifResp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", notifResp.StatusCode)
	}

	// 9. POST /mcp tools/list -> returns all 11 Linzhuo MCP tools with zero token leakage.
	listReq, _ := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	listReq.Header.Set("Content-Type", "application/json")
	listReq.Header.Set("Mcp-Session-Id", sid)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	var rawList bytes.Buffer
	_, _ = rawList.ReadFrom(listResp.Body)
	if strings.Contains(rawList.String(), tok1) {
		t.Fatalf("hub token leaked in tools/list output")
	}
	var rpcList struct {
		Result struct {
			Tools []ToolDefinition `json:"tools"`
		} `json:"result"`
		Error *RPCError `json:"error"`
	}
	if err := json.Unmarshal(rawList.Bytes(), &rpcList); err != nil {
		t.Fatal(err)
	}
	if rpcList.Error != nil || len(rpcList.Result.Tools) != 17 {
		t.Fatalf("expected 17 MCP tools, got %d (err=%+v)", len(rpcList.Result.Tools), rpcList.Error)
	}

	// 10. Hot-swap Hub credentials keeps same listener URL and updates HubName.
	tok2 := strings.Repeat("bb", 32)
	cfgMu.Lock()
	currentCfg = &HubConfig{
		Address:     "192.168.1.5:48739",
		Fingerprint: fp1,
		Token:       tok2,
		Name:        "Studio-Host-V2",
	}
	cfgMu.Unlock()
	if err := bridge.Sync(); err != nil {
		t.Fatalf("hot-swap Sync failed: %v", err)
	}
	if h2 := bridge.Health(context.Background()); !h2.OK || h2.URL != mcpURL || h2.HubName != "Studio-Host-V2" {
		t.Fatalf("unexpected health after hot-swap: %+v", h2)
	}

	// 11. DELETE /mcp returns 204 No Content.
	delReq, _ := http.NewRequest(http.MethodDelete, mcpURL, nil)
	delReq.Header.Set("Mcp-Session-Id", sid)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /mcp status = %d, want 204", delResp.StatusCode)
	}

	// 12. Revoking credentials stops the loopback listener cleanly.
	cfgMu.Lock()
	currentCfg = nil
	cfgMu.Unlock()
	if err := bridge.Sync(); err != nil {
		t.Fatalf("Sync after revoke failed: %v", err)
	}
	if h3 := bridge.Health(context.Background()); h3.OK {
		t.Fatalf("expected bridge stopped after revoke, got %+v", h3)
	}
}
