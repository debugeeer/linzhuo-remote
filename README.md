# Linzhuo

**English** | [简体中文](README_ZH.md)

Open-source remote desktop for your own network. No account, no cloud relay.

Linzhuo (邻桌, "the next desk over") lets you see and control your other computers over your LAN or a private mesh such as Tailscale, ZeroTier or WireGuard. Screens, files and keystrokes go straight from one of your machines to another.

[Website](https://manibookmark.github.io/linzhuo-remote/) · [Download](#download) · [90-second video](https://manibookmark.github.io/linzhuo-remote/#showcase) · [Feature guide](docs/guide.md)

![Four computers shown live side by side in Linzhuo](website/assets/screens/wall-en.webp)

<sub>Screenshots show the real app with demo devices.</sub>

## What you can do

- **Control another computer.** Up to 4K at 60 fps, or 1080p at 120 fps on a wired network, with sound, clipboard and file transfer.
- **Watch several machines at once.** See live previews in one window, click one to take over, or drop a file on it to send it.
- **Share one mouse and keyboard.** Move the pointer off the edge of the screen and onto your other Windows PC or Mac. No video stream involved.
- **Use a tablet as a second screen.** Scan a QR code in Safari or Chrome. There is nothing to install on the tablet.
- **Work without opening the desktop.** Browse files, open a terminal or forward a local port over the same encrypted connection.
- **Let an AI agent help, while you watch.** The built-in [MCP server](docs/mcp.md) works with Codex CLI, Claude Code and others. Click, type or double-tap `Esc` to take back control.

| One mouse, several computers | A tablet as a second screen |
| --- | --- |
| ![Choosing which computer sits on each edge of the screen](website/assets/screens/kvm-en.webp) | ![QR code and PIN for connecting a tablet browser](website/assets/screens/display-en.webp) |

## Download

| Platform | Get it | Can control others | Can be controlled |
| --- | --- | --- | --- |
| Windows 10 / 11 | [Installer](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-online-setup.exe) · [Portable x64](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x64.exe) | Yes | Yes, including the lock screen |
| macOS 12+ | [Universal DMG](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-macos-universal.dmg) | Yes | Yes |
| Linux | [Ubuntu / Debian script](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) · [DEB, RPM, tar.gz](https://yl.zj-ai.cn/linzhuo/) | Yes, in a browser | Yes, X11 and Wayland |
| Android 10+ | [APK](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) | Yes | View only unless you allow touch |
| iOS / iPadOS 15+ | [Preview IPA](https://manibookmark.github.io/linzhuo-remote/#ios) | Yes | No |
| HarmonyOS phones | [Invite test](https://manibookmark.github.io/linzhuo-remote/#harmony) | Yes | View only |

Every file is also on [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases) with SHA-256 checksums. There are [offline installers](https://manibookmark.github.io/linzhuo-remote/offline/) for machines without internet access and a preview build for Windows 7 SP1.

## Get started

1. Install Linzhuo on both computers and connect them to the same network.
2. On the computer you want to control, click **Start Sharing**.
3. On the other one, pick it under **Nearby Devices** and approve the request.

If the device does not show up, copy its pairing link and paste it under **Tools & More → Manual Connect**.

**First launch.** The Windows builds are not code-signed yet, so SmartScreen may ask you to confirm. The macOS app is not notarized, so you need to choose **Open Anyway** in Privacy & Security. Windows may also download a 39 MB video component once. After that, Linzhuo works without internet access. See the [installation guide](docs/install.md) for details.

## Security

- Connections are encrypted with TLS 1.3 and WebRTC, and each device's certificate fingerprint is checked.
- There is no account system, relay server or telemetry. The [privacy policy](PRIVACY.md) lists every outside request the app can make.
- The remote terminal is off until you turn it on.
- **Settings → Host** shows who is connected. One action disconnects everyone and locks the screen.

To connect over the internet, put both devices on your own VPN or mesh network. Please report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## Documentation

- [Installation](docs/install.md), including the command-line version
- [Feature guide](docs/guide.md), with quality presets, shortcuts and ports
- [MCP setup for AI agents](docs/mcp.md)
- [Sharing a network exit](docs/network-relay.md) (Chinese)
- [Building from source](docs/building.md) and [contributing](CONTRIBUTING.md)

## License

[MIT](LICENSE). The wordmark uses [Yongle SC Common](https://yl.zj-ai.cn/) under the [SIL OFL 1.1](assets/brand/OFL-Yongle.txt). See also the [third-party notices](THIRD-PARTY-NOTICES.txt).

### Code signing policy

Windows releases are currently unsigned. We are applying for free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org). This section will be updated once signed builds are available.

- Committers, reviewers and approvers: [manibookmark](https://github.com/manibookmark)
- Privacy: this program will not transfer any information to other networked systems unless specifically requested by the user or the person installing or operating it. See [PRIVACY.md](PRIVACY.md).
