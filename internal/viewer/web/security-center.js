import { timeoutSignal } from "./compat.js";

const AUDIT_KIND_LABELS = Object.freeze({
  screen: "画面",
  terminal: "终端",
  file: "文件",
  tunnel: "端口转发",
  kvm: "无界漫游",
  "web-share": "无线副屏",
  trust: "信任设备",
  mcp: "AI 枢纽",
  lockdown: "紧急锁定",
});

const AUDIT_ACTION_LABELS = Object.freeze({
  session_start: "远程接入开始",
  session_end: "远程接入结束",
  terminal_start: "打开远程终端",
  terminal_end: "关闭远程终端",
  file_browse: "浏览远端目录",
  file_preview: "预览远端文件",
  file_download: "下载远端文件",
  file_upload: "上传文件",
  file_delete: "删除文件",
  tunnel_start: "建立端口转发",
  kvm_start: "开启无界漫游",
  kvm_end: "结束无界漫游",
  peer_remembered: "记住免确认设备",
  peer_revoked: "撤销设备授权",
  peers_cleared: "清除全部授权设备",
  emergency_lockdown: "紧急断开与锁屏",
  capture_screen: "AI 截屏查看",
  mouse_action: "AI 鼠标操作",
  keyboard_action: "AI 键盘操作",
  clipboard_read: "AI 读取剪贴板",
  clipboard_write: "AI 写入剪贴板",
  intervene_pause: "机主暂停 AI 控制",
  intervene_resume: "机主恢复 AI 控制",
  intervene_terminate: "机主终止 AI 委派",
});

function nonNegInt(value) {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? Math.floor(n) : 0;
}

/**
 * Computes active connection badges & calm/active state from a SecurityOverview payload.
 */
export function buildActiveConnectionSummary(overview) {
  const ov = overview || {};
  const screen = nonNegInt(ov.activeScreen);
  const terminal = nonNegInt(ov.activeTerminal);
  const tunnels = nonNegInt(ov.activeTunnels);
  const webShare = nonNegInt(ov.activeWebShare);
  const kvm = nonNegInt(ov.activeKVM);
  const aiHub = nonNegInt(ov.activeAIHub);
  const sum = screen + terminal + tunnels + webShare + kvm + aiHub;
  const activeTotal = Math.max(nonNegInt(ov.activeTotal), sum);

  const breakdowns = [];
  if (screen > 0) breakdowns.push({ key: "screen", label: `远程画面 ${screen}`, count: screen });
  if (terminal > 0) breakdowns.push({ key: "terminal", label: `远程终端 ${terminal}`, count: terminal });
  if (tunnels > 0) breakdowns.push({ key: "tunnels", label: `端口转发 ${tunnels}`, count: tunnels });
  if (webShare > 0) breakdowns.push({ key: "webShare", label: `无线副屏 ${webShare}`, count: webShare });
  if (kvm > 0) breakdowns.push({ key: "kvm", label: `无界漫游 ${kvm}`, count: kvm });
  if (aiHub > 0) breakdowns.push({ key: "aiHub", label: `AI 委派 ${aiHub}`, count: aiHub });

  const isCalm = activeTotal === 0;
  return {
    activeTotal,
    isCalm,
    primaryState: isCalm ? "ok" : "warn",
    primaryLabel: isCalm ? "当前无远端接入" : `当前活跃连接 · ${activeTotal}`,
    breakdowns,
  };
}

/**
 * Formats concise host policy badges for the Security & Trust Overview card.
 */
export function formatPolicyBadges(policy) {
  if (!policy || typeof policy !== "object") return [];
  const tags = [];
  switch (policy.mode) {
    case "known":
      tags.push({ text: "仅已记住设备免确认", tone: "info" });
      break;
    case "strict":
      tags.push({ text: "每次确认或配对链接", tone: "info" });
      break;
    default:
      tags.push({ text: "局域网默认策略", tone: "neutral" });
      break;
  }
  if (policy.viewOnly) tags.push({ text: "仅观看", tone: "warn" });
  if (policy.denyFiles) tags.push({ text: "已禁文件传输", tone: "neutral" });
  if (policy.denyLogs) tags.push({ text: "已禁诊断日志", tone: "neutral" });
  if (policy.denyUpdate) tags.push({ text: "已禁远程更新", tone: "neutral" });
  if (policy.allowTerminal) tags.push({ text: "已开远程终端", tone: "warn" });
  if (policy.allowTunnels === false) tags.push({ text: "已关端口转发", tone: "neutral" });
  return tags;
}

