package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const linzhuoMCPServerKey = "linzhuo"

// DetectedAIClient describes one mainstream local AI client that Linzhuo can
// automatically detect and configure without asking the user to copy prompts.
type DetectedAIClient struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Detected   bool   `json:"detected"`
	Configured bool   `json:"configured"`
	UpToDate   bool   `json:"upToDate"`
	ConfigPath string `json:"configPath"`
	Transport  string `json:"transport"` // "http" | "stdio"
	Endpoint   string `json:"endpoint"`
}

// AIClientApplyResult reports the outcome of configuring one AI client.
type AIClientApplyResult struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	ConfigPath string `json:"configPath,omitempty"`
	Error      string `json:"error,omitempty"`
}

type aiClientSpec struct {
	id        string
	name      string
	format    string // "json-url" | "json-claude-http" | "toml-codex" | "json-stdio"
	transport string // "http" | "stdio"
	detect    func(home, appData string) (detected bool, configPath string)
}

type aiClientEnv struct {
	homeDir    string
	appDataDir string
	goos       string
}

func defaultAIClientEnv() aiClientEnv {
	home, _ := os.UserHomeDir()
	appData, _ := os.UserConfigDir()
	return aiClientEnv{
		homeDir:    strings.TrimSpace(home),
		appDataDir: strings.TrimSpace(appData),
		goos:       runtime.GOOS,
	}
}

func pathExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func builtinAIClientSpecs(goos string) []aiClientSpec {
	return []aiClientSpec{
		{
			id:        "antigravity",
			name:      "Antigravity",
			format:    "json-url",
			transport: "http",
			detect: func(home, _ string) (bool, string) {
				if home == "" {
					return false, ""
				}
				cfgDir := filepath.Join(home, ".gemini", "config")
				agyDir := filepath.Join(home, ".gemini", "antigravity")
				cfgPath := filepath.Join(cfgDir, "mcp_config.json")
				return pathExists(cfgPath) || pathExists(cfgDir) || pathExists(agyDir), cfgPath
			},
		},
		{
			id:        "codex",
			name:      "Codex",
			format:    "toml-codex",
			transport: "http",
			detect: func(home, _ string) (bool, string) {
				if home == "" {
					return false, ""
				}
				codexDir := filepath.Join(home, ".codex")
				cfgPath := filepath.Join(codexDir, "config.toml")
				return pathExists(cfgPath) || pathExists(codexDir), cfgPath
			},
		},
		{
			id:        "claude-code",
			name:      "Claude Code",
			format:    "json-claude-http",
			transport: "http",
			detect: func(home, _ string) (bool, string) {
				if home == "" {
					return false, ""
				}
				cfgPath := filepath.Join(home, ".claude.json")
				claudeDir := filepath.Join(home, ".claude")
				return pathExists(cfgPath) || pathExists(claudeDir), cfgPath
			},
		},
		{
			id:        "cursor",
			name:      "Cursor",
			format:    "json-url",
			transport: "http",
			detect: func(home, _ string) (bool, string) {
				if home == "" {
					return false, ""
				}
				cursorDir := filepath.Join(home, ".cursor")
				cfgPath := filepath.Join(cursorDir, "mcp.json")
				return pathExists(cfgPath) || pathExists(cursorDir), cfgPath
			},
		},
		{
			id:        "claude-desktop",
			name:      "Claude Desktop",
			format:    "json-stdio",
			transport: "stdio",
			detect: func(home, appData string) (bool, string) {
				var base string
				switch goos {
				case "windows":
					if appData != "" {
						base = filepath.Join(appData, "Claude")
					}
				case "darwin":
					if home != "" {
						base = filepath.Join(home, "Library", "Application Support", "Claude")
					}
				default:
					if appData != "" {
						base = filepath.Join(appData, "Claude")
					}
				}
				if base == "" {
					return false, ""
				}
				cfgPath := filepath.Join(base, "claude_desktop_config.json")
				return pathExists(cfgPath) || pathExists(base), cfgPath
			},
		},
	}
}

func defaultExecutablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(exe)
}

// DetectAIClients scans standard local config paths for mainstream AI clients
// and reports whether each is installed and whether linzhuo MCP is configured.
func DetectAIClients(mcpURL, exePath string) []DetectedAIClient {
	return detectAIClientsWithEnv(defaultAIClientEnv(), mcpURL, exePath)
}

func detectAIClientsWithEnv(env aiClientEnv, mcpURL, exePath string) []DetectedAIClient {
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		mcpURL = DefaultLocalMCPURL
	}
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		exePath = defaultExecutablePath()
	}

	specs := builtinAIClientSpecs(env.goos)
	out := make([]DetectedAIClient, 0, len(specs))
	for _, spec := range specs {
		detected, cfgPath := spec.detect(env.homeDir, env.appDataDir)
		endpoint := mcpURL
		if spec.transport == "stdio" {
			endpoint = exePath
		}
		configured, upToDate := inspectAIClientConfig(spec, cfgPath, mcpURL, exePath)
		out = append(out, DetectedAIClient{
			ID:         spec.id,
			Name:       spec.name,
			Detected:   detected,
			Configured: configured,
			UpToDate:   upToDate,
			ConfigPath: cfgPath,
			Transport:  spec.transport,
			Endpoint:   endpoint,
		})
	}
	return out
}

