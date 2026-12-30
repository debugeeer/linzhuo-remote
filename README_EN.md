# Linzhuo (邻桌)

**English** | [简体中文](README.md) · [Privacy Policy / 隐私说明](PRIVACY.md)

**Linzhuo** is a cross-platform peer-to-peer remote desktop application for local area networks (LAN) and private mesh networks (Tailscale, ZeroTier, EasyTier, WireGuard, VPN). It requires **no user account**, uses **no cloud relay servers**, imposes **no session time limits**, and supports **Windows (10/11 & Win7 SP1 preview)**, **macOS (Apple Silicon & Intel Universal)**, **Linux (5 CPU architectures including Ubuntu, Debian, Kylin & UOS)**, **Android (two-way phone & desktop control)**, **iOS / iPadOS (preview)**, and **HarmonyOS (invite test)**.

- **Official Website (EN)**: https://lz.zj-ai.cn/en/ (中文: https://lz.zj-ai.cn/)
- **Fast Download Mirror & Checksums**: https://yl.zj-ai.cn/linzhuo/
- **Offline Complete Installers**: https://lz.zj-ai.cn/offline/
- **GitHub Releases**: https://github.com/manibookmark/linzhuo-remote/releases

---

## Platform Support Matrix

| Platform | Current Version | Controller (Viewer) | Controlled Host | Audio, Clipboard & Files |
| --- | --- | --- | --- | --- |
| **Windows 10 / 11 (x64 / x86)** | `v1.0.79` | Native desktop app, 4K60 multi-host instant switch, hardware cursor sync | DXGI zero-copy, unattended `LinzhuoService`, Parsec VDD (64-bit) | Two-way audio, remote mic, unlimited streaming file/folder copy, LAN network exit |
| **Windows 7 SP1 (x64 / x86)** | `2026.12.10` preview | Standalone desktop client | Active desktop sharing | Auto / idle update checks |
| **macOS 12.0+** | `v1.0.79` | Native Universal app (Apple Silicon & Intel), separate native & borderless fullscreen | ScreenCaptureKit + VideoToolbox zero-copy, hardware-tiered presets | System audio (macOS 13+), BlackHole 2ch mic, unlimited streaming file/folder copy |
| **Linux (5 architectures)** | `v1.0.79` | Local browser viewer (WebRTC H.264) | X11 & Wayland portal (`Allow & Remember` + restore token) | Two-way plain-text clipboard, optional system audio |
| **Android 10+** | `v0.3.0` | Control another Android phone or any desktop; nearby discovery & pairing links | View-only by default; owner can grant accessibility touch control | Text input & desktop audio; phone sharing streams video |
| **iOS / iPadOS 15+** | `v0.1.1` preview | Native Swift client (TrollStore / Sideload IPA), direct touch & trackpad, Tailscale/MagicDNS | Not supported (controller only) | Desktop audio (bypasses mute switch), text input & copy clipboard |
| **HarmonyOS (API 26+)** | Phone `v0.1.1` invite test | AppGallery invite test; LAN & Tailscale/EasyTier/IPv6 pairing | Owner-approved view-only phone screen sharing | Phone sharing streams video; tablet & 2in1 PC pending device verification |

---

## Core Capabilities

- **Zero-Account Peer-to-Peer Direct Connections**:
  - Automatic nearby device discovery over UDP `48732` on LAN and private mesh networks (Tailscale, ZeroTier, EasyTier, VPN).
  - Cross-subnet or broadcast-restricted environments connect directly via `lanremote://` pairing links secured with **TLS 1.3 + SHA-256 certificate fingerprint pinning**.
  - Configurable host access scopes (`All private networks`, `Direct LAN only`, or custom CIDR subnets), per-session local approval, and `Allow & Remember`.
- **Up to 4K60 Zero-Copy Hardware Streaming & Local Hardware Cursor**:
  - Windows uses DXGI `ddagrab` + `NVENC` / `Quick Sync` / `AMF` zero-copy encoding (falling back to `libx264` when needed) with zero-latency local hardware cursor sync.
  - macOS 12.3+ uses native `ScreenCaptureKit` + `VideoToolbox` zero-copy H.264 RTP streaming (macOS 12.0–12.2 falls back to `avfoundation`).
  - Zero-buffer `playout-delay` RTP extension, RTX packet retransmission, 2-second GOP recovery, real-time framerate pacing, and live quality switching without disconnecting.
- **Multi-Machine Workspace & Edge-Revealed Controls**:
  - Connect to multiple desktops inside one window and switch instantaneously (`Ctrl+Alt+←/→`, all 6 shortcuts customizable). Background sessions enter a 3-minute warm standby while pausing video capture to save GPU/CPU and bandwidth.
  - Floating frosted control rail docked on the left edge (auto-reveals on hover, avoids macOS menu bar, browser tabs, and right scrollbars).
  - Persistent local device groups, favorites, pinning, aliases, and light/dark/system themes.
- **Two-Way Audio, Remote Microphone & Unlimited File/Folder Clipboard**:
  - Host system audio streams automatically; active audio persists across device switches with one-click audio handoff.
  - Forward controller microphone input to the remote host (`Ctrl+Alt+M`, with acoustic feedback guard; one-click setup for VB-Cable on Windows or BlackHole 2ch on macOS).
  - Copy & paste text (up to 4 MiB chunked), bitmap screenshots, multiple files, and nested folders directly across Windows and macOS using native copy/paste shortcuts with no total size cap—choose `Remote Priority` (pacing-aware) or `Full Speed`.
