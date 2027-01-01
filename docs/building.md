# Building from source

[Back to README](../README.md) · [简体中文](building.zh.md) · [Contributing](../CONTRIBUTING.md)

You need Go 1.25 or newer.

```bash
go test ./...
go build ./cmd/lanremote
```

- **Windows build & installer** (PowerShell + [Inno Setup 6.7.4](https://jrsoftware.org/inno-setup/downloads)):
  ```powershell
  .\scripts\build-windows.ps1 -Version X.Y.Z -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version X.Y.Z -PackageDir dist -OutputDirectory dist
  ```
- **macOS universal build**: `MACOS_ADHOC_BUILD=1 bash scripts/build-macos.sh` (local dev) or pass `MACOS_TEAM_ID` / `MACOS_PROJECT_CERT_SHA1` for signed releases.
- **Linux packages**: `bash scripts/build-linux.sh --native` (with `nFPM` installed for `.deb` & `.rpm`).
- **Static website**: `.\website\build.ps1` (requires Python `fonttools`, `brotli`, `Pillow`).
