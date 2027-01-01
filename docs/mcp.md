# Linzhuo Native MCP Server (`Linzhuo.exe mcp`) / 邻桌原生 Go MCP 服务器

Linzhuo Desktop (`Linzhuo.exe` on Windows, `Linzhuo.app/Contents/MacOS/Linzhuo` on macOS, `lanremote-desktop` on Linux) embeds a **zero-Node.js, zero-extra-binary, zero-extra-dependency native Go Model Context Protocol (MCP) server** over stdio (`JSON-RPC 2.0`). AI coding and desktop agents (**Antigravity**, **Codex CLI**, **Claude Code**, etc.) can inspect and control authorized LAN Linzhuo devices under **live human supervision and instant takeover** — with no separate CLI download required.

邻桌桌面端单程序（Windows 为 `Linzhuo.exe`，macOS 为 `Linzhuo.app/Contents/MacOS/Linzhuo`，Linux 为 `lanremote-desktop`）已直接内置**零 Node.js、零额外可执行文件、零第三方依赖的原生 Go MCP 服务器**（基于 stdio JSON-RPC 2.0）。**Antigravity (AGY)**、**Codex CLI**、**Claude Code** 等 AI Agent 可在**人工实时监督与一键接管**保护下安全操作已授权的局域网设备，无需单独下载命令行工具。

---

## Quick Start: 3-Step Zero-CLI Desktop Setup (Recommended) / 快速开始：三步零命令行桌面端配置（推荐）

When your AI agent runs on a "brain" machine (or on the same controller PC) while you supervise remote sessions live in **Linzhuo Desktop** on your main controller PC (`Host`), setup requires **zero command line**:

无论是 AI Agent 运行在另一台局域网“大脑机”（如开发机 / Mac / Linux 服务器），还是直接运行在主控电脑本机，你都可以在主力电脑（`Host`）的邻桌桌面端里实时旁观、随时一键接管或暂停，全程**无需命令行操作**：

1. **Enable AI Hub / 开启 AI 枢纽**
   Open Linzhuo Desktop on your controller PC -> **Settings -> AI Hub (`设置 → AI 枢纽`)** -> toggle **ON**.
   在主控电脑上打开邻桌桌面端，进入 **设置 → AI 枢纽（Settings -> AI Hub）**，打开总开关。
2. **Authorize Your AI Machine / 一键授权大脑机**
   Click **Authorize (`一键授权`)** next to any paired brain machine. Linzhuo automatically pushes the pinned TLS 1.3 Hub credentials to that machine's `mcp-hub.json` over TLS 1.3 — **zero command line and zero manual token copying**. (When AI runs locally on the controller PC itself, local `mcp-hub.json` is written automatically when AI Hub is enabled.)
   在已配对的大脑机旁点击 **一键授权（Authorize）**。邻桌会通过 TLS 1.3 自动将受保护的枢纽凭证同步到对方电脑的 `mcp-hub.json`，全程无需敲命令或手动复制 Token。（如果 AI 就运行在当前主控电脑上，开启 AI 枢纽时本机凭证会自动就绪。）
3. **Copy & Paste AI Auto-Install Prompt / 复制安装提示词**
   Click **Copy AI Auto-Install Prompt (`复制安装提示词`)** and paste it directly into **Antigravity (AGY)**, **Codex CLI**, or **Claude Code**. The prompt configures the built-in single-binary command `Linzhuo.exe mcp --hub auto` (with **zero secrets in the prompt or MCP config file**).
   点击 **复制安装提示词（Copy AI Auto-Install Prompt）**，直接粘贴到 **Antigravity (AGY)**、**Codex CLI** 或 **Claude Code** 对话框中即可自动完成接入——命令直接使用桌面端自带的 `Linzhuo.exe mcp --hub auto`，**提示词与配置文件中均不含任何明文密钥**。

> **Automatic Credential Discovery / 自动凭证发现**: `--hub auto` checks `<UserConfigDir>/Linzhuo/mcp-hub.json` first and, on Windows, automatically falls back to `%ProgramData%\Linzhuo\mcp-hub.json` (when `LinzhuoService` stores shared credentials there). No manual file path is needed.

---

## Client Configuration Examples / 客户端配置示例

Most users never need to edit these files by hand — Step 3 above generates and applies them automatically. For manual verification or custom flags (`--caller`, `--allow-device`, `--read-only`):

大多数情况下通过上文第 3 步的「复制安装提示词」即可自动写入。如需手工核对或附加 `--caller`、`--allow-device`、`--read-only` 参数，可参考以下配置：

### 1. Antigravity (`mcp_config.json`)

