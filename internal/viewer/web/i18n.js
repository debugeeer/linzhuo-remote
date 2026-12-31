export const LANG_STORAGE_KEY = "linzhuo.lang.v1";

const DEFAULT_TITLE_ZH = "邻桌 Linzhuo · 局域网远控";
const DEFAULT_TITLE_EN = "Linzhuo · LAN Remote Desktop";

export const ZH_TO_EN = Object.freeze({
  // Title & topbar
  "邻桌 Linzhuo · 局域网远控": "Linzhuo · LAN Remote Desktop",
  "已连接的电脑": "Connected computers",
  "远控声音": "Remote audio",
  "远端声音": "Remote Audio",
  "声音": "Audio",
  "本机麦克风": "Local Mic",
  "麦克风": "Mic",
  "发现新版本": "Update available",
  "有新版本": "Update available",
  "新版本": "New version",
  "发送文件给主控": "Send files to controller",
  "选择发送给主控的文件": "Choose files to send to controller",
  "本机日志": "Local Logs",
  "设置与更新": "Settings & Updates",
  "窗口控制": "Window controls",
  "最小化": "Minimize",
  "最大化或还原": "Maximize or restore",
  "最小化到托盘": "Minimize to tray",

  // Local status bar & quality picker
  "本机": "This PC",
  "编辑本机设备名称": "Edit device name",
  "本机设备名称": "Device Name",
  "留空恢复默认电脑名": "Leave blank to restore default name",
  "保存": "Save",
  "保存中…": "Saving…",
  "取消": "Cancel",
  "正在启动": "Starting",
  "开启中…": "Starting…",
  "开启被控": "Start Sharing",
  "暂停被控": "Stop Sharing",
  "取消开启": "Cancel",
  "可接收连接": "Ready for connections",
  "已运行 · 需机主确认": "Sharing · Approval required",
  "已暂停": "Paused",
  "画质": "Quality",
  "自动": "Auto",
  "自动（推荐）": "Auto (Recommended)",
  "按网络与性能动态适配": "Adapts to network & hardware",
  "原画优先 · 4K60": "Original · 4K60",
  "原画优先": "Original Quality",
  "原画": "4K",
  "超清流畅 · 2.5K60": "Ultra HD · 2.5K60",
  "超清 2.5K": "Ultra 2.5K",
  "高清流畅 · 1080p60": "HD Smooth · 1080p60",
  "高清流畅": "HD Smooth",
  "高刷 120 FPS": "High Refresh · 120 FPS",
  "1080p · 120fps · 20 Mbps（有线局域网）": "1080p · 120fps · 20 Mbps (Wired LAN)",
  "120·稳帧": "120 · Stabilized",
  "当前被控端不支持 120 FPS 硬件高刷": "This host does not support 120 FPS hardware high-refresh",
  "均衡 · 1080p30": "Balanced · 1080p30",
  "均衡": "Balanced",
  "流畅省资源 · 720p30": "Saver · 720p30",
  "流畅省资源": "Saver",
  "省流": "Saver",

  // macOS permissions banner & settings
  "macOS 权限引导": "macOS permission guide",
  "仅被控时需要 macOS 权限": "macOS permissions are only needed when sharing this Mac",
  "仅当主控，暂不授权": "Controller only, skip for now",
  "主控其他电脑无需授权；点击按钮弹出系统提示，在弹窗中点「打开系统偏好设置」勾选即可。": "Controlling other computers needs no permissions. Click a button below to open System Settings and enable Linzhuo.",
  "授权「屏幕录制」": "Grant Screen Recording",
  "授权「辅助功能」": "Grant Accessibility",
  "立即重启邻桌生效": "Restart Linzhuo Now",
  "已勾选仍未生效？重置并重启": "Enabled but not working? Reset & Restart",
  "macOS 被控权限": "macOS Host Permissions",
  "检测中…": "Checking…",
  "检测中": "Checking",
  "仅被控时需要勾选「屏幕录制」与「辅助功能」，主控其他电脑无需授权。": "Screen Recording and Accessibility are only needed when other devices control this Mac.",
  "屏幕录制": "Screen Recording",
  "共享画面与系统声音": "Share screen and system audio",
  "辅助功能": "Accessibility",
  "接收远端键鼠控制": "Receive remote keyboard & mouse input",
  "弹出系统授权": "Request Permission",
  "已全部授权": "All granted",
  "已授权": "Granted",
  "已勾选 · 待重启": "Enabled · Restart needed",
  "未授权": "Not granted",
  "屏幕录制已勾选，重启邻桌后生效": "Screen Recording enabled — restart Linzhuo to apply",
  "屏幕录制待重启生效，另需授予「辅助功能」": "Restart for Screen Recording and also grant Accessibility",

  // Nearby & offline devices & library
  "附近设备": "Nearby Devices",
  "可连接的电脑": "Available computers",
  "正在查找附近设备…": "Searching for nearby devices…",
  "在同一局域网的另一台电脑打开邻桌 Linzhuo 即可自动发现。": "Open Linzhuo on another device on the same LAN to discover it automatically.",
  "FFmpeg 下载进度": "FFmpeg download progress",
  "使用配对链接": "Use Pairing Link",
  "离线设备": "Offline Devices",
  "曾发现过的电脑，可一键远程开机": "Previously seen computers — wake over LAN in one click",
  "可唤醒的离线电脑": "Wakeable offline computers",
  "手动连接": "Manual Connect",
  "复制本机链接": "Copy Local Link",
  "已复制本机链接": "Local pairing link copied",
  "检查更新": "Check Updates",
  "连接": "Connect",
  "切换": "Switch",
  "切换到此设备": "Switch to this device",
  "已连接": "Connected",
  "在线": "Online",
  "离线": "Offline",
  "待命": "Standby",
  "已发现": "Discovered",
  "已存配对": "Saved pairing",
  "组网": "Mesh",
  "私有组网": "Private Mesh",
  "有线": "Wired",
  "唤醒开机": "Wake",
  "收藏": "Favorite",
  "已收藏": "Favorited",
  "取消收藏": "Unfavorite",
  "置顶": "Pin",
  "已置顶": "Pinned",
  "取消置顶": "Unpin",
  "隐藏": "Hide",
  "取消隐藏": "Unhide",
  "恢复整组": "Restore Group",
  "全部分组": "All Groups",
  "无分组": "Ungrouped",
  "展开分组 ▾": "Expand group ▾",
  "收起分组 ▴": "Collapse group ▴",
  "搜索设备": "Search devices",
  "搜索设备、备注或 IP": "Search name, alias, or IP",
  "搜索名称、备注或 IP": "Search name, alias, or IP",
  "搜索附近设备": "Search nearby devices",
  "清除": "Clear",
  "没有匹配": "No matches",
  "更多操作": "More actions",
  "管理": "Manage",
  "管理设备": "Manage Device",
  "暂无收藏。右键设备即可快速收藏。": "No favorites yet. Right-click a device to favorite it.",
  "暂无隐藏设备。右键设备或点「···」即可隐藏。": "No hidden devices. Right-click a device or click “···” to hide it.",
  "仅显示已收藏设备": "Show favorited devices only",
  "按在线状态筛选": "Filter by online status",
  "按集合筛选": "Filter by collection",
  "可唤醒的离线设备": "Wakeable offline devices",
  "已保存的离线设备": "Saved offline devices",

  // Remote HUD & controls
  "远程桌面": "Remote Desktop",
  "远程画面": "Remote screen",
  "正在等待远程画面…": "Waiting for remote video…",
  "展开远控工具": "Show remote tools",
  "展开远控工具，返回列表或断开": "Show remote tools, return to list, or disconnect",
  "远控工具": "Remote tools",
  "远程设备": "Remote Device",
  "未连接": "Disconnected",
  "正在连接": "Connecting",
  "正在等待连接就绪": "Waiting for connection",
  "WebRTC 已连通，等待远程画面": "WebRTC connected, waiting for video",
  "已连接 · 语音已通": "Connected · Audio active",
  "仅观看": "View Only",
  "远端限制": "Host Restricted",
  "开启仅观看模式（防误触，暂停键鼠输入与剪贴板推送）": "Enable View-Only Lock (blocks input & clipboard push)",
  "当前处于仅观看模式，点击恢复键鼠控制": "View-Only Lock is active — click to restore input",
  "被控端已限制为仅观看，无法在主控端开启键鼠控制": "Host enforces View-Only mode; input cannot be enabled locally",
  "已开启仅观看（防误触）": "View-Only Lock enabled",
  "已恢复键鼠控制": "Keyboard & mouse control restored",
  "松开即可发送文件": "Drop files to send",
  "支持单个文件、多个文件或整个文件夹": "Supports single files, multiple files, or folders",
  "正在等待连接就绪，请稍后再拖放文件": "Waiting for connection before dropping files",
  "被控端正在更新重启，请稍后再拖放文件": "Host is updating and restarting; try dropping files later",
  "保密屏正在准备中，请等待确认后再拖放文件": "Screen Curtain is preparing; wait for confirmation before dropping files",
  "当前处于仅观看模式，请先关闭仅观看后再拖放文件": "View-Only Lock is active; disable it before dropping files",
  "被控端已限制为仅观看，无法拖放发送文件": "Host is in View-Only mode; drag-and-drop file transfer is unavailable",
  "被控端已关闭文件传输，无法拖放发送文件": "Host has disabled file transfer",
  "当前已有文件正在发送，请等待完成或先取消": "A file transfer is already in progress; wait or cancel first",
  "文件夹内没有可发送的文件": "No sendable files found in dropped folder",
  "未检测到可发送的文件": "No sendable files detected",
  "串流统计": "Stream stats",
  "点击显示或隐藏右下角详细状态": "Click to show or hide stream telemetry",
  "固定侧边栏": "Pin sidebar",
  "固定侧边栏（默认移开鼠标后自动收起）": "Pin sidebar (auto-hides on pointer leave by default)",
  "设备列表": "Devices",
  "返回设备列表，保持当前连接": "Return to device list while staying connected",
  "断开": "Disconnect",
  "断开当前远程连接": "Disconnect current remote session",
  "切换设备": "Switch Device",
  "远端显示器": "Remote Displays",
  "独立窗口": "Pop Out",
  "收回窗口": "Dock Back",
  "刷新": "Refresh",
  "分辨率": "Resolution",
  "原始": "Native",
  "匹配主控屏幕": "Match Local Screen",
  "匹配主控屏": "Match This Screen",
  "恢复原分辨率": "Restore Original",
  "断开后自动恢复原分辨率": "Restores original resolution on disconnect",
  "断开自动恢复原分辨率": "Auto-restores on disconnect",
  "重连自动适配": "Auto-apply on reconnect",
  "原分辨率": "Original",
  "当前": "Current",
  "在独立窗口查看当前远程屏幕": "View current remote screen in a pop-out window",
  "重新检测被控端显示器": "Refresh host displays",
  "临时切换被控端物理分辨率（断开后自动恢复）": "Temporarily switch host resolution (auto-restores on disconnect)",
  "切换被控端分辨率": "Switch host resolution",
  "进入全屏": "Fullscreen",
  "退出全屏": "Exit Fullscreen",
  "切换无边框远控全屏": "Toggle borderless remote fullscreen",
  "在线切换画质（不断开连接）": "Switch video quality live without disconnecting",
  "切换远程画质": "Switch remote quality",
  "开关对方电脑的系统声音": "Toggle remote computer system audio",
  "点击或按快捷键开关麦克风语音输入": "Click or press shortcut to toggle microphone input",
  "已开": "On",
  "已关": "Off",
  "开启": "On",
  "关闭": "Close",
  "保密屏（试用）": "Screen Curtain (Preview)",
  "未开启": "Off",
  "已开启": "Active",
  "正在准备": "Preparing",
  "等待响应": "Waiting",
  "等待确认": "Confirm",
  "正在结束": "Ending",
  "请求开启": "Enable Curtain",
  "画面正常，继续": "Screen OK, Continue",
  "结束并请求锁屏": "End & Lock Screen",
  "知道了": "OK",
  "保密屏未开启。": "Screen Curtain is off.",
  "发送 Ctrl+Alt+Del": "Send Ctrl+Alt+Del",
  "向 Windows 发送 Ctrl+Alt+Del": "Send Ctrl+Alt+Del to Windows",
  "系统与电源": "System & Power",
  "远程锁屏、重启、关机与安全注意键": "Lock screen, restart, shut down, or send Ctrl+Alt+Del",
  "远程锁屏、重启、关机与唤醒登录界面": "Lock screen, restart, shut down, or unlock sign-in screen",
  "系统与电源操作": "System & power actions",
  "锁屏与安全": "Lock & Security",
  "唤醒登录 / 安全界面": "Unlock / Security Screen",
  "发送 Windows Ctrl+Alt+Del 解锁输入密码或打开任务管理器（不会关机）": "Sends Windows Ctrl+Alt+Del for sign-in or Task Manager (does not shut down)",
  "需无人值守服务": "Requires Service",
  "锁定屏幕": "Lock Screen",
  "立即锁屏保护隐私（支持 Win / macOS / Linux）": "Lock remote desktop immediately (Win / macOS / Linux)",
  "电源（需二次确认）": "Power (Confirmation Required)",
  "重启电脑": "Restart Computer",
  "重启后上线自动重连": "Auto-reconnects once back online",
  "关闭电脑": "Shut Down Computer",
  "安全关闭目标电脑电源": "Safely power off the remote computer",
  "唤醒登录界面（Ctrl+Alt+Del）仅支持 Windows 被控端": "Unlock / Security Screen (Ctrl+Alt+Del) is only supported on Windows hosts",
  "确认重启（上线后自动重连）": "Confirm Restart (Auto-Reconnect)",
  "确认关机": "Confirm Shut Down",
  "当前处于仅观看模式，请先关闭仅观看后再执行系统与电源操作": "View-Only Lock is active; disable it before using system & power actions",
  "被控端已限制为仅观看，无法执行系统与电源操作": "Host enforces View-Only mode; system & power actions are unavailable",
  "当前连接为仅观看模式，无法执行系统电源操作": "Session is View-Only; system power actions are unavailable",
  "当前被控端未开启远程系统与电源操作": "Remote system & power actions are not enabled on this host",
  "当前被控端不支持此系统电源操作": "This host does not support this system power action",
  "当前系统不支持远程系统与电源操作": "This operating system does not support remote system & power actions",
  "使用保密屏时不能执行系统电源操作，请先结束保密屏": "Cannot run system power actions while Screen Curtain is active; end Screen Curtain first",
  "正在执行电源操作，请勿重复提交": "A power action is already in progress",
  "被控端正在重启，请稍候": "Host is restarting; please wait",
  "已锁定远程电脑屏幕": "Remote screen locked",
  "已收到重启指令，电脑即将重启…": "Restart command received; host is restarting…",
  "已收到关机指令，电脑即将关机…": "Shut down command received; host is shutting down…",
  "发送系统操作指令失败": "Failed to send system action command",
  "发送 Ctrl+Alt+Del 需要 Windows 被控端使用无人值守系统服务": "Sending Ctrl+Alt+Del requires the Windows Unattended Service on the host",
  "已向 Windows 提交 Ctrl+Alt+Del，请查看远程画面": "Sent Ctrl+Alt+Del to Windows; check the remote screen",
  "已向被控端发出 Ctrl+Alt+Del 请求": "Sent Ctrl+Alt+Del request to host",
  "发送 Ctrl+Alt+Del 失败": "Failed to send Ctrl+Alt+Del",
  "不支持的系统操作": "Unsupported system action",
  "未指定系统操作": "No system action specified",
  "系统操作请求无效": "Invalid system action request",
  "系统操作请求格式无效": "Malformed system action request",
  "连接中断，正在等待恢复": "Connection interrupted, waiting to recover",
  "连接已结束，请重新连接后再试": "Connection ended; reconnect and try again",
  "重启失败": "Restart failed",
  "关机失败": "Shut down failed",
  "发送文件": "Send Files",
  "发送到对方的下载文件夹": "Send to the remote Downloads folder",
  "选择发送给被控端的文件": "Choose files to send to host",
  "下载": "Download",
  "快捷键速查": "Shortcuts",
  "释放键鼠": "Release Focus",
  "剪贴板与文件": "Clipboard & Files",
  "文本剪贴板": "Text Clipboard",
  "开关麦克风": "Toggle Mic",
  "安全注意键": "Ctrl+Alt+Del",
  "自定义快捷键…": "Customize shortcuts…",
  "切到当前设备": "Switch Audio Here",
  "点击将远程声音输出切换到当前正在控制的设备": "Switch remote audio playback to the active device",
  "实时串流状态": "Live stream telemetry",

  // Clipboard & file transfer cards
  "已选择远端文件": "Remote files selected",
  "复制到主控": "Copy to Local",
  "跨设备复制": "Cross-device copy",
  "文件传输进度": "File transfer progress",
  "全速复制可能占满带宽，导致远控画面暂停": "Full speed may saturate bandwidth and briefly pause remote video",
  "优先远控": "Remote Priority",
  "全速复制": "Full Speed",
  "选择传输速度": "Choose Transfer Speed",
  "正在直传": "Direct transferring",
  "正在上传": "Uploading",
  "正在下载": "Downloading",
  "正在请求粘贴": "Requesting paste",
  "已发送粘贴请求": "Paste sent",
  "已复制到对方剪贴板": "Copied to remote clipboard",
  "已复制到本机剪贴板": "Copied to local clipboard",
  "复制失败": "Copy failed",
  "已取消传输": "Transfer cancelled",

  // Manual pairing modal
  "连接到对方电脑": "Connect to a Remote Computer",
  "跨网段或无法自动发现时，粘贴对方配对链接即可加密直连。": "Paste a host's pairing link for encrypted direct connections across subnets or private mesh networks.",
  "对方的配对链接": "Remote pairing link",
  "粘贴 lanremote:// 配对链接…": "Paste lanremote:// pairing link…",
  "使用其他地址": "Use another address",
  "被控端 IP 或主机名与端口": "Host IP or hostname and port",
  "mac.tailnet.ts.net:48731 或 [fd00::2]:48731": "mac.tailnet.ts.net:48731 or [fd00::2]:48731",
  "本机配对链接": "Local Pairing Link",
  "网络范围设置 →": "Network scope →",
  "复制给信任的设备即可连接，重启后证书指纹不变。": "Share with trusted devices to connect directly; certificate fingerprint stays stable across restarts.",
  "配对链接地址": "Pairing address",
  "复制": "Copy",
  "开启本机被控后将自动生成配对链接。": "Start sharing to generate a local pairing link.",

  // Device alias & profile modal
  "设备备注": "Device Details",
  "备注名": "Alias",
  "仅在本机显示": "Shown locally only",
  "留空使用设备原名": "Leave blank to use original name",
  "恢复原名": "Reset Name",
  "分组": "Group",
  "本机保存，所有设备可选": "Saved locally across all devices",
  "选择设备分组": "Choose device group",
  "输入新分组名…": "New group name…",
  "添加": "Add",
  "置顶显示": "Pin to Top",
  "优先排在列表最前": "Always sort near the top of the list",
  "加入收藏": "Add to Favorites",
  "可在「收藏」快速筛选": "Quickly filter in Favorites",
  "隐藏设备": "Hide Device",
  "仅在本机列表隐藏，不影响连接权限": "Hidden from this device list only; connection permissions unchanged",
  "快捷操作": "Quick Actions",

  // Settings modal tabs & general tab
  "设置": "Settings",
  "关闭设置": "Close settings",
  "设置分类": "Settings categories",
  "通用": "General",
  "被控": "Host",
  "键鼠与快捷": "Input & Shortcuts",
  "网络出口": "Network Exit",
  "更新与诊断": "Updates & Diagnostics",
  "外观": "Appearance",
  "跟随系统": "System",
  "浅色": "Light",
  "深色": "Dark",
  "语言": "Language",
  "语言 / Language": "Language",
  "视频编解码": "Video Codec",
  "H.265 可用": "H.265 Ready",
  "智能优选": "Smart Auto",
  "优先 H.265 硬件编码（实验）": "Prefer H.265 Hardware Encoding (Experimental)",
  "智能优选 H.265 硬件编码": "Smart H.265 Hardware Encoding",
  "双方均支持硬件 HEVC 时自动启用，否则无缝回退 H.264（重连后生效）": "Used automatically when both ends support hardware HEVC; otherwise falls back to H.264 seamlessly (applies on reconnect)",
  "默认在两端均支持硬件 HEVC 时自动启用；若首帧超时或解码异常，2 秒内自动熔断回退 H.264（重连后生效）": "Enabled automatically when both ends support hardware HEVC; auto-falls back to H.264 within 2s on first-frame timeout or decode error (applies on reconnect)",
  "当前浏览器未报告 WebRTC H.265 解码能力，将自动使用 H.264。": "This browser does not report WebRTC H.265 decode support; H.264 will be used automatically.",
  "被控端硬件 H.265 编码不可用，正在自动回退至 H.264…": "Host hardware H.265 encoder unavailable; falling back to H.264…",
  "锐利文字 · 4:4:4 原色模式": "Sharp Text · 4:4:4 Chroma Mode",
  "保留全色度信息，显著提升代码编辑器与设计稿彩色小字清晰度；开启后需较高带宽，若 2 秒内解码异常将自动回退 4:2:0（重连后生效）": "Preserves full chroma detail for sharper colored text in code editors and design tools. Uses more bandwidth; falls back to 4:2:0 within 2s if decoding fails (applies on reconnect)",
  "被控端 4:4:4 原色硬件编码不可用，已自动回退 4:2:0…": "Host hardware 4:4:4 encoding unavailable; falling back to 4:2:0…",
  "4:2:0 回退重连失败": "4:2:0 fallback reconnect failed",
  "已切换编码/色彩设置，需重连当前会话后生效": "Codec or chroma setting changed; reconnect the active session to apply",
  "立即重连当前设备": "Reconnect Now",
  "重连应用编解码设置失败": "Failed to reconnect with updated codec settings",
  "当前仍为 4:2:0：请断开重连生效": "Still using 4:2:0: reconnect to apply 4:4:4 mode",
  "当前浏览器内核或显卡不支持 4:4:4 解码，已保持 4:2:0": "Browser engine or GPU does not support 4:4:4 decoding; keeping 4:2:0",
  "4:4:4 原色模式已生效：保留全色度信息，代码与彩色小字更锐利": "4:4:4 chroma mode active: full color detail for crisp small text",
  "当前为 4:4:4：已关闭原色模式，请断开重连切回 4:2:0": "Currently 4:4:4: mode turned off; reconnect to switch back to 4:2:0",
  "当前视频编码与色彩模式": "Active video codec and chroma mode",
  "已尝试 4:4:4 原色，但当前浏览器内核或对方显卡不支持 4:4:4 硬件编解码，已自动保持 4:2:0（画面清晰度仍由高码率保障）。": "Tried 4:4:4 chroma, but this browser engine or the remote GPU does not support hardware 4:4:4; staying on 4:2:0 (clarity is still preserved by high bitrate).",
  "广播给局域网和组网设备显示的名称，留空恢复系统默认。": "Display name broadcast on LAN and private mesh. Leave blank for system default.",
  "输入便于辨认的设备名称…": "Enter a recognizable device name…",
  "恢复默认": "Reset",
  "启动与运行": "Startup & Tray",
  "开机自动启动": "Launch at Login",
  "登录 Windows 时自动运行并最小化到托盘": "Start minimized to the system tray on Windows sign-in",
  "关闭窗口时将最小化到系统托盘继续待命。": "Closing the window minimizes Linzhuo to the system tray.",
  "完全退出邻桌": "Quit Linzhuo",

  // Settings: Host tab
  "允许接入的网络": "Allowed Networks",
  "允许接入的网络范围": "Allowed network scope",
  "局域网与组网": "LAN & Mesh",
  "局域网与私有组网": "LAN & Private Mesh",
  "仅直连局域网": "Direct LAN Only",
  "仅本机直连局域网": "Direct LAN Only",
  "自定义网段": "Custom Subnets",
  "自定义允许网段": "Custom Allowed Subnets",
  "选择允许接入的网络范围。连接时还会检查本机设置的被控权限。": "Choose which networks can reach this host. Per-device host permissions still apply.",
  "允许的私有/组网 CIDR 网段（逗号隔开，最多 32 个）": "Allowed private/mesh CIDR ranges (comma-separated, up to 32)",
  "保存并生效": "Save & Apply",
  "清除已记住设备": "Forget All Devices",
  "被控端口（TCP / UDP）": "Host Port (TCP / UDP)",
  "启动邻桌时开启被控": "Start Sharing on Launch",
  "从下次启动生效": "Takes effect on next launch",
  "Windows 系统级远控与无人值守": "Windows Unattended Service",
  "正在检查本机系统级远控服务与虚拟显示器驱动…": "Checking unattended service and virtual display driver…",
  "开启系统级远控服务（推荐）": "Enable Unattended Service (Recommended)",
  "同时开启服务并安装虚拟屏": "Enable Service & Install Virtual Display",
  "修复并重启服务": "Repair & Restart Service",
  "启动并修复服务": "Start & Repair Service",
  "安装虚拟显示器": "Install Virtual Display",
  "关闭服务": "Disable Service",
  "远程语音接收": "Remote Microphone Input",
  "本机声音外放": "Host Speaker Output",
  "被控传声时自动静音本机扬声器": "Auto-Mute Local Speaker While Streaming Audio",
  "默认开启，防止同屋多机同时外放产生回音；远程协助对方需听声音时可关闭（断连始终自动恢复原状态）": "On by default to prevent echo when multiple computers share a room. Turn off when the remote user needs to hear local audio (original state always restores on disconnect)",
  "已开启：被控传声时将自动静音本机扬声器（断连自动恢复）。": "Enabled: local speakers will mute automatically during remote audio sessions (restored on disconnect).",
  "已关闭：被控传声时将保留本机扬声器外放。": "Disabled: local speakers will stay unmuted during remote audio sessions.",
  "无法保存本机扬声器静音设置": "Failed to save local speaker mute setting",
  "主控无需驱动；被控端接收语音时需安装免费虚拟声卡驱动。": "Controllers need no driver. Hosts need a free virtual audio driver to receive remote mic audio.",
  "一键安装虚拟麦克风": "Install Virtual Mic",
  "一键安装 BlackHole 2ch": "Install BlackHole 2ch",
  "官网手动下载": "Manual Download",

  // Settings: Input & Shortcuts tab
  "跨系统键鼠映射": "Cross-OS Key Mapping",
  "物理键位": "Physical Keys",
  "物理键位（默认）": "Physical Position (Default)",
  "Command ↔ Win / Super，Control ↔ Ctrl，Option ↔ Alt。": "Command ↔ Win / Super, Control ↔ Ctrl, Option ↔ Alt.",
  "快捷键习惯": "Shortcut Habit",
  "与 Mac 互控时 Command ↔ Ctrl，Alt+Tab → Cmd+Tab。": "Maps Command ↔ Ctrl and Alt+Tab → Cmd+Tab between Mac and PC.",
  "反转跨系统滚轮方向": "Invert Cross-OS Scroll Direction",
  "Mac 与 Windows / Ubuntu 互控时反转滚轮": "Invert scroll wheel between macOS and Windows / Linux",
  "远控快捷键": "Remote Shortcuts",
  "当前系统": "Current OS",
  "已按当前系统提供顺手的默认方案；点击任意快捷键即可按下新组合键自定义，按 Esc 取消录入。": "Defaults match your OS. Click any shortcut to record a new key combo; press Esc to cancel.",
  "全屏 / 退出全屏": "Toggle Fullscreen",
  "释放远程键鼠": "Release Keyboard & Mouse",
  "开关远程麦克风": "Toggle Remote Microphone",
  "发送 Ctrl+Alt+Del（Win）": "Send Ctrl+Alt+Del (Windows)",
  "切换到上一个设备": "Previous Connected Device",
  "切换到下一个设备": "Next Connected Device",

  // Settings: Network Exit tab
  "正在读取…": "Loading…",
  "验证会核对系统代理，并通过它连接 www.example.com。自行直连的应用和 UDP 不在验证范围内。": "Verification checks the system proxy and connects to www.example.com through it. Direct apps and UDP are not covered.",
  "出口名称": "Exit name",
  "出口名称（可选）": "Exit name (optional)",
  "收藏当前出口": "Save Exit",
  "常用出口": "Saved Exits",
  "按优先级排列。手动切换时沿用当前同步和重连选项，只有同一局域网内的出口可用。离线时不会自动切换到其他主机。": "Ordered by priority. Only hosts on the current LAN are selectable; offline exits will not fail over automatically.",
  "连接局域网代理": "Connect to LAN proxy",
  "先在主机的 VPN 软件中开启「允许局域网连接」。选择信任的主机，或直接填写它的 IP 和代理端口。": "Enable Allow LAN on the host's VPN app first, then pick a trusted host or enter its IP and proxy port.",
  "尚未识别到可用的局域网，请检查有线或 Wi-Fi 连接。": "No active LAN detected. Check your wired or Wi-Fi connection.",
  "局域网主机": "LAN Host",
  "主机 IPv4 地址": "Host IPv4 Address",
  "例如 192.168.1.6": "e.g. 192.168.1.6",
  "HTTP / 混合端口": "HTTP / Mixed Port",
  "常用端口": "Common ports",
  "切换后，系统代理直接指向这台主机。UDP、独立 DNS 和忽略系统代理的应用仍可能直连。": "System proxy will point directly to this host. UDP, custom DNS, and apps ignoring system proxy may still connect directly.",
  "登录后自动重连": "Auto-reconnect on sign-in",
  "本次切换成功后授权。邻桌下次启动时只在原局域网重连这个出口，手动断开会取消授权。登录时启动邻桌需另行设置。": "Authorized after a successful switch. Reconnects only on the same LAN at next launch; disconnecting manually revokes it.",
  "高级设置": "Advanced",
  "同步代理环境变量": "Sync proxy environment variables",
  "同步当前用户 WinHTTP": "Sync current-user WinHTTP",
  "主机离线时保留代理，等待重连": "Keep proxy while host is offline and wait to reconnect",
  "检查和切换都会通过所选代理连接 www.example.com 验证 HTTPS。检查不会更改设置。": "Both Check and Switch test HTTPS to www.example.com via the proxy. Check makes no system changes.",
  "检查连接": "Check Connection",
  "切换出口": "Switch Exit",
  "取消切换": "Cancel Switch",
  "在终端中临时使用此代理": "Use temporarily in terminal",
  "仅在信任此主机并通过 HTTPS 检查后使用。复制以下命令启动临时子 shell，输入 exit 退出。邻桌断开时不会修改已运行的终端。": "Copy the command below to start a temporary sub-shell (type exit to leave). Existing terminals are untouched on disconnect.",
  "临时终端代理命令": "Temporary terminal proxy command",
  "复制命令": "Copy Command",
  "仅临时使用": "Temporary Only",
  "临时替换并切换": "Replace Temporarily & Switch",
  "验证出口": "Verify Exit",
  "更换出口": "Change Exit",
  "重新接管": "Reclaim Proxy",
  "刷新状态": "Refresh",
  "机器级 WinHTTP": "Machine-Wide WinHTTP",
  "联动机器级 WinHTTP": "Link Machine WinHTTP",
  "解除联动并恢复备份": "Unlink & Restore Backup",
  "恢复接管前的配置": "Restore Previous Config",

  // Settings: Updates & Diagnostics tab
  "软件更新": "Software Updates",
  "正在准备更新检查…": "Preparing update check…",
  "更新下载进度": "Update download progress",
  "切换到新版": "Switch to New Version",
  "选择更新设备": "Update Devices",
  "打开安装包位置": "Show Installer",
  "接收测试版更新（Beta 通道）": "Receive Beta Updates",
  "仅用于局域网测试机预先试装新版本，不影响正式版用户；无人值守服务会同步切换。": "For LAN test machines only; the unattended service follows this channel.",
  "同时更新本机": "Also update this device",
  "更新选中设备": "Update Selected",
  "已是最新": "Up to date",
  "当前已是最新版本。": "You are on the latest version.",
  "检查中…": "Checking…",
  "检查失败": "Check failed",
  "检查更新失败，可重试或前往官网手动下载。": "Update check failed. Retry or download manually from the website.",
  "下载并安装": "Download & Install",
  "更新并重启邻桌": "Update & Restart",
  "正在下载…": "Downloading…",
  "正在校验…": "Verifying…",
  "正在校验安装包…": "Verifying package…",
  "正在安装并重启邻桌…": "Installing & restarting…",
  "诊断与日志": "Diagnostics & Logs",
  "排查连接、画质或延迟问题时，可一键查看本机与已配对设备日志。": "Inspect local and paired-device logs when troubleshooting connection, quality, or latency issues.",
  "全网诊断日志": "LAN Diagnostic Logs",
  "打开本机日志": "Open Local Logs",

  // Logs modal & incoming request
  "本机与已配对设备的诊断日志": "Local & Paired Device Diagnostics",
  "关闭日志": "Close logs",
  "局域网设备列表": "LAN device list",
  "日志模式": "Log mode",
  "关键事件摘要": "Event Summary",
  "完整原始日志": "Full Raw Logs",
  "刷新全部": "Refresh All",
  "复制全部": "Copy All",
  "导出报告": "Export Report",
  "收到远程控制请求": "Incoming Remote Control Request",
  "拒绝": "Decline",
  "仅允许本次": "Allow Once",
  "允许控制": "Allow Control",
  "允许并记住": "Allow & Remember",
  "允许本次连接": "Allow Once",

  // AI Cross-Machine Hub Delegation
  "AI 跨机委派枢纽（Hub）": "AI Cross-Machine Delegation Hub",
  "开启后，本机作为局域网 TLS 1.3 安全枢纽，允许局域网内已授权的大脑机 AI 通过本机已配对会话协助操控其他电脑。默认关闭，不开放任何局域网端口。": "When enabled, this computer acts as a LAN TLS 1.3 Hub so an authorized brain machine's AI can operate paired remote computers through this host. Disabled by default; no LAN port is opened.",
  "启用 AI 跨机委派枢纽（Hub）": "Enable AI Delegation Hub",
  "仅接收局域网私有地址与固定证书指纹连接": "Accepts private LAN peers with pinned TLS 1.3 certificate only",
  "监听端口（TLS 1.3）": "Listen Port (TLS 1.3)",
  "应用端口": "Apply Port",
  "仅只读观屏": "Read-Only Observation",
  "仅允许 AI 截屏与查询状态，禁止所有键鼠输入与剪贴板写入": "Allows screen capture and status only; blocks all input and clipboard writes",
  "新委派默认暂停": "Auto-Pause New Delegations",
  "AI 接入目标设备后默认处于暂停状态，待机主点击「继续 AI」再操控": "New AI delegations start paused until the host operator clicks Resume AI",
  "请勿将接入凭据粘贴到 AI 对话框或公开聊天中；请在目标大脑机本地终端执行保存命令，存入受保护本机配置。": "Never paste Hub credentials into an AI chat or public channel. Run the save command in a local terminal on the brain machine.",
  "复制大脑机接入凭据": "Copy Hub Credential",
  "复制终端保存命令": "Copy CLI Save Command",
  "轮换凭据": "Rotate Token",
  "当前活跃的 AI 委派任务": "Active AI Delegations",
  "当前没有正在运行的 AI 委派任务。": "No active AI delegations.",
  "已关闭": "Disabled",
  "运行中": "Active",
  "启动失败": "Failed",
  "查看": "View",
  "暂停": "Pause",
  "继续": "Resume",
  "终止": "Terminate",
  "AI 操控中": "AI Controlling",
  "AI 已暂停 · 机主接管中": "AI Paused · Host Control",
  "点击画面或双击 Esc 接管": "Click canvas or double-Esc to take over",
  "暂停 AI": "Pause AI",
  "继续 AI": "Resume AI",
  "终止委派": "End Delegation",
  "AI 委派运行中（点击可随时观看，不中断 AI）": "AI delegation active (click to watch without interrupting AI)",
  "AI 委派已暂停（机主控制中）": "AI delegation paused (host in control)",
  "已暂停 AI 并接管控制，处理完可点击「继续 AI」": "AI paused — you now have full control. Click Resume AI when done.",
  "已恢复 AI 委派操控": "AI control resumed",
  "已终止该设备的 AI 委派": "AI delegation terminated for this device",
  "新委派已默认暂停": "Auto-paused by Hub policy",
  "机主已暂停 AI 控制": "Paused by host operator",
  "机主手动暂停 AI": "Paused by host operator",
  "机主点击画面接管控制": "Host clicked canvas to take over",
  "机主按键接管控制": "Host pressed key to take over",
  "机主双击 Esc 接管控制": "Host double-pressed Esc to take over",
  "处理完可点击「继续 AI」": "Click Resume AI when done",
  "等待机主恢复": "Waiting for host to resume",
  "已开启 AI 跨机委派枢纽（仅局域网 TLS 1.3）。": "AI Delegation Hub enabled (LAN TLS 1.3 only).",
  "已关闭 AI 跨机委派枢纽。": "AI Delegation Hub disabled.",
  "已切换为仅只读观屏模式。": "Switched Hub to read-only observation mode.",
  "已允许授权 AI 执行键鼠操作。": "Enabled AI input control on Hub.",
  "已开启新委派默认暂停。": "Enabled auto-pause for new AI delegations.",
  "已关闭新委派默认暂停。": "Disabled auto-pause for new AI delegations.",
  "已复制大脑机接入凭据，请勿粘贴到 AI 对话框。": "Hub credential copied. Never paste it into an AI chat.",
  "已复制大脑机保存命令，请在大脑机本地终端运行。": "CLI save command copied. Run it in a local terminal on the brain machine.",
  "已轮换 Hub 凭据，旧大脑机凭据已立即失效。": "Hub token rotated; previous credentials are now invalid.",
  "滚动画面": "Scroll",
  "读取剪贴板": "Read clipboard",
  "写入剪贴板": "Write clipboard",
  "发送文件到远端": "Send file to remote",
  "获取远端文件": "Fetch remote file",
  "键盘操作": "Keyboard input",
  "AI 枢纽": "AI Hub",
  "AI 跨机枢纽": "AI Cross-Machine Hub",
  "正在进行的 AI 任务": "Active AI Tasks",
  "开启后，本机或已授权的局域网 AI 助手可通过主控统一操控你的多台设备；你可以随时切屏观摩、暂停或终止。": "When enabled, local or authorized LAN AI assistants can control your paired devices through this Hub. You can watch live, pause, or stop them at any time.",
  "开启 AI 跨机枢纽": "Enable AI Cross-Machine Hub",
  "默认仅局域网 TLS 1.3 加密通信，开启后本机自动存好安全凭据": "LAN-only TLS 1.3 encrypted transport; local credentials are saved automatically when enabled",
  "仅只读观屏（禁止键鼠）": "Read-Only Observation (No Input)",
  "仅允许 AI 截屏与查询状态，禁止键鼠输入与剪贴板写入": "Allow AI screenshots and status queries only; block mouse, keyboard, and clipboard writes",
  "新委派默认暂停（需我确认再操作）": "Auto-Pause New Delegations (Require Approval)",
  "AI 接入设备后先暂停，待你点击「继续 AI」再开始操控": "Start new AI sessions paused until you click Resume AI",
  "敏感应用自动暂停保护（微信 / 密码库 / 安全软件）": "Sensitive App Auto-Pause Guard (WeChat / Vaults / Security)",
  "检测到微信、QQ、密码管理器、网银或系统安全界面处于前台时，自动暂停 AI 操控待机主确认": "Automatically pause AI when WeChat, QQ, password managers, banking, or security dialogs are in the foreground",
  "已开启敏感应用自动暂停保护。": "Sensitive app auto-pause guard enabled.",
  "已关闭敏感应用自动暂停保护。": "Sensitive app auto-pause guard disabled.",
  "自定义敏感应用保护关键词": "Custom Sensitive App Keywords",
  "逗号分隔（如 feishu, dingtalk, telegram）；留空仅使用内置规则": "Comma-separated (e.g. feishu, dingtalk, telegram); leave blank for built-in rules only",
  "额外拦截应用/窗口关键词（逗号分隔）": "Extra blocked app/window keywords (comma-separated)",
  "放行例外应用关键词（不含 UAC，逗号分隔）": "Allowed exception keywords (excluding UAC, comma-separated)",
  "保存规则": "Save Rules",
  "已更新自定义敏感应用保护规则。": "Custom sensitive app guard rules updated.",
  "近期 AI 审计日志（已脱敏）": "Recent AI Audit Log (Sanitized)",
  "仅记录时间、发起端、设备与动作摘要，绝不记录输入文本、剪贴板或窗口标题": "Records timestamp, caller, device, and action summary only — never typed text, clipboard, or window titles",
  "刷新审计": "Refresh Audit",
  "暂无 AI 操控审计记录。": "No AI audit entries yet.",
  "已开启 · 本机已自动就绪": "Enabled · Local Ready",
  "未开启": "Off",
  "授权局域网大脑机": "Authorize LAN Brain Machines",
  "刷新设备": "Refresh Devices",
  "一键通过加密通道把安全凭据同步到已配对设备，无需命令行，也不经过聊天框。": "Push encrypted credentials directly to paired LAN devices with one click — no CLI or chat secrets.",
  "局域网大脑机列表": "LAN brain machine list",
  "在首页配对其他设备后，即可在这里一键授权给对方运行 AI。": "Pair other devices on the home screen to authorize them to run AI here with one click.",
  "本机 · 已自动就绪": "This PC · Ready",
  "本机 · 未开启": "This PC · Off",
  "本机安全凭据已自动保存，可直接安装 MCP": "Local credentials saved automatically; ready for MCP setup",
  "开启上方枢纽开关后，本机将自动保存安全凭据": "Enable the Hub above to automatically save local credentials",
  "一键授权": "Authorize",
  "授权中…": "Authorizing…",
  "已授权": "Authorized",
  "重新同步": "Re-sync",
  "同步中…": "Syncing…",
  "撤销": "Revoke",
  "需先用配对链接配对": "Pairing Link Needed",
  "连接后可授权": "Connect First to Authorize",
  "请先在首页连接该设备（或用配对链接配对），即可一键推送加密凭据": "Connect to this device on the home screen (or pair via link) to push encrypted credentials with one click",
  "请在首页「手动连接」中粘贴一次对方本机配对链接完成机主认证": "Paste the device's pairing link once in Manual Connect to verify owner access",
  "请先开启 AI 跨机枢纽": "Enable AI Hub first",
  "当前离线": "Offline",
  "局域网在线": "Online on LAN",
  "一键配置 AI 客户端": "One-Click AI Client Setup",
  "本机 AI 客户端接入": "Local AI Client Setup",
  "未就绪": "Not Ready",
  "已就绪": "Ready",
  "本地接口已就绪": "Local MCP Ready",
  "开启本机 AI 跨机接入": "Enable Local AI Cross-Machine Access",
  "一键接入所选 AI 客户端": "Configure Selected AI Clients",
  "重新检测": "Re-detect",
  "暂不配置": "Not Now",
  "移除": "Remove",
  "已接入": "Configured",
  "可一键更新": "Update Available",
  "未接入": "Not Configured",
  "弹窗配置 AI": "Open AI Setup",
  "列表中没有你的 AI 工具？": "Using another AI tool?",
  "复制一句话指令": "Copy 1-Line Prompt",
  "已复制": "Copied",
  "自动检测本机主流 AI 客户端，勾选即可一键写入本地 MCP 接口，无需手动配置路径。": "Auto-detects installed AI clients so you can connect them to the local MCP endpoint in one click — no binary paths needed.",
  "未检测到常见 AI 客户端（Antigravity、Codex、Claude Code、Cursor），可使用下方一句话指令手动接入。": "No common AI clients detected (Antigravity, Codex, Claude Code, Cursor). Use the 1-line prompt below instead.",
  "未检测到常见 AI 客户端，可直接复制下方一句话指令发给你的 AI 工具。": "No common AI clients detected. Copy the 1-line prompt below into your AI tool.",
  "一键通过加密通道把安全凭据同步到已连接或已配对的设备，并在对方电脑自动弹出 AI 软件接入确认窗。": "Push encrypted credentials to connected or paired devices and automatically pop up the AI client setup dialog on that PC.",
  "在首页连接或配对其他设备后，即可在这里一键授权给对方运行 AI。": "Connect or pair other devices on the home screen to authorize AI access here with one click.",
  "零密钥": "Zero Secrets",
  "复制下方提示词直接发给 Antigravity、Codex 或 Claude Code，AI 会自动写入 MCP 配置并验证连接；内容不含任何 Token 或密钥。": "Copy the prompt below and send it to Antigravity, Codex, or Claude Code to auto-configure MCP and verify connection. Contains zero tokens or secrets.",
  "大脑机操作系统": "Brain machine operating system",
  "复制安装提示词（直接发给 AI 即可）": "Copy AI Auto-Install Prompt",
  "已复制，直接发给 AI 即可": "Copied — send directly to your AI",
  "复制失败": "Copy failed",
  "AI 安装提示词预览": "AI install prompt preview",
  "切去查看": "Watch Live",
  "正在执行委派任务": "Running delegated task",
  "轮换加密凭据": "Rotate Encrypted Credentials",
  "立即作废旧凭据，本机自动更新并尝试同步给已授权的在线设备": "Immediately invalidate old credentials, update this PC, and sync online authorized devices",
  "备用手动 URI（仅给未安装桌面客户端的终端使用）": "Fallback Manual URI (for headless terminals without the desktop app)",
  "请勿将接入凭据粘贴到 AI 对话框或公开聊天中；请在目标设备本地终端执行保存命令。": "Never paste this credential into an AI chat; run the save command in a local terminal on the target machine.",
  "复制备用手动 URI": "Copy Fallback Manual URI",
  "已开启 AI 跨机枢纽，本机安全凭据已自动就绪。": "AI Cross-Machine Hub enabled; local credentials are ready.",
  "已关闭 AI 跨机枢纽。": "AI Cross-Machine Hub disabled.",
  "已开启仅只读观屏模式。": "Read-only observation mode enabled.",
  "已刷新设备列表。": "Device list refreshed.",
  "已轮换加密凭据，本机已自动更新并已尝试同步给在线授权设备。": "Credentials rotated; local config updated and synced to online authorized devices.",
  "已复制备用手动 URI，请勿粘贴到 AI 对话框。": "Fallback manual URI copied. Never paste it into an AI chat.",
  "已复制终端保存命令，请在目标设备本地终端运行。": "CLI save command copied. Run it in a local terminal on the target device.",
  "操作 AI 委派任务失败。": "Failed to update AI delegation.",
  "同步设备授权失败。": "Failed to sync device authorization.",
  "无法读取 AI 枢纽配置。": "Unable to load AI Hub settings.",

  // DeskHub Wall (桌面墙)
  "主视图切换": "Primary View Switcher",
  "设备列表（发现与管理局域网电脑）": "Device List (discover and manage LAN computers)",
  "桌面墙": "DeskHub Wall",
  "画面尺寸": "Card Size",
  "大图": "Large",
  "标准": "Medium",
  "紧凑": "Compact",
  "按已连接设备数量自动适配网格列数与清晰度": "Automatically adapt grid columns and sharpness to device count",
  "大卡片视图（高清晰度，适合 2~4 台精看细节）": "Large cards (higher sharpness, ideal for 2–4 screens)",
  "标准网格（均衡清晰度与视野）": "Medium grid (balanced sharpness and density)",
  "小卡片紧凑网格（降低分辨率与帧率，适合多台同时巡检）": "Compact grid (lower resolution and FPS for monitoring many screens)",
  "滚出视口外的卡片已自动暂停推流，滚回画面即刻恢复": "Off-screen cards automatically pause streaming and resume when scrolled back into view",
  "多机实时缩略图监控与批量发文件": "Multi-machine live wall & batch file dispatch",
  "多机实时画面网格": "Multi-machine live video grid",
  "全选已连接": "Select All Connected",
  "取消全选": "Deselect All",
  "批量发送文件…": "Batch Send Files…",
  "选择批量发送的文件": "Choose files for batch transfer",
  "取消批量发送": "Cancel Batch Send",
  "退出桌面墙": "Exit Wall",
  "一键连接所有已配对": "Connect All Paired",
  "正在连接已配对设备…": "Connecting paired devices…",
  "连接已发现设备": "Connect Discovered Devices",
  "返回设备列表": "Back to Device List",
  "暂无已连接设备": "No Connected Devices",
  "连接局域网内的电脑后，可在桌面墙同屏监控实时画面并一键批量发送文件。": "Connect computers on your LAN to monitor live screens side by side and dispatch files in batches.",
  "再连入更多局域网电脑，即可同屏监看与批量发文件。": "Connect more LAN computers to monitor side by side and dispatch files together.",
  "暂未发现其他在线电脑，可返回设备列表手动连接。": "No other online computers discovered yet. Return to the device list to connect manually.",
  "排队中": "Queued",
  "发送中": "Sending",
  "已送达": "Delivered",
  "失败": "Failed",
  "已取消": "Canceled",
  "已取消批量发送": "Batch transfer canceled",
  "点击进入全屏控制": "Click for full-screen control",
  "勾选以加入批量发送文件": "Check to include in batch file transfer",
  "该设备未开启文件传输": "File transfer is disabled on this device",
  "不支持传文件": "No file transfer",
  "兼容模式": "Compat mode",
  "采样中…": "Sampling…",
  "已配对设备，点击直接连入桌面墙": "Paired device — click to add to DeskHub Wall",
  "已发现设备，点击连接": "Discovered device — click to connect",
  "请先勾选支持文件传输的已连接设备": "Select at least one connected device that supports file transfer",
  "未能连接已配对设备，请检查设备在线状态": "Could not connect paired devices — check if they are online",
  "该设备暂不可接收文件": "This device cannot receive files right now",
  "支持文件或文件夹": "Files or folders supported",
  "该设备连接已断开或尚未就绪，暂不可接收文件": "Device is disconnected or not ready to receive files",
  "该设备正在传输文件，请稍后再试": "This device is already transferring files; try again later",
  "该设备正在参与批量文件传输，请稍后再试": "This device is part of an active batch transfer; try again later",
  "未找到可发送的非空文件": "No sendable non-empty files found",
  "当前处于仅观看模式": "View-Only Lock is active",
  "当前已有批量文件正在发送，请等待完成或先取消": "A batch file transfer is already in progress; wait or cancel first",
  "已勾选设备正在传输文件，请稍后再试": "Selected devices are currently transferring files; try again later",
  "部分设备正在传输文件，已自动跳过": "Skipped devices with active file transfers",
  "读取拖放文件失败，请重试": "Failed to read dropped files; please try again",
  "旧版被控端仅支持不超过 512 MiB 的非空文件": "Legacy host only supports non-empty files up to 512 MiB",
  "批量文件拖放区域": "Batch file drop zone",

  // Borderless KVM (无界漫游)
  "无界漫游": "Borderless KVM",
  "已关闭": "Off",
  "待命 · 当前在本机": "Standby · Local",
  "已暂停 (Ctrl+Alt+P 恢复)": "Paused (Ctrl+Alt+P to resume)",
  "已暂停": "Paused",
  "需授权": "Needs Approval",
  "无需开启视频画面，鼠标滑出屏幕边缘即可无缝跨屏控制其他已配对的局域网电脑，并共享文本剪贴板。": "Move your cursor across screen edges to share keyboard, mouse, and text clipboard with paired LAN computers without opening a video stream.",
  "当前系统暂不支持作为无界漫游主控端；本机仍可保持开启被控，作为被控漫游目标接收来自 Windows / macOS 主控的跨屏键鼠。": "This OS cannot act as a Borderless KVM controller yet, but this machine can still receive cross-screen input from a Windows or macOS controller while sharing is enabled.",
  "需要在「系统设置 → 隐私与安全性 → 辅助功能」中授予邻桌权限后，才能将此 Mac 作为无界漫游主控端": "Grant Linzhuo Accessibility permission in System Settings → Privacy & Security → Accessibility to use this Mac as a Borderless KVM controller.",
  "无法创建 macOS 全局输入监听（请确认已在「系统设置 → 隐私与安全性 → 辅助功能」中勾选并重新授权邻桌）": "Unable to start macOS global input hook. Verify Linzhuo is checked and re-authorized in System Settings → Privacy & Security → Accessibility.",
  "开启无界漫游（纯键鼠跨屏）": "Enable Borderless KVM (Mouse & Keyboard Roaming)",
  "关闭时不安装任何全局键鼠钩子；所有跨屏输入均走局域网 TLS 1.3 加密通道": "Installs zero global input hooks when off; all roaming input uses encrypted LAN TLS 1.3",
  "屏幕位置布局": "Screen Topology",
  "按物理摆放位置为本机的上、左、右、下四个边缘指定已配对设备；同一台设备不会重复绑定到多个边缘。": "Assign paired devices to the top, left, right, or bottom edge of this screen. Each device can only occupy one edge.",
  "按物理摆放位置为本机的上、左、右、下四个边缘指定局域网或已配对设备；同一台设备不会重复绑定到多个边缘。": "Assign LAN or paired devices to the top, left, right, or bottom edge of this screen. Each device can only occupy one edge.",
  "十字屏幕拓扑布局": "Cross-screen topology layout",
  "上方": "Top",
  "左侧": "Left",
  "右侧": "Right",
  "下方": "Bottom",
  "上方边缘设备": "Top edge device",
  "左侧边缘设备": "Left edge device",
  "右侧边缘设备": "Right edge device",
  "下方边缘设备": "Bottom edge device",
  "未绑定": "Unassigned",
  "当前焦点": "Active Here",
  "跨屏控制中": "Roaming Remote",
  "连接中": "Connecting",
  "已配对 · 在线": "Paired · Online",
  "局域网 · 在线": "LAN · Online",
  "暂无已配对设备。请先在首页用配对链接连接目标电脑一次，即可在这里绑定边缘位置。": "No paired devices yet. Connect to a target computer once via its pairing link on the home screen to assign it here.",
  "暂无可用的局域网或已配对设备。请确认目标电脑已开启被控并处于同一局域网，或用配对链接连接一次。": "No LAN or paired devices found. Make sure target computers have sharing enabled on the same LAN, or connect once with a pairing link.",
  "跨屏体验": "Roaming Behavior",
  "跨屏触发方式": "Edge Trigger Mode",
  "屏幕侧边常驻窗口或侧边栏时，可改为按住修饰键再撞边，彻底杜绝误触发": "Require holding a modifier key while pushing the edge to avoid accidental crossings with docked sidebars",
  "直接撞边": "Glide Edge",
  "按住 Ctrl 撞边": "Hold Ctrl + Edge",
  "按住 Alt 撞边": "Hold Alt + Edge",
  "边缘防误触停留": "Edge Crossing Delay",
  "鼠标贴边停留超过此时长后触发跨屏，防止误碰窗口关闭按钮或滚动条": "Hold cursor at the screen edge briefly before crossing to prevent accidental switches near window controls",
  "50 ms 推荐": "50 ms (Recommended)",
  "120 ms 推荐": "120 ms (Recommended)",
  "四角防误触死区（避开开始菜单与关闭按钮）": "Corner Dead-Zone (Avoid Start Menu & Close Buttons)",
  "忽略屏幕四边首尾 10% 角落区域，防止误触开始菜单、托盘或窗口关闭按钮": "Ignore the first and last 10% of every screen edge so Start menu, tray icons, and window close buttons never trigger crossing",
  "拖拽窗口/选字时不跨屏": "Block Crossing While Dragging / Selecting",
  "按住鼠标按键拖动窗口贴边、拉动滚动条或框选文字时禁止触发跨屏": "Never cross edges while any mouse button is held down (window snapping, scrollbars, or text selection)",
  "跨屏同步文本剪贴板": "Sync Text Clipboard Across Screens",
  "跨屏切入与返回时自动同步纯文本剪贴板（自动过滤配对链接与密钥）": "Sync plain text clipboard when entering or returning from a peer (pairing links and secrets are automatically redacted)",
  "紧急返回快捷键：Ctrl + Alt + Home 或连按 3 次 Esc": "Emergency Return: Ctrl + Alt + Home or Triple-Tap Esc",
  "也可按 Pause 键立即收回控制权；网络断开或 1.5 秒无心跳时将自动释放远端按键并回到本机。": "You can also press Pause anytime. Disconnects or a 1.5s heartbeat timeout automatically release remote keys and return locally.",
  "按 Ctrl + Alt + P 可随时暂停或恢复漫游；也可按 Pause 键立即收回控制权；网络断开或 1.5 秒无心跳时将自动释放远端按键并回到本机。": "Press Ctrl + Alt + P anytime to pause or resume roaming, or Pause to return immediately. Disconnects or a 1.5s heartbeat timeout auto-return locally.",
  "暂停漫游 (Ctrl+Alt+P)": "Pause Roaming (Ctrl+Alt+P)",
  "恢复漫游 (Ctrl+Alt+P)": "Resume Roaming (Ctrl+Alt+P)",
  "立即回到本机": "Return to This PC",
  "已开启无界漫游，将鼠标滑过已绑定边缘即可跨屏控制。": "Borderless KVM enabled. Glide past an assigned screen edge to roam.",
  "已关闭无界漫游，本机全局键鼠钩子已卸载。": "Borderless KVM disabled and global input hooks uninstalled.",
  "已更新屏幕边缘拓扑布局。": "Screen edge topology updated.",
  "已开启四角防误触死区。": "Corner dead-zone enabled.",
  "已关闭四角防误触死区。": "Corner dead-zone disabled.",
  "已开启拖拽防误触保护。": "Drag guard enabled.",
  "已关闭拖拽防误触保护。": "Drag guard disabled.",
  "已开启跨屏同步文本剪贴板。": "Cross-screen text clipboard sync enabled.",
  "已关闭跨屏同步文本剪贴板。": "Cross-screen text clipboard sync disabled.",
  "已刷新已配对设备列表。": "Paired device list refreshed.",
  "已刷新可用设备列表。": "Device list refreshed.",
  "已暂停无界漫游，按 Ctrl + Alt + P 可随时恢复。": "Borderless KVM paused. Press Ctrl + Alt + P anytime to resume.",
  "已恢复无界漫游。": "Borderless KVM resumed.",
  "切换暂停状态失败。": "Failed to toggle pause state.",
  "已立即收回键鼠控制权到本机。": "Keyboard & mouse control returned to this PC.",
  "无界漫游请求失败。": "Borderless KVM request failed.",
  "无法读取无界漫游状态。": "Unable to load Borderless KVM status.",
  "保存无界漫游设置失败。": "Failed to save Borderless KVM settings.",
  "返回本机失败。": "Failed to return control to this PC.",
  "此操作需要机主配对链接，或在目标设备上先通过「允许并记住」授权": "Requires owner pairing link, or approve & remember this PC on the target host first",

  // Headless Dual-Pane File Manager
  "文件": "Files",
  "文件管理（无画面）": "File Manager (Headless)",
  "文件管理（无画面模式）": "File Manager (Headless)",
  "打开无画面双栏文件管理器（不占视频和显卡）": "Open Headless Dual-Pane File Manager (zero video / GPU usage)",
  "关闭文件管理": "Close File Manager",
  "本机文件": "Local Files",
  "远端文件": "Remote Files",
  "本机常用目录": "Local quick folders",
  "远端常用目录": "Remote quick folders",
  "本机当前路径": "Local current path",
  "远端当前路径": "Remote current path",
  "本机文件列表": "Local file list",
  "远端文件列表": "Remote file list",
  "筛选本机当前目录": "Filter local directory",
  "筛选远端当前目录": "Filter remote directory",
  "桌面": "Desktop",
  "文档": "Documents",
  "主目录": "Home",
  "根目录": "Root",
  "返回上一级": "Up one level",
  "全选": "Select All",
  "筛选当前目录…": "Filter current folder…",
  "新建文件夹": "New Folder",
  "重命名": "Rename",
  "删除": "Delete",
  "确认": "Confirm",
  "确认删除": "Confirm Delete",
  "文件夹名称": "Folder name",
  "新名称": "New name",
  "上传 →": "Upload →",
  "← 下载": "← Download",
  "直连传输": "Direct Transfer",
  "名称": "Name",
  "大小": "Size",
  "修改时间": "Modified",
  "空文件夹": "Empty folder",
  "正在加载…": "Loading…",
  "上传中": "Uploading",
  "下载中": "Downloading",
  "已完成": "Completed",
  "传输失败": "Transfer Failed",
  "当前目录项目较多，仅显示前 2000 项": "Large directory — showing first 2,000 items",
  "选择左侧或右侧文件即可双向直传（不启动画面串流）": "Select local or remote files to transfer directly without starting video streaming",
  "机主已关闭文件传输权限": "Host has disabled file transfer",
  "对方设备的邻桌版本过旧，请升级后使用无画面文件管理": "Remote Linzhuo version is too old; please update to use Headless File Manager",

  // Zero-SSH Remote Terminal & Encrypted TCP Port Forwarding
  "终端": "Terminal",
  "远程终端": "Remote Terminal",
  "打开远程终端": "Open Remote Terminal",
  "打开免 SSH 远程终端": "Open Zero-SSH Remote Terminal",
  "关闭终端": "Close terminal",
  "清屏": "Clear",
  "重连": "Reconnect",
  "重试连接": "Retry",
  "连接中…": "Connecting…",
  "已断开": "Disconnected",
  "连接失败": "Connection Failed",
  "远程终端输出区域": "Remote terminal output",
  "远程终端输入": "Remote terminal input",
  "Ctrl+C 中断 · Ctrl+L 清屏 · 选中复制 · Ctrl+Shift+V 或右键粘贴": "Ctrl+C interrupt · Ctrl+L clear · Select to copy · Ctrl+Shift+V or right-click to paste",
  "被控端未开启「允许远程终端」，请先在对方设置 → 被控中开启": "Remote Terminal is disabled on the host. Enable \"Allow Remote Terminal\" in the host's Settings → Host tab first.",
  "无法连接远程终端，请检查设备状态。": "Unable to connect to Remote Terminal. Check device status.",
  "远程终端请求失败。": "Remote terminal request failed.",
  "远程终端与端口转发": "Remote Terminal & Port Forwarding",
  "以下能力仅面向持有本机机主配对链接的设备开放，策略独立保存在本机安全配置中。": "Available only to devices holding this host's owner pairing link. Stored separately in local security config.",
  "允许远程终端（免 SSH 命令行）": "Allow Remote Terminal (Zero-SSH Shell)",
  "默认关闭。开启后，已配对机主可通过加密通道直接打开本机交互式终端，请仅在个人信任设备上开启。": "Off by default. Lets paired owner devices open an interactive shell on this PC over TLS 1.3. Enable only on trusted personal machines.",
  "允许加密端口转发": "Allow Encrypted Port Forwarding",
  "默认开启。仅允许已配对机主转发本机 127.0.0.1 服务，自动屏蔽邻桌敏感端口且禁止跨网段跳转。": "On by default. Allows paired owners to forward local 127.0.0.1 services only; blocks sensitive Linzhuo ports and lateral pivoting.",
  "已开启远程终端权限，仅持有本机机主配对链接的设备可接入。": "Remote Terminal enabled for paired owner devices.",
  "已关闭远程终端权限。": "Remote Terminal disabled.",
  "已开启加密端口转发权限（仅限本机 127.0.0.1 服务）。": "Encrypted Port Forwarding enabled (127.0.0.1 services only).",
  "已关闭加密端口转发权限。": "Encrypted Port Forwarding disabled.",
  "保存被控工具权限失败。": "Failed to save host tool permissions.",
  "端口转发": "Port Forwarding",
  "加密端口转发": "Encrypted Port Forwarding",
  "通过邻桌 TLS 1.3 加密通道将远端电脑的 127.0.0.1 服务映射到本机端口，免 SSH、免改防火墙，本机仅监听 127.0.0.1。": "Map remote 127.0.0.1 services to local ports over Linzhuo's TLS 1.3 tunnel — no SSH or firewall changes; listens strictly on 127.0.0.1.",
  "暂无规则": "No Rules",
  "添加转发规则": "Add Forwarding Rule",
  "常用服务预设": "Common service presets",
  "快捷预设": "Presets",
  "Web 开发 (3000)": "Web Dev (3000)",
  "目标设备": "Target Device",
  "目标已配对设备": "Target paired device",
  "暂无已配对设备": "No paired devices",
  "暂无可用设备": "No available devices",
  "备注名称": "Label",
  "例如 ComfyUI": "e.g. ComfyUI",
  "本机端口（127.0.0.1）": "Local Port (127.0.0.1)",
  "远端端口（127.0.0.1）": "Remote Port (127.0.0.1)",
  "添加并启用": "Add & Enable",
  "暂无已配对设备。请先在首页用配对链接连接目标电脑一次，即可创建加密端口转发。": "No paired devices yet. Connect to a target computer once with its pairing link to create encrypted port forwards.",
  "转发规则列表": "Forwarding Rules",
  "已保存的端口转发规则": "Saved port forwarding rules",
  "还没有端口转发规则，可点上方预设一键填入。": "No port forwarding rules yet. Click a preset above to fill one in.",
  "监听中": "Listening",
  "已停用": "Stopped",
  "复制地址": "Copy URL",
  "停用": "Stop",
  "启用": "Start",
  "已启用端口转发规则。": "Port forwarding rule enabled.",
  "已停用端口转发规则。": "Port forwarding rule stopped.",
  "已删除端口转发规则。": "Port forwarding rule deleted.",
  "已刷新端口转发列表与设备状态。": "Refreshed forwarding rules and device status.",
  "请选择有效的已配对目标设备。": "Please select a valid paired target device.",
  "本机端口必须在 1024 到 65535 之间。": "Local port must be between 1024 and 65535.",
  "远端端口必须在 1 到 65535 之间。": "Remote port must be between 1 and 65535.",
  "无法读取端口转发规则。": "Unable to load port forwarding rules.",
  "切换规则状态失败。": "Failed to toggle forwarding rule.",
  "删除规则失败。": "Failed to delete forwarding rule.",
  "创建端口转发规则失败。": "Failed to create forwarding rule.",
  "复制失败，请手动复制地址。": "Copy failed; please copy the address manually.",

  // Zero-Install LAN Browser Share & Wireless Extended Display
  "无线副屏": "Wireless Display",
  "无线副屏 / 浏览器直连": "Wireless Display & Direct Browser",
  "将 iPad、平板或局域网浏览器变成无线扩展副屏或免装远控": "Turn an iPad, tablet, or LAN browser into a wireless extended display or zero-install remote client",
  "浏览器直连模式": "Browser Share Mode",
  "无线扩展副屏": "Wireless Extended Display",
  "浏览器远控": "Browser Remote",
  "把局域网内的 iPad、平板或电脑浏览器变成第二块独立扩展屏幕，断开自动还原。": "Turn any iPad, tablet, or laptop browser on your LAN into an independent second extended monitor; automatically removed on disconnect.",
  "免装客户端，同局域网设备扫码或输入访问码即可用浏览器查看或操控本机画面。": "Zero-install remote desktop: scan the QR code or enter the PIN from any browser on the same LAN to view or control this computer.",
  "允许浏览器键鼠 / 触控操作": "Allow browser mouse, keyboard & touch input",
  "关闭时仅作为纯显示画面，防止平板误触操控本机": "When off, acts as a display-only screen to prevent accidental touch input",
  "前往安装虚拟屏": "Install Virtual Display",
  "开启无线副屏": "Start Wireless Display",
  "开启浏览器直连": "Start Browser Share",
  "停止共享": "Stop Sharing",
  "正在开启…": "Starting…",
  "正在停止…": "Stopping…",
  "等待扫码连接…": "Waiting for scan…",
  "已连接：1 台浏览器": "Connected: 1 browser",
  "局域网扫码连接二维码": "LAN QR code for browser connection",
  "局域网网卡地址": "LAN Network Interface",
  "直连链接（同局域网打开）": "Direct LAN URL",
  "复制链接": "Copy URL",
  "6 位访问码": "6-Digit PIN",
  "仅限当前局域网访问 · 画面与操控全程 WebRTC 端到端加密 · 停止或退出自动失效。": "LAN-only access · End-to-end encrypted via WebRTC · Revoked automatically when stopped or closed.",
  "本机尚未安装虚拟显示器驱动（Parsec VDD），开启扩展副屏时将自动回退为镜像模式；可在「设置 → 被控」一键安装。": "Virtual Display Driver (Parsec VDD) is not installed yet. Extended mode will fall back to mirroring until installed in Settings → Sharing.",
  "当前系统未检测到可用的虚拟显示器后端，开启无线扩展副屏时将自动回退为镜像模式。": "No virtual display backend detected on this OS; wireless extended mode will automatically fall back to mirroring.",
  "已开启无线扩展副屏，请用平板或手机扫码连接。": "Wireless extended display started. Scan the QR code from your tablet or phone.",
  "已开启浏览器直连，扫码或输入 6 位访问码即可连接。": "LAN browser share started. Scan the QR code or enter the 6-digit PIN.",
  "已停止浏览器直连共享，访问链接与虚拟副屏已关闭。": "Browser share stopped; access link and extended virtual display closed.",
  "已复制局域网直连链接。": "LAN direct URL copied.",
  "请手动复制链接。": "Please copy the URL manually.",
  "浏览器直连请求失败。": "Browser share request failed.",
  "无法读取浏览器直连状态。": "Unable to read browser share status.",
  "开启浏览器直连失败，请重试。": "Failed to start browser share; please try again.",
  "停止共享失败。": "Failed to stop browser share.",

  // Topbar Tools Menu & Simplified Card Menu
  "工具与更多": "Tools & More",
  "更多操作": "More Actions",
  "AI 枢纽（MCP）": "AI Hub (MCP)",
  "加密端口转发": "Encrypted Port Forwarding",
  "手动连接 / 配对链接": "Manual Connect / Pairing Link",
  "远程终端": "Remote Terminal",
  "端口转发…": "Port Forwarding…",
  "无界漫游布局…": "Borderless KVM Layout…",
});

