import { randomUUID } from "./compat.js";
import { appendResultChunk } from "./clipboard-chunks.js";
import { desktopKey } from "./host.js";
import { clipboardModifier, clipboardModifierMatches, metaKeyLabel, viewerPlatform } from "./keymap.js";
import { logClient } from "./logs.js";

const feedback = document.querySelector("#clipboard-feedback");
const fileFeedback = document.querySelector("#clipboard-file-feedback");
const fileTemplate = document.querySelector("#clipboard-transfer");
const fileEventType = "application/x-ndjson";
const sizeLimit = 60 * 1024;
const smallTransferLimit = 50 * 1024 * 1024;
const encoder = new TextEncoder();

const contexts = new WeakMap();
const priorityTransfers = new Set();
let clipboard = null;
let messageTimer = 0;
let pendingCopy = null;
let snapshotCounter = 0;

function hasNativeBridge() {
  return Boolean(desktopKey && typeof window.lanremoteClipboard === "function");
}

function remotePasteKeys(context) {
  const localOS = viewerPlatform();
  return (clipboardModifier(localOS, context.hostOS) === "ctrlKey" ? "Ctrl" : metaKeyLabel(localOS)) + "+V";
}

function showMessage(text = "", failed = false) {
  clearTimeout(messageTimer);
  feedback.textContent = text;
  feedback.dataset.error = String(failed);
  feedback.hidden = !text;
  if (text) {
    messageTimer = setTimeout(() => showMessage(), failed ? 6000 : 2400);
  }
}

// Keep the two directions independent. A background session may finish while
// another device is visible. Only start its dismissal timer once it is shown.
function renderFileFeedback(context) {
  if (clipboard !== context) return;
  const cards = [...(context?.fileCards.values() || [])];
  fileFeedback.replaceChildren(...cards.map(card => card.element));
  fileFeedback.hidden = !cards.length;
  for (const card of cards) {
    if (!card.timer && ["success", "cancelled"].includes(card.element.dataset.state)) {
      card.timer = setTimeout(card.dismiss, 8000);
    }
  }
}

function createFileCard(context, job) {
  const direction = job.kind === "copy" ? "copy" : "paste";
  context.fileCards.get(direction)?.dismiss();
  const element = fileTemplate.content.firstElementChild.cloneNode(true);
  const device = context.session?.name || "对方电脑";
  const route = element.querySelector(".transfer-route");
  route.textContent = direction === "copy" ? `${device} → 本机` : `本机 → ${device}`;
  route.title = route.textContent;
  const card = {
    element,
    stage: element.querySelector(".transfer-stage"),
    action: element.querySelector(".transfer-action"),
    name: element.querySelector(".transfer-name"),
    meter: element.querySelector(".transfer-meter"),
    progress: element.querySelector("progress"),
    rate: element.querySelector(".transfer-rate"),
    percent: element.querySelector(".transfer-percent"),
    stats: element.querySelector(".transfer-stats"),
    note: element.querySelector(".transfer-note"),
    options: element.querySelector(".transfer-options"),
    dismiss() {
      clearTimeout(card.timer);
      if (context.fileCards.get(direction) === card) {
        context.fileCards.delete(direction);
        renderFileFeedback(context);
      }
    },
  };
  // Retain focus on the remote screen when clicking the local control.
  element.addEventListener("pointerdown", event => event.preventDefault());
  card.action.addEventListener("click", () => {
    if (card.element.dataset.state !== "busy") {
      card.dismiss();
    } else if (direction === "copy") {
      finishCopy(context, job, "", false, "cancelled");
    } else if (!job.posted) {
      finishPaste(context, job, "", false, "cancelled");
    }
  });
  card.options.querySelector(".transfer-priority").addEventListener("click", () => job.choose?.(false));
  card.options.querySelector(".transfer-full-speed").addEventListener("click", () => job.choose?.(true));
  context.fileCards.set(direction, card);
  renderFileFeedback(context);
  return card;
}

function formatBytes(bytes) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  const index = Math.min(units.length - 1, Math.floor(Math.log2(Math.max(1, bytes)) / 10));
  return `${Number((bytes / (1024 ** index)).toFixed(1))} ${units[index]}`;
}

function fileSummary({ completed = 0, total, folders, filesDone = 0, filesTotal, bytes, totalBytes }, done) {
  const parts = [];
  if (folders) parts.push(`${folders} 个文件夹`);
  if (Number.isSafeInteger(filesTotal)) {
    parts.push(`${done ? "" : filesDone + "/"}${filesTotal} 个文件`);
  } else if (done && folders) {
    if (total > folders) parts.push(`${total - folders} 个文件`);
  } else if (total) {
    parts.push(`${done ? "" : completed + "/"}${total} ${folders ? "项" : "个文件"}`);
  }
  if (totalBytes > 0 && !done) {
    parts.push(`${formatBytes(bytes || 0)} / ${formatBytes(totalBytes)}`);
  }
  return parts.join(" · ");
}

function fileStatus(context, job, stage, note, state = "busy") {
  const card = job.fileCard ||= createFileCard(context, job);
  const busy = state === "busy";
  card.element.dataset.state = state;
  if (card.stage.textContent !== stage) card.stage.textContent = stage;
  card.action.textContent = busy ? "取消" : "关闭";
  card.action.hidden = busy && job.kind === "paste-files";
  card.options.hidden = true;
  card.note.textContent = note;
  card.note.hidden = !note;
  card.meter.hidden = !busy;
  if (busy && job.smallTransfer) card.element.dataset.compact = "true";
  else delete card.element.dataset.compact;
  if (!busy) {
    delete card.element.dataset.speed;
    renderFileFeedback(context);
  }
  return card;
}

function knownSmallTransfer(totalBytes) {
  return Number.isSafeInteger(totalBytes) && totalBytes >= 0 && totalBytes < smallTransferLimit;
}

