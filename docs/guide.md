# Feature guide

[Back to README](../README.md) · [简体中文](guide.zh.md) · [Installation](install.md)

## Features

### Desk wall
- **Live Multi-Machine Grid**: Monitor multiple connected LAN desktops side by side in one window with adaptive card density (`Large / Medium / Compact`) and a managed thumbnail bandwidth budget.
- **Off-Screen Lazy Pause**: Cards scrolled outside the viewport automatically pause thumbnail streaming to save GPU, CPU, and LAN bandwidth, resuming instantly when scrolled back into view. Click any card to jump into full-screen control.
- **Direct Card & Batch Drag-and-Drop**: Drop files or nested folders directly onto a single device card, or check multiple online machines to batch-dispatch files in parallel with per-device progress tracking.

### Picture quality
- **Zero-Copy Hardware Pipelines**: Windows uses DXGI `ddagrab` + `NVENC` / `Quick Sync` / `AMF` with local hardware cursor sync (falling back to `libx264` when needed); macOS 12.3+ uses native `ScreenCaptureKit` + `VideoToolbox` (12.0–12.2 falls back to `avfoundation`).
- **Smart H.265 with Fallback Circuit Breaker**: Opt-in hardware HEVC negotiation improves sharpness per megabit; if the viewer detects first-frame timeout, decode errors, or sustained stalls, the circuit breaker falls back to H.264 automatically.
- **120 FPS Wired-LAN & 4:4:4 Sharp Text**: Select the `1080p · 120fps · 20 Mbps` preset for smooth wired-LAN responsiveness, or opt into **4:4:4 full-chroma sharp text mode** for crisp colored syntax in code editors and design tools (with a live HUD codec/chroma badge and automatic 2-second fallback to 4:2:0 if hardware support is unavailable).
- **Host Speaker Auto-Mute**: Optionally mute the controlled computer's local speakers during active remote sessions and restore audio automatically on disconnect.

### One mouse and keyboard for several computers
- **Zero-Video Cross-Screen Control**: Share one mouse, keyboard, and plain-text clipboard across paired Windows and macOS computers on your LAN without opening a video stream. Bind peers to the top, left, right, or bottom edge of your screen over encrypted TLS 1.3 (zero global input hooks installed when disabled).
- **4-Layer Anti-Mis-Trigger Protection & Text/Image Clipboard Sync**: Syncs both plain text and PNG screenshots asynchronously across Windows and macOS borders (up to 16 MiB with SHA-256 deduplication and zero pointer-crossing stall), paired with 4 protection layers:
  1. Configurable **edge dwell delay** (default `120 ms`);
  2. **10% corner dead-zones** along every border to protect the Start menu, tray, and window close buttons;
  3. **Drag / selection guard** blocking edge crossing while any mouse button is held down;
  4. Optional **`Ctrl` / `Alt` modifier gate** for setups with docked sidebars.
- **Instant Pause & Emergency Return**: Pause or resume anytime with `Ctrl+Alt+P`, return locally immediately with `Ctrl+Alt+Home`, triple-tap `Esc`, or `Pause`, with automatic key release on disconnect or a 1.5s heartbeat timeout.

### Remote terminal and port forwarding
- **Zero-SSH Interactive Terminal**: Open a full interactive VT100/TUI PTY shell (supporting `vim`, `htop`, `tmux`, PowerShell, and Bash) with multi-tab tabs directly over Linzhuo's paired TLS 1.3 channel. Disabled by default on hosts and enabled explicitly only on trusted personal machines.
- **Encrypted Local TCP Port Forwarding**: Map remote `127.0.0.1` services (with one-click presets for ComfyUI `8188`, Ollama `11434`, Web Dev `3000`, and Jupyter `8888`) to local `127.0.0.1` ports over TLS 1.3—no SSH daemon, no firewall edits, sensitive port blocks built in, and zero lateral pivoting.

### File manager
- **Zero-Video Direct Transfers**: Browse local and remote directories side by side, filter files, create folders, rename items, and delete with 2-step confirmation over paired TLS 1.3—without starting video capture or loading the GPU.
- **Drag-Drop Upload & Inline Preview**: Drag and drop files or folders across panes with no total size cap (checking free disk space before writing), and preview remote images, plain text, and log files directly inside the manager.

