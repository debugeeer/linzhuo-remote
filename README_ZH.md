<div align="center">

<img src="assets/brand/linzhuo-app-icon.png" width="84" height="84" alt="邻桌 Linzhuo 图标">

# 邻桌 Linzhuo

**开源的局域网与私有组网远程桌面——免账号、无云端中转、零遥测。**

[![Release](https://img.shields.io/github/v/release/manibookmark/linzhuo-remote?label=%E6%9C%80%E6%96%B0%E7%89%88%E6%9C%AC&color=2254d0)](https://github.com/manibookmark/linzhuo-remote/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-0b6e4f.svg)](LICENSE)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/%E6%94%AF%E6%8C%81%E5%B9%B3%E5%8F%B0-Win%20%7C%20macOS%20%7C%20Linux%20%7C%20Android%20%7C%20iOS%20%7C%20%E9%B8%BF%E8%92%99-2d3e56)](#下载)

[English](README.md) · **简体中文**

[国内官网](https://lz.zj-ai.cn/) · [下载](#下载) · [90 秒演示](https://lz.zj-ai.cn/#showcase) · [功能详解](docs/guide.zh.md) · [AI 接入（MCP）](docs/mcp.md)

<br>

[![观看 90 秒邻桌 2.0 演示视频](website/assets/promo-poster-zh.jpg)](https://lz.zj-ai.cn/#showcase)

<sub>点击观看 <a href="https://lz.zj-ai.cn/#showcase">90 秒 1080p60 演示视频</a> —— 桌面墙、无界漫游、远程终端与文件、无线副屏、AI 枢纽与安全总览。</sub>

</div>

---

**邻桌 Linzhuo** 让你的电脑、手机和平板在局域网或私有组网（Tailscale、ZeroTier、EasyTier、WireGuard）内直接互联。画面、声音、文件和键鼠操作只在你自己的设备之间点对点直传，不经过任何云端服务器。

## 能做什么

| 核心能力 | 说明 |
| --- | --- |
| **4K60 / 120 帧高清远控** | Windows 零拷贝硬编（`DXGI` + `NVENC`/`QSV`/`AMF`）、macOS 原生 `ScreenCaptureKit` + `VideoToolbox`、Linux X11/Wayland；支持智能 H.265（异常自动回退 H.264）、可选 **4:4:4 原色锐利文字**、双向语音、被控端外放自动静音、本地录屏与临时标注。 |
| **多机桌面墙（DeskHub）** | 单窗口同屏监看多台电脑的实时画面，自动管理缩略图带宽；点一下即刻接管，把文件或文件夹直接拖到单台或多台卡片上即可并行直传。 |
| **无界漫游（Borderless KVM）** | 无需开启视频流，一套键鼠滑出屏幕边缘即可无缝操作旁边的 Windows 或 Mac；内置四重防误触保护，异步双向同步文本与 PNG 截图剪贴板。 |
| **平板扫码变无线副屏** | 局域网内任意 iPad、安卓平板或笔记本浏览器扫码或输入 6 位码，免装软件即可扩展一块无线副屏（Windows Parsec VDD / macOS 免驱 `CGVirtualDisplay`）或直接浏览器远控。 |
| **免画面文件、终端与端口** | 不开远程桌面即可双栏直传不限大小的文件与文件夹、打开多标签交互式远程终端（默认关闭需手动授权），或把远端 `127.0.0.1` 服务安全映射到本机，无需配置 SSH。 |
| **AI 枢纽（原生 Go MCP）** | 桌面端内置零 Node 依赖的原生 MCP 服务（`Linzhuo.exe mcp`），提供 [18 项工具](docs/mcp.md)对接 Codex CLI、Claude Code、Antigravity；实时显示蓝色 AI 光标，命中微信/密码库自动暂停，点屏、打字或连按两下 `Esc` 立即接管。 |

## 下载

| 平台 | 下载 | 主控端 | 被控端 |
| --- | --- | :---: | --- |
| **Windows 10 / 11** | [联网安装器](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-online-setup.exe) · [x64 绿色版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x64.exe) · [x86](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x86.exe) | 支持 | 支持（锁屏登录、UAC 与虚拟屏） |
| **macOS 12 及以上** | [通用 DMG](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-macos-universal.dmg) | 支持 | 支持（Apple 芯片与 Intel，内置免驱虚拟屏） |
| **Linux 与国产系统** | [Ubuntu / Debian 脚本](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh) · [DEB / RPM / 便携包](https://yl.zj-ai.cn/linzhuo/) | 浏览器 | 支持 X11 / Wayland，5 种处理器架构 |
| **Android 10 及以上** | [通用 APK v0.4.0](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) | 支持 | 默认仅观看，可授权手机控手机/电脑 |
| **iOS / iPadOS 15+** | [预览版 IPA](https://lz.zj-ai.cn/#ios) | 支持 | 仅主控（亦可 Safari 扫码免装副屏） |
| **鸿蒙手机** | [华为应用市场邀请测](https://lz.zj-ai.cn/#harmony) | 支持 | 支持授权只读共享画面 |

Linux 版支持银河麒麟、统信 UOS 及龙芯、飞腾、鲲鹏等处理器，选包说明见[安装与上手](docs/install.zh.md#linux-桌面版与信创系统)。所有安装包和 SHA-256 校验值同步发布于 [GitHub Releases (v2.0.0)](https://github.com/manibookmark/linzhuo-remote/releases/tag/v2.0.0)；纯内网设备请使用[离线完整安装包](https://lz.zj-ai.cn/offline/)，Windows 7 SP1 另有兼容预览版。

## 三步开始

1. 在两台设备上安装邻桌，接入同一个局域网或私有组网。
2. 在要被控制的电脑上点击「开启被控」。
3. 在另一台设备的「附近设备」里选中它，并在对方电脑上确认。

如遇访客 Wi-Fi 隔离或跨网段找不到设备，复制被控电脑的 `lanremote://` 配对链接，在「工具与更多 → 手动连接」中粘贴即可。

> [!NOTE]
> **首次打开说明：** Windows 版目前没有代码签名，系统可能弹出 SmartScreen 提示，需要手动确认；macOS 版未经苹果公证，请在「系统设置 → 隐私与安全性」点击「仍要打开」（或在终端运行 `xattr -cr /Applications/Linzhuo.app`）。Windows 首次运行如缺少 FFmpeg，会自动下载并校验约 39 MB 视频组件，之后即可纯内网离线使用。详见[安装与上手](docs/install.zh.md)。

## 安全与架构

- **全程点对点加密：** 控制信令、无界漫游、文件管理、远程终端与端口转发均走 **TLS 1.3 + SHA-256 证书指纹固定校验**；音视频与键鼠流经 **WebRTC（DTLS-SRTP）** 直连。
- **免账号、无中转、零遥测：** 没有任何云端服务器接触你的画面或文件；软件可能访问的外部地址全部明示在[隐私说明](PRIVACY.md)中。
- **默认最小权限：** 远程终端默认关闭、端口转发仅限 `127.0.0.1`；在「设置 → 被控」可实时查看全部连接，并支持两步确认一键「断开全部连接并锁屏」。

| 通道 | 端口 / 协议 | 用途 |
| --- | --- | --- |
| 设备发现 | UDP `48732` | 局域网与私有组网附近设备自动发现 |
| 信令与控制 | TCP/UDP `48731`（TLS 1.3 + 指纹校验） | 远控信令、无界漫游、文件直传、远程终端、端口转发与 AI 枢纽 |
| 音视频媒体 | WebRTC P2P（DTLS-SRTP） | 低延迟画面、双向语音、键鼠与剪贴板 |
| 浏览器直连 | 按需临时端口 `48736` | 局域网扫码 / 6 位码免安装远控与无线扩展副屏 |

发现安全漏洞，请按 [SECURITY.md](SECURITY.md) 在 GitHub 私下报告。

## 文档

| 文档 | 内容 |
| --- | --- |
| [安装与上手](docs/install.zh.md)（[English](docs/install.md)） | 各平台安装、Linux 信创选包、无人值守服务与命令行模式 |
| [功能详解](docs/guide.zh.md)（[English](docs/guide.md)） | 桌面墙、无界漫游、无线副屏、画质档位、快捷键与端口详解 |
| [AI 接入（MCP）](docs/mcp.md) | 零命令行三步接入、18 项工具一览、`--read-only` 与人工接管 |
| [局域网网络出口](docs/network-relay.md) | 多台设备共享一台可信局域网主机的网络代理 |
| [从源码构建](docs/building.zh.md)（[English](docs/building.md)） | Go 1.25+ 编译、三端打包、签名更新源与官网静态站点构建 |
| [参与贡献](CONTRIBUTING.md) · [隐私说明](PRIVACY.md) · [安全策略](SECURITY.md) | PR 检查流程、联网透明度与漏洞私下上报方式 |

## 许可证

基于 [MIT 许可证](LICENSE)开源。字标使用[永乐简体常用版](https://yl.zj-ai.cn/)，遵循 [SIL OFL 1.1](assets/brand/OFL-Yongle.txt)。第三方组件许可见 [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt)。