// Selections under 50 MiB start at full speed without a prompt. Larger or
// unknown sizes still wait for an explicit choice. A clipboard change while
// this prompt is open must not authorize the new selection.
async function confirmTransfer(context, job, { count, folders, name, totalBytes }, expectedSeq) {
  const copy = job.kind === "copy";
  const finish = copy ? finishCopy : finishPaste;
  const signal = job.transfer.signal;
  async function stillCurrent() {
    const seq = await readLocalSeq();
    if (signal.aborted) return false;
    if (expectedSeq && expectedSeq !== seq) {
      context.needsLocalCheck = true;
      finish(context, job, "本机剪贴板已更改，请重新复制所需文件", false, "skipped");
      return false;
    }
    return true;
  }
  if (knownSmallTransfer(totalBytes)) {
    if (signal.aborted || !await stillCurrent()) return false;
    job.fullSpeed = true;
    job.smallTransfer = true;
    return true;
  }
  const card = fileStatus(context, job, copy ? "复制到本机" : "发送到对方", "优先远控会自动限速，保持远程操作流畅");
  if (job.targetChanged) card.note.textContent = "优先远控会自动限速，完成后请手动粘贴";
  if (copy && !context.folders) card.note.textContent = "对方版本只支持普通文件。若同时选了文件夹，请先更新对方的邻桌。";
  card.meter.hidden = true;
  card.options.hidden = false;
  card.name.hidden = !name;
  card.name.title = card.name.textContent = name || "";
  card.stats.textContent = fileSummary({ total: count, folders }, true);
  card.stats.hidden = !card.stats.textContent;
  window.addEventListener("focus", stillCurrent);
  const choice = await new Promise(resolve => {
    job.choose = resolve;
    signal.addEventListener("abort", () => resolve(null), { once: true });
  });
  window.removeEventListener("focus", stillCurrent);
  job.choose = null;
  if (choice === null || signal.aborted || !await stillCurrent()) return false;
  job.fullSpeed = choice;
  card.element.dataset.speed = choice ? "full" : "priority";
  if (!choice) {
    priorityTransfers.add(job);
    signal.addEventListener("abort", () => priorityTransfers.delete(job), { once: true });
  }
  return true;
}

export function clipboardTransfers() {
  return priorityTransfers.size > 0;
}

// Don't send a paste keystroke into a newly focused window. An older peer
// cannot stage the clipboard without pasting, so stop before dispatch instead.
export function noteClipboardInput(channel) {
  const context = contexts.get(channel);
  const job = context?.pasteJob;
  // The user can switch devices while the bridge is still reading the selection.
  if (job?.kind === "paste" && job.reading) {
    job.targetChanged = true;
    return;
  }
  if (!job?.transfer || job.posted || job.targetChanged) return;
  job.targetChanged = true;
  if (!context.folders) {
    finishPaste(context, job, "粘贴位置可能已改变，对方版本不支持后台复制。请在目标位置重新粘贴", false, "skipped");
  } else if (job.choose) {
    job.fileCard.note.textContent = "优先远控会自动限速，完成后请手动粘贴";
  } else if (job.fileData) {
    updateFileProgress(context, job, job.fileData);
  }
}

function updateFileProgress(context, job, event = {}) {
  const copy = job.kind === "copy";
  const stage = event.scanning ? "正在准备" : copy ? "正在下载" : "正在上传";
  const mode = job.fullSpeed ? "全速复制" : "优先远控";
  const hint = copy ? "请等复制完成后再粘贴" : job.targetChanged ? "完成后请手动粘贴" : "可继续操作，切换窗口后需手动粘贴";
  const note = job.smallTransfer ? (!copy && job.targetChanged ? "完成后请手动粘贴" : "") : `${mode} · ${hint}`;
  const card = fileStatus(context, job, stage, note);
  const data = job.fileData = { ...job.fileData, scanning: false, ...event };
  if (data.name) {
    card.name.hidden = false;
    card.name.title = card.name.textContent = data.name;
  }
  card.stats.textContent = fileSummary(data, false);
  card.stats.hidden = job.smallTransfer || !card.stats.textContent;
  const max = data.totalBytes || data.total;
  if (!event.scanning && data.totalBytes > 0) {
    const now = performance.now();
    const bytes = data.bytes || 0;
    const previous = job.speedSample;
    if (!previous || now - previous.time >= 1000) {
      if (previous && bytes >= previous.bytes) {
        card.rate.textContent = formatBytes((bytes - previous.bytes) * 1000 / (now - previous.time)) + "/s";
        card.rate.hidden = false;
      }
      job.speedSample = { time: now, bytes };
    }
  }
  if (max > 0 && !event.scanning) {
    const value = data.totalBytes ? data.bytes : data.completed;
    card.progress.value = Math.min(1, (value || 0) / max);
    card.percent.textContent = `${Math.floor(card.progress.value * 100)}%`;
    card.percent.hidden = false;
  } else {
    card.progress.removeAttribute("value");
    card.percent.hidden = true;
  }
}

function finishFile(context, job, message, outcome) {
  if (!message && !outcome) {
    job.fileCard?.dismiss();
    return;
  }
  const state = outcome || "success";
  const stage = {
    error: "复制失败", cancelled: "已取消传输", skipped: "已跳过复制",
    ready: "已复制到对方剪贴板",
    success: job.kind === "copy" ? "已复制到本机剪贴板" : "已发送粘贴请求",
  }[state];
  const card = fileStatus(context, job, stage, message, state);
  if (state === "success" || state === "ready") {
    card.stats.textContent = fileSummary(job.fileData, true);
    card.stats.hidden = !card.stats.textContent;
    card.name.hidden = !job.fileData.name || job.fileData.total !== 1;
  }
}

