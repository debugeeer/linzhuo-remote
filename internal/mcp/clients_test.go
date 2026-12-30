package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectConfigureAndRemoveAIClients(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(home, "AppData", "Roaming")
	env := aiClientEnv{homeDir: home, appDataDir: appData, goos: "windows"}

	// Seed Antigravity, Codex, Claude Code, Cursor, and Claude Desktop directories with existing configs.
	agyCfg := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	codexCfg := filepath.Join(home, ".codex", "config.toml")
	claudeCfg := filepath.Join(home, ".claude.json")
	cursorCfg := filepath.Join(home, ".cursor", "mcp.json")
	claudeDeskCfg := filepath.Join(appData, "Claude", "claude_desktop_config.json")

	for _, p := range []string{agyCfg, codexCfg, claudeCfg, cursorCfg, claudeDeskCfg} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(agyCfg, []byte(`{"mcpServers":{"chrome-devtools":{"command":"npx"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexOriginal := "# User comment preserved\n[mcp_servers.minimax]\nurl = \"http://127.0.0.1:18810/mcp\"\n\n[mcp_servers.linzhuo]\ncommand = \"old-path.exe\"\n\n[mcp_servers.linzhuo.env]\nFOO = \"bar\"\n\n[projects.\"c:\\\\code\"]\ntrust = \"high\"\n"
	if err := os.WriteFile(codexCfg, []byte(codexOriginal), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeCfg, []byte(`{"numStartups":42,"mcpServers":{"existing":{"command":"foo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorCfg, []byte(`{"mcpServers":{"figma":{"url":"https://mcp.figma.com"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	customExe := `D:\MyTools\Linzhuo\Linzhuo.exe`

	// 1. Initial detection sees all 5 installed; codex configured but outdated.
	detected := detectAIClientsWithEnv(env, DefaultLocalMCPURL, customExe)
	if len(detected) != 5 {
		t.Fatalf("expected 5 client descriptors, got %d", len(detected))
	}
	byID := map[string]DetectedAIClient{}
	for _, c := range detected {
		byID[c.ID] = c
		if !c.Detected {
			t.Fatalf("expected %s detected", c.ID)
		}
	}
	if !byID["codex"].Configured || byID["codex"].UpToDate {
		t.Fatalf("expected codex configured=true upToDate=false, got %+v", byID["codex"])
	}
	if byID["antigravity"].Configured {
		t.Fatalf("expected antigravity not yet configured")
	}

	// 2. Configure all 5 atomically.
	results := configureAIClientsWithEnv(env, []string{"antigravity", "codex", "claude-code", "cursor", "claude-desktop"}, DefaultLocalMCPURL, customExe)
	for _, r := range results {
		if !r.OK {
			t.Fatalf("configure %s failed: %s", r.ID, r.Error)
		}
	}

	// Verify Antigravity preserved chrome-devtools and wrote Streamable HTTP url.
	var agyJSON map[string]any
	rawAgy, _ := os.ReadFile(agyCfg)
	if err := json.Unmarshal(rawAgy, &agyJSON); err != nil {
		t.Fatal(err)
	}
	agyServers := agyJSON["mcpServers"].(map[string]any)
	if _, ok := agyServers["chrome-devtools"]; !ok {
		t.Fatalf("antigravity lost existing chrome-devtools entry")
	}
	if agyServers["linzhuo"].(map[string]any)["url"] != DefaultLocalMCPURL {
		t.Fatalf("unexpected antigravity linzhuo entry: %+v", agyServers["linzhuo"])
	}

	// Verify Codex preserved comments, minimax, and [projects], removed old .env, and updated url.
	rawCodex, _ := os.ReadFile(codexCfg)
	codexStr := string(rawCodex)
	if !strings.Contains(codexStr, "# User comment preserved") ||
		!strings.Contains(codexStr, "[mcp_servers.minimax]") ||
		!strings.Contains(codexStr, `[projects."c:\\code"]`) ||
		strings.Contains(codexStr, "old-path.exe") ||
		strings.Contains(codexStr, "[mcp_servers.linzhuo.env]") ||
		!strings.Contains(codexStr, "[mcp_servers.linzhuo]\nurl = \""+DefaultLocalMCPURL+"\"") {
		t.Fatalf("unexpected codex config.toml:\n%s", codexStr)
	}

	// Verify Claude Code preserved numStartups & existing servers and wrote type=http + url.
	var claudeJSON map[string]any
	rawClaude, _ := os.ReadFile(claudeCfg)
	if err := json.Unmarshal(rawClaude, &claudeJSON); err != nil {
		t.Fatal(err)
	}
	if claudeJSON["numStartups"].(float64) != 42 {
		t.Fatalf("claude.json lost numStartups")
	}
	claudeEntry := claudeJSON["mcpServers"].(map[string]any)["linzhuo"].(map[string]any)
	if claudeEntry["type"] != "http" || claudeEntry["url"] != DefaultLocalMCPURL {
		t.Fatalf("unexpected claude-code entry: %+v", claudeEntry)
	}

	// Verify Claude Desktop wrote custom local exe path cleanly.
	var deskJSON map[string]any
	rawDesk, _ := os.ReadFile(claudeDeskCfg)
	if err := json.Unmarshal(rawDesk, &deskJSON); err != nil {
		t.Fatal(err)
	}
	deskEntry := deskJSON["mcpServers"].(map[string]any)["linzhuo"].(map[string]any)
	if deskEntry["command"] != customExe {
		t.Fatalf("expected customExe %q in Claude Desktop, got %+v", customExe, deskEntry)
	}

	// 3. Re-detect confirms all 5 are now Configured && UpToDate.
	for _, c := range detectAIClientsWithEnv(env, DefaultLocalMCPURL, customExe) {
		if !c.Configured || !c.UpToDate {
			t.Fatalf("expected %s configured & upToDate, got %+v", c.ID, c)
		}
	}

	// 4. Remove codex and antigravity leaves all sibling entries intact.
	if res := removeAIClientWithEnv(env, "codex"); !res.OK {
		t.Fatalf("remove codex failed: %+v", res)
	}
	if res := removeAIClientWithEnv(env, "antigravity"); !res.OK {
		t.Fatalf("remove antigravity failed: %+v", res)
	}
	rawCodexAfter, _ := os.ReadFile(codexCfg)
	if strings.Contains(string(rawCodexAfter), "mcp_servers.linzhuo") || !strings.Contains(string(rawCodexAfter), "[mcp_servers.minimax]") {
		t.Fatalf("codex remove damaged sibling sections:\n%s", string(rawCodexAfter))
	}
	rawAgyAfter, _ := os.ReadFile(agyCfg)
	if strings.Contains(string(rawAgyAfter), "linzhuo") || !strings.Contains(string(rawAgyAfter), "chrome-devtools") {
		t.Fatalf("antigravity remove damaged sibling entries:\n%s", string(rawAgyAfter))
	}

	// 5. Corrupt user JSON is NEVER overwritten.
	if err := os.WriteFile(cursorCfg, []byte(`{corrupt json`), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptRes := configureAIClientsWithEnv(env, []string{"cursor"}, DefaultLocalMCPURL, customExe)
	if len(corruptRes) != 1 || corruptRes[0].OK {
		t.Fatalf("expected corrupt JSON to abort safely, got %+v", corruptRes)
	}
	stillCorrupt, _ := os.ReadFile(cursorCfg)
	if string(stillCorrupt) != `{corrupt json` {
		t.Fatalf("corrupt user file was unexpectedly modified")
	}
}
