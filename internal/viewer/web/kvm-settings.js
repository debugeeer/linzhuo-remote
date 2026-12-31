import { timeoutSignal } from "./compat.js";

export const KVM_EDGES = Object.freeze(["top", "left", "right", "bottom"]);
export const KVM_EDGE_DELAYS = Object.freeze([0, 50, 120]);

const POLL_INTERVAL_MS = 2000;

export function normalizeEdgeDelayMs(value) {
  const n = Number(value);
  if (!Number.isFinite(n) || n < 0) return 50;
  if (n <= 25) return 0;
  if (n <= 85) return 50;
  return 120;
}

/**
 * Returns a clean edge -> deviceId map with changedEdge set to nextDeviceId,
 * automatically removing nextDeviceId from any other edge so one device cannot
 * occupy two boundaries simultaneously.
 */
export function deduplicateEdges(currentEdges, changedEdge, nextDeviceId) {
  const out = {};
  const targetEdge = String(changedEdge || "").trim().toLowerCase();
  const nextId = String(nextDeviceId || "").trim().toLowerCase();

  for (const edge of KVM_EDGES) {
    const val = String(currentEdges?.[edge] || "").trim().toLowerCase();
    if (!val) continue;
    if (edge === targetEdge) continue;
    if (nextId && val === nextId) continue;
    out[edge] = val;
  }
  if (KVM_EDGES.includes(targetEdge) && nextId) {
    out[targetEdge] = nextId;
  }
  return out;
}

export function formatKvmStatusLabel(status) {
  if (!status || !status.enabled) {
    return { text: "已关闭", state: "checking" };
  }
  if (status.mode === "remote") {
    const target = status.activeName || status.activeDeviceId || "远端设备";
    return { text: `漫游中 → ${target}`, state: "ok" };
  }
  return { text: "待命 · 当前在本机", state: "ok" };
}

export function formatPeerLinkState(peer, enabled) {
  if (!peer) {
    return { text: "未绑定", state: "idle" };
  }
  if (!enabled) {
    return peer.online
      ? { text: "已配对 · 在线", state: "idle" }
      : { text: "离线", state: "offline" };
  }
  switch (peer.linkState) {
    case "ready":
      return { text: "已就绪", state: "ready" };
    case "connecting":
      return { text: "连接中", state: "connecting" };
    case "offline":
      return { text: "离线", state: "offline" };
    default:
      return peer.online
        ? { text: "连接中", state: "connecting" }
        : { text: "离线", state: "offline" };
  }
}

