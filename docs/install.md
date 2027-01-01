# Installation

[Back to README](../README.md) · [简体中文](install.zh.md) · [Feature guide](guide.md)

Current packages are on [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases/latest) and the [download mirror](https://yl.zj-ai.cn/linzhuo/).

## Windows
1. Download and run the [Windows Online Installer](https://yl.zj-ai.cn/linzhuo/) (auto-detects OS & architecture), or choose the portable [x64](https://yl.zj-ai.cn/linzhuo/) / [x86](https://yl.zj-ai.cn/linzhuo/) binary or [offline bundle](https://manibookmark.github.io/linzhuo-remote/offline/).
2. On first launch (Win10/11), if FFmpeg is missing, Linzhuo downloads and SHA-256 verifies a lightweight (~39 MB) FFmpeg runtime; afterwards it works completely offline on LAN.
3. Click **Start Sharing** on the host, then pick it from **Nearby Devices** on the controller.

## macOS
1. Download [Linzhuo-<version>-macos-universal.dmg](https://yl.zj-ai.cn/linzhuo/) and drag `Linzhuo.app` to Applications.
2. On first launch, if macOS blocks the unnotarized bundle, click **Open Anyway** in **System Settings → Privacy & Security**, or run:
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. Allow Local Network access. Controller-only usage requires no Screen Recording or Accessibility permissions; host sharing guides you through both permissions with one-click prompts.

## Linux
- **Ubuntu 24.04 / 26.04 & Debian 13 (amd64 / arm64)**: Download [linzhuo-linux-install.sh](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) and run `sudo bash ./linzhuo-linux-install.sh` to install and subscribe to signed APT updates.
- **Other distributions & architectures** (`amd64`, `arm64`, `loong64`, `mips64le`, `riscv64`): Install the matching `.deb`, `.rpm`, or portable `.tar.gz` from the [download mirror](https://yl.zj-ai.cn/linzhuo/).

## Phones, tablets and browsers
- **Android 10+**: Install the universal [APK v0.4.0](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) ([SHA-256](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk.sha256)) for phone-to-PC and phone-to-phone control with direct touch & touchpad, pinch-zoom, extended quick-keys, and Picture-in-Picture (PiP).
- **iOS / iPadOS 15+**: Download the preview `.ipa` artifacts (TrollStore or Sideloadly/AltStore) from [Build iOS IPA](https://github.com/manibookmark/linzhuo-remote/actions/workflows/build-ios.yml).
- **HarmonyOS (API 26+)**: Join the AppGallery invite test from the [website HarmonyOS section](https://manibookmark.github.io/linzhuo-remote/#harmony).
- **Zero-Install LAN Browser / Wireless Display**: Scan the host QR code or enter the 6-digit PIN in any LAN mobile or laptop browser to mirror or extend a wireless virtual display with zero client install.

## Command line

```bash
# Headless CLI host (prints ephemeral lanremote:// pairing link)
lanremote host

# Headless CLI viewer (opens local 127.0.0.1 web UI)
lanremote view

# Built-in native Go MCP server over stdio (auto-discovers authorized AI Hub credentials; see docs/mcp.md)
Linzhuo.exe mcp --hub auto
lanremote mcp --hub auto --read-only
```
