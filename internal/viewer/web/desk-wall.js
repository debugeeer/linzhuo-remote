// DeskHub Wall (桌面墙): multi-machine live thumbnail grid, adaptive bandwidth
// budget calculation, and bounded-concurrency batch file dispatch.

export const DEFAULT_WALL_TOTAL_BUDGET_KBPS = 6000;
export const BATCH_UPLOAD_CONCURRENCY = 2;
export const LEGACY_FILE_LIMIT_BYTES = 512 * 1024 * 1024;
export const WALL_DENSITY_STORAGE_KEY = "linzhuo.deskWallDensity.v1";
export const WALL_DENSITY_PRESETS = Object.freeze(["auto", "large", "medium", "compact"]);

const WALL_DENSITY_OPTIONS = Object.freeze([
  { id: "auto", label: "自动", title: "按已连接设备数量自动适配网格列数与清晰度" },
  { id: "large", label: "大图", title: "大卡片视图（高清晰度，适合 2~4 台精看细节）" },
  { id: "medium", label: "标准", title: "标准网格（均衡清晰度与视野）" },
  { id: "compact", label: "紧凑", title: "小卡片紧凑网格（降低分辨率与帧率，适合多台同时巡检）" },
]);

export function normalizeWallDensity(raw) {
  const v = String(raw || "").trim().toLowerCase();
  return WALL_DENSITY_PRESETS.includes(v) ? v : "auto";
}

export function loadWallDensity(storage = globalThis.localStorage) {
  if (!storage) return "auto";
  try {
    return normalizeWallDensity(storage.getItem(WALL_DENSITY_STORAGE_KEY));
  } catch {
    return "auto";
  }
}

export function saveWallDensity(density, storage = globalThis.localStorage) {
  const normalized = normalizeWallDensity(density);
  if (!storage) return normalized;
  try {
    storage.setItem(WALL_DENSITY_STORAGE_KEY, normalized);
  } catch {
    // Ignore storage write errors.
  }
  return normalized;
}

/**
 * Picks optimal column count for "auto" grid density so 1-2 machines fill the
 * canvas comfortably while larger fleets stay compact without endless scroll.
 */
export function computeAutoWallColumns(cardCount) {
  const count = Number.isFinite(cardCount) && cardCount > 0 ? Math.floor(cardCount) : 1;
  if (count <= 1) return 1;
  if (count <= 4) return 2;
  if (count <= 6) return 3;
  return 4;
}

/**
 * Compute per-session wall thumbnail streaming budget so simultaneous wall
 * cards stay responsive without saturating Wi-Fi or CPU/GPU decoding.
 * Card density also caps resolution and frame rate (e.g., compact cards never
 * waste GPU decode bandwidth on high-res streams).
 * Guaranteed invariant: for sessionCount >= 1, perSessionKbps * sessionCount <= totalBudgetKbps.
 */
export function computeWallBandwidthBudget(
  sessionCount,
  totalBudgetKbps = DEFAULT_WALL_TOTAL_BUDGET_KBPS,
  density = "auto",
) {
  const budget = Number.isFinite(totalBudgetKbps) && totalBudgetKbps > 0
    ? Math.max(100, Math.round(totalBudgetKbps))
    : DEFAULT_WALL_TOTAL_BUDGET_KBPS;
  const count = Number.isFinite(sessionCount) && sessionCount > 0 ? Math.floor(sessionCount) : 0;
  const mode = normalizeWallDensity(density);

  let fps = 15;
  let tierKbps = 1500;
  let maxWidth = 1280;
  if (count >= 9) {
    fps = 8;
    tierKbps = 500;
    maxWidth = 480;
  } else if (count >= 7) {
    fps = 10;
    tierKbps = 850;
    maxWidth = 640;
  } else if (count >= 5) {
    fps = 12;
    tierKbps = 1000;
    maxWidth = 640;
  } else if (count >= 3) {
    fps = 15;
    tierKbps = 1500;
    maxWidth = 960;
  }

  if (mode === "compact") {
    fps = Math.min(fps, count >= 7 ? 8 : 10);
    tierKbps = Math.min(tierKbps, count >= 7 ? 500 : 900);
    maxWidth = Math.min(maxWidth, count >= 7 ? 480 : 640);
  } else if (mode === "medium") {
    maxWidth = Math.min(maxWidth, 960);
  } else if (mode === "large" && count <= 4) {
    maxWidth = 1280;
    fps = 15;
    tierKbps = 1800;
  }

  const divisor = Math.max(1, count);
  const perSessionKbps = Math.min(tierKbps, Math.floor(budget / divisor));
  return {
    fps,
    perSessionKbps,
    maxWidth,
    totalBudgetKbps: budget,
  };
}

export function formatWallBudgetLabel(budget) {
  const safe = budget && Number.isFinite(budget.totalBudgetKbps)
    ? budget
    : computeWallBandwidthBudget(1);
  const mbps = safe.totalBudgetKbps % 1000 === 0
    ? String(safe.totalBudgetKbps / 1000)
    : (safe.totalBudgetKbps / 1000).toFixed(1);
  return `总预算 ${mbps} Mbps · ${safe.fps} FPS`;
}

export function isBatchTargetConnected(target) {
  if (!target || typeof target.key !== "string" || !target.key) {
    return false;
  }
  if (target.control) {
    return target.control.readyState === "open" && target.recoveryTimer == null;
  }
  return Boolean(target.connected);
}

export function isBatchTargetEligible(target) {
  return isBatchTargetConnected(target) && target.filesSupported === true;
}

function normalizeBatchFileEntry(entry) {
  if (!entry) return null;
  const file = entry.file && typeof entry.file.size === "number" ? entry.file : entry;
  const name = typeof entry.name === "string" && entry.name
    ? entry.name
    : (typeof file?.name === "string" ? file.name : "");
  if (!name) return null;
  const size = typeof file?.size === "number" && Number.isFinite(file.size) ? file.size : 0;
  const relPath = typeof entry.relPath === "string" ? entry.relPath : "";
  return { file, name, size, relPath };
}

/**
 * Construct ordered per-target batch file upload tasks with safe filtering
 * (connected & filesSupported targets only) and deduplication by target.key.
 */
