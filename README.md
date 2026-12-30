# 邻桌 Linzhuo

**简体中文** | [English](README_EN.md) · [隐私说明 / Privacy](PRIVACY.md)

**邻桌 Linzhuo** 是一款采用 [MIT](LICENSE) 协议开源的跨设备局域网与私有网络直连远控软件。全程免注册账号、不经过云端中转、无时长限制，覆盖 **Windows（10 / 11 正式版与 Win7 SP1 兼容预览版）**、**macOS（Apple 芯片 & Intel 通用）**、**Linux（5 种 CPU 架构，含 Ubuntu、Debian、银河麒麟与统信 UOS）**、**Android 手机双向远控**，并提供 **HarmonyOS 鸿蒙手机版邀请测试**。

- **官网与自动识别下载**：https://lz.zj-ai.cn/
- **国内高速镜像与校验**：https://yl.zj-ai.cn/linzhuo/
- **离线完整安装包**：https://lz.zj-ai.cn/offline/
- **GitHub Releases**：https://github.com/manibookmark/linzhuo-remote/releases

---

## 全平台支持一览

| 平台 | 当前版本 | 作为主控端 | 作为被控端 | 声音、剪贴板与文件 |
| --- | --- | --- | --- | --- |
| **Windows 10 / 11 (x64 / x86)** | `v1.0.79` | 原生桌面客户端，4K60 多机快切 | DXGI 零拷贝、无人值守服务与 Parsec 虚拟屏（64 位） | 双向系统声、远程麦克风、流式不限大小文件互传 |
| **Windows 7 SP1 (x64 / x86)** | `2026.12.10` 兼容预览版 | 独立桌面客户端 | 已登录图形桌面共享 | 支持自动 / 空闲时更新检查 |
| **macOS 12.0+** | `v1.0.79` | 原生通用客户端（Apple / Intel），支持原生窗口全屏与无边框远控全屏 | ScreenCaptureKit + VideoToolbox 零拷贝，硬件分级选档 | 系统声回传（13+）、BlackHole 2ch 麦、流式不限大小文件 |
| **Linux（5 架构）** | `v1.0.79` | 本机浏览器直连（需支持 WebRTC H.264） | X11 与 Wayland 门户，支持「允许并记住」 | 双向纯文本剪贴板、可选系统声音回传 |
| **Android 10+** | `v0.3.0` | 控制另一台 Android 手机或电脑，支持附近发现和配对链接 | 默认只读，机主可授权手机或电脑操作 | 控制电脑时支持文字输入，手机共享仅传画面 |
| **HarmonyOS（API 26+）** | 手机版 `v0.1.1` 邀请测试 | 华为应用市场邀请测试，支持局域网与私有组网（Tailscale/EasyTier/IPv6）触控电脑 | 经机主授权共享手机屏幕，电脑端只读 | 手机共享当前仅传画面；已装 0.1.0 需先卸载再安装 0.1.1；平板与鸿蒙电脑待真机验证 |

---

## 近期版本亮点（v1.0 系列）

- **`v1.0.78` · Windows 剪贴板修复**
  - 修复 Windows 开机后尚未在本机复制过内容时，远控内按 Ctrl+V 提示「无法读取本机剪贴板」及被控机复制无法同步到主控的问题；修复主控剪贴板被短暂占用或含异常格式时拦截远控粘贴的问题，读取失败时改为直接粘贴被控电脑剪贴板。
- **`v1.0.76` · Windows 局域网网络出口**
  - Windows 新增局域网网络出口。选择已开启代理的主机后，即可切换系统代理，同步用户环境变量和 WinHTTP。支持登录后自动重连，机器级联动需管理员授权。改善浅色界面文字的可读性。 [使用指南](docs/network-relay.md)
  - 部分设备连续升级后可能仍在运行旧版，退出后可能无法重新打开。请先保存工作，避免强制结束正在使用的远控服务。
- **`v1.0.61` · Windows 多设备切换时的剪贴板修复**
  - 修复切换远程电脑后，粘贴时仍使用上一台电脑剪贴板内容的问题。在新电脑上用快捷键、右键菜单或应用内的复制按钮复制后，粘贴会使用新内容。如果没有重新复制，仍可直接粘贴上一台电脑复制的内容。