async function readFileResponse(response, onProgress) {
  if (!response.ok || !response.headers.get("Content-Type")?.startsWith(fileEventType)) {
    return response.json();
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let pending = "";
  try {
    let done = false;
    while (!done) {
      const chunk = await reader.read();
      done = chunk.done;
      const lines = (pending + decoder.decode(chunk.value, { stream: !done })).split("\n");
      pending = done ? "" : lines.pop();
      for (const line of lines) {
        if (!line.trim()) continue;
        const event = JSON.parse(line);
        if (event.done === true || typeof event.error === "string") {
          return event;
        }
        onProgress(event);
      }
    }
  } finally {
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
  throw new Error("文件传输未完成，请重试");
}

function fileTransferHeaders() {
  return {
    "Content-Type": "application/json",
    "X-LanRemote-Desktop": desktopKey,
    ...(typeof ReadableStream === "function" && typeof TextDecoder === "function"
      ? { Accept: fileEventType } : {}),
  };
}

async function readLocalSeq() {
  if (!hasNativeBridge()) {
    return null;
  }
  try {
    const raw = await window.lanremoteClipboard("seq", "", desktopKey);
    const seq = typeof raw === "string" || typeof raw === "number" ? String(raw).trim() : "";
    return seq || null;
  } catch {
    return null;
  }
}

async function localHasFiles(fallback) {
  if (!hasNativeBridge()) {
    return false;
  }
  try {
    const raw = await window.lanremoteClipboard("has-files", "", desktopKey);
    return raw === "1" || raw === true;
  } catch {
    // Older desktop shells without "has-files" fall back to the HTTP probe.
    return fallback;
  }
}

async function readLocal() {
  if (hasNativeBridge()) {
    return window.lanremoteClipboard("read", "", desktopKey);
  }
  return navigator.clipboard.readText();
}

function currentPasteJob(context, job) {
  return context.pasteJob === job;
}

function currentCopyJob(context, job) {
  return context.copyJob === job;
}

function finishPaste(context, job, message = "", failed = false, state = failed ? "error" : "") {
  if (!currentPasteJob(context, job)) {
    return;
  }
  clearTimeout(job.timer);
  job.transfer?.abort();
  if (job.anchorResolve) {
    const resolve = job.anchorResolve;
    job.anchorResolve = null;
    resolve(null);
  }
  context.pasteJob = null;
  if (job.fileCard || job.fileData) {
    finishFile(context, job, message, state);
  } else if (clipboard === context) {
    showMessage(message, failed);
  }
}

function finishCopy(context, job, message = "", failed = false, state = failed ? "error" : "") {
  if (!currentCopyJob(context, job)) {
    return;
  }
  clearTimeout(job.timer);
  clearTimeout(job.preparing);
  job.transfer?.abort();
  context.copyJob = null;
  if (pendingCopy === context) pendingCopy = null;
  if (job.fileCard || job.fileData) {
    finishFile(context, job, message, state);
  } else if (clipboard === context && (message || failed)) {
    showMessage(message, failed);
  }
}

function cancelCopyJob(context) {
  if (context?.copyJob) finishCopy(context, context.copyJob);
}

function consumeLocalPaste(context, seq = null, text = null) {
  if (seq !== null && seq !== undefined) {
    const s = String(seq);
    context.consumedLocalSeq = s;
    context.anchoredLocalSeq = s;
  }
  if (typeof text === "string") {
    context.consumedLocalText = text;
  }
  context.hasPendingLocalPaste = false;
  context.needsLocalCheck = false;
  context.anchorId = "";
}

// A's copy can reach the controller after B has already taken its snapshot.
// Keep that snapshot for this write so a newer copy inside B wins on paste.
function markIncomingCopy(source, seq) {
  const target = clipboard;
  if (!target || target === source) return;
  target.needsLocalCheck = true;
  target.hasPendingLocalPaste = true;
  if (target.captured) {
    target.localCheckToken++;
    target.anchoredLocalSeq = seq;
    target.anchorId = target.focusAnchor;
  }
}

function describeLocalClipboardError(error, op) {
  const detail = error instanceof Error ? error.message : String(error || "");
  const low = detail.toLowerCase();
  if (low.includes("busy") || detail.includes("占用")) {
    return "本机剪贴板正被其他程序占用，请稍后重试";
  }
  if (low.includes("60 kib") || low.includes("exceeds")) {
    return "文本太长，单次剪贴板传输上限为 60 KiB";
  }
  if (low.includes("no plain text")) {
    return "";
  }
  if (low.includes("notallowederror") || low.includes("permission")) {
    return op === "write" ? "浏览器或系统拒绝写入本机剪贴板，请重试" : "浏览器或系统拒绝读取本机剪贴板，请重试";
  }
  if (detail) {
    return (op === "write" ? "无法写入本机剪贴板：" : "无法读取本机剪贴板：") + detail;
  }
  return op === "write" ? "无法写入本机剪贴板，请重试" : "无法读取本机剪贴板，请重试";
}

function receiveResult(context, message) {
  const pasteJob = context.pasteJob;
  if (pasteJob && pasteJob.posted && pasteJob.id === message.id) {
    pasteJob.posted = false;
    if (pasteJob.anchorResolve) {
      const resolve = pasteJob.anchorResolve;
      pasteJob.anchorResolve = null;
      resolve(message);
      return;
    }
    if (typeof message.error === "string" && message.error) {
      finishPaste(context, pasteJob, message.error, true);
      return;
    }
    consumeLocalPaste(context, pasteJob.localSeq, pasteJob.localText);
    if (message.usedRemote === true) {
      if (pasteJob.fileCard) {
        finishPaste(context, pasteJob, "对方剪贴板已更改，已改用对方的内容粘贴", false, "skipped");
      } else {
        finishPaste(context, pasteJob);
      }
    } else if (pasteJob.fileCard && message.clipboardOnly === true) {
      finishPaste(context, pasteJob, `粘贴位置可能已改变，请在对方目标文件夹按 ${remotePasteKeys(context)} 粘贴`, false, "ready");
    } else if (message.clipboardOnly === true) {
      finishPaste(context, pasteJob, "已复制到电脑剪贴板，请在目标输入框右键粘贴");
    } else {
      finishPaste(context, pasteJob, pasteJob.fileCard ? "请在对方电脑确认粘贴结果" : "已粘贴到对方电脑");
    }
    return;
  }

  const readJob = context.readJob;
  if (readJob && readJob.posted && readJob.id === message.id) {
    readJob.posted = false;
    clearTimeout(readJob.timer);
    context.readJob = null;
    if (typeof message.error === "string" && message.error) {
      readJob.reject(new Error(message.error));
    } else if (typeof message.text === "string") {
      readJob.resolve(message.text);
    } else {
      readJob.resolve("");
    }
    return;
  }

  const copyJob = context.copyJob;
  if (copyJob && copyJob.posted && copyJob.id === message.id) {
    copyJob.posted = false;
    clearTimeout(copyJob.preparing);
    if (message.unchanged === true) {
      finishCopy(context, copyJob, "");
    } else if (typeof message.error === "string" && message.error) {
      const legacy = !context.folders && message.error.includes("暂不支持直接复制粘贴文件夹");
      if (message.fileError || legacy) copyJob.fileData = {};
      finishCopy(context, copyJob, legacy ? "对方版本不支持复制文件夹，请更新对方的邻桌后重试" : message.error, true);
    } else if (desktopKey && context.session?.id && typeof message.fileBatch === "string" && message.fileBatch) {
      void pullRemoteFiles(context, copyJob, { fileBatch: message.fileBatch, expectedCount: message.fileCount },
        message.fileCount, message.folders, message.name);
    } else if (desktopKey && context.session?.id && Array.isArray(message.files) && message.files.length > 0) {
      void pullRemoteFiles(context, copyJob, { files: message.files }, message.files.length);
    } else {
      copyJob.fileCard?.dismiss();
      copyJob.fileCard = null;
      if (typeof message.text === "string" && message.text) {
        void writeLocal(context, copyJob, message.text);
      } else {
        finishCopy(context, copyJob, typeof message.text === "string" ? "已在对方电脑复制（图片等非文本保留在对方剪贴板）" : "");
      }
    }
  }
}

async function pullRemoteFiles(context, job, fileReference, count, folders, name) {
  clearTimeout(job.timer);
  job.transfer = new AbortController();
  try {
    const expectedSeqStr = await job.localSeqAtStartPromise;
    if (!currentCopyJob(context, job)) {
      return;
    }
    const expectedSeq = expectedSeqStr ? Number(expectedSeqStr) : 0;
    const pullBody = {
      invite: context.session.invite,
      session: context.session.id,
      ...fileReference,
      expectedSeq: Number.isFinite(expectedSeq) && expectedSeq > 0 ? expectedSeq : 0,
    };
    let totalBytes;
    let probeName = name || fileReference.files?.[0]?.name;
    if (fileReference.fileBatch) {
      fileStatus(context, job, "正在检查文件", "请等复制完成后再粘贴");
      const probeRes = await fetch("/api/host/clipboard/pull-files", {
        method: "POST",
        signal: job.transfer.signal,
        headers: fileTransferHeaders(),
        body: JSON.stringify({ ...pullBody, probe: true }),
      });
      const probe = await probeRes.json();
      if (!currentCopyJob(context, job)) return;
      if (!probeRes.ok || probe?.error) {
        throw new Error(probe?.error || "无法读取远端剪贴板文件");
      }
      totalBytes = probe.totalBytes;
      if (Number.isSafeInteger(probe.folders)) folders = probe.folders;
      if (Number.isSafeInteger(probe.count) && probe.count > 0) count = probe.count;
      probeName = probe.name || probeName;
    } else if (Array.isArray(fileReference.files)) {
      totalBytes = 0;
      for (const file of fileReference.files) {
        if (!Number.isSafeInteger(file?.size) || file.size < 0 || file.folder) {
          totalBytes = undefined;
          break;
        }
        totalBytes += file.size;
      }
    }
    if (!await confirmTransfer(context, job, { count, folders, name: probeName, totalBytes }, expectedSeqStr)) return;
    updateFileProgress(context, job, { completed: 0, total: count, folders, scanning: Boolean(folders) });
    const response = await fetch("/api/host/clipboard/pull-files", {
      method: "POST",
      signal: job.transfer.signal,
      headers: fileTransferHeaders(),
      body: JSON.stringify({
        ...pullBody,
        fullSpeed: job.fullSpeed,
      }),
    });
    const result = await readFileResponse(response, (event) => {
      if (currentCopyJob(context, job)) updateFileProgress(context, job, event);
    });
    priorityTransfers.delete(job);
    if (!currentCopyJob(context, job)) {
      return;
    }
    if (!response.ok || result?.error) {
      throw new Error(result?.error || "拉取远端剪贴板文件失败");
    }
    if (result?.skipped) {
      finishCopy(context, job, "本机剪贴板已有新内容，未覆盖。请重新复制所需文件", false, "skipped");
      return;
    }
    job.fileData.total = result.count || count;
    job.fileData.folders = result.folders ?? job.fileData.folders;
    job.fileData.filesTotal = result.filesTotal ?? job.fileData.filesTotal;
    const afterSeq = result?.seq ? String(result.seq) : await readLocalSeq();
    if (!currentCopyJob(context, job)) {
      return;
    }
    if (afterSeq !== null) {
      // Mark this session as having synced the newly written local clipboard,
      // while other sessions keep their older consumedLocalSeq so PC1 -> PC2 copy works.
      context.consumedLocalSeq = afterSeq;
      context.anchoredLocalSeq = afterSeq;
      context.hasPendingLocalPaste = false;
      context.anchorId = "";
    }
    const keys = viewerPlatform() === "darwin" ? "Cmd+V" : "Ctrl+V";
    if (clipboard && clipboard !== context) {
      markIncomingCopy(context, afterSeq);
      showMessage(`已从${context.session.name || "对方电脑"}复制到本机，可在当前设备按 ${remotePasteKeys(clipboard)} 粘贴`);
    }
    finishCopy(context, job, `在本机目标文件夹按 ${keys} 粘贴`);
  } catch (error) {
    finishCopy(context, job, error instanceof Error && error.message ? error.message : "拉取远端剪贴板文件失败", true);
  }
}

async function writeLocal(context, job, text) {
  try {
    const expectedSeq = await job.localSeqAtStartPromise;
    if (expectedSeq !== null) {
      const currentSeq = await readLocalSeq();
      if (currentSeq !== null && currentSeq !== expectedSeq) {
        // The user already copied something newer on the local machine; do not overwrite it.
        finishCopy(context, job, "");
        return;
      }
    }
    if (!currentCopyJob(context, job)) return;
    let afterSeq = null;
    if (hasNativeBridge()) {
      await window.lanremoteClipboard("write", text, desktopKey);
      afterSeq = await readLocalSeq();
      if (!currentCopyJob(context, job)) return;
      if (afterSeq !== null) {
        context.consumedLocalSeq = afterSeq;
        context.anchoredLocalSeq = afterSeq;
        context.hasPendingLocalPaste = false;
        context.anchorId = "";
      }
    } else {
      await navigator.clipboard.writeText(text);
      if (!currentCopyJob(context, job)) return;
      context.consumedLocalText = text;
      context.hasPendingLocalPaste = false;
      context.anchorId = "";
    }
    markIncomingCopy(context, afterSeq);
    finishCopy(context, job, "已复制到本机");
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error || "unknown");
    logClient("clipboard", `writeLocal failed: ${detail}`, context.session?.name || "", "warn");
    finishCopy(context, job, describeLocalClipboardError(error, "write"), true);
  }
}

function checkRemoteAnchor(context, job, anchor) {
  return new Promise((resolve) => {
    const id = randomUUID();
    job.id = id;
    job.posted = true;
    job.anchorResolve = resolve;
    try {
      context.channel.send(JSON.stringify({
        type: "clipboard-check-anchor",
        id,
        anchor,
      }));
    } catch {
      job.posted = false;
      job.anchorResolve = null;
      resolve({ error: "无法发送剪贴板请求，请重新连接" });
    }
  });
}

export function attachClipboard(channel, session = null) {
  if (clipboard && clipboard.channel !== channel) noteClipboardInput(clipboard.channel);
  if (!channel) {
    if (clipboard) {
      clipboard.captured = false;
      clipboard.needsLocalCheck = true;
    }
    clipboard = null;
    showMessage();
    renderFileFeedback(null);
    return;
  }
  let ctx = contexts.get(channel);
  if (!ctx) {
    ctx = {
      channel,
      session,
      supported: false,
      filesSupported: false,
      fileBatches: false,
      folders: false,
      fileCards: new Map(),
      anchorSupported: false,
      hostOS: "",
      ready: false,
      captured: false,
      pasteJob: null,
      copyJob: null,
      consumedLocalSeq: null,
      anchoredLocalSeq: null,
      anchorId: "",
      focusAnchor: "",
      consumedLocalText: null,
      needsLocalCheck: true,
      hasPendingLocalPaste: false,
      localCheckPromise: null,
      localCheckToken: 0,
    };
    contexts.set(channel, ctx);
  } else {
    ctx.session = session || ctx.session;
    ctx.needsLocalCheck = true;
  }
  clipboard = ctx;
  showMessage();
  renderFileFeedback(ctx);
}

export function detachClipboard(channel) {
  if (!channel) {
    return;
  }
  const ctx = contexts.get(channel);
  if (ctx) {
    clearTimeout(ctx.pasteJob?.timer);
    ctx.pasteJob?.transfer?.abort();
    if (ctx.pasteJob?.anchorResolve) {
      ctx.pasteJob.anchorResolve(null);
      ctx.pasteJob.anchorResolve = null;
    }
    ctx.pasteJob = null;
    if (ctx.readJob) {
      clearTimeout(ctx.readJob.timer);
      const pending = ctx.readJob;
      ctx.readJob = null;
      pending.reject(new Error("远程连接已断开"));
    }
    cancelCopyJob(ctx);
    for (const card of ctx.fileCards.values()) clearTimeout(card.timer);
    ctx.fileCards.clear();
    contexts.delete(channel);
    if (clipboard === ctx) {
      clipboard = null;
      showMessage();
      renderFileFeedback(null);
    }
  }
}

export function readyClipboard(channel, ready = true) {
  const ctx = contexts.get(channel);
  if (!ctx) {
    return;
  }
  ctx.ready = ready;
  if (!ready) {
    if (ctx.pasteJob) {
      finishPaste(ctx, ctx.pasteJob, "连接中断，剪贴板操作已取消", true);
    }
    if (ctx.readJob) {
      clearTimeout(ctx.readJob.timer);
      const pending = ctx.readJob;
      ctx.readJob = null;
      pending.reject(new Error("远程连接已断开"));
    }
    if (ctx.copyJob) finishCopy(ctx, ctx.copyJob, "连接中断，复制已取消", true);
  } else if (ctx === clipboard && ctx.captured && ctx.supported && ctx.needsLocalCheck) {
    clipboardFocusGained();
  }
}

export function clipboardFocusGained() {
  const ctx = clipboard;
  if (!ctx) {
    return;
  }
  ctx.captured = true;
  if (!ctx.supported || !ctx.ready || !ctx.needsLocalCheck) {
    return;
  }
  // Synchronously snapshot the remote clipboard BEFORE any click or keypress
  // in this capture cycle can reach the remote host. If the user later copies
  // inside the remote machine (right-click, web "Copy" button, Ctrl+X, etc.),
  // the remote clipboard sequence number will differ from this snapshot and
  // prevent stale local clipboard contents from overwriting it.
  let snapId = "";
  if (ctx.anchorSupported && ctx.channel.readyState === "open") {
    snapId = `snap-${++snapshotCounter}`;
    try {
      ctx.channel.send(JSON.stringify({ type: "clipboard-snapshot", id: snapId }));
    } catch {
      snapId = "";
    }
  }
  ctx.focusAnchor = snapId;
  if (!hasNativeBridge()) {
    if (snapId && !ctx.anchorId) {
      ctx.anchorId = snapId;
    }
    return;
  }
  const token = ++ctx.localCheckToken;
  const promise = readLocalSeq().then((seq) => {
    if (token !== ctx.localCheckToken) {
      return;
    }
    if (seq === null) {
      if (snapId && !ctx.anchorId) {
        ctx.anchorId = snapId;
      }
      return;
    }
    ctx.needsLocalCheck = false;
    if (ctx.consumedLocalSeq !== null && seq === ctx.consumedLocalSeq) {
      ctx.hasPendingLocalPaste = false;
      ctx.anchorId = "";
    } else {
      ctx.hasPendingLocalPaste = true;
      if (seq !== ctx.anchoredLocalSeq) {
        ctx.anchoredLocalSeq = seq;
        ctx.anchorId = snapId;
      }
    }
  }).finally(() => {
    if (ctx.localCheckPromise === promise) {
      ctx.localCheckPromise = null;
    }
  });
  ctx.localCheckPromise = promise;
}

export function clipboardFocusLost() {
  const ctx = clipboard;
  if (!ctx) {
    return;
  }
  ctx.captured = false;
  ctx.needsLocalCheck = true;
}

export function noteRemoteClipboardWrite() {
  const ctx = clipboard;
  if (!ctx || !ctx.supported) {
    return;
  }
  cancelCopyJob(pendingCopy);
  ctx.hasPendingLocalPaste = false;
  ctx.needsLocalCheck = false;
  ctx.anchorId = "";
  ctx.localCheckToken++;
  if (hasNativeBridge()) {
    void readLocalSeq().then((seq) => {
      if (seq !== null && !ctx.needsLocalCheck && !ctx.hasPendingLocalPaste) {
        ctx.consumedLocalSeq = seq;
        ctx.anchoredLocalSeq = seq;
      }
    });
  }
}

export function clipboardMessage(channel, message, encoded) {
  const ctx = contexts.get(channel);
  if (!ctx) {
    return;
  }
  if (message.type === "capabilities") {
    ctx.supported = message.clipboard === true;
    ctx.filesSupported = message.clipboardFiles === true;
    ctx.fileBatches = ctx.filesSupported && message.clipboardFileBatches === true;
    ctx.folders = ctx.fileBatches && message.clipboardFolders === true;
    ctx.anchorSupported = message.clipboardAnchor === true;
    ctx.hostOS = typeof message.hostOS === "string" ? message.hostOS : "";
    if (ctx === clipboard && ctx.captured && ctx.supported && ctx.ready && ctx.needsLocalCheck) {
      clipboardFocusGained();
    }
  } else if (message.type === "clipboard-result" && encoder.encode(encoded).byteLength <= sizeLimit) {
    receiveResult(ctx, message);
  } else if (message.type === "clipboard-result-chunk" && ctx.readJob?.posted && ctx.readJob.id === message.id) {
    const result = appendResultChunk(ctx.readJob, message, encoded);
    if (result) receiveResult(ctx, result);
  }
}

export function clipboardReading() {
  return Boolean(clipboard?.pasteJob?.reading);
}

export function clipboardShortcut(event) {
  if (!clipboard?.supported || !clipboard.ready || event.altKey || event.shiftKey) {
    return "";
  }
  const modifierMatch = clipboardModifierMatches(event, viewerPlatform(), clipboard.hostOS || "");
  if (!modifierMatch) {
    return "";
  }
  if (event.code === "KeyC") {
    return "copy";
  }
  if (event.code === "KeyV") {
    // Only intercept Ctrl+V / Cmd+V for cross-device sync when there is a pending
    // (or unchecked) local copy. Once consumed, pass native host paste directly through;
    // for cross-OS translated modifier (e.g. Cmd+V on Mac -> Windows), emit remote paste chord.
    if (!clipboard.needsLocalCheck && !clipboard.hasPendingLocalPaste && !clipboard.pasteJob
        && (!pendingCopy || pendingCopy === clipboard)) {
      const macHost = clipboard.hostOS === "darwin";
      const nativeHostMod = macHost ? (event.metaKey && !event.ctrlKey) : (event.ctrlKey && !event.metaKey);
      return nativeHostMod ? "" : "paste-remote";
    }
    return "paste";
  }
  return "";
}

export async function performClipboard(kind, onRemotePasteFallback = null) {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.channel.readyState !== "open") {
    return;
  }
  if (kind === "copy") {
    performCopy(context);
    return;
  }
  if (kind === "paste-remote") {
    if (typeof onRemotePasteFallback === "function") {
      onRemotePasteFallback(context.channel);
    }
    return;
  }
  if (kind === "paste") {
    await performPaste(context, onRemotePasteFallback);
  }
}