```json
{
  "mcpServers": {
    "linzhuo": {
      "command": "C:/Program Files/Linzhuo/Linzhuo.exe",
      "args": ["mcp", "--hub", "auto", "--caller", "antigravity"]
    }
  }
}
```

### 2. Codex CLI (`~/.codex/config.toml`)

```toml
[mcp_servers.linzhuo]
command = "C:/Program Files/Linzhuo/Linzhuo.exe"
args = ["mcp", "--hub", "auto", "--caller", "codex", "--allow-device", "pc2"]
```

### 3. Claude Code (`~/.claude.json` or `.mcp.json`)

Windows:

```json
{
  "mcpServers": {
    "linzhuo": {
      "type": "stdio",
      "command": "C:/Program Files/Linzhuo/Linzhuo.exe",
      "args": ["mcp", "--hub", "auto", "--allow-device", "Lab-PC,Mac-Mini"]
    }
  }
}
```

macOS (using the bundled desktop binary — no separate CLI binary needed):

```json
{
  "mcpServers": {
    "linzhuo": {
      "type": "stdio",
      "command": "/Applications/Linzhuo.app/Contents/MacOS/Linzhuo",
      "args": ["mcp", "--hub", "auto", "--caller", "mac-claude"]
    }
  }
}
```

Read-only observation mode (connect + capture screen + read clipboard, zero input injection) / 只读观察模式（允许连接并截屏/读剪贴板，零键鼠注入）：

```json
{
  "mcpServers": {
    "linzhuo-ro": {
      "type": "stdio",
      "command": "C:/Program Files/Linzhuo/Linzhuo.exe",
      "args": ["mcp", "--hub", "auto", "--read-only", "--allow-device", "Lab-PC"]
    }
  }
}
```

> Note on Windows: `Linzhuo.exe` is built with `-H=windowsgui`, so MCP hosts (Antigravity, Codex CLI, Claude Code) spawn `Linzhuo.exe mcp --hub auto` over stdio pipes cleanly with **zero flashing black console windows** and zero stdout pollution.

---

## Exposed MCP Tools (18) / 提供的 MCP 工具（共 18 项）

1. `list_devices` — Lists authorized and discovered LAN devices (`id`, `name`, `os`, `address`, `group`, `paired`, `state`, plus Hub status fields in `--hub` mode); supports optional `scan: true` in direct mode.
2. `connect_device` — Delegates connection through the Host Hub (`POST /hub/v1/connect`) or connects directly over TLS 1.3 (SHA-256 certificate pinned) + WebRTC, strictly by safe `id` or `name`.
3. `disconnect_device` — Releases all remote keys/buttons and disconnects the active Hub-delegated or direct session (or a specific device).
4. `agent_status` — Reports supervision state (`paused`, `read_only`, `connected`, active device OS/capabilities, frame dimensions, local monitor URL, and live Hub status when in `--hub` mode).
5. `capture_screen` — Captures the latest remote desktop frame (or a native-resolution cropped `region`) scaled to `max_width` (default `1280`, JPEG or PNG) and returns both an MCP `image` block and exact pixel dimensions.
6. `wait_for_change` — Waits until the remote screen (or a specified `region`) visually changes above threshold or times out, returning the updated frame and change metrics.
7. `mouse_action` — `move`, `click`, `double_click`, `right_click`, `drag`, `scroll` using normalized `[0..1]` or pixel coordinates relative to the latest frame, with optional post-action screenshot (`capture_after_ms`).
8. `keyboard_action` — `type_text`, `press_key`, and `hotkey` (e.g. `Ctrl+C`, `Alt+Tab`, `Meta+L`), with `use_clipboard: true` for IME-safe ASCII/Unicode text entry.
9. `clipboard_read` — Reads bounded UTF-8 text from the remote clipboard (with automatic secret redaction).
10. `clipboard_write` — Writes bounded UTF-8 text to the remote clipboard (`paste: true` by default triggers paste; pass `paste: false` to only populate the clipboard).
11. `send_file` — Sends a local regular file to the remote desktop's `Downloads/Linzhuo` folder (up to 64 MiB).
12. `fetch_file` — Fetches a file from the remote desktop and saves it locally (up to 128 MiB over streaming HTTPS; accepts an absolute path or `"latest-download"`, with sensitive system/credential paths blocked).
13. `list_files` — Lists non-sensitive files and folders in a remote directory (defaults to `"downloads"`; also supports `"linzhuo"` or any non-blocked absolute path), sorted newest-first.
14. `list_displays` — Lists monitors on the connected remote device along with active display ID, dimensions, and multi-display switch capability.
15. `switch_display` — Hot-switches the active captured monitor on a multi-display remote device by display ID.
16. `list_windows` — Lists visible top-level windows on the remote desktop (app name, bounds, active/minimized state; sensitive app titles are masked as `"[protected]"`).
17. `focus_window` — Brings a non-sensitive remote window to the foreground by `window_id`, app name, or title substring (blocks protected sensitive apps).
18. `group_action` — Executes a single MCP action across all authorized devices in a device group (or an explicit `devices` list) in parallel or sequential order, enforcing allowlist, read-only, human pause, and sensitive-app guards per device.