export function buildBatchFileQueue(targets, files) {
  const normalizedFiles = [];
  if (files && typeof files[Symbol.iterator] === "function") {
    for (const raw of files) {
      const normalized = normalizeBatchFileEntry(raw);
      if (normalized) normalizedFiles.push(normalized);
    }
  } else if (Array.isArray(files)) {
    for (const raw of files) {
      const normalized = normalizeBatchFileEntry(raw);
      if (normalized) normalizedFiles.push(normalized);
    }
  }

  const seen = new Set();
  const tasks = [];
  const skipped = [];

  const targetList = targets && typeof targets[Symbol.iterator] === "function" ? [...targets] : [];
  for (const target of targetList) {
    if (!target || typeof target.key !== "string" || !target.key || seen.has(target.key)) {
      continue;
    }
    seen.add(target.key);
    const name = typeof target.name === "string" && target.name ? target.name : target.key;
    if (!isBatchTargetConnected(target)) {
      skipped.push({ key: target.key, name, reason: "disconnected" });
      continue;
    }
    if (target.filesSupported !== true) {
      skipped.push({ key: target.key, name, reason: "files-unsupported" });
      continue;
    }
    if (normalizedFiles.length > 0) {
      tasks.push({
        key: target.key,
        name,
        target,
        files: normalizedFiles,
        totalFiles: normalizedFiles.length,
        completedFiles: 0,
        currentFileIndex: 0,
        currentFileName: normalizedFiles[0].name,
        status: "pending",
        progressText: "",
        error: "",
      });
    }
  }

  return {
    tasks,
    skipped,
    totalFiles: normalizedFiles.length,
  };
}

/**
 * Reduce batch file queue tasks into aggregate counts and completion flags.
 */
export function summarizeBatchQueue(queueOrTasks) {
  const tasks = Array.isArray(queueOrTasks)
    ? queueOrTasks
    : (Array.isArray(queueOrTasks?.tasks) ? queueOrTasks.tasks : []);
  const summary = {
    total: tasks.length,
    pending: 0,
    uploading: 0,
    done: 0,
    error: 0,
    canceled: 0,
    finished: 0,
    active: false,
    allDone: false,
  };
  for (const task of tasks) {
    switch (task?.status) {
      case "pending":
        summary.pending += 1;
        break;
      case "uploading":
        summary.uploading += 1;
        break;
      case "done":
        summary.done += 1;
        break;
      case "error":
        summary.error += 1;
        break;
      case "canceled":
        summary.canceled += 1;
        break;
      default:
        break;
    }
  }
  summary.finished = summary.done + summary.error + summary.canceled;
  summary.active = summary.pending > 0 || summary.uploading > 0;
  summary.allDone = summary.total > 0 && summary.done === summary.total;
  return summary;
}

export function formatBatchTaskBadge(task) {
  if (!task || !task.status) return "";
  switch (task.status) {
    case "pending":
      return "排队中";
    case "uploading": {
      const total = Number(task.totalFiles) || 0;
      if (total > 0) {
        const cur = Math.min(Math.max(1, (Number(task.currentFileIndex) || 0) + 1), total);
        return `发送中 ${cur}/${total}`;
      }
      return "发送中";
    }
    case "done":
      return "已送达";
    case "error":
      return "失败";
    case "canceled":
      return "已取消";
    default:
      return "";
  }
}

function parseProgressUpdate(task, info) {
  if (typeof info === "string") {
    task.progressText = info;
    const match = info.match(/(\d+)\s*\/\s*(\d+)/);
    if (match) {
      const currentOneBased = Number(match[1]);
      if (Number.isFinite(currentOneBased) && currentOneBased >= 1) {
        task.currentFileIndex = Math.min(task.totalFiles - 1, currentOneBased - 1);
        task.currentFileName = task.files[task.currentFileIndex]?.name || task.currentFileName;
      }
    }
    return;
  }
  if (info && typeof info === "object") {
    if (Number.isFinite(info.fileIndex) && info.fileIndex >= 0) {
      task.currentFileIndex = Math.min(Math.max(0, task.totalFiles - 1), Math.floor(info.fileIndex));
    }
    if (typeof info.fileName === "string" && info.fileName) {
      task.currentFileName = info.fileName;
    }
    if (typeof info.text === "string") {
      task.progressText = info.text;
    }
  }
}

/**
 * Execute queued per-target uploads with bounded concurrency so LAN stays
 * responsive. Errors on one target never abort sibling targets; aborting
 * `signal` cancels pending tasks and propagates to active transfers.
 */
export async function runBatchFileQueue(queue, sendTarget, options = {}) {
  const tasks = Array.isArray(queue)
    ? queue
    : (Array.isArray(queue?.tasks) ? queue.tasks : []);
  const concurrency = Math.max(
    1,
    Number.isFinite(options.concurrency) ? Math.floor(options.concurrency) : BATCH_UPLOAD_CONCURRENCY,
  );
  const signal = options.signal || null;
  const onUpdate = typeof options.onUpdate === "function" ? options.onUpdate : null;

  const notify = (task) => {
    if (onUpdate) {
      onUpdate(task, summarizeBatchQueue(tasks));
    }
  };

  let cursor = 0;

  const markRemainingCanceled = () => {
    while (cursor < tasks.length) {
      const pendingTask = tasks[cursor++];
      if (pendingTask.status === "pending") {
        pendingTask.status = "canceled";
        pendingTask.progressText = "";
        notify(pendingTask);
      }
    }
  };

  if (signal?.aborted) {
    markRemainingCanceled();
    return summarizeBatchQueue(tasks);
  }

  const onAbort = () => markRemainingCanceled();
  signal?.addEventListener?.("abort", onAbort, { once: true });

  try {
    const workerCount = Math.min(concurrency, tasks.length);
    const workers = [];
    for (let i = 0; i < workerCount; i += 1) {
      workers.push((async () => {
        while (cursor < tasks.length) {
          if (signal?.aborted) {
            markRemainingCanceled();
            return;
          }
          const task = tasks[cursor++];
          if (!task || task.status !== "pending") {
            continue;
          }
          task.status = "uploading";
          task.currentFileIndex = 0;
          task.error = "";
          notify(task);
          try {
            await sendTarget(task, signal, (progressInfo) => {
              if (task.status !== "uploading") return;
              parseProgressUpdate(task, progressInfo);
              notify(task);
            });
            if (signal?.aborted) {
              task.status = "canceled";
              task.progressText = "";
            } else {
              task.status = "done";
              task.completedFiles = task.totalFiles;
              task.progressText = "";
            }
          } catch (err) {
            if (signal?.aborted) {
              task.status = "canceled";
              task.error = "";
              task.progressText = "";
            } else {
              task.status = "error";
              task.error = err instanceof Error ? err.message : String(err || "传输失败");
            }
          }
          notify(task);
        }
      })());
    }
    await Promise.all(workers);
  } finally {
    signal?.removeEventListener?.("abort", onAbort);
  }

  return summarizeBatchQueue(tasks);
}