/**
 * Formats an ISO timestamp into a compact, deterministic local label.
 */
export function formatCompactTimestamp(iso, now = new Date()) {
  const raw = String(iso || "").trim();
  if (!raw) return "";
  const dt = new Date(raw);
  if (Number.isNaN(dt.getTime())) return "";
  const pad = (n) => String(n).padStart(2, "0");
  const sameDay =
    dt.getFullYear() === now.getFullYear() &&
    dt.getMonth() === now.getMonth() &&
    dt.getDate() === now.getDate();
  if (sameDay) {
    return `${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`;
  }
  return `${pad(dt.getMonth() + 1)}-${pad(dt.getDate())} ${pad(dt.getHours())}:${pad(dt.getMinutes())}`;
}

/**
 * Formats one remembered trusted peer for safe display (never exposes raw secrets).
 */
export function formatTrustedPeer(peer, now = new Date()) {
  const rawId = String(peer?.id || "").trim().toLowerCase();
  const shortId = rawId.slice(0, 12);
  const name = String(peer?.name || "").trim() || (shortId ? `已记住设备 ${shortId}` : "已记住设备");
  const address = String(peer?.address || "").trim();
  const lastSeenText = formatCompactTimestamp(peer?.lastSeen, now);
  return {
    id: rawId,
    shortId,
    name,
    address,
    lastSeenText,
  };
}

/**
 * Formats one sanitized security audit entry for compact drawer rendering.
 */
export function formatAuditEntry(entry, now = new Date()) {
  const kind = String(entry?.kind || "security").trim().toLowerCase();
  const action = String(entry?.action || "").trim();
  const peerText = String(entry?.peer || "").trim();
  const detailText = String(entry?.detail || "").trim();
  const rawOutcome = String(entry?.outcome || "ok").trim().toLowerCase();

  let outcomeState = "ok";
  let outcomeLabel = "成功";
  if (rawOutcome === "blocked" || rawOutcome === "denied") {
    outcomeState = "warn";
    outcomeLabel = "已拦截";
  } else if (rawOutcome === "paused") {
    outcomeState = "warn";
    outcomeLabel = "已暂停";
  } else if (rawOutcome === "error" || rawOutcome === "failed") {
    outcomeState = "error";
    outcomeLabel = "失败";
  }

  return {
    kind,
    kindLabel: AUDIT_KIND_LABELS[kind] || "安全",
    action,
    actionLabel: AUDIT_ACTION_LABELS[action] || action || "安全事件",
    peerText,
    detailText,
    outcomeState,
    outcomeLabel,
    timeText: formatCompactTimestamp(entry?.time, now),
  };
}

/**
 * Formats user-facing feedback after an emergency lockdown API response.
 */
export function formatLockdownFeedback(result, requestedLock) {
  const disconnected = nonNegInt(result?.disconnected);
  const screenLocked = result?.screenLocked === true;
  const lockError = String(result?.lockError || "").trim();

  if (!requestedLock) {
    return disconnected > 0
      ? `已断开 ${disconnected} 项活跃连接（未锁屏）。`
      : "当前无活跃连接，已完成安全清理（未锁屏）。";
  }
  if (screenLocked) {
    return disconnected > 0
      ? `已断开 ${disconnected} 项活跃连接并锁定本机屏幕。`
      : "已锁定本机屏幕（当前无活跃远端连接）。";
  }
  const reason = lockError || "系统未确认锁定";
  return disconnected > 0
    ? `已断开 ${disconnected} 项活跃连接，但锁屏失败：${reason}`
    : `当前无活跃连接，但锁屏失败：${reason}`;
}

/**
 * Pure 2-step confirmation state machine for Emergency "Disconnect All & Lock Screen".
 * Strictly prevents jumping directly from "idle" to "running" without explicit confirmation.
 */
export function createLockdownState() {
  return Object.freeze({
    phase: "idle",
    lockScreen: true,
    message: "",
    tone: "neutral",
  });
}