export function readRemoteClipboardText() {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.channel.readyState !== "open") {
    return Promise.reject(new Error("远程电脑不支持剪贴板读取，或尚未就绪。"));
  }
  if (context.readJob) {
    return Promise.reject(new Error("正在读取对方剪贴板，请稍候。"));
  }
  const id = randomUUID();
  return new Promise((resolve, reject) => {
    const job = { id, posted: false, resolve, reject, timer: 0 };
    context.readJob = job;
    job.timer = setTimeout(() => {
      if (context.readJob === job) {
        context.readJob = null;
        reject(new Error("读取电脑剪贴板超时，请重试。"));
      }
    }, 6000);
    try {
      context.channel.send(JSON.stringify({ type: "clipboard-read", id }));
      job.posted = true;
    } catch {
      clearTimeout(job.timer);
      context.readJob = null;
      reject(new Error("发送剪贴板读取请求失败，请重新连接。"));
    }
  });
}

// The phone's IME edits a local field first. Only the explicitly submitted text goes to the peer.
export function pasteTypedText(text) {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.channel.readyState !== "open") {
    throw new Error("远程电脑尚未准备好接收文字。");
  }
  if (context.pasteJob) throw new Error("正在等待上次粘贴完成。");
  const id = randomUUID();
  const encoded = JSON.stringify({ type: "clipboard-paste", id, text });
  if (encoder.encode(encoded).byteLength > sizeLimit) throw new Error("单次文字上限为 60 KiB。");
  const job = { id, posted: false, localText: null, localSeq: null };
  context.pasteJob = job;
  try {
    context.channel.send(encoded);
    job.posted = true;
    job.timer = setTimeout(() => finishPaste(context, job, "粘贴文字超时，请重试", true), 6000);
  } catch {
    finishPaste(context, job);
    throw new Error("发送失败，请重新连接电脑。");
  }
}

