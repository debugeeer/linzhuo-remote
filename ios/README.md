# 邻桌 iOS / iPadOS 版（主控端）

邻桌 iOS 版面向 **iOS 15.0 及以上**的 iPhone 和 iPad，用于通过局域网或私有组网（Tailscale / WireGuard）直连并高画质操控 Windows、macOS 和 Linux 电脑。

- **界面与交互**：内嵌本机回环 `127.0.0.1` 安全上下文与 `WKWebView`，复用邻桌移动端触控界面（直触/触控板切换、双指缩放、快捷键抽屉、中文剪贴板输入、横竖屏切换、Windows 声音回传与后台静音开关绕过）。
- **信令与安全**：原生 Swift `Network.framework` 实现 **TLS 1.3 + SHA-256 证书指纹固定校验**，完整支持 RFC1918 局域网、`100.64.0.0/10`（Tailscale）、IPv6 ULA（`fc00::/7`）与私有组网域名解析（如 MagicDNS），并支持「使用其他地址」覆盖连接目标。
- **附近设备发现**：支持监听 UDP `48732` 局域网发现广播（巨魔版直接内置 `com.apple.developer.networking.multicast` 权限；未获多播权限的普通自签环境会自动提示改用配对链接，不阻塞连接）。
- **远程联调诊断**：首页内置「复制诊断日志」按钮，一键汇总本机私网接口、原生 TLS 信令与 WebRTC 状态日志，并自动脱敏配对 `token`。

## 获取与安装 `.ipa`

通过 GitHub Actions 工作流 **Build iOS IPA**（`.github/workflows/build-ios.yml`）在云端 `macos-15` 自动运行单元测试并打包，无需本地 Mac 或付费苹果账号，每次构建产出两个安装包：

1. **`Linzhuo-<版本>-ios-trollstore.ipa`（巨魔商店永久安装，推荐）**
   - 适用于已安装 **TrollStore（iOS 14.0–16.6.1、16.7 RC、17.0）** 的设备。
   - 将 `.ipa` 传到手机，在「文件」中共享到 TrollStore 点安装即可**永久有效、永不过期**，且默认带局域网自动发现权限。
2. **`Linzhuo-<版本>-ios-sideload.ipa`（Sideloadly / AltStore 自签）**
   - 适用于 iOS 17.0.1+ / iOS 18+ 未装巨魔的设备。
   - 在电脑使用 Sideloadly 或 AltStore 用普通 Apple ID 签名安装（7 天续签一次），或交给有付费开发者账号的协作者重签发 TestFlight / App Store。

## 远程联调测试步骤（跨网 Tailscale 推荐）

1. **建立私有组网**：在 Windows 被控电脑和远程 iPhone / iPad 上安装 **Tailscale**（或 WireGuard），接入同一私有组网（可用 Tailscale Node Sharing 只共享测试电脑）。
2. **Windows 开启被控**：
   - 打开 Windows 邻桌，确认被控网络范围为默认的「局域网与私有组网」（`private`）；
   - 点击「开启被控」，确认 Windows 防火墙放行配对链接端口（默认 `48731` 的 TCP 与 UDP）；
   - 在「本机配对链接」中选择 Tailscale `100.x.y.z` 对应的 `lanremote://...` 链接并复制发给远程测试者。
3. **iOS 粘贴连接**：
   - 远程测试者打开邻桌 iOS，将 `lanremote://...` 粘贴到「使用配对链接连接」（或直接点击 `lanremote://` 链接唤起邻桌预填），点击「连接」。
   - 如需改用 MagicDNS 主机名或其他私有 IP，可展开「使用其他地址」填写 `host:port`。
4. **排查问题**：若连接超时、黑屏或断流，请对方直接点击首页的 **「复制诊断日志」** 粘贴发回（已自动隐藏配对密钥）。

## 本地 macOS 构建（可选）

需要 macOS、Xcode 16+、`xcodegen` 与 `ldid`：

```bash
brew install xcodegen ldid
VERSION=0.1.0 bash scripts/build-ios.sh
```

在 Windows 上可先验证前端资源打包与 JS 桥接单测：

```powershell
.\scripts\prepare-ios.ps1
node --test ios/web-tests/*.test.mjs
```
