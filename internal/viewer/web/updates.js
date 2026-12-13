import { timeoutSignal } from "./compat.js";
import { logClient } from "./logs.js";

const panel = document.querySelector("#software-update");
const version = document.querySelector("#software-version");
const message = document.querySelector("#update-status");
const notesBox = document.querySelector("#update-notes");
const actionButton = document.querySelector("#update-action");
const syncAllButton = document.querySelector("#update-sync-all");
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
let syncPeers = []; // [{ id, name, address, stateText, tone }]

function setText(element, text) {
  if (element && element.textContent !== text) {
    element.textContent = text;
  }
}

function renderPeers() {
  if (!peersList) {
    return;
  }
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
    name.textContent = peer.address ? `${peer.name} (${peer.address.split(":")[0]})` : peer.name;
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

function describePeerStatus(res) {
  if (res.error) {
    const isRestarting = res.error.includes("正在重启") || res.error.includes("无法连接该设备");
    return {
      done: true,
      restarting: isRestarting,
      tone: isRestarting ? "ok" : "error",
      text: isRestarting ? "正在安装并重启…" : res.error,
    };
  }
  const st = res.status;
  if (!st) {
    return { done: true, tone: "error", text: "状态未知" };
  }
  switch (st.state) {
    case "current":
      return { done: true, tone: "ok", text: `已是最新 v${st.currentVersion}` };
    case "unconfigured":
      return { done: true, tone: "warn", text: `跳过（v${st.currentVersion} 非安装包版本）` };
    case "installing":
      return { done: true, restarting: true, tone: "ok", text: `正在安装 v${st.version || ""} 并自动重启…` };
    case "checking":
      return { done: false, tone: "", text: "正在检查更新…" };
    case "connecting":
      return { done: false, tone: "", text: `正在连接下载 v${st.version || ""}…` };
    case "downloading": {
      const pct = st.totalBytes > 0 ? Math.floor(100 * st.receivedBytes / st.totalBytes) : 0;
      return { done: false, tone: "", text: `下载 v${st.version || ""} · ${pct}%` };
    }
    case "verifying":
      return { done: false, tone: "", text: `校验 v${st.version || ""} 签名…` };
    case "ready":
      return { done: false, tone: "ok", text: `v${st.version || ""} 已就绪，即将安装…` };
    case "available":
      return { done: false, tone: "warn", text: st.message || `发现 v${st.version || ""}` };
    case "error":
      return { done: true, tone: "error", text: st.message || "检查更新失败" };
    default:
      return { done: false, tone: "", text: st.state || "等待中…" };
  }
}

function render() {
  if (!state) {
    return;
  }
  const unconfigured = state.state === "unconfigured";
  const phase = pendingAction === "check" ? "checking" : pendingAction === "install"
    ? (state.state === "ready" ? "installing" : "connecting") : state.state;
  const failure = actionError || state.message || "";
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
      statusText = "发现新版本 v" + state.version + "，下载后将静默升级并自动重启（支持远控中断后自动重连）。";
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
      statusText = "v" + state.version + " 已校验完成，安装时会短暂停顿并自动重启，重启后自动重连原远控设备。";
      label = failure ? "重试安装" : "更新本机并重启";
      pillText = "安装 v" + state.version;
      sidebarHint = "可安装";
      break;
    case "installing":
      statusText = "正在静默安装并自动重启邻桌（完成后将自动恢复连接）…";
      label = "正在重启更新…";
      pillText = "正在更新…";
      sidebarHint = "正在安装";
      break;
    case "error":
      statusText = "检查更新失败，可重试或前往官网手动下载。";
      label = "重新检查";
      sidebarHint = "检查失败";
      break;
  }

  setText(message, syncSummary || statusText);
  setText(actionButton, label);
  actionButton.hidden = unconfigured;
  actionButton.disabled = Boolean(pendingAction) || busyStates.has(phase) || syncInProgress;

  if (syncAllButton) {
    const showSync = syncPeerCount > 0 || syncInProgress || syncPeers.length > 0;
    syncAllButton.hidden = !showSync;
    syncAllButton.disabled = syncInProgress || phase === "installing";
    syncAllButton.textContent = syncInProgress
      ? "正在同步更新…"
      : `同步更新本机与局域网设备（含 ${syncPeerCount} 台远端）`;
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

export function initializeUpdates(desktopKey, onOpenSettings, onBeforeLocalRestart = null) {
  if (!desktopKey || typeof window.linzhuoUpdate !== "function") {
    return;
  }
  let statusPending = false;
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
      if (requestSequence === sequence) {
        render();
      }
    }
  }

  async function syncAllDevices() {
    if (syncInProgress) {
      return;
    }
    syncInProgress = true;
    actionError = "";
    syncSummary = "正在通知本机与局域网 / 已配对设备同步下载并安装更新…";
    syncPeers = [];
    render();
    logClient("update", `start syncAllDevices peers=${syncPeerCount}`);

    // Save active remote sessions before either remote hosts or this controller restarts.
    onBeforeLocalRestart?.();

    const headers = { "X-LanRemote-Desktop": desktopKey, "Content-Type": "application/json" };
    let initialPeers = [];
    try {
      const resp = await fetch("/api/host/sync-update", {
        method: "POST",
        headers,
        body: JSON.stringify({ install: true, targets: [] }),
        signal: timeoutSignal(12000),
      });
      const data = await resp.json();
      if (!resp.ok) {
        throw new Error(data?.error || "发起局域网同步更新失败");
      }
      initialPeers = Array.isArray(data.peers) ? data.peers : [];
    } catch (error) {
      actionError = error instanceof Error && error.message ? error.message : "发起局域网同步更新失败";
      syncInProgress = false;
      syncSummary = "";
      render();
      return;
    }

    const peerMap = new Map();
    for (const p of initialPeers) {
      const info = describePeerStatus(p);
      peerMap.set(p.id, { id: p.id, name: p.name, address: p.address, stateText: info.text, tone: info.tone, done: info.done, restarting: Boolean(info.restarting) });
    }
    syncPeers = [...peerMap.values()];
    render();

    // Always re-check local updates (never trust a stale "current" cached from
    // earlier startup) so the initiating device updates alongside its LAN peers.
    const localState = await request("status");
    const canLocalUpdate = Boolean(localState && localState.state !== "unconfigured");
    if (canLocalUpdate && (localState.state === "idle" || localState.state === "current" || localState.state === "error")) {
      void request("check");
    } else if (canLocalUpdate && localState.state === "available") {
      void request("install");
    }

    // Watch remote peers progress for up to 18s until they finish downloading &
    // enter installing/restarting (they continue autonomously via autoInstall even
    // after this controller restarts).
    const deadline = Date.now() + 18000;
    while (Date.now() < deadline && peerMap.size > 0) {
      const allSettled = [...peerMap.values()].every((p) => p.done);
      if (allSettled) {
        break;
      }
      await new Promise((r) => setTimeout(r, 700));
      try {
        const resp = await fetch("/api/host/sync-update", {
          headers: { "X-LanRemote-Desktop": desktopKey },
          signal: timeoutSignal(6000),
        });
        if (resp.ok) {
          const data = await resp.json();
          const live = new Map((Array.isArray(data.peers) ? data.peers : []).map((p) => [p.id, p]));
          for (const [id, entry] of peerMap.entries()) {
            const fresh = live.get(id);
            if (!fresh) {
              // Peer disappeared from discovery -> already exited to install & restart!
              if (!entry.done || entry.restarting) {
                entry.done = true;
                entry.restarting = true;
                entry.tone = "ok";
                entry.stateText = "正在安装并重启…";
              }
              continue;
            }
            const info = describePeerStatus(fresh);
            entry.stateText = info.text;
            entry.tone = info.tone;
            entry.done = info.done;
            entry.restarting = Boolean(info.restarting);
          }
          syncPeers = [...peerMap.values()];
          render();
        }
      } catch {
        // Keep polling until deadline.
      }
    }

    let latestLocal = await request("status");
    const checkDeadline = Date.now() + 6000;
    while (latestLocal && latestLocal.state === "checking" && Date.now() < checkDeadline) {
      await new Promise((r) => setTimeout(r, 300));
      latestLocal = await request("status");
    }
    if (!latestLocal || latestLocal.state === "unconfigured") {
      syncSummary = "已通知局域网设备同步更新并自动重启（本机为开发构建已跳过）。";
      syncInProgress = false;
      render();
    } else if (latestLocal.state === "current") {
      syncSummary = "已通知局域网设备同步更新并自动重启（本机已是最新版本），重启上线后将自动重连。";
      syncInProgress = false;
      render();
    } else if (latestLocal.state === "error") {
      syncSummary = "已通知局域网设备同步更新，但本机检查更新失败，可稍后重试。";
      syncInProgress = false;
      render();
    } else {
      syncSummary = "远端设备已进入同步更新，本机即将静默安装并自动重启，重启后自动恢复远控连接…";
      render();
      onBeforeLocalRestart?.();
      logClient("update", `triggering local auto-install state=${latestLocal.state}`);
      await request("auto-install");
    }
  }

  actionButton.addEventListener("click", () => {
    if (actionButton.disabled) {
      return;
    }
    if (state?.state === "ready") {
      onBeforeLocalRestart?.();
      void request("install");
    } else if (state?.state === "available") {
      void request("install");
    } else {
      void request("check");
    }
  });
  syncAllButton?.addEventListener("click", () => {
    void syncAllDevices();
  });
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

  function refresh() {
    if (!document.hidden) {
      void request("status");
    }
  }
  const timer = setInterval(refresh, 900);
  window.addEventListener("pagehide", () => clearInterval(timer), { once: true });
  void request("status");
}