- **`v1.0.60` · Windows 局域网直连与无屏自动恢复**
  - 修复多网卡或代理环境下局域网直连识别不准的问题，改进无人值守服务升级流程和连接提示。64 位 Windows 10（1903 及以上）和 Windows 11 可按需开启无屏自动恢复。缺少虚拟显示驱动时，邻桌会从自有 CDN 下载并校验驱动安装包。
- **`v1.0.18` · 同局域网零障碍直连、4 MiB 大文本剪贴板与旧款 Intel Mac 流畅度优化**
  - 同物理局域网直连免配对直接连接 Windows 无人值守服务（含锁屏/无显示器状态）、免配对同步签名更新与一键拉取脱敏诊断日志；跨网段/组网仍保留配对链接保护。
  - 远控剪贴板升级至 4 MiB 自动分片传输，支持跨机直接复制粘贴大段日志与代码；Windows / macOS 本机诊断报告一键复制放宽至 8 MiB。
  - 优化 6/7 代及更早 Intel Mac 默认起步画质档位（1080p60 / Wi-Fi 6 Mbps），消除连上初期拥塞卡顿；修复 Windows 覆盖安装前托盘旧实例未自动退出、隐藏远控画面左侧常驻竖条（鼠标移至左边缘仍自动滑出）。
- **`v1.0.11` · Windows 升级后自动恢复被控**
  - 修复升级后被控意外暂停和无人值守服务启动失败的问题，改进已配对设备重连及解锁后的连接确认。
- **`v1.0.9` · Windows 无人值守支持机主确认本次连接**
  - 主控桌面端和 Windows 被控服务都更新后，若配对失效或从未配对，机主可在已解锁的桌面确认同一局域网内的连接申请。本次授权在锁屏时结束，已有有效配对的设备仍可直接连接。
- **`v1.0.8` · 无人值守服务一键直连优化与 Windows 启动自动开启被控**
  - 优化 Windows 无人值守系统服务（`LinzhuoService`）的直连体验：首次通过配对链接连接过一次后，主控端后续直接点击附近设备即可自动复用已保存的持久配对链接并适配最新局域网 IP 秒连；未配对设备直接点击时返回明确提示，不再误报「对方设备当前未接受连接」。
  - 修复 Windows 桌面端（未安装系统服务时）在版本更新重启或开机启动后默认停在未开启被控状态的问题：与 macOS 保持一致，只要用户未手动暂停，启动时即自动开启被控监听与局域网发现。
- **`v1.0.7` · 正式支持 Windows 10 32 位（x86）**
  - 新增 Windows 10 32 位（`x86`）正式版离线安装包与单文件绿色版，统一 Windows 联网安装器自动识别 Win10 32 位 / Win10 & Win11 64 位 / Win7 SP1（32/64 位）并下发对应版本。
  - 配套 32 位静态 FFmpeg 国内镜像源、独立 Ed25519 签名在线更新通道（`windows-386.json` / `windows-386-service.json`），并对仅支持 64 位的 Parsec 虚拟显示器驱动做自动屏蔽提示。
- **`v1.0.6` · 彻底修复 Windows 11 最大化后最小化再恢复整窗黑屏（含多屏与自动隐藏任务栏）**
  - 修复 `WM_NCCALCSIZE` 在最大化恢复阶段误用 `MonitorFromWindow` 查询已最小化坐标的问题：改为按目标矩形调用 `MonitorFromRect`，彻底消除多屏环境下副屏最大化恢复时客户端区域错位导致的整窗纯黑；在任务栏自动隐藏或无任务栏副屏（`work == monitor`）时自动缩进 `1px`，避免 Win11 DWM 误触发全屏 Direct Flip 导致合成表面丢失。
  - 主窗口补齐 `WS_CLIPCHILDREN | WS_CLIPSIBLINGS` 并抑制活跃期父窗口 `WM_ERASEBKGND` 误绘；将还原后的重绘升级为动画完成后的三阶段异步恢复（非重入 `SWP_FRAMECHANGED` + 持续 48ms 的跨帧 1px bounds 提交 + Blink 合成层刷新），防止同步抖动被 Chromium 合并为空操作，并改用标准 `WM_SYSCOMMAND / SC_MINIMIZE` 触发最小化。
