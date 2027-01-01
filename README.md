<div align="center">

<img src="assets/brand/linzhuo-app-icon.png" width="84" height="84" alt="Linzhuo icon">

# Linzhuo

**Open-source remote desktop for your own network — no account, no cloud relay, no telemetry.**

[![Release](https://img.shields.io/github/v/release/manibookmark/linzhuo-remote?label=release&color=2254d0)](https://github.com/manibookmark/linzhuo-remote/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-0b6e4f.svg)](LICENSE)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-Win%20%7C%20macOS%20%7C%20Linux%20%7C%20Android%20%7C%20iOS%20%7C%20HarmonyOS-2d3e56)](#download)

**English** · [简体中文](README_ZH.md)

[Website](https://manibookmark.github.io/linzhuo-remote/) · [Download](#download) · [90-Second Video](https://manibookmark.github.io/linzhuo-remote/#showcase) · [Feature Guide](docs/guide.md) · [MCP for AI Agents](docs/mcp.md)

<br>

[![Watch the 90-second Linzhuo 2.0 walkthrough](website/assets/promo-poster-en.jpg)](https://manibookmark.github.io/linzhuo-remote/#showcase)

<sub>Click to watch the <a href="https://manibookmark.github.io/linzhuo-remote/#showcase">90-second 1080p60 walkthrough</a> — DeskHub Wall, Borderless KVM, Remote Terminal &amp; Files, Wireless Display, AI Hub &amp; Security.</sub>

</div>

---

**Linzhuo** (邻桌, *"the next desk over"*) connects your computers, phones and tablets directly over your LAN or private mesh (Tailscale, ZeroTier, EasyTier, WireGuard). Screens, sound, files and keystrokes travel peer-to-peer between your own devices with zero cloud servers in the middle.

## What you can do

| Capability | Details |
| --- | --- |
| **4K60 / 120 FPS Remote Desktop** | Hardware-accelerated pipelines (`DXGI` + `NVENC`/`QSV`/`AMF` on Windows, `ScreenCaptureKit` + `VideoToolbox` on macOS, X11 & Wayland on Linux), Smart H.265 with H.264 circuit breaker, optional **4:4:4 sharp text**, two-way audio, host speaker auto-mute, recording & temporary annotations. |
| **DeskHub Wall** | Monitor live previews of multiple machines in one window with adaptive card density and bandwidth budgeting. Click any card to take over, or drag-and-drop files/folders onto one or several machines in parallel. |
| **Borderless KVM** | Move one mouse and keyboard across the edges of your Windows PCs and Macs with zero video stream—complete with 4-layer anti-mis-trigger protection and async text + PNG screenshot clipboard sync. |
| **Wireless Display & Browser Access** | Scan a QR code or enter a 6-digit PIN in Safari or Chrome on an iPad, Android tablet or laptop to mirror or extend a wireless second monitor (`Parsec VDD` on Windows, driverless `CGVirtualDisplay` on macOS) with nothing to install. |
| **Headless Files, Terminal & Tunnels** | Browse and stream unlimited files/folders side by side without video capture, open a multi-tab VT100 remote terminal (off by default), or forward remote `127.0.0.1` ports over TLS 1.3—no SSH daemon needed. |
| **AI Hub (Native Go MCP)** | Built-in zero-Node MCP server (`Linzhuo.exe mcp`) exposing [18 tools](docs/mcp.md) for Codex CLI, Claude Code and Antigravity, with live AI cursor overlay, sensitive-app auto-pause, `--read-only` lock and instant human takeover (`Esc` × 2). |

## Download

| Platform | Package | Controller | Host (Controlled) |
| --- | --- | :---: | --- |
| **Windows 10 / 11** | [Installer](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-online-setup.exe) · [Portable x64](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x64.exe) · [x86](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x86.exe) | Yes | Yes (lock screen, UAC & virtual display) |
| **macOS 12+** | [Universal DMG](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-macos-universal.dmg) | Yes | Yes (Apple Silicon & Intel, driverless virtual display) |
| **Linux** | [Ubuntu / Debian script](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) · [DEB / RPM / tar.gz](https://yl.zj-ai.cn/linzhuo/) | Browser | Yes (X11 & Wayland, 5 CPU architectures) |
| **Android 10+** | [Universal APK v0.4.0](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) | Yes | View-only by default (touch optional) |
| **iOS / iPadOS 15+** | [Preview IPA](https://manibookmark.github.io/linzhuo-remote/#ios) | Yes | Controller only (or zero-install Safari display) |
| **HarmonyOS** | [AppGallery Invite Test](https://manibookmark.github.io/linzhuo-remote/#harmony) | Yes | View-only screen share |

All packages and SHA-256 checksums are also published on [GitHub Releases (v2.0.0)](https://github.com/manibookmark/linzhuo-remote/releases/tag/v2.0.0). Air-gapped networks can use the [offline complete installers](https://manibookmark.github.io/linzhuo-remote/offline/), and Windows 7 SP1 has a standalone compatibility preview build.

## Quick start

1. Install Linzhuo on both devices and connect them to the same LAN or private mesh network.
2. On the computer you want to control, click **Start Sharing**.
3. On the controller, select it under **Nearby Devices** and approve the request on the host.

If broadcast discovery is blocked (such as guest Wi-Fi or across subnets), copy the host's `lanremote://` pairing link and paste it under **Tools & More → Manual Connect**.

> [!NOTE]
> **First launch:** Windows builds are currently unsigned, so SmartScreen may ask you to confirm. The macOS app is not Apple-notarized, so choose **Open Anyway** in **System Settings → Privacy & Security** (or run `xattr -cr /Applications/Linzhuo.app`). Windows may also download a SHA-256-verified 39 MB FFmpeg runtime once; afterwards Linzhuo works completely offline. See [docs/install.md](docs/install.md) for details.

## Security & architecture

- **End-to-end direct transport:** Control, KVM, files, terminal and tunnels run over **TLS 1.3 with SHA-256 certificate fingerprint pinning**; video, audio and input stream directly over **WebRTC (DTLS-SRTP)**.
- **Zero accounts, zero relay, zero telemetry:** No cloud infrastructure touches your screen or files. Every optional external request is documented in [PRIVACY.md](PRIVACY.md).
- **Least-privilege defaults:** Remote terminal is off until explicitly enabled; port forwarding is locked to `127.0.0.1`; **Settings → Host** lists active sessions with a 2-step **Disconnect All & Lock Screen** emergency switch.

| Layer | Port / Protocol | Purpose |
| --- | --- | --- |
| Discovery | UDP `48732` | Automatic LAN & private-mesh nearby device discovery |
| Control & Tools | TCP/UDP `48731` (TLS 1.3 + SHA-256 pin) | Signaling, KVM, file manager, remote terminal, TCP tunnels & AI Hub |
| Media & Input | WebRTC P2P (DTLS-SRTP) | Low-latency video, two-way audio, keyboard, mouse & clipboard |
| Browser Share | Ephemeral `48736` (opt-in) | Temporary LAN QR / 6-digit PIN browser remote & wireless display |

Please report security vulnerabilities privately via [SECURITY.md](SECURITY.md).

## Documentation

| Document | Topics |
| --- | --- |
| [Installation Guide](docs/install.md) ([中文](docs/install.zh.md)) | Per-OS setup, Linux distro/arch packages, unattended service & CLI usage |
| [Feature Guide](docs/guide.md) ([中文](docs/guide.zh.md)) | DeskHub Wall, KVM, wireless display, quality presets, shortcuts & ports |
| [AI Hub & Native MCP](docs/mcp.md) | 3-step zero-CLI desktop setup, 18 MCP tools, `--read-only` & supervision |
| [LAN Network Exit](docs/network-relay.md) | Sharing a trusted LAN proxy exit across machines (Chinese) |
| [Building from Source](docs/building.md) ([中文](docs/building.zh.md)) | Go 1.25+ builds, Windows/macOS/Linux packaging & static site build |
| [Contributing](CONTRIBUTING.md) · [Privacy](PRIVACY.md) · [Security](SECURITY.md) | PR guidelines, network transparency & private vulnerability reporting |

## License

Released under the [MIT License](LICENSE). The wordmark uses [Yongle SC Common](https://yl.zj-ai.cn/) under the [SIL OFL 1.1](assets/brand/OFL-Yongle.txt). See [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt) for bundled component licenses.
