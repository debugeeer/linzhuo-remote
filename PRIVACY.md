# Privacy Policy / 隐私说明

[English](#english) · [简体中文](#chinese)

---

<a id="english"></a>

## English

**Linzhuo (邻桌)** is designed to operate peer-to-peer on your local area network (LAN) or private mesh network without user accounts, central relay servers, or background telemetry.

### 1. Zero Telemetry & Zero Cloud Relay
- Linzhuo **does not collect, log, or transmit** usage analytics, crash telemetry, device inventories, account credentials, screen frames, audio streams, keystrokes, clipboard contents, or transferred files to any Linzhuo server or third-party analytics service.
- All remote desktop signaling (TLS 1.3 with SHA-256 certificate fingerprint verification) and media/input/clipboard traffic (WebRTC DTLS/SRTP) travel **directly between the devices you choose to connect** on your LAN or private VPN/mesh network.

### 2. Local Storage Only
- Device aliases, groups, remembered controller fingerprints, shortcut customizations, UI theme/language preferences, and local diagnostic logs are stored strictly on your local device.
- Diagnostic logs are never uploaded automatically; you can inspect, copy, or export sanitized logs manually if you choose to report an issue.

### 3. Explicit / On-Demand Network Requests
Linzhuo contacts external endpoints **only** for the following user-initiated or clearly disclosed runtime operations:

1. **Software Update Checks & Downloads**: Fetches Ed25519-signed update manifests and verified installers from the official Linzhuo distribution mirror (`https://yl.zj-ai.cn/linzhuo/`) or GitHub Releases (`https://github.com/manibookmark/linzhuo-remote/releases`). On air-gapped networks, offline complete installers require no internet access.
2. **First-Run FFmpeg Runtime (Windows / macOS when absent)**: If a compatible FFmpeg binary is not already present, Linzhuo downloads and SHA-256 verifies a lightweight FFmpeg runtime from `https://yl.zj-ai.cn/linzhuo/runtime/`. Once cached, Linzhuo works completely offline.
3. **Optional Virtual Drivers (User-Triggered Only)**: When you explicitly click to install headless virtual display or remote microphone support, Linzhuo downloads and SHA-256 verifies the corresponding third-party driver package (Microsoft WHQL-signed Parsec VDD on Windows, VB-Cable on Windows, or BlackHole 2ch on macOS) from the official mirror with upstream fallback.
4. **Optional LAN Network Exit Verification**: If you explicitly use **Settings → Network Exit** and click **Check Connection** / **Switch Exit** / **Verify Exit**, Linzhuo opens an HTTPS check to `https://www.example.com:443` through the LAN proxy host you configured in order to verify proxy reachability and TLS certificate validity.

### 4. Contact
If you have privacy or security questions, please open an issue at https://github.com/manibookmark/linzhuo-remote/issues.

---

<a id="chinese"></a>

## 简体中文

**邻桌 Linzhuo** 专注局域网与私有组网的点对点直连远控，不设账号体系、不部署云端中转服务器，也不采集后台遥测数据。

### 1. 无遥测、无云端中转
- 邻桌**不会收集或上传**任何使用行为统计、崩溃遥测、设备列表、账号信息、桌面画面、音频流、键鼠输入、剪贴板内容或传输文件到任何官方或第三方服务器。
- 所有远控信令（TLS 1.3 + SHA-256 证书指纹校验）与音视频/键鼠/剪贴板数据（WebRTC DTLS/SRTP）均仅在你主动连接的局域网或私有组网设备之间**点对点直传**。

### 2. 纯本地存储
- 设备备注、分组、已记住的信任设备指纹、自定义快捷键、界面主题与语言偏好以及本地诊断日志均仅保存在本机。
- 诊断日志不会自动上报；仅当你主动打开日志弹窗复制或导出脱敏报告反馈问题时才由你自行分享。

### 3. 明确且按需发起的联网行为
除你建立的局域网/私有组网直连外，邻桌仅在以下明确场景访问外部地址：

1. **检查与下载官方签名更新**：从官方高速镜像（`https://yl.zj-ai.cn/linzhuo/`）或 GitHub Releases 拉取经 Ed25519 签名的更新清单与安装包。纯内网环境可使用离线完整安装包，无需联网。
2. **首次缺省视频组件下载（Windows / macOS）**：本机缺少兼容的 FFmpeg 时，自动从 `https://yl.zj-ai.cn/linzhuo/runtime/` 下载并校验 SHA-256 轻量视频组件；就绪后即可纯离线局域网使用。
3. **可选虚拟驱动安装（仅用户手动触发）**：当你主动选择安装无头虚拟屏或远程语音驱动时，从官方镜像（带上游回退）下载并校验对应驱动（Windows Parsec VDD / VB-Cable、macOS BlackHole 2ch）。
4. **可选「网络出口」连通性验证**：当你主动在「设置 → 网络出口」点击「检查连接」「切换出口」或「验证出口」时，邻桌会通过你指定的局域网代理连接 `https://www.example.com:443` 验证代理连通性与 HTTPS 证书有效性。

### 4. 联系方式
如有隐私或安全疑问，请在 https://github.com/manibookmark/linzhuo-remote/issues 提交反馈。