- **`v1.0.5` · 修复 Windows 11 最大化后最小化再恢复整窗黑屏问题**
  - 修复 Windows 11 无边框窗口最大化后最小化到任务栏、一段时间后再恢复时整窗（含顶部菜单栏）黑屏的问题：接管 WebView2 窗口生命周期，最小化时不再将 WebView2 视图区域压缩为 `0×0`，改为正确切换 `ICoreWebView2Controller::PutIsVisible` 并保留有效尺寸；从最小化、托盘隐藏或系统休眠恢复时主动重绘并触发 DirectComposition 表面刷新，同时禁用 Chromium 原生窗口遮挡误判（`CalculateNativeWinOcclusion`）。
  - 新增 `ICoreWebView2::AddProcessFailed` 监听与自动恢复机制：当 GPU 进程重置或渲染进程异常退出时自动刷新合成表面或重载界面，并补充窗口生命周期与 WebView2 进程状态日志，便于后续排查。
- **`v1.0.4` · macOS 全屏流畅度与光标同步优化、独立原生窗口全屏**
  - 优化 macOS 主控进入无边框远控全屏的流畅度与鼠标体验：修复 `setStyleMask` 切换引发的瞬时失焦/丢光标追踪，补齐 `acceptsMouseMovedEvents`、光标矩形刷新、首帧鼠标位置同步与 `WKWebView` 不透明直出合成；进入全屏默认直接收起左侧侧边栏并在 macOS 视频上方停用实时 `backdrop-filter` 模糊；拆分输入捕获与本地光标隐藏，杜绝刚全屏丢鼠标。
  - 恢复 macOS 窗口左上角绿灯独立使用原生全屏空间，不再与邻桌无边框远控全屏强绑定，方便随时在 macOS 多空间与其他窗口间切换。
  - 收紧被控端对「主控端掉帧」的判定阈值（要求单窗口掉帧 ≥ 4 且掉帧率 ≥ 6%），避免偶发 VSync / 缩放掉 1 帧把 Apple Silicon 误降为 30fps / 720p。
- **`v1.0.3` · 左侧边缘磨砂侧边栏重构与 macOS 麦克风授权修复**
  - 远控控制栏由顶部整体重构为**左侧垂直居中悬浮磨砂侧边栏**：彻底避开 macOS 全屏顶部菜单栏抢占、远端标签页与右侧滚动条；鼠标移至左边缘自动丝滑滑出、移开自动收起，仅保留高频实用操作并按主控/被控系统动态隐藏无关项（如 `Ctrl+Alt+Del` 仅在远控 Windows 无人值守服务时显示，快捷键收纳至默认折叠的「快捷键速查」）。
  - 修复 macOS 首次弹窗授权麦克风时因 4 秒超时报错并中止刚授权音轨的问题：授权等待放宽至 30 秒、超时后若用户点击允许可自动接管开启，并按系统修正麦克风权限引导文案。
- **`v1.0.2` · 全量自定义快捷键与 macOS 全屏一体化**
  - 远控顶部悬浮工具栏在窗口与全屏模式下默认 **3 秒无操作自动隐藏**，鼠标移至画面顶部边缘自动唤出，并新增「固定工具栏」与「立即收起」按钮。
  - 按主控端操作系统（Windows / macOS / Linux）自动提供原生习惯快捷键，避免 macOS 上 `F11` 等系统键冲突；全部 **6 项远控快捷键**均可在「设置 → 键鼠与快捷」自由自定义、冲突检测与一键恢复默认。
  - macOS 远控画面点击窗口左上角绿色全屏按钮自动进入邻桌无边框远控全屏，消除原生全屏空间与远控画面重叠错位问题。
- **`v1.0.1` · 局域网一键全网同步更新与机主配对持久化**
  - 在「设置 → 更新与诊断」中支持同一物理局域网内一键同步更新本机与附近桌面设备（强制 Ed25519 公钥验签与 SHA-256 校验），升级重启后自动恢复连接。
  - 私有组网与跨网段支持已「允许并记住」或已配对的受控端；手动粘贴过的机主配对链接持久化保存（`owner-invites.json`，`0600` 权限）。
- **`v1.0.0` · 私有组网直连、流畅度闭环自适应与不限大小流式文件互传**
  - 新增网络范围设置（「全部私有网络」「仅当前局域网」「自定义网段」），支持多网卡与 IPv4/IPv6 同端口监听、10 年期稳定设备身份，以及 Tailscale / ZeroTier / EasyTier / VPN 组网自动发现与分层确认授权。
  - 新增 2.5K60 独立档位、macOS 按硬件性能自动分级选档、无重启 90kHz 实时帧率限流、主控解码帧率闭环自适应与 60 秒长 GOP + RTCP PLI 即时关键帧恢复。
  - 剪贴板文件升级为**流式批量互传（不限总大小）**，实时展示进度并自动保留至少 `512 MiB` 磁盘剩余空间；设置面板精简重构为四标签双栏布局，并修复跨系统中文输入法与标点符号（如 `?`）输入问题。

