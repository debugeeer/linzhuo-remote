# Linzhuo (邻桌)

**English** | [简体中文](README_ZH.md) · [Privacy Policy / 隐私说明](PRIVACY.md) · [MCP Guide](docs/mcp.md)

**Linzhuo** is an open-source ([MIT](LICENSE)), cross-platform peer-to-peer LAN & private-mesh remote workspace (Tailscale, ZeroTier, EasyTier, WireGuard, VPN). It requires **no user account**, uses **no cloud relay servers**, and imposes **no session time limits**—combining low-latency remote desktop with a **DeskHub multi-device live wall**, **Smart H.265 / 120 FPS / 4:4:4 sharp text mode**, **Borderless KVM roaming**, **Zero-SSH remote terminal & encrypted TCP port forwarding**, a **headless dual-pane file manager**, **zero-install LAN browser wireless extended display**, and a **native single-binary Go MCP AI Hub** across **Windows (10/11 & Win7 SP1 preview)**, **macOS (Apple Silicon & Intel Universal)**, **Linux (5 CPU architectures including Ubuntu, Debian, Kylin & UOS)**, **Android**, **iOS / iPadOS (preview)**, and **HarmonyOS (invite test)**.

- **Official Website**: https://manibookmark.github.io/linzhuo-remote/ ([简体中文官网](https://manibookmark.github.io/linzhuo-remote/zh/))
- **90s Product Walkthrough**: [Watch on Official Site](https://manibookmark.github.io/linzhuo-remote/#showcase) · [Download MP4 (1080p60)](https://github.com/manibookmark/linzhuo-remote/releases/download/media-v2.0/linzhuo-promo-en-1080p60.mp4)
- **Fast Download Mirror (China) & Checksums**: https://yl.zj-ai.cn/linzhuo/
- **Offline Complete Installers**: https://manibookmark.github.io/linzhuo-remote/offline/
- **GitHub Releases**: https://github.com/manibookmark/linzhuo-remote/releases

[![Watch the 90-second Linzhuo 2.0 Walkthrough](website/assets/promo-poster-en.jpg)](https://manibookmark.github.io/linzhuo-remote/#showcase)

---

## Platform Support Matrix

| Platform | Published Release | Controller (Viewer) | Controlled Host | Audio, Files & Extended Tools |
| --- | --- | --- | --- | --- |
| **Windows 10 / 11 (x64 / x86)** | `v2.0.0` | Native desktop app: DeskHub Wall, 4K60 / 120 FPS, 4:4:4, Borderless KVM, Zero-SSH terminal, headless file manager, AI Hub | DXGI zero-copy, H.265 / 4:4:4 hardware encode, unattended `LinzhuoService`, Parsec VDD (64-bit) | Two-way audio & host speaker auto-mute, wireless extended display, unlimited file/folder transfer, LAN network exit |
| **Windows 7 SP1 (x64 / x86)** | `2026.12.10` preview | Standalone desktop client | Active desktop sharing | Auto / idle update checks |
| **macOS 12.0+** | `v2.0.0` | Native Universal app (Apple Silicon & Intel), separate native & borderless fullscreen, DeskHub Wall & pro tools | ScreenCaptureKit + VideoToolbox zero-copy, driverless `CGVirtualDisplay` (HiDPI / Retina) | System audio (macOS 13+), BlackHole 2ch mic, wireless extended display, Borderless KVM roaming, unlimited file/folder transfer |
| **Linux (5 architectures)** | `v2.0.0` | Local browser viewer (WebRTC H.264) | X11 & Wayland portal (`Allow & Remember` + HiDPI scaling) | Two-way plain-text clipboard, optional system audio, signed APT auto-updates |
| **Android 10+** | `v0.4.0` | Control another Android phone or desktop; direct touch & virtual touchpad, pinch-zoom, quick-keys bar, Picture-in-Picture (PiP) | View-only by default; owner can grant accessibility touch control | Text input & desktop audio; phone sharing streams video |
| **iOS / iPadOS 15+** | `v0.1.1` preview | Native Swift client (TrollStore / Sideload IPA), direct touch & trackpad, Tailscale / MagicDNS | Not supported (controller only); also supports zero-install Safari wireless display / web remote | Desktop audio (bypasses mute switch), text input & copy clipboard |
| **HarmonyOS (API 26+)** | Phone `v0.1.1` invite test | AppGallery invite test; LAN & Tailscale / EasyTier / IPv6 pairing | Owner-approved view-only phone screen sharing | Phone sharing streams video; tablet & 2in1 PC pending device verification |

> **Linzhuo 2.0 (`v2.0.0`)** is now live on [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases/tag/v2.0.0), bringing DeskHub Wall, Borderless KVM, Zero-Install Wireless Display, Zero-SSH Terminal & TCP Tunnels, Headless File Manager, Native Go MCP AI Hub, Smart H.265 / 120 FPS / 4:4:4, and full English/Chinese UI to all desktop platforms.

---

## Core Capabilities

### 1. DeskHub Multi-Device Live Wall & Direct Card File Drop
- **Live Multi-Machine Grid**: Monitor multiple connected LAN desktops side by side in one window with adaptive card density (`Large / Medium / Compact`) and a managed thumbnail bandwidth budget.
- **Off-Screen Lazy Pause**: Cards scrolled outside the viewport automatically pause thumbnail streaming to save GPU, CPU, and LAN bandwidth, resuming instantly when scrolled back into view. Click any card to jump into full-screen control.
- **Direct Card & Batch Drag-and-Drop**: Drop files or nested folders directly onto a single device card, or check multiple online machines to batch-dispatch files in parallel with per-device progress tracking.

### 2. Smart H.265, 120 FPS High-Refresh & 4:4:4 Sharp Text Mode
- **Zero-Copy Hardware Pipelines**: Windows uses DXGI `ddagrab` + `NVENC` / `Quick Sync` / `AMF` with local hardware cursor sync (falling back to `libx264` when needed); macOS 12.3+ uses native `ScreenCaptureKit` + `VideoToolbox` (12.0–12.2 falls back to `avfoundation`).
- **Smart H.265 with Fallback Circuit Breaker**: Opt-in hardware HEVC negotiation improves sharpness per megabit; if the viewer detects first-frame timeout, decode errors, or sustained stalls, the circuit breaker falls back to H.264 automatically.
- **120 FPS Wired-LAN & 4:4:4 Sharp Text**: Select the `1080p · 120fps · 20 Mbps` preset for smooth wired-LAN responsiveness, or opt into **4:4:4 full-chroma sharp text mode** for crisp colored syntax in code editors and design tools (with a live HUD codec/chroma badge and automatic 2-second fallback to 4:2:0 if hardware support is unavailable).
- **Host Speaker Auto-Mute**: Optionally mute the controlled computer's local speakers during active remote sessions and restore audio automatically on disconnect.

### 3. Borderless KVM Roaming (Zero-Video Edge Crossing)
- **Zero-Video Cross-Screen Control**: Share one mouse, keyboard, and plain-text clipboard across paired Windows and macOS computers on your LAN without opening a video stream. Bind peers to the top, left, right, or bottom edge of your screen over encrypted TLS 1.3 (zero global input hooks installed when disabled).
- **4-Layer Anti-Mis-Trigger Protection & Text/Image Clipboard Sync**: Syncs both plain text and PNG screenshots asynchronously across Windows and macOS borders (up to 16 MiB with SHA-256 deduplication and zero pointer-crossing stall), paired with 4 protection layers:
  1. Configurable **edge dwell delay** (default `120 ms`);
  2. **10% corner dead-zones** along every border to protect the Start menu, tray, and window close buttons;
  3. **Drag / selection guard** blocking edge crossing while any mouse button is held down;
  4. Optional **`Ctrl` / `Alt` modifier gate** for setups with docked sidebars.
- **Instant Pause & Emergency Return**: Pause or resume anytime with `Ctrl+Alt+P`, return locally immediately with `Ctrl+Alt+Home`, triple-tap `Esc`, or `Pause`, with automatic key release on disconnect or a 1.5s heartbeat timeout.

### 4. Zero-SSH Remote Terminal & Encrypted TCP Port Forwarding
- **Zero-SSH Interactive Terminal**: Open a full interactive VT100/TUI PTY shell (supporting `vim`, `htop`, `tmux`, PowerShell, and Bash) with multi-tab tabs directly over Linzhuo's paired TLS 1.3 channel. Disabled by default on hosts and enabled explicitly only on trusted personal machines.
- **Encrypted Local TCP Port Forwarding**: Map remote `127.0.0.1` services (with one-click presets for ComfyUI `8188`, Ollama `11434`, Web Dev `3000`, and Jupyter `8888`) to local `127.0.0.1` ports over TLS 1.3—no SSH daemon, no firewall edits, sensitive port blocks built in, and zero lateral pivoting.

### 5. Headless Dual-Pane File Manager
- **Zero-Video Direct Transfers**: Browse local and remote directories side by side, filter files, create folders, rename items, and delete with 2-step confirmation over paired TLS 1.3—without starting video capture or loading the GPU.
- **Drag-Drop Upload & Inline Preview**: Drag and drop files or folders across panes with no total size cap (checking free disk space before writing), and preview remote images, plain text, and log files directly inside the manager.

### 6. Zero-Install LAN Browser Direct & Wireless Extended Display
- **Scan QR or Enter 6-Digit PIN**: Connect from Safari, Chrome, or Edge on any iPhone, iPad, Android tablet, or laptop on the same LAN with zero app installation—end-to-end encrypted via WebRTC DTLS-SRTP and automatically revoked when stopped.
- **Wireless Extended Display or Mirror Mode**: Turn a tablet or second laptop into an independent wireless extended monitor on Windows (Parsec VDD) or macOS (`CGVirtualDisplay`) with automatic layout restoration on disconnect, or switch to mirror/display-only mode.
- **Mobile Browser Ergonomics**: Includes virtual touchpad and direct-touch modes, two-finger pinch-zoom & pan, quick-key bar (Right-Click / `Esc` / Backspace / Enter / `Tab` / `Win/Cmd`), on-screen keyboard input, and immersive landscape view.

### 7. AI Hub & Native Single-Binary Go MCP Server
- **Zero-Dependency Native Go MCP**: Linzhuo embeds a native Go Model Context Protocol server (`Linzhuo.exe mcp` stdio & local Streamable HTTP bridge) with zero Node.js runtime and zero plaintext secrets in prompts or configs—ready for **Antigravity**, **Codex CLI**, and **Claude Code** (see [docs/mcp.md](docs/mcp.md)).
- **Cross-Device AI Delegation & Group Actions**: Exposes 18 tools including `list_devices`, `connect_device`, `capture_screen`, `wait_for_change`, `mouse_action`, `keyboard_action`, `clipboard_read/write`, `send_file`, `fetch_file`, `list_files`, `list_displays`, `switch_display`, `list_windows`, `focus_window`, and `group_action` for multi-host inspection and file round-trips.
- **Human Supervision & Safety Guardrails**: Overlays a live blue AI cursor, smooth glide trail, and click ripples on the controller screen; click, type, or double-tap `Esc` for instant human takeover. Includes a default-on **sensitive-app auto-pause guard** (password managers, chat/banking apps, UAC), strict `--read-only` mode, redacted audit logs, and trusted-circle direct LAN fallback.

### 8. Remote HUD Scaling, Telemetry Sparklines, Power, Screenshot, Recording & Annotations
- **Edge-Revealed HUD & Display Scaling**: Left-edge auto-hiding frosted rail avoids macOS menu bars, tabs, and scrollbars; supports multi-display hot-switching, pop-out windows, `Fit / 1:1 Native Pixels (edge pan) / Fill` scaling modes, opt-in auto-match host resolution on connect (auto-restores on disconnect), and local View-Only lock.
- **Pro Real-Time Performance Telemetry Overlay**: Click the HUD stats pill for live mini Canvas sparklines (FPS, RTT ms, Bitrate Mbps, Packet Loss %), hardware codec/transport pipeline badges, and one-click secret-free diagnostic summary copy.
- **Plain-Language Cross-OS System & Power Actions**: Lock screen (Windows / macOS / Linux), Restart (with automatic reconnect once back online), Shut Down (2-step inline confirmation), and Windows `Ctrl+Alt+Del` SAS unlock.
- **Screenshot, Recording & Temporary Draw Overlay**: Capture one-click HD PNG screenshots (clipboard or download), record local videos with remote audio, and draw ephemeral on-screen annotations for live walkthroughs and troubleshooting.

### 9. Virtual Display, Security & Trust Overview, Audio Selection & Config Migration
- **macOS `CGVirtualDisplay` & Windows Unattended Service**: macOS 12+ creates driverless HiDPI/Retina virtual displays natively via `CGVirtualDisplay`; Windows provides `LinzhuoService` for lock-screen login, UAC, post-RDP console sessions, Screen Curtain (preview), Lock on Disconnect, WHQL-signed Parsec VDD, and Wake-on-LAN.
- **Security & Trust Overview + Emergency Lockdown**: Inspect active inbound sessions (screen, terminal, tunnels, wireless display, KVM, AI Hub), revoke individual trusted devices, review redacted security audit entries, and trigger a 2-step **Disconnect All & Lock Screen** emergency lockdown from Settings → Host.
- **Audio Device Picker & Zero-Secret Config Migration**: Defaults to system audio while letting you optionally pick a specific microphone input or speaker output; export and import aliases, groups, shortcuts, terminal snippets, and UI preferences as a strictly secret-free JSON backup.
- **Mobile Touch Ergonomics & Zero-Account LAN/Mesh Core**: Android, iOS, and HarmonyOS support virtual touchpad & direct touch, pinch-zoom, quick-keys, Android PiP, and two-way phone control; dual-stack IPv4/IPv6 with TLS 1.3 SHA-256 certificate pinning, LAN Network Exit ([docs/network-relay.md](docs/network-relay.md)), unlimited streaming file/folder clipboard, and Ed25519-signed LAN sync updates.

---

## Architecture & Security Summary

| Layer | Mechanism | Details |
| --- | --- | --- |
| **Discovery** | LAN & private-mesh UDP `48732` | Automatic nearby discovery; fallback to `lanremote://` pairing links across subnets or restricted Wi-Fi |
| **Control & Pro Tools** | TLS 1.3 + SHA-256 certificate pinning (default port `48731`) | Secures signaling, Borderless KVM, Zero-SSH terminal, TCP port forwarding, headless file manager, and AI Hub trust sync |
| **Media & Input** | WebRTC P2P (DTLS-SRTP) | Zero-buffer `playout-delay`, RTX retransmission, adaptive bitrate/FPS; never traverses third-party relays |
| **LAN Browser Share** | Opt-in ephemeral listener (default port `48736`) + WebRTC | Strictly LAN-scoped with QR / 6-digit PIN auth; revokes link and virtual extended display on stop |
| **Updates & Policy** | Ed25519 signature + SHA-256 verification | Remote terminal off by default, port forwarding restricted to `127.0.0.1`, AI Hub read-only & sensitive-app guardrails |

---

## Quality Presets & Default Shortcuts

### Quality Presets (Switch Live Without Reconnecting)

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

### Default Shortcuts (All 6 Customizable in Settings → Input & Shortcuts)

| Action | Windows | macOS | Linux |
| --- | --- | --- | --- |
| Toggle borderless fullscreen (`Esc` stays remote) | `F11` | `Ctrl+Cmd+F` | `F11` / `Ctrl+Alt+F` |
| Release keyboard & mouse focus | `F8` | `Ctrl+Cmd+Esc` | `F8` / `Ctrl+Alt+G` |
| Toggle remote microphone | `Ctrl+Alt+M` | `Ctrl+Option+M` | `Ctrl+Alt+M` |
| Send `Ctrl+Alt+Del` (Windows unattended) | `Ctrl+Alt+End` | `Ctrl+Option+Delete` | `Ctrl+Alt+End` |
| Switch to previous connected host | `Ctrl+Alt+←` | `Ctrl+Cmd+←` | `Ctrl+Alt+[` |
| Switch to next connected host | `Ctrl+Alt+→` | `Ctrl+Cmd+→` | `Ctrl+Alt+]` |

> Borderless KVM roaming adds `Ctrl+Alt+P` to pause/resume and `Ctrl+Alt+Home` or triple-tap `Esc` for emergency return to the local desktop.

---

## Quick Start

### Windows (10 / 11 x64 & x86, plus Win7 SP1 Preview)
1. Download and run the [Windows Online Installer](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-online-setup.exe) (auto-detects OS & architecture), or choose the portable [x64](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x64.exe) / [x86](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x86.exe) binary or [offline bundle](https://manibookmark.github.io/linzhuo-remote/offline/).
2. On first launch (Win10/11), if FFmpeg is missing, Linzhuo downloads and SHA-256 verifies a lightweight (~39 MB) FFmpeg runtime; afterwards it works completely offline on LAN.
3. Click **Start Sharing** on the host, then pick it from **Nearby Devices** on the controller.

### macOS (12.0+, Apple Silicon & Intel Universal)
1. Download [Linzhuo-2.0.0-macos-universal.dmg](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-macos-universal.dmg) and drag `Linzhuo.app` to Applications.
2. On first launch, if macOS blocks the unnotarized bundle, click **Open Anyway** in **System Settings → Privacy & Security**, or run:
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. Allow Local Network access. Controller-only usage requires no Screen Recording or Accessibility permissions; host sharing guides you through both permissions with one-click prompts.

### Linux (Ubuntu / Debian / Fedora / Kylin / UOS & 5 Architectures)
- **Ubuntu 24.04 / 26.04 & Debian 13 (amd64 / arm64)**: Download [linzhuo-linux-install.sh](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) and run `sudo bash ./linzhuo-linux-install.sh` to install and subscribe to signed APT updates.
- **Other distributions & architectures** (`amd64`, `arm64`, `loong64`, `mips64le`, `riscv64`): Install the matching `.deb`, `.rpm`, or portable `.tar.gz` from the [download mirror](https://yl.zj-ai.cn/linzhuo/).

### Mobile (Android / iOS / HarmonyOS) & Zero-Install LAN Browser
- **Android 10+**: Install the universal [APK v0.4.0](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) ([SHA-256](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk.sha256)) for phone-to-PC and phone-to-phone control with direct touch & touchpad, pinch-zoom, extended quick-keys, and Picture-in-Picture (PiP).
- **iOS / iPadOS 15+**: Download the preview `.ipa` artifacts (TrollStore or Sideloadly/AltStore) from [Build iOS IPA](https://github.com/manibookmark/linzhuo-remote/actions/workflows/build-ios.yml).
- **HarmonyOS (API 26+)**: Join the AppGallery invite test from the [website HarmonyOS section](https://manibookmark.github.io/linzhuo-remote/#harmony).
- **Zero-Install LAN Browser / Wireless Display**: Scan the host QR code or enter the 6-digit PIN in any LAN mobile or laptop browser to mirror or extend a wireless virtual display with zero client install.

---

## CLI Mode, Native MCP & Building from Source

Requires **Go 1.25+**.

```bash
go test ./...
go build ./cmd/lanremote

# Headless CLI host (prints ephemeral lanremote:// pairing link)
lanremote host

# Headless CLI viewer (opens local 127.0.0.1 web UI)
lanremote view

# Built-in native Go MCP server over stdio (auto-discovers authorized AI Hub credentials; see docs/mcp.md)
Linzhuo.exe mcp --hub auto
lanremote mcp --hub auto --read-only
```

- **Windows build & installer** (PowerShell + [Inno Setup 6.7.4](https://jrsoftware.org/inno-setup/downloads)):
  ```powershell
  .\scripts\build-windows.ps1 -Version 2.0.0 -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version 2.0.0 -PackageDir dist -OutputDirectory dist
  ```
- **macOS universal build**: `MACOS_ADHOC_BUILD=1 bash scripts/build-macos.sh` (local dev) or pass `MACOS_TEAM_ID` / `MACOS_PROJECT_CERT_SHA1` for signed releases.
- **Linux packages**: `bash scripts/build-linux.sh --native` (with `nFPM` installed for `.deb` & `.rpm`).
- **Static website**: `.\website\build.ps1` (requires Python `fonttools`, `brotli`, `Pillow`).

---

## License, Privacy & Third-Party Notices

- Source code is licensed under the **[MIT License](LICENSE)** (SPDX: `MIT`).
- Privacy and network behavior details are documented in **[PRIVACY.md](PRIVACY.md)**.
- Embedded brand typeface **[Yongle SC Common](https://yl.zj-ai.cn/)** is licensed under **[SIL OFL 1.1](assets/brand/OFL-Yongle.txt)**.
- Third-party dependency notices are listed in **[THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt)**.

### Code Signing Policy

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org) (for official Windows releases built deterministically from this repository via GitHub Actions).

- **Committers and reviewers:** [manibookmark](https://github.com/manibookmark)
- **Approvers:** [manibookmark](https://github.com/manibookmark)
- **Privacy policy:** [PRIVACY.md](PRIVACY.md) — This program will not transfer any information to other networked systems unless specifically requested by the user or the person installing or operating it.