// Writes plain text to the remote computer's clipboard WITHOUT synthesizing Ctrl+V.
// Useful in sensitive apps (such as WeChat PC) where automated Ctrl+V injection can trigger security checks.
export function writeRemoteClipboardText(text) {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.channel.readyState !== "open") {
    throw new Error("远程电脑尚未准备好接收剪贴板。");
  }
  if (context.pasteJob) throw new Error("正在等待上次剪贴板操作完成。");
  const id = randomUUID();
  const encoded = JSON.stringify({ type: "clipboard-write", id, text });
  if (encoder.encode(encoded).byteLength > sizeLimit) throw new Error("单次文字上限为 60 KiB。");
  const job = { id, posted: false, localText: null, localSeq: null };
  context.pasteJob = job;
  try {
    context.channel.send(encoded);
    job.posted = true;
    job.timer = setTimeout(() => finishPaste(context, job, "写入电脑剪贴板超时（请更新电脑端邻桌后重试）", true), 6000);
  } catch {
    finishPaste(context, job);
    throw new Error("发送失败，请重新连接电脑。");
  }
}

function performCopy(context) {
  if (context.pasteJob?.reading) return;
  noteClipboardInput(context.channel);
  // Any Ctrl+C inside the remote PC supersedes an unconsumed local copy from the controller.
  context.hasPendingLocalPaste = false;
  context.needsLocalCheck = false;
  context.anchorId = "";
  context.localCheckToken++;

  // The controller clipboard is shared, including for text-only sessions.
  cancelCopyJob(pendingCopy);
  const job = {
    id: randomUUID(),
    kind: "copy",
    posted: false,
    localSeqAtStartPromise: null,
    timer: 0,
  };
  job.localSeqAtStartPromise = readLocalSeq().then((seq) => {
    if (seq !== null && !context.needsLocalCheck && !context.hasPendingLocalPaste && context.copyJob === job) {
      context.consumedLocalSeq = seq;
      context.anchoredLocalSeq = seq;
    }
    return seq;
  });
  context.copyJob = job;
  pendingCopy = context;
  const batchCopy = context.fileBatches && desktopKey && context.session?.id;
  if (context.filesSupported && desktopKey && context.session?.id) {
    job.preparing = setTimeout(() => {
      if (currentCopyJob(context, job)) fileStatus(context, job, "正在读取剪贴板", "请等复制完成后再粘贴");
    }, 600);
  }
  job.timer = setTimeout(() => finishCopy(context, job, "等待对方剪贴板超时，请重试", true), batchCopy ? 10000 : 6000);

  try {
    context.channel.send(JSON.stringify({
      type: "clipboard-copy", id: job.id,
      ...(batchCopy ? { fileBatches: true } : {}),
      ...(batchCopy && context.folders ? { folders: true } : {}),
    }));
    job.posted = true;
  } catch {
    finishCopy(context, job, "无法发送剪贴板请求，请重新连接", true);
  }
}