---

## Security & Human Supervision Model / 安全模型与人工接管

- **Zero-Token LLM Isolation（凭证与大模型完全隔离）**:
  - Pairing links (`lanremote://...`), Hub pairing URIs (`linzhuo-hub://...`), raw Bearer tokens, TLS private keys, and the monitor CSRF token **never appear** in auto-install prompts, `mcp_config.json`, MCP tool responses, errors, audit logs, or `stderr`.
  - Hub credentials are provisioned over TLS 1.3 via **Authorize (`一键授权`)** (or saved once via `--save-hub`) into `0600` `<UserConfigDir>/Linzhuo/mcp-hub.json` (with Windows `%ProgramData%\Linzhuo\mcp-hub.json` service fallback). Passing a raw `linzhuo-hub://` URI to `--hub` or `connect_device` is explicitly rejected.
  - Every Hub API call uses **TLS 1.3 with strict SHA-256 leaf certificate fingerprint pinning** (verified before transmitting `Authorization: Bearer`) and enforces private LAN / overlay / loopback IP checks.
  - Every text response, error, clipboard read, and audit record passes through secret redaction. Typed text and clipboard write contents are never stored in the audit log (only character/byte counts).
- **Device Allowlist (`--allow-device`)**:
  - Restricts both discovery visibility (`list_devices`) and connections (`connect_device`) to explicitly listed LAN devices in both Host Hub and direct P2P modes.
- **Read-Only Mode (`--read-only`)**:
  - Permits read-only inspection and file-fetch tools (`list_devices`, `connect_device`, `disconnect_device`, `agent_status`, `capture_screen`, `wait_for_change`, `clipboard_read`, `fetch_file`, `list_files`, `list_displays`, `list_windows`, and read-only actions in `group_action`).
  - Hard-blocks mutating tools (`mouse_action`, `keyboard_action`, `clipboard_write`, `send_file`, `switch_display`, `focus_window`, and mutating `group_action` actions) locally and passes `readOnly: true` when connecting to a Host Hub.
- **Dual-Layer Human Takeover (Host Hub + Local Loopback Monitor)**:
  - **Host Hub Supervision**: When the Host operator pauses or terminates AI delegation (or auto-pause triggers on local mouse/keyboard activity), the MCP server immediately surfaces a clear actionable status (`Paused by Host operator...` / `Terminated by Host operator...`) and cleanly detaches terminated sessions.
  - **Local Human Takeover Monitor (`127.0.0.1` only)**: Strictly bound to loopback (`--monitor-addr` rejects non-loopback IPs) and protected by `Host`/`Origin` checks plus a per-process 256-bit random CSRF token (`X-Linzhuo-CSRF`) on all `POST /api/*` routes.
    - **Pause Agent / Take Over (`POST /api/pause`)**: Immediately blocks `mouse_action`, `keyboard_action`, `clipboard_write`, and `connect_device`, informs the AI agent that the local human operator took over, and releases held inputs.
    - **Resume Agent (`POST /api/resume`)**: Hands control back to the AI agent.
    - **Emergency Disconnect (`POST /api/disconnect`)**: Immediately releases remote inputs, tears down the active Hub or direct session, and leaves the agent paused.

---

## Advanced: Manual CLI, `--save-hub`, and Direct LAN P2P Mode / 高级用法：手动命令行与本机直连

Both the desktop binary (`Linzhuo.exe mcp ...` / `Linzhuo mcp ...`) and the standalone CLI binary (`lanremote mcp ...`) share the exact same CLI runner and flags.

桌面端单程序（`Linzhuo.exe mcp ...` / `Linzhuo mcp ...`）与独立命令行程序（`lanremote mcp ...`）共用同一套 MCP CLI 实现与全部参数。

### Manual Hub Pairing (`--save-hub`) / 手动保存枢纽凭证

Useful for headless Linux/macOS boxes that are not paired via Linzhuo Desktop, or when storing credentials in a custom file path:

适用于未安装桌面端的无头 Linux/macOS 服务器，或需要将枢纽配置存放在自定义路径的场景：

