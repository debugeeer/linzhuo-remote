# 邻桌 Linzhuo

[English](README.md) | **简体中文**

开源的局域网远程桌面。不用注册账号，也不经过云端中转。

在一台电脑上查看和操作你的其他电脑。画面、文件和键鼠操作只在你自己的设备之间直接传输。两台设备不在同一局域网时，可以搭配 Tailscale、ZeroTier、EasyTier 等私有组网使用。

[官网](https://lz.zj-ai.cn/) · [下载](#下载) · [90 秒演示](https://manibookmark.github.io/linzhuo-remote/zh/#showcase) · [功能详解](docs/guide.zh.md)

![在邻桌里同时查看四台电脑的实时画面](website/assets/screens/wall-zh.webp)

<sub>截图为真实界面，设备为演示数据。</sub>

## 能做什么

- **远程操作电脑。** 最高 4K 60 帧，有线网络可选 1080p 120 帧。支持声音、剪贴板和文件互传。
- **同时看多台电脑。** 在「桌面墙」里看实时画面，点一下就能接管，把文件拖到某台设备上就能发过去。
- **一套键鼠控制多台电脑。** 鼠标滑出屏幕边缘，就到了旁边的 Windows 或 Mac，不需要打开远程画面。
- **把平板变成副屏。** 用 iPad 或安卓平板的浏览器扫码即可，平板上不用装软件。
- **不开桌面也能干活。** 直接管理远端文件、打开终端，或把远端端口映射到本机。
- **让 AI 帮你操作，你在旁边看着。** 内置 [MCP 服务](docs/mcp.md)，可接入 Codex CLI、Claude Code 等。点一下画面、打字或连按两下 `Esc` 就能接管。

| 一套键鼠控制多台电脑 | 平板扫码变副屏 |
| --- | --- |
| ![设置每台电脑在屏幕的哪一侧](website/assets/screens/kvm-zh.webp) | ![供平板浏览器连接的二维码和访问码](website/assets/screens/display-zh.webp) |

## 下载

| 平台 | 下载 | 控制其他设备 | 被其他设备控制 |
| --- | --- | --- | --- |
| Windows 10 / 11 | [安装器](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-online-setup.exe) · [x64 绿色版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x64.exe) | 支持 | 支持，包括锁屏状态 |
| macOS 12 及以上 | [通用 DMG](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-macos-universal.dmg) | 支持 | 支持 |
| Linux | [Ubuntu / Debian 安装脚本](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) · [DEB、RPM、便携包](https://yl.zj-ai.cn/linzhuo/) | 支持，在浏览器中操作 | 支持 X11 和 Wayland |
| Android 10 及以上 | [APK](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) | 支持 | 默认只能观看，可授权操作 |
| iOS / iPadOS 15 及以上 | [预览版 IPA](https://lz.zj-ai.cn/#ios) | 支持 | 不支持 |
| 鸿蒙手机 | [邀请测试](https://lz.zj-ai.cn/#harmony) | 支持 | 只能观看 |

Linux 版支持银河麒麟、统信 UOS，以及龙芯、飞腾、鲲鹏等处理器，选包方法见[安装说明](docs/install.zh.md#linux-桌面版与信创系统)。所有安装包和 SHA-256 校验值也在 [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases)。不能联网的电脑可用[离线安装包](https://lz.zj-ai.cn/offline/)，Windows 7 SP1 有兼容预览版。

## 三步开始

1. 在两台电脑上安装邻桌，接入同一个网络。
2. 在要被控制的电脑上点击「开启被控」。
3. 在另一台电脑的「附近设备」里选中它，并在对方电脑上确认。

找不到设备时，复制对方的配对链接，在「工具与更多 → 手动连接」里粘贴。

**首次打开。** Windows 版目前没有代码签名，系统可能弹出 SmartScreen 提示，需要手动确认。macOS 版没有经过苹果公证，需要在「隐私与安全性」里点「仍要打开」。Windows 首次运行还可能下载约 39 MB 的视频组件，之后不联网也能使用。详见[安装说明](docs/install.zh.md)。

## 安全

- 连接使用 TLS 1.3 和 WebRTC 加密，并校验每台设备的证书指纹。
- 没有账号系统、中转服务器和使用数据上报。软件会访问哪些外部地址，都列在[隐私说明](PRIVACY.md)里。
- 远程终端默认关闭，需要手动开启。
- 「设置 → 被控」会列出当前连接，并可一次断开全部连接并锁屏。

需要跨公网使用时，请让两台设备加入你自己的 VPN 或私有组网。发现安全漏洞，请按 [SECURITY.md](SECURITY.md) 私下报告。

## 文档

- [安装说明](docs/install.zh.md)，含 Linux 选包和命令行版
- [功能详解](docs/guide.zh.md)，含画质档位、快捷键和端口
- [AI 接入（MCP）](docs/mcp.md)
- [网络出口](docs/network-relay.md)
- [从源码构建](docs/building.zh.md)和[参与贡献](CONTRIBUTING.md)

## 许可证

[MIT](LICENSE)。字标使用[永乐简体常用版](https://yl.zj-ai.cn/)，遵循 [SIL OFL 1.1](assets/brand/OFL-Yongle.txt)。其他组件见[第三方声明](THIRD-PARTY-NOTICES.txt)。

### 代码签名

Windows 版目前没有代码签名，正在申请由 [SignPath.io](https://about.signpath.io) 提供、[SignPath Foundation](https://signpath.org) 颁发证书的免费签名。签名版本可用后会更新这里。提交、审核和签名审批均由 [manibookmark](https://github.com/manibookmark) 负责。