function collectConnectedDeviceIds(connectedSessions) {
  const connectedIds = new Set();
  if (!connectedSessions) return connectedIds;
  const values = connectedSessions instanceof Map
    ? connectedSessions.values()
    : (Array.isArray(connectedSessions) ? connectedSessions : []);
  for (const s of values) {
    if (!s) continue;
    if (typeof s.key === "string" && s.key) connectedIds.add(s.key);
    if (typeof s.deviceId === "string" && s.deviceId) connectedIds.add(s.deviceId);
  }
  return connectedIds;
}

export function selectConnectableDiscoveredDevices(discoveredDevices, connectedSessions) {
  if (!Array.isArray(discoveredDevices) || discoveredDevices.length === 0) {
    return [];
  }
  const connectedIds = collectConnectedDeviceIds(connectedSessions);
  const result = [];
  const seen = new Set();
  for (const dev of discoveredDevices) {
    if (!dev || typeof dev.id !== "string" || !dev.id || seen.has(dev.id) || connectedIds.has(dev.id)) {
      continue;
    }
    seen.add(dev.id);
    result.push(dev);
  }
  result.sort((a, b) => Number(Boolean(b.paired)) - Number(Boolean(a.paired)));
  return result;
}

export function selectConnectablePairedDevices(discoveredDevices, connectedSessions) {
  return selectConnectableDiscoveredDevices(discoveredDevices, connectedSessions)
    .filter((dev) => dev.paired === true);
}

function osLabel(rawOS) {
  const v = String(rawOS || "").toLowerCase();
  if (v === "windows" || v === "win32") return "Windows";
  if (v === "darwin" || v === "macos" || v === "mac") return "macOS";
  if (v === "linux") return "Linux";
  if (v === "android") return "Android";
  if (v === "ios") return "iOS";
  return "";
}

function buildCardStatText(session) {
  const parts = [];
  if (Number.isFinite(session.lastFps) && session.lastFps >= 0) {
    parts.push(`${session.lastFps} FPS`);
  }
  if (Number.isFinite(session.lastRttMs) && session.lastRttMs >= 0) {
    parts.push(`${session.lastRttMs} ms`);
  }
  if (parts.length > 0) {
    return parts.join(" · ");
  }
  if (session.statsText) {
    return session.statsText;
  }
  return session.hasFrame ? "采样中…" : (session.statusLabel || "正在连接");
}

function formatBatchSummaryText(summary) {
  if (!summary || summary.total === 0) return "";
  if (summary.active) {
    return `批量发送：已送达 ${summary.done}/${summary.total} · 发送中 ${summary.uploading}`;
  }
  if (summary.canceled > 0 && summary.done === 0 && summary.error === 0) {
    return "已取消批量发送";
  }
  if (summary.error > 0) {
    return `批量发送完成：已送达 ${summary.done} 台 · 失败 ${summary.error} 台`;
  }
  if (summary.canceled > 0) {
    return `批量发送已停止：已送达 ${summary.done} 台 · 取消 ${summary.canceled} 台`;
  }
  return `批量发送完成：已送达 ${summary.done} 台`;
}

