# Linzhuo Native MCP Server (`lanremote mcp`) / 邻桌原生 Go MCP 服务器

`lanremote mcp` embeds a **zero-Node.js, zero-extra-dependency native Go Model Context Protocol (MCP) server** over stdio (`JSON-RPC 2.0`), allowing AI coding and desktop agents (**Codex CLI**, **Claude Code**, **Antigravity**, etc.) to inspect and control already-paired LAN Linzhuo hosts under **live local human supervision and instant takeover**.

`lanremote mcp` 在单二进制中内置了**零 Node.js、零额外第三方依赖的原生 Go MCP 服务器**（基于 stdio JSON-RPC 2.0），让 **Codex CLI**、**Claude Code**、**Antigravity** 等 AI Agent 能够在**本机人工实时监督与一键接管**的保护下，安全地查看并操作局域网内已配对的邻桌设备。

---

## Quick Start / 快速开始

1. Pair target LAN devices once in Linzhuo desktop (so they are saved in local `owner-invites.json`, or running via local `LinzhuoService`).
   先在邻桌桌面端完成一次设备配对（将机主配对凭证保存在本机 `owner-invites.json`，或连接本机 `LinzhuoService`）。
2. Make sure `ffmpeg` is in `PATH`, cached by Linzhuo desktop, or passed via `--ffmpeg`.
   确保系统 `PATH` 或邻桌缓存目录中可用 `ffmpeg`（或通过 `--ffmpeg` 指定路径），用于实时解码 H.264 画面帧。
3. Configure your MCP client using one of the snippets below. When started, `lanremote mcp` prints the **loopback-only local human supervision URL** (e.g. `http://127.0.0.1:54321`) to `stderr` — never polluting MCP `stdout`.
   按下文配置你的 MCP 客户端。启动后，`lanremote mcp` 仅向 `stderr` 打印本机回环监督控制台地址（如 `http://127.0.0.1:54321`），绝不污染 `stdout` 协议流。

### CLI Flags / 命令行参数

| Flag | Default | Description / 说明 |
| --- | --- | --- |
| `--monitor-addr` | `127.0.0.1:0` | Loopback-only HTTP bind address for the local human takeover dashboard (`127.0.0.1` or `::1` only). / 本机人工监督与接管控制台地址（强制仅绑定回环网卡）。 |
| `--allow-device` | *(empty)* | Comma-separated allowlist of device names, 12-char IDs, or LAN addresses. Disallowed devices are hidden from `list_devices` and blocked on `connect_device`. / 逗号分隔的设备白名单（设备名、12 位 ID 或局域网地址）；未在白名单中的设备不会暴露且禁止连接。 |
| `--start-paused` | `false` | Start in paused/human-takeover state until the operator clicks **Resume Agent** in the local monitor. / 启动即暂停 AI 控制，需人工在本地控制台点击「Resume Agent」后才放行操作。 |
| `--read-only` | `false` | Strictly allow only `list_devices`, `agent_status`, `capture_screen`, and `clipboard_read` — zero input injection. / 只读模式：仅允许查看设备、状态、截屏与读剪贴板，完全禁止键鼠注入与写入。 |
| `--ffmpeg` | *(auto)* | Optional path to `ffmpeg` executable for H.264 frame decoding. / 可选的 `ffmpeg` 可执行文件路径。 |

---

## Client Configuration / 客户端配置示例

### 1. Codex CLI (`~/.codex/config.toml` or JSON MCP config)

TOML (`~/.codex/config.toml`):

```toml
[mcp_servers.linzhuo]
command = "lanremote"
args = ["mcp", "--allow-device", "Workstation-PC", "--start-paused"]
```

JSON equivalent:

```json
{
  "mcpServers": {
    "linzhuo": {
      "command": "lanremote",
      "args": ["mcp", "--allow-device", "Workstation-PC", "--start-paused"]
    }
  }
}
```

### 2. Claude Code (`~/.claude.json` or `.mcp.json`)

```json
{
  "mcpServers": {
    "linzhuo": {
      "type": "stdio",
      "command": "/absolute/path/to/lanremote",
      "args": ["mcp", "--allow-device", "Lab-PC,Mac-Mini"]
    }
  }
}
```