```bash
# Save once to <UserConfigDir>/Linzhuo/mcp-hub.json (mode 0600); never echoes token:
Linzhuo.exe mcp --save-hub "linzhuo-hub://192.168.1.5:48739/<64-hex-sha256-fp>#<64-hex-token>"
# Or with the standalone CLI:
lanremote mcp --save-hub "linzhuo-hub://192.168.1.5:48739/<64-hex-sha256-fp>#<64-hex-token>"
```

- If the Host's LAN IP changes, override only the address while reusing the pinned fingerprint and Bearer token via `--hub 192.168.1.8:48739`.
- To load a specific JSON file, pass `--hub /path/to/mcp-hub.json`.

### Direct LAN P2P Mode (Without Host Hub) / 本机直连局域网模式

Omit `--hub` to connect directly from the MCP machine over LAN WebRTC without a Host Hub:

省略 `--hub` 参数即可直接从运行 MCP 的本机发起局域网 WebRTC 连接：

1. Pair target LAN devices once in Linzhuo Desktop (saved in local `owner-invites.json`, or running via local `LinzhuoService`).
2. Ensure `ffmpeg` is in `PATH`, cached by Linzhuo Desktop, or specified via `--ffmpeg` for H.264 screen frame decoding.
3. Run `Linzhuo.exe mcp --allow-device Workstation-PC --start-paused` (or `lanremote mcp ...`). The loopback-only local human supervision URL (e.g. `http://127.0.0.1:54321`) is printed strictly to `stderr`.

### CLI Flags Reference / 命令行参数一览

| Flag | Default | Description / 说明 |
| --- | --- | --- |
| `--hub` | *(empty)* | Enable Host Hub delegation mode (`auto`/`default` auto-discovers `<UserConfigDir>/Linzhuo/mcp-hub.json`, falling back to `%ProgramData%\Linzhuo\mcp-hub.json` on Windows; `<host:port>` overrides Hub address while reusing saved fingerprint + token; `<path.json>` loads a custom JSON file). / 启用主控端 Hub 委派模式（支持 `auto`/`default` 自动发现、`host:port` 地址覆盖或指定 `.json` 路径）。 |
| `--save-hub` | *(empty)* | Parse a `linzhuo-hub://` pairing URI, save it securely to `<UserConfigDir>/Linzhuo/mcp-hub.json` (`0600`, or the `.json` path given by `--hub`), print a safe confirmation to `stderr` (never echoing the token), and exit `0`. / 手动解析并安全保存 Hub 配对链接至本地 `mcp-hub.json`（权限 `0600`），仅输出脱敏确认后退出。 |
| `--caller` | *(hostname)* | Caller display name shown on the Host Hub supervision banner (e.g. `eagle` -> `AI（来自 eagle）正在操控 pc2`). / 显示在主控端监督横幅中的调用方名称（默认取本机主机名）。 |
| `--monitor-addr` | `127.0.0.1:0` | Loopback-only HTTP bind address for the local human takeover dashboard (`127.0.0.1` or `::1` only). / 本机人工监督与接管控制台地址（强制仅绑定回环网卡）。 |
| `--allow-device` | *(empty)* | Comma-separated allowlist of device names, 12-char IDs, or LAN addresses. Works in both `--hub` and direct modes: disallowed devices are hidden from `list_devices` and blocked on `connect_device`. / 逗号分隔的设备白名单（设备名、12 位 ID 或局域网地址）；Hub 与直连模式均生效，未在白名单中的设备不会暴露且禁止连接。 |
| `--start-paused` | `false` | Start in paused/human-takeover state until the operator clicks **Resume Agent** in the local monitor. / 启动即暂停 AI 控制，需人工在本地控制台点击「Resume Agent」后才放行操作。 |
| `--read-only` | `false` | Strictly allow only read-only inspection tools (`list_devices`, `connect_device`, `disconnect_device`, `agent_status`, `capture_screen`, `wait_for_change`, `clipboard_read`, `fetch_file`, `list_files`, `list_displays`, `list_windows`, and read-only `group_action`) — zero mouse, keyboard, clipboard-write, file-upload, display-switch, or window-focus mutations. In `--hub` mode, also sends `readOnly: true` to the Hub. / 只读模式：仅放行只读观察与拉取工具（含设备/窗口/显示器/文件列表、截屏、等待画面变化、读剪贴板、拉取文件及只读群组动作），硬禁用键鼠、写入剪贴板、发文件、切屏与切换焦点（Hub 模式下同步声明 `readOnly: true`）。 |
| `--ffmpeg` | *(auto)* | Optional path to `ffmpeg` executable for H.264 frame decoding (direct mode). / 可选的 `ffmpeg` 可执行文件路径（直连模式使用）。 |