export function createDeskWall(deps) {
  const {
    container,
    toggleButton,
    countBadge,
    getSessions,
    getActive,
    getDevices,
    getDelegation,
    getTabName,
    isPhoneViewer,
    canBackgroundConnect,
    sendChannel,
    sendFileQueue,
    onEnterWall,
    onExitToHome,
    onActivateSession,
    onDisconnectSession,
    onConnectDiscovered,
    onSyncVisibility,
    onShowToast,
    onLog,
  } = deps;

  if (!container || typeof document === "undefined") {
    return {
      isOpen: () => false,
      isSessionDisplayed: () => false,
      open: () => {},
      close: () => {},
      toggle: () => {},
      onSessionsChanged: () => {},
      onDevicesChanged: () => {},
      onStatsUpdated: () => {},
      onVisibilityChanged: () => {},
    };
  }

  let open = false;
  let previousActive = null;
  let connectingPaired = false;
  let density = loadWallDensity();
  const connectingDeviceIds = new Set();
  const selectedKeys = new Set();
  const sentWallState = new Map(); // session.key -> signature
  const cardRecords = new Map(); // session.key -> DOM handles
  const visibleCardKeys = new Set(); // session.key currently inside scroll viewport
  const cardKeyByElement = new WeakMap();
  const taskByKey = new Map(); // session.key -> latest batch task
  let viewportObserver = null;
  let activeBatch = null; // { controller, tasks }
  let batchSummaryTimer = 0;

  // Build static wall skeleton once inside container.
  const toolbar = document.createElement("header");
  toolbar.className = "desk-wall-toolbar";

  const titleGroup = document.createElement("div");
  titleGroup.className = "desk-wall-title-group";

  const heading = document.createElement("h2");
  heading.className = "desk-wall-heading";
  heading.textContent = "桌面墙";

  const connectedPill = document.createElement("span");
  connectedPill.className = "desk-wall-pill";

  const budgetPill = document.createElement("span");
  budgetPill.className = "desk-wall-budget-pill";

  const batchStatusEl = document.createElement("span");
  batchStatusEl.className = "desk-wall-batch-status";
  batchStatusEl.setAttribute("role", "status");
  batchStatusEl.hidden = true;

  titleGroup.append(heading, connectedPill, budgetPill, batchStatusEl);

  const actionsGroup = document.createElement("div");
  actionsGroup.className = "desk-wall-actions";

  const densityGroup = document.createElement("div");
  densityGroup.className = "desk-wall-density-group";
  densityGroup.id = "desk-wall-density";
  densityGroup.setAttribute("role", "radiogroup");
  densityGroup.setAttribute("aria-label", "画面尺寸");

  const densityButtons = new Map();
  for (const opt of WALL_DENSITY_OPTIONS) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "desk-wall-density-btn";
    btn.setAttribute("role", "radio");
    btn.dataset.density = opt.id;
    btn.setAttribute("aria-checked", String(opt.id === density));
    btn.textContent = opt.label;
    btn.title = opt.title;
    btn.addEventListener("click", () => setDensity(opt.id));
    densityButtons.set(opt.id, btn);
    densityGroup.append(btn);
  }

  const connectPairedBtn = document.createElement("button");
  connectPairedBtn.type = "button";
  connectPairedBtn.id = "desk-wall-connect-paired";
  connectPairedBtn.className = "btn-subtle btn-sm";
  connectPairedBtn.textContent = "一键连接所有已配对";
  connectPairedBtn.hidden = true;

  const selectAllBtn = document.createElement("button");
  selectAllBtn.type = "button";
  selectAllBtn.id = "desk-wall-select-all";
  selectAllBtn.className = "btn-subtle btn-sm";
  selectAllBtn.textContent = "全选已连接";

  const batchSendBtn = document.createElement("button");
  batchSendBtn.type = "button";
  batchSendBtn.id = "desk-wall-batch-send";
  batchSendBtn.className = "btn-primary btn-sm";
  batchSendBtn.textContent = "批量发送文件…";
  batchSendBtn.disabled = true;

  const batchFileInput = document.createElement("input");
  batchFileInput.type = "file";
  batchFileInput.id = "desk-wall-file-input";
  batchFileInput.multiple = true;
  batchFileInput.hidden = true;
  batchFileInput.setAttribute("aria-label", "选择批量发送的文件");

  const batchCancelBtn = document.createElement("button");
  batchCancelBtn.type = "button";
  batchCancelBtn.id = "desk-wall-batch-cancel";
  batchCancelBtn.className = "btn-danger-subtle btn-sm";
  batchCancelBtn.textContent = "取消批量发送";
  batchCancelBtn.hidden = true;

  const exitBtn = document.createElement("button");
  exitBtn.type = "button";
  exitBtn.id = "desk-wall-exit";
  exitBtn.className = "btn-ghost btn-sm";
  exitBtn.textContent = "退出桌面墙";

  actionsGroup.append(
    densityGroup,
    connectPairedBtn,
    selectAllBtn,
    batchSendBtn,
    batchFileInput,
    batchCancelBtn,
    exitBtn,
  );
  toolbar.append(titleGroup, actionsGroup);

  const bodyEl = document.createElement("div");
  bodyEl.className = "desk-wall-body";

  const gridEl = document.createElement("div");
  gridEl.className = "desk-wall-grid";
  gridEl.dataset.density = density;
  gridEl.setAttribute("aria-label", "多机实时画面网格");

  const emptyEl = document.createElement("div");
  emptyEl.className = "desk-wall-empty";
  emptyEl.hidden = true;

  const addCardEl = document.createElement("div");
  addCardEl.className = "desk-wall-add-card";
  addCardEl.hidden = true;

  bodyEl.append(gridEl, emptyEl);
  container.replaceChildren(toolbar, bodyEl);

  function sessionList() {
    const map = getSessions?.();
    return map ? [...map.values()] : [];
  }

  function findDiscoveredMeta(session) {
    const devices = getDevices?.() || [];
    return devices.find((d) => d && (d.id === session.deviceId || d.id === session.key)) || null;
  }

  function isCardInViewport(sessionKey) {
    if (!viewportObserver) return true;
    return visibleCardKeys.has(sessionKey);
  }

  function isSessionDisplayed(session) {
    if (!open || !session) return false;
    if (typeof document !== "undefined" && document.visibilityState === "hidden") {
      return false;
    }
    const map = getSessions?.();
    if (!map || map.get(session.key) !== session) {
      return false;
    }
    return isCardInViewport(session.key);
  }

  function updateConnectedPill(sessions) {
    const total = sessions.length;
    if (!viewportObserver || total === 0) {
      connectedPill.textContent = `${total} 台已连接`;
      connectedPill.title = "";
      return;
    }
    const visibleCount = sessions.filter((s) => isCardInViewport(s.key)).length;
    if (visibleCount < total) {
      connectedPill.textContent = `${total} 台已连接 · 视口 ${visibleCount} 台`;
      connectedPill.title = "滚出视口外的卡片已自动暂停推流，滚回画面即刻恢复";
    } else {
      connectedPill.textContent = `${total} 台已连接`;
      connectedPill.title = "";
    }
  }

  function ensureViewportObserver() {
    if (viewportObserver || typeof globalThis.IntersectionObserver !== "function") {
      return;
    }
    viewportObserver = new globalThis.IntersectionObserver(
      (entries) => {
        if (!open) return;
        let changed = false;
        for (const entry of entries) {
          const key = cardKeyByElement.get(entry.target);
          if (!key || !cardRecords.has(key)) continue;
          const wasVisible = visibleCardKeys.has(key);
          const nowVisible = Boolean(entry.isIntersecting);
          if (nowVisible) {
            visibleCardKeys.add(key);
          } else {
            visibleCardKeys.delete(key);
          }
          const rec = cardRecords.get(key);
          if (rec) {
            rec.card.dataset.offscreen = String(!nowVisible);
          }
          if (wasVisible !== nowVisible) {
            changed = true;
          }
        }
        if (changed) {
          const sessions = sessionList();
          updateConnectedPill(sessions);
          syncWallMode();
          onSyncVisibility?.();
        }
      },
      {
        root: bodyEl,
        rootMargin: "120px 0px",
        threshold: 0.01,
      },
    );
  }

  function setDensity(nextDensity) {
    const normalized = saveWallDensity(nextDensity);
    if (normalized === density && gridEl.dataset.density === normalized) {
      return;
    }
    density = normalized;
    for (const [id, btn] of densityButtons.entries()) {
      btn.setAttribute("aria-checked", String(id === density));
    }
    gridEl.dataset.density = density;
    if (open) {
      render();
      syncWallMode();
    }
  }

  function updateToggleButton() {
    if (!toggleButton) return;
    if (isPhoneViewer?.()) {
      toggleButton.hidden = true;
      return;
    }
    const sessions = sessionList();
    toggleButton.hidden = false;
    toggleButton.setAttribute("aria-pressed", String(open));
    toggleButton.setAttribute("aria-selected", String(open));
    toggleButton.dataset.active = String(open);
    if (countBadge) {
      countBadge.textContent = String(sessions.length);
      countBadge.hidden = sessions.length === 0;
    }
  }

  function sendWallModeOff(session) {
    if (!session) return;
    const hadSent = sentWallState.has(session.key) || session.wallModeActive;
    sentWallState.delete(session.key);
    session.wallModeActive = false;
    if (hadSent && session.wallModeSupported && session.control?.readyState === "open") {
      sendChannel(session.control, { type: "wall-mode", active: false });
    }
  }

  function syncWallMode() {
    const sessions = sessionList();
    const activeKeys = new Set(sessions.map((s) => s.key));
    for (const key of [...sentWallState.keys()]) {
      if (!activeKeys.has(key)) {
        sentWallState.delete(key);
      }
    }

    const visibleNow = open && document.visibilityState !== "hidden";
    const visibleSessions = visibleNow
      ? sessions.filter((s) => isCardInViewport(s.key))
      : [];
    const budgetCount = visibleSessions.length > 0 ? visibleSessions.length : sessions.length;
    const budget = computeWallBandwidthBudget(budgetCount, DEFAULT_WALL_TOTAL_BUDGET_KBPS, density);
    budgetPill.textContent = formatWallBudgetLabel(budget);
    budgetPill.title = `单卡上限 ${budget.perSessionKbps} kbps · 最大宽度 ${budget.maxWidth}px`;

    if (!visibleNow) {
      for (const s of sessions) {
        sendWallModeOff(s);
      }
      return;
    }

    for (const s of sessions) {
      if (!isCardInViewport(s.key)) {
        sendWallModeOff(s);
        continue;
      }
      if (!s.wallModeSupported || s.control?.readyState !== "open" || s.recoveryTimer != null) {
        continue;
      }
      const sig = `${budget.fps}:${budget.perSessionKbps}:${budget.maxWidth}`;
      if (sentWallState.get(s.key) === sig) {
        continue;
      }
      const payload = {
        type: "wall-mode",
        active: true,
        maxFps: budget.fps,
        maxKbps: budget.perSessionKbps,
        maxWidth: budget.maxWidth,
      };
      if (sendChannel(s.control, payload)) {
        sentWallState.set(s.key, sig);
        s.wallModeActive = true;
      }
    }
  }

  function syncSelectionControls() {
    const sessions = sessionList();
    const liveKeys = new Set(sessions.map((s) => s.key));
    for (const key of [...selectedKeys]) {
      if (!liveKeys.has(key)) {
        selectedKeys.delete(key);
      }
    }
    const eligible = sessions.filter((s) => isBatchTargetEligible(s));
    const eligibleKeys = new Set(eligible.map((s) => s.key));
    for (const key of [...selectedKeys]) {
      if (!eligibleKeys.has(key)) {
        selectedKeys.delete(key);
      }
    }
    const allSelected = eligible.length > 0 && eligible.every((s) => selectedKeys.has(s.key));
    selectAllBtn.disabled = eligible.length === 0 || Boolean(activeBatch);
    selectAllBtn.textContent = allSelected ? "取消全选" : "全选已连接";
    batchSendBtn.disabled = selectedKeys.size === 0 || Boolean(activeBatch);
    batchSendBtn.textContent = selectedKeys.size > 0
      ? `批量发送文件 (${selectedKeys.size})…`
      : "批量发送文件…";
    batchCancelBtn.hidden = !activeBatch;
  }

  function updateCardTransferBadge(record, sessionKey) {
    const task = taskByKey.get(sessionKey);
    if (!task) {
      record.transferBadge.hidden = true;
      record.transferBadge.textContent = "";
      delete record.transferBadge.dataset.state;
      record.transferBadge.title = "";
      return;
    }
    record.transferBadge.hidden = false;
    record.transferBadge.dataset.state = task.status;
    record.transferBadge.textContent = formatBatchTaskBadge(task);
    record.transferBadge.title = task.error || task.progressText || task.currentFileName || "";
  }

  function createCardRecord(session) {
    const card = document.createElement("article");
    card.className = "desk-wall-card";
    card.tabIndex = 0;
    card.setAttribute("role", "group");

    const head = document.createElement("div");
    head.className = "desk-wall-card-head";

    const checkLabel = document.createElement("label");
    checkLabel.className = "desk-wall-check";
    checkLabel.title = "勾选以加入批量发送文件";

    const checkbox = document.createElement("input");
    checkbox.type = "checkbox";
    checkbox.setAttribute("aria-label", `选择 ${session.name}`);
    checkbox.addEventListener("change", () => {
      if (checkbox.checked) {
        selectedKeys.add(session.key);
      } else {
        selectedKeys.delete(session.key);
      }
      card.dataset.selected = String(checkbox.checked);
      syncSelectionControls();
    });
    checkLabel.append(checkbox);

    const dot = document.createElement("span");
    dot.className = "desk-wall-dot";

    const nameEl = document.createElement("span");
    nameEl.className = "desk-wall-name";

    const osPill = document.createElement("span");
    osPill.className = "desk-wall-os";
    osPill.hidden = true;

    const aiBadge = document.createElement("span");
    aiBadge.className = "session-tab-ai";
    aiBadge.textContent = "AI";
    aiBadge.hidden = true;

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "desk-wall-card-close";
    closeBtn.textContent = "×";
    closeBtn.title = `断开 ${session.name}`;
    closeBtn.setAttribute("aria-label", closeBtn.title);
    closeBtn.addEventListener("click", (event) => {
      event.stopPropagation();
      onDisconnectSession?.(session);
    });

    head.append(checkLabel, dot, nameEl, osPill, aiBadge, closeBtn);

    const stage = document.createElement("div");
    stage.className = "desk-wall-stage";

    const video = document.createElement("video");
    video.className = "desk-wall-video";
    video.autoplay = true;
    video.muted = true;
    video.playsInline = true;
    video.disablePictureInPicture = true;

    const waiting = document.createElement("div");
    waiting.className = "desk-wall-waiting";
    waiting.textContent = "正在等待远程画面…";

    const transferBadge = document.createElement("span");
    transferBadge.className = "desk-wall-transfer-badge";
    transferBadge.hidden = true;

    const hoverCue = document.createElement("span");
    hoverCue.className = "desk-wall-hover-cue";
    hoverCue.textContent = "点击进入全屏控制";

    stage.append(video, waiting, transferBadge, hoverCue);

    const foot = document.createElement("div");
    foot.className = "desk-wall-card-foot";

    const statEl = document.createElement("span");
    statEl.className = "desk-wall-stat";

    const metaEl = document.createElement("span");
    metaEl.className = "desk-wall-meta";

    foot.append(statEl, metaEl);
    card.append(head, stage, foot);

    const activateThisCard = () => {
      const live = getSessions?.()?.get(session.key);
      if (!live) return;
      close({ silent: true, activating: live });
      onActivateSession?.(live);
    };

    card.addEventListener("click", (event) => {
      if (event.target.closest("input, label, button")) {
        return;
      }
      activateThisCard();
    });
    card.addEventListener("keydown", (event) => {
      if (event.target.closest("input, label, button")) {
        return;
      }
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        activateThisCard();
      }
    });

    return {
      card,
      checkbox,
      checkLabel,
      dot,
      nameEl,
      osPill,
      aiBadge,
      closeBtn,
      video,
      waiting,
      transferBadge,
      statEl,
      metaEl,
    };
  }

  function updateCardRecord(record, session, budget) {
    const label = getTabName ? getTabName(session) : session.name;
    record.card.setAttribute("aria-label", label);
    record.nameEl.textContent = label;
    record.nameEl.title = session.name;
    record.dot.dataset.live = String(Boolean(session.hasFrame && session.recoveryTimer == null));

    const discovered = findDiscoveredMeta(session);
    const osText = osLabel(session.hostOS || discovered?.os);
    record.osPill.textContent = osText;
    record.osPill.hidden = !osText;

    const deleg = getDelegation?.(session) || null;
    record.aiBadge.hidden = !deleg;
    if (deleg) {
      record.aiBadge.dataset.paused = String(Boolean(deleg.paused));
      record.aiBadge.title = deleg.paused
        ? "AI 委派已暂停（机主控制中）"
        : "AI 委派运行中（点击可随时观看，不中断 AI）";
    }

    const eligible = isBatchTargetEligible(session);
    record.checkbox.disabled = !eligible || Boolean(activeBatch);
    record.checkbox.checked = eligible && selectedKeys.has(session.key);
    record.card.dataset.selected = String(record.checkbox.checked);
    record.checkLabel.title = eligible
      ? "勾选以加入批量发送文件"
      : (isBatchTargetConnected(session) ? "该设备未开启文件传输" : "等待连接就绪");

    if (session.stream && record.video.srcObject !== session.stream) {
      record.video.srcObject = session.stream;
    }
    if (session.stream && record.video.paused) {
      void record.video.play().catch(() => {});
    }
    record.waiting.hidden = Boolean(session.hasFrame && session.stream);
    if (!session.hasFrame) {
      record.waiting.textContent = session.statusLabel && session.statusLabel !== "已连接"
        ? session.statusLabel
        : "正在等待远程画面…";
    }

    record.statEl.textContent = buildCardStatText(session);
    if (!session.filesSupported && session.capabilitiesReceived) {
      record.metaEl.textContent = "不支持传文件";
    } else if (session.wallModeSupported) {
      record.metaEl.textContent = `≤${budget.fps} FPS · ${(budget.perSessionKbps / 1000).toFixed(1)}M`;
    } else {
      record.metaEl.textContent = "兼容模式";
    }

    updateCardTransferBadge(record, session.key);
  }

  async function connectSingleDiscovered(device) {
    if (!device || !device.id || connectingDeviceIds.has(device.id)) return;
    if (!canBackgroundConnect?.()) {
      close({ silent: true });
      onExitToHome?.();
      return;
    }
    connectingDeviceIds.add(device.id);
    render();
    try {
      await onConnectDiscovered?.(device);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err || "连接失败");
      onShowToast?.(`${device.name || "设备"}：${msg}`, true);
    } finally {
      connectingDeviceIds.delete(device.id);
      if (open) render();
    }
  }

  async function connectAllPaired() {
    if (connectingPaired) return;
    const targets = selectConnectablePairedDevices(getDevices?.() || [], getSessions?.());
    if (targets.length === 0) return;
    if (!canBackgroundConnect?.()) {
      close({ silent: true });
      onExitToHome?.();
      return;
    }
    connectingPaired = true;
    render();
    onLog?.("wall", `batch connecting ${targets.length} paired devices`, "DeskHub");
    let cursor = 0;
    let okCount = 0;
    let failCount = 0;
    const workers = [];
    const workerCount = Math.min(BATCH_UPLOAD_CONCURRENCY, targets.length);
    for (let i = 0; i < workerCount; i += 1) {
      workers.push((async () => {
        while (cursor < targets.length) {
          const dev = targets[cursor++];
          connectingDeviceIds.add(dev.id);
          try {
            await onConnectDiscovered?.(dev);
            okCount += 1;
          } catch {
            failCount += 1;
          } finally {
            connectingDeviceIds.delete(dev.id);
            if (open) render();
          }
        }
      })());
    }
    await Promise.all(workers);
    connectingPaired = false;
    if (open) {
      render();
      syncWallMode();
    }
    if (failCount > 0 && okCount > 0) {
      onShowToast?.(`已连接 ${okCount} 台已配对设备，${failCount} 台未能连上`, true);
    } else if (failCount > 0 && okCount === 0) {
      onShowToast?.("未能连接已配对设备，请检查设备在线状态", true);
    }
  }

  function renderQuickConnectChips(containerEl, devices) {
    const listEl = document.createElement("div");
    listEl.className = "desk-wall-quick-list";
    for (const dev of devices.slice(0, 6)) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "desk-wall-quick-chip";
      const busy = connectingDeviceIds.has(dev.id);
      btn.disabled = busy;
      const dot = document.createElement("span");
      dot.className = "desk-wall-quick-dot";
      dot.dataset.paired = String(Boolean(dev.paired));
      const label = document.createElement("span");
      label.textContent = busy ? `正在连接 ${dev.name}…` : dev.name;
      btn.append(dot, label);
      btn.title = dev.paired ? "已配对设备，点击直接连入桌面墙" : "已发现设备，点击连接";
      btn.addEventListener("click", () => void connectSingleDiscovered(dev));
      listEl.append(btn);
    }
    containerEl.append(listEl);
  }

  function renderEmptyAndAddStates(sessions, discovered, paired) {
    if (sessions.length === 0) {
      gridEl.hidden = true;
      addCardEl.hidden = true;
      emptyEl.hidden = false;

      const frag = new DocumentFragment();
      const title = document.createElement("h3");
      title.className = "desk-wall-empty-title";
      title.textContent = "暂无已连接设备";

      const desc = document.createElement("p");
      desc.className = "desk-wall-empty-desc";
      desc.textContent = "连接局域网内的电脑后，可在桌面墙同屏监控实时画面并一键批量发送文件。";

      const btns = document.createElement("div");
      btns.className = "desk-wall-empty-actions";

      if (paired.length > 0 && canBackgroundConnect?.()) {
        const pairBtn = document.createElement("button");
        pairBtn.type = "button";
        pairBtn.className = "btn-primary btn-sm";
        pairBtn.disabled = connectingPaired;
        pairBtn.textContent = connectingPaired ? "正在连接已配对设备…" : "一键连接所有已配对";
        pairBtn.addEventListener("click", () => void connectAllPaired());
        btns.append(pairBtn);
      }

      const browseBtn = document.createElement("button");
      browseBtn.type = "button";
      browseBtn.className = "btn-subtle btn-sm";
      browseBtn.textContent = "连接已发现设备";
      browseBtn.addEventListener("click", () => {
        close({ silent: true });
        onExitToHome?.();
      });
      btns.append(browseBtn);

      frag.append(title, desc, btns);
      if (discovered.length > 0 && canBackgroundConnect?.()) {
        renderQuickConnectChips(frag, discovered);
      }
      emptyEl.replaceChildren(frag);
      return;
    }

    emptyEl.hidden = true;
    gridEl.hidden = false;

    if (sessions.length < 2) {
      addCardEl.hidden = false;
      const frag = new DocumentFragment();
      const title = document.createElement("strong");
      title.className = "desk-wall-add-title";
      title.textContent = "连接已发现设备";

      const hint = document.createElement("p");
      hint.className = "desk-wall-add-hint";
      hint.textContent = discovered.length > 0
        ? "再连入更多局域网电脑，即可同屏监看与批量发文件。"
        : "暂未发现其他在线电脑，可返回设备列表手动连接。";

      frag.append(title, hint);
      if (discovered.length > 0 && canBackgroundConnect?.()) {
        renderQuickConnectChips(frag, discovered);
      }

      const footBtns = document.createElement("div");
      footBtns.className = "desk-wall-add-actions";
      if (paired.length > 0 && canBackgroundConnect?.()) {
        const pairBtn = document.createElement("button");
        pairBtn.type = "button";
        pairBtn.className = "btn-primary btn-xs";
        pairBtn.disabled = connectingPaired;
        pairBtn.textContent = connectingPaired ? "正在连接已配对设备…" : "一键连接所有已配对";
        pairBtn.addEventListener("click", () => void connectAllPaired());
        footBtns.append(pairBtn);
      }
      const listBtn = document.createElement("button");
      listBtn.type = "button";
      listBtn.className = "btn-subtle btn-xs";
      listBtn.textContent = "返回设备列表";
      listBtn.addEventListener("click", () => {
        close({ silent: true });
        onExitToHome?.();
      });
      footBtns.append(listBtn);
      frag.append(footBtns);
      addCardEl.replaceChildren(frag);
      if (addCardEl.parentElement !== gridEl) {
        gridEl.append(addCardEl);
      } else {
        gridEl.append(addCardEl); // keep as last grid cell
      }
    } else {
      addCardEl.hidden = true;
      if (addCardEl.parentElement === gridEl) {
        addCardEl.remove();
      }
    }
  }

  function render() {
    updateToggleButton();
    if (!open) return;

    ensureViewportObserver();
    const sessions = sessionList();
    const visibleCount = viewportObserver
      ? sessions.filter((s) => visibleCardKeys.has(s.key) || !cardRecords.has(s.key)).length
      : sessions.length;
    const budget = computeWallBandwidthBudget(
      visibleCount > 0 ? visibleCount : sessions.length,
      DEFAULT_WALL_TOTAL_BUDGET_KBPS,
      density,
    );
    const discovered = selectConnectableDiscoveredDevices(getDevices?.() || [], getSessions?.());
    const paired = selectConnectablePairedDevices(getDevices?.() || [], getSessions?.());

    gridEl.dataset.density = density;
    const totalCards = sessions.length === 1 ? 2 : sessions.length;
    gridEl.dataset.autoCols = String(computeAutoWallColumns(totalCards));

    budgetPill.textContent = formatWallBudgetLabel(budget);
    budgetPill.title = `单卡上限 ${budget.perSessionKbps} kbps · 最大宽度 ${budget.maxWidth}px`;

    connectPairedBtn.hidden = paired.length === 0 || !canBackgroundConnect?.();
    connectPairedBtn.disabled = connectingPaired;
    connectPairedBtn.textContent = connectingPaired
      ? "正在连接已配对设备…"
      : "一键连接所有已配对";

    const liveKeys = new Set(sessions.map((s) => s.key));
    for (const [key, record] of [...cardRecords.entries()]) {
      if (!liveKeys.has(key)) {
        viewportObserver?.unobserve(record.card);
        visibleCardKeys.delete(key);
        record.video.srcObject = null;
        record.card.remove();
        cardRecords.delete(key);
      }
    }

    for (const session of sessions) {
      let record = cardRecords.get(session.key);
      if (!record) {
        record = createCardRecord(session);
        cardRecords.set(session.key, record);
        cardKeyByElement.set(record.card, session.key);
        visibleCardKeys.add(session.key); // optimistic until IntersectionObserver reports
        gridEl.append(record.card);
        viewportObserver?.observe(record.card);
      }
      updateCardRecord(record, session, budget);
    }

    updateConnectedPill(sessions);
    renderEmptyAndAddStates(sessions, discovered, paired);
    syncSelectionControls();
  }

  async function startBatchUpload(fileList) {
    if (activeBatch || !fileList || fileList.length === 0) return;
    const chosenTargets = sessionList().filter((s) => selectedKeys.has(s.key));
    const queue = buildBatchFileQueue(chosenTargets, fileList);
    if (queue.tasks.length === 0) {
      onShowToast?.("请先勾选支持文件传输的已连接设备", true);
      return;
    }

    clearTimeout(batchSummaryTimer);
    taskByKey.clear();
    for (const task of queue.tasks) {
      taskByKey.set(task.key, task);
    }

    const controller = new AbortController();
    activeBatch = { controller, tasks: queue.tasks };
    batchStatusEl.hidden = false;
    batchStatusEl.dataset.error = "false";
    batchStatusEl.textContent = formatBatchSummaryText(summarizeBatchQueue(queue.tasks));
    render();

    onLog?.("wall", `batch file dispatch start targets=${queue.tasks.length} files=${queue.totalFiles}`, "DeskHub");

    const finalSummary = await runBatchFileQueue(
      queue,
      async (task, signal, reportProgress) => {
        const session = getSessions?.()?.get(task.key);
        if (!session || !isBatchTargetEligible(session) || !session.id || !session.invite) {
          throw new Error("设备连接已断开或尚未就绪");
        }
        const headers = {
          "X-LanRemote-Invite": session.invite,
          "X-LanRemote-Session": session.id,
        };
        if (session.fileStream) {
          headers["X-LanRemote-File-Stream"] = "1";
        } else if (task.files.some((entry) => entry.size > LEGACY_FILE_LIMIT_BYTES || entry.size <= 0)) {
          throw new Error("旧版被控端仅支持不超过 512 MiB 的非空文件");
        }
        await sendFileQueue(task.files, "/api/files/upload", headers, signal, (text) => {
          reportProgress(text);
        });
      },
      {
        concurrency: BATCH_UPLOAD_CONCURRENCY,
        signal: controller.signal,
        onUpdate: (task, summary) => {
          const rec = cardRecords.get(task.key);
          if (rec) {
            updateCardTransferBadge(rec, task.key);
          }
          batchStatusEl.textContent = formatBatchSummaryText(summary);
          batchStatusEl.dataset.error = String(summary.error > 0);
        },
      },
    );

    activeBatch = null;
    batchStatusEl.textContent = formatBatchSummaryText(finalSummary);
    batchStatusEl.dataset.error = String(finalSummary.error > 0);
    syncSelectionControls();
    if (open) {
      for (const [key, rec] of cardRecords.entries()) {
        updateCardTransferBadge(rec, key);
      }
    }
    onLog?.(
      "wall",
      `batch file dispatch done ok=${finalSummary.done} err=${finalSummary.error} canceled=${finalSummary.canceled}`,
      "DeskHub",
      finalSummary.error > 0 ? "warn" : "info",
    );
    batchSummaryTimer = setTimeout(() => {
      if (!activeBatch) {
        batchStatusEl.hidden = true;
        taskByKey.clear();
        for (const [key, rec] of cardRecords.entries()) {
          updateCardTransferBadge(rec, key);
        }
      }
    }, 10000);
  }

  function openWall() {
    if (isPhoneViewer?.()) return;
    if (open) {
      render();
      syncWallMode();
      return;
    }
    previousActive = getActive?.() || null;
    open = true;
    onEnterWall?.();
    container.hidden = false;
    document.body.dataset.wall = "true";
    render();
    onSyncVisibility?.();
    syncWallMode();
  }

  function close(options = {}) {
    const { silent = false, activating = null } = options;
    if (!open) return;
    open = false;
    delete document.body.dataset.wall;
    container.hidden = true;

    // Immediately restore normal 60 FPS full-control limits on every session
    // (prioritizing the target session being activated).
    if (activating) {
      sendWallModeOff(activating);
    }
    for (const session of sessionList()) {
      sendWallModeOff(session);
    }

    // Release wall preview video bindings and viewport observer cleanly.
    viewportObserver?.disconnect();
    viewportObserver = null;
    visibleCardKeys.clear();
    for (const record of cardRecords.values()) {
      record.video.srcObject = null;
      record.card.remove();
    }
    cardRecords.clear();
    updateToggleButton();

    if (!silent) {
      const target = previousActive && getSessions?.()?.has(previousActive.key)
        ? previousActive
        : null;
      previousActive = null;
      if (target) {
        onActivateSession?.(target);
      } else {
        onExitToHome?.();
      }
    } else {
      previousActive = null;
      onSyncVisibility?.();
    }
  }

  function toggle() {
    if (open) {
      close();
    } else {
      openWall();
    }
  }

  // Event wiring
  toggleButton?.addEventListener("click", () => toggle());
  exitBtn.addEventListener("click", () => close());
  connectPairedBtn.addEventListener("click", () => void connectAllPaired());
  selectAllBtn.addEventListener("click", () => {
    const eligible = sessionList().filter((s) => isBatchTargetEligible(s));
    const allSelected = eligible.length > 0 && eligible.every((s) => selectedKeys.has(s.key));
    if (allSelected) {
      selectedKeys.clear();
    } else {
      for (const s of eligible) {
        selectedKeys.add(s.key);
      }
    }
    render();
  });
  batchSendBtn.addEventListener("click", () => {
    if (selectedKeys.size === 0 || activeBatch) return;
    batchFileInput.value = "";
    batchFileInput.click();
  });
  batchFileInput.addEventListener("change", () => {
    const chosen = Array.from(batchFileInput.files || []);
    batchFileInput.value = "";
    if (chosen.length > 0) {
      void startBatchUpload(chosen);
    }
  });
  batchCancelBtn.addEventListener("click", () => {
    activeBatch?.controller.abort();
  });

  updateToggleButton();

  return {
    isOpen: () => open,
    isSessionDisplayed,
    open: openWall,
    close,
    toggle,
    onSessionsChanged: () => {
      updateToggleButton();
      if (open) {
        render();
        onSyncVisibility?.();
        syncWallMode();
      }
    },
    onDevicesChanged: () => {
      updateToggleButton();
      if (open) {
        render();
      }
    },
    onStatsUpdated: (session) => {
      if (!open || !session) return;
      const record = cardRecords.get(session.key);
      if (record) {
        record.statEl.textContent = buildCardStatText(session);
      }
    },
    onVisibilityChanged: () => {
      if (open) {
        syncWallMode();
      }
    },
  };
}