const TEMPLATE_RULES = [
  [/^已记住\s*(\d+)\s*台已信任设备$/, (_, n) => `${n} trusted ${Number(n) === 1 ? "device" : "devices"} remembered`],
  [/^选择更新设备（(\d+)\s*台候选）$/, (_, n) => `Update Devices (${n} eligible)`],
  [/^发现新版\s*(v[\w.-]+)$/, (_, v) => `Update ${v} available`],
  [/^发现新版本\s*(v[\w.-]+)$/, (_, v) => `Update ${v} available`],
  [/^本机已安装\s*(v[\w.-]+)$/, (_, v) => `Installed ${v}`],
  [/^安装\s*(v[\w.-]+)$/, (_, v) => `Install ${v}`],
  [/^正在下载\s*(v[\w.-]+)…?$/, (_, v) => `Downloading ${v}…`],
  [/^发送进度\s*(\d+)%$/, (_, p) => `Sending ${p}%`],
  [/^正在发送\s+(.+?)…$/, (_, name) => `Sending ${name}…`],
  [/^(\d+)\s*台$/, (_, n) => `${n} ${Number(n) === 1 ? "device" : "devices"}`],
  [/^匹配\s*(\d+)\s*台$/, (_, n) => `${n} matched`],
  [/^(\d+)\/(\d+)\s*个文件$/, (_, a, b) => `${a}/${b} files`],
  [/^(\d+)\s*个文件$/, (_, n) => `${n} ${Number(n) === 1 ? "file" : "files"}`],
  [/^(\d+)\s*个文件夹\s*·\s*(\d+)\/(\d+)\s*个文件(?:\s*·\s*(.+))?$/, (_, d, a, b, extra) =>
    `${d} ${Number(d) === 1 ? "folder" : "folders"} · ${a}/${b} files${extra ? ` · ${extra}` : ""}`],
  [/^(\d+)\s*个文件夹\s*·\s*(\d+)\s*个文件$/, (_, d, f) =>
    `${d} ${Number(d) === 1 ? "folder" : "folders"} · ${f} ${Number(f) === 1 ? "file" : "files"}`],
  [/^(.+?)\s*→\s*(.+?)\s*局域网直传$/, (_, from, to) => `${from} → ${to} · Direct LAN`],
  [/^本机\s*→\s*(.+)$/, (_, to) => `This PC → ${to}`],
  [/^(.+?)\s*→\s*本机$/, (_, from) => `${from} → This PC`],
  [/^(.+?)\s*·\s*私有组网（需确认）$/, (_, addr) => `${addr} · Private Mesh (Approval Required)`],
  [/^画面正常，继续（(\d+)\s*秒）$/, (_, s) => `Screen OK, continue (${s}s)`],
  [/^分组：(.+)$/, (_, g) => `Group: ${g}`],
  [/^代理端口\s*(\d+)$/, (_, p) => `Proxy port ${p}`],
  [/^本机麦克风\s*·\s*(.+)$/, (_, rest) => `Local Mic · ${translateText(rest, "en")}`],
  [/^更多比例 \((\d+)\)$/, (_, n) => `More ratios (${n})`],
  [/^([0-9]+:[0-9]+) · 当前$/, (_, r) => `${r} · Current`],
  [/^([0-9]+:[0-9]+) · 原分辨率$/, (_, r) => `${r} · Original`],
  [/^(.+?)\s*·\s*离线$/, (_, head) => `${head} · Offline`],
  [/^松开即可发送文件到\s+(.+)$/, (_, name) => `Drop files to send to ${name}`],
  [/^松开即可发送到\s+(.+)$/, (_, name) => `Drop to send to ${name}`],
  [/^拖放到此处：批量发送给已勾选的\s*(\d+)\s*台电脑$/, (_, n) =>
    `Drop here to batch send to ${n} selected ${Number(n) === 1 ? "computer" : "computers"}`],
  [/^松开即可批量发送给\s*(\d+)\s*台电脑$/, (_, n) =>
    `Drop to batch send to ${n} ${Number(n) === 1 ? "computer" : "computers"}`],
  [/^已发送\s+(\d+)\s*个文件（含\s+(\d+)\s*个文件夹）到\s+(.+)$/, (_, f, d, name) =>
    `Sent ${f} ${Number(f) === 1 ? "file" : "files"} (${d} ${Number(d) === 1 ? "folder" : "folders"}) to ${name}`],
  [/^已发送\s+(\d+)\s*个文件到\s+(.+)$/, (_, f, name) =>
    `Sent ${f} ${Number(f) === 1 ? "file" : "files"} to ${name}`],
  [/^单次拖放文件数量超过上限（(\d+)\s*个），请压缩或分批发送$/, (_, n) => `Too many dropped files (limit ${n}); compress or send in smaller batches`],
  [/^每次最多发送\s+(\d+)\s*个文件$/, (_, n) => `Up to ${n} files can be sent at once`],
  [/^已发送\s+(\d+)\s*个文件（含\s+(\d+)\s*个文件夹），保存到对方(.+)$/, (_, f, d, dest) =>
    `Sent ${f} ${Number(f) === 1 ? "file" : "files"} (${d} ${Number(d) === 1 ? "folder" : "folders"}) to remote ${dest}`],
  [/^已发送\s+(\d+)\s*个文件，保存到对方(.+)$/, (_, f, dest) =>
    `Sent ${f} ${Number(f) === 1 ? "file" : "files"} to remote ${dest}`],
  [/^运行中\s*·\s*:(\d+)$/, (_, p) => `Running · :${p}`],
  [/^已开启\s*·\s*:(\d+)$/, (_, p) => `Enabled · :${p}`],
  [/^AI（来自\s*(.+?)）\s*→\s*(.+)$/, (_, caller, target) => `AI (from ${caller}) → ${target}`],
  [/^已撤销\s+(.+?)\s+的 AI 枢纽授权。$/, (_, name) => `Revoked AI Hub authorization for ${name}.`],
  [/^已将安全凭据加密同步到\s+(.+?)，直接复制下方安装提示词发给对方的 AI 即可。$/, (_, name) => `Encrypted credentials synced to ${name}. Copy the install prompt below and send it to their AI.`],
  [/^(.+?)\s*·\s*当前离线$/, (_, addr) => `${addr} · Offline`],
  [/^(.+?)\s*·\s*局域网在线$/, (_, addr) => `${addr} · Online on LAN`],
  [/^(.+?)\s*·\s*已连接$/, (_, addr) => `${addr} · Connected`],
  [/^AI 操控中\s*·\s*(.+)$/, (_, caller) => `AI Controlling · ${caller}`],
  [/^已更新 Hub 监听端口为\s*(\d+)。$/, (_, p) => `Hub listen port updated to ${p}.`],
  [/^调用方：(.+)$/, (_, caller) => `Caller: ${caller}`],
  [/^输入文本\s*\((\d+)\s*字符\)$/, (_, n) => `Type text (${n} chars)`],
  [/^按键\s+(.+)$/, (_, k) => `Press ${k}`],
  [/^快捷键\s+(.+)$/, (_, k) => `Hotkey ${k}`],
  [/^点击\s*\(([^)]+)\)$/, (_, c) => `Click (${c})`],
  [/^双击\s*\(([^)]+)\)$/, (_, c) => `Double-click (${c})`],
  [/^右键\s*\(([^)]+)\)$/, (_, c) => `Right-click (${c})`],
  [/^移动\s*\(([^)]+)\)$/, (_, c) => `Move (${c})`],
  [/^拖拽\s*\(([^)]+)\)$/, (_, c) => `Drag (${c})`],
  [/^总预算\s*([\d.]+)\s*Mbps\s*·\s*(\d+)\s*FPS$/, (_, mbps, fps) => `Budget ${mbps} Mbps · ${fps} FPS`],
  [/^单卡上限\s*(\d+)\s*kbps\s*·\s*最大宽度\s*(\d+)px$/, (_, kbps, w) => `Per-card cap ${kbps} kbps · Max width ${w}px`],
  [/^(\d+)\s*台已连接\s*·\s*视口\s*(\d+)\s*台$/, (_, total, vis) => `${total} Connected · ${vis} Visible`],
  [/^(\d+)\s*台已连接$/, (_, n) => `${n} Connected`],
  [/^(.+?)：H\.265\s*(首帧超时|解码异常|解码卡顿|画面异常)，已自动切换为 H\.264$/, (_, name) => `${name}: H.265 playback issue detected; switched to H.264 automatically`],
  [/^(.+?)：当前设备不支持 4:4:4 原色解码，已自动回退为 4:2:0$/, (_, name) => `${name}: 4:4:4 chroma decoding is unsupported on this device; switched to 4:2:0 automatically`],
  [/^(.+?)：已尝试 4:4:4 原色，但当前浏览器内核或对方显卡不支持 4:4:4 硬件编解码，已自动保持 4:2:0$/, (_, name) => `${name}: tried 4:4:4 chroma, but browser engine or remote GPU lacks hardware 4:4:4 support; keeping 4:2:0`],
  [/^正在重连\s+(.+?)\s*以应用编解码设置…$/, (_, name) => `Reconnecting to ${name} to apply codec settings…`],
  [/^(.+?)：已启用\s*(H\.26[45]\s+4:4:4)\s*原色模式$/, (_, name, badge) => `${name}: ${badge} chroma mode active`],
  [/^(.+?)：已重连，当前编码\s*(H\.26[45](?:\s+4:[24]:[04])?)$/, (_, name, badge) => `${name}: reconnected (${badge})`],
  [/^当前会话已生效：(H\.26[45]\s+4:4:4)\s*原色模式。$/, (_, badge) => `Active on current session: ${badge} chroma mode.`],
  [/^批量发送文件\s*\((\d+)\)…$/, (_, n) => `Batch Send Files (${n})…`],
  [/^发送中\s*(\d+)\/(\d+)$/, (_, a, b) => `Sending ${a}/${b}`],
  [/^批量发送：已送达\s*(\d+)\/(\d+)\s*·\s*发送中\s*(\d+)$/, (_, d, t, u) => `Batch send: ${d}/${t} delivered · ${u} sending`],
  [/^批量发送完成：已送达\s*(\d+)\s*台\s*·\s*失败\s*(\d+)\s*台$/, (_, d, e) => `Batch complete: ${d} delivered · ${e} failed`],
  [/^批量发送已停止：已送达\s*(\d+)\s*台\s*·\s*取消\s*(\d+)\s*台$/, (_, d, c) => `Batch stopped: ${d} delivered · ${c} canceled`],
  [/^批量发送完成：已送达\s*(\d+)\s*台$/, (_, d) => `Batch complete: ${d} delivered`],
  [/^已连接\s*(\d+)\s*台已配对设备，(\d+)\s*台未能连上$/, (_, ok, fail) => `Connected ${ok} paired ${Number(ok) === 1 ? "device" : "devices"}; ${fail} failed`],
  [/^正在连接\s+(.+?)…$/, (_, name) => `Connecting to ${name}…`],
  [/^选择\s+(.+)$/, (_, name) => `Select ${name}`],
  [/^断开\s+(.+)$/, (_, name) => `Disconnect ${name}`],
  [/^检测到敏感应用（(.+?)），已自动暂停 AI 保护账号安全，请机主接管确认$/, (_, app) => `Sensitive app detected (${app}) — AI auto-paused to protect your account; host confirmation required`],
  [/^正在重启\s+(.+?)，等待重新上线后自动重连…$/, (_, name) => `Restarting ${name}, waiting to reconnect automatically…`],
  [/^正在重启\s+(.+?)，请在重启完成后重新连接。$/, (_, name) => `Restarting ${name}; please reconnect once it is back online.`],
  [/^(.+?)\s+正在关机。$/, (_, name) => `${name} is shutting down.`],
  [/^锁屏失败：(.+)$/, (_, err) => `Lock screen failed: ${err}`],
  [/^重启失败：(.+)$/, (_, err) => `Restart failed: ${err}`],
  [/^关机失败：(.+)$/, (_, err) => `Shut down failed: ${err}`],
  [/^不支持的系统操作：(.+)$/, (_, action) => `Unsupported system action: ${action}`],
  [/^漫游中\s*→\s*(.+)$/, (_, name) => `Roaming → ${name}`],
  [/^已设置边缘防误触停留为\s*(\d+)\s*ms。$/, (_, ms) => `Edge crossing delay set to ${ms} ms.`],
  [/^已切换跨屏触发方式为「(.+)」。$/, (_, label) => `Edge trigger mode set to "${translateText(label, "en")}".`],
  [/^无界漫游已将键鼠切至\s*(.+?)，避免与当前远控窗口冲突；按 Ctrl\+Alt\+Home 或连按 3 次 Esc 立即回到本机$/, (_, name) =>
    `Borderless KVM switched input to ${name} to avoid conflict with this remote window; press Ctrl+Alt+Home or triple-tap Esc to return`],
  [/^(.+?)\s*·\s*已配对（在线）$/, (_, name) => `${name} · Paired (Online)`],
  [/^(.+?)\s*·\s*已配对（离线）$/, (_, name) => `${name} · Paired (Offline)`],
  [/^(.+?)\s*·\s*局域网（在线）$/, (_, name) => `${name} · LAN (Online)`],
  [/^(.+?)\s*·\s*已配对$/, (_, name) => `${name} · Paired`],
  [/^(.+?)\s*·\s*局域网$/, (_, name) => `${name} · LAN`],
  [/^文件管理\s*·\s*(.+?)（无画面模式）$/, (_, name) => `File Manager · ${name} (Headless)`],
  [/^远端文件\s*·\s*(.+)$/, (_, name) => `Remote Files · ${name}`],
  [/^(.+?)\s*·\s*文件管理（无画面）$/, (_, name) => `${name} · File Manager (Headless)`],
  [/^确认删除所选\s*(\d+)\s*项？（含文件夹，将递归删除）$/, (_, n) => `Confirm deleting ${n} selected ${Number(n) === 1 ? "item" : "items"}? (Includes folder — recursive delete)`],
  [/^确认删除所选\s*(\d+)\s*项？$/, (_, n) => `Confirm deleting ${n} selected ${Number(n) === 1 ? "item" : "items"}?`],
  [/^上传\s*→\s*\((\d+)\)$/, (_, n) => `Upload → (${n})`],
  [/^←\s*下载\s*\((\d+)\)$/, (_, n) => `← Download (${n})`],
  [/^共\s*(\d+)\s*项$/, (_, n) => `${n} ${Number(n) === 1 ? "item" : "items"}`],
  [/^已选\s*(\d+)\s*项$/, (_, n) => `${n} selected`],
  [/^监听中\s*·\s*(\d+)\s*条$/, (_, n) => `Listening · ${n} active`],
  [/^已保存\s*(\d+)\s*条$/, (_, n) => `${n} saved`],
  [/^已复制\s+(http:\/\/127\.0\.0\.1:\d+)$/, (_, url) => `Copied ${url}`],
  [/^已创建并监听\s+(http:\/\/127\.0\.0\.1:\d+)$/, (_, url) => `Created & listening on ${url}`],
  [/^本机端口\s*(\d+)\s*已被其他转发规则占用。?$/, (_, p) => `Local port ${p} is already used by another rule.`],
  [/^本机端口\s*(\d+)\s*为邻桌保留端口，请换用其他端口。?$/, (_, p) => `Local port ${p} is reserved by Linzhuo; choose another port.`],
  [/^出于安全限制，禁止转发远端敏感端口\s*(\d+)。?$/, (_, p) => `Forwarding sensitive remote port ${p} is blocked for security.`],
  [/^(.+?)\s*·\s*打开远程终端$/, (_, name) => `${name} · Open Remote Terminal`],
];

