import { timeoutSignal } from "./compat.js";
import { logClient } from "./logs.js";
import { validPeerID, reviewPeer, beginUpdate, checkReceipt, savedReceipts, restoreReceipts } from "./update-monitor.js";

const panel = document.querySelector("#software-update");
const version = document.querySelector("#software-version");
const message = document.querySelector("#update-status");
const notesBox = document.querySelector("#update-notes");
const actionButton = document.querySelector("#update-action");
const syncAllButton = document.querySelector("#update-sync-all");
const reopenButton = document.querySelector("#update-reopen");
const syncResult = document.querySelector("#update-summary");
const selection = document.querySelector("#update-selection");
const applyButton = document.querySelector("#update-apply");
const cancelButton = document.querySelector("#update-cancel");
const includeLocal = document.querySelector("#update-include-local");
const receiptKey = "linzhuo.updateReceipts.v1";
const peersList = document.querySelector("#update-peers");
const revealButton = document.querySelector("#update-reveal");
const manualDownloadButton = document.querySelector("#update-manual-download");
const betaRow = document.querySelector("#update-beta-row");
const betaCheckbox = document.querySelector("#update-beta-channel");
const details = document.querySelector("#update-details");
const progress = document.querySelector("#update-progress");
const progressLabel = document.querySelector("#update-progress-label");
const errorText = document.querySelector("#update-error");

const updatePill = document.querySelector("#update-pill");
const updatePillText = document.querySelector("#update-pill-text");
const sidebarVersionBtn = document.querySelector("#sidebar-version-btn");
const sidebarVersion = document.querySelector("#sidebar-version");
const sidebarUpdateHint = document.querySelector("#sidebar-update-hint");

const downloadStates = new Set(["connecting", "downloading", "verifying"]);
const busyStates = new Set(["checking", "installing", ...downloadStates]);
const formatMB = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 1, maximumFractionDigits: 1 });

let state;
let pendingAction = "";
let actionError = "";
let syncPeerCount = 0;
let syncInProgress = false;
let syncSummary = "";
let reviewing = false;
let renderedPeers;
const selected = new Set();
let syncPeers = []; // [{ id, name, address, stateText, tone }]

function setText(element, text) {
  if (element && element.textContent !== text) {
    element.textContent = text;
  }
}

function renderPeers() {
  if (!peersList || syncPeers === renderedPeers) {
    return;
  }
  renderedPeers = syncPeers;
  peersList.hidden = syncPeers.length === 0;
  if (syncPeers.length === 0) {
    peersList.replaceChildren();
    return;
  }
  const frag = new DocumentFragment();
  for (const peer of syncPeers) {
    const item = document.createElement("li");
    item.className = "update-peer-row";
    const name = document.createElement("span");
    name.className = "update-peer-name";
    name.textContent = peer.address ? `${peer.name} (${peer.address})` : peer.name;
    name.title = name.textContent;
    if (reviewing && peer.selectable) {
      const checkbox = document.createElement("input");
      checkbox.type = "checkbox";
      checkbox.setAttribute("aria-label", "更新 " + name.textContent);
      checkbox.checked = selected.has(peer.id);
      checkbox.addEventListener("change", () => {
        if (checkbox.checked && selected.size >= 64) {
          checkbox.checked = false;
          syncSummary = "每批最多选择 64 台设备。";
        } else if (checkbox.checked) {
          selected.add(peer.id);
        } else {
          selected.delete(peer.id);
        }
        render();
      });
      item.append(checkbox);
    }
    const st = document.createElement("span");
    st.className = "update-peer-state";
    if (peer.tone) {
      st.dataset.tone = peer.tone;
    }
    st.textContent = peer.stateText;
    item.append(name, st);
    frag.append(item);
  }
  peersList.replaceChildren(frag);
}

