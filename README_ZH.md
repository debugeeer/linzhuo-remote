# 邻桌 Linzhuo

[English](README.md) | **简体中文** · [隐私说明 / Privacy](PRIVACY.md) · [MCP 接入文档](docs/mcp.md)

**邻桌 Linzhuo** 是一款采用 [MIT](LICENSE) 协议开源的跨设备局域网与私有组网直连远程工作台。全程免注册账号、不经过云端中转、无时长限制，不仅提供低延迟远程桌面，更集成了**桌面墙多机同屏**、**智能 H.265 / 120 FPS / 4:4:4 锐利文字**、**无界漫游（Borderless KVM）**、**免 SSH 远程终端与加密 TCP 端口转发**、**无画面双栏文件管理**、**免装浏览器无线副屏**以及**原生 Go MCP AI 枢纽**，覆盖 **Windows（10 / 11 正式版与 Win7 SP1 兼容预览版）**、**macOS（Apple 芯片 & Intel 通用）**、**Linux（5 种 CPU 架构，含 Ubuntu、Debian、银河麒麟与统信 UOS）**、**Android 双向远控**、**iOS / iPadOS（预览版）** 与 **HarmonyOS 鸿蒙手机版邀请测试**。

- **官方网站（默认英文 / 中文版）**：https://manibookmark.github.io/linzhuo-remote/（[简体中文官网](https://manibookmark.github.io/linzhuo-remote/zh/)）
- **90 秒 2.0 产品演示**：[在线观看](https://manibookmark.github.io/linzhuo-remote/zh/#showcase) · [下载 1080p60 MP4](https://github.com/manibookmark/linzhuo-remote/releases/download/media-v2.0/linzhuo-promo-zh-1080p60.mp4)
- **国内高速镜像与校验**：https://yl.zj-ai.cn/linzhuo/
- **离线完整安装包**：https://manibookmark.github.io/linzhuo-remote/zh/offline/
- **GitHub Releases**：https://github.com/manibookmark/linzhuo-remote/releases

[![观看 90 秒邻桌 2.0 完整演示](website/assets/promo-poster-zh.jpg)](https://manibookmark.github.io/linzhuo-remote/zh/#showcase)

---

## 全平台支持一览

| 平台 | 当前发布版本 | 作为主控端 | 作为被控端 | 音频、文件与扩展能力 |
| --- | --- | --- | --- | --- |
| **Windows 10 / 11 (x64 / x86)** | `v2.0.0` | 原生桌面端，桌面墙、4K60 / 120 FPS、4:4:4、无界漫游 KVM、免 SSH 终端、双栏文件管理、AI 枢纽 | DXGI 零拷贝、H.265 / 4:4:4 硬编、无人值守服务 `LinzhuoService`、Parsec 虚拟屏（64 位） | 双向语音与被控外放自动静音、无线副屏、流式不限大小文件与文件夹互传、局域网网络出口 |
| **Windows 7 SP1 (x64 / x86)** | `2026.12.10` 兼容预览版 | 独立桌面客户端 | 已登录图形桌面共享 | 支持自动 / 空闲时更新检查 |
| **macOS 12.0+** | `v2.0.0` | 原生通用客户端（Apple / Intel），独立原生全屏与无边框远控全屏、桌面墙与多机工具 | ScreenCaptureKit + VideoToolbox 零拷贝、原生 `CGVirtualDisplay` 免驱虚拟屏（支持 HiDPI） | 系统声回传（13+）、BlackHole 2ch 麦、无线副屏、无界漫游跨屏、流式不限大小文件与文件夹互传 |
| **Linux（5 架构）** | `v2.0.0` | 本机浏览器直连（需支持 WebRTC H.264） | X11 与 Wayland 门户，支持「允许并记住」与高分屏缩放 | 双向纯文本剪贴板、可选系统声音回传、签名 APT 自动更新 |
| **Android 10+** | `v0.4.0` | 控制 Android 手机或电脑；直触与虚拟触控板、双指缩放、扩展快捷按键条、画中画 PiP | 默认只读，机主可授权手机或电脑无障碍操作 | 远控声音与中文输入；手机共享仅传画面 |
| **iOS / iPadOS 15+** | `v0.1.1` 预览版 | 原生 Swift 客户端（TrollStore / 自签 IPA），直触与触控板、Tailscale / MagicDNS 直连 | 暂不支持（仅主控端）；另支持免装 Safari 无线副屏 / 浏览器直连 | 远程声音（绕过静音键）、文字输入与剪贴板复制 |
| **HarmonyOS（API 26+）** | 手机版 `v0.1.1` 邀请测试 | 华为应用市场邀请测试，支持局域网与 Tailscale / EasyTier / IPv6 触控电脑 | 经机主授权共享手机屏幕，电脑端只读 | 手机共享当前仅传画面；已装 0.1.0 需先卸载再安装 0.1.1；平板与鸿蒙电脑待真机验证 |

> **邻桌 2.0（`v2.0.0`）** 现已正式发布于 [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases/tag/v2.0.0)，桌面全端统一集成桌面墙、无界漫游 KVM、免装无线副屏、免 SSH 终端与加密端口转发、无画面双栏文件管理、原生 Go MCP AI 枢纽、120 FPS / 4:4:4 与完整中英文界面。

---

## 核心能力与架构特性

### 1. 桌面墙（DeskHub）多机同屏与直拖传文件
- **多机实时总览网格**：在单一窗口同屏监看多台局域网电脑的实时画面，支持按设备数量自动调整列数与「大图 / 标准 / 紧凑」三档卡片密度，并按缩略图带宽预算自动分配清晰度与帧率。
- **视口外惰性暂停（Lazy Pause）**：滚动出当前可视区域的设备卡片自动暂停推流以节省 GPU、CPU 与带宽，滚回视野即刻恢复；单击任意卡片一键切入全屏精控。
- **卡片直拖与批量分发文件**：将本地文件或完整文件夹直接拖到单张设备卡片即可直传，也可勾选多台在线设备一次性批量拖放分发并实时跟踪各机进度。

### 2. 智能 H.265、120 FPS 高刷与 4:4:4 锐利文字模式
- **零拷贝硬件管线**：Windows 优先使用 DXGI `ddagrab` + `NVENC` / `Quick Sync` / `AMF` 硬件零拷贝编码并同步零延迟本地硬件光标；macOS 12.3+ 原生采用 `ScreenCaptureKit` + `VideoToolbox`（12.0–12.2 自动回退 `avfoundation`）。
- **智能 H.265 与熔断回退**：可选开启硬件 H.265（HEVC）编码协商以提升同等码率下的清晰度；当主控端遇到首帧超时、解码异常或持续卡顿时，熔断机制自动无缝回退至 H.264，保障画面稳定不断流。
- **120 FPS 有线高刷与 4:4:4 原色文字**：面向有线局域网提供 `1080p · 120fps · 20 Mbps` 高刷预设；代码编辑器与设计稿场景可按需开启 **4:4:4 锐利文字模式**（保留全色度信息，HUD 显式展示当前编码与色度徽标，2 秒内若编解码不支持自动回退 4:2:0）。
- **被控端外放自动静音**：会话期间支持自动静音被控端物理扬声器，避免声音同时从两台设备外放造成回声，断开后自动恢复。

### 3. 无界漫游（Borderless KVM）纯键鼠跨屏
- **免画面跨屏协作**：无需开启视频串流，按物理摆放将局域网内已配对的 Windows 或 macOS 设备绑定至屏幕的上、下、左、右边缘，鼠标滑出边缘即可无缝接管对方键鼠并自动同步纯文本剪贴板（所有跨屏输入均走配对 TLS 1.3 加密通道，关闭时不驻留全局键鼠钩子）。
- **四层防误触保护与文本/图片剪贴板互通**：跨屏时异步双向同步纯文本与 PNG 截图剪贴板（16 MiB 上限与 SHA-256 去重，不阻塞鼠标丝滑跨边），并内置四层防误触保护：
  1. **边缘停留延迟**（可调毫秒阈值，默认 `120 ms`），避免扫过滚动条误触发；
  2. **四角 10% 死区**，保护开始菜单、系统托盘与窗口关闭按钮；
  3. **拖拽 / 选字保护**，按住鼠标按键拖动窗口贴边或框选文字时禁止跨屏；
  4. **可选修饰键门槛**，支持切换为按住 `Ctrl` 或 `Alt` 撞边才触发。
- **瞬时暂停与紧急返回**：随时按 `Ctrl+Alt+P` 暂停或恢复漫游，按 `Ctrl+Alt+Home`、连按 3 次 `Esc` 或 `Pause` 键立即收回控制权；网络中断或 1.5 秒无心跳时自动释放远端按键并回到本机。

### 4. 免 SSH 远程终端与加密 TCP 端口转发
- **免 SSH 交互式远程终端**：直接复用邻桌已配对 TLS 1.3 信任通道，提供完整交互式 VT100 / TUI 伪终端（PTY）与多标签页管理，流畅运行 `vim`、`htop`、`tmux`、PowerShell / Bash 等终端工具。被控端默认关闭该权限，按需在个人信任设备上手动开启。
- **加密 TCP 端口转发**：无需配置 SSH 或修改防火墙，即可将远端电脑仅监听 `127.0.0.1` 的本地服务（内置 ComfyUI `8188`、Ollama `11434`、Web 开发 `3000`、Jupyter `8888` 等快捷预设）安全映射至本机 `127.0.0.1` 端口，内置敏感端口屏蔽并禁止跨网段跳转。

### 5. 无画面双栏文件管理器
- **零视频流直连传输**：无需打开远程桌面画面、不占用显卡编码器，即可通过配对 TLS 1.3 通道以本机 / 远端双栏视图浏览目录、筛选搜索、新建文件夹、重命名与二次确认删除。
- **拖放传文件与在线预览**：支持直接拖放上传下载（不限总大小，落盘前校验剩余磁盘空间），并内置图片、纯文本与日志文件预览，快速核对配置与运行日志。

### 6. 免装局域网浏览器直连与无线扩展副屏
- **扫码 / 6 位码零安装接入**：同一局域网内任意手机、iPad、Android 平板或笔记本电脑，打开系统浏览器扫描二维码或输入 6 位数字访问码即可直连，全程走 WebRTC DTLS-SRTP 端到端加密，停止共享或关闭软件后访问链接自动失效。
- **无线扩展副屏与镜像远控**：支持在 Windows（Parsec VDD）与 macOS（`CGVirtualDisplay`）上按需拉起独立无线扩展第二块屏幕，断开自动还原布局；也支持切换为镜像远控与只读展示模式防误触。
- **移动端浏览器体验**：内置虚拟触控板与直接触控双模式、双指捏合缩放与平移、快捷按键条（右键 / `Esc` / 退格 / 回车 / `Tab` / `Win/Cmd`）、软键盘输入及沉浸横屏视图。

### 7. AI 枢纽与原生 Go MCP 集成
- **单程序零依赖原生 MCP 服务器**：邻桌桌面端直接内置零 Node.js、零外部依赖的 Go MCP 服务器（支持标准 stdio `Linzhuo.exe mcp` 与本地 Streamable HTTP 桥接），一键生成免密钥接入提示词，直接对接 **Antigravity**、**Codex CLI**、**Claude Code** 等客户端（详见 [docs/mcp.md](docs/mcp.md)）。
- **跨设备 AI 协控与群组调度**：内置 `list_devices`、`connect_device`、`capture_screen`、`wait_for_change`、`mouse_action`、`keyboard_action`、`clipboard_read/write`、`send_file`、`fetch_file`、`list_files`、`list_displays`、`switch_display`、`list_windows`、`focus_window`、`group_action` 等 18 项工具，支持按设备分组批量巡检与跨机文件闭环。
- **全程可见、安全边界与人工秒接管**：主控画面实时叠加蓝色 AI 虚拟光标、平滑轨迹与点击波纹；机主点屏、打字或连按两下 `Esc` 立即夺回控制权。默认开启**敏感应用自动暂停保护**（命中微信/QQ、密码管理器、网银、UAC 等窗口自动刹车），并配套硬只读模式、凭证与大模型完全隔离、脱敏审计日志及信任圈局域网直连回退。

### 8. 远控 HUD 电源、显示缩放、性能波形与截屏录屏批注
- **左侧边缘悬浮控制栏与灵活显示缩放**：贴合画面左侧居中边缘，自动滑出与收起，避开 macOS 顶部菜单栏、远端标签页与右侧滚动条；支持多显示器热切换、独立弹窗查看、`适应窗口 / 1:1 原始像素平滑平移 / 撑满画面` 显示模式、可选连接时自动匹配主控分辨率（断开自动恢复）及本地防误触「仅观看」锁。
- **实时性能诊断波形浮层**：点击状态胶囊展开半透明实时波形卡，展示 FPS / RTT 延迟 / 码率 / 丢包率迷你折线、硬件编解码与传输链路标签，支持一键复制不含 IP 与密钥的诊断摘要。
- **通俗化系统与电源控制**：统一收口跨系统锁屏（Windows / macOS / Linux）、重启电脑（上线自动重连）、关闭电脑（防误触二次确认），以及 Windows 无人值守 `Ctrl+Alt+Del` 登录 / 安全界面唤醒。
- **一键截屏、本地录屏与临时批注**：远控会话内可直接保存或复制高清 PNG 截图、录制本地视频存档（自动合成远端声音），或在画面上方开启临时画笔批注覆盖层，便于远程演示与协作排障。

### 9. 跨系统虚拟屏、安全与信任总览、音频自选与配置迁移
- **macOS 免驱虚拟屏 & Windows 无人值守**：macOS 12+ 原生集成基于 `CGVirtualDisplay` 的免驱虚拟显示器（支持 HiDPI / Retina 缩放，无需安装任何第三方驱动）；Windows 默认支持 `LinzhuoService` 无人值守服务（锁屏登录、UAC、RDP 退出后控制台接管）、保密屏（试用）、断开自动锁屏、WHQL 签名 Parsec VDD 及 Wake-on-LAN 唤醒。
- **安全与信任总览 & 一键应急锁定**：在「设置 → 被控」顶部集中查看当前活跃连接（画面/终端/端口转发/无线副屏/无界漫游/AI 委派）、逐台撤销已记住免确认设备与脱敏接入审计流水，并提供二次确认的「断开全部连接并锁屏」应急开关。
- **音频设备自选与零凭据配置迁移**：默认跟随系统音频设备，并支持按需指定采集麦克风与远端声音输出设备；内置「配置备份与迁移」，一键导出/导入设备备注分组、自定义快捷键、终端常用命令与界面偏好（严格不含任何配对密钥或凭据）。
- **纯局域网与私有组网直连**：免账号、零云端中转、零遥测；支持「全部私有网络（含局域网、Tailscale / ZeroTier / EasyTier / VPN）」「仅当前局域网」「自定义网段（CIDR）」三种访问范围，多网卡 IPv4/IPv6 同端口监听、10 年期设备身份、TLS 1.3 SHA-256 证书指纹固定校验、局域网网络出口（[docs/network-relay.md](docs/network-relay.md)）及 Ed25519 签名全网一键同步更新。

---

## 架构与传输安全一览

| 维度 | 实现方式 | 说明 |
| --- | --- | --- |
| **设备发现** | 局域网与私有组网 UDP `48732` | 自动发现附近设备；跨网段或禁用广播时改用 `lanremote://` 配对链接 |
| **信令与控制通道** | TLS 1.3 + SHA-256 证书指纹固定（默认端口 `48731`） | 覆盖远控信令、无界漫游 KVM、免 SSH 终端、TCP 端口转发、双栏文件管理与 AI 枢纽授权同步 |
| **音视频与输入媒体** | WebRTC P2P（DTLS-SRTP） | 零缓冲 `playout-delay`、RTX 丢包重传、动态码率与帧率闭环自适应；媒体流不经过任何第三方服务器 |
| **局域网浏览器直连** | 临时按需启停监听器（默认端口 `48736`）+ WebRTC | 仅限当前局域网接入，扫码或 6 位 PIN 鉴权，停止共享即刻销毁凭证与虚拟副屏 |
| **更新与权限边界** | Ed25519 官方签名 + SHA-256 校验 | 远程终端默认关闭、端口转发限 `127.0.0.1`、AI 枢纽支持只读与敏感应用自动熔断 |

---

## 近期已发布版本摘要

- **`v2.0.0` · 邻桌 2.0 全栈远程工作台大版本**：新增桌面墙（DeskHub）多机同屏与卡片/批量直拖传文件、免装局域网浏览器与无线扩展副屏、无界漫游（Win/Mac 双向跨屏与文本/PNG 剪贴板，四层防误触）、无画面双栏文件管理与预览、交互式多标签免 SSH 终端（默认关闭）、加密 TCP 端口转发、原生单程序 Go MCP AI 枢纽（蓝光标监督 + 敏感应用自动刹车 + 1 秒接管）；新增智能 H.265、120 FPS、4:4:4 锐利文字、macOS 原生免驱虚拟屏（`CGVirtualDisplay`）、HUD 缩放/波形/截图/录屏/标注/电源控制、安全与信任总览（含应急断开并锁屏）、音频设备自选、无密钥配置迁移、完整中英文界面与顶栏「工具与更多」+ 4 标签精简设置，许可证恢复 MIT。

- **`v1.0.79` · 实时权限编辑与跨端剪贴板同步**：支持在被控连接期间直接修改并保存权限设置，加固 Windows 无人值守服务权限配置保存，macOS 与 Linux 同步合入跨端剪贴板兼容修复。
- **`v1.0.78` · Windows 剪贴板修复**：修复 Windows 开机后尚未在本机复制过内容时远控粘贴异常及临时剪贴板占用拦截问题。
- **`v1.0.77` · 界面焕新与隐私保护**：极简浅色 / 深色 / 跟随系统界面、本地持久分组、断开自动锁屏、保密屏试用、批量传文件，macOS 与部分 Linux 支持网络出口。
- **`v1.0.76` · Windows 局域网网络出口**：选定已开启代理的局域网主机即可一键切换系统代理并同步用户环境变量与 WinHTTP（[使用指南](docs/network-relay.md)）。
- **`v1.0.60 – v1.0.61` · 多机剪贴板、多网卡识别与无屏自动恢复**：修复多设备切换剪贴板滞留，改进多网卡直连识别及 64 位 Windows 按需自动校验安装 Parsec 虚拟屏驱动。
- **`v1.0.0 – v1.0.32` · 私有组网直连、文件夹直传、硬件光标与全网验签更新**：确立 Tailscale / ZeroTier / EasyTier 组网发现、不限大小文件与文件夹互传、本地硬件光标、3 分钟热待命、左侧磨砂控制栏、6 项自定义快捷键、Win10 x86 正式版及 Ed25519 签名全网同步更新。

---

## 默认快捷键与画质档位

### 远控快捷键（6 项远控快捷键均可在「设置 → 键鼠与快捷」自定义）

| 操作 | Windows 默认 | macOS 默认 | Linux 默认 |
| --- | --- | --- | --- |
| 切换无边框远控全屏（保留 `Esc` 给远端） | `F11` | `Ctrl+Cmd+F` | `F11` / `Ctrl+Alt+F` |
| 释放当前远控键鼠焦点 | `F8` | `Ctrl+Cmd+Esc` | `F8` / `Ctrl+Alt+G` |
| 开关远程麦克风语音输入 | `Ctrl+Alt+M` | `Ctrl+Option+M` | `Ctrl+Alt+M` |
| 发送 `Ctrl+Alt+Del`（Windows 无人值守） | `Ctrl+Alt+End` | `Ctrl+Option+Delete` | `Ctrl+Alt+End` |
| 切换到上一台已连接主机 | `Ctrl+Alt+←` | `Ctrl+Cmd+←` | `Ctrl+Alt+[` |
| 切换到下一台已连接主机 | `Ctrl+Alt+→` | `Ctrl+Cmd+→` | `Ctrl+Alt+]` |

> 跨设备复制粘贴使用当前键位映射对应的复制/粘贴组合键（支持文本、截图、多文件与完整文件夹）。开启无界漫游（KVM）时，可用 `Ctrl+Alt+P` 随时暂停/恢复，按 `Ctrl+Alt+Home` 或连按 3 次 `Esc` 紧急返回本机。

### 画质档位（会话内不断连在线切换）

| 预设 | 适用场景 | 分辨率上限 | 帧率上限 | 码率上限 |
| --- | --- | ---: | ---: | ---: |
| 自动（推荐） | 综合屏幕、GPU 与有线 / Wi-Fi 网络动态适配 | 自适应 | 60 fps | 动态自适应 |
| 原画优先 | 高清大屏与代码、设计细节优先 | 3840 × 2160 | 60 fps | 14 Mbps |
| 超清 2.5K | Retina / 2K 屏清晰度与 60fps 流畅兼得 | 2560 × 1600 | 60 fps | 12 Mbps |
| 高清流畅 | 日常办公与多机切换均衡 | 1920 × 1080 | 60 fps | 10 Mbps |
| 高刷 120 FPS | 有线局域网高刷新率顺滑操控（需硬件编码支持） | 1920 × 1080 | 120 fps | 20 Mbps |
| 均衡 | 兼顾清晰度与较低带宽占用 | 1920 × 1080 | 30 fps | 5 Mbps |
| 流畅省资源 | 弱 Wi-Fi 或老旧设备省资源模式 | 1280 × 720 | 30 fps | 2.5 Mbps |

> 在设置中可按需启用**智能优选 H.265 硬件编码**（解码异常自动熔断回退 H.264）与**4:4:4 锐利文字原色模式**（2 秒内异常自动回退 4:2:0）。

---

## 各平台安装与上手指南

### 1. Windows（10 / 11 x64 正式版与 Win7 SP1 兼容预览版）

Windows 10 / 11 x64 使用正式版，界面依赖 Microsoft Edge WebView2（可选的 Parsec 虚拟屏需 Win10 1903+ 或 Win11）。Windows 7 SP1 提供独立的 32 位与 64 位兼容预览版，自带界面与视频组件，支持在已登录桌面远控。Windows 8 / 8.1 暂无对应版本。

1. 在目标电脑运行 [Windows 联网安装器](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-online-setup.exe)（自动识别系统版本和 32/64 位），或选用 [Windows 10 / 11 x64 绿色版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x64.exe)、[Windows 10 32 位（x86）绿色版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-windows-x86.exe)、[离线完整安装包](https://manibookmark.github.io/linzhuo-remote/zh/offline/)。
2. 两台电脑接入同一局域网（或同一私有组网）并打开「邻桌」。Windows 10 / 11 正式版首次运行若缺少 FFmpeg，会自动下载并校验约 39 MB 视频组件；组件就绪后即可纯内网离线使用。
3. 在被控机点击「开启被控」，在主控机的「附近设备」点选目标电脑即可连接；Windows 无人值守服务（`LinzhuoService`）使用机主分享的配对链接。

> **无人值守链接与 Win7 更新说明**：Windows 无人值守服务在局域网地址不变时，原配对链接重启后持续有效；如需撤销已分享的服务链接，可在设置中卸载并重装服务。Windows 7 SP1 兼容预览版（2026.12.10 及以上）自动检查同位数更新，并可在「帮助」中勾选「空闲时自动安装更新」。

### 2. macOS 通用版（macOS 12.0+，Apple 芯片 & Intel）

1. 下载 [macOS 通用 DMG 安装包](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-macos-universal.dmg)，将 `Linzhuo.app` 拖入「应用程序」。
2. 首次打开若遇系统未公证拦截提示，可在「系统设置 → 隐私与安全性」点击「仍要打开」，或在终端执行一次：
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. 如系统询问本地网络访问权限，请点击「允许」。仅作主控端时无需屏幕录制和辅助功能权限；作被控端时按首页引导条授权「屏幕录制」与「辅助功能」并重启邻桌生效（系统声音共享需 macOS 13.0+）。

> **跨版本保留权限**：官方 macOS 发行包统一使用项目固定的代码签名证书，应用内更新不会清除「屏幕录制」与「辅助功能」授权。如从早期临时签名版本首次升级，系统可能要求重新授权一次。

### 3. Linux 桌面版与信创系统

Linux 主控界面在支持 WebRTC 与 H.264 的本机浏览器中运行；被控端在已登录图形会话中运行，支持 X11 与 Wayland 门户。支持「允许并记住」常用主控、启动时自动开启被控、自定义监听端口（默认 `48731`）、双向纯文本剪贴板（最多 `60 KiB`，Wayland 需门户授权，X11 需 `xclip` / XFIXES）、本机日志查看与导出，以及可选的系统声音回传（需 `pactl`、PulseAudio / PipeWire-Pulse 与支持 `pulse`/`libopus` 的 FFmpeg）。

#### 一键联网安装与签名 APT 自动更新（推荐 Ubuntu 24.04 / 26.04、Debian 13）

下载 [Linux 联网安装脚本](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh)（支持 `amd64` / `arm64`），在下载目录运行：

```bash
sudo bash ./linzhuo-linux-install.sh
```

脚本会自动识别系统版本与架构、添加邻桌签名 APT 软件源并配置自动更新；已安装官方 DEB 或离线完整包的用户无需卸载，直接运行一次脚本即可原位接入 APT。

#### 按发行版与架构手动选包

| 系统或场景 | 推荐格式与安装方式 |
| --- | --- |
| Ubuntu、Debian、Linux Mint、deepin、使用 APT 的银河麒麟、openKylin | `.deb`：`sudo apt install ./Linzhuo-2.0.0-linux-$(dpkg --print-architecture).deb`（Ubuntu 26.04 LTS 默认连带安装 Wayland 所需 GStreamer / PipeWire / `libei1` 推荐依赖；仅当主控可加 `--no-install-recommends`） |
| 统信 UOS V20 专业版 1070（x86-64） | 推荐 [amd64 便携包](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-2.0.0-linux-amd64.tar.gz)（系统默认签名策略会拦截第三方 DEB），解压后以普通用户运行 `./linzhuo` |
| Fedora、RHEL、Rocky Linux、AlmaLinux、openEuler、使用 RPM 的麒麟 | `.rpm`：`sudo dnf install ./Linzhuo-2.0.0-linux-amd64.rpm`（openSUSE 可用 `zypper install`） |
| Arch、Manjaro、Alpine 或免安装场景 | `.tar.gz` 便携包：解压后进入目录以普通用户运行 `./linzhuo` |

> **五种 CPU 架构**：`amd64`（Intel / AMD / 海光 / 兆芯）、`arm64`（飞腾 / 鲲鹏等 AArch64）、`loong64`（龙芯 3A5000 / 6000 上游新世界 ABI）、`mips64le`（龙芯 3A3000 / 4000 小端 MIPS64，Debian 称 `mips64el`）与 `riscv64`。可在终端运行 `uname -m`、`dpkg --print-architecture` 或 `rpm --eval '%{_arch}'` 核对；完整下载列表见 [官方高速镜像](https://yl.zj-ai.cn/linzhuo/)。暂不提供龙芯旧世界 ABI、申威 SW64 与 32 位包。

#### 桌面会话要求与兼容性说明

| 桌面会话（`echo "$XDG_SESSION_TYPE"`） | 本机作为被控端的条件 |
| --- | --- |
| X11 / Xorg | 本地 `DISPLAY`、XTEST 扩展，以及带 `x11grab` 与 `libx264` 的 FFmpeg。 |
| Wayland（Ubuntu 26.04 GNOME 已实测，其他桌面实验性） | 桌面门户同时提供 RemoteDesktop 与 ScreenCast、PipeWire 及 GStreamer（`pipewiresrc` / `x264enc` / RTP 插件）。高分屏缩放（100% / 150% / 200% 已实测）依赖 `python3` 与 `libei1`。 |
| 纯终端 / 无图形会话 | 可运行命令行工具；Linux 被控端需图形会话，暂不提供登录屏幕或无人值守服务。 |

- **实测范围**：Ubuntu 26.04.1 LTS GNOME 50 Wayland（含 100% / 150% / 200% 缩放及 Firefox 启用 [OpenH264](https://support.mozilla.org/en-US/kb/open-h264-plugin-firefox) 主控）、Ubuntu 24.04、银河麒麟桌面 V10 SP1 2503（APT 装 DEB；若公共网络防火墙拦截入站，请向可信主控 IP 放行配对端口默认 `48731` 的 TCP/UDP）与统信 UOS V20 专业版 1070（便携包）均已完成画面、键鼠与断线重连实测；其余四种架构已完成交叉编译与包结构校验，具体机型待实机验证。
- **能力边界**：Linux 被控端支持画面、键鼠、双向纯文本剪贴板与可选系统声音回传；文件传输与远程麦克风暂未集成。GNOME 终端内请使用系统本机剪贴板快捷键 `Ctrl+Shift+C/V`。

### 4. Android 手机（v0.4.0）

适用于 Android 10（API 29）及以上手机，通用 APK 包含 ARM64 / ARMv7 / x86-64 / x86。系统 WebView 需支持 WebRTC 与 H.264，无需账号或 USB 调试。

- [GitHub 下载 APK（v0.4.0）](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk) · [SHA-256 校验文件](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk.sha256)
- **手机控手机**。两台 Android 手机都升级至 v0.4.0，连入同一 Wi-Fi。被控手机默认仅观看。如需操作，先勾选「允许对方操作这台手机」，启用「邻桌远程操作」无障碍服务，再点「开启共享」并共享整个屏幕。主控手机从「附近设备」发起连接，机主核对设备后确认。
- **触控与导航**。点按、长按或单指滑动，抬手后执行。底栏的「返回」「桌面」「最近任务」控制对方手机。双指默认缩放本机画面，打开「双指控对方」后即可在对方手机上缩放。
- **共享权限**。电脑也能从「附近设备」请求观看或操作手机。机主可点「改为仅观看」收回操作权限。持有配对链接的设备可直接连接，请只将链接发给信任的人。停止共享或熄屏后链接失效。
- **手机控电脑**。从「附近设备」选择电脑或粘贴配对链接。支持直触与虚拟触控板模式、双指缩放、扩展快捷按键条、文字输入以及画中画（PiP）悬浮窗；通过附近设备连接后，意外断线时最多自动重试 3 次。
- **零安装浏览器直连**。同一局域网内任何手机、平板或笔记本浏览器，亦可直接扫描电脑端二维码或输入 6 位访问码，免安装进入镜像远控或无线扩展副屏。
- 详细使用说明、权限提示与构建方法见 [Android 使用说明](https://github.com/manibookmark/linzhuo-remote/blob/android-v0.4.0/android/README.md)。

### 5. iOS / iPadOS（v0.1.1 预览版）与 HarmonyOS 鸿蒙（手机版 v0.1.1 邀请测试）

- **iOS / iPadOS 15+ 预览版**：原生 Swift 客户端通过 [GitHub Actions Build iOS IPA](https://github.com/manibookmark/linzhuo-remote/actions/workflows/build-ios.yml) 提供 TrollStore 永久安装版（带局域网自动发现）与 Sideloadly / AltStore 自签版，支持直触与虚拟触控板、双指缩放、远程声音（绕过静音键）及 Tailscale / MagicDNS 直连；详见 [官网 iOS 安装指南](https://manibookmark.github.io/linzhuo-remote/zh/#ios)。也可直接使用 iPhone / iPad 的 Safari 扫码接入电脑端「无线副屏 / 浏览器直连」。
- **HarmonyOS 华为应用市场邀请测试**：面向 HarmonyOS API 26 及以上的鸿蒙手机，北京时间 2026 年 12 月 30 日更新至 `v0.1.1`（限 30 人，2027 年 1 月 7 日 10:54 截止加入，1 月 28 日结束测试）。支持 Windows 无人值守服务本机弹窗确认与临时桌面委派、真实拒绝原因透传、会话内记住手动配对链接，以及 Tailscale/EasyTier（`100.64.0.0/10`）、私有 IPv6 与组网主机名配对。因本版更换了发布签名，已安装 `0.1.0` 的手机需先卸载旧版再安装 `0.1.1`。在鸿蒙手机浏览器打开 [官网鸿蒙下载区](https://manibookmark.github.io/linzhuo-remote/zh/#harmony) 点击「加入鸿蒙邀请试用」即可按指引在华为应用市场安装。
- **鸿蒙实测与形态进展**：
  - **鸿蒙手机**：已在 HUAWEI Pura X（HarmonyOS 7.0.0.111）同一 Wi-Fi 下完成广播发现 Windows 电脑、解码 2560 × 1440 H.264 画面与触屏操作实测（无需 USB 转发）；反向 796 × 1280 只读屏幕共享已由 Windows 测试接收器解码，Windows 邻桌主控界面的完整接入待复测。
  - **鸿蒙平板与鸿蒙电脑（`2in1`）**：通用构建已覆盖平板与 `2in1` 电脑目标（`2in1` 保持桌面键鼠体验），实机仍待验证；鸿蒙电脑接受远程键鼠需 `pc` 专用构建与华为受限权限 `ohos.permission.CONTROL_DEVICE`。暂未提供公开 HAP 离线下载。

---

## 命令行模式与原生 MCP

除桌面图形客户端外，也提供无界面命令行工具（默认监听 TCP/UDP `48731`，可通过 `--listen` 指定地址与端口），桌面单程序亦内置原生 Go MCP 服务器（详见 [docs/mcp.md](docs/mcp.md)）：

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

---

## 从源码构建

需要 Go 1.25 或更高版本。

```bash
go test ./...
go build ./cmd/lanremote
```

- **构建 Windows 桌面版与安装包**（需 PowerShell 与 [Inno Setup](https://jrsoftware.org/inno-setup/downloads)）：
  ```powershell
  .\scripts\build-windows.ps1 -Version 2.0.0 -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version 2.0.0 -PackageDir dist -OutputDirectory dist
  ```
- **构建 macOS 通用版**：
  - 使用 Apple Developer ID Application 证书：
    ```bash
    MACOS_TEAM_ID=YOURTEAMID VERSION=2.0.0 bash scripts/build-macos.sh
    ```
  - 本机临时签名开发构建（产物输出至 `dist/local-macos/`）：
    ```bash
    MACOS_ADHOC_BUILD=1 bash scripts/build-macos.sh
    ```
  - 使用项目固定代码签名证书（官方 GitHub Actions 默认 `signing_mode=project`，配置变量 `MACOS_PROJECT_CERT_SHA1` 与密钥 `MACOS_PROJECT_P12_BASE64`、`MACOS_PROJECT_P12_PASSWORD`，并传入 Ed25519 更新公钥 `public_key`）。本机验证跨版本保留授权：
    ```bash
    export MACOS_SIGNING_MODE=project MACOS_PROJECT_CERT_SHA1=你的证书指纹
    VERSION=1.0.3 bash scripts/build-macos.sh
    VERSION=2.0.0 bash scripts/build-macos.sh
    ```
    未设置 `PUBLIC_KEY` 时试验包输出至 `dist/trial-macos/`；设置 `PUBLIC_KEY` 后启用官网签名在线升级并输出至 `dist/`。
- **构建 Linux 开发包**（Bash、Go、GNU tar 与 gzip；安装 nFPM 后加 `--native` 可同时生成 DEB / RPM）：
  ```bash
  bash scripts/build-linux.sh
  GOARCH=arm64 VERSION=0.0.0-dev bash scripts/build-linux.sh --native
  ```
- **构建官网静态站点**（位于 `website/`，需 Python `fonttools`、`brotli`、`Pillow`）：
  ```powershell
  .\website\build.ps1
  ```
- **自建签名更新源**：内置 `cmd/linzhuo-release`，支持生成 Ed25519 密钥对并对安装包与更新清单签名。

---

## 许可证与第三方致谢

- 项目源码采用 **[MIT License](LICENSE)** 开源（SPDX: `MIT`）。
- 隐私与联网说明见 **[PRIVACY.md](PRIVACY.md)**。
- 应用界面与官网品牌字标内嵌开源中文字体 **[永乐简体常用版](https://yl.zj-ai.cn/)**，按 **[SIL OFL 1.1](assets/brand/OFL-Yongle.txt)** 协议分发。
- 第三方组件与依赖说明见 [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt)。

### 代码签名声明 / Code Signing Policy

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org) (application / onboarding for official Windows releases built from this repository via GitHub Actions).

- **Committers and reviewers（代码提交与审核）：** [manibookmark](https://github.com/manibookmark)
- **Approvers（签名审批）：** [manibookmark](https://github.com/manibookmark)
- **Privacy policy（隐私政策）：** [PRIVACY.md](PRIVACY.md) — This program will not transfer any information to other networked systems unless specifically requested by the user or the person installing or operating it.