// ConfigureAIClients atomically writes or updates the linzhuo MCP entry for the
// selected client IDs, strictly preserving all other entries and settings.
func ConfigureAIClients(ids []string, mcpURL, exePath string) []AIClientApplyResult {
	return configureAIClientsWithEnv(defaultAIClientEnv(), ids, mcpURL, exePath)
}

func configureAIClientsWithEnv(env aiClientEnv, ids []string, mcpURL, exePath string) []AIClientApplyResult {
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		mcpURL = DefaultLocalMCPURL
	}
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		exePath = defaultExecutablePath()
	}

	specs := builtinAIClientSpecs(env.goos)
	byID := make(map[string]aiClientSpec, len(specs))
	for _, s := range specs {
		byID[s.id] = s
	}

	seen := make(map[string]bool, len(ids))
	results := make([]AIClientApplyResult, 0, len(ids))
	for _, rawID := range ids {
		id := strings.ToLower(strings.TrimSpace(rawID))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		spec, ok := byID[id]
		if !ok {
			results = append(results, AIClientApplyResult{
				ID:    id,
				Name:  id,
				OK:    false,
				Error: "不支持的 AI 客户端标识",
			})
			continue
		}
		_, cfgPath := spec.detect(env.homeDir, env.appDataDir)
		if cfgPath == "" {
			results = append(results, AIClientApplyResult{
				ID:    spec.id,
				Name:  spec.name,
				OK:    false,
				Error: "无法定位该 AI 客户端的配置路径",
			})
			continue
		}
		err := upsertAIClientConfig(spec, cfgPath, mcpURL, exePath)
		res := AIClientApplyResult{
			ID:         spec.id,
			Name:       spec.name,
			OK:         err == nil,
			ConfigPath: cfgPath,
		}
		if err != nil {
			res.Error = err.Error()
		}
		results = append(results, res)
	}
	return results
}

// RemoveAIClient removes ONLY the "linzhuo" MCP entry from the specified client.
func RemoveAIClient(id string) AIClientApplyResult {
	return removeAIClientWithEnv(defaultAIClientEnv(), id)
}

func removeAIClientWithEnv(env aiClientEnv, rawID string) AIClientApplyResult {
	id := strings.ToLower(strings.TrimSpace(rawID))
	for _, spec := range builtinAIClientSpecs(env.goos) {
		if spec.id != id {
			continue
		}
		_, cfgPath := spec.detect(env.homeDir, env.appDataDir)
		if cfgPath == "" {
			return AIClientApplyResult{ID: spec.id, Name: spec.name, OK: false, Error: "无法定位配置文件路径"}
		}
		err := deleteAIClientConfig(spec, cfgPath)
		res := AIClientApplyResult{ID: spec.id, Name: spec.name, OK: err == nil, ConfigPath: cfgPath}
		if err != nil {
			res.Error = err.Error()
		}
		return res
	}
	return AIClientApplyResult{ID: id, Name: id, OK: false, Error: "不支持的 AI 客户端标识"}
}

func inspectAIClientConfig(spec aiClientSpec, cfgPath, mcpURL, exePath string) (configured, upToDate bool) {
	if cfgPath == "" {
		return false, false
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false, false
	}
	if spec.format == "toml-codex" {
		return inspectCodexTOML(string(raw), mcpURL)
	}
	var root map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root); err != nil {
		return false, false
	}
	servers, _ := root["mcpServers"].(map[string]any)
	entry, ok := servers[linzhuoMCPServerKey].(map[string]any)
	if !ok {
		return false, false
	}
	switch spec.format {
	case "json-url":
		u, _ := entry["url"].(string)
		return true, strings.TrimSpace(u) == mcpURL
	case "json-claude-http":
		u, _ := entry["url"].(string)
		typ, _ := entry["type"].(string)
		return true, strings.TrimSpace(u) == mcpURL && (typ == "http" || typ == "streamable-http")
	case "json-stdio":
		cmd, _ := entry["command"].(string)
		return true, exePath != "" && strings.EqualFold(strings.TrimSpace(cmd), exePath)
	default:
		return true, false
	}
}