function kvmAuthKey() {
  if (typeof location === "undefined") return "";
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function kvmRequest(path, payload, signal) {
  const key = kvmAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  if (payload !== undefined && payload !== null) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch(
    "/api/kvm/" + path,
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
    const err = new Error(result?.error || "无界漫游请求失败。");
    err.status = response.status;
    err.snapshot = result;
    throw err;
  }
  return result;
}

let mountedKvm = null;

export function mountKvmSettings() {
  if (mountedKvm) return mountedKvm;
  if (typeof document === "undefined") return null;

  const pane = document.querySelector('[data-settings-pane="kvm"]');
  const tabBtn = document.querySelector('[data-settings-tab="kvm"]');
  if (!pane) return null;

  const authKey = kvmAuthKey();
  if (!authKey) {
    if (tabBtn) tabBtn.hidden = true;
    return null;
  }

  const navDot = document.querySelector("#nav-kvm-dot");
  const statusBadge = pane.querySelector("#kvm-status-badge");
  const unsupportedBanner = pane.querySelector("#kvm-unsupported-banner");
  const fieldset = pane.querySelector("#kvm-fieldset");
  const enabledInput = pane.querySelector("#kvm-enabled");
  const msgEl = pane.querySelector("#kvm-msg");
  const refreshBtn = pane.querySelector("#kvm-refresh");
  const localCenter = pane.querySelector("#kvm-local-center");
  const localNameEl = pane.querySelector("#kvm-local-name");
  const localPillEl = pane.querySelector("#kvm-local-pill");
  const peersEmptyEl = pane.querySelector("#kvm-peers-empty");
  const syncClipboardInput = pane.querySelector("#kvm-sync-clipboard");
  const returnBtn = pane.querySelector("#kvm-return-btn");
  const delayButtons = Array.from(pane.querySelectorAll("[data-kvm-delay]"));

  const edgeSlots = {};
  for (const edge of KVM_EDGES) {
    const slot = pane.querySelector(`[data-kvm-edge="${edge}"]`);
    const select = pane.querySelector(`[data-kvm-edge-select="${edge}"]`);
    const dot = slot?.querySelector(".kvm-link-dot") || null;
    const text = slot?.querySelector(".kvm-link-text") || null;
    edgeSlots[edge] = { slot, select, dot, text };
  }

  let currentStatus = null;
  let busy = false;
  let visible = false;
  let pollTimer = 0;

  function showMsg(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    msgEl.dataset.error = String(Boolean(isError));
    msgEl.hidden = !text;
  }

  function updateNavDot(status) {
    if (!navDot) return;
    const active = Boolean(status?.enabled);
    navDot.hidden = !active;
    navDot.dataset.active = String(status?.mode === "remote");
  }

  function renderStatus(status) {
    if (!status) return;
    currentStatus = status;
    updateNavDot(status);

    const supported = status.supported !== false;
    if (unsupportedBanner) unsupportedBanner.hidden = supported;
    if (enabledInput) {
      enabledInput.checked = Boolean(status.enabled && supported);
      enabledInput.disabled = busy || !supported;
    }

    if (statusBadge) {
      const badge = formatKvmStatusLabel(status);
      statusBadge.textContent = badge.text;
      statusBadge.dataset.state = badge.state;
    }

    if (localNameEl) {
      localNameEl.textContent = status.localName || "本机";
    }
    const isRemote = status.enabled && status.mode === "remote";
    if (localCenter) {
      localCenter.dataset.active = String(!isRemote);
    }
    if (localPillEl) {
      localPillEl.textContent = isRemote ? "跨屏控制中" : "当前焦点";
    }

    const peers = Array.isArray(status.peers) ? status.peers : [];
    const peerById = new Map(peers.map((p) => [p.id, p]));
    if (peersEmptyEl) {
      peersEmptyEl.hidden = peers.length > 0;
    }

    const edges = status.edges || {};
    for (const edge of KVM_EDGES) {
      const ui = edgeSlots[edge];
      if (!ui) continue;
      const assignedId = String(edges[edge] || "");
      const assignedPeer = assignedId ? peerById.get(assignedId) : null;

      if (ui.slot) {
        ui.slot.dataset.assigned = String(Boolean(assignedId));
        ui.slot.dataset.active = String(Boolean(isRemote && status.activeEdge === edge));
      }

      if (ui.select) {
        const frag = new DocumentFragment();
        const emptyOpt = document.createElement("option");
        emptyOpt.value = "";
        emptyOpt.textContent = "未绑定";
        frag.append(emptyOpt);

        for (const peer of peers) {
          const opt = document.createElement("option");
          opt.value = peer.id;
          opt.setAttribute("data-i18n-ignore", "");
          opt.textContent = peer.name || peer.id;
          frag.append(opt);
        }
        ui.select.replaceChildren(frag);
        ui.select.value = assignedId;
        ui.select.disabled = busy || !supported || peers.length === 0;
      }

      const link = formatPeerLinkState(assignedPeer, Boolean(status.enabled));
      if (ui.dot) {
        ui.dot.dataset.state = link.state;
      }
      if (ui.text) {
        ui.text.textContent = link.text;
        ui.text.title = assignedPeer?.lastError || "";
      }
    }

    const delayMs = normalizeEdgeDelayMs(status.edgeDelayMs);
    for (const btn of delayButtons) {
      const btnVal = Number(btn.dataset.kvmDelay);
      btn.setAttribute("aria-checked", String(btnVal === delayMs));
      btn.disabled = busy || !supported;
    }

    if (syncClipboardInput) {
      syncClipboardInput.checked = status.syncClipboard !== false;
      syncClipboardInput.disabled = busy || !supported;
    }

    if (returnBtn) {
      returnBtn.disabled = busy || !supported || !status.enabled;
    }
  }

  async function fetchStatus({ quiet = true } = {}) {
    try {
      const snap = await kvmRequest("status", null, timeoutSignal(5000));
      renderStatus(snap);
      if (snap.error && !quiet) {
        showMsg(snap.error, true);
      } else if (!quiet) {
        showMsg("");
      }
    } catch (err) {
      if (!quiet) {
        showMsg(err?.message || "无法读取无界漫游状态。", true);
      }
    }
  }

  async function updateConfig(payload, successText = "") {
    if (busy) return;
    busy = true;
    if (fieldset) fieldset.disabled = true;
    try {
      const snap = await kvmRequest("config", payload, timeoutSignal(6500));
      renderStatus(snap);
      if (snap.error) {
        showMsg(snap.error, true);
      } else if (successText) {
        showMsg(successText, false);
      } else {
        showMsg("");
      }
    } catch (err) {
      if (err?.snapshot) renderStatus(err.snapshot);
      else if (currentStatus) renderStatus(currentStatus);
      showMsg(err?.message || "保存无界漫游设置失败。", true);
    } finally {
      busy = false;
      if (fieldset) fieldset.disabled = false;
      if (currentStatus) renderStatus(currentStatus);
    }
  }

  enabledInput?.addEventListener("change", () => {
    const enabled = enabledInput.checked;
    void updateConfig(
      { enabled },
      enabled
        ? "已开启无界漫游，将鼠标滑过已绑定边缘即可跨屏控制。"
        : "已关闭无界漫游，本机全局键鼠钩子已卸载。",
    );
  });

  for (const edge of KVM_EDGES) {
    const ui = edgeSlots[edge];
    ui?.select?.addEventListener("change", () => {
      const nextEdges = deduplicateEdges(currentStatus?.edges || {}, edge, ui.select.value);
      void updateConfig({ edges: nextEdges }, "已更新屏幕边缘拓扑布局。");
    });
  }

  for (const btn of delayButtons) {
    btn.addEventListener("click", () => {
      const delayMs = normalizeEdgeDelayMs(btn.dataset.kvmDelay);
      void updateConfig({ edgeDelayMs: delayMs }, `已设置边缘防误触停留为 ${delayMs} ms。`);
    });
  }

  syncClipboardInput?.addEventListener("change", () => {
    const syncClipboard = syncClipboardInput.checked;
    void updateConfig(
      { syncClipboard },
      syncClipboard ? "已开启跨屏同步文本剪贴板。" : "已关闭跨屏同步文本剪贴板。",
    );
  });

  refreshBtn?.addEventListener("click", () => {
    void fetchStatus({ quiet: false }).then(() => {
      if (!msgEl?.dataset.error || msgEl.dataset.error === "false") {
        showMsg("已刷新已配对设备列表。", false);
      }
    });
  });

  returnBtn?.addEventListener("click", async () => {
    if (busy) return;
    busy = true;
    try {
      const snap = await kvmRequest("return", {}, timeoutSignal(5000));
      renderStatus(snap);
      showMsg("已立即收回键鼠控制权到本机。", false);
    } catch (err) {
      showMsg(err?.message || "返回本机失败。", true);
    } finally {
      busy = false;
      if (currentStatus) renderStatus(currentStatus);
    }
  });

  function stopPolling() {
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = 0;
    }
  }

  function startPolling() {
    stopPolling();
    pollTimer = setInterval(() => {
      if (!visible || busy) return;
      void fetchStatus({ quiet: true });
    }, POLL_INTERVAL_MS);
  }

  // Initial quiet load to hydrate the nav indicator dot.
  void fetchStatus({ quiet: true });

  mountedKvm = {
    load() {
      void fetchStatus({ quiet: true });
    },
    setVisible(isVisible) {
      const next = Boolean(isVisible);
      if (next === visible) return;
      visible = next;
      if (visible) {
        void fetchStatus({ quiet: true });
        startPolling();
      } else {
        stopPolling();
      }
    },
  };
  return mountedKvm;
}