const SKIP_TAGS = new Set(["SCRIPT", "STYLE", "PRE", "CODE", "KBD", "TEXTAREA"]);
const ATTRS = ["title", "placeholder", "aria-label"];

const originalTextMap = new WeakMap();
const originalAttrMap = new WeakMap();

let currentPref = "system";
let currentLocale = "zh-CN";
let observer = null;
let applying = false;

export function normalizeLangPreference(value) {
  if (value === "en" || value === "zh-CN") return value;
  return "system";
}

export function resolveLocale(pref, navigatorLanguages) {
  const normalized = normalizeLangPreference(pref);
  if (normalized === "en" || normalized === "zh-CN") return normalized;
  const list = Array.isArray(navigatorLanguages)
    ? navigatorLanguages
    : typeof navigator !== "undefined"
      ? (Array.isArray(navigator.languages) && navigator.languages.length
          ? navigator.languages
          : navigator.language
            ? [navigator.language]
            : [])
      : [];
  const primary = String(list[0] || "").trim().toLowerCase();
  if (!primary) return "zh-CN";
  return primary.startsWith("zh") ? "zh-CN" : "en";
}

export function translateText(text, locale = currentLocale) {
  if (locale !== "en" || typeof text !== "string" || !text) return text;
  const trimmed = text.trim();
  if (!trimmed) return text;
  let translated = Object.prototype.hasOwnProperty.call(ZH_TO_EN, trimmed) ? ZH_TO_EN[trimmed] : null;
  if (translated === null) {
    for (const [pattern, formatter] of TEMPLATE_RULES) {
      const match = trimmed.match(pattern);
      if (match) {
        translated = formatter(...match);
        break;
      }
    }
  }
  if (translated === null || translated === trimmed) return text;
  const leading = text.slice(0, text.indexOf(trimmed));
  const trailing = text.slice(text.indexOf(trimmed) + trimmed.length);
  return leading + translated + trailing;
}