async function performPaste(context, onRemotePasteFallback) {
  if (context.pasteJob) {
    return;
  }
  if (pendingCopy && pendingCopy !== context) {
    const source = pendingCopy.session?.name || "上一台电脑";
    showMessage(pendingCopy.copyJob?.choose ? `请先回到${source}确认或取消复制` : `正在从${source}复制，请等复制完成后再粘贴`);
    return;
  }
  const job = {
    id: randomUUID(),
    kind: "paste",
    reading: true,
    posted: false,
    localSeq: null,
    localText: null,
    anchorResolve: null,
    timer: 0,
  };
  context.pasteJob = job;
  job.timer = setTimeout(() => finishPaste(context, job, "剪贴板操作超时，请重试", true), 6000);

  if (context.localCheckPromise) {
    await context.localCheckPromise;
    if (!currentPasteJob(context, job)) {
      return;
    }
  }

  const localSeq = await readLocalSeq();
  if (!currentPasteJob(context, job)) {
    return;
  }
  job.localSeq = localSeq;

  if (localSeq !== null && context.consumedLocalSeq !== null && localSeq === context.consumedLocalSeq) {
    // Nothing new was copied on the controller PC: perform native remote Ctrl+V directly.
    consumeLocalPaste(context, localSeq);
    job.reading = false;
    if (typeof onRemotePasteFallback === "function") {
      onRemotePasteFallback(context.channel);
    }
    finishPaste(context, job, "");
    return;
  }

  const anchor = context.anchorSupported && (localSeq === null || localSeq === context.anchoredLocalSeq)
    ? context.anchorId
    : "";

  const request = { type: "clipboard-paste", id: job.id };
  if (anchor) {
    request.anchor = anchor;
  }

  if (desktopKey && context.session?.id && await localHasFiles(context.filesSupported)) {
    if (!currentPasteJob(context, job)) {
      return;
    }
    if (anchor) {
      const checkResult = await checkRemoteAnchor(context, job, anchor);
      if (!currentPasteJob(context, job)) {
        return;
      }
      if (!checkResult || checkResult.error) {
        finishPaste(context, job, checkResult?.error || "跨设备粘贴文件失败，请重试", true);
        return;
      }
      if (checkResult.usedRemote === true) {
        consumeLocalPaste(context, localSeq);
        finishPaste(context, job, "");
        return;
      }
      job.id = randomUUID();
      request.id = job.id;
    }
    if (!context.filesSupported) {
      job.fileData = {};
      finishPaste(context, job, "对方未启用文件剪贴板，请检查对方版本和文件传输权限", true);
      return;
    }
    if (job.targetChanged && !context.folders) {
      job.fileData = {};
      finishPaste(context, job, "已切换设备，对方版本不支持后台复制。请在目标位置重新粘贴", false, "skipped");
      return;
    }
    clearTimeout(job.timer);
    job.transfer = new AbortController();
    job.reading = false;
    fileStatus(context, job, "正在检查文件", "正在读取本机剪贴板");
    try {
      const sendFiles = (options) => fetch("/api/host/clipboard/paste-files", {
        method: "POST",
        signal: job.transfer.signal,
        headers: fileTransferHeaders(),
        body: JSON.stringify({
          invite: context.session.invite,
          session: context.session.id,
          ...(context.fileBatches ? { useBatch: true } : {}),
          ...(context.folders ? { folders: true } : {}),
          ...options,
        }),
      });
      const probeRes = await sendFiles({ probe: true, expectedSeq: Number(localSeq) || 0 });
      const probe = await probeRes.json();
      if (!currentPasteJob(context, job)) return;
      if (!probeRes.ok || probe?.error) {
        const fallback = probeRes.status === 409 ? "对方版本不支持复制文件夹，请更新对方的邻桌后重试" : "无法读取剪贴板文件";
        throw new Error(probe?.error || fallback);
      }
      if (probe?.empty) {
        job.fileCard.dismiss();
        job.fileCard = job.fileData = null;
        job.transfer = null;
        job.reading = true;
      } else {
        if (localSeq && probe.seq && String(probe.seq) !== localSeq) {
          finishPaste(context, job, "本机剪贴板已更改，请重新复制所需文件", false, "skipped");
          return;
        }
        const expectedSeq = probe.seq ? String(probe.seq) : localSeq;
        if (!await confirmTransfer(context, job, probe, expectedSeq)) return;
        updateFileProgress(context, job, { name: probe.name, total: probe.count, folders: probe.folders, scanning: context.folders });
        const fileRes = await sendFiles({ fullSpeed: job.fullSpeed, expectedSeq: Number(expectedSeq) || 0 });
        const filePayload = await readFileResponse(fileRes, (event) => {
          if (currentPasteJob(context, job)) updateFileProgress(context, job, event);
        });
        priorityTransfers.delete(job);
        if (!currentPasteJob(context, job)) return;
        if (!fileRes.ok || filePayload?.error || filePayload?.empty) {
          throw new Error(filePayload?.error || "跨设备粘贴文件失败，请重试");
        }
        if (typeof filePayload?.batch === "string" && filePayload.batch) {
          request.fileBatch = filePayload.batch;
        } else if (Array.isArray(filePayload?.files) && filePayload.files.length > 0) {
          request.files = filePayload.files;
        } else {
          throw new Error("文件传输未完成，请重试");
        }
        job.kind = "paste-files";
        job.fileCount = filePayload.count || request.files?.length;
        job.fileData.total = job.fileCount;
        job.fileData.folders = filePayload.folders ?? job.fileData.folders;
        job.fileData.filesTotal = filePayload.filesTotal ?? job.fileData.filesTotal;
        request.type = "clipboard-paste-files";
        if (request.fileBatch) request.fileCount = job.fileCount;
        if (job.targetChanged && context.folders) request.clipboardOnly = true;
        const card = fileStatus(context, job, "正在请求粘贴", job.smallTransfer ? "" : "正在等待对方电脑响应");
        card.meter.hidden = true;
        card.stats.textContent = fileSummary(job.fileData, true);
        card.stats.hidden = job.smallTransfer || !card.stats.textContent;
        clearTimeout(job.timer);
        job.timer = setTimeout(() => finishPaste(context, job, "等待对方粘贴文件超时，请重试", true), request.fileBatch ? 30000 : 6000);
      }
    } catch (error) {
      if (!currentPasteJob(context, job)) {
        return;
      }
      const detail = error instanceof Error ? error.message : String(error || "");
      logClient("clipboard", `paste-files exception: ${detail}`, context.session?.name || "", "warn");
      finishPaste(context, job, detail || "跨设备粘贴文件失败，请重试", true);
      return;
    }
  }

  if (job.kind !== "paste-files") {
    clearTimeout(job.timer);
    job.timer = setTimeout(() => finishPaste(context, job, "剪贴板操作超时，请重试", true), 6000);
    try {
      request.text = await readLocal();
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error || "unknown");
      const low = detail.toLowerCase();
      const permanentLocalErr = low.includes("60 kib") || low.includes("exceeds") || low.includes("invalid unicode");
      if (permanentLocalErr && anchor) {
        const checkResult = await checkRemoteAnchor(context, job, anchor);
        if (!currentPasteJob(context, job)) {
          return;
        }
        if (checkResult?.usedRemote === true) {
          consumeLocalPaste(context, localSeq);
          finishPaste(context, job, "");
          return;
        }
      }
      const friendly = describeLocalClipboardError(error, "read");
      if (friendly) {
        if (permanentLocalErr) {
          consumeLocalPaste(context, localSeq);
        }
        logClient("clipboard", `readLocal failed: ${detail}`, context.session?.name || "", "warn");
        finishPaste(context, job, friendly, true);
        return;
      }
      request.text = "";
    }
    if (!currentPasteJob(context, job)) {
      return;
    }
    if (localSeq === null && typeof request.text === "string" && request.text
        && context.consumedLocalText !== null && request.text === context.consumedLocalText) {
      // Browser-only fallback: text was already pasted/synced once; pass Ctrl+V natively.
      consumeLocalPaste(context, null, request.text);
      job.reading = false;
      if (typeof onRemotePasteFallback === "function") {
        onRemotePasteFallback(context.channel);
      }
      finishPaste(context, job, "");
      return;
    }
    if (typeof request.text !== "string" || !request.text) {
      if (anchor) {
        const checkResult = await checkRemoteAnchor(context, job, anchor);
        if (!currentPasteJob(context, job)) {
          return;
        }
        if (checkResult?.usedRemote === true) {
          consumeLocalPaste(context, localSeq);
          finishPaste(context, job, "");
          return;
        }
      }
      consumeLocalPaste(context, localSeq);
      job.reading = false;
      if (typeof onRemotePasteFallback === "function" && onRemotePasteFallback(context.channel)) {
        finishPaste(context, job, "已在对方电脑粘贴（跨设备仅同步文本与文件）");
        return;
      }
      finishPaste(context, job, "本机剪贴板没有可粘贴的文本或文件", true);
      return;
    }
    job.localText = request.text;
  }

  if (!currentPasteJob(context, job)) {
    return;
  }
  const encoded = JSON.stringify(request);
  if (encoder.encode(encoded).byteLength > sizeLimit) {
    if (job.kind === "paste-files") {
      finishPaste(context, job, "对方版本无法接收这批文件，请更新后重试", true);
      return;
    }
    if (anchor) {
      const checkResult = await checkRemoteAnchor(context, job, anchor);
      if (!currentPasteJob(context, job)) {
        return;
      }
      if (checkResult?.usedRemote === true) {
        consumeLocalPaste(context, localSeq, job.localText);
        finishPaste(context, job, "");
        return;
      }
    }
    consumeLocalPaste(context, localSeq, job.localText);
    finishPaste(context, job, "文本太长，单次剪贴板传输上限为 60 KiB", true);
    return;
  }
  try {
    context.channel.send(encoded);
    job.reading = false;
    job.posted = true;
  } catch {
    finishPaste(context, job, "无法发送剪贴板请求，请重新连接", true);
  }
}