- **Windows Unattended Service, Screen Curtain & Headless Virtual Display**:
  - `LinzhuoService` enables lock-screen login, `Ctrl+Alt+Del` (SAS), UAC prompts, and console takeover after RDP disconnect.
  - Optional owner-authorized **Screen Curtain (Preview)** and **Lock on Disconnect** for privacy.
  - On headless Windows hosts (Win10 1903+ / Win11 x64), automatically attaches a WHQL-signed Parsec Virtual Display Driver (VDD) matching the viewer resolution; offline PCs support Wake-on-LAN.
- **LAN Network Exit, Signed Sync Updates & Diagnostics**:
  - Share an existing LAN machine's HTTP/mixed proxy across Windows, macOS, and supported Linux desktops without installing separate VPN clients on every machine (see [docs/network-relay.md](docs/network-relay.md)).
  - Official updates are verified with built-in **Ed25519 signatures + SHA-256 checksums** and can be pushed across nearby LAN machines in one click.

---

## Quality Presets & Default Shortcuts

### Quality Presets (Switch Live Without Reconnecting)

| Preset | Best For | Max Resolution | Max FPS | Max Bitrate |
| --- | --- | ---: | ---: | ---: |
| Auto (Recommended) | Adaptive to screen, GPU & wired/Wi-Fi link | Adaptive | 60 fps | Adaptive |
| Original Quality | 4K displays, code & fine UI detail | 3840 × 2160 | 60 fps | 14 Mbps |
| Ultra 2.5K | Retina / 2K sharpness at 60 fps | 2560 × 1600 | 60 fps | 12 Mbps |
| HD Smooth | Everyday office & multi-host switching | 1920 × 1080 | 60 fps | 10 Mbps |
| Balanced | Crisp view with lower bandwidth | 1920 × 1080 | 30 fps | 5 Mbps |
| Saver | Weak Wi-Fi or older hardware | 1280 × 720 | 30 fps | 2.5 Mbps |

### Default Shortcuts (All 6 Customizable in Settings → Input & Shortcuts)

| Action | Windows | macOS | Linux |
| --- | --- | --- | --- |
| Toggle borderless fullscreen (`Esc` stays remote) | `F11` | `Ctrl+Cmd+F` | `F11` / `Ctrl+Alt+F` |
| Release keyboard & mouse focus | `F8` | `Ctrl+Cmd+Esc` | `F8` / `Ctrl+Alt+G` |
| Toggle remote microphone | `Ctrl+Alt+M` | `Ctrl+Option+M` | `Ctrl+Alt+M` |
| Send `Ctrl+Alt+Del` (Windows unattended) | `Ctrl+Alt+End` | `Ctrl+Option+Delete` | `Ctrl+Alt+End` |
| Switch to previous connected host | `Ctrl+Alt+←` | `Ctrl+Cmd+←` | `Ctrl+Alt+[` |
| Switch to next connected host | `Ctrl+Alt+→` | `Ctrl+Cmd+→` | `Ctrl+Alt+]` |

---

## Quick Start

### Windows (10 / 11 x64 & x86, plus Win7 SP1 Preview)
1. Download and run the [Windows Online Installer](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-windows-online-setup.exe) (auto-detects OS & architecture), or choose the portable [x64](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-windows-x64.exe) / [x86](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-windows-x86.exe) binary or [offline bundle](https://lz.zj-ai.cn/offline/).
2. On first launch (Win10/11), if FFmpeg is missing, Linzhuo downloads and SHA-256 verifies a lightweight (~39 MB) FFmpeg runtime; afterwards it works completely offline on LAN.
3. Click **Start Sharing** on the host, then pick it from **Nearby Devices** on the controller.

### macOS (12.0+, Apple Silicon & Intel Universal)
1. Download [Linzhuo-1.0.79-macos-universal.dmg](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-macos-universal.dmg) and drag `Linzhuo.app` to Applications.
2. On first launch, if macOS blocks the unnotarized bundle, click **Open Anyway** in **System Settings → Privacy & Security**, or run:
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. Allow Local Network access. Controller-only usage requires no Screen Recording or Accessibility permissions; host sharing guides you through both permissions with one-click prompts.

### Linux (Ubuntu / Debian / Fedora / Kylin / UOS & 5 Architectures)
- **Ubuntu 24.04 / 26.04 & Debian 13 (amd64 / arm64)**: Download [linzhuo-linux-install.sh](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) and run `sudo bash ./linzhuo-linux-install.sh` to install and subscribe to signed APT updates.
- **Other distributions & architectures** (`amd64`, `arm64`, `loong64`, `mips64le`, `riscv64`): Install the matching `.deb`, `.rpm`, or portable `.tar.gz` from the [download mirror](https://yl.zj-ai.cn/linzhuo/).

### Mobile (Android / iOS / HarmonyOS)
- **Android 10+**: Install the universal [APK v0.3.0](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.3.0.apk?build=5525507758fd) ([SHA-256](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.3.0.apk.sha256)) for phone-to-PC and phone-to-phone control.
- **iOS / iPadOS 15+**: Download the preview `.ipa` artifacts (TrollStore or Sideloadly/AltStore) from [Build iOS IPA](https://github.com/manibookmark/linzhuo-remote/actions/workflows/build-ios.yml).
- **HarmonyOS (API 26+)**: Join the AppGallery invite test from the [website HarmonyOS section](https://lz.zj-ai.cn/en/#harmony).

---

## CLI Mode & Building from Source

Requires **Go 1.25+**.

```bash
go test ./...
go build ./cmd/lanremote

# Headless CLI host (prints ephemeral lanremote:// pairing link)
lanremote host

# Headless CLI viewer (opens local 127.0.0.1 web UI)
lanremote view
```

- **Windows build & installer** (PowerShell + [Inno Setup 6.7.4](https://jrsoftware.org/inno-setup/downloads)):
  ```powershell
  .\scripts\build-windows.ps1 -Version 1.0.79 -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version 1.0.79 -PackageDir dist -OutputDirectory dist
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