export function t(zhText) {
  return translateText(zhText, currentLocale);
}

export function getLocale() {
  return currentLocale;
}

export function getLangPreference() {
  return currentPref;
}

function shouldSkipElement(el) {
  if (!el || el.nodeType !== 1) return false;
  if (SKIP_TAGS.has(el.tagName)) return true;
  if (el.hasAttribute("data-i18n-ignore")) return true;
  return false;
}

function syncTextNode(node, locale) {
  const parent = node.parentElement;
  if (parent && shouldSkipElement(parent)) return;
  if (parent && parent.closest && parent.closest("pre, code, kbd, [data-i18n-ignore]")) return;

  const current = node.nodeValue || "";
  if (locale === "en") {
    const saved = originalTextMap.get(node);
    const source = saved !== undefined && translateText(saved, "en") === current ? saved : current;
    const next = translateText(source, "en");
    if (next !== source) {
      originalTextMap.set(node, source);
      if (current !== next) node.nodeValue = next;
    }
  } else {
    const saved = originalTextMap.get(node);
    if (saved !== undefined && current !== saved) {
      node.nodeValue = saved;
    }
  }
}

function syncElementAttrs(el, locale) {
  if (!el || el.nodeType !== 1 || shouldSkipElement(el)) return;
  let store = originalAttrMap.get(el);
  for (const attr of ATTRS) {
    if (!el.hasAttribute(attr)) continue;
    const current = el.getAttribute(attr) || "";
    if (locale === "en") {
      const saved = store?.[attr];
      const source = saved !== undefined && translateText(saved, "en") === current ? saved : current;
      const next = translateText(source, "en");
      if (next !== source) {
        if (!store) {
          store = {};
          originalAttrMap.set(el, store);
        }
        store[attr] = source;
        if (current !== next) el.setAttribute(attr, next);
      }
    } else if (store && Object.prototype.hasOwnProperty.call(store, attr)) {
      if (current !== store[attr]) el.setAttribute(attr, store[attr]);
    }
  }
}