function render() {
  if (!state) {
    return;
  }
  const unconfigured = state.state === "unconfigured";
  const phase = pendingAction === "check" ? "checking" : pendingAction === "install"
    ? (state.state === "ready" ? "installing" : "connecting") : state.state;
  const installHint = phase === "installing" && state.state === "installing" && state.message;
  const failure = actionError || (installHint ? "" : state.message) || "";
  panel.dataset.state = phase;
  panel.dataset.error = String(Boolean(failure));

  const isBeta = state.channel === "beta";
  const verText = state.currentVersion ? "v" + state.currentVersion : "";
  setText(version, isBeta && verText ? `${verText} · Beta` : verText);
  if (betaRow && betaCheckbox) {
    betaRow.hidden = unconfigured;
    if (pendingAction !== "channel-beta" && pendingAction !== "channel-stable") {
      betaCheckbox.checked = isBeta;
    }
    betaCheckbox.disabled = Boolean(pendingAction) || phase === "installing" || syncInProgress;
  }
  if (sidebarVersionBtn) {
    sidebarVersionBtn.hidden = !verText;
    setText(sidebarVersion, verText);
  }

  let label = "检查更新";
  let statusText = unconfigured ? "当前为开发或未签名构建，可前往官网获取新版。" : "";
  let pillText = "";
  let sidebarHint = "检查更新";

  switch (phase) {
    case "checking":
      statusText = "正在检查新版本…";
      label = "正在检查…";
      sidebarHint = "检查中…";
      break;
    case "current":
      statusText = "当前已是最新版本。";
      sidebarHint = "已是最新";
      break;
    case "available":
      statusText = "发现新版本 v" + state.version + "，下载并校验后可选择安装。";
      label = failure ? "重试下载" : "下载更新";
      pillText = "新版 v" + state.version;
      sidebarHint = "有新版本";
      break;
    case "connecting":
      statusText = "正在连接更新服务器…";
      label = "正在连接…";
      pillText = "正在下载…";
      sidebarHint = "正在下载";
      break;
    case "downloading": {
      const pct = state.totalBytes > 0 ? Math.floor(100 * state.receivedBytes / state.totalBytes) : 0;
      statusText = "正在下载 v" + state.version + " 安装包…";
      label = "正在下载…";
      pillText = `下载中 ${pct}%`;
      sidebarHint = `下载 ${pct}%`;
      break;
    }
    case "verifying":
      statusText = "正在校验安装包签名与哈希…";
      label = "正在校验…";
      pillText = "校验中…";
      sidebarHint = "正在校验";
      break;
    case "ready":
      statusText = "v" + state.version + " 已校验完成。安装时邻桌会重启，随后尝试恢复局域网连接。";
      label = failure ? "重试安装" : "更新本机并重启";
      pillText = "安装 v" + state.version;
      sidebarHint = "可安装";
      break;
    case "installing":
      statusText = installHint || "正在安装并重启邻桌…";
      label = installHint ? "正在准备更新…" : "正在重启更新…";
      pillText = "正在更新…";
      sidebarHint = "正在安装";
      break;
    case "error":
      statusText = "检查更新失败，可重试或前往官网手动下载。";
      label = "重新检查";
      sidebarHint = "检查失败";
      break;
  }

  setText(message, statusText);
  if (syncResult) {
    syncResult.hidden = !syncSummary;
    setText(syncResult, syncSummary);
  }
  if (reopenButton) {
    reopenButton.hidden = !state.installedVersion || phase === "installing";
    reopenButton.disabled = Boolean(pendingAction) || busyStates.has(phase) || syncInProgress || reviewing;
    setText(reopenButton, "本机已安装 v" + state.installedVersion + "，切换到新版");
  }
  if (selection) {
    selection.hidden = !reviewing;
    includeLocal.disabled = unconfigured || phase === "installing";
    applyButton.disabled = !selected.size || syncInProgress || Boolean(pendingAction) || phase === "installing";
    setText(applyButton, selected.size ? "更新选中的 " + selected.size + " 台设备" : "更新选中设备");
  }
  setText(actionButton, label);
  actionButton.hidden = unconfigured;
  actionButton.disabled = Boolean(pendingAction) || busyStates.has(phase) || syncInProgress || reviewing;

  if (syncAllButton) {
    const showSync = syncPeerCount > 0 || syncInProgress || syncPeers.length > 0;
    syncAllButton.hidden = !showSync;
    syncAllButton.disabled = syncInProgress || phase === "installing" || Boolean(pendingAction);
    syncAllButton.textContent = syncInProgress
      ? "正在核对设备…"
      : `选择更新设备（${syncPeerCount} 台候选）`;
  }
  renderPeers();

  if (notesBox) {
    const notes = typeof state.notes === "string" ? state.notes.trim() : "";
    notesBox.hidden = !notes;
    setText(notesBox, notes);
  }

  if (revealButton) {
    revealButton.hidden = !state.canReveal || (phase !== "ready" && phase !== "installing");
  }

  if (updatePill) {
    updatePill.hidden = !pillText;
    setText(updatePillText, pillText);
  }
  if (sidebarUpdateHint) {
    setText(sidebarUpdateHint, sidebarHint);
  }

  errorText.hidden = !failure;
  setText(errorText, failure);

  details.hidden = !downloadStates.has(phase);
  if (!details.hidden) {
    const { receivedBytes = 0, totalBytes = 0 } = state;
    if (phase === "connecting" || totalBytes <= 0) {
      progress.removeAttribute("value");
      setText(progressLabel, totalBytes > 0 ? formatMB.format(totalBytes / 1_000_000) + " MB" : "等待服务器响应");
    } else {
      const percent = phase === "verifying" ? 100 : Math.floor(100 * receivedBytes / totalBytes);
      progress.value = percent;
      const size = `${formatMB.format(receivedBytes / 1_000_000)} / ${formatMB.format(totalBytes / 1_000_000)} MB`;
      setText(progressLabel, `${percent}% · ${size}`);
    }
  }
}

