# Linzhuo Native MCP Server (`lanremote mcp`) / 邻桌原生 Go MCP 服务器

`lanremote mcp` embeds a **zero-Node.js, zero-extra-dependency native Go Model Context Protocol (MCP) server** over stdio (`JSON-RPC 2.0`), allowing AI coding and desktop agents (**Codex CLI**, **Claude Code**, **Antigravity**, etc.) to inspect and control authorized LAN Linzhuo hosts under **live human supervision and instant takeover** — either **directly over LAN WebRTC** or **delegated through a Host Hub (`--hub`)**.

`lanremote mcp` 在单二进制中内置了**零 Node.js、零额外第三方依赖的原生 Go MCP 服务器**（基于 stdio JSON-RPC 2.0），让 **Codex CLI**、**Claude Code**、**Antigravity** 等 AI Agent 能够在**人工实时监督与一键接管**的保护下，安全地查看并操作局域网内已授权的邻桌设备——既支持**直连局域网 WebRTC**，也支持通过**主控端 Hub 协同委派模式（`--hub`）**实现多机“大脑与显示分离”。

---

## Quick Start / 快速开始

### Mode A: Host Hub Delegation Mode (`--hub`, Recommended for Multi-Device Supervision) / 模式 A：主控端 Hub 委派模式（推荐）

Ideal when your AI agent runs on one machine (e.g. a dev workstation or headless Linux/macOS box) while you watch and supervise the live remote screen inside **Linzhuo Desktop on your main desk PC (`Host`)**, with zero WebRTC session conflicts and automatic pause whenever you touch the mouse/keyboard on `Host`.

适用于 AI Agent 运行在另一台设备（如开发机 / Mac / Linux 服务器），而你在主力桌面端（`Host`）的邻桌窗口里实时旁观并随时接管的场景：复用主控端唯一 WebRTC 连接不抢占会话，并在主控端横幅展示 `AI（来自 <caller>）正在操控 <device>`，随时可一键暂停、接管或终止。

1. Enable **MCP Hub** in Linzhuo Desktop on your Host machine and copy its pairing URI (`linzhuo-hub://<host>:<port>/<64-hex-fp>#<64-hex-token>`).
   在主控电脑（`Host`）的邻桌桌面端开启 **MCP Hub** 并复制 Hub 配对链接。
2. Save the Hub credentials **once** on the AI machine (stored locally at `<UserConfigDir>/Linzhuo/mcp-hub.json` with mode `0600`; **never** put raw tokens in `mcp_config.json`):
   在运行 AI Agent 的电脑上执行一次保存命令（以 `0600` 权限写入本机 `mcp-hub.json`，**不要**把明文 Token 写进 `mcp_config.json`）：

   ```bash
   lanremote mcp --save-hub "linzhuo-hub://192.168.1.5:48739/<64-hex-sha256-fp>#<64-hex-token>"
   # Output (stderr, never echoes token):
   # Saved Linzhuo Hub config for 192.168.1.5:48739 (id=<fp[:12]>) to <path>
   ```

3. Point your MCP client to `lanremote mcp --hub auto` (optionally adding `--caller <name>`, `--allow-device <list>`, or `--read-only`):
   在 MCP 客户端配置中启用 `--hub auto` 即可（可按需搭配 `--caller`、`--allow-device` 或 `--read-only`）：

   ```json
   {
     "mcpServers": {
       "linzhuo-hub": {
         "command": "lanremote",
         "args": ["mcp", "--hub", "auto", "--caller", "eagle", "--allow-device", "pc2"]
       }
     }
   }
   ```

   > Tip: If the Host's LAN IP changes, override only the address while reusing the pinned fingerprint and Bearer token via `--hub 192.168.1.8:48739`, or pass a specific config file via `--hub /path/to/mcp-hub.json`.
   > 提示：如果主控端局域网 IP 变化，可用 `--hub 192.168.1.8:48739` 仅覆盖地址并复用已保存的指纹与 Token，或通过 `--hub /path/to/mcp-hub.json` 指定配置文件路径。

### Mode B: Direct LAN P2P Mode / 模式 B：本机直连局域网模式

1. Pair target LAN devices once in Linzhuo desktop (so they are saved in local `owner-invites.json`, or running via local `LinzhuoService`).
   先在邻桌桌面端完成一次设备配对（将机主配对凭证保存在本机 `owner-invites.json`，或连接本机 `LinzhuoService`）。