### Browser access and wireless display
- **Scan QR or Enter 6-Digit PIN**: Connect from Safari, Chrome, or Edge on any iPhone, iPad, Android tablet, or laptop on the same LAN with zero app installation—end-to-end encrypted via WebRTC DTLS-SRTP and automatically revoked when stopped.
- **Wireless Extended Display or Mirror Mode**: Turn a tablet or second laptop into an independent wireless extended monitor on Windows (Parsec VDD) or macOS (`CGVirtualDisplay`) with automatic layout restoration on disconnect, or switch to mirror/display-only mode.
- **Mobile Browser Ergonomics**: Includes virtual touchpad and direct-touch modes, two-finger pinch-zoom & pan, quick-key bar (Right-Click / `Esc` / Backspace / Enter / `Tab` / `Win/Cmd`), on-screen keyboard input, and immersive landscape view.

### AI Hub and MCP
- **Zero-Dependency Native Go MCP**: Linzhuo embeds a native Go Model Context Protocol server (`Linzhuo.exe mcp` stdio & local Streamable HTTP bridge) with zero Node.js runtime and zero plaintext secrets in prompts or configs—ready for **Antigravity**, **Codex CLI**, and **Claude Code** (see [docs/mcp.md](mcp.md)).
- **Cross-Device AI Delegation & Group Actions**: Exposes 18 tools including `list_devices`, `connect_device`, `capture_screen`, `wait_for_change`, `mouse_action`, `keyboard_action`, `clipboard_read/write`, `send_file`, `fetch_file`, `list_files`, `list_displays`, `switch_display`, `list_windows`, `focus_window`, and `group_action` for multi-host inspection and file round-trips.
- **Human Supervision & Safety Guardrails**: Overlays a live blue AI cursor, smooth glide trail, and click ripples on the controller screen; click, type, or double-tap `Esc` for instant human takeover. Includes a default-on **sensitive-app auto-pause guard** (password managers, chat/banking apps, UAC), strict `--read-only` mode, redacted audit logs, and trusted-circle direct LAN fallback.

### Session toolbar
- **Edge-Revealed HUD & Display Scaling**: Left-edge auto-hiding frosted rail avoids macOS menu bars, tabs, and scrollbars; supports multi-display hot-switching, pop-out windows, `Fit / 1:1 Native Pixels (edge pan) / Fill` scaling modes, opt-in auto-match host resolution on connect (auto-restores on disconnect), and local View-Only lock.
- **Pro Real-Time Performance Telemetry Overlay**: Click the HUD stats pill for live mini Canvas sparklines (FPS, RTT ms, Bitrate Mbps, Packet Loss %), hardware codec/transport pipeline badges, and one-click secret-free diagnostic summary copy.
- **Plain-Language Cross-OS System & Power Actions**: Lock screen (Windows / macOS / Linux), Restart (with automatic reconnect once back online), Shut Down (2-step inline confirmation), and Windows `Ctrl+Alt+Del` SAS unlock.
- **Screenshot, Recording & Temporary Draw Overlay**: Capture one-click HD PNG screenshots (clipboard or download), record local videos with remote audio, and draw ephemeral on-screen annotations for live walkthroughs and troubleshooting.

### Virtual displays, permissions and backup
- **macOS `CGVirtualDisplay` & Windows Unattended Service**: macOS 12+ creates driverless HiDPI/Retina virtual displays natively via `CGVirtualDisplay`; Windows provides `LinzhuoService` for lock-screen login, UAC, post-RDP console sessions, Screen Curtain (preview), Lock on Disconnect, WHQL-signed Parsec VDD, and Wake-on-LAN.
- **Security & Trust Overview + Emergency Lockdown**: Inspect active inbound sessions (screen, terminal, tunnels, wireless display, KVM, AI Hub), revoke individual trusted devices, review redacted security audit entries, and trigger a 2-step **Disconnect All & Lock Screen** emergency lockdown from Settings → Host.
- **Audio Device Picker & Zero-Secret Config Migration**: Defaults to system audio while letting you optionally pick a specific microphone input or speaker output; export and import aliases, groups, shortcuts, terminal snippets, and UI preferences as a strictly secret-free JSON backup.
- **Mobile Touch Ergonomics & Zero-Account LAN/Mesh Core**: Android, iOS, and HarmonyOS support virtual touchpad & direct touch, pinch-zoom, quick-keys, Android PiP, and two-way phone control; dual-stack IPv4/IPv6 with TLS 1.3 SHA-256 certificate pinning, LAN Network Exit ([docs/network-relay.md](network-relay.md)), unlimited streaming file/folder clipboard, and Ed25519-signed LAN sync updates.