func upsertAIClientConfig(spec aiClientSpec, cfgPath, mcpURL, exePath string) error {
	if spec.format == "toml-codex" {
		return upsertCodexTOML(cfgPath, mcpURL)
	}
	if spec.format == "json-stdio" && strings.TrimSpace(exePath) == "" {
		return errors.New("无法确定当前邻桌程序路径")
	}

	root := make(map[string]any)
	if raw, err := os.ReadFile(cfgPath); err == nil {
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) > 0 {
			if unmarshalErr := json.Unmarshal(trimmed, &root); unmarshalErr != nil {
				return fmt.Errorf("现有配置文件 JSON 格式损坏，为避免覆盖已中止写入 (%s)", filepath.Base(cfgPath))
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	var servers map[string]any
	if existing, ok := root["mcpServers"]; ok && existing != nil {
		m, isMap := existing.(map[string]any)
		if !isMap {
			return fmt.Errorf("现有配置文件中的 mcpServers 结构异常 (%s)", filepath.Base(cfgPath))
		}
		servers = m
	} else {
		servers = make(map[string]any)
		root["mcpServers"] = servers
	}

	switch spec.format {
	case "json-url":
		servers[linzhuoMCPServerKey] = map[string]any{
			"url": mcpURL,
		}
	case "json-claude-http":
		servers[linzhuoMCPServerKey] = map[string]any{
			"type": "http",
			"url":  mcpURL,
		}
	case "json-stdio":
		servers[linzhuoMCPServerKey] = map[string]any{
			"command": exePath,
			"args":    []string{"mcp", "--hub", "auto"},
		}
	default:
		return errors.New("未知的配置格式")
	}

	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}
	encoded = append(encoded, '\n')
	return writeFileAtomic(cfgPath, encoded)
}

func deleteAIClientConfig(spec aiClientSpec, cfgPath string) error {
	if spec.format == "toml-codex" {
		return removeCodexTOML(cfgPath)
	}
	raw, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	var root map[string]any
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil
	}
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return fmt.Errorf("现有配置文件 JSON 格式损坏，无法安全移除 (%s)", filepath.Base(cfgPath))
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}
	if _, exists := servers[linzhuoMCPServerKey]; !exists {
		return nil
	}
	delete(servers, linzhuoMCPServerKey)
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writeFileAtomic(cfgPath, encoded)
}

// --- Section-preserving TOML helpers for Codex ~/.codex/config.toml ---

func isLinzhuoTOMLSection(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return false
	}
	if strings.HasPrefix(trimmed, "[[") {
		return false
	}
	header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	return header == "mcp_servers.linzhuo" ||
		header == `mcp_servers."linzhuo"` ||
		header == `mcp_servers.'linzhuo'` ||
		strings.HasPrefix(header, "mcp_servers.linzhuo.") ||
		strings.HasPrefix(header, `mcp_servers."linzhuo".`) ||
		strings.HasPrefix(header, `mcp_servers.'linzhuo'.`)
}

func isAnyTOMLTableHeader(trimmed string) bool {
	return strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")
}

func inspectCodexTOML(content, mcpURL string) (configured, upToDate bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	inLinzhuo := false
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if isAnyTOMLTableHeader(trimmed) {
			inLinzhuo = isLinzhuoTOMLSection(trimmed)
			if inLinzhuo {
				configured = true
			}
			continue
		}
		if !inLinzhuo || trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(key) == "url" {
			unquoted := strings.Trim(strings.TrimSpace(val), `"'`)
			if unquoted == mcpURL {
				upToDate = true
			}
		}
	}
	return configured, upToDate
}

func stripCodexLinzhuoSections(content string) (cleaned string, hadCRLF bool) {
	hadCRLF = strings.Contains(content, "\r\n")
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	out := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isAnyTOMLTableHeader(trimmed) {
			if isLinzhuoTOMLSection(trimmed) {
				skipping = true
				// Also trim a single blank spacer line immediately preceding the removed block.
				if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
					out = out[:len(out)-1]
				}
				continue
			}
			skipping = false
		}
		if !skipping {
			out = append(out, line)
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n"), hadCRLF
}

func upsertCodexTOML(cfgPath, mcpURL string) error {
	raw, err := os.ReadFile(cfgPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取 Codex 配置文件失败: %w", err)
	}
	cleaned, hadCRLF := stripCodexLinzhuoSections(string(raw))
	block := fmt.Sprintf("[mcp_servers.linzhuo]\nurl = %q\n", mcpURL)
	var finalContent string
	if strings.TrimSpace(cleaned) == "" {
		finalContent = block
	} else {
		finalContent = cleaned + "\n\n" + block
	}
	if hadCRLF {
		finalContent = strings.ReplaceAll(finalContent, "\n", "\r\n")
	}
	return writeFileAtomic(cfgPath, []byte(finalContent))
}

func removeCodexTOML(cfgPath string) error {
	raw, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取 Codex 配置文件失败: %w", err)
	}
	cleaned, hadCRLF := stripCodexLinzhuoSections(string(raw))
	finalContent := ""
	if cleaned != "" {
		finalContent = cleaned + "\n"
	}
	if hadCRLF {
		finalContent = strings.ReplaceAll(finalContent, "\n", "\r\n")
	}
	return writeFileAtomic(cfgPath, []byte(finalContent))
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".linzhuo-mcp-cfg-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时配置文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows rename over existing file can occasionally fail if briefly held.
		if copyErr := os.WriteFile(path, data, 0o600); copyErr != nil {
			return err
		}
		_ = os.Remove(tmpPath)
		cleanup = false
		return nil
	}
	cleanup = false
	return nil
}