2. Make sure `ffmpeg` is in `PATH`, cached by Linzhuo desktop, or passed via `--ffmpeg`.
   确保系统 `PATH` 或邻桌缓存目录中可用 `ffmpeg`（或通过 `--ffmpeg` 指定路径），用于实时解码 H.264 画面帧。
3. Configure your MCP client using one of the snippets below. When started, `lanremote mcp` prints the **loopback-only local human supervision URL** (e.g. `http://127.0.0.1:54321`) to `stderr` — never polluting MCP `stdout`.
   按下文配置你的 MCP 客户端。启动后，`lanremote mcp` 仅向 `stderr` 打印本机回环监督控制台地址（如 `http://127.0.0.1:54321`），绝不污染 `stdout` 协议流。

---

### CLI Flags / 命令行参数

| Flag | Default | Description / 说明 |
| --- | --- | --- |
| `--save-hub` | *(empty)* | Parse a `linzhuo-hub://` pairing URI, save it securely to `<UserConfigDir>/Linzhuo/mcp-hub.json` (`0600`), print a safe confirmation to `stderr` (never echoing the token), and exit `0`. / 解析并安全保存 Hub 配对链接至本地 `mcp-hub.json`（权限 `0600`），仅输出脱敏确认后退出。 |
| `--hub` | *(empty)* | Enable Host Hub delegation mode (`auto`/`default` loads `mcp-hub.json`; `<host:port>` overrides Hub address while reusing saved fingerprint + token; `<path.json>` loads a custom JSON file). / 启用主控端 Hub 委派模式（支持 `auto`/`default`、`<host:port>` 地址覆盖或指定 `.json` 文件路径）。 |
| `--caller` | *(hostname)* | Caller display name shown on the Host Hub supervision banner (e.g. `eagle` -> `AI（来自 eagle）正在操控 pc2`). / 显示在主控端监督横幅中的调用方名称（默认取本机主机名）。 |
| `--monitor-addr` | `127.0.0.1:0` | Loopback-only HTTP bind address for the local human takeover dashboard (`127.0.0.1` or `::1` only). / 本机人工监督与接管控制台地址（强制仅绑定回环网卡）。 |
| `--allow-device` | *(empty)* | Comma-separated allowlist of device names, 12-char IDs, or LAN addresses. Works in both direct and `--hub` modes: disallowed devices are hidden from `list_devices` and blocked on `connect_device`. / 逗号分隔的设备白名单（设备名、12 位 ID 或局域网地址）；直连与 Hub 模式均生效，未在白名单中的设备不会暴露且禁止连接。 |
| `--start-paused` | `false` | Start in paused/human-takeover state until the operator clicks **Resume Agent** in the local monitor. / 启动即暂停 AI 控制，需人工在本地控制台点击「Resume Agent」后才放行操作。 |
| `--read-only` | `false` | Strictly allow only `list_devices`, `connect_device`, `disconnect_device`, `agent_status`, `capture_screen`, and `clipboard_read` — zero mouse, keyboard, or clipboard-write injection. In `--hub` mode, also sends `readOnly: true` to the Hub. / 只读模式：允许连接/断开设备、查看状态、截屏与读剪贴板，严格硬禁用键鼠操作与剪贴板写入（Hub 模式下同步向主控端声明 `readOnly: true`）。 |
| `--ffmpeg` | *(auto)* | Optional path to `ffmpeg` executable for H.264 frame decoding (direct mode). / 可选的 `ffmpeg` 可执行文件路径（直连模式使用）。 |

---

## Client Configuration / 客户端配置示例

### 1. Codex CLI (`~/.codex/config.toml` or JSON MCP config)

TOML (`~/.codex/config.toml`) — Host Hub mode:

```toml
[mcp_servers.linzhuo]
command = "lanremote"
args = ["mcp", "--hub", "auto", "--caller", "codex", "--allow-device", "pc2"]
```

