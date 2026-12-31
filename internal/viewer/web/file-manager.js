import { timeoutSignal } from "./compat.js";
import { createDragDepthTracker, hasDraggedFiles } from "./drag-drop.js";

const FOLDER_ICON_SVG =
  '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path></svg>';
const FILE_ICON_SVG =
  '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"></path><polyline points="14 2 14 8 20 8"></polyline></svg>';
const PREVIEW_ICON_SVG =
  '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"></path><circle cx="12" cy="12" r="3"></circle></svg>';

const TRANSFER_POLL_MS = 400;
const PREVIEW_MAX_RENDER_CHARS = 262144;

export const PREVIEW_MAX_IMAGE_BYTES = 4 * 1024 * 1024;
export const PREVIEW_MAX_TEXT_BYTES = 512 * 1024;

const PREVIEW_IMAGE_EXTS = new Set([
  ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".ico",
]);

const PREVIEW_TEXT_EXTS = new Set([
  ".txt", ".log", ".md", ".markdown",
  ".json", ".jsonl", ".yaml", ".yml",
  ".toml", ".ini", ".conf", ".cfg",
  ".env", ".csv", ".tsv", ".go",
  ".js", ".mjs", ".cjs", ".ts",
  ".tsx", ".jsx", ".py", ".sh",
  ".bash", ".zsh", ".ps1", ".bat",
  ".cmd", ".css", ".scss", ".less",
  ".html", ".htm", ".xml", ".svg",
  ".sql", ".c", ".h", ".cc",
  ".cpp", ".hpp", ".rs", ".java",
  ".kt", ".swift", ".rb", ".php",
  ".lua", ".vue", ".svelte", ".diff",
  ".patch", ".properties", ".mod", ".sum",
  ".lock", ".gitignore", ".gitattributes", ".editorconfig",
]);

const PREVIEW_TEXT_BASENAMES = new Set([
  "readme", "license", "makefile", "dockerfile",
  ".gitignore", ".gitattributes", ".env", ".editorconfig",
]);

/**
 * Classifies an entry or filename as "image", "text", or "" (not previewable).
 */
export function classifyPreviewKind(entryOrName) {
  if (!entryOrName) {
    return "";
  }
  let name = "";
  let ext = "";
  if (typeof entryOrName === "string") {
    name = entryOrName.trim();
  } else {
    if (entryOrName.isDir) {
      return "";
    }
    name = String(entryOrName.name || "").trim();
    ext = String(entryOrName.ext || "").trim().toLowerCase();
  }
  const base = name.split(/[\\/]/).pop() || name;
  const lowerBase = base.toLowerCase();
  if (!ext) {
    const dot = lowerBase.lastIndexOf(".");
    if (dot > 0) {
      ext = lowerBase.slice(dot);
    }
  } else if (!ext.startsWith(".")) {
    ext = `.${ext}`;
  }
  if (PREVIEW_IMAGE_EXTS.has(ext)) {
    return "image";
  }
  if (PREVIEW_TEXT_EXTS.has(ext) || PREVIEW_TEXT_BASENAMES.has(lowerBase)) {
    return "text";
  }
  return "";
}

/**
 * Reports whether a directory entry can be previewed inline as an image or UTF-8 text.
 */
export function isPreviewableEntry(entry) {
  if (!entry || entry.isDir) {
    return false;
  }
  return classifyPreviewKind(entry) !== "";
}

/**
 * Formats a friendly Chinese oversize message when a file exceeds preview caps.
 */
export function formatPreviewTooLargeMessage(kind, sizeBytes) {
  const hasSize = Number.isFinite(Number(sizeBytes)) && Number(sizeBytes) > 0;
  const sizeLabel = hasSize ? formatFileSize(Number(sizeBytes)) : "";
  if (kind === "image") {
    return hasSize
      ? `文件过大（${sizeLabel}，图片预览上限 4 MB），暂不支持预览，请直接下载`
      : "文件过大（图片预览上限 4 MB），暂不支持预览，请直接下载";
  }
  if (kind === "text") {
    return hasSize
      ? `文件过大（${sizeLabel}，文本预览上限 512 KB），暂不支持预览，请直接下载`
      : "文件过大（文本预览上限 512 KB），暂不支持预览，请直接下载";
  }
  return "文件过大，暂不支持预览，请直接下载";
}

/**
 * Splits a Windows or POSIX absolute path into clickable breadcrumb segments.
 */
export function parseBreadcrumbs(rawPath) {
  const input = String(rawPath || "").trim();
  if (!input) {
    return [];
  }
  const winDrive = input.match(/^([A-Za-z]:)(?:[\\/](.*))?$/);
  if (winDrive) {
    const drive = winDrive[1].toUpperCase();
    const rootPath = `${drive}\\`;
    const crumbs = [{ label: drive, path: rootPath }];
    const rest = (winDrive[2] || "").replace(/[\\/]+/g, "\\").replace(/^\\+|\\+$/g, "");
    if (!rest) {
      return crumbs;
    }
    let cur = rootPath;
    for (const seg of rest.split("\\")) {
      if (!seg) continue;
      cur = cur.endsWith("\\") ? `${cur}${seg}` : `${cur}\\${seg}`;
      crumbs.push({ label: seg, path: cur });
    }
    return crumbs;
  }

  const normalized = input.replace(/\/+/g, "/");
  if (normalized.startsWith("/")) {
    const crumbs = [{ label: "/", path: "/" }];
    const rest = normalized.slice(1).replace(/\/+$/g, "");
    if (!rest) {
      return crumbs;
    }
    let cur = "";
    for (const seg of rest.split("/")) {
      if (!seg) continue;
      cur += `/${seg}`;
      crumbs.push({ label: seg, path: cur });
    }
    return crumbs;
  }

  return [{ label: input, path: input }];
}

/**
 * Formats byte count into a compact human-readable file size string.
 */