## Quality and shortcuts

### Quality presets

| Preset | Best For | Max Resolution | Max FPS | Max Bitrate |
| --- | --- | ---: | ---: | ---: |
| Auto (Recommended) | Adaptive to screen, GPU & wired/Wi-Fi link | Adaptive | 60 fps | Adaptive |
| Original Quality | 4K displays, code & fine UI detail | 3840 × 2160 | 60 fps | 14 Mbps |
| Ultra 2.5K | Retina / 2K sharpness at 60 fps | 2560 × 1600 | 60 fps | 12 Mbps |
| HD Smooth | Everyday office & multi-host switching | 1920 × 1080 | 60 fps | 10 Mbps |
| High Refresh 120 FPS | Ultra-smooth wired-LAN control (hardware encode required) | 1920 × 1080 | 120 fps | 20 Mbps |
| Balanced | Crisp view with lower bandwidth | 1920 × 1080 | 30 fps | 5 Mbps |
| Saver | Weak Wi-Fi or older hardware | 1280 × 720 | 30 fps | 2.5 Mbps |

> Enable opt-in **Smart H.265 hardware encoding** (auto-fallback to H.264 on decode issues) and **4:4:4 sharp text chroma mode** (2-second fallback to 4:2:0 if unsupported) in Settings.

### Default shortcuts

| Action | Windows | macOS | Linux |
| --- | --- | --- | --- |
| Toggle borderless fullscreen (`Esc` stays remote) | `F11` | `Ctrl+Cmd+F` | `F11` / `Ctrl+Alt+F` |
| Release keyboard & mouse focus | `F8` | `Ctrl+Cmd+Esc` | `F8` / `Ctrl+Alt+G` |
| Toggle remote microphone | `Ctrl+Alt+M` | `Ctrl+Option+M` | `Ctrl+Alt+M` |
| Send `Ctrl+Alt+Del` (Windows unattended) | `Ctrl+Alt+End` | `Ctrl+Option+Delete` | `Ctrl+Alt+End` |
| Switch to previous connected host | `Ctrl+Alt+←` | `Ctrl+Cmd+←` | `Ctrl+Alt+[` |
| Switch to next connected host | `Ctrl+Alt+→` | `Ctrl+Cmd+→` | `Ctrl+Alt+]` |

> Borderless KVM roaming adds `Ctrl+Alt+P` to pause/resume and `Ctrl+Alt+Home` or triple-tap `Esc` for emergency return to the local desktop.

## Protocols, ports and permissions

| Layer | Mechanism | Details |
| --- | --- | --- |
| **Discovery** | LAN & private-mesh UDP `48732` | Automatic nearby discovery; fallback to `lanremote://` pairing links across subnets or restricted Wi-Fi |
| **Control & Pro Tools** | TLS 1.3 + SHA-256 certificate pinning (default port `48731`) | Secures signaling, Borderless KVM, Zero-SSH terminal, TCP port forwarding, headless file manager, and AI Hub trust sync |
| **Media & Input** | WebRTC P2P (DTLS-SRTP) | Zero-buffer `playout-delay`, RTX retransmission, adaptive bitrate/FPS; never traverses third-party relays |
| **LAN Browser Share** | Opt-in ephemeral listener (default port `48736`) + WebRTC | Strictly LAN-scoped with QR / 6-digit PIN auth; revokes link and virtual extended display on stop |
| **Updates & Policy** | Ed25519 signature + SHA-256 verification | Remote terminal off by default, port forwarding restricted to `127.0.0.1`, AI Hub read-only & sensitive-app guardrails |