export function translateSubtree(root, locale = currentLocale) {
  if (!root || typeof document === "undefined") return;
  const wasApplying = applying;
  applying = true;
  try {
    if (root.nodeType === 3) {
      syncTextNode(root, locale);
      return;
    }
    if (root.nodeType === 1) {
      if (shouldSkipElement(root)) return;
      syncElementAttrs(root, locale);
    }
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
    let node = walker.nextNode();
    while (node) {
      if (node.nodeType === 3) {
        syncTextNode(node, locale);
      } else if (node.nodeType === 1) {
        syncElementAttrs(node, locale);
      }
      node = walker.nextNode();
    }
  } finally {
    applying = wasApplying;
  }
}

function ensureObserver() {
  if (typeof MutationObserver === "undefined" || typeof document === "undefined" || !document.body) return;
  if (currentLocale !== "en") {
    if (observer) {
      observer.disconnect();
      observer = null;
    }
    return;
  }
  if (observer) return;
  observer = new MutationObserver((mutations) => {
    if (applying || currentLocale !== "en") return;
    for (const m of mutations) {
      if (m.type === "characterData") {
        translateSubtree(m.target, "en");
      } else if (m.type === "attributes" && m.target.nodeType === 1) {
        syncElementAttrs(m.target, "en");
      } else if (m.type === "childList") {
        for (const added of m.addedNodes) {
          translateSubtree(added, "en");
        }
      }
    }
  });
  observer.observe(document.body, {
    subtree: true,
    childList: true,
    characterData: true,
    attributes: true,
    attributeFilter: ATTRS,
  });
}

