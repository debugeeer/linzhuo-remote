# 安装与上手

[返回首页](../README_ZH.md) · [English](install.md) · [功能详解](guide.zh.md)

最新安装包在[国内下载页](https://yl.zj-ai.cn/linzhuo/)和 [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases/latest)。

## Windows

Windows 10 / 11 x64 使用正式版，界面依赖 Microsoft Edge WebView2（可选的 Parsec 虚拟屏需 Win10 1903+ 或 Win11）。Windows 7 SP1 提供独立的 32 位与 64 位兼容预览版，自带界面与视频组件，支持在已登录桌面远控。Windows 8 / 8.1 暂无对应版本。

1. 在目标电脑运行 [Windows 联网安装器](https://yl.zj-ai.cn/linzhuo/)（自动识别系统版本和 32/64 位），或选用 [Windows 10 / 11 x64 绿色版](https://yl.zj-ai.cn/linzhuo/)、[Windows 10 32 位（x86）绿色版](https://yl.zj-ai.cn/linzhuo/)、[离线完整安装包](https://manibookmark.github.io/linzhuo-remote/zh/offline/)。
2. 两台电脑接入同一局域网（或同一私有组网）并打开「邻桌」。Windows 10 / 11 正式版首次运行若缺少 FFmpeg，会自动下载并校验约 39 MB 视频组件；组件就绪后即可纯内网离线使用。
3. 在被控机点击「开启被控」，在主控机的「附近设备」点选目标电脑即可连接；Windows 无人值守服务（`LinzhuoService`）使用机主分享的配对链接。

> **无人值守链接与 Win7 更新说明**：Windows 无人值守服务在局域网地址不变时，原配对链接重启后持续有效；如需撤销已分享的服务链接，可在设置中卸载并重装服务。Windows 7 SP1 兼容预览版（2026.12.10 及以上）自动检查同位数更新，并可在「帮助」中勾选「空闲时自动安装更新」。

## macOS

1. 下载 [macOS 通用 DMG 安装包](https://yl.zj-ai.cn/linzhuo/)，将 `Linzhuo.app` 拖入「应用程序」。
2. 首次打开若遇系统未公证拦截提示，可在「系统设置 → 隐私与安全性」点击「仍要打开」，或在终端执行一次：
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. 如系统询问本地网络访问权限，请点击「允许」。仅作主控端时无需屏幕录制和辅助功能权限；作被控端时按首页引导条授权「屏幕录制」与「辅助功能」并重启邻桌生效（系统声音共享需 macOS 13.0+）。

> **跨版本保留权限**：官方 macOS 发行包统一使用项目固定的代码签名证书，应用内更新不会清除「屏幕录制」与「辅助功能」授权。如从早期临时签名版本首次升级，系统可能要求重新授权一次。

## Linux 桌面版与信创系统

Linux 主控界面在支持 WebRTC 与 H.264 的本机浏览器中运行；被控端在已登录图形会话中运行，支持 X11 与 Wayland 门户。支持「允许并记住」常用主控、启动时自动开启被控、自定义监听端口（默认 `48731`）、双向纯文本剪贴板（最多 `60 KiB`，Wayland 需门户授权，X11 需 `xclip` / XFIXES）、本机日志查看与导出，以及可选的系统声音回传（需 `pactl`、PulseAudio / PipeWire-Pulse 与支持 `pulse`/`libopus` 的 FFmpeg）。

### 联网安装（Ubuntu 24.04 / 26.04、Debian 13）

下载 [Linux 联网安装脚本](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh)（支持 `amd64` / `arm64`），在下载目录运行：

```bash
sudo bash ./linzhuo-linux-install.sh
```

脚本会自动识别系统版本与架构、添加邻桌签名 APT 软件源并配置自动更新；已安装官方 DEB 或离线完整包的用户无需卸载，直接运行一次脚本即可原位接入 APT。

### 按发行版与架构手动选包

| 系统或场景 | 推荐格式与安装方式 |
| --- | --- |
| Ubuntu、Debian、Linux Mint、deepin、使用 APT 的银河麒麟、openKylin | `.deb`：`sudo apt install ./Linzhuo-<版本号>-linux-$(dpkg --print-architecture).deb`（Ubuntu 26.04 LTS 默认连带安装 Wayland 所需 GStreamer / PipeWire / `libei1` 推荐依赖；仅当主控可加 `--no-install-recommends`） |
| 统信 UOS V20 专业版 1070（x86-64） | 推荐 [amd64 便携包](https://yl.zj-ai.cn/linzhuo/)（系统默认签名策略会拦截第三方 DEB），解压后以普通用户运行 `./linzhuo` |
| Fedora、RHEL、Rocky Linux、AlmaLinux、openEuler、使用 RPM 的麒麟 | `.rpm`：`sudo dnf install ./Linzhuo-<版本号>-linux-amd64.rpm`（openSUSE 可用 `zypper install`） |
| Arch、Manjaro、Alpine 或免安装场景 | `.tar.gz` 便携包：解压后进入目录以普通用户运行 `./linzhuo` |

> **五种 CPU 架构**：`amd64`（Intel / AMD / 海光 / 兆芯）、`arm64`（飞腾 / 鲲鹏等 AArch64）、`loong64`（龙芯 3A5000 / 6000 上游新世界 ABI）、`mips64le`（龙芯 3A3000 / 4000 小端 MIPS64，Debian 称 `mips64el`）与 `riscv64`。可在终端运行 `uname -m`、`dpkg --print-architecture` 或 `rpm --eval '%{_arch}'` 核对；完整下载列表见 [官方高速镜像](https://yl.zj-ai.cn/linzhuo/)。暂不提供龙芯旧世界 ABI、申威 SW64 与 32 位包。

### 桌面会话要求与兼容性说明

| 桌面会话（`echo "$XDG_SESSION_TYPE"`） | 本机作为被控端的条件 |
| --- | --- |
| X11 / Xorg | 本地 `DISPLAY`、XTEST 扩展，以及带 `x11grab` 与 `libx264` 的 FFmpeg。 |
| Wayland（Ubuntu 26.04 GNOME 已实测，其他桌面实验性） | 桌面门户同时提供 RemoteDesktop 与 ScreenCast、PipeWire 及 GStreamer（`pipewiresrc` / `x264enc` / RTP 插件）。高分屏缩放（100% / 150% / 200% 已实测）依赖 `python3` 与 `libei1`。 |
| 纯终端 / 无图形会话 | 可运行命令行工具；Linux 被控端需图形会话，暂不提供登录屏幕或无人值守服务。 |

- **实测范围**：Ubuntu 26.04.1 LTS GNOME 50 Wayland（含 100% / 150% / 200% 缩放及 Firefox 启用 [OpenH264](https://support.mozilla.org/en-US/kb/open-h264-plugin-firefox) 主控）、Ubuntu 24.04、银河麒麟桌面 V10 SP1 2503（APT 装 DEB；若公共网络防火墙拦截入站，请向可信主控 IP 放行配对端口默认 `48731` 的 TCP/UDP）与统信 UOS V20 专业版 1070（便携包）均已完成画面、键鼠与断线重连实测；其余四种架构已完成交叉编译与包结构校验，具体机型待实机验证。
- **能力边界**：Linux 被控端支持画面、键鼠、双向纯文本剪贴板与可选系统声音回传；文件传输与远程麦克风暂未集成。GNOME 终端内请使用系统本机剪贴板快捷键 `Ctrl+Shift+C/V`。

## Android

适用于 Android 10（API 29）及以上手机，通用 APK 包含 ARM64 / ARMv7 / x86-64 / x86。系统 WebView 需支持 WebRTC 与 H.264，无需账号或 USB 调试。

- [GitHub 下载 APK（v0.4.0）](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) · [SHA-256 校验文件](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk.sha256)
- **手机控手机**。两台 Android 手机都升级至 v0.4.0，连入同一 Wi-Fi。被控手机默认仅观看。如需操作，先勾选「允许对方操作这台手机」，启用「邻桌远程操作」无障碍服务，再点「开启共享」并共享整个屏幕。主控手机从「附近设备」发起连接，机主核对设备后确认。
- **触控与导航**。点按、长按或单指滑动，抬手后执行。底栏的「返回」「桌面」「最近任务」控制对方手机。双指默认缩放本机画面，打开「双指控对方」后即可在对方手机上缩放。
- **共享权限**。电脑也能从「附近设备」请求观看或操作手机。机主可点「改为仅观看」收回操作权限。持有配对链接的设备可直接连接，请只将链接发给信任的人。停止共享或熄屏后链接失效。
- **手机控电脑**。从「附近设备」选择电脑或粘贴配对链接。支持直触与虚拟触控板模式、双指缩放、扩展快捷按键条、文字输入以及画中画（PiP）悬浮窗；通过附近设备连接后，意外断线时最多自动重试 3 次。
- **零安装浏览器直连**。同一局域网内任何手机、平板或笔记本浏览器，亦可直接扫描电脑端二维码或输入 6 位访问码，免安装进入镜像远控或无线扩展副屏。
- 详细使用说明、权限提示与构建方法见 [Android 使用说明](https://github.com/manibookmark/linzhuo-remote/blob/android-v0.4.0/android/README.md)。

## iOS / iPadOS 与鸿蒙

- **iOS / iPadOS 15+ 预览版**：原生 Swift 客户端通过 [GitHub Actions Build iOS IPA](https://github.com/manibookmark/linzhuo-remote/actions/workflows/build-ios.yml) 提供 TrollStore 永久安装版（带局域网自动发现）与 Sideloadly / AltStore 自签版，支持直触与虚拟触控板、双指缩放、远程声音（绕过静音键）及 Tailscale / MagicDNS 直连；详见 [官网 iOS 安装指南](https://manibookmark.github.io/linzhuo-remote/zh/#ios)。也可直接使用 iPhone / iPad 的 Safari 扫码接入电脑端「无线副屏 / 浏览器直连」。
- **HarmonyOS 华为应用市场邀请测试**：面向 HarmonyOS API 26 及以上的鸿蒙手机，北京时间 2026 年 12 月 30 日更新至 `v0.1.1`（限 30 人，2027 年 1 月 7 日 10:54 截止加入，1 月 28 日结束测试）。支持 Windows 无人值守服务本机弹窗确认与临时桌面委派、真实拒绝原因透传、会话内记住手动配对链接，以及 Tailscale/EasyTier（`100.64.0.0/10`）、私有 IPv6 与组网主机名配对。因本版更换了发布签名，已安装 `0.1.0` 的手机需先卸载旧版再安装 `0.1.1`。在鸿蒙手机浏览器打开 [官网鸿蒙下载区](https://manibookmark.github.io/linzhuo-remote/zh/#harmony) 点击「加入鸿蒙邀请试用」即可按指引在华为应用市场安装。
- **鸿蒙实测与形态进展**：
  - **鸿蒙手机**：已在 HUAWEI Pura X（HarmonyOS 7.0.0.111）同一 Wi-Fi 下完成广播发现 Windows 电脑、解码 2560 × 1440 H.264 画面与触屏操作实测（无需 USB 转发）；反向 796 × 1280 只读屏幕共享已由 Windows 测试接收器解码，Windows 邻桌主控界面的完整接入待复测。
  - **鸿蒙平板与鸿蒙电脑（`2in1`）**：通用构建已覆盖平板与 `2in1` 电脑目标（`2in1` 保持桌面键鼠体验），实机仍待验证；鸿蒙电脑接受远程键鼠需 `pc` 专用构建与华为受限权限 `ohos.permission.CONTROL_DEVICE`。暂未提供公开 HAP 离线下载。

## 命令行模式

除桌面图形客户端外，也提供无界面命令行工具（默认监听 TCP/UDP `48731`，可通过 `--listen` 指定地址与端口），桌面单程序亦内置原生 Go MCP 服务器（详见 [docs/mcp.md](mcp.md)）：

```bash
# 被控端（终端会输出配对链接，停止本次共享后失效）
lanremote host

# 主控端（在本机浏览器打开终端提示的 127.0.0.1 地址并粘贴配对链接）
lanremote view

# 原生 Go MCP 服务器（标准 stdio，自动发现本机已授权 AI 枢纽凭证）
Linzhuo.exe mcp --hub auto
# 或通过独立 CLI 启动只读模式
lanremote mcp --hub auto --read-only
```