export function transitionLockdownState(state, event, payload = null) {
  const current = state || createLockdownState();
  switch (event) {
    case "TRIGGER":
      if (current.phase === "running") return current;
      return Object.freeze({
        phase: "confirming",
        lockScreen: true,
        message: "",
        tone: "neutral",
      });

    case "CANCEL":
      if (current.phase !== "confirming") return current;
      return createLockdownState();

    case "CONFIRM_LOCK":
      if (current.phase !== "confirming") return current;
      return Object.freeze({
        phase: "running",
        lockScreen: true,
        message: "正在断开全部连接并锁定本机屏幕…",
        tone: "neutral",
      });

    case "CONFIRM_DISCONNECT_ONLY":
      if (current.phase !== "confirming") return current;
      return Object.freeze({
        phase: "running",
        lockScreen: false,
        message: "正在断开全部活跃连接…",
        tone: "neutral",
      });

    case "SUCCESS": {
      if (current.phase !== "running") return current;
      const requestedLock = current.lockScreen === true;
      const hasLockFailure = requestedLock && payload?.screenLocked !== true;
      return Object.freeze({
        phase: "done",
        lockScreen: requestedLock,
        message: formatLockdownFeedback(payload, requestedLock),
        tone: hasLockFailure ? "error" : "ok",
      });
    }

    case "FAIL":
      if (current.phase !== "running") return current;
      return Object.freeze({
        phase: "error",
        lockScreen: current.lockScreen,
        message: String(payload?.error || "").trim() || "执行紧急断开失败，请稍后重试。",
        tone: "error",
      });

    case "RESET":
      return createLockdownState();

    default:
      return current;
  }
}