export function setUpdateBusy() {
  // Updating is allowed even while remote sessions are active; sessions will
  // cleanly pause during restart and auto-reconnect afterwards.
}

export function setSyncPeerCount(count) {
  const next = Number(count) || 0;
  if (syncPeerCount !== next) {
    syncPeerCount = next;
    render();
  }
}

export const setPairedPeerCount = setSyncPeerCount;

export function initializeUpdates(desktopKey, onOpenSettings) {
  if (!desktopKey || typeof window.linzhuoUpdate !== "function") {
    return;
  }
  let statusPending = false;
  let timer, suspended = false;
  let sequence = 0;

  async function request(action) {
    const statusOnly = action === "status";
    if (pendingAction || (statusOnly && statusPending)) {
      return state;
    }
    const requestSequence = ++sequence;
    if (statusOnly) {
      statusPending = true;
    } else {
      pendingAction = action;
      actionError = "";
      state = { ...state, message: "" };
      render();
    }
    try {
      const nextState = await window.linzhuoUpdate(action, desktopKey);
      if (requestSequence === sequence) {
        state = nextState;
        if (statusOnly && nextState.message && ["ready", "error"].includes(nextState.state)) {
          window.dispatchEvent(new Event("linzhuo:update-cancelled"));
        }
      }
      return nextState;
    } catch (error) {
      if (requestSequence === sequence) {
        const description = typeof error === "string" ? error : error?.message;
        if (!statusOnly) {
          actionError = description || "更新操作未完成，请重试";
        } else if (!state) {
          state = { state: "error", message: description || "暂时无法读取更新状态" };
        }
      }
      return state;
    } finally {
      if (statusOnly) {
        statusPending = false;
      } else {
        pendingAction = "";
      }
      if (requestSequence === sequence) render();
      scheduleRefresh();
    }
  }

  async function peerRequest(ids, install = false) {
    if (install && !ids.length) throw new Error("请选择设备");
    const headers = { "X-LanRemote-Desktop": desktopKey };
    let path = "/api/host/sync-update";
    const options = { headers, signal: timeoutSignal(12000), cache: "no-store" };
    if (install) {
      options.method = "POST";
      headers["Content-Type"] = "application/json";
      options.body = JSON.stringify({ install: true, targets: ids });
    } else if (ids.length) {
      path += "?" + ids.map(id => "target=" + encodeURIComponent(id)).join("&");
    }
    const response = await fetch(path, options);
    const data = await response.json();
    if (!response.ok || !Array.isArray(data.peers)) throw new Error(data?.error || "无法获取更新状态");
    return data.peers;
  }

  async function review(ids = []) {
    if (syncInProgress || state?.state === "installing") return;
    syncInProgress = true;
    reviewing = false;
    selected.clear();
    includeLocal.checked = false;
    syncPeers = [];
    syncSummary = "正在核对设备与更新权限…";
    render();
    try {
      const peers = await peerRequest(ids);
      syncPeers = peers.filter(p => !ids.length || ids.includes(p.id)).map(reviewPeer);
      if (ids.length === 1 && syncPeers[0]?.selectable) selected.add(ids[0]);
      reviewing = syncPeers.some(peer => peer.selectable);
      syncSummary = reviewing
        ? "仅更新勾选的设备。设备按各自的更新通道检查版本，安装时会短暂断开。"
        : "暂无可更新的设备。请检查设备状态和机主授权。";
    } catch (error) {
      syncSummary = "无法核对更新权限。" + error.message;
    } finally {
      syncInProgress = false;
      render();
    }
  }

  function saveReceipts() {
    try {
      const pending = savedReceipts(syncPeers);
      if (pending.length) localStorage.setItem(receiptKey, JSON.stringify(pending));
      else localStorage.removeItem(receiptKey);
      return true;
    } catch {
      return false;
    }
  }

  function readBack(peers, initial = false) {
    const byID = new Map(peers.map(peer => [peer.id, peer]));
    syncPeers = syncPeers.map(entry => {
      const peer = byID.get(entry.id);
      const accepted = initial && peer?.status && !peer.error;
      return checkReceipt(accepted ? { ...entry, accepted: true } : entry, peer);
    });
    return saveReceipts();
  }

  async function monitor() {
    while (syncPeers.some(peer => !peer.done)) {
      const pending = syncPeers.filter(peer => !peer.done);
      syncSummary = "正在回查 " + pending.length + " 台设备的版本和被控状态…";
      render();
      await new Promise(resolve => setTimeout(resolve, 2500));
      let peers = [];
      try { peers = await peerRequest(pending.map(p => p.id)); } catch { /* Keep the last receipt until its deadline. */ }
      readBack(peers);
    }
    syncInProgress = false;
    const verified = syncPeers.filter(peer => peer.tone === "ok").length;
    syncSummary = "已核验或无需升级 " + verified + " 台，需检查 " + (syncPeers.length - verified) + " 台。";
    render();
  }

  async function installSelected() {
    if (syncInProgress || !reviewing || pendingAction || state?.state === "installing") return;
    const targets = syncPeers.filter(p => p.selectable && selected.has(p.id));
    if (!targets.length || targets.length > 64) return;
    const local = includeLocal.checked && !includeLocal.disabled;
    reviewing = false;
    syncInProgress = true;
    actionError = "";
    syncPeers = targets.map(p => beginUpdate(p));
    syncSummary = "正在向选中的 " + targets.length + " 台设备发送更新请求…";
    logClient("update", "begin selected update peers=" + targets.length + " local=" + local);
    render();
    saveReceipts();
    let peers = [];
    try {
      peers = await peerRequest(targets.map(p => p.id), true);
    } catch (error) {
      logClient("update", "missing update acknowledgement: " + error.message, "", "warn");
    }
    const persisted = readBack(peers, true);
    if (local) {
      if (!persisted || !syncPeers.some(p => p.accepted && p.tone !== "error")) {
        actionError = "远端未确认接收或无法保存核验记录，本机暂未更新。";
      } else {
        await request("auto-install");
      }
    }
    await monitor();
  }

  actionButton.addEventListener("click", () => {
    if (!actionButton.disabled) void request(["ready", "available"].includes(state?.state) ? "install" : "check");
  });
  reopenButton?.addEventListener("click", () => {
    if (!reopenButton.disabled && state?.installedVersion) void request("reopen-installed");
  });
  syncAllButton?.addEventListener("click", () => void review());
  applyButton?.addEventListener("click", () => void installSelected());
  cancelButton?.addEventListener("click", () => {
    reviewing = false;
    selected.clear();
    syncPeers = [];
    syncSummary = "";
    render();
  });
  window.addEventListener("linzhuo:review-update", (event) => {
    const id = event.detail?.id;
    if (!validPeerID(id)) return;
    onOpenSettings?.();
    void review([id]);
  });

  try {
    const saved = restoreReceipts(localStorage.getItem(receiptKey));
    if (saved.length) {
      syncPeers = saved;
      syncInProgress = true;
      void monitor();
    } else {
      localStorage.removeItem(receiptKey);
    }
  } catch { /* Storage may be disabled. */ }
  revealButton?.addEventListener("click", () => {
    void request("reveal");
  });
  manualDownloadButton?.addEventListener("click", () => {
    void request("open-downloads");
  });
  betaCheckbox?.addEventListener("change", () => {
    const nextAction = betaCheckbox.checked ? "channel-beta" : "channel-stable";
    void request(nextAction);
  });
  updatePill?.addEventListener("click", () => onOpenSettings?.());
  sidebarVersionBtn?.addEventListener("click", () => onOpenSettings?.());

  function scheduleRefresh() {
    clearTimeout(timer);
    if (suspended || document.hidden || statusPending || pendingAction) return;
    const busy = syncInProgress || busyStates.has(state?.state);
    timer = setTimeout(refresh, busy ? 900 : 12000);
  }
  function refresh() {
    clearTimeout(timer);
    if (!suspended && !document.hidden) void request("status");
  }
  document.addEventListener("visibilitychange", refresh);
  window.addEventListener("pagehide", () => { suspended = true; clearTimeout(timer); });
  window.addEventListener("pageshow", event => {
    suspended = false;
    if (event.persisted) refresh();
  });
  refresh();
}
