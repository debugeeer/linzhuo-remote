import { timeoutSignal } from "./compat.js";
import { getLocale } from "./i18n.js";

export const DEFAULT_LOCAL_MCP_URL = "http://127.0.0.1:48738/mcp";

export function normalizeTargetOS(raw) {
  const s = String(raw || "").trim().toLowerCase();
  if (s === "darwin" || s === "macos" || s === "mac" || s === "osx") return "darwin";
  if (s === "linux" || s === "ubuntu") return "linux";
  if (s === "windows" || s === "win" || s === "win32") return "windows";
  return "";
}

export function buildAIInstallPrompt({
  mcpUrl = DEFAULT_LOCAL_MCP_URL,
  locale = "zh-CN",
} = {}) {
  const url = String(mcpUrl || "").trim() || DEFAULT_LOCAL_MCP_URL;
  if (locale === "en") {
    return `Please add and enable the "Linzhuo" MCP server: name "linzhuo", Streamable HTTP URL ${url} (no token or binary path needed).`;
  }
  return `请帮我添加并启用「邻桌 Linzhuo」MCP 服务：名称 linzhuo，Streamable HTTP 地址 ${url}（无需密钥或程序路径）。`;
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

function basenameOfPath(p) {
  const s = String(p || "").trim();
  if (!s) return "";
  const parts = s.split(/[\\/]/);
  return parts[parts.length - 1] || s;
}

function clientStatusBadge(client) {
  if (client.configured && client.upToDate) {
    return { text: "已接入", state: "ok" };
  }
  if (client.configured) {
    return { text: "可一键更新", state: "warn" };
  }
  return { text: "未接入", state: "checking" };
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
  const sensitiveGuardInput = pane.querySelector("#aihub-sensitive-guard");
  const msgEl = pane.querySelector("#aihub-msg");
  const warningsEl = pane.querySelector("#aihub-warnings");

  const peersRefreshBtn = pane.querySelector("#aihub-peers-refresh");
  const peerList = pane.querySelector("#aihub-peer-list");
  const peersEmpty = pane.querySelector("#aihub-peers-empty");

  const localMCPBadge = pane.querySelector("#aihub-local-mcp-badge");
  const localMCPDesc = pane.querySelector("#aihub-local-mcp-desc");
  const clientsList = pane.querySelector("#aihub-clients-list");
  const clientsEmpty = pane.querySelector("#aihub-clients-empty");
  const clientsApplyBtn = pane.querySelector("#aihub-clients-apply");
  const clientsRefreshBtn = pane.querySelector("#aihub-clients-refresh");
  const clientsMsg = pane.querySelector("#aihub-clients-msg");

  const copyPromptBtn = pane.querySelector("#aihub-copy-prompt");
  const copyPromptFeedback = pane.querySelector("#aihub-copy-prompt-feedback");
  const promptPreview = pane.querySelector("#aihub-prompt-preview");

  const portInput = pane.querySelector("#aihub-port");
  const savePortBtn = pane.querySelector("#aihub-save-port");
  const sensitiveExtraInput = pane.querySelector("#aihub-sensitive-extra");
  const sensitiveAllowInput = pane.querySelector("#aihub-sensitive-allow");
  const saveGuardRulesBtn = pane.querySelector("#aihub-save-guard-rules");
  const auditRefreshBtn = pane.querySelector("#aihub-audit-refresh");
  const auditList = pane.querySelector("#aihub-audit-list");
  const auditEmpty = pane.querySelector("#aihub-audit-empty");
  const rotateBtn = pane.querySelector("#aihub-rotate");
  const manualUriBox = pane.querySelector("#aihub-manual-uri-box");
  const manualCmdEl = pane.querySelector("#aihub-manual-cmd");
  const copyLinkBtn = pane.querySelector("#aihub-copy-link");
  const copyCmdBtn = pane.querySelector("#aihub-copy-cmd");

  // Target-PC confirmation modal elements
  const setupBackdrop = document.querySelector("#ai-setup-backdrop");
  const setupCloseBtn = document.querySelector("#ai-setup-close");
  const setupTitle = document.querySelector("#ai-setup-title");
  const setupEndpoint = document.querySelector("#ai-setup-endpoint");
  const setupDesc = document.querySelector("#ai-setup-desc");
  const setupClientsList = document.querySelector("#ai-setup-clients-list");
  const setupClientsEmpty = document.querySelector("#ai-setup-clients-empty");
  const setupApplyBtn = document.querySelector("#ai-setup-apply");
  const setupDismissBtn = document.querySelector("#ai-setup-dismiss");
  const setupMsg = document.querySelector("#ai-setup-msg");
  const setupCopyPromptBtn = document.querySelector("#ai-setup-copy-prompt");
  const setupCopyFeedback = document.querySelector("#ai-setup-copy-feedback");
  const setupPromptPreview = document.querySelector("#ai-setup-prompt-preview");

  let currentSnap = null;
  let currentLocalMCP = null;
  let currentDelegations = [];
  let activePromptID = "";
  let busy = false;
  let clientBusy = false;
  let copyFeedbackTimer = 0;
  let modalCopyFeedbackTimer = 0;
  const syncingPeers = new Set();

  function showMsg(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    msgEl.dataset.error = String(Boolean(isError));
    msgEl.hidden = !text;
  }

  function showClientsMsg(text = "", isError = false) {
    if (!clientsMsg) return;
    clientsMsg.textContent = text;
    clientsMsg.dataset.error = String(Boolean(isError));
    clientsMsg.hidden = !text;
  }

  function showSetupMsg(text = "", isError = false) {
    if (!setupMsg) return;
    setupMsg.textContent = text;
    setupMsg.dataset.error = String(Boolean(isError));
    setupMsg.hidden = !text;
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
    const running = Boolean(currentSnap?.enabled && currentSnap?.running) || Boolean(currentLocalMCP?.ready);
    navDot.hidden = !activeTasks && !running;
    navDot.dataset.active = String(activeTasks);
  }

  function activeMCPURL() {
    return currentLocalMCP?.url || DEFAULT_LOCAL_MCP_URL;
  }

  function renderPromptPreviews() {
    const prompt = buildAIInstallPrompt({
      mcpUrl: activeMCPURL(),
      locale: getLocale(),
    });
    if (promptPreview) promptPreview.value = prompt;
    if (setupPromptPreview) setupPromptPreview.value = prompt;
  }

  function renderClientChecklist(listEl, emptyEl, applyBtn, clients, { allowRemove = false, precheckAll = false } = {}) {
    if (!listEl || !emptyEl) return;
    const detected = (Array.isArray(clients) ? clients : []).filter((c) => c && c.detected);
    emptyEl.hidden = detected.length > 0;
    if (applyBtn) {
      applyBtn.disabled = clientBusy || detected.length === 0;
    }

    const frag = new DocumentFragment();
    for (const c of detected) {
      const li = document.createElement("li");
      li.className = "aihub-client-row";
      li.dataset.clientId = c.id;

      const label = document.createElement("label");
      label.className = "aihub-client-check";

      const checkbox = document.createElement("input");
      checkbox.type = "checkbox";
      checkbox.value = c.id;
      checkbox.disabled = clientBusy;
      // Pre-check detected clients that are not yet up-to-date (or all when requested and none pending).
      checkbox.checked = precheckAll ? true : (!c.configured || !c.upToDate);

      const info = document.createElement("span");
      info.className = "aihub-client-info";
      const titleRow = document.createElement("span");
      titleRow.className = "aihub-peer-title-row";
      const nameStrong = document.createElement("strong");
      nameStrong.setAttribute("data-i18n-ignore", "");
      nameStrong.textContent = c.name || c.id;
      const modeChip = document.createElement("span");
      modeChip.className = "aihub-os-chip";
      modeChip.setAttribute("data-i18n-ignore", "");
      modeChip.textContent = c.transport === "stdio" ? "stdio" : "HTTP";
      titleRow.append(nameStrong, modeChip);

      const sub = document.createElement("span");
      sub.className = "aihub-client-sub";
      sub.setAttribute("data-i18n-ignore", "");
      sub.textContent = basenameOfPath(c.configPath);
      sub.title = c.configPath || "";
      info.append(titleRow, sub);
      label.append(checkbox, info);

      const right = document.createElement("div");
      right.className = "aihub-peer-actions";
      const badgeInfo = clientStatusBadge(c);
      const pill = document.createElement("span");
      pill.className = "perm-pill";
      pill.dataset.state = badgeInfo.state;
      pill.textContent = badgeInfo.text;
      right.append(pill);

      if (allowRemove && c.configured) {
        const rmBtn = document.createElement("button");
        rmBtn.type = "button";
        rmBtn.className = "btn-danger-subtle btn-xs";
        rmBtn.textContent = "移除";
        rmBtn.disabled = clientBusy;
        rmBtn.addEventListener("click", () => void doRemoveClient(c));
        right.append(rmBtn);
      }

      li.append(label, right);
      frag.append(li);
    }
    listEl.replaceChildren(frag);

    if (applyBtn) {
      const updateBtnState = () => {
        const checkedCount = listEl.querySelectorAll('input[type="checkbox"]:checked').length;
        applyBtn.disabled = clientBusy || checkedCount === 0;
      };
      listEl.onchange = updateBtnState;
      updateBtnState();
    }
  }

  function renderLocalMCP(localMcp) {
    if (!localMcp) return;
    currentLocalMCP = localMcp;
    updateNavDot();

    const url = localMcp.url || DEFAULT_LOCAL_MCP_URL;
    if (localMCPBadge) {
      if (localMcp.ready) {
        localMCPBadge.textContent = localMcp.hubName
          ? `已就绪 · ${localMcp.hubName}`
          : "已就绪";
        localMCPBadge.dataset.state = "ok";
      } else {
        localMCPBadge.textContent = "未就绪";
        localMCPBadge.dataset.state = "checking";
      }
    }
    if (localMCPDesc) {
      localMCPDesc.textContent = localMcp.ready
        ? `本机 MCP 接口 ${url} 已就绪。勾选下方 AI 客户端一键写入配置，无需关心安装路径。`
        : "开启上方枢纽开关，或在主控机点击「一键授权」后，本机 MCP 接口将自动就绪。";
    }

    const detected = (Array.isArray(localMcp.clients) ? localMcp.clients : []).filter((c) => c && c.detected);
    const allAlreadyUpToDate = detected.length > 0 && detected.every((c) => c.configured && c.upToDate);
    renderClientChecklist(clientsList, clientsEmpty, clientsApplyBtn, localMcp.clients, {
      allowRemove: true,
      precheckAll: allAlreadyUpToDate,
    });
    renderPromptPreviews();

    if (localMcp.pendingPrompt && localMcp.pendingPrompt.id && localMcp.pendingPrompt.id !== activePromptID) {
      openSetupModal(localMcp.pendingPrompt);
    }
  }

  function openSetupModal(prompt) {
    if (!setupBackdrop || !prompt) return;
    activePromptID = prompt.id || "pending";
    const hubName = prompt.hubName || "主控";
    const mcpUrl = prompt.mcpUrl || activeMCPURL();
    if (setupTitle) {
      setupTitle.textContent = `接入「${hubName}」AI 跨机枢纽`;
    }
    if (setupEndpoint) {
      setupEndpoint.textContent = mcpUrl;
    }
    if (setupDesc) {
      setupDesc.textContent = `「${hubName}」已向本机推送加密凭据并启动本地 MCP 接口。勾选要开启的 AI 软件即可一键接入：`;
    }
    const clients = Array.isArray(prompt.clients) ? prompt.clients : (currentLocalMCP?.clients || []);
    const detected = clients.filter((c) => c && c.detected);
    const allUpToDate = detected.length > 0 && detected.every((c) => c.configured && c.upToDate);
    renderClientChecklist(setupClientsList, setupClientsEmpty, setupApplyBtn, clients, {
      allowRemove: false,
      precheckAll: allUpToDate,
    });
    if (setupPromptPreview) {
      setupPromptPreview.value = buildAIInstallPrompt({ mcpUrl, locale: getLocale() });
    }
    showSetupMsg("");
    setupBackdrop.hidden = false;
  }

  async function closeSetupModal(dismissServer = true) {
    if (setupBackdrop) {
      setupBackdrop.hidden = true;
    }
    if (dismissServer) {
      try {
        const res = await hubRequest("setup-prompt/dismiss", {}, timeoutSignal(5000));
        if (res?.localMcp) renderLocalMCP(res.localMcp);
      } catch {
        // Best-effort cleanup.
      }
    }
  }

  function selectedClientIDs(listEl) {
    if (!listEl) return [];
    return Array.from(listEl.querySelectorAll('input[type="checkbox"]:checked'))
      .map((el) => el.value)
      .filter(Boolean);
  }

  async function doApplyClients(listEl, { fromModal = false } = {}) {
    const ids = selectedClientIDs(listEl);
    if (!ids.length || clientBusy) return;
    clientBusy = true;
    if (clientsApplyBtn) clientsApplyBtn.disabled = true;
    if (setupApplyBtn) setupApplyBtn.disabled = true;
    if (fromModal) showSetupMsg("正在写入 AI 客户端配置…");
    else showClientsMsg("正在写入 AI 客户端配置…");

    try {
      const res = await hubRequest(
        "clients/apply",
        { ids, dismissPrompt: fromModal },
        timeoutSignal(8000),
      );
      const results = Array.isArray(res?.results) ? res.results : [];
      const okNames = results.filter((r) => r.ok).map((r) => r.name || r.id);
      const errs = results.filter((r) => !r.ok).map((r) => `${r.name || r.id}：${r.error || "写入失败"}`);

      if (res?.localMcp) {
        renderLocalMCP(res.localMcp);
        if (fromModal) {
          renderClientChecklist(setupClientsList, setupClientsEmpty, setupApplyBtn, res.localMcp.clients, {
            allowRemove: false,
            precheckAll: false,
          });
        }
      }
      if (errs.length === 0) {
        const doneText = `已一键接入 ${okNames.join("、")}。在对应 AI 客户端刷新 MCP 服务或新开对话即可使用。`;
        if (fromModal) showSetupMsg(doneText, false);
        else showClientsMsg(doneText, false);
      } else {
        const partial = (okNames.length ? `已接入 ${okNames.join("、")}；` : "") + errs.join("；");
        if (fromModal) showSetupMsg(partial, true);
        else showClientsMsg(partial, true);
      }
    } catch (err) {
      const msg = err?.message || "写入 AI 客户端配置失败。";
      if (fromModal) showSetupMsg(msg, true);
      else showClientsMsg(msg, true);
    } finally {
      clientBusy = false;
      if (currentLocalMCP) {
        const detected = (currentLocalMCP.clients || []).filter((c) => c && c.detected);
        if (clientsApplyBtn) clientsApplyBtn.disabled = selectedClientIDs(clientsList).length === 0 || detected.length === 0;
        if (setupApplyBtn) setupApplyBtn.disabled = selectedClientIDs(setupClientsList).length === 0 || detected.length === 0;
      }
    }
  }

  async function doRemoveClient(client) {
    if (!client?.id || clientBusy) return;
    clientBusy = true;
    showClientsMsg("");
    try {
      const res = await hubRequest("clients/remove", { id: client.id }, timeoutSignal(6000));
      if (res?.localMcp) renderLocalMCP(res.localMcp);
      showClientsMsg(`已从 ${client.name || client.id} 移除邻桌 MCP 配置。`, false);
    } catch (err) {
      showClientsMsg(err?.message || "移除配置失败。", true);
    } finally {
      clientBusy = false;
      if (currentLocalMCP) renderLocalMCP(currentLocalMCP);
    }
  }

  async function fetchLocalMCP({ quiet = false } = {}) {
    try {
      const snap = await hubRequest("local-mcp", null, timeoutSignal(6000));
      renderLocalMCP(snap);
      if (!quiet) showClientsMsg("");
    } catch (err) {
      if (!quiet) showClientsMsg(err?.message || "检测本机 AI 客户端失败。", true);
    }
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
      ? "本机安全凭据与本地 MCP 接口已自动就绪"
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

        const setupBtn = document.createElement("button");
        setupBtn.type = "button";
        setupBtn.className = "btn-subtle btn-xs";
        setupBtn.textContent = isSyncing ? "同步中…" : "弹窗配置 AI";
        setupBtn.disabled = isSyncing || !hubRunning || !canSync;
        setupBtn.addEventListener("click", () => void doSyncPeer(peer, false));

        const revokeBtn = document.createElement("button");
        revokeBtn.type = "button";
        revokeBtn.className = "btn-danger-subtle btn-xs";
        revokeBtn.textContent = "撤销";
        revokeBtn.disabled = isSyncing;
        revokeBtn.addEventListener("click", () => void doSyncPeer(peer, true));

        actions.append(badge, setupBtn, revokeBtn);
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

    if (enabledInput) enabledInput.checked = Boolean(snap.enabled);
    if (readOnlyInput) readOnlyInput.checked = Boolean(snap.readOnly);
    if (autoPauseInput) autoPauseInput.checked = Boolean(snap.autoPause);
    if (sensitiveGuardInput) sensitiveGuardInput.checked = snap.sensitiveGuard !== false;
    if (portInput && document.activeElement !== portInput && snap.port) {
      portInput.value = String(snap.port);
    }
    if (sensitiveExtraInput && document.activeElement !== sensitiveExtraInput) {
      sensitiveExtraInput.value = Array.isArray(snap.sensitiveExtraApps) ? snap.sensitiveExtraApps.join(", ") : "";
    }
    if (sensitiveAllowInput && document.activeElement !== sensitiveAllowInput) {
      sensitiveAllowInput.value = Array.isArray(snap.sensitiveAllowApps) ? snap.sensitiveAllowApps.join(", ") : "";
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
    renderPromptPreviews();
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
          promptSetup: !revoke,
        },
        timeoutSignal(10000),
      );
      renderSnapshot(snap);
      const label = peer.name || peer.id;
      showMsg(
        revoke
          ? `已撤销 ${label} 的 AI 枢纽授权。`
          : `已同步加密凭据到 ${label}，并在对方屏幕弹出 AI 客户端一键接入窗口。`,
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
      void fetchLocalMCP({ quiet: true });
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
      enabled ? "已开启 AI 跨机枢纽，本机安全凭据与本地 MCP 接口已自动就绪。" : "已关闭 AI 跨机枢纽。",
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

  sensitiveGuardInput?.addEventListener("change", () => {
    void syncHub(
      { sensitiveGuard: sensitiveGuardInput.checked },
      sensitiveGuardInput.checked ? "已开启敏感应用自动暂停保护。" : "已关闭敏感应用自动暂停保护。",
    );
  });

  peersRefreshBtn?.addEventListener("click", () => {
    void syncHub(null, "已刷新设备列表。");
  });

  clientsApplyBtn?.addEventListener("click", () => {
    void doApplyClients(clientsList, { fromModal: false });
  });

  clientsRefreshBtn?.addEventListener("click", () => {
    void fetchLocalMCP({ quiet: false });
  });

  setupApplyBtn?.addEventListener("click", () => {
    void doApplyClients(setupClientsList, { fromModal: true });
  });

  setupDismissBtn?.addEventListener("click", () => {
    void closeSetupModal(true);
  });

  setupCloseBtn?.addEventListener("click", () => {
    void closeSetupModal(true);
  });

  setupBackdrop?.addEventListener("click", (event) => {
    if (event.target === setupBackdrop) {
      void closeSetupModal(true);
    }
  });

  async function handleCopyPrompt(previewEl, feedbackEl, timerSetter) {
    const prompt = previewEl?.value || buildAIInstallPrompt({
      mcpUrl: activeMCPURL(),
      locale: getLocale(),
    });
    const ok = await copyText(prompt);
    if (feedbackEl) {
      feedbackEl.textContent = ok ? "已复制" : "复制失败";
      feedbackEl.dataset.error = String(!ok);
      feedbackEl.hidden = false;
      timerSetter(() => {
        feedbackEl.hidden = true;
      });
    }
  }

  copyPromptBtn?.addEventListener("click", () => {
    void handleCopyPrompt(promptPreview, copyPromptFeedback, (fn) => {
      clearTimeout(copyFeedbackTimer);
      copyFeedbackTimer = setTimeout(fn, 2600);
    });
  });

  setupCopyPromptBtn?.addEventListener("click", () => {
    void handleCopyPrompt(setupPromptPreview, setupCopyFeedback, (fn) => {
      clearTimeout(modalCopyFeedbackTimer);
      modalCopyFeedbackTimer = setTimeout(fn, 2600);
    });
  });

  function parseKeywordList(raw) {
    return String(raw || "")
      .split(/[,，;\n]+/)
      .map((s) => s.trim())
      .filter((s) => s.length >= 2);
  }

  function renderAuditEntries(entries) {
    if (!auditList || !auditEmpty) return;
    const list = Array.isArray(entries) ? entries : [];
    auditEmpty.hidden = list.length > 0;
    const frag = new DocumentFragment();
    for (const item of list.slice(0, 30)) {
      const li = document.createElement("li");
      li.className = "aihub-audit-item";
      li.dataset.outcome = item.outcome || "ok";
      const timeStr = typeof item.timestamp === "string" ? item.timestamp.replace("T", " ").replace("Z", "") : "";
      const who = item.caller || "ai";
      const target = item.deviceName || item.deviceId || "";
      const text = [timeStr.slice(5, 19), who, target ? `→ ${target}` : "", item.summary || item.action || "", item.detail ? `(${item.detail})` : ""]
        .filter(Boolean)
        .join(" · ");
      li.textContent = text;
      frag.append(li);
    }
    auditList.replaceChildren(frag);
  }

  async function fetchAuditLog() {
    if (!auditList) return;
    try {
      const res = await hubRequest("audit?limit=30", null, timeoutSignal(5000));
      renderAuditEntries(res?.entries);
    } catch {
      // Ignore transient errors when panel is closed.
    }
  }

  saveGuardRulesBtn?.addEventListener("click", () => {
    const sensitiveExtraApps = parseKeywordList(sensitiveExtraInput?.value);
    const sensitiveAllowApps = parseKeywordList(sensitiveAllowInput?.value);
    void syncHub(
      { sensitiveExtraApps, sensitiveAllowApps },
      "已更新自定义敏感应用保护规则。",
    );
  });

  auditRefreshBtn?.addEventListener("click", () => {
    void fetchAuditLog();
  });

  savePortBtn?.addEventListener("click", () => {
    const port = Number(portInput?.value);
    if (!Number.isInteger(port) || port < 1 || port > 65535 || (port >= 48731 && port <= 48735) || port === 48738) {
      showMsg("Hub 端口需在 1–65535 之间，且需避开邻桌保留端口 48731–48735 与 48738。", true);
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

  window.addEventListener("linzhuo:hub-setup-prompt", (event) => {
    const prompt = event?.detail;
    if (prompt && prompt.id) {
      openSetupModal(prompt);
      void fetchLocalMCP({ quiet: true });
    }
  });

  // Keep prompt preview synced when user switches UI language live.
  if (typeof MutationObserver !== "undefined" && document.documentElement) {
    new MutationObserver(() => renderPromptPreviews()).observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-lang", "lang"],
    });
  }

  renderPromptPreviews();
  void syncHub(null, "", { quiet: true });
  void fetchLocalMCP({ quiet: true });

  mountedInstance = {
    load() {
      void syncHub(null);
      void fetchLocalMCP({ quiet: true });
      void fetchAuditLog();
    },
  };
  return mountedInstance;
}