function desktopAuthKey() {
  if (typeof location === "undefined") return "";
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function securityRequest(path, { method = "GET", payload = null, signal } = {}) {
  const key = desktopAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  const init = { method, headers, signal };
  if (payload !== null && payload !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(payload);
  }
  const resp = await fetch("/api/security/" + path, init);
  let body = null;
  try {
    body = await resp.json();
  } catch {
    body = null;
  }
  if (!resp.ok) {
    const err = new Error(body?.error || "无法访问安全总览服务。");
    err.status = resp.status;
    throw err;
  }
  return body;
}

let mountedInstance = null;

export function mountSecurityCenter(options = {}) {
  if (mountedInstance) return mountedInstance;
  if (typeof document === "undefined") return null;

  const card = document.querySelector("#security-trust-card");
  if (!card) return null;

  const authKey = desktopAuthKey();
  if (!authKey) {
    card.hidden = true;
    return null;
  }

  const refreshBtn = card.querySelector("#security-refresh-btn");
  const auditRefreshBtn = card.querySelector("#security-audit-refresh-btn");
  const activePill = card.querySelector("#security-active-pill");
  const trustedPill = card.querySelector("#security-trusted-pill");
  const breakdownEl = card.querySelector("#security-active-breakdown");
  const policyTagsEl = card.querySelector("#security-policy-tags");
  const trustedCountEl = card.querySelector("#security-trusted-count");
  const trustedListEl = card.querySelector("#security-trusted-list");
  const auditCountEl = card.querySelector("#security-audit-count");
  const auditListEl = card.querySelector("#security-audit-list");

  const idleBar = card.querySelector("#security-emergency-idle");
  const triggerBtn = card.querySelector("#security-lockdown-trigger");
  const confirmBox = card.querySelector("#security-lockdown-confirm");
  const confirmLockBtn = card.querySelector("#security-lockdown-confirm-lock");
  const confirmOnlyBtn = card.querySelector("#security-lockdown-confirm-only");
  const cancelBtn = card.querySelector("#security-lockdown-cancel");
  const feedbackEl = card.querySelector("#security-feedback");

  let overview = {
    activeScreen: 0,
    activeTerminal: 0,
    activeTunnels: 0,
    activeWebShare: 0,
    activeKVM: 0,
    activeAIHub: 0,
    activeTotal: 0,
    trustedPeers: [],
    audit: [],
    policySummary: null,
    canLockScreen: true,
  };
  let lockdownState = createLockdownState();
  let loading = false;
  let revokingId = "";

  function setFeedback(text = "", tone = "neutral") {
    if (!feedbackEl) return;
    feedbackEl.textContent = text;
    feedbackEl.dataset.tone = tone;
    feedbackEl.hidden = !text;
  }

  function renderEmergencyBar() {
    const confirming = lockdownState.phase === "confirming";
    const running = lockdownState.phase === "running";
    if (idleBar) idleBar.hidden = confirming || running;
    if (confirmBox) confirmBox.hidden = !(confirming || running);
    if (triggerBtn) triggerBtn.disabled = running;
    if (confirmLockBtn) {
      confirmLockBtn.hidden = overview.canLockScreen === false;
      confirmLockBtn.disabled = running;
    }
    if (confirmOnlyBtn) confirmOnlyBtn.disabled = running;
    if (cancelBtn) cancelBtn.disabled = running;
    if (lockdownState.message) {
      setFeedback(lockdownState.message, lockdownState.tone);
    }
  }

  function renderOverview() {
    const active = buildActiveConnectionSummary(overview);
    if (activePill) {
      activePill.textContent = active.primaryLabel;
      activePill.dataset.state = active.primaryState;
    }
    if (breakdownEl) {
      breakdownEl.replaceChildren();
      for (const item of active.breakdowns) {
        const span = document.createElement("span");
        span.className = "security-breakdown-pill";
        span.textContent = item.label;
        breakdownEl.append(span);
      }
      breakdownEl.hidden = active.breakdowns.length === 0;
    }

    const peers = Array.isArray(overview.trustedPeers) ? overview.trustedPeers : [];
    if (trustedPill) trustedPill.textContent = `已记住设备 ${peers.length} 台`;
    if (trustedCountEl) trustedCountEl.textContent = String(peers.length);

    if (policyTagsEl) {
      const tags = formatPolicyBadges(overview.policySummary);
      policyTagsEl.replaceChildren();
      for (const tag of tags) {
        const span = document.createElement("span");
        span.className = "security-policy-tag";
        if (tag.tone && tag.tone !== "neutral") span.dataset.tone = tag.tone;
        span.textContent = tag.text;
        policyTagsEl.append(span);
      }
      policyTagsEl.hidden = tags.length === 0;
    }

    if (trustedListEl) {
      trustedListEl.replaceChildren();
      if (peers.length === 0) {
        const empty = document.createElement("p");
        empty.className = "security-empty";
        empty.textContent = "暂无已记住的免确认设备";
        trustedListEl.append(empty);
      } else {
        const now = new Date();
        for (const rawPeer of peers) {
          const peer = formatTrustedPeer(rawPeer, now);
          const row = document.createElement("div");
          row.className = "security-peer-row";

          const info = document.createElement("div");
          info.className = "security-peer-info";

          const main = document.createElement("div");
          main.className = "security-peer-main";

          const nameEl = document.createElement("span");
          nameEl.className = "security-peer-name";
          nameEl.textContent = peer.name;

          const idEl = document.createElement("code");
          idEl.className = "security-peer-id";
          idEl.textContent = peer.shortId;

          main.append(nameEl, idEl);
          info.append(main);

          const metaParts = [];
          if (peer.address) metaParts.push(peer.address);
          if (peer.lastSeenText) metaParts.push(`最近活跃 ${peer.lastSeenText}`);
          if (metaParts.length > 0) {
            const metaEl = document.createElement("span");
            metaEl.className = "security-peer-meta";
            metaEl.textContent = metaParts.join(" · ");
            info.append(metaEl);
          }

          const revokeBtn = document.createElement("button");
          revokeBtn.type = "button";
          revokeBtn.className = "btn-danger-subtle btn-xs";
          revokeBtn.dataset.revokePeerId = peer.id;
          revokeBtn.textContent = revokingId === peer.id ? "撤销中…" : "撤销";
          revokeBtn.disabled = Boolean(revokingId) || lockdownState.phase === "running";
          revokeBtn.addEventListener("click", () => {
            void revokePeer(peer.id, peer.name);
          });

          row.append(info, revokeBtn);
          trustedListEl.append(row);
        }
      }
    }

    const audits = Array.isArray(overview.audit) ? overview.audit : [];
    if (auditCountEl) auditCountEl.textContent = String(audits.length);
    if (auditListEl) {
      auditListEl.replaceChildren();
      if (audits.length === 0) {
        const empty = document.createElement("p");
        empty.className = "security-empty";
        empty.textContent = "暂无近期安全审计记录";
        auditListEl.append(empty);
      } else {
        const now = new Date();
        for (const rawEntry of audits) {
          const item = formatAuditEntry(rawEntry, now);
          const row = document.createElement("div");
          row.className = "security-audit-row";

          const kindEl = document.createElement("span");
          kindEl.className = "security-audit-kind";
          kindEl.dataset.kind = item.kind;
          kindEl.textContent = item.kindLabel;

          const body = document.createElement("div");
          body.className = "security-audit-body";

          const headline = document.createElement("div");
          headline.className = "security-audit-headline";
          const actionSpan = document.createElement("span");
          actionSpan.textContent = item.actionLabel;
          headline.append(actionSpan);
          if (item.peerText) {
            const peerSpan = document.createElement("span");
            peerSpan.className = "security-audit-peer";
            peerSpan.textContent = item.peerText;
            headline.append(peerSpan);
          }
          body.append(headline);

          if (item.detailText) {
            const detailEl = document.createElement("div");
            detailEl.className = "security-audit-detail";
            detailEl.textContent = item.detailText;
            body.append(detailEl);
          }

          const meta = document.createElement("div");
          meta.className = "security-audit-meta";
          if (item.timeText) {
            const timeEl = document.createElement("span");
            timeEl.className = "security-audit-time";
            timeEl.textContent = item.timeText;
            meta.append(timeEl);
          }
          const outcomeEl = document.createElement("span");
          outcomeEl.className = "security-audit-outcome";
          outcomeEl.dataset.state = item.outcomeState;
          outcomeEl.textContent = item.outcomeLabel;
          meta.append(outcomeEl);

          row.append(kindEl, body, meta);
          auditListEl.append(row);
        }
      }
    }

    renderEmergencyBar();
  }

  async function refresh({ explicit = false } = {}) {
    if (loading) return;
    loading = true;
    if (refreshBtn) refreshBtn.disabled = true;
    if (auditRefreshBtn) auditRefreshBtn.disabled = true;
    try {
      const data = await securityRequest("overview", { signal: timeoutSignal(5500) });
      if (data && typeof data === "object") {
        overview = data;
      }
      renderOverview();
      if (explicit && lockdownState.phase === "idle") {
        setFeedback("已刷新安全与信任状态。", "neutral");
      }
    } catch (err) {
      if (explicit) {
        setFeedback(err?.message || "刷新安全状态失败，请稍后重试。", "error");
      }
    } finally {
      loading = false;
      if (refreshBtn) refreshBtn.disabled = false;
      if (auditRefreshBtn) auditRefreshBtn.disabled = false;
    }
  }

  async function revokePeer(id, label) {
    if (!id || revokingId || lockdownState.phase === "running") return;
    revokingId = id;
    renderOverview();
    setFeedback(`正在撤销 ${label} 的免确认授权…`, "neutral");
    try {
      const next = await securityRequest("revoke-peer", {
        method: "POST",
        payload: { id },
        signal: timeoutSignal(6500),
      });
      if (next && typeof next === "object") {
        overview = next;
      }
      setFeedback(`已撤销 ${label} 的免确认授权。`, "ok");
      if (typeof options.onMutated === "function") {
        options.onMutated();
      }
    } catch (err) {
      setFeedback(err?.message || "撤销设备授权失败，请稍后重试。", "error");
    } finally {
      revokingId = "";
      renderOverview();
    }
  }

  async function runLockdown(event) {
    const nextState = transitionLockdownState(lockdownState, event);
    if (nextState === lockdownState || nextState.phase !== "running") return;
    lockdownState = nextState;
    renderOverview();
    try {
      const res = await securityRequest("emergency-lockdown", {
        method: "POST",
        payload: { lockScreen: lockdownState.lockScreen },
        signal: timeoutSignal(10000),
      });
      if (res?.overview && typeof res.overview === "object") {
        overview = res.overview;
      }
      lockdownState = transitionLockdownState(lockdownState, "SUCCESS", res);
      if (typeof options.onMutated === "function") {
        options.onMutated();
      }
    } catch (err) {
      lockdownState = transitionLockdownState(lockdownState, "FAIL", {
        error: err?.message,
      });
    } finally {
      renderOverview();
    }
  }

  refreshBtn?.addEventListener("click", () => void refresh({ explicit: true }));
  auditRefreshBtn?.addEventListener("click", () => void refresh({ explicit: true }));

  const trustedDetails = card.querySelector("#security-trusted-details");
  const auditDetails = card.querySelector("#security-audit-details");
  trustedDetails?.addEventListener("toggle", () => {
    if (trustedDetails.open) void refresh({ explicit: false });
  });
  auditDetails?.addEventListener("toggle", () => {
    if (auditDetails.open) void refresh({ explicit: false });
  });

  triggerBtn?.addEventListener("click", () => {
    lockdownState = transitionLockdownState(lockdownState, "TRIGGER");
    setFeedback("", "neutral");
    renderEmergencyBar();
  });

  cancelBtn?.addEventListener("click", () => {
    lockdownState = transitionLockdownState(lockdownState, "CANCEL");
    setFeedback("", "neutral");
    renderEmergencyBar();
  });

  confirmLockBtn?.addEventListener("click", () => {
    void runLockdown("CONFIRM_LOCK");
  });

  confirmOnlyBtn?.addEventListener("click", () => {
    void runLockdown("CONFIRM_DISCONNECT_ONLY");
  });

  renderOverview();

  mountedInstance = {
    refresh: () => void refresh({ explicit: false }),
    getState: () => ({ overview, lockdownState }),
  };
  return mountedInstance;
}