export function formatFileSize(bytes, isDir = false) {
  if (isDir) {
    return "—";
  }
  const n = Number(bytes);
  if (!Number.isFinite(n) || n < 0) {
    return "—";
  }
  if (n < 1024) {
    return `${Math.round(n)} B`;
  }
  if (n < 1024 * 1024) {
    return `${(n / 1024).toFixed(1)} KB`;
  }
  if (n < 1024 * 1024 * 1024) {
    return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  }
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

/**
 * Formats bytes-per-second throughput for the bottom transfer status bar.
 */
export function formatTransferSpeed(bps) {
  const n = Number(bps);
  if (!Number.isFinite(n) || n <= 0) {
    return "";
  }
  if (n < 1024) {
    return `${Math.round(n)} B/s`;
  }
  if (n < 1024 * 1024) {
    return `${(n / 1024).toFixed(1)} KB/s`;
  }
  if (n < 1024 * 1024 * 1024) {
    return `${(n / (1024 * 1024)).toFixed(1)} MB/s`;
  }
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB/s`;
}

/**
 * Formats an ISO-8601 modification timestamp into compact YYYY-MM-DD HH:MM.
 */
export function formatModTime(isoString) {
  if (!isoString) {
    return "";
  }
  const d = new Date(isoString);
  if (Number.isNaN(d.getTime())) {
    return "";
  }
  const pad = (v) => String(v).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/**
 * Filters directory entries by filename substring and enforces dirs-first alphabetical sorting.
 */
export function sortAndFilterEntries(entries, query = "") {
  const list = Array.isArray(entries) ? entries : [];
  const needle = String(query || "").trim().toLowerCase();
  const filtered = needle
    ? list.filter((e) => String(e?.name || "").toLowerCase().includes(needle))
    : list.slice();
  filtered.sort((a, b) => {
    const aDir = Boolean(a?.isDir);
    const bDir = Boolean(b?.isDir);
    if (aDir !== bDir) {
      return aDir ? -1 : 1;
    }
    const aName = String(a?.name || "");
    const bName = String(b?.name || "");
    const cmp = aName.toLowerCase().localeCompare(bName.toLowerCase());
    return cmp !== 0 ? cmp : aName.localeCompare(bName);
  });
  return filtered;
}

/**
 * Formats the 2-step delete confirmation prompt text.
 */
export function formatDeleteConfirmText(count, includesDir = false) {
  const n = Math.max(0, Number(count) || 0);
  if (includesDir) {
    return `确认删除所选 ${n} 项？（含文件夹，将递归删除）`;
  }
  return `确认删除所选 ${n} 项？`;
}

/**
 * Computes transfer completion percentage (0..100).
 */
export function formatTransferProgressPercent(snap) {
  if (!snap) {
    return 0;
  }
  if (snap.status === "completed") {
    return 100;
  }
  const totalBytes = Number(snap.bytesTotal) || 0;
  const doneBytes = Number(snap.bytesDone) || 0;
  if (totalBytes > 0) {
    return Math.max(0, Math.min(100, Math.round((doneBytes / totalBytes) * 100)));
  }
  const totalFiles = Number(snap.totalFiles) || 0;
  const doneFiles = Number(snap.doneFiles) || 0;
  if (totalFiles > 0) {
    return Math.max(0, Math.min(100, Math.round((doneFiles / totalFiles) * 100)));
  }
  return 0;
}

/**
 * Creates and wires the Headless Dual-Pane File Manager modal controller.
 */
export function createFileManager({ authKey = "", backdrop = null, onLog = null } = {}) {
  if (!backdrop || typeof document === "undefined") {
    return {
      open: () => {},
      close: () => {},
      isOpen: () => false,
    };
  }

  const modal = backdrop.querySelector("#file-manager-modal");
  const titleEl = backdrop.querySelector("#fm-title");
  const refreshAllBtn = backdrop.querySelector("#fm-refresh-all");
  const closeBtn = backdrop.querySelector("#fm-close");

  // Local pane elements
  const localCountEl = backdrop.querySelector("#fm-local-count");
  const localPreviewBtn = backdrop.querySelector("#fm-local-preview");
  const localMkdirBtn = backdrop.querySelector("#fm-local-mkdir");
  const localRefreshBtn = backdrop.querySelector("#fm-local-refresh");
  const localRootsEl = backdrop.querySelector("#fm-local-roots");
  const localUpBtn = backdrop.querySelector("#fm-local-up");
  const localBreadcrumbsEl = backdrop.querySelector("#fm-local-breadcrumbs");
  const localSelectAllInput = backdrop.querySelector("#fm-local-select-all");
  const localSearchInput = backdrop.querySelector("#fm-local-search");
  const localMkdirBar = backdrop.querySelector("#fm-local-mkdir-bar");
  const localMkdirInput = backdrop.querySelector("#fm-local-mkdir-input");
  const localMkdirConfirm = backdrop.querySelector("#fm-local-mkdir-confirm");
  const localMkdirCancel = backdrop.querySelector("#fm-local-mkdir-cancel");
  const localNoticeEl = backdrop.querySelector("#fm-local-notice");
  const localListEl = backdrop.querySelector("#fm-local-list");

  // Center transfer controls
  const uploadBtn = backdrop.querySelector("#fm-upload-btn");
  const downloadBtn = backdrop.querySelector("#fm-download-btn");

  // Remote pane elements
  const remotePaneEl = backdrop.querySelector("#fm-remote-pane");
  const remoteDropOverlayEl = backdrop.querySelector("#fm-remote-drop-overlay");
  const remoteTitleEl = backdrop.querySelector("#fm-remote-title");
  const remoteCountEl = backdrop.querySelector("#fm-remote-count");
  const remotePreviewBtn = backdrop.querySelector("#fm-remote-preview");
  const remoteMkdirBtn = backdrop.querySelector("#fm-remote-mkdir");
  const remoteRenameBtn = backdrop.querySelector("#fm-remote-rename");
  const remoteDeleteBtn = backdrop.querySelector("#fm-remote-delete");
  const remoteRefreshBtn = backdrop.querySelector("#fm-remote-refresh");
  const remoteRootsEl = backdrop.querySelector("#fm-remote-roots");
  const remoteUpBtn = backdrop.querySelector("#fm-remote-up");
  const remoteBreadcrumbsEl = backdrop.querySelector("#fm-remote-breadcrumbs");
  const remoteSelectAllInput = backdrop.querySelector("#fm-remote-select-all");
  const remoteSearchInput = backdrop.querySelector("#fm-remote-search");
  const remoteMkdirBar = backdrop.querySelector("#fm-remote-mkdir-bar");
  const remoteMkdirInput = backdrop.querySelector("#fm-remote-mkdir-input");
  const remoteMkdirConfirm = backdrop.querySelector("#fm-remote-mkdir-confirm");
  const remoteMkdirCancel = backdrop.querySelector("#fm-remote-mkdir-cancel");
  const remoteRenameBar = backdrop.querySelector("#fm-remote-rename-bar");
  const remoteRenameInput = backdrop.querySelector("#fm-remote-rename-input");
  const remoteRenameConfirm = backdrop.querySelector("#fm-remote-rename-confirm");
  const remoteRenameCancel = backdrop.querySelector("#fm-remote-rename-cancel");
  const remoteDeleteConfirmBar = backdrop.querySelector("#fm-remote-delete-confirm");
  const remoteDeleteConfirmText = backdrop.querySelector("#fm-remote-delete-confirm-text");
  const remoteDeleteConfirmBtn = backdrop.querySelector("#fm-remote-delete-confirm-btn");
  const remoteDeleteCancelBtn = backdrop.querySelector("#fm-remote-delete-cancel-btn");
  const remoteNoticeEl = backdrop.querySelector("#fm-remote-notice");
  const remoteListEl = backdrop.querySelector("#fm-remote-list");

  // Preview overlay elements
  const previewOverlayEl = backdrop.querySelector("#fm-preview-overlay");
  const previewTitleEl = backdrop.querySelector("#fm-preview-title");
  const previewMetaEl = backdrop.querySelector("#fm-preview-meta");
  const previewLinesEl = backdrop.querySelector("#fm-preview-lines");
  const previewWrapBtn = backdrop.querySelector("#fm-preview-wrap");
  const previewCopyBtn = backdrop.querySelector("#fm-preview-copy");
  const previewDownloadBtn = backdrop.querySelector("#fm-preview-download");
  const previewCloseBtn = backdrop.querySelector("#fm-preview-close");
  const previewNoticeEl = backdrop.querySelector("#fm-preview-notice");
  const previewLoadingEl = backdrop.querySelector("#fm-preview-loading");
  const previewErrorEl = backdrop.querySelector("#fm-preview-error");
  const previewImageWrapEl = backdrop.querySelector("#fm-preview-image-wrap");
  const previewImageEl = backdrop.querySelector("#fm-preview-image");
  const previewTextEl = backdrop.querySelector("#fm-preview-text");

  // Bottom transfer status bar
  const transferIdleEl = backdrop.querySelector("#fm-transfer-idle");
  const transferActiveEl = backdrop.querySelector("#fm-transfer-active");
  const transferStatusBadge = backdrop.querySelector("#fm-transfer-status");
  const transferFileEl = backdrop.querySelector("#fm-transfer-file");
  const transferFilesCountEl = backdrop.querySelector("#fm-transfer-files");
  const transferBytesEl = backdrop.querySelector("#fm-transfer-bytes");
  const transferSpeedEl = backdrop.querySelector("#fm-transfer-speed");
  const transferProgressBar = backdrop.querySelector("#fm-transfer-progress");
  const transferCancelBtn = backdrop.querySelector("#fm-transfer-cancel");

  let activeDevice = null;
  let lastLocalPath = "";
  let pollTimer = 0;
  let activeTransferId = "";
  let lastCompletedTransferId = "";
  let busyMutating = false;
  let lastFocusedSide = "remote";

  // Direct OS drag-and-drop upload state
  const remoteDropTracker = createDragDepthTracker();
  let directUploadState = null;

  // Lightweight preview state
  let previewAbort = null;
  let previewObjectUrl = "";
  let previewCurrent = null; // { side, entry, textContent, blobUrl }
  let previewWrapEnabled = true;
  let previewCopyFeedbackTimer = 0;

  const localState = {
    roots: [],
    path: "",
    parent: "",
    entries: [],
    truncated: false,
    selected: new Set(),
    query: "",
    loading: false,
    error: "",
  };

  const remoteState = {
    roots: [],
    path: "",
    parent: "",
    entries: [],
    truncated: false,
    selected: new Set(),
    query: "",
    loading: false,
    error: "",
  };

  async function apiRequest(url, options = {}) {
    const method = options.method || "GET";
    const headers = { "X-LanRemote-Desktop": authKey };
    let body;
    if (options.body !== undefined) {
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(options.body);
    }
    const resp = await fetch(url, {
      method,
      headers,
      body,
      signal: timeoutSignal(options.timeoutMs || 16000),
    });
    let data = {};
    try {
      data = await resp.json();
    } catch {
      data = {};
    }
    if (!resp.ok) {
      const err = new Error(data?.error || `请求失败 (${resp.status})`);
      err.status = resp.status;
      throw err;
    }
    return data;
  }

  function isOpen() {
    return !backdrop.hidden;
  }

  function hasPendingConfirmation() {
    return Boolean(remoteDeleteConfirmBar && !remoteDeleteConfirmBar.hidden);
  }

  function hideInlineBars() {
    if (localMkdirBar) localMkdirBar.hidden = true;
    if (remoteMkdirBar) remoteMkdirBar.hidden = true;
    if (remoteRenameBar) remoteRenameBar.hidden = true;
    if (remoteDeleteConfirmBar) remoteDeleteConfirmBar.hidden = true;
  }

  function renderRoots(side) {
    const state = side === "local" ? localState : remoteState;
    const container = side === "local" ? localRootsEl : remoteRootsEl;
    if (!container) return;
    const curLower = state.path.toLowerCase();
    const frag = document.createDocumentFragment();
    for (const root of state.roots) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "fm-root-chip";
      if (root.kind === "drive") {
        btn.classList.add("is-drive");
        if (root.label !== "根目录") {
          btn.setAttribute("data-i18n-ignore", "");
        }
      }
      btn.textContent = root.label || root.path;
      btn.title = root.path;
      btn.setAttribute("aria-pressed", String(curLower !== "" && curLower === String(root.path || "").toLowerCase()));
      btn.addEventListener("click", () => {
        if (side === "local") {
          void loadLocalDir(root.path);
        } else {
          void loadRemoteDir(root.path);
        }
      });
      frag.append(btn);
    }
    container.replaceChildren(frag);
  }

  function renderBreadcrumbs(side) {
    const state = side === "local" ? localState : remoteState;
    const container = side === "local" ? localBreadcrumbsEl : remoteBreadcrumbsEl;
    const upBtn = side === "local" ? localUpBtn : remoteUpBtn;
    if (upBtn) {
      upBtn.disabled = !state.parent || state.loading;
    }
    if (!container) return;
    const crumbs = parseBreadcrumbs(state.path);
    const frag = document.createDocumentFragment();
    crumbs.forEach((crumb, idx) => {
      if (idx > 0) {
        const sep = document.createElement("span");
        sep.className = "fm-crumb-sep";
        sep.setAttribute("aria-hidden", "true");
        sep.textContent = "›";
        frag.append(sep);
      }
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "fm-crumb-btn";
      if (idx === crumbs.length - 1) {
        btn.classList.add("is-current");
      }
      btn.setAttribute("data-i18n-ignore", "");
      btn.textContent = crumb.label;
      btn.title = crumb.path;
      btn.addEventListener("click", () => {
        if (crumb.path !== state.path) {
          if (side === "local") {
            void loadLocalDir(crumb.path);
          } else {
            void loadRemoteDir(crumb.path);
          }
        }
      });
      frag.append(btn);
    });
    container.replaceChildren(frag);
    container.scrollLeft = container.scrollWidth;
  }

  function isPreviewOpen() {
    return Boolean(previewOverlayEl && !previewOverlayEl.hidden);
  }

  function singleSelectedFile(side) {
    const state = side === "local" ? localState : remoteState;
    if (state.selected.size !== 1) return null;
    const targetPath = [...state.selected][0];
    const entry = state.entries.find((e) => e.path === targetPath);
    if (!entry || entry.isDir) return null;
    return entry;
  }

  function updateActionButtons() {
    const localCount = localState.selected.size;
    const remoteCount = remoteState.selected.size;

    if (uploadBtn) {
      uploadBtn.disabled = localCount === 0 || !remoteState.path || remoteState.loading || Boolean(remoteState.error);
      uploadBtn.textContent = localCount > 0 ? `上传 → (${localCount})` : "上传 →";
    }
    if (downloadBtn) {
      downloadBtn.disabled = remoteCount === 0 || !localState.path || localState.loading || Boolean(localState.error);
      downloadBtn.textContent = remoteCount > 0 ? `← 下载 (${remoteCount})` : "← 下载";
    }
    if (localPreviewBtn) {
      localPreviewBtn.disabled = !singleSelectedFile("local") || localState.loading;
    }
    if (localMkdirBtn) {
      localMkdirBtn.disabled = !localState.path || localState.loading || busyMutating;
    }
    if (remotePreviewBtn) {
      remotePreviewBtn.disabled = !singleSelectedFile("remote") || remoteState.loading || Boolean(remoteState.error);
    }
    if (remoteMkdirBtn) {
      remoteMkdirBtn.disabled = !remoteState.path || remoteState.loading || Boolean(remoteState.error) || busyMutating;
    }
    if (remoteRenameBtn) {
      remoteRenameBtn.disabled = remoteCount !== 1 || remoteState.loading || busyMutating;
    }
    if (remoteDeleteBtn) {
      remoteDeleteBtn.disabled = remoteCount === 0 || remoteState.loading || busyMutating;
    }
  }

  function renderPaneList(side) {
    const state = side === "local" ? localState : remoteState;
    const listEl = side === "local" ? localListEl : remoteListEl;
    const countEl = side === "local" ? localCountEl : remoteCountEl;
    const selectAllInput = side === "local" ? localSelectAllInput : remoteSelectAllInput;
    const noticeEl = side === "local" ? localNoticeEl : remoteNoticeEl;
    if (!listEl) return;

    const visible = sortAndFilterEntries(state.entries, state.query);
    if (countEl) {
      countEl.textContent = state.selected.size > 0
        ? `已选 ${state.selected.size} 项`
        : `共 ${visible.length} 项`;
    }

    if (noticeEl) {
      if (state.error) {
        noticeEl.textContent = state.error;
        noticeEl.dataset.tone = "error";
        noticeEl.hidden = false;
      } else if (state.truncated) {
        noticeEl.textContent = "当前目录项目较多，仅显示前 2000 项";
        noticeEl.dataset.tone = "warn";
        noticeEl.hidden = false;
      } else {
        noticeEl.textContent = "";
        noticeEl.hidden = true;
      }
    }

    // Sync Select-All checkbox state.
    if (selectAllInput) {
      if (visible.length === 0) {
        selectAllInput.checked = false;
        selectAllInput.indeterminate = false;
        selectAllInput.disabled = true;
      } else {
        let selectedVisible = 0;
        for (const item of visible) {
          if (state.selected.has(item.path)) selectedVisible++;
        }
        selectAllInput.disabled = false;
        selectAllInput.checked = selectedVisible === visible.length;
        selectAllInput.indeterminate = selectedVisible > 0 && selectedVisible < visible.length;
      }
    }

    if (state.loading) {
      const empty = document.createElement("div");
      empty.className = "fm-empty";
      empty.textContent = "正在加载…";
      listEl.replaceChildren(empty);
      updateActionButtons();
      return;
    }

    if (state.error && visible.length === 0) {
      const empty = document.createElement("div");
      empty.className = "fm-empty is-error";
      empty.textContent = state.error;
      listEl.replaceChildren(empty);
      updateActionButtons();
      return;
    }

    if (visible.length === 0) {
      const empty = document.createElement("div");
      empty.className = "fm-empty";
      empty.textContent = state.query ? "没有匹配" : "空文件夹";
      listEl.replaceChildren(empty);
      updateActionButtons();
      return;
    }

    const frag = document.createDocumentFragment();
    for (const entry of visible) {
      const row = document.createElement("div");
      row.className = "fm-row";
      if (entry.isDir) row.classList.add("is-dir");
      const checked = state.selected.has(entry.path);
      if (checked) row.classList.add("is-selected");
      row.dataset.path = entry.path;

      const checkCell = document.createElement("span");
      checkCell.className = "fm-col-check";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = checked;
      cb.setAttribute("aria-label", entry.name);
      cb.setAttribute("data-i18n-ignore", "");
      cb.addEventListener("click", (ev) => ev.stopPropagation());
      cb.addEventListener("change", () => {
        if (cb.checked) state.selected.add(entry.path);
        else state.selected.delete(entry.path);
        if (side === "remote" && remoteDeleteConfirmBar && !remoteDeleteConfirmBar.hidden) {
          remoteDeleteConfirmBar.hidden = true;
        }
        renderPaneList(side);
      });
      checkCell.append(cb);

      const nameCell = document.createElement("span");
      nameCell.className = "fm-col-name";
      const iconSpan = document.createElement("span");
      iconSpan.className = entry.isDir ? "fm-entry-icon is-dir" : "fm-entry-icon";
      iconSpan.innerHTML = entry.isDir ? FOLDER_ICON_SVG : FILE_ICON_SVG;
      const nameText = document.createElement("span");
      nameText.className = "fm-entry-name";
      nameText.setAttribute("data-i18n-ignore", "");
      nameText.textContent = entry.name;
      nameText.title = entry.name;
      nameCell.append(iconSpan, nameText);

      const canPreview = isPreviewableEntry(entry);
      if (canPreview) {
        const previewQuickBtn = document.createElement("button");
        previewQuickBtn.type = "button";
        previewQuickBtn.className = "fm-row-preview-btn";
        previewQuickBtn.title = "预览";
        previewQuickBtn.setAttribute("aria-label", "预览");
        previewQuickBtn.innerHTML = PREVIEW_ICON_SVG;
        previewQuickBtn.addEventListener("click", (ev) => {
          ev.stopPropagation();
          void openPreview(side, entry);
        });
        nameCell.append(previewQuickBtn);
      }

      const sizeCell = document.createElement("span");
      sizeCell.className = "fm-col-size";
      sizeCell.setAttribute("data-i18n-ignore", "");
      sizeCell.textContent = formatFileSize(entry.size, entry.isDir);

      const timeCell = document.createElement("span");
      timeCell.className = "fm-col-time";
      timeCell.setAttribute("data-i18n-ignore", "");
      timeCell.textContent = formatModTime(entry.modTime);

      row.append(checkCell, nameCell, sizeCell, timeCell);

      row.addEventListener("click", () => {
        lastFocusedSide = side;
        if (state.selected.has(entry.path)) state.selected.delete(entry.path);
        else state.selected.add(entry.path);
        if (side === "remote" && remoteDeleteConfirmBar && !remoteDeleteConfirmBar.hidden) {
          remoteDeleteConfirmBar.hidden = true;
        }
        renderPaneList(side);
      });

      if (entry.isDir) {
        row.addEventListener("dblclick", (ev) => {
          ev.preventDefault();
          if (side === "local") {
            void loadLocalDir(entry.path);
          } else {
            void loadRemoteDir(entry.path);
          }
        });
      } else if (canPreview) {
        row.addEventListener("dblclick", (ev) => {
          ev.preventDefault();
          void openPreview(side, entry);
        });
      }

      frag.append(row);
    }

    listEl.replaceChildren(frag);
    updateActionButtons();
  }

  async function loadLocalRoots() {
    try {
      const data = await apiRequest("/api/fs/local/roots");
      localState.roots = Array.isArray(data.roots) ? data.roots : [];
      renderRoots("local");
      const initial = lastLocalPath || localState.roots[0]?.path || "";
      if (initial) {
        await loadLocalDir(initial);
      }
    } catch (err) {
      localState.error = err?.message || "读取本机磁盘目录失败";
      renderPaneList("local");
    }
  }

  async function loadLocalDir(targetPath) {
    localState.loading = true;
    localState.error = "";
    localState.selected.clear();
    localState.query = "";
    if (localSearchInput) localSearchInput.value = "";
    if (localMkdirBar) localMkdirBar.hidden = true;
    renderPaneList("local");
    try {
      const q = targetPath ? `?path=${encodeURIComponent(targetPath)}` : "";
      const data = await apiRequest(`/api/fs/local/list${q}`);
      localState.path = data.path || targetPath || "";
      localState.parent = data.parent || "";
      localState.entries = Array.isArray(data.entries) ? data.entries : [];
      localState.truncated = Boolean(data.truncated);
      lastLocalPath = localState.path;
    } catch (err) {
      localState.error = err?.message || "无法读取本机目录";
      localState.entries = [];
      localState.truncated = false;
    } finally {
      localState.loading = false;
      renderRoots("local");
      renderBreadcrumbs("local");
      renderPaneList("local");
    }
  }

  async function loadRemoteRoots() {
    if (!activeDevice) return;
    const deviceId = activeDevice.id;
    remoteState.loading = true;
    remoteState.error = "";
    remoteState.roots = [];
    remoteState.entries = [];
    remoteState.selected.clear();
    renderRoots("remote");
    renderBreadcrumbs("remote");
    renderPaneList("remote");
    try {
      const data = await apiRequest(`/api/fs/remote/roots?deviceId=${encodeURIComponent(deviceId)}`);
      if (!activeDevice || activeDevice.id !== deviceId) return;
      remoteState.roots = Array.isArray(data.roots) ? data.roots : [];
      renderRoots("remote");
      const initial = remoteState.roots[0]?.path || "";
      if (initial) {
        await loadRemoteDir(initial);
      } else {
        remoteState.loading = false;
        renderPaneList("remote");
      }
    } catch (err) {
      if (!activeDevice || activeDevice.id !== deviceId) return;
      remoteState.loading = false;
      remoteState.error = err?.message || "无法读取远端目录";
      renderPaneList("remote");
    }
  }

  async function loadRemoteDir(targetPath) {
    if (!activeDevice) return;
    const deviceId = activeDevice.id;
    remoteState.loading = true;
    remoteState.error = "";
    remoteState.selected.clear();
    remoteState.query = "";
    if (remoteSearchInput) remoteSearchInput.value = "";
    hideInlineBars();
    renderPaneList("remote");
    try {
      const params = new URLSearchParams({ deviceId });
      if (targetPath) params.set("path", targetPath);
      const data = await apiRequest(`/api/fs/remote/list?${params.toString()}`);
      if (!activeDevice || activeDevice.id !== deviceId) return;
      remoteState.path = data.path || targetPath || "";
      remoteState.parent = data.parent || "";
      remoteState.entries = Array.isArray(data.entries) ? data.entries : [];
      remoteState.truncated = Boolean(data.truncated);
    } catch (err) {
      if (!activeDevice || activeDevice.id !== deviceId) return;
      remoteState.error = err?.message || "无法读取远端目录";
      remoteState.entries = [];
      remoteState.truncated = false;
    } finally {
      if (activeDevice && activeDevice.id === deviceId) {
        remoteState.loading = false;
        renderRoots("remote");
        renderBreadcrumbs("remote");
        renderPaneList("remote");
      }
    }
  }

  async function submitLocalMkdir() {
    const name = String(localMkdirInput?.value || "").trim();
    if (!name || !localState.path || busyMutating) return;
    busyMutating = true;
    updateActionButtons();
    try {
      await apiRequest("/api/fs/local/mkdir", {
        method: "POST",
        body: { dir: localState.path, name },
      });
      if (localMkdirBar) localMkdirBar.hidden = true;
      await loadLocalDir(localState.path);
    } catch (err) {
      localState.error = err?.message || "新建文件夹失败";
      renderPaneList("local");
    } finally {
      busyMutating = false;
      updateActionButtons();
    }
  }

  async function submitRemoteMkdir() {
    if (!activeDevice) return;
    const name = String(remoteMkdirInput?.value || "").trim();
    if (!name || !remoteState.path || busyMutating) return;
    busyMutating = true;
    updateActionButtons();
    try {
      await apiRequest("/api/fs/remote/mkdir", {
        method: "POST",
        body: { deviceId: activeDevice.id, dir: remoteState.path, name },
      });
      if (remoteMkdirBar) remoteMkdirBar.hidden = true;
      await loadRemoteDir(remoteState.path);
    } catch (err) {
      remoteState.error = err?.message || "新建远端文件夹失败";
      renderPaneList("remote");
    } finally {
      busyMutating = false;
      updateActionButtons();
    }
  }

  function openRemoteRenameBar() {
    if (remoteState.selected.size !== 1) return;
    const targetPath = [...remoteState.selected][0];
    const entry = remoteState.entries.find((e) => e.path === targetPath);
    if (!entry || !remoteRenameBar || !remoteRenameInput) return;
    hideInlineBars();
    remoteRenameBar.hidden = false;
    remoteRenameInput.value = entry.name;
    remoteRenameInput.focus();
    const dot = !entry.isDir ? entry.name.lastIndexOf(".") : -1;
    if (dot > 0) {
      remoteRenameInput.setSelectionRange(0, dot);
    } else {
      remoteRenameInput.select();
    }
  }

  async function submitRemoteRename() {
    if (!activeDevice || remoteState.selected.size !== 1 || busyMutating) return;
    const targetPath = [...remoteState.selected][0];
    const newName = String(remoteRenameInput?.value || "").trim();
    if (!newName) return;
    busyMutating = true;
    updateActionButtons();
    try {
      await apiRequest("/api/fs/remote/rename", {
        method: "POST",
        body: { deviceId: activeDevice.id, path: targetPath, newName },
      });
      if (remoteRenameBar) remoteRenameBar.hidden = true;
      await loadRemoteDir(remoteState.path);
    } catch (err) {
      remoteState.error = err?.message || "重命名失败";
      renderPaneList("remote");
    } finally {
      busyMutating = false;
      updateActionButtons();
    }
  }

  function openRemoteDeleteConfirm() {
    if (remoteState.selected.size === 0 || !remoteDeleteConfirmBar || !remoteDeleteConfirmText) return;
    hideInlineBars();
    const selectedEntries = remoteState.entries.filter((e) => remoteState.selected.has(e.path));
    const includesDir = selectedEntries.some((e) => e.isDir);
    remoteDeleteConfirmText.textContent = formatDeleteConfirmText(remoteState.selected.size, includesDir);
    remoteDeleteConfirmBar.hidden = false;
    remoteDeleteCancelBtn?.focus();
  }

  async function executeRemoteDelete() {
    if (!activeDevice || remoteState.selected.size === 0 || busyMutating) return;
    busyMutating = true;
    if (remoteDeleteConfirmBtn) remoteDeleteConfirmBtn.disabled = true;
    updateActionButtons();
    const targets = [...remoteState.selected];
    const entryByPath = new Map(remoteState.entries.map((e) => [e.path, e]));
    let lastErr = "";
    for (const targetPath of targets) {
      const entry = entryByPath.get(targetPath);
      try {
        await apiRequest("/api/fs/remote/delete", {
          method: "POST",
          body: {
            deviceId: activeDevice.id,
            path: targetPath,
            recursive: Boolean(entry?.isDir),
          },
        });
      } catch (err) {
        lastErr = err?.message || "删除失败";
      }
    }
    if (remoteDeleteConfirmBar) remoteDeleteConfirmBar.hidden = true;
    if (remoteDeleteConfirmBtn) remoteDeleteConfirmBtn.disabled = false;
    busyMutating = false;
    await loadRemoteDir(remoteState.path);
    if (lastErr) {
      remoteState.error = lastErr;
      renderPaneList("remote");
    }
  }

  function renderTransferBar(snap) {
    if (!transferIdleEl || !transferActiveEl) return;
    if (!snap) {
      transferIdleEl.hidden = false;
      transferActiveEl.hidden = true;
      activeTransferId = "";
      return;
    }
    transferIdleEl.hidden = true;
    transferActiveEl.hidden = false;

    const active = snap.status === "running" || snap.status === "queued";
    activeTransferId = active ? snap.id : "";

    let badgeLabel = "传输中";
    let tone = "running";
    if (snap.status === "queued") {
      badgeLabel = "排队中";
      tone = "running";
    } else if (snap.status === "running") {
      badgeLabel = snap.direction === "upload" ? "上传中" : "下载中";
      tone = "running";
    } else if (snap.status === "completed") {
      badgeLabel = "已完成";
      tone = "done";
    } else if (snap.status === "canceled") {
      badgeLabel = "已取消";
      tone = "muted";
    } else if (snap.status === "failed") {
      badgeLabel = "传输失败";
      tone = "error";
    }

    if (transferStatusBadge) {
      transferStatusBadge.textContent = badgeLabel;
      transferStatusBadge.dataset.tone = tone;
    }
    if (transferFileEl) {
      if (snap.status === "failed" && snap.error) {
        transferFileEl.textContent = snap.error;
        transferFileEl.removeAttribute("data-i18n-ignore");
      } else {
        transferFileEl.setAttribute("data-i18n-ignore", "");
        transferFileEl.textContent = snap.currentFile || snap.deviceName || "";
      }
    }
    if (transferFilesCountEl) {
      const total = Number(snap.totalFiles) || 0;
      const done = Number(snap.doneFiles) || 0;
      transferFilesCountEl.textContent = total > 0 ? `${done}/${total}` : "";
    }
    if (transferBytesEl) {
      const totalB = Number(snap.bytesTotal) || 0;
      const doneB = Number(snap.bytesDone) || 0;
      transferBytesEl.textContent = totalB > 0
        ? `${formatFileSize(doneB)} / ${formatFileSize(totalB)}`
        : doneB > 0 ? formatFileSize(doneB) : "";
    }
    if (transferSpeedEl) {
      transferSpeedEl.textContent = active ? formatTransferSpeed(snap.speedBps) : "";
    }
    if (transferProgressBar) {
      transferProgressBar.value = formatTransferProgressPercent(snap);
    }
    if (transferCancelBtn) {
      transferCancelBtn.hidden = !active;
      transferCancelBtn.disabled = !active;
    }
  }

  function stopTransferPoll() {
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = 0;
    }
  }

  function scheduleTransferPoll() {
    stopTransferPoll();
    if (!isOpen()) return;
    pollTimer = setTimeout(() => void pollTransfers(), TRANSFER_POLL_MS);
  }

  async function pollTransfers() {
    if (!isOpen() || directUploadState) return;
    try {
      const data = await apiRequest("/api/fs/transfers", { timeoutMs: 6000 });
      if (directUploadState) return;
      const list = Array.isArray(data.transfers) ? data.transfers : [];
      const activeJob = list.find((item) => item.status === "running" || item.status === "queued");
      const targetJob = activeJob || list.find((item) => activeDevice && item.deviceId === activeDevice.id) || list[0] || null;
      renderTransferBar(targetJob);

      if (targetJob && targetJob.status === "completed" && targetJob.id !== lastCompletedTransferId) {
        lastCompletedTransferId = targetJob.id;
        if (targetJob.direction === "upload" && remoteState.path) {
          void loadRemoteDir(remoteState.path);
        } else if (targetJob.direction === "download" && localState.path) {
          void loadLocalDir(localState.path);
        }
      }

      if (activeJob) {
        scheduleTransferPoll();
      } else {
        stopTransferPoll();
      }
    } catch {
      if (activeTransferId && !directUploadState) {
        scheduleTransferPoll();
      }
    }
  }

  async function startTransferForPaths(direction, sourcePaths) {
    if (!activeDevice) return false;
    const isUpload = direction === "upload";
    const targetDir = isUpload ? remoteState.path : localState.path;
    if (!Array.isArray(sourcePaths) || sourcePaths.length === 0 || !targetDir) return false;

    try {
      const snap = await apiRequest("/api/fs/transfer", {
        method: "POST",
        body: {
          deviceId: activeDevice.id,
          deviceName: activeDevice.name,
          direction,
          sourcePaths,
          targetDir,
          overwrite: false,
        },
      });
      renderTransferBar(snap);
      scheduleTransferPoll();
      onLog?.("file-manager", `started ${direction} (${sourcePaths.length} items) -> ${activeDevice.name}`);
      return true;
    } catch (err) {
      const msg = err?.message || "启动文件传输失败";
      if (isUpload) {
        remoteState.error = msg;
        renderPaneList("remote");
      } else {
        localState.error = msg;
        renderPaneList("local");
      }
      return false;
    }
  }

  async function startTransfer(direction) {
    const isUpload = direction === "upload";
    const sourcePaths = isUpload ? [...localState.selected] : [...remoteState.selected];
    const ok = await startTransferForPaths(direction, sourcePaths);
    if (!ok) return;
    if (isUpload) {
      localState.selected.clear();
      renderPaneList("local");
    } else {
      remoteState.selected.clear();
      renderPaneList("remote");
    }
  }

  async function cancelActiveTransfer() {
    if (directUploadState) {
      directUploadState.canceled = true;
      try {
        directUploadState.xhr?.abort();
      } catch {
        // Ignore abort errors.
      }
      return;
    }
    if (!activeTransferId) return;
    if (transferCancelBtn) transferCancelBtn.disabled = true;
    try {
      const res = await apiRequest("/api/fs/transfer/cancel", {
        method: "POST",
        body: { id: activeTransferId },
      });
      if (res?.transfer) {
        renderTransferBar(res.transfer);
      }
      void pollTransfers();
    } catch {
      if (transferCancelBtn) transferCancelBtn.disabled = false;
    }
  }

  // --- Lightweight file preview ---

  function revokePreviewUrl() {
    if (previewObjectUrl) {
      try {
        URL.revokeObjectURL(previewObjectUrl);
      } catch {
        // Ignore revoke errors.
      }
      previewObjectUrl = "";
    }
  }

  function resetPreviewCopyButton() {
    if (previewCopyFeedbackTimer) {
      clearTimeout(previewCopyFeedbackTimer);
      previewCopyFeedbackTimer = 0;
    }
    if (previewCopyBtn) {
      previewCopyBtn.textContent = "复制文本";
    }
  }

  function closePreview() {
    if (previewAbort) {
      previewAbort.abort();
      previewAbort = null;
    }
    revokePreviewUrl();
    resetPreviewCopyButton();
    previewCurrent = null;
    if (previewImageEl) {
      previewImageEl.onload = null;
      previewImageEl.onerror = null;
      previewImageEl.removeAttribute("src");
    }
    if (previewTextEl) {
      previewTextEl.textContent = "";
      previewTextEl.hidden = true;
    }
    if (previewImageWrapEl) previewImageWrapEl.hidden = true;
    if (previewLoadingEl) previewLoadingEl.hidden = true;
    if (previewErrorEl) {
      previewErrorEl.textContent = "";
      previewErrorEl.hidden = true;
    }
    if (previewNoticeEl) {
      previewNoticeEl.textContent = "";
      previewNoticeEl.hidden = true;
    }
    if (previewLinesEl) {
      previewLinesEl.textContent = "";
      previewLinesEl.hidden = true;
    }
    if (previewWrapBtn) previewWrapBtn.hidden = true;
    if (previewCopyBtn) previewCopyBtn.hidden = true;
    if (previewDownloadBtn) previewDownloadBtn.hidden = true;
    if (previewOverlayEl) previewOverlayEl.hidden = true;
  }

  function showPreviewError(msg) {
    if (previewLoadingEl) previewLoadingEl.hidden = true;
    if (previewImageWrapEl) previewImageWrapEl.hidden = true;
    if (previewTextEl) previewTextEl.hidden = true;
    if (previewWrapBtn) previewWrapBtn.hidden = true;
    if (previewCopyBtn) previewCopyBtn.hidden = true;
    if (previewErrorEl) {
      previewErrorEl.textContent = msg || "暂不支持预览此文件类型";
      previewErrorEl.hidden = false;
    }
  }

  async function writePreviewClipboard(text) {
    if (!text) return false;
    try {
      if (authKey && typeof window !== "undefined" && typeof window.lanremoteClipboard === "function") {
        await window.lanremoteClipboard(text);
        return true;
      }
      if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch {
      return false;
    }
    return false;
  }

  async function openPreview(side, entry) {
    if (!entry || entry.isDir || !previewOverlayEl) return;
    if (side === "remote" && !activeDevice) return;

    closePreview();
    previewCurrent = { side, entry, textContent: "", blobUrl: "" };

    if (previewTitleEl) previewTitleEl.textContent = entry.name || "";
    if (previewMetaEl) previewMetaEl.textContent = formatFileSize(entry.size, false);
    if (previewDownloadBtn) {
      previewDownloadBtn.hidden = side !== "remote";
      previewDownloadBtn.disabled = false;
    }
    previewOverlayEl.hidden = false;
    previewCloseBtn?.focus();

    const kindHint = classifyPreviewKind(entry);
    if (kindHint === "image" && Number(entry.size) > PREVIEW_MAX_IMAGE_BYTES) {
      showPreviewError(formatPreviewTooLargeMessage("image", entry.size));
      return;
    }
    if (kindHint === "text" && Number(entry.size) > PREVIEW_MAX_TEXT_BYTES) {
      showPreviewError(formatPreviewTooLargeMessage("text", entry.size));
      return;
    }

    if (previewLoadingEl) previewLoadingEl.hidden = false;
    const ctrl = new AbortController();
    previewAbort = ctrl;
    const timer = setTimeout(() => ctrl.abort(), 16000);

    try {
      const endpoint = side === "local"
        ? `/api/fs/local/preview?path=${encodeURIComponent(entry.path)}`
        : `/api/fs/remote/preview?deviceId=${encodeURIComponent(activeDevice.id)}&path=${encodeURIComponent(entry.path)}`;
      const resp = await fetch(endpoint, {
        method: "GET",
        headers: { "X-LanRemote-Desktop": authKey },
        signal: ctrl.signal,
      });
      if (previewAbort !== ctrl) return;

      if (!resp.ok) {
        let errMsg = `预览失败 (${resp.status})`;
        try {
          const errData = await resp.json();
          if (errData?.error) errMsg = errData.error;
        } catch {
          // Use fallback error message.
        }
        showPreviewError(errMsg);
        return;
      }

      const contentType = (resp.headers.get("Content-Type") || "").toLowerCase();
      const headerKind = (resp.headers.get("X-Linzhuo-Preview-Kind") || "").toLowerCase();
      const isImage = headerKind === "image" || (contentType.startsWith("image/") && !contentType.includes("svg"));

      if (isImage) {
        const blob = await resp.blob();
        if (previewAbort !== ctrl) return;
        const objectUrl = URL.createObjectURL(blob);
        previewObjectUrl = objectUrl;
        if (previewCurrent) previewCurrent.blobUrl = objectUrl;
        if (previewLoadingEl) previewLoadingEl.hidden = true;
        if (previewImageEl && previewImageWrapEl) {
          previewImageEl.alt = entry.name || "";
          previewImageEl.onload = () => {
            if (previewMetaEl && previewImageEl.naturalWidth > 0 && previewImageEl.naturalHeight > 0) {
              previewMetaEl.textContent = `${previewImageEl.naturalWidth} × ${previewImageEl.naturalHeight} · ${formatFileSize(entry.size, false)}`;
            }
          };
          previewImageEl.onerror = () => {
            showPreviewError("图片解码失败，请直接下载查看");
          };
          previewImageEl.src = objectUrl;
          previewImageWrapEl.hidden = false;
        }
        return;
      }

      const rawText = await resp.text();
      if (previewAbort !== ctrl) return;
      if (previewCurrent) previewCurrent.textContent = rawText;

      let displayText = rawText;
      let truncated = resp.headers.get("X-Linzhuo-Preview-Truncated") === "1";
      if (displayText.length > PREVIEW_MAX_RENDER_CHARS) {
        displayText = displayText.slice(0, PREVIEW_MAX_RENDER_CHARS);
        truncated = true;
      }

      const lineCount = rawText === "" ? 0 : rawText.split(/\r\n|\r|\n/).length;
      if (previewLinesEl) {
        previewLinesEl.textContent = `${lineCount} 行`;
        previewLinesEl.hidden = false;
      }
      if (previewNoticeEl && truncated) {
        previewNoticeEl.textContent = "内容较长，已截断显示；如需完整内容请下载查看";
        previewNoticeEl.hidden = false;
      }
      if (previewLoadingEl) previewLoadingEl.hidden = true;
      if (previewTextEl) {
        previewTextEl.textContent = displayText;
        previewTextEl.classList.toggle("is-wrapped", previewWrapEnabled);
        previewTextEl.hidden = false;
      }
      if (previewWrapBtn) {
        previewWrapBtn.hidden = false;
        previewWrapBtn.setAttribute("aria-pressed", String(previewWrapEnabled));
      }
      if (previewCopyBtn) {
        previewCopyBtn.hidden = false;
        resetPreviewCopyButton();
      }
    } catch (err) {
      if (previewAbort !== ctrl) return;
      if (err?.name === "AbortError") {
        showPreviewError("加载预览超时，请重试或直接下载");
      } else {
        showPreviewError(err?.message || "加载预览失败");
      }
    } finally {
      clearTimeout(timer);
      if (previewAbort === ctrl) {
        previewAbort = null;
      }
    }
  }

  // --- Direct OS drag-and-drop upload onto remote pane ---

  function setRemoteDropHighlight(active) {
    if (remotePaneEl) remotePaneEl.classList.toggle("is-drop-target", active);
    if (remoteDropOverlayEl) remoteDropOverlayEl.hidden = !active;
  }

  function clearRemoteDropHighlight() {
    remoteDropTracker.reset();
    setRemoteDropHighlight(false);
  }

  function canAcceptRemoteDrop() {
    return Boolean(
      isOpen()
      && !isPreviewOpen()
      && activeDevice
      && remoteState.path
      && !remoteState.loading
      && !remoteState.error,
    );
  }

  function extractDroppedRegularFiles(dataTransfer) {
    const files = [];
    let skippedDirs = 0;
    const items = dataTransfer?.items;
    if (items && items.length > 0) {
      for (let i = 0; i < items.length; i++) {
        const item = items[i];
        if (!item || item.kind !== "file") continue;
        const entry = typeof item.webkitGetAsEntry === "function" ? item.webkitGetAsEntry() : null;
        if (entry && entry.isDirectory) {
          skippedDirs++;
          continue;
        }
        const f = item.getAsFile();
        if (f) files.push(f);
      }
    } else if (dataTransfer?.files && dataTransfer.files.length > 0) {
      for (let i = 0; i < dataTransfer.files.length; i++) {
        const f = dataTransfer.files[i];
        if (f) files.push(f);
      }
    }
    return { files, skippedDirs };
  }

  function uploadOneDirectFile(deviceId, remoteDir, file, state, completedBytesBefore, onProgress) {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      state.xhr = xhr;
      const endpoint = `/api/fs/remote/upload-direct?deviceId=${encodeURIComponent(deviceId)}&dir=${encodeURIComponent(remoteDir)}&name=${encodeURIComponent(file.name)}&overwrite=0`;
      xhr.open("POST", endpoint, true);
      xhr.setRequestHeader("X-LanRemote-Desktop", authKey);
      xhr.setRequestHeader("Content-Type", "application/octet-stream");

      xhr.upload.onprogress = (ev) => {
        if (state.canceled) return;
        const loaded = ev.lengthComputable ? Math.min(ev.loaded, file.size || ev.total) : ev.loaded;
        onProgress(completedBytesBefore + loaded);
      };

      xhr.onload = () => {
        state.xhr = null;
        let data = {};
        try {
          data = JSON.parse(xhr.responseText || "{}");
        } catch {
          data = {};
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          resolve(data);
        } else {
          reject(new Error(data?.error || `上传 ${file.name} 失败 (${xhr.status})`));
        }
      };

      xhr.onerror = () => {
        state.xhr = null;
        reject(new Error(`上传 ${file.name} 中断，请检查网络连接`));
      };

      xhr.onabort = () => {
        state.xhr = null;
        const abortErr = new Error("文件上传已取消");
        abortErr.canceled = true;
        reject(abortErr);
      };

      xhr.send(file);
    });
  }

  async function uploadDroppedOSFiles(files, skippedDirs) {
    if (!activeDevice || !remoteState.path) return;
    if (files.length === 0) {
      if (skippedDirs > 0) {
        remoteState.error = "暂不支持直接拖放文件夹，请从左侧本机栏勾选后点「上传 →」";
        renderPaneList("remote");
      }
      return;
    }
    if (directUploadState) {
      remoteState.error = "当前已有拖放上传正在进行，请等待完成或先取消";
      renderPaneList("remote");
      return;
    }

    stopTransferPoll();
    const deviceId = activeDevice.id;
    const deviceName = activeDevice.name;
    const targetDir = remoteState.path;
    const totalFiles = files.length;
    const totalBytes = files.reduce((sum, f) => sum + Math.max(0, Number(f.size) || 0), 0);
    const startedAt = Date.now();
    let lastSampleAt = startedAt;
    let lastSampleBytes = 0;
    let speedBps = 0;
    let doneFiles = 0;
    let completedBytes = 0;

    const state = { xhr: null, canceled: false };
    directUploadState = state;

    const emitSnap = (status, currentFile, bytesDone, errorMsg = "") => {
      const now = Date.now();
      if (status === "running") {
        const dt = (now - lastSampleAt) / 1000;
        if (dt >= 0.2) {
          const inst = Math.max(0, bytesDone - lastSampleBytes) / dt;
          speedBps = speedBps === 0 ? Math.round(inst) : Math.round(0.65 * inst + 0.35 * speedBps);
          lastSampleAt = now;
          lastSampleBytes = bytesDone;
        }
      } else if (status === "completed") {
        const elapsed = (now - startedAt) / 1000;
        speedBps = elapsed > 0 && bytesDone > 0 ? Math.round(bytesDone / elapsed) : 0;
      } else {
        speedBps = 0;
      }
      renderTransferBar({
        id: "direct-upload",
        deviceId,
        deviceName,
        direction: "upload",
        currentFile,
        doneFiles,
        totalFiles,
        bytesDone,
        bytesTotal: totalBytes,
        speedBps,
        status,
        error: errorMsg,
      });
    };

    try {
      for (const file of files) {
        if (state.canceled) break;
        emitSnap("running", file.name, completedBytes);
        await uploadOneDirectFile(deviceId, targetDir, file, state, completedBytes, (curBytes) => {
          emitSnap("running", file.name, curBytes);
        });
        completedBytes += Math.max(0, Number(file.size) || 0);
        doneFiles++;
        emitSnap("running", file.name, completedBytes);
      }

      if (state.canceled) {
        emitSnap("canceled", "", completedBytes);
      } else {
        emitSnap("completed", "", completedBytes);
        onLog?.("file-manager", `direct-uploaded ${doneFiles} dropped file(s) -> ${deviceName}`);
      }
    } catch (err) {
      if (state.canceled || err?.canceled) {
        emitSnap("canceled", "", completedBytes);
      } else {
        const msg = err?.message || "拖放上传失败";
        emitSnap("failed", "", completedBytes, msg);
        remoteState.error = msg;
        renderPaneList("remote");
      }
    } finally {
      directUploadState = null;
      if (doneFiles > 0 && isOpen() && activeDevice?.id === deviceId && remoteState.path === targetDir) {
        await loadRemoteDir(targetDir);
      }
      if (skippedDirs > 0 && isOpen() && activeDevice?.id === deviceId) {
        remoteState.error = "已跳过拖放的文件夹；如需上传文件夹，请从左侧本机栏勾选后点「上传 →」";
        renderPaneList("remote");
      }
    }
  }

  function open(device) {
    if (!device || !device.id || !authKey) return;
    activeDevice = {
      id: device.id,
      name: device.displayName || device.name || device.address || "远程电脑",
    };
    closePreview();
    clearRemoteDropHighlight();
    hideInlineBars();
    localState.error = "";
    remoteState.error = "";
    localState.selected.clear();
    remoteState.selected.clear();
    if (titleEl) {
      titleEl.textContent = `文件管理 · ${activeDevice.name}（无画面模式）`;
    }
    if (remoteTitleEl) {
      remoteTitleEl.textContent = `远端文件 · ${activeDevice.name}`;
    }
    backdrop.hidden = false;
    closeBtn?.focus();
    void loadLocalRoots();
    void loadRemoteRoots();
    void pollTransfers();
  }

  function close() {
    if (!isOpen()) return;
    closePreview();
    clearRemoteDropHighlight();
    if (directUploadState) {
      directUploadState.canceled = true;
      try {
        directUploadState.xhr?.abort();
      } catch {
        // Ignore abort errors.
      }
    }
    hideInlineBars();
    stopTransferPoll();
    backdrop.hidden = true;
  }

  function handleEscape() {
    if (!isOpen()) return false;
    if (isPreviewOpen()) {
      closePreview();
      return true;
    }
    if (hasPendingConfirmation()) {
      remoteDeleteConfirmBar.hidden = true;
      return true;
    }
    if ((localMkdirBar && !localMkdirBar.hidden) ||
        (remoteMkdirBar && !remoteMkdirBar.hidden) ||
        (remoteRenameBar && !remoteRenameBar.hidden)) {
      hideInlineBars();
      return true;
    }
    close();
    return true;
  }

  // Event bindings
  closeBtn?.addEventListener("click", () => close());
  refreshAllBtn?.addEventListener("click", () => {
    if (localState.path) void loadLocalDir(localState.path);
    else void loadLocalRoots();
    if (remoteState.path) void loadRemoteDir(remoteState.path);
    else void loadRemoteRoots();
    void pollTransfers();
  });

  backdrop.addEventListener("click", (ev) => {
    if (ev.target === backdrop && !hasPendingConfirmation() && !isPreviewOpen()) {
      close();
    }
  });

  document.addEventListener("keydown", (ev) => {
    if (!isOpen()) return;
    if (ev.key === "Escape") {
      ev.preventDefault();
      ev.stopImmediatePropagation();
      handleEscape();
      return;
    }
    if (ev.key === " " && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
      const activeTag = document.activeElement?.tagName;
      if (activeTag === "INPUT" || activeTag === "TEXTAREA" || activeTag === "SELECT" || activeTag === "BUTTON") {
        return;
      }
      if (isPreviewOpen()) {
        ev.preventDefault();
        closePreview();
        return;
      }
      const primary = singleSelectedFile(lastFocusedSide);
      const otherSide = lastFocusedSide === "remote" ? "local" : "remote";
      const fallback = primary ? null : singleSelectedFile(otherSide);
      const chosenSide = primary ? lastFocusedSide : (fallback ? otherSide : "");
      const chosenEntry = primary || fallback;
      if (chosenEntry && isPreviewableEntry(chosenEntry)) {
        ev.preventDefault();
        void openPreview(chosenSide, chosenEntry);
      }
    }
  }, true);

  // Preview overlay bindings
  previewCloseBtn?.addEventListener("click", () => closePreview());
  previewOverlayEl?.addEventListener("click", (ev) => {
    if (ev.target === previewOverlayEl) {
      closePreview();
    }
  });
  previewWrapBtn?.addEventListener("click", () => {
    previewWrapEnabled = !previewWrapEnabled;
    previewWrapBtn.setAttribute("aria-pressed", String(previewWrapEnabled));
    if (previewTextEl) {
      previewTextEl.classList.toggle("is-wrapped", previewWrapEnabled);
    }
  });
  previewCopyBtn?.addEventListener("click", async () => {
    const text = previewCurrent?.textContent ?? "";
    const ok = await writePreviewClipboard(text);
    if (!previewCopyBtn) return;
    resetPreviewCopyButton();
    previewCopyBtn.textContent = ok ? "已复制" : "复制失败";
    previewCopyFeedbackTimer = setTimeout(() => resetPreviewCopyButton(), 2000);
  });
  previewDownloadBtn?.addEventListener("click", async () => {
    if (!previewCurrent || previewCurrent.side !== "remote") return;
    const { entry, blobUrl } = previewCurrent;
    if (localState.path) {
      if (previewDownloadBtn) previewDownloadBtn.disabled = true;
      const ok = await startTransferForPaths("download", [entry.path]);
      if (ok) {
        closePreview();
      } else if (previewDownloadBtn) {
        previewDownloadBtn.disabled = false;
      }
      return;
    }
    if (blobUrl) {
      const a = document.createElement("a");
      a.href = blobUrl;
      a.download = entry.name || "download";
      document.body.append(a);
      a.click();
      a.remove();
    }
  });

  // Remote pane OS drag-and-drop upload bindings
  remotePaneEl?.addEventListener("dragenter", (ev) => {
    if (!canAcceptRemoteDrop() || !hasDraggedFiles(ev.dataTransfer)) return;
    ev.preventDefault();
    ev.stopPropagation();
    if (remoteDropTracker.enter(true)) {
      setRemoteDropHighlight(true);
    }
  });
  remotePaneEl?.addEventListener("dragover", (ev) => {
    if (!canAcceptRemoteDrop() || !hasDraggedFiles(ev.dataTransfer)) return;
    ev.preventDefault();
    ev.stopPropagation();
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = "copy";
    if (!remoteDropTracker.active) {
      remoteDropTracker.enter(true);
      setRemoteDropHighlight(true);
    }
  });
  remotePaneEl?.addEventListener("dragleave", (ev) => {
    if (!remoteDropTracker.active) return;
    ev.preventDefault();
    ev.stopPropagation();
    if (!remoteDropTracker.leave()) {
      setRemoteDropHighlight(false);
    }
  });
  remotePaneEl?.addEventListener("drop", (ev) => {
    if (!hasDraggedFiles(ev.dataTransfer)) return;
    ev.preventDefault();
    ev.stopPropagation();
    const acceptable = canAcceptRemoteDrop();
    clearRemoteDropHighlight();
    if (!acceptable) return;
    const { files, skippedDirs } = extractDroppedRegularFiles(ev.dataTransfer);
    void uploadDroppedOSFiles(files, skippedDirs);
  });

  // Local pane bindings
  localPreviewBtn?.addEventListener("click", () => {
    const entry = singleSelectedFile("local");
    if (entry) void openPreview("local", entry);
  });
  localUpBtn?.addEventListener("click", () => {
    if (localState.parent) void loadLocalDir(localState.parent);
  });
  localRefreshBtn?.addEventListener("click", () => {
    if (localState.path) void loadLocalDir(localState.path);
    else void loadLocalRoots();
  });
  localSearchInput?.addEventListener("input", () => {
    localState.query = localSearchInput.value;
    renderPaneList("local");
  });
  localSelectAllInput?.addEventListener("change", () => {
    const visible = sortAndFilterEntries(localState.entries, localState.query);
    if (localSelectAllInput.checked) {
      for (const e of visible) localState.selected.add(e.path);
    } else {
      for (const e of visible) localState.selected.delete(e.path);
    }
    renderPaneList("local");
  });
  localMkdirBtn?.addEventListener("click", () => {
    if (!localMkdirBar || !localMkdirInput) return;
    hideInlineBars();
    localMkdirBar.hidden = false;
    localMkdirInput.value = "";
    localMkdirInput.focus();
  });
  localMkdirConfirm?.addEventListener("click", () => void submitLocalMkdir());
  localMkdirCancel?.addEventListener("click", () => {
    if (localMkdirBar) localMkdirBar.hidden = true;
  });
  localMkdirInput?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      void submitLocalMkdir();
    }
  });

  // Remote pane bindings
  remotePreviewBtn?.addEventListener("click", () => {
    const entry = singleSelectedFile("remote");
    if (entry) void openPreview("remote", entry);
  });
  remoteUpBtn?.addEventListener("click", () => {
    if (remoteState.parent) void loadRemoteDir(remoteState.parent);
  });
  remoteRefreshBtn?.addEventListener("click", () => {
    if (remoteState.path) void loadRemoteDir(remoteState.path);
    else void loadRemoteRoots();
  });
  remoteSearchInput?.addEventListener("input", () => {
    remoteState.query = remoteSearchInput.value;
    renderPaneList("remote");
  });
  remoteSelectAllInput?.addEventListener("change", () => {
    const visible = sortAndFilterEntries(remoteState.entries, remoteState.query);
    if (remoteSelectAllInput.checked) {
      for (const e of visible) remoteState.selected.add(e.path);
    } else {
      for (const e of visible) remoteState.selected.delete(e.path);
    }
    renderPaneList("remote");
  });
  remoteMkdirBtn?.addEventListener("click", () => {
    if (!remoteMkdirBar || !remoteMkdirInput) return;
    hideInlineBars();
    remoteMkdirBar.hidden = false;
    remoteMkdirInput.value = "";
    remoteMkdirInput.focus();
  });
  remoteMkdirConfirm?.addEventListener("click", () => void submitRemoteMkdir());
  remoteMkdirCancel?.addEventListener("click", () => {
    if (remoteMkdirBar) remoteMkdirBar.hidden = true;
  });
  remoteMkdirInput?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      void submitRemoteMkdir();
    }
  });

  remoteRenameBtn?.addEventListener("click", () => openRemoteRenameBar());
  remoteRenameConfirm?.addEventListener("click", () => void submitRemoteRename());
  remoteRenameCancel?.addEventListener("click", () => {
    if (remoteRenameBar) remoteRenameBar.hidden = true;
  });
  remoteRenameInput?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      void submitRemoteRename();
    }
  });

  remoteDeleteBtn?.addEventListener("click", () => openRemoteDeleteConfirm());
  remoteDeleteConfirmBtn?.addEventListener("click", () => void executeRemoteDelete());
  remoteDeleteCancelBtn?.addEventListener("click", () => {
    if (remoteDeleteConfirmBar) remoteDeleteConfirmBar.hidden = true;
  });

  // Transfer controls
  uploadBtn?.addEventListener("click", () => void startTransfer("upload"));
  downloadBtn?.addEventListener("click", () => void startTransfer("download"));
  transferCancelBtn?.addEventListener("click", () => void cancelActiveTransfer());

  return { open, close, isOpen, modal };
}
