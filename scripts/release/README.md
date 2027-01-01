# 邻桌桌面版发布

进入 [发布邻桌正式版](https://github.com/manibookmark/linzhuo-remote/actions/workflows/desktop-release.yml)，选择 main，输入高于当前正式版的 X.Y.Z，可填写纯文本更新说明。勾选「正式发布」后运行。默认演练只做构建、测试、签名和校验，签名结果留在临时运行机，结束后销毁。

- Windows、macOS 和 Linux 从同一个提交构建。macOS 首选 Intel，主运行机未开始执行时才尝试备用机。已开始的测试失败需要调查。
- 仓库使用原有 MACOS_PROJECT_P12_BASE64、MACOS_PROJECT_P12_PASSWORD 和 MACOS_PROJECT_CERT_SHA1。仅 main 分支可使用 desktop-release 环境中的 DESKTOP_UPDATE_KEY。更新公钥须与已安装客户端和 APT 校验程序一致。
- 正式发布前确认 main 没有移动，并逐一核对 GitHub 草稿中的 24 个文件。22 个桌面包、SHA256SUMS.txt 和带签名的 desktop-release.json 必须全部存在。失败草稿留待核查，不自动覆盖同名标签。
- GitHub 正式版先上线。国内源站每五分钟拉取一次，验签、核对哈希后切换官网、镜像和五个更新通道，随后由现有 APT 服务刷新索引。发布任务检查公网结果，成功后再向 main 提交版本号、下载地址和更新说明。发布标签始终指向实际构建的源提交。
- 如果公网检查超时，先核对 GitHub 最新版和源站日志。已发布版本不可重复构建覆盖。若仅记录版本步骤因 main 前移而失败，在最新 main 上用相同的 VERSION 和 NOTES 运行 python3 scripts/release/release.py render，检查差异后合入。
- Win7 继续采用 scripts/windows-online/build.ps1 中单独固定的包和哈希。Android 同样独立发布。

## 国内官网

lz.zj-ai.cn 与 GitHub Pages 的中文版共用 website/zh/。website/build.ps1 的 ChinaOutput 会把中文页放到站点根目录，并改写资源地址，发布任务把这份结果放进签名目录。

截图、视频封面和视频不在签名目录内，由镜像提供，地址为 https://yl.zj-ai.cn/linzhuo/site/，对应源站目录 /srv/linzhuo/site/。新增或更换这些文件时，需先手动上传。发布前检查会逐个确认文件可以访问，缺少时停止发布。

## 国内源站

使用 Python 3.11 以上、cryptography、curl 和 systemd。部署前运行 python3 test_sync.py。将 common.py 和 sync.py 安装至 /usr/local/libexec/linzhuo-desktop/，两个同名服务与计时器文件安装至 /etc/systemd/system/。执行 systemctl daemon-reload 和 systemctl enable --now linzhuo-desktop-sync.timer。更新同步脚本需独立审查安装，源站不会执行发布包中的代码。

查看 journalctl -u linzhuo-desktop-sync.service 和 journalctl -u linzhuo-apt-refresh.service。可运行 systemctl start linzhuo-desktop-sync.service 立即重试。源站剩余空间低于 1750 MiB 时停止新版本部署，保留旧包和备份。

紧急恢复当前版本切换前的官网、镜像主页、校验清单和桌面更新通道时，执行 python3 /usr/local/libexec/linzhuo-desktop/sync.py restore X.Y.Z，参数为要撤回的当前版本。恢复后 /srv/linzhuo-publish/paused 会阻止再次同步。核对 GitHub 最新正式版并处置独立的 APT 快照后再解除暂停。恢复不会删除 GitHub 正式版、回退 APT 或降级已经安装的客户端。

## 旧版下载与离线归档

常规桌面版在国内保留最近三个版本。历史安装包以 GitHub Release 为长期副本。签名更新清单、Windows 7、Android、运行组件、离线归档和 APT 仓库各自独立管理。带版本号的桌面安装包和 APT pool 使用一年缓存，更新清单禁止缓存。

在源站部署 history.py 和 retain.py 到同步脚本所在目录，创建 root 管理的 /var/lib/linzhuo-history 目录，权限 0755。安装 linzhuo-history.socket、linzhuo-history.service、linzhuo-retain.service 和 linzhuo-retain.timer，运行 systemctl daemon-reload、systemctl enable --now linzhuo-history.socket。将 history-nginx.conf 的两个 location 用于替换原有的 /linzhuo/downloads/ 前缀规则，保留校验清单和联网脚本等精确匹配规则。执行 nginx -t 后再重载。

首次运行 python3 retain.py register 只登记通过公开发布状态、文件大小和 SHA-256 核对的历史版本。先验证回源和 Range 请求，再执行 systemctl start linzhuo-retain.service 和 systemctl enable --now linzhuo-retain.timer。每天按源站时间 04:30 复核。文件目录保存在 /var/lib/linzhuo-history/catalog.json，恢复服务时需保留此文件。暂停同步标记也会阻止进一步清理。

用户访问已登记旧包时，按 GitHub 资产编号取回内容并验证哈希，最多并行取回三个文件。临时缓存上限为 512 MiB，启动和写入时淘汰超过七天未使用的缓存。取回超过 22 秒或失败时临时跳转到对应 GitHub 下载地址。

离线安装包及配套源码存放于 [独立离线归档](https://github.com/manibookmark/linzhuo-remote/releases/tag/offline-0.9.5-r1)。归档不可标记为 Latest。运行 python3 offline_redirects.py 生成旧地址精确跳转规则，加入下载站点并验证后重载。offline-095.json 记录原站路径和哈希。Windows 7 当前兼容版校验值另见归档中的 Win7-SHA256SUMS.txt。不要删除联网安装器与自动更新仍依赖的国内共享文件。
