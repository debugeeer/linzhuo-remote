# 邻桌桌面版发布

进入 [发布邻桌正式版](https://github.com/manibookmark/linzhuo-remote/actions/workflows/desktop-release.yml)，选择 main，输入高于当前正式版的 X.Y.Z，可填写纯文本更新说明。勾选「正式发布」后运行。默认演练只做构建、测试、签名和校验，签名结果留在临时运行机，结束后销毁。

- Windows、macOS 和 Linux 从同一个提交构建。macOS 首选 Intel，主运行机未开始执行时才尝试备用机。已开始的测试失败需要调查。
- 仓库使用原有 MACOS_PROJECT_P12_BASE64、MACOS_PROJECT_P12_PASSWORD 和 MACOS_PROJECT_CERT_SHA1。仅 main 分支可使用 desktop-release 环境中的 DESKTOP_UPDATE_KEY。更新公钥须与已安装客户端和 APT 校验程序一致。
- 正式发布前确认 main 没有移动，并逐一核对 GitHub 草稿中的 24 个文件。22 个桌面包、SHA256SUMS.txt 和带签名的 desktop-release.json 必须全部存在。失败草稿留待核查，不自动覆盖同名标签。
- GitHub 正式版先上线。国内源站每五分钟拉取一次，验签、核对哈希后切换官网、镜像和五个更新通道，随后由现有 APT 服务刷新索引。发布任务检查公网结果，成功后再向 main 提交版本号、下载地址和更新说明。发布标签始终指向实际构建的源提交。
- 如果公网检查超时，先核对 GitHub 最新版和源站日志。已发布版本不可重复构建覆盖。若仅记录版本步骤因 main 前移而失败，在最新 main 上用相同的 VERSION 和 NOTES 运行 python3 scripts/release/release.py render，检查差异后合入。
- Win7 继续采用 scripts/windows-online/build.ps1 中单独固定的包和哈希。Android 同样独立发布。

## 国内源站

使用 Python 3.11 以上、cryptography、curl 和 systemd。部署前运行 python3 test_sync.py。将 common.py 和 sync.py 安装至 /usr/local/libexec/linzhuo-desktop/，两个同名服务与计时器文件安装至 /etc/systemd/system/。执行 systemctl daemon-reload 和 systemctl enable --now linzhuo-desktop-sync.timer。更新同步脚本需独立审查安装，源站不会执行发布包中的代码。

查看 journalctl -u linzhuo-desktop-sync.service 和 journalctl -u linzhuo-apt-refresh.service。可运行 systemctl start linzhuo-desktop-sync.service 立即重试。源站剩余空间低于 1750 MiB 时停止新版本部署，保留旧包和备份。

紧急恢复当前版本切换前的官网、镜像主页、校验清单和桌面更新通道时，执行 python3 /usr/local/libexec/linzhuo-desktop/sync.py restore X.Y.Z，参数为要撤回的当前版本。恢复后 /srv/linzhuo-publish/paused 会阻止再次同步。核对 GitHub 最新正式版并处置独立的 APT 快照后再解除暂停。恢复不会删除 GitHub 正式版、回退 APT 或降级已经安装的客户端。
