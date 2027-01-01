# 从源码构建

[返回首页](../README_ZH.md) · [English](building.md) · [参与贡献](../CONTRIBUTING.md)

需要 Go 1.25 或更高版本。

```bash
go test ./...
go build ./cmd/lanremote
```

- **构建 Windows 桌面版与安装包**（需 PowerShell 与 [Inno Setup](https://jrsoftware.org/inno-setup/downloads)）：
  ```powershell
  .\scripts\build-windows.ps1 -Version X.Y.Z -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version X.Y.Z -PackageDir dist -OutputDirectory dist
  ```
- **构建 macOS 通用版**：
  - 使用 Apple Developer ID Application 证书：
    ```bash
    MACOS_TEAM_ID=YOURTEAMID VERSION=X.Y.Z bash scripts/build-macos.sh
    ```
  - 本机临时签名开发构建（产物输出至 `dist/local-macos/`）：
    ```bash
    MACOS_ADHOC_BUILD=1 bash scripts/build-macos.sh
    ```
  - 使用项目固定代码签名证书（官方 GitHub Actions 默认 `signing_mode=project`，配置变量 `MACOS_PROJECT_CERT_SHA1` 与密钥 `MACOS_PROJECT_P12_BASE64`、`MACOS_PROJECT_P12_PASSWORD`，并传入 Ed25519 更新公钥 `public_key`）。本机验证跨版本保留授权：
    ```bash
    export MACOS_SIGNING_MODE=project MACOS_PROJECT_CERT_SHA1=你的证书指纹
    VERSION=1.0.3 bash scripts/build-macos.sh
    VERSION=X.Y.Z bash scripts/build-macos.sh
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