Or read-only inspection mode / 只读观察模式：

```json
{
  "mcpServers": {
    "linzhuo-ro": {
      "type": "stdio",
      "command": "/absolute/path/to/lanremote",
      "args": ["mcp", "--read-only", "--allow-device", "Lab-PC"]
    }
  }
}
```

### 3. Antigravity (`mcp_config.json`)

```json
{
  "mcpServers": {
    "linzhuo": {
      "command": "C:/Program Files/Linzhuo/lanremote.exe",
      "args": ["mcp", "--monitor-addr", "127.0.0.1:48739", "--allow-device", "Office-PC"]
    }
  }
}
```

---

## Exposed MCP Tools / 提供的 MCP 工具

1. `list_devices` — Lists safe device descriptors (`id`, `name`, `os`, `address`, `paired`, `state`); supports optional `scan: true`.
2. `connect_device` — Connects over TLS 1.3 (SHA-256 certificate pinned) + WebRTC to an authorized paired device by safe `id` or `name`.
3. `disconnect_device` — Releases all remote keys/buttons and disconnects the active session.
4. `agent_status` — Reports supervision state (`paused`, `read_only`, `connected`, active device, frame dimensions, local monitor URL).
5. `capture_screen` — Captures the latest remote desktop frame scaled to `max_width` (default `1280`, JPEG or PNG) and returns both an MCP `image` block and exact pixel dimensions.
6. `mouse_action` — `move`, `click`, `double_click`, `right_click`, `drag`, `scroll` using normalized `[0..1]` or pixel coordinates relative to the latest frame.
7. `keyboard_action` — `type_text` (ASCII keystrokes, with automatic clipboard-paste fallback for Unicode/CJK when supported), `press_key`, and `hotkey` (e.g. `Ctrl+C`, `Alt+Tab`).
8. `clipboard_read` — Reads bounded UTF-8 text from the remote clipboard (with automatic secret redaction).
9. `clipboard_write` — Writes bounded UTF-8 text via Linzhuo's `clipboard-paste` DataChannel protocol (writes to remote clipboard and triggers paste on the focused window).

---

## Security & Human Supervision Model / 安全模型与人工接管

- **Zero-Token LLM Isolation（凭证与大模型完全隔离）**:
  - Pairing links (`lanremote://...`), raw Bearer tokens, TLS private keys, and the monitor CSRF token **never appear** in MCP tool responses, errors, or audit logs.
  - The LLM only sees a 12-character lowercase hex fingerprint prefix (`id`), device name, OS, and `host:port`. Raw `lanremote://` links passed to `connect_device` are explicitly rejected.
  - Every text response, error, clipboard read, and audit record passes through secret redaction. Typed text and clipboard write contents are never stored in the audit log (only character/byte counts).
- **Device Allowlist (`--allow-device`)**:
  - Restricts both discovery visibility (`list_devices`) and connections (`connect_device`) to explicitly listed LAN devices.
- **Read-Only Mode (`--read-only`)**:
  - Hard-blocks `connect_device`, `disconnect_device`, `mouse_action`, `keyboard_action`, and `clipboard_write`, guaranteeing zero remote input injection.
- **Local Human Takeover Monitor (`127.0.0.1` only)**:
  - Strictly bound to loopback (`--monitor-addr` rejects non-loopback IPs) and protected by `Host`/`Origin` checks plus a per-process 256-bit random CSRF token (`X-Linzhuo-CSRF`) on all `POST /api/*` routes.
  - **Pause Agent / Take Over (`POST /api/pause`)**: Immediately blocks `mouse_action`, `keyboard_action`, `clipboard_write`, and `connect_device`, informs the AI agent that the local human operator took over, and immediately sends `release` (`ReleaseAll`) to the remote host so no key or mouse button stays stuck.
  - **Resume Agent (`POST /api/resume`)**: Hands control back to the AI agent.
  - **Emergency Disconnect (`POST /api/disconnect`)**: Immediately releases remote inputs, tears down the WebRTC session, notifies `/disconnect`, and leaves the agent paused.