function syncLangButtons() {
  if (typeof document === "undefined") return;
  const buttons = document.querySelectorAll("[data-lang-value]");
  for (const btn of buttons) {
    btn.setAttribute("aria-checked", String(btn.dataset.langValue === currentPref));
  }
}

export function applyLocalePreference(pref, persist = false) {
  currentPref = normalizeLangPreference(pref);
  currentLocale = resolveLocale(currentPref);
  if (persist && typeof localStorage !== "undefined") {
    try {
      if (currentPref === "system") localStorage.removeItem(LANG_STORAGE_KEY);
      else localStorage.setItem(LANG_STORAGE_KEY, currentPref);
    } catch {
      // Ignore storage write errors.
    }
  }
  if (typeof document !== "undefined") {
    document.documentElement.lang = currentLocale;
    document.documentElement.dataset.lang = currentLocale;
    if (document.title === DEFAULT_TITLE_ZH || document.title === DEFAULT_TITLE_EN) {
      document.title = currentLocale === "en" ? DEFAULT_TITLE_EN : DEFAULT_TITLE_ZH;
    }
    if (document.body) {
      translateSubtree(document.body, currentLocale);
      ensureObserver();
    }
    syncLangButtons();
  }
  return currentLocale;
}

export function readStoredLangPreference() {
  if (typeof localStorage === "undefined") return "system";
  try {
    return normalizeLangPreference(localStorage.getItem(LANG_STORAGE_KEY));
  } catch {
    return "system";
  }
}

export function initializeI18n() {
  applyLocalePreference(readStoredLangPreference(), false);
  if (typeof document !== "undefined") {
    for (const btn of document.querySelectorAll("[data-lang-value]")) {
      btn.addEventListener("click", () => applyLocalePreference(btn.dataset.langValue, true));
    }
  }
}
