import { timeoutSignal } from "./compat.js";
import { getLocale } from "./i18n.js";

export const DEFAULT_MCP_COMMANDS = Object.freeze({
  windows: "%LOCALAPPDATA%\\Programs\\Linzhuo\\Linzhuo.exe",
  darwin: "/Applications/Linzhuo.app/Contents/MacOS/Linzhuo",
  linux: "linzhuo",
});

export function isWindowsUserProfilePath(raw) {
  return /^[a-z]:\\users\\[^\\]+\\/i.test(String(raw || "").trim());
}

export function normalizeTargetOS(raw) {
  const s = String(raw || "").trim().toLowerCase();
  if (s === "darwin" || s === "macos" || s === "mac" || s === "osx") return "darwin";
  if (s === "linux" || s === "ubuntu") return "linux";
  if (s === "windows" || s === "win" || s === "win32") return "windows";
  return "";
}

export function resolveCommandForOS(targetOS, localPlatform = "", defaultCommand = "") {
  const normTarget = normalizeTargetOS(targetOS) || "windows";
  const normLocal = normalizeTargetOS(localPlatform);
  const customCmd = String(defaultCommand || "").trim();
  if (customCmd && normLocal && normTarget === normLocal) {
    // Never embed a Host-specific Windows user profile path (e.g. C:\Users\HostUser\...)
    // into a prompt that may be pasted on another Windows machine with a different username.
    if (normTarget === "windows" && isWindowsUserProfilePath(customCmd)) {
      return DEFAULT_MCP_COMMANDS.windows;
    }
    return customCmd;
  }
  return DEFAULT_MCP_COMMANDS[normTarget] || DEFAULT_MCP_COMMANDS.windows;
}

export function buildAIInstallPrompt({
  os = "windows",
  hubName = "Linzhuo",
  localPlatform = "",
  defaultCommand = "",
  locale = "zh-CN",
} = {}) {
  const normOS = normalizeTargetOS(os) || "windows";
  const command = resolveCommandForOS(normOS, localPlatform, defaultCommand);
  const safeHubName = String(hubName || "Linzhuo").trim() || "Linzhuo";

  const isWindows = normOS === "windows";
  const isCustomWinCmd = isWindows && command !== DEFAULT_MCP_COMMANDS.windows && command !== "C:\\Program Files\\Linzhuo\\Linzhuo.exe";

  if (locale === "en") {
    const commandLine = isWindows
      ? (isCustomWinCmd
        ? `- Command: Auto-detect the local Linzhuo.exe path on this PC (check "${command}", "%LOCALAPPDATA%\\Programs\\Linzhuo\\Linzhuo.exe", or "C:\\Program Files\\Linzhuo\\Linzhuo.exe") and write the resolved absolute path`
        : `- Command: Auto-detect the local Linzhuo.exe path on this PC (check "%LOCALAPPDATA%\\Programs\\Linzhuo\\Linzhuo.exe" first, then "C:\\Program Files\\Linzhuo\\Linzhuo.exe") and write the expanded absolute path`)
      : `- Command: ${command}`;
    return [
      `Please configure and enable the "Linzhuo" MCP server in this AI client:`,
      `- Server name: linzhuo`,
      `- Transport: stdio`,
      commandLine,
      `- Args: ["mcp", "--hub", "auto"]`,
      `- Auth: No token, API key, or environment variables needed (Linzhuo has already saved credentials to the local protected config directory).`,
      ``,
      `After saving the MCP configuration, please verify in two steps:`,
      `1. Immediately run a quick local stdio JSON-RPC handshake (initialize + tools/call list_devices) against the configured command and args to confirm connectivity to the "${safeHubName}" Hub and list the available devices. (If it reports missing credentials, remind me to click Authorize for this PC in "${safeHubName}" -> Linzhuo -> Settings -> AI Hub.)`,
      `2. If this AI client hot-reloads newly added MCP servers, also call the linzhuo list_devices tool directly; otherwise let me know to refresh MCP Servers or open a new chat so the linzhuo tools become active.`,
    ].join("\n");
  }

  const commandLine = isWindows
    ? (isCustomWinCmd
      ? `- 启动命令：自动定位本机实际安装的 Linzhuo.exe 绝对路径（依次检查 ${command}、%LOCALAPPDATA%\\Programs\\Linzhuo\\Linzhuo.exe、C:\\Program Files\\Linzhuo\\Linzhuo.exe），写入展开后的本机真实绝对路径`
      : `- 启动命令：自动定位本机实际安装的 Linzhuo.exe 绝对路径（优先检查 %LOCALAPPDATA%\\Programs\\Linzhuo\\Linzhuo.exe，其次 C:\\Program Files\\Linzhuo\\Linzhuo.exe），写入展开后的本机真实绝对路径`)
    : `- 启动命令：${command}`;

  return [
    `请帮我在当前 AI 工具中配置并启用「邻桌 Linzhuo」MCP 服务，参数如下：`,
    `- 服务名称：linzhuo`,
    `- 传输方式：stdio`,
    commandLine,
    `- 启动参数：["mcp", "--hub", "auto"]`,
    `- 认证说明：无需任何 Token、API Key 或环境变量（凭据已由邻桌自动存入本机受保护配置目录）`,
    ``,
    `配置完成后，请按以下两步验证：`,
    `1. 先直接用本地进程以 stdio JSON-RPC 发送一次 initialize 和 tools/call（list_devices）测试上述命令，确认已连通「${safeHubName}」主控枢纽并列出可操控设备（若提示缺少凭据，请提醒我先在「${safeHubName}」的邻桌「设置 → AI 枢纽」中对本机点击「一键授权」）。`,
    `2. 如果当前 AI 客户端支持热加载新 MCP，直接调用 linzhuo 的 list_devices 工具；如果新写入的 MCP 需重载才能生效，请告知我在客户端刷新 MCP 服务或新开对话即可使用。`,
  ].join("\n");
}