---

## 核心特性

### 1. 纯局域网与私有组网点对点直连
- **免账号不中转**：信令采用校验证书指纹的 TLS，画面、音频与键鼠输入均走 WebRTC P2P 直连，数据不经过任何第三方服务器。
- **三种网络范围与自动发现**：可在「设置 → 被控」切换「全部私有网络（推荐，含局域网、Tailscale / ZeroTier / EasyTier / VPN 与 `100.64.0.0/10`）」「仅当前局域网」或「自定义网段（最多 32 条 CIDR）」，变更即刻生效并同步至 Windows 无人值守服务。
- **多网卡与智能分层授权**：支持多网卡及 IPv4/IPv6 同端口监听，配对链接自动携带多候选地址；设备身份证书 10 年期持久化保存。同一物理局域网一键直连；通过私有组网或跨网段接入时，被控端弹出带链路标记的确认卡片，并全平台支持基于 Ed25519 客户端证书的「允许并记住」。

### 2. 最高 4K 60 帧硬件零拷贝与实时闭环自适应
- **Windows**：优先启用 DXGI `ddagrab` 配合 `NVENC` / `Quick Sync` / `AMF` 硬件零拷贝编码，必要时自动回退 `libx264`。
- **macOS**：macOS 12.3+ 原生采用 `ScreenCaptureKit` + `VideoToolbox` 零拷贝直推 H.264（macOS 12.0–12.2 自动降级 `avfoundation`），按 Mac 硬件性能自动分级选档并支持 90kHz 媒体时钟级无重启帧率限流。
- **持续流畅机制**：内置零缓冲 `playout-delay` RTP 扩展、Wi-Fi 突发流控、RTX 丢包重传、60 秒长 GOP 配合 RTCP PLI 即时恢复关键帧，以及主控端解码帧率闭环自适应；会话内可随时在线切换画质而不断开连接。

### 3. 沉浸式操作、多机无缝快切与全量自定义快捷键
- **左侧悬浮控制侧边栏**：取代传统顶部悬浮条，贴于画面左侧垂直居中边缘，彻底避开 macOS 全屏原生菜单栏、远端标题栏/标签页与右侧滚动条；平时仅留一条微弱磨砂拉手，鼠标移入左边缘自动丝滑滑出，移开自动收起（窗口模式支持图钉固定）。面板内按主控/被控系统精简呈现全屏、内联画质选择、远端声音、本机麦克风、多机切换与条件操作，常用快捷键收敛至默认折叠的「快捷键速查」。
- **多机同窗瞬切与后台省资源**：单窗口可同时连接多台电脑，按快捷键在窗口或全屏模式下瞬切目标；切入后台的被控端自动暂停视频采集，释放 GPU/CPU 与网络带宽。
- **三端原生习惯键与全量自定义**：按 Windows / macOS / Linux 自动匹配习惯快捷键，全部 6 项远控快捷键均可在「设置 → 键鼠与快捷」点击重绑并一键恢复默认；macOS 窗口左上角绿灯保持原生全屏空间，与软件无边框远控全屏（`Ctrl+Cmd+F`）互相独立，方便随时切换其他 Mac 窗口。
- **跨系统键鼠映射与中文输入法兼容**：默认按物理键位传送（Windows `Ctrl / Alt / Win` 对应 Ubuntu `Ctrl / Alt / Super` 和 Mac `Control / Option / Command`）；在「跨系统键鼠映射」中选择「快捷键习惯映射」后，Mac 的 `Command` 对应 Windows / Ubuntu 的 `Ctrl`，`Control` 对应 `Win / Super`。已修复跨系统中文输入法下 `Shift + /`（`?`）等符号键输入与 Shift 状态残留问题。