Direct P2P JSON equivalent:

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
      "args": ["mcp", "--hub", "auto", "--allow-device", "Lab-PC,Mac-Mini"]
    }
  }
}
```

Or read-only inspection mode (connect + capture screen + read clipboard, zero input injection) / 只读观察模式（允许连接并截屏/读剪贴板，零键鼠注入）：

```json
{
  "mcpServers": {
    "linzhuo-ro": {
      "type": "stdio",
      "command": "/absolute/path/to/lanremote",
      "args": ["mcp", "--hub", "auto", "--read-only", "--allow-device", "Lab-PC"]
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
      "args": ["mcp", "--hub", "auto", "--monitor-addr", "127.0.0.1:48739", "--allow-device", "Office-PC"]
    }
  }
}
```

---

## Exposed MCP Tools / 提供的 MCP 工具

1. `list_devices` — Lists safe device descriptors (`id`, `name`, `os`, `address`, `paired`, `state`, plus Hub status fields in `--hub` mode); supports optional `scan: true` in direct mode.
2. `connect_device` — Connects directly over TLS 1.3 (SHA-256 certificate pinned) + WebRTC, or delegates connection through the Host Hub (`POST /hub/v1/connect`), strictly by safe `id` or `name`.
3. `disconnect_device` — Releases all remote keys/buttons and disconnects the active direct or Hub-delegated session.
4. `agent_status` — Reports supervision state (`paused`, `read_only`, `connected`, active device, frame dimensions, local monitor URL, and live Hub status when in `--hub` mode).
5. `capture_screen` — Captures the latest remote desktop frame scaled to `max_width` (default `1280`, JPEG or PNG) and returns both an MCP `image` block and exact pixel dimensions.
6. `mouse_action` — `move`, `click`, `double_click`, `right_click`, `drag`, `scroll` using normalized `[0..1]` or pixel coordinates relative to the latest frame.
7. `keyboard_action` — `type_text` (ASCII keystrokes, with automatic clipboard-paste fallback for Unicode/CJK when supported), `press_key`, and `hotkey` (e.g. `Ctrl+C`, `Alt+Tab`).
8. `clipboard_read` — Reads bounded UTF-8 text from the remote clipboard (with automatic secret redaction).
9. `clipboard_write` — Writes bounded UTF-8 text via Linzhuo's `clipboard-paste` channel (writes to remote clipboard and triggers paste on the focused window).

---

## Security & Human Supervision Model / 安全模型与人工接管

- **Zero-Token LLM Isolation（凭证与大模型完全隔离）**:
  - Pairing links (`lanremote://...`), Hub pairing URIs (`linzhuo-hub://...`), raw Bearer tokens, TLS private keys, and the monitor CSRF token **never appear** in MCP tool responses, errors, audit logs, or `stderr`.
  - Hub credentials are saved once via `--save-hub` into `0600` `<UserConfigDir>/Linzhuo/mcp-hub.json`; passing a raw `linzhuo-hub://` URI to `--hub` or `connect_device` is explicitly rejected.
  - Every Hub API call uses **TLS 1.3 with strict SHA-256 leaf certificate fingerprint pinning** (verified before transmitting `Authorization: Bearer`) and enforces private LAN / overlay / loopback IP checks.
  - Every text response, error, clipboard read, and audit record passes through secret redaction. Typed text and clipboard write contents are never stored in the audit log (only character/byte counts).
- **Device Allowlist (`--allow-device`)**:
  - Restricts both discovery visibility (`list_devices`) and connections (`connect_device`) to explicitly listed LAN devices in both direct P2P and Host Hub modes.
- **Read-Only Mode (`--read-only`)**:
  - Permits `list_devices`, `connect_device`, `disconnect_device`, `agent_status`, `capture_screen`, and `clipboard_read` so an agent can safely connect and inspect allowed displays.
  - Hard-blocks `mouse_action`, `keyboard_action`, and `clipboard_write` locally (zero remote input injection or clipboard mutation) and passes `readOnly: true` when connecting to a Host Hub.
- **Dual-Layer Human Takeover (Host Hub + Local Loopback Monitor)**:
  - **Host Hub Supervision**: When the Host operator pauses or terminates AI delegation (or auto-pause triggers on local mouse/keyboard activity), the MCP server immediately surfaces a clear actionable status (`Paused by Host operator...` / `Terminated by Host operator...`) and cleanly detaches terminated sessions.
  - **Local Human Takeover Monitor (`127.0.0.1` only)**: Strictly bound to loopback (`--monitor-addr` rejects non-loopback IPs) and protected by `Host`/`Origin` checks plus a per-process 256-bit random CSRF token (`X-Linzhuo-CSRF`) on all `POST /api/*` routes.
    - **Pause Agent / Take Over (`POST /api/pause`)**: Immediately blocks `mouse_action`, `keyboard_action`, `clipboard_write`, and `connect_device`, informs the AI agent that the local human operator took over, and releases held inputs.
    - **Resume Agent (`POST /api/resume`)**: Hands control back to the AI agent.
    - **Emergency Disconnect (`POST /api/disconnect`)**: Immediately releases remote inputs, tears down the active direct or Hub session, and leaves the agent paused.