function hubAuthKey() {
  if (typeof location === "undefined") return "";
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function hubRequest(path, payload, signal) {
  const key = hubAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  if (payload !== undefined && payload !== null) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch(
    "/api/hub/" + path,
    payload !== undefined && payload !== null
      ? { method: "POST", headers, body: JSON.stringify(payload), signal }
      : { headers, signal },
  );
  let result = null;
  try {
    result = await response.json();
  } catch {
    result = null;
  }
  if (!response.ok) {
    const err = new Error(result?.error || "AI 跨机枢纽请求失败。");
    err.status = response.status;
    err.snapshot = result;
    throw err;
  }
  return result;
}

async function copyText(text) {
  const key = hubAuthKey();
  try {
    if (key && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", text, key);
      return true;
    }
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    try {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.append(ta);
      ta.select();
      const ok = document.execCommand("copy");
      ta.remove();
      return Boolean(ok);
    } catch {
      return false;
    }
  }
}

function formatOSLabel(osName) {
  const norm = normalizeTargetOS(osName);
  if (norm === "darwin") return "macOS";
  if (norm === "linux") return "Linux";
  if (norm === "windows") return "Windows";
  return "";
}

let mountedInstance = null;

export function mountHubSettings() {
  if (mountedInstance) return mountedInstance;
  if (typeof document === "undefined") return null;

  const pane = document.querySelector('[data-settings-pane="ai-hub"]');
  const tabBtn = document.querySelector('[data-settings-tab="ai-hub"]');
  if (!pane) return null;

  const authKey = hubAuthKey();
  if (!authKey) {
    if (tabBtn) tabBtn.hidden = true;
    return null;
  }

  const navDot = document.querySelector("#nav-aihub-dot");
  const activeCard = pane.querySelector("#aihub-active-card");
  const activeCount = pane.querySelector("#aihub-active-count");
  const activeList = pane.querySelector("#aihub-active-list");

  const statusBadge = pane.querySelector("#aihub-status-badge");
  const fieldset = pane.querySelector("#aihub-fieldset");
  const enabledInput = pane.querySelector("#aihub-enabled");
  const readOnlyInput = pane.querySelector("#aihub-readonly");
  const autoPauseInput = pane.querySelector("#aihub-autopause");
  const msgEl = pane.querySelector("#aihub-msg");
  const warningsEl = pane.querySelector("#aihub-warnings");

  const peersRefreshBtn = pane.querySelector("#aihub-peers-refresh");
  const peerList = pane.querySelector("#aihub-peer-list");
  const peersEmpty = pane.querySelector("#aihub-peers-empty");

  const osButtons = Array.from(pane.querySelectorAll("[data-aihub-os]"));
  const copyPromptBtn = pane.querySelector("#aihub-copy-prompt");
  const copyPromptFeedback = pane.querySelector("#aihub-copy-prompt-feedback");
  const promptPreview = pane.querySelector("#aihub-prompt-preview");

  const portInput = pane.querySelector("#aihub-port");
  const savePortBtn = pane.querySelector("#aihub-save-port");
  const rotateBtn = pane.querySelector("#aihub-rotate");
  const manualUriBox = pane.querySelector("#aihub-manual-uri-box");
  const manualCmdEl = pane.querySelector("#aihub-manual-cmd");
  const copyLinkBtn = pane.querySelector("#aihub-copy-link");
  const copyCmdBtn = pane.querySelector("#aihub-copy-cmd");

  let currentSnap = null;
  let currentDelegations = [];
  const navPlatform = typeof navigator !== "undefined" ? String(navigator.platform || "") : "";
  let selectedOS = normalizeTargetOS(navPlatform.includes("Mac") ? "darwin" : navPlatform.includes("Linux") ? "linux" : "windows") || "windows";
  let userPickedOS = false;
  let busy = false;
  let copyFeedbackTimer = 0;
  const syncingPeers = new Set();

  function showMsg(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    msgEl.dataset.error = String(Boolean(isError));
    msgEl.hidden = !text;
  }

  function showWarnings(warnings) {
    if (!warningsEl) return;
    const list = Array.isArray(warnings) ? warnings.filter(Boolean) : [];
    if (!list.length) {
      warningsEl.textContent = "";
      warningsEl.hidden = true;
      return;
    }
    warningsEl.textContent = list.join("；");
    warningsEl.hidden = false;
  }

  function updateNavDot() {
    if (!navDot) return;
    const activeTasks = currentDelegations.length > 0;
    const running = Boolean(currentSnap?.enabled && currentSnap?.running);
    navDot.hidden = !activeTasks && !running;
    navDot.dataset.active = String(activeTasks);
  }

  function renderPromptPreview() {
    for (const btn of osButtons) {
      btn.setAttribute("aria-checked", String(btn.dataset.aihubOs === selectedOS));
    }
    if (!promptPreview) return;
    const prompt = buildAIInstallPrompt({
      os: selectedOS,
      hubName: currentSnap?.hubName || "Linzhuo",
      localPlatform: currentSnap?.platform || "",
      defaultCommand: currentSnap?.defaultCommand || "",
      locale: getLocale(),
    });
    promptPreview.value = prompt;
  }

  function renderActiveDelegations(sessions) {
    const items = Array.isArray(sessions) ? sessions : [];
    currentDelegations = items;
    updateNavDot();
    if (!activeCard || !activeList || !activeCount) return;

    activeCount.textContent = String(items.length);
    activeCard.hidden = items.length === 0;
    if (items.length === 0) {
      activeList.replaceChildren();
      return;
    }

    const frag = new DocumentFragment();
    for (const s of items) {
      const li = document.createElement("li");
      li.className = "hub-delegation-item aihub-task-item";

      const meta = document.createElement("div");
      meta.className = "hub-delegation-meta";
      const top = document.createElement("div");
      top.className = "hub-delegation-top";

      const title = document.createElement("strong");
      const callerLabel = s.caller || "AI";
      const targetLabel = s.deviceName || s.deviceId;
      title.textContent = `AI（来自 ${callerLabel}）→ ${targetLabel}`;

      const pill = document.createElement("span");
      pill.className = "perm-pill";
      pill.dataset.state = s.paused ? "warn" : "ok";
      pill.textContent = s.paused ? "已暂停" : "运行中";
      top.append(title, pill);

      const sub = document.createElement("span");
      sub.className = "hub-delegation-sub";
      sub.textContent = s.paused
        ? (s.pausedReason || "等待机主恢复")
        : (s.lastAction || "正在执行委派任务");
      meta.append(top, sub);

      const actions = document.createElement("div");
      actions.className = "hub-delegation-actions";

      const viewBtn = document.createElement("button");
      viewBtn.type = "button";
      viewBtn.className = "btn-subtle btn-xs";
      viewBtn.textContent = "切去查看";
      viewBtn.addEventListener("click", () => {
        window.dispatchEvent(new CustomEvent("linzhuo:hub-focus-device", { detail: { deviceId: s.deviceId } }));
      });

      const toggleBtn = document.createElement("button");
      toggleBtn.type = "button";
      toggleBtn.className = s.paused ? "btn-primary btn-xs" : "btn-subtle btn-xs";
      toggleBtn.textContent = s.paused ? "继续" : "暂停";
      toggleBtn.addEventListener("click", () => void doIntervene(s.deviceId, s.paused ? "resume" : "pause"));

      const stopBtn = document.createElement("button");
      stopBtn.type = "button";
      stopBtn.className = "btn-danger-subtle btn-xs";
      stopBtn.textContent = "终止";
      stopBtn.addEventListener("click", () => void doIntervene(s.deviceId, "terminate"));

      actions.append(viewBtn, toggleBtn, stopBtn);
      li.append(meta, actions);
      frag.append(li);
    }
    activeList.replaceChildren(frag);
  }

  function renderPeers(snap) {
    if (!peerList || !peersEmpty) return;
    const hubRunning = Boolean(snap?.enabled && snap?.running);
    const frag = new DocumentFragment();

    // Row 1: Local machine (always auto-ready once Hub is turned on)
    const localLi = document.createElement("li");
    localLi.className = "aihub-peer-row is-local";

    const localInfo = document.createElement("div");
    localInfo.className = "aihub-peer-info";
    const localTop = document.createElement("div");
    localTop.className = "aihub-peer-title-row";
    const localName = document.createElement("strong");
    localName.textContent = snap?.hubName || "本机";
    const localOsTag = formatOSLabel(snap?.platform);
    localTop.append(localName);
    if (localOsTag) {
      const osPill = document.createElement("span");
      osPill.className = "aihub-os-chip";
      osPill.setAttribute("data-i18n-ignore", "");
      osPill.textContent = localOsTag;
      localTop.append(osPill);
    }
    const localSub = document.createElement("span");
    localSub.className = "aihub-peer-sub";
    localSub.textContent = hubRunning && snap?.localSaved
      ? "本机安全凭据已自动保存，可直接安装 MCP"
      : "开启上方枢纽开关后，本机将自动保存安全凭据";
    localInfo.append(localTop, localSub);

    const localRight = document.createElement("div");
    localRight.className = "aihub-peer-actions";
    const localPill = document.createElement("span");
    localPill.className = "perm-pill";
    localPill.dataset.state = hubRunning && snap?.localSaved ? "ok" : "checking";
    localPill.textContent = hubRunning && snap?.localSaved ? "本机 · 已自动就绪" : "本机 · 未开启";
    localRight.append(localPill);
    localLi.append(localInfo, localRight);
    frag.append(localLi);

    const peers = Array.isArray(snap?.syncablePeers) ? snap.syncablePeers : [];
    peersEmpty.hidden = peers.length > 0;

    for (const peer of peers) {
      const li = document.createElement("li");
      li.className = "aihub-peer-row";
      li.dataset.peerId = peer.id;

      const info = document.createElement("div");
      info.className = "aihub-peer-info";
      const top = document.createElement("div");
      top.className = "aihub-peer-title-row";

      const dot = document.createElement("span");
      dot.className = "aihub-peer-dot";
      dot.dataset.online = String(Boolean(peer.online));
      dot.setAttribute("aria-hidden", "true");

      const nameEl = document.createElement("strong");
      nameEl.textContent = peer.name || peer.id;
      top.append(dot, nameEl);

      const osLabel = formatOSLabel(peer.os);
      if (osLabel) {
        const osChip = document.createElement("span");
        osChip.className = "aihub-os-chip";
        osChip.setAttribute("data-i18n-ignore", "");
        osChip.textContent = osLabel;
        top.append(osChip);
      }

      const sub = document.createElement("span");
      sub.className = "aihub-peer-sub";
      const subParts = [];
      if (peer.address) subParts.push(peer.address);
      if (!peer.online) subParts.push("当前离线");
      else if (peer.connected) subParts.push("已连接");
      else subParts.push("局域网在线");
      sub.textContent = subParts.join(" · ");
      info.append(top, sub);

      const actions = document.createElement("div");
      actions.className = "aihub-peer-actions";
      const isSyncing = syncingPeers.has(peer.id);
      const canSync = Boolean(peer.canSync || peer.hasOwnerInvite || peer.connected);

      if (peer.authorized) {
        const badge = document.createElement("span");
        badge.className = "perm-pill";
        badge.dataset.state = "ok";
        badge.textContent = "已授权";

        const resyncBtn = document.createElement("button");
        resyncBtn.type = "button";
        resyncBtn.className = "btn-subtle btn-xs";
        resyncBtn.textContent = isSyncing ? "同步中…" : "重新同步";
        resyncBtn.disabled = isSyncing || !hubRunning || !canSync;
        resyncBtn.addEventListener("click", () => void doSyncPeer(peer, false));

        const revokeBtn = document.createElement("button");
        revokeBtn.type = "button";
        revokeBtn.className = "btn-danger-subtle btn-xs";
        revokeBtn.textContent = "撤销";
        revokeBtn.disabled = isSyncing;
        revokeBtn.addEventListener("click", () => void doSyncPeer(peer, true));

        actions.append(badge, resyncBtn, revokeBtn);
      } else if (canSync) {
        const authBtn = document.createElement("button");
        authBtn.type = "button";
        authBtn.className = "btn-primary btn-xs";
        authBtn.textContent = isSyncing ? "授权中…" : "一键授权";
        authBtn.disabled = isSyncing || !hubRunning;
        if (!hubRunning) {
          authBtn.title = "请先开启 AI 跨机枢纽";
        }
        authBtn.addEventListener("click", () => void doSyncPeer(peer, false));
        actions.append(authBtn);
      } else {
        const hintPill = document.createElement("span");
        hintPill.className = "perm-pill";
        hintPill.dataset.state = "checking";
        hintPill.textContent = "连接后可授权";
        hintPill.title = "请先在首页连接该设备（或用配对链接配对），即可一键推送加密凭据";
        actions.append(hintPill);
      }

      li.append(info, actions);
      frag.append(li);
    }

    peerList.replaceChildren(frag);
  }

  function renderSnapshot(snap) {
    if (!snap) return;
    currentSnap = snap;

    if (!userPickedOS) {
      const peerOS = Array.isArray(snap.syncablePeers)
        ? snap.syncablePeers.find((p) => p.authorized && normalizeTargetOS(p.os))?.os
        : "";
      const autoOS = normalizeTargetOS(peerOS) || normalizeTargetOS(snap.platform) || selectedOS;
      selectedOS = autoOS;
    }

    if (enabledInput) enabledInput.checked = Boolean(snap.enabled);
    if (readOnlyInput) readOnlyInput.checked = Boolean(snap.readOnly);
    if (autoPauseInput) autoPauseInput.checked = Boolean(snap.autoPause);
    if (portInput && document.activeElement !== portInput && snap.port) {
      portInput.value = String(snap.port);
    }

    if (statusBadge) {
      if (snap.running) {
        statusBadge.textContent = snap.localSaved ? "已开启 · 本机已自动就绪" : `已开启 · :${snap.port}`;
        statusBadge.dataset.state = "ok";
      } else if (snap.error) {
        statusBadge.textContent = "启动失败";
        statusBadge.dataset.state = "warn";
      } else {
        statusBadge.textContent = "未开启";
        statusBadge.dataset.state = "checking";
      }
    }

    const hasLink = Boolean(snap.enabled && snap.running && snap.hubLink);
    if (manualUriBox) manualUriBox.hidden = !hasLink;
    if (hasLink && manualCmdEl) {
      const maskedLink = snap.hubLink.replace(/#[0-9a-f]+$/i, "#••••••••");
      const cmdBin = snap.platform === "windows" ? "Linzhuo.exe" : "linzhuo";
      manualCmdEl.textContent = `${cmdBin} mcp --save-hub "${maskedLink}"`;
    }

    showWarnings(snap.syncWarnings);
    renderPeers(snap);
    renderPromptPreview();
    renderActiveDelegations(snap.activeDelegations);
  }

  async function doIntervene(deviceId, action) {
    try {
      const res = await hubRequest("intervene", { deviceId, action }, timeoutSignal(6000));
      if (Array.isArray(res?.sessions)) {
        renderActiveDelegations(res.sessions);
      }
    } catch (err) {
      showMsg(err?.message || "操作 AI 委派任务失败。", true);
    }
  }

  async function doSyncPeer(peer, revoke) {
    if (!peer?.id || syncingPeers.has(peer.id)) return;
    syncingPeers.add(peer.id);
    if (currentSnap) renderPeers(currentSnap);
    showMsg("");
    try {
      const snap = await hubRequest(
        "sync-peer",
        {
          id: peer.id,
          name: peer.name || "",
          address: peer.address || "",
          os: peer.os || "",
          revoke: Boolean(revoke),
        },
        timeoutSignal(10000),
      );
      if (!revoke) {
        const peerOS = normalizeTargetOS(peer.os);
        if (peerOS) {
          selectedOS = peerOS;
        }
      }
      renderSnapshot(snap);
      const label = peer.name || peer.id;
      showMsg(
        revoke
          ? `已撤销 ${label} 的 AI 枢纽授权。`
          : `已将安全凭据加密同步到 ${label}，直接复制下方安装提示词发给对方的 AI 即可。`,
        false,
      );
    } catch (err) {
      if (err?.snapshot) renderSnapshot(err.snapshot);
      showMsg(err?.message || "同步设备授权失败。", true);
    } finally {
      syncingPeers.delete(peer.id);
      if (currentSnap) renderPeers(currentSnap);
    }
  }

  async function syncHub(payload = null, successText = "", { quiet = false } = {}) {
    if (busy) return;
    busy = true;
    if (fieldset) fieldset.disabled = true;
    try {
      const snap = await hubRequest("config", payload, timeoutSignal(8500));
      renderSnapshot(snap);
      if (snap.error) {
        if (!quiet) showMsg(snap.error, true);
      } else if (successText) {
        showMsg(successText, false);
      } else if (!payload && !quiet) {
        showMsg("");
      }
    } catch (err) {
      if (err?.snapshot) renderSnapshot(err.snapshot);
      if (!quiet) {
        showMsg(err?.message || "无法读取 AI 枢纽配置。", true);
      }
    } finally {
      if (fieldset) fieldset.disabled = false;
      busy = false;
    }
  }

  enabledInput?.addEventListener("change", () => {
    const enabled = enabledInput.checked;
    void syncHub(
      { enabled },
      enabled ? "已开启 AI 跨机枢纽，本机安全凭据已自动就绪。" : "已关闭 AI 跨机枢纽。",
    );
  });

  readOnlyInput?.addEventListener("change", () => {
    void syncHub(
      { readOnly: readOnlyInput.checked },
      readOnlyInput.checked ? "已开启仅只读观屏模式。" : "已允许授权 AI 执行键鼠操作。",
    );
  });

  autoPauseInput?.addEventListener("change", () => {
    void syncHub(
      { autoPause: autoPauseInput.checked },
      autoPauseInput.checked ? "已开启新委派默认暂停。" : "已关闭新委派默认暂停。",
    );
  });

  peersRefreshBtn?.addEventListener("click", () => {
    void syncHub(null, "已刷新设备列表。");
  });

  for (const btn of osButtons) {
    btn.addEventListener("click", () => {
      const next = normalizeTargetOS(btn.dataset.aihubOs);
      if (!next) return;
      selectedOS = next;
      userPickedOS = true;
      renderPromptPreview();
    });
  }

  copyPromptBtn?.addEventListener("click", async () => {
    const prompt = promptPreview?.value || buildAIInstallPrompt({
      os: selectedOS,
      hubName: currentSnap?.hubName || "Linzhuo",
      localPlatform: currentSnap?.platform || "",
      defaultCommand: currentSnap?.defaultCommand || "",
      locale: getLocale(),
    });
    const ok = await copyText(prompt);
    if (copyPromptFeedback) {
      clearTimeout(copyFeedbackTimer);
      copyPromptFeedback.textContent = ok ? "已复制，直接发给 AI 即可" : "复制失败";
      copyPromptFeedback.dataset.error = String(!ok);
      copyPromptFeedback.hidden = false;
      copyFeedbackTimer = setTimeout(() => {
        copyPromptFeedback.hidden = true;
      }, 2800);
    }
  });

  savePortBtn?.addEventListener("click", () => {
    const port = Number(portInput?.value);
    if (!Number.isInteger(port) || port < 1 || port > 65535 || (port >= 48731 && port <= 48735)) {
      showMsg("Hub 端口需在 1–65535 之间，且需避开邻桌保留端口 48731–48735。", true);
      return;
    }
    void syncHub({ port }, `已更新 Hub 监听端口为 ${port}。`);
  });

  rotateBtn?.addEventListener("click", () => {
    void syncHub(
      { rotateToken: true },
      "已轮换加密凭据，本机已自动更新并已尝试同步给在线授权设备。",
    );
  });

  copyLinkBtn?.addEventListener("click", async () => {
    if (!currentSnap?.hubLink) return;
    const ok = await copyText(currentSnap.hubLink);
    showMsg(ok ? "已复制备用手动 URI，请勿粘贴到 AI 对话框。" : "复制失败，请稍后重试。", !ok);
  });

  copyCmdBtn?.addEventListener("click", async () => {
    if (!currentSnap?.hubLink) return;
    const cmdBin = currentSnap.platform === "windows" ? "Linzhuo.exe" : "linzhuo";
    const ok = await copyText(`${cmdBin} mcp --save-hub "${currentSnap.hubLink}"`);
    showMsg(ok ? "已复制终端保存命令，请在目标设备本地终端运行。" : "复制失败，请稍后重试。", !ok);
  });

  window.addEventListener("linzhuo:hub-delegations", (event) => {
    if (Array.isArray(event?.detail?.sessions)) {
      renderActiveDelegations(event.detail.sessions);
    }
  });

  // Keep prompt preview synced when user switches UI language live.
  if (typeof MutationObserver !== "undefined" && document.documentElement) {
    new MutationObserver(() => renderPromptPreview()).observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-lang", "lang"],
    });
  }

  renderPromptPreview();
  // Quiet initial fetch so the nav dot reflects live Hub state immediately on launch.
  void syncHub(null, "", { quiet: true });

  mountedInstance = {
    load() {
      void syncHub(null);
    },
  };
  return mountedInstance;
}