### 4. 双向语音驻留与流式不限大小文件互传
- **系统声回传与音轨驻留**：被控端系统声音自动回传主控端；多机切换时若上一台电脑正在发声，默认保留其声音输出并在右上角提供一键交接按钮。
- **远程麦克风输入**：主控端麦克风可作为被控端语音输入（自带防啸叫与本机静音保护）；被控端设置内支持一键安装 Windows VB-Cable 或 macOS BlackHole 2ch 虚拟声卡。
- **流式批量文件互传**：在远程画面内直接复制粘贴文本与多文件，支持不限总大小的流式批量互传与实时进度提示，落盘前自动校验目标目录剩余空间并保留至少 `512 MiB` 安全余量。

### 5. Windows 无人值守、无头虚拟屏与远程唤醒
- **仅允许本次连接**：如果之前从「附近设备」连接过，但没有当前有效的机主配对链接，双方使用支持本次确认的桌面版时，可在同一局域网内再次点击电脑。机主在本机已解锁的普通 Windows 桌面确认后，申请方可控制本次桌面。拒绝、超时或锁屏会结束申请，已建立的临时连接也会在锁屏时断开。临时授权不会保存为无人值守配对。
- **继续免确认连接**：在被控端「配对链接连接 → 本机配对链接」复制当前链接，仅在信任的主控端粘贴一次。已有有效配对的电脑仍可从附近设备直接连接。若使用另一账户、旧版客户端、跨网段或无法确认机主身份，请使用当前配对链接。
- **无人值守服务（`LinzhuoService`）**：在 Windows 设置中开启后，使用机主配对链接即可连接锁屏界面、操作 UAC 管理员窗口及退出 RDP 后直连控制台。若系统要求 `Ctrl+Alt+Del`，可点击远控顶部按钮或按对应快捷键发送（服务发送该组合键需 Windows 策略允许，详见[微软策略说明](https://learn.microsoft.com/zh-cn/windows/client-management/mdm/policy-csp-admx-winlogon#softwaresasgeneration)）。
- **虚拟显示器与网络唤醒**：无显示输出的 Windows 主机可选装微软 WHQL 签名的 Parsec 虚拟显示器（VDD，需 Windows 10 1903+ 或 Windows 11），连接时按主控端分辨率建屏、断开后卸载；离线设备支持 Wake-on-LAN 唤醒。

### 6. 四标签设置、全网签名同步更新与全网诊断
- **精简四标签设置**：设置面板整合为「通用 / 被控 / 键鼠与快捷 / 更新与诊断」四标签双栏结构，集中管理网络范围、已记住设备、权限状态、快捷键与诊断工具。
- **全网签名同步升级**：Windows 与 macOS 更新强制验证内置 Ed25519 官方公钥签名与 SHA-256 哈希；同一物理局域网内可一键同步更新本机与附近设备，升级重启后自动恢复远控连接；通过机主配对链接可汇总「全网诊断日志」。

---

## 默认快捷键与画质档位

### 远控快捷键（全部 6 项均可在「设置 → 键鼠与快捷」自定义）

| 操作 | Windows 默认 | macOS 默认 | Linux 默认 |
| --- | --- | --- | --- |
| 切换无边框远控全屏（保留 `Esc` 给远端） | `F11` | `Ctrl+Cmd+F` | `F11` / `Ctrl+Alt+F` |
| 释放当前远控键鼠焦点 | `F8` | `Ctrl+Cmd+Esc` | `F8` / `Ctrl+Alt+G` |
| 开关远程麦克风语音输入 | `Ctrl+Alt+M` | `Ctrl+Option+M` | `Ctrl+Alt+M` |
| 发送 `Ctrl+Alt+Del`（Windows 无人值守） | `Ctrl+Alt+End` | `Ctrl+Option+Delete` | `Ctrl+Alt+End` |
| 切换到上一台已连接主机 | `Ctrl+Alt+←` | `Ctrl+Cmd+←` | `Ctrl+Alt+[` |
| 切换到下一台已连接主机 | `Ctrl+Alt+→` | `Ctrl+Cmd+→` | `Ctrl+Alt+]` |

> 跨设备复制粘贴使用当前键位映射对应的复制/粘贴组合键（默认物理键位下：Mac 控 Win 用 `Ctrl+C/V`，Win 控 Mac 用 `Win+C/V`；切换「快捷键习惯映射」后两边均使用各自系统习惯键），桌面端支持文本与不限总大小的流式批量文件互传。

### 画质档位（会话内不断连在线切换）

| 预设 | 适用场景 | 分辨率上限 | 帧率上限 | 码率上限 |
| --- | --- | ---: | ---: | ---: |
| 自动（推荐） | 综合屏幕、GPU 与有线 / Wi-Fi 网络动态适配 | 自适应 | 60 fps | 动态自适应 |
| 原画优先 | 高清大屏与代码、设计细节优先 | 3840 × 2160 | 60 fps | 14 Mbps |
| 超清 2.5K | Retina / 2K 屏清晰度与 60fps 流畅兼得 | 2560 × 1600 | 60 fps | 12 Mbps |
| 高清流畅 | 日常办公与多机切换均衡 | 1920 × 1080 | 60 fps | 10 Mbps |
| 均衡 | 兼顾清晰度与较低带宽占用 | 1920 × 1080 | 30 fps | 5 Mbps |
| 流畅省资源 | 弱 Wi-Fi 或老旧设备省资源模式 | 1280 × 720 | 30 fps | 2.5 Mbps |

---

## 各平台安装与上手指南

### 1. Windows（10 / 11 x64 正式版与 Win7 SP1 兼容预览版）

Windows 10 / 11 x64 使用正式版，界面依赖 Microsoft Edge WebView2（可选的 Parsec 虚拟屏需 Win10 1903+ 或 Win11）。Windows 7 SP1 提供独立的 32 位与 64 位兼容预览版，自带界面与视频组件，支持在已登录桌面远控。Windows 8 / 8.1 暂无对应版本。

1. 在目标电脑运行 [Windows 联网安装器](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-windows-online-setup.exe)（自动识别系统版本和 32/64 位），或选用 [Windows 10 / 11 x64 绿色版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-windows-x64.exe)、[Windows 10 32 位（x86）绿色版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-windows-x86.exe)、[离线完整安装包](https://lz.zj-ai.cn/offline/)。
2. 两台电脑接入同一局域网（或同一私有组网）并打开「邻桌」。Windows 10 / 11 正式版首次运行若缺少 FFmpeg，会自动下载并校验约 39 MB 视频组件；组件就绪后即可纯内网离线使用。
3. 在被控机点击「开启被控」，在主控机的「附近设备」点选目标电脑即可连接；Windows 无人值守服务（`LinzhuoService`）使用机主分享的配对链接。

> **无人值守链接与 Win7 更新说明**：Windows 无人值守服务在局域网地址不变时，原配对链接重启后持续有效；如需撤销已分享的服务链接，可在设置中卸载并重装服务。Windows 7 SP1 兼容预览版（2026.12.10 及以上）自动检查同位数更新，并可在「帮助」中勾选「空闲时自动安装更新」。

### 2. macOS 通用版（macOS 12.0+，Apple 芯片 & Intel）

1. 下载 [macOS 通用 DMG 安装包](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-macos-universal.dmg)，将 `Linzhuo.app` 拖入「应用程序」。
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
| Ubuntu、Debian、Linux Mint、deepin、使用 APT 的银河麒麟、openKylin | `.deb`：`sudo apt install ./Linzhuo-1.0.79-linux-$(dpkg --print-architecture).deb`（Ubuntu 26.04 LTS 默认连带安装 Wayland 所需 GStreamer / PipeWire / `libei1` 推荐依赖；仅当主控可加 `--no-install-recommends`） |
| 统信 UOS V20 专业版 1070（x86-64） | 推荐 [amd64 便携包](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.79-linux-amd64.tar.gz)（系统默认签名策略会拦截第三方 DEB），解压后以普通用户运行 `./linzhuo` |
| Fedora、RHEL、Rocky Linux、AlmaLinux、openEuler、使用 RPM 的麒麟 | `.rpm`：`sudo dnf install ./Linzhuo-1.0.79-linux-amd64.rpm`（openSUSE 可用 `zypper install`） |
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

### 4. Android 手机（v0.3.0）

适用于 Android 10（API 29）及以上手机，通用 APK 包含 ARM64 / ARMv7 / x86-64 / x86。系统 WebView 需支持 WebRTC 与 H.264，无需账号或 USB 调试。

- [官方镜像下载 APK（v0.3.0）](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.3.0.apk?build=5525507758fd) · [GitHub 备用下载](https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.3.0/Linzhuo-android-0.3.0.apk) · [SHA-256 校验文件](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.3.0.apk.sha256)
- **手机控手机**。两台 Android 手机都升级至 v0.3.0，连入同一 Wi-Fi。被控手机默认仅观看。如需操作，先勾选「允许对方操作这台手机」，启用「邻桌远程操作」无障碍服务，再点「开启共享」并共享整个屏幕。主控手机从「附近设备」发起连接，机主核对设备后确认。
- **触控与导航**。点按、长按或单指滑动，抬手后执行。底栏的「返回」「桌面」「最近任务」控制对方手机。双指默认缩放本机画面，打开「双指控对方」后即可在对方手机上缩放。
- **共享权限**。电脑也能从「附近设备」请求观看或操作手机。机主可点「改为仅观看」收回操作权限。持有配对链接的设备可直接连接，请只将链接发给信任的人。停止共享或熄屏后链接失效。
- **手机控电脑**。从「附近设备」选择电脑或粘贴配对链接。控制 Windows 时可切换直触与触控板，使用右键、滚动、键盘和文字输入。通过附近设备连接后，意外断线时最多自动重试 3 次。
- 详细使用说明、权限提示与构建方法见 [Android 使用说明](https://github.com/manibookmark/linzhuo-remote/blob/android-v0.3.0/android/README.md)。

### 5. HarmonyOS 鸿蒙（手机版 v0.1.1 邀请测试）

- **华为应用市场邀请测试**：面向 HarmonyOS API 26 及以上的鸿蒙手机，北京时间 2026 年 12 月 30 日更新至 `v0.1.1`（限 30 人，2027 年 1 月 7 日 10:54 截止加入，1 月 28 日结束测试）。支持 Windows 无人值守服务本机弹窗确认与临时桌面委派、真实拒绝原因透传、会话内记住手动配对链接，以及 Tailscale/EasyTier（`100.64.0.0/10`）、私有 IPv6 与组网主机名配对。因本版更换了发布签名，已安装 `0.1.0` 的手机需先卸载旧版再安装 `0.1.1`。在鸿蒙手机浏览器打开 [官网鸿蒙下载区](https://lz.zj-ai.cn/#harmony) 点击「加入鸿蒙邀请试用」即可按指引在华为应用市场安装。
- **当前实测与形态进展**：
  - **鸿蒙手机**：已在 HUAWEI Pura X（HarmonyOS 7.0.0.111）同一 Wi-Fi 下完成广播发现 Windows 电脑、解码 2560 × 1440 H.264 画面与触屏操作实测（无需 USB 转发）；反向 796 × 1280 只读屏幕共享已由 Windows 测试接收器解码，Windows 邻桌主控界面的完整接入待复测。
  - **鸿蒙平板与鸿蒙电脑（`2in1`）**：通用构建已覆盖平板与 `2in1` 电脑目标（`2in1` 保持桌面键鼠体验），实机仍待验证；鸿蒙电脑接受远程键鼠需 `pc` 专用构建与华为受限权限 `ohos.permission.CONTROL_DEVICE`。暂未提供公开 HAP 离线下载。

---

## 命令行模式

除桌面图形客户端外，也提供无界面命令行工具（默认监听 TCP/UDP `48731`，可通过 `--listen` 指定地址与端口）：

```bash
# 被控端（终端会输出配对链接，停止本次共享后失效）
lanremote host

# 主控端（在本机浏览器打开终端提示的 127.0.0.1 地址并粘贴配对链接）
lanremote view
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
  .\scripts\build-windows.ps1 -Version 1.0.79 -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version 1.0.79 -PackageDir dist -OutputDirectory dist
  ```
- **构建 macOS 通用版**：
  - 使用 Apple Developer ID Application 证书：
    ```bash
    MACOS_TEAM_ID=YOURTEAMID VERSION=1.0.79 bash scripts/build-macos.sh
    ```
  - 本机临时签名开发构建（产物输出至 `dist/local-macos/`）：
    ```bash
    MACOS_ADHOC_BUILD=1 bash scripts/build-macos.sh
    ```
  - 使用项目固定代码签名证书（官方 GitHub Actions 默认 `signing_mode=project`，配置变量 `MACOS_PROJECT_CERT_SHA1` 与密钥 `MACOS_PROJECT_P12_BASE64`、`MACOS_PROJECT_P12_PASSWORD`，并传入 Ed25519 更新公钥 `public_key`）。本机验证跨版本保留授权：
    ```bash
    export MACOS_SIGNING_MODE=project MACOS_PROJECT_CERT_SHA1=你的证书指纹
    VERSION=1.0.3 bash scripts/build-macos.sh
    VERSION=1.0.79 bash scripts/build-macos.sh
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
