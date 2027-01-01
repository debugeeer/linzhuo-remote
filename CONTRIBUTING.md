# Contributing / 参与贡献

## English

Bug reports, fixes and translations are welcome. For a larger change, please open an issue first so we can agree on the approach.

1. Follow [Building from source](docs/building.md) to set up your machine.
2. Keep each pull request to one change, and describe how you tested it and on which systems.
3. Run the checks below before opening the pull request.

```bash
go vet ./cmd/... ./internal/...
go test ./cmd/... ./internal/...
```

When reporting a bug, include the version and operating system of both devices. Remove pairing links, access codes and private addresses from logs. For vulnerabilities, see [SECURITY.md](SECURITY.md).

Website screenshots come from the real interface with demo devices. After a visible UI change, run `python scripts/website-screenshots.py` to update them (needs Playwright and Pillow).

## 简体中文

欢迎反馈问题、提交修复和改进翻译。改动较大时，请先开 issue 商量做法。

1. 按[从源码构建](docs/building.zh.md)准备环境。
2. 每个 PR 只做一件事，并写明怎么测试、在哪些系统上测过。
3. 提交前运行上面的两条检查命令。

反馈问题时请写明两台设备的版本和系统，并删掉日志里的配对链接、访问码和内网地址。安全漏洞请看 [SECURITY.md](SECURITY.md)。

官网截图由真实界面加演示设备生成。界面有明显变化后，运行 `python scripts/website-screenshots.py` 更新截图（需要 Playwright 和 Pillow）。

By contributing, you agree that your work is released under the [MIT License](LICENSE).
