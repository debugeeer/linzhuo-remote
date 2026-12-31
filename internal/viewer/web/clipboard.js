import { randomUUID } from "./compat.js";
import { contexts, prepareClipboard, setClipboardCapabilities } from "./clipboard-channel.js";
import { needsTargetCheck, observeTarget, preferTarget, readWindowsPaste, writeWindowsCopy } from "./clipboard-priority.js";
import { appendResultChunk, maxTextLimit, sendChunkedPaste, sizeLimit } from "./clipboard-chunks.js";
import { desktopKey } from "./host.js";
import { clipboardModifier, clipboardModifierMatches, metaKeyLabel, viewerPlatform } from "./keymap.js";
import { logClient } from "./logs.js";

const feedback = globalThis.document?.querySelector("#clipboard-feedback");
const fileFeedback = globalThis.document?.querySelector("#clipboard-file-feedback");
const fileTemplate = globalThis.document?.querySelector("#clipboard-transfer");
const selectionTemplate = globalThis.document?.querySelector("#clipboard-selection");
const fileEventType = "application/x-ndjson";
const encoder = new TextEncoder();

const priorityTransfers = new Set();
let clipboard = null;
let previousRemote = null;
let leaveGeneration = 0;
let messageTimer = 0;
let pendingCopy = null;
let selectedRemote = null;
let invalidSelection = null;
let confirmingDirect = null;
let snapshotCounter = 0;
let incomingCopy = null;

function hasNativeBridge() {
  return Boolean(desktopKey && typeof window.lanremoteClipboard === "function");
}

function remotePasteKeys(context) {
  const localOS = viewerPlatform();
  return (clipboardModifier(localOS, context.hostOS) === "ctrlKey" ? "Ctrl" : metaKeyLabel(localOS)) + "+V";
}

function showMessage(text = "", failed = false) {
  if (!feedback) return;
  clearTimeout(messageTimer);
  feedback.textContent = text;
  feedback.dataset.error = String(failed);
  feedback.hidden = !text;
  if (text) {
    messageTimer = setTimeout(() => showMessage(), failed ? 6000 : 2400);
  }
}

// The selection contains only a remote reference. Local downloads and LAN
// transfers are separate choices and never reuse each other's authorization.
function rememberSelection(source, job, message) {
  clearTimeout(job.timer);
  job.fileCard?.dismiss();
  job.fileCard = null;
  if (!Number.isSafeInteger(message.fileCount) || message.fileCount <= 0) {
    job.fileData = {};
    finishCopy(source, job, "远端文件列表无效，请重新复制", true);
    return;
  }
  const selection = {
    source, sourceSession: source.session.id, sourceInvite: source.session.invite,
    sourceName: source.session.name || "来源电脑", fileBatch: message.fileBatch,
    count: message.fileCount, folders: message.folders, name: message.name,
    seqPromise: job.localSeqAtStartPromise,
  };
  selectedRemote = selection;
  job.written = { selection };
  logClient("clipboard", `已记录远端文件选择 count=${selection.count} folders=${selection.folders || 0}`, source.session?.name || "");
  finishCopy(source, job);
  renderFileFeedback(clipboard);
  void verifySelection();
}

// A selection may come from Ctrl+C or a background clipboard probe. Only
// create the relay prompt after an explicit paste on an incompatible route.
function relayPrompt(context, selection) {
  const element = selectionTemplate.content.firstElementChild.cloneNode(true);
  const peer = context.direct ? "来源设备" : "此设备";
  element.dataset.relay = "true";
  element.querySelector(".transfer-stage").textContent = `已在 ${selection.sourceName} 选中`;
  element.querySelector(".transfer-note").textContent =
    `${peer}不支持局域网直传。只能经主控中转，会占用主控磁盘。请先点「复制到主控」，完成后再在此处按 ${remotePasteKeys(context)}。`;
  const name = element.querySelector(".transfer-name");
  name.hidden = !selection.name;
  name.title = name.textContent = selection.name || "";
  element.querySelector(".transfer-stats").textContent = fileSummary({
    total: selection.count, folders: selection.folders,
  }, true);
  element.addEventListener("pointerdown", event => event.preventDefault());
  element.querySelector(".transfer-action").addEventListener("click", () => {
    if (selectedRemote === selection) forgetSelection("已取消选择，请重新复制后再粘贴");
  });
  element.querySelector(".transfer-local").addEventListener("click", () => {
    if (selectedRemote !== selection || clipboard !== context || pendingCopy || !element.isConnected) return;
    const target = clipboard;
    forgetSelection();
    const copy = beginCopy(target, selection.seqPromise);
    copy.origin = selection;
    void pullRemoteFiles(target, copy, { fileBatch: selection.fileBatch, expectedCount: selection.count },
      selection.count, selection.folders, selection.name);
  });
  return element;
}

function invalidateSelection({ sourceSession, seqPromise }, targetContext = null) {
  invalidSelection = {
    sourceSession,
    seqPromise,
    targetSession: targetContext?.session?.id || "",
    targetBaselineSeq: targetContext?.baselineSeq ?? null,
  };
}

function forgetSelection(reason = "") {
  const selection = selectedRemote;
  selectedRemote = null;
  if (reason && selection) {
    invalidateSelection(selection, clipboard);
    if (clipboard) showMessage(reason, true);
  }
  renderFileFeedback(clipboard);
}

async function verifySelection() {
  const selection = selectedRemote;
  if (!selection) return;
  const expected = await selection.seqPromise;
  if (expected && expected !== await readLocalSeq() && selectedRemote === selection) {
    if (clipboard) clipboard.needsLocalCheck = true;
    forgetSelection("主控剪贴板已更改，已取消原来的远端选择");
  }
}
globalThis.window?.addEventListener?.("focus", verifySelection);

// Keep the two directions independent. A background session may finish while
// another device is visible. Only start its dismissal timer once it is shown.
function renderFileFeedback(context, relay = null) {
  if (!fileFeedback || clipboard !== context) return;
  const cards = [...(context?.fileCards.values() || [])];
  const elements = cards.map(card => card.element);
  // Keep remote copy selections completely silent during copy and tab switch;
  // only show transfer prompts when the user explicitly pastes on another device.
  if (relay && relay === selectedRemote) elements.push(relayPrompt(context, relay));
  fileFeedback.replaceChildren(...elements);
  fileFeedback.hidden = !elements.length;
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
  if (job.direct) {
    element.dataset.direct = "true";
    route.textContent = `${job.direct.sourceName} → ${device} 局域网直传`;
  } else {
    route.textContent = direction === "copy" ? `${job.origin?.sourceName || device} → 本机` : `本机 → ${device}`;
  }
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
    path: element.querySelector(".transfer-path"),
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
  if (!busy) {
    card.path.hidden = true;
    delete card.element.dataset.speed;
    renderFileFeedback(context);
  }
  return card;
}

// Never send any file contents before the user has chosen a speed. A clipboard
// change while this prompt is open must not authorize the new selection.
async function confirmTransfer(context, job, { count, folders, name }, expectedSeq) {
  const copy = job.kind === "copy";
  const finish = copy ? finishCopy : finishPaste;
  const stage = job.direct ? "选择传输速度" : copy ? "复制到主控" : "发送到对方";
  const card = fileStatus(context, job, stage, "优先远控会自动限速，保持远程操作流畅");
  if (job.direct) {
    card.path.hidden = false;
    card.path.textContent = "文件不经过主控，不占主控硬盘。目标电脑会暂存文件，完成后自动粘贴。若切换窗口或操作远控，请手动粘贴。";
  } else if (copy) {
    card.path.hidden = false;
    card.path.textContent = job.origin
      ? "文件会下载到主控并占用主控磁盘。完成后可在主控粘贴，或切到另一台电脑再粘贴。"
      : "来源设备不支持局域网直传，只能经主控中转，会占用主控磁盘。请先选速度复制到主控，完成后再到目标电脑粘贴。";
  }
  if (job.targetChanged) card.note.textContent = "优先远控会自动限速，完成后请手动粘贴";
  if (copy && !job.origin && !context.folders) card.note.textContent = "对方版本只支持普通文件。若同时选了文件夹，请先更新对方的邻桌。";
  card.meter.hidden = true;
  card.options.hidden = false;
  card.name.hidden = !name;
  card.name.title = card.name.textContent = name || "";
  card.stats.textContent = fileSummary({ total: count, folders }, true);
  card.stats.hidden = !card.stats.textContent;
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
  // A paste in another session may be waiting for this copy to resolve.
  // It must never hold input capture while waiting for a decision elsewhere.
  if (copy && clipboard?.pasteJob?.waiting === job) {
    finishPaste(clipboard, clipboard.pasteJob, `请先回到${context.session?.name || "上一台电脑"}确认或取消复制。此设备只能经主控中转，会占用主控磁盘`);
  }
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
  if (job?.waiting) {
    finishPaste(context, job, "粘贴位置可能已改变，请等复制完成后重新粘贴");
    return;
  }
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
  const stage = event.scanning ? "正在准备" : job.direct ? "正在直传" : copy ? "正在下载" : "正在上传";
  const mode = job.fullSpeed ? "全速复制" : "优先远控";
  const hint = copy ? "请等复制完成后再粘贴" : job.targetChanged ? "完成后请手动粘贴" : "可继续操作，切换窗口后需手动粘贴";
  const card = fileStatus(context, job, stage, `${mode} · ${hint}`);
  if (job.direct) card.path.textContent = "文件直达目标电脑并暂存，不经过主控，不占主控硬盘。";
  if (copy) card.path.hidden = true;
  const data = job.fileData = { ...job.fileData, scanning: false, ...event };
  if (data.name) {
    card.name.hidden = false;
    card.name.title = card.name.textContent = data.name;
  }
  card.stats.textContent = fileSummary(data, false);
  card.stats.hidden = !card.stats.textContent;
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
    // Windows reports "0" until the first copy after boot. Keep it: treating
    // it as unknown blocked every paste and copy until the user copied locally.
    return /^\d{1,10}$/.test(seq) ? seq : null;
  } catch {
    return null;
  }
}

function windowsClipboard() {
  return hasNativeBridge() && viewerPlatform() === "windows";
}

async function writeNativeCopy(expected, text) {
  if (windowsClipboard()) {
    return writeWindowsCopy(window.lanremoteClipboard, desktopKey, expected, text);
  }
  await window.lanremoteClipboard("write", text, desktopKey);
  return { skipped: false, seq: await readLocalSeq() };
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

async function localHasImage() {
  if (!hasNativeBridge()) {
    return false;
  }
  try {
    const raw = await window.lanremoteClipboard("has-image", "", desktopKey);
    return raw === "1" || raw === true;
  } catch {
    return false;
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
  if (job.direct) {
    const { source } = job.direct;
    if (confirmingDirect === context) confirmingDirect = null;
    if (source.directTarget === context) source.directTarget = null;
    if (failed || state === "cancelled" || state === "skipped") {
      invalidateSelection(job.direct, context);
      message = (message ? message + "。" : "") + "未改用主控中转，请从来源电脑重新复制。";
    }
  }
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
  if (job.origin && !job.written) {
    invalidateSelection(job.origin, clipboard);
  }
  job.resolveDone(job.written);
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

// A copy started on A may reach the controller after B already took its
// snapshot. Bind only this write to B's entry snapshot. A later copy on the
// controller will have a different sequence and must remain eligible to paste.
function markIncomingCopy(source, seq, automatic = false) {
  incomingCopy = seq ? { seq, automatic } : null;
  const target = clipboard;
  if (!target || target === source) return;
  // A completed copy already supplied the result a retry would look for.
  if (previousRemote === source) previousRemote = null;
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
  if (low.includes("60 kib") || low.includes("4 mib") || low.includes("exceeds")) {
    return "文本太长，单次剪贴板传输上限为 4 MiB";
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
    observeTarget(context, message.seq, !message.error);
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
    } else if (pasteJob.kind === "paste-image") {
      finishPaste(context, pasteJob, message.clipboardOnly === true
        ? `粘贴位置可能已改变，请在对方按 ${remotePasteKeys(context)} 粘贴截图`
        : "已粘贴截图到对方电脑");
    } else if (pasteJob.clipboardOnly || message.clipboardOnly === true) {
      finishPaste(context, pasteJob, "已复制到对方剪贴板，可右键粘贴");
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
    if (typeof message.seq === "number" && message.seq > 0) {
      context.baselineSeq = message.seq;
    }
    if (typeof message.error === "string" && message.error) {
      readJob.reject(new Error(message.error));
    } else if (typeof message.text === "string") {
      readJob.resolve(message.text);
    } else {
      readJob.resolve("");
    }
    return;
  }

  const probeJob = context.probeJob;
  if (probeJob && probeJob.posted && probeJob.id === message.id) {
    probeJob.posted = false;
    clearTimeout(probeJob.timer);
    context.probeJob = null;
    if (probeJob.seqOnly && !message.error) observeTarget(context, message.seq);
    probeJob.resolve(message);
    return;
  }

  const copyJob = context.copyJob;
  if (copyJob && copyJob.posted && copyJob.id === message.id) {
    copyJob.posted = false;
    clearTimeout(copyJob.preparing);
    observeTarget(context, message.seq, !message.error && !message.unchanged);
    if (message.unchanged === true) {
      finishCopy(context, copyJob, "");
    } else if (typeof message.error === "string" && message.error) {
      const legacy = !context.folders && message.error.includes("暂不支持直接复制粘贴文件夹");
      if (message.fileError || legacy) copyJob.fileData = {};
      const errText = legacy ? "对方版本不支持复制文件夹，请更新对方的邻桌后重试" : message.error;
      logClient("clipboard", `远端复制失败: ${errText}`, context.session?.name || "", "warn");
      finishCopy(context, copyJob, errText, true);
    } else if (desktopKey && context.session?.id && typeof message.fileBatch === "string" && message.fileBatch) {
      rememberSelection(context, copyJob, message);
    } else if (desktopKey && context.session?.id && Array.isArray(message.files) && message.files.length > 0) {
      void pullRemoteFiles(context, copyJob, { files: message.files }, message.files.length);
    } else if (desktopKey && context.session?.id && typeof message.imageId === "string" && message.imageId) {
      copyJob.fileCard?.dismiss();
      copyJob.fileCard = null;
      void pullRemoteImage(context, copyJob, message.imageId, message.imageBytes || 0);
    } else {
      copyJob.fileCard?.dismiss();
      copyJob.fileCard = null;
      if (typeof message.text === "string" && message.text) {
        void writeLocal(context, copyJob, message.text);
      } else {
        finishCopy(context, copyJob, "");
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
    if (!await confirmTransfer(context, job, { count, folders, name: name || fileReference.files?.[0]?.name }, expectedSeqStr)) return;
    updateFileProgress(context, job, { completed: 0, total: count, folders, scanning: Boolean(folders) });
    const expectedSeq = expectedSeqStr ? Number(expectedSeqStr) : 0;
    const response = await fetch("/api/host/clipboard/pull-files", {
      method: "POST",
      signal: job.transfer.signal,
      headers: fileTransferHeaders(),
      body: JSON.stringify({
        invite: job.origin?.sourceInvite || context.session.invite,
        session: job.origin?.sourceSession || context.session.id,
        ...fileReference,
        fullSpeed: job.fullSpeed,
        expectedSeq: Number.isFinite(expectedSeq) && expectedSeq > 0 ? expectedSeq : 0,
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
    const source = job.origin?.source || context;
    if (afterSeq !== null) consumeLocalPaste(source, afterSeq);
    job.written = { seq: afterSeq };
    const keys = viewerPlatform() === "darwin" ? "Cmd+V" : "Ctrl+V";
    if (clipboard && clipboard !== source) {
      markIncomingCopy(source, afterSeq);
      showMessage(`已从${source.session.name || "对方电脑"}复制到本机，可在当前设备按 ${remotePasteKeys(clipboard)} 粘贴`);
    }
    finishCopy(context, job, `在本机目标文件夹按 ${keys} 粘贴`);
  } catch (error) {
    finishCopy(context, job, error instanceof Error && error.message ? error.message : "拉取远端剪贴板文件失败", true);
  }
}

async function pullRemoteImage(context, job, imageId, imageBytes = 0) {
  clearTimeout(job.timer);
  job.transfer = new AbortController();
  try {
    const expectedSeqStr = await job.localSeqAtStartPromise;
    if (!currentCopyJob(context, job)) return;
    const expectedSeq = expectedSeqStr ? Number(expectedSeqStr) : 0;
    const response = await fetch("/api/host/clipboard/pull-image", {
      method: "POST",
      signal: job.transfer.signal,
      headers: {
        "Content-Type": "application/json",
        "X-LanRemote-Desktop": desktopKey,
      },
      body: JSON.stringify({
        invite: context.session.invite,
        session: context.session.id,
        imageId,
        expectedSeq: Number.isFinite(expectedSeq) && expectedSeq > 0 ? expectedSeq : 0,
      }),
    });
    const result = await response.json();
    if (!currentCopyJob(context, job)) return;
    if (!response.ok || result?.error) {
      throw new Error(result?.error || "同步远端截图失败");
    }
    if (result?.skipped) {
      finishCopy(context, job, "");
      return;
    }
    const afterSeq = result?.seq ? String(result.seq) : await readLocalSeq();
    if (!currentCopyJob(context, job)) return;
    if (afterSeq !== null) consumeLocalPaste(context, afterSeq);
    job.written = { seq: afterSeq };
    logClient("clipboard", `已同步远端截图到本机 bytes=${result?.bytes || imageBytes}`, context.session?.name || "");
    markIncomingCopy(context, afterSeq);
    finishCopy(context, job, "");
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error || "");
    logClient("clipboard", `pullRemoteImage failed: ${detail}`, context.session?.name || "", "warn");
    finishCopy(context, job, detail || "同步远端截图失败，请重试", true);
  }
}

async function writeLocal(context, job, text) {
  try {
    const expectedSeq = await job.localSeqAtStartPromise;
    if (expectedSeq !== null && !windowsClipboard()) {
      const currentSeq = await readLocalSeq();
      if (currentSeq !== null && currentSeq !== expectedSeq) {
        // The user already copied something newer on the local machine; do not overwrite it.
        finishCopy(context, job, "");
        return;
      }
    }
    if (!currentCopyJob(context, job)) return;
    if (hasNativeBridge()) {
      const { skipped, seq: afterSeq } = await writeNativeCopy(expectedSeq, text);
      if (!currentCopyJob(context, job)) return;
      if (skipped) {
        finishCopy(context, job, "本机已有新内容，已保留本机剪贴板");
        return;
      }
      job.written = { seq: afterSeq };
      if (afterSeq !== null) {
        context.consumedLocalSeq = afterSeq;
        context.anchoredLocalSeq = afterSeq;
        context.hasPendingLocalPaste = false;
        context.anchorId = "";
      }
    } else {
      await navigator.clipboard.writeText(text);
      if (!currentCopyJob(context, job)) return;
      job.written = { seq: null };
      context.consumedLocalText = text;
      context.hasPendingLocalPaste = false;
      context.anchorId = "";
    }
    markIncomingCopy(context, job.written.seq);
    finishCopy(context, job, "");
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

function cancelProbeJob(context) {
  if (!context?.probeJob) return;
  clearTimeout(context.probeJob.timer);
  const old = context.probeJob;
  context.probeJob = null;
  old.resolve(null);
}

function probeRemoteClipboard(context, seqOnly = false) {
  if (!context?.supported || !context.ready || !context.anchorSupported || context.channel.readyState !== "open") {
    return Promise.resolve(null);
  }
  cancelProbeJob(context);
  const id = randomUUID();
  return new Promise((resolve) => {
    const job = { id, seqOnly, posted: false, resolve, timer: 0 };
    context.probeJob = job;
    job.timer = setTimeout(() => {
      if (context.probeJob === job) {
        context.probeJob = null;
        resolve(null);
      }
    }, seqOnly ? 1200 : 1800);
    const batchCopy = context.fileBatches && desktopKey && context.session?.id;
    const imageCopy = context.imagesSupported && desktopKey && context.session?.id;
    try {
      context.channel.send(JSON.stringify({
        type: "clipboard-probe",
        id,
        seqOnly,
        ...(seqOnly ? {} : {
          knownSeq: context.baselineSeq || 0,
          ...(batchCopy ? { fileBatches: true } : {}),
          ...(batchCopy && context.folders ? { folders: true } : {}),
          ...(imageCopy ? { images: true } : {}),
        }),
      }));
      job.posted = true;
    } catch {
      clearTimeout(job.timer);
      context.probeJob = null;
      resolve(null);
    }
  });
}

function syncRemoteOnLeave(ctx) {
  if (!ctx || !ctx.supported || !ctx.ready || !ctx.anchorSupported ||
      ctx.channel.readyState !== "open" || ctx.baselineSeq === null ||
      ctx.copyJob || ctx.pasteJob) {
    return;
  }
  const generation = ++leaveGeneration;
  cancelProbeJob(ctx);
  const current = () => generation === leaveGeneration && ctx.ready && contexts.get(ctx.channel) === ctx;
  const promise = (async () => {
    const seqBefore = await readLocalSeq();
    if (!current()) return;
    ctx.localSeqAtLeave = seqBefore;
    const probed = await probeRemoteClipboard(ctx, false);
    if (!current()) return;
    if (probed) {
      if (typeof probed.seq === "number" && probed.seq > 0) {
        ctx.baselineSeq = probed.seq;
      }
      ctx.leaveProbed = true;
    }
    if (!probed || probed.unchanged) {
      return;
    }
    if (probed.error) {
      logClient("clipboard", `离开设备剪贴板探测失败: ${probed.error}`, ctx.session?.name || "", "warn");
      return;
    }
    const currentSeq = await readLocalSeq();
    if (!current() || (seqBefore !== null && currentSeq !== null && currentSeq !== seqBefore)) return;
    if (desktopKey && ctx.session?.id && typeof probed.fileBatch === "string" && probed.fileBatch &&
        Number.isSafeInteger(probed.fileCount) && probed.fileCount > 0) {
      const selection = {
        source: ctx,
        sourceSession: ctx.session.id,
        sourceInvite: ctx.session.invite,
        sourceName: ctx.session.name || "来源电脑",
        fileBatch: probed.fileBatch,
        count: probed.fileCount,
        folders: probed.folders,
        name: probed.name,
        seqPromise: Promise.resolve(seqBefore),
      };
      selectedRemote = selection;
      invalidSelection = null;
      logClient("clipboard", `检测到离开设备时剪贴板新文件 count=${selection.count} folders=${selection.folders || 0}`, ctx.session?.name || "");
      return;
    }
    if (desktopKey && ctx.session?.id && typeof probed.imageId === "string" && probed.imageId) {
      const expectedSeq = seqBefore ? Number(seqBefore) : 0;
      try {
        const resp = await fetch("/api/host/clipboard/pull-image", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "X-LanRemote-Desktop": desktopKey,
          },
          body: JSON.stringify({
            invite: ctx.session.invite,
            session: ctx.session.id,
            imageId: probed.imageId,
            expectedSeq: Number.isFinite(expectedSeq) && expectedSeq > 0 ? expectedSeq : 0,
          }),
        });
        const res = await resp.json().catch(() => null);
        if (!current() || !resp.ok || !res || res.error || res.skipped) {
          if (res?.error) {
            logClient("clipboard", `拉取离开设备截图失败: ${res.error}`, ctx.session?.name || "", "warn");
          }
          return;
        }
        const afterSeq = res.seq ? String(res.seq) : await readLocalSeq();
        if (!current()) return;
        if (afterSeq !== null) {
          ctx.consumedLocalSeq = afterSeq;
          ctx.anchoredLocalSeq = afterSeq;
          ctx.hasPendingLocalPaste = false;
          ctx.anchorId = "";
          ctx.localSeqAtLeave = afterSeq;
        }
        if (selectedRemote) forgetSelection();
        invalidSelection = null;
        markIncomingCopy(ctx, afterSeq, true);
        logClient("clipboard", `检测到离开设备时剪贴板新截图 bytes=${res.bytes || probed.imageBytes || 0}`, ctx.session?.name || "");
      } catch (error) {
        logClient("clipboard", `拉取离开设备截图异常: ${error?.message || error}`, ctx.session?.name || "", "warn");
      }
      return;
    }
    if (typeof probed.text === "string" && probed.text) {
      let afterSeq = null;
      if (hasNativeBridge()) {
        const written = await writeNativeCopy(seqBefore, probed.text).catch(() => null);
        if (!current() || !written || written.skipped) return;
        afterSeq = written.seq;
        if (afterSeq !== null) {
          ctx.consumedLocalSeq = afterSeq;
          ctx.anchoredLocalSeq = afterSeq;
          ctx.hasPendingLocalPaste = false;
          ctx.anchorId = "";
          ctx.localSeqAtLeave = afterSeq;
        }
      } else {
        try {
          await navigator.clipboard.writeText(probed.text);
        } catch {
          return;
        }
        if (!current()) return;
        ctx.consumedLocalText = probed.text;
      }
      if (selectedRemote) forgetSelection();
      invalidSelection = null;
      markIncomingCopy(ctx, afterSeq, true);
      logClient("clipboard", `检测到离开设备时剪贴板新文本 len=${probed.text.length}`, ctx.session?.name || "");
    }
  })().finally(() => {
    if (ctx.leaveProbePromise === promise) {
      ctx.leaveProbePromise = null;
    }
  });
  ctx.leaveProbePromise = promise;
}

export function attachClipboard(channel, session = null) {
  if (clipboard && clipboard.channel !== channel) {
    noteClipboardInput(clipboard.channel);
    previousRemote = clipboard;
    previousRemote.leaveProbed = false;
    syncRemoteOnLeave(previousRemote);
  }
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
  const ctx = prepareClipboard(channel, session);
  ctx.needsLocalCheck = true;
  clipboard = ctx;
  if (pendingCopy && pendingCopy !== ctx && pendingCopy.copyJob?.choose && !pendingCopy.direct) {
    showMessage(`来源设备不支持直传。只能经主控中转，会占用主控磁盘。请先回到${pendingCopy.session?.name || "来源电脑"}选择速度，下载完成后再粘贴。`);
  } else {
    showMessage();
  }
  renderFileFeedback(ctx);
  void verifySelection();
  if (ctx.ready && ctx.anchorSupported && !ctx.copyJob && !ctx.pasteJob && !ctx.probeJob) {
    void probeRemoteClipboard(ctx, true);
  }
}

function releaseSource(source, reason) {
  if (selectedRemote?.source === source) forgetSelection(reason);
  if (pendingCopy?.copyJob?.origin?.source === source) {
    finishCopy(pendingCopy, pendingCopy.copyJob, reason, true);
  }
  const target = source.directTarget;
  if (target?.pasteJob?.direct?.source === source && !target.pasteJob.posted) {
    finishPaste(target, target.pasteJob, reason, true);
  }
}

export function pauseClipboardForViewOnly(channel) {
  if (!channel) return;
  const ctx = contexts.get(channel);
  if (!ctx) return;
  if (ctx.pasteJob) {
    finishPaste(ctx, ctx.pasteJob, "", false, "cancelled");
  }
  ctx.captured = false;
  ctx.needsLocalCheck = true;
  if (clipboard === ctx) {
    clipboard = null;
    showMessage();
    renderFileFeedback(null);
  }
}

export function detachClipboard(channel) {
  if (!channel) {
    return;
  }
  const ctx = contexts.get(channel);
  if (ctx) {
    releaseSource(ctx, "来源电脑已断开，请重新连接后复制");
    if (ctx.pasteJob?.direct) finishPaste(ctx, ctx.pasteJob, "目标电脑已断开", true);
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
    if (ctx.probeJob) {
      clearTimeout(ctx.probeJob.timer);
      const pendingProbe = ctx.probeJob;
      ctx.probeJob = null;
      pendingProbe.resolve(null);
    }
    if (previousRemote === ctx) {
      previousRemote = null;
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
    releaseSource(ctx, "来源电脑已断开，请重新连接后复制");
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
  } else {
    if (ctx === clipboard && ctx.captured && ctx.supported && ctx.needsLocalCheck) {
      clipboardFocusGained();
    }
    if (ctx.anchorSupported && ctx.baselineSeq === null) {
      void probeRemoteClipboard(ctx, true);
    }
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
    if ((selectedRemote && selectedRemote.source !== ctx) || (pendingCopy && pendingCopy !== ctx)) {
      ctx.anchoredLocalSeq = seq;
      ctx.anchorId = snapId;
      ctx.hasPendingLocalPaste = true;
    } else if (ctx.consumedLocalSeq !== null && seq === ctx.consumedLocalSeq) {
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
  if (ctx.pasteJob?.direct) noteClipboardInput(ctx.channel);
  ctx.leaveProbed = false;
  syncRemoteOnLeave(ctx);
}

// A copy/cut on the active device supersedes both a previous device's
// pending result and any attempt to probe it again on Ctrl+V.
function beginRemoteWrite(ctx) {
  previousRemote = null;
  leaveGeneration++;
  cancelCopyJob(pendingCopy);
  invalidSelection = null;
  ctx.localCheckToken++;
  consumeLocalPaste(ctx);
}

export function noteRemoteClipboardWrite() {
  const ctx = clipboard;
  if (!ctx || !ctx.supported) {
    return;
  }
  if (selectedRemote) forgetSelection();
  supersedeConfirmation();
  releaseSource(ctx, "来源电脑剪贴板已更改");
  beginRemoteWrite(ctx);
  if (hasNativeBridge()) {
    const token = ctx.localCheckToken;
    const promise = readLocalSeq().then((seq) => {
      if (token !== ctx.localCheckToken) {
        return;
      }
      if (seq !== null && !ctx.needsLocalCheck && !ctx.hasPendingLocalPaste) {
        ctx.consumedLocalSeq = seq;
        ctx.anchoredLocalSeq = seq;
      }
    }).finally(() => {
      if (ctx.localCheckPromise === promise) {
        ctx.localCheckPromise = null;
      }
    });
    ctx.localCheckPromise = promise;
  }
}

export function clipboardMessage(channel, message, encoded) {
  const ctx = contexts.get(channel);
  if (!ctx) {
    return;
  }
  if (message.type === "capabilities") {
    setClipboardCapabilities(ctx, message);
    logClient("clipboard", `能力 files=${ctx.filesSupported} images=${ctx.imagesSupported} batches=${ctx.fileBatches} folders=${ctx.folders} direct=${ctx.direct}`, ctx.session?.name || "");
    if (!ctx.direct || !ctx.supported) {
      releaseSource(ctx, "来源设备已停止支持直传，请重新复制");
      if (ctx.pasteJob?.direct && !ctx.pasteJob.posted) {
        finishPaste(ctx, ctx.pasteJob, "目标设备已停止支持直传", true);
      }
    }
    if (selectedRemote) renderFileFeedback(clipboard);
    if (ctx === clipboard && ctx.captured && ctx.supported && ctx.ready && ctx.needsLocalCheck) {
      clipboardFocusGained();
    }
    if (ctx.ready && ctx.anchorSupported && ctx.baselineSeq === null) {
      void probeRemoteClipboard(ctx, true);
    }
  } else if (message.type === "clipboard-result" && encoder.encode(encoded).byteLength <= sizeLimit) {
    receiveResult(ctx, message);
  } else if (message.type === "clipboard-result-chunk" && typeof message.id === "string") {
    const job = [ctx.copyJob, ctx.probeJob, ctx.readJob].find(j => j?.posted && j.id === message.id);
    if (!job) return;
    const result = appendResultChunk(job, message, encoded);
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
    // Dictation on the controller can change its clipboard without a focus
    // event. Only the native sequence at this keypress can confirm a repeat.
    if (windowsClipboard()) return "paste";
    if ((selectedRemote && selectedRemote.source !== clipboard) ||
        (invalidSelection && invalidSelection.sourceSession !== clipboard.session?.id)) return "paste";
    if (previousRemote && previousRemote !== clipboard && previousRemote.ready &&
        previousRemote.anchorSupported && previousRemote.channel.readyState === "open" &&
        (previousRemote.leaveProbePromise || !previousRemote.leaveProbed)) {
      return "paste";
    }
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
  const request = { type: "clipboard-paste", id, text };
  const encoded = text.length > sizeLimit ? null : JSON.stringify(request);
  const job = { id, posted: false, localText: null, localSeq: null };
  context.pasteJob = job;
  try {
    if (!encoded || encoder.encode(encoded).length > sizeLimit) {
      sendChunkedPaste(context.channel, request);
    } else {
      context.channel.send(encoded);
    }
    job.posted = true;
    job.timer = setTimeout(() => finishPaste(context, job, "粘贴文字超时，请重试", true), 6000);
  } catch (error) {
    finishPaste(context, job);
    if (error instanceof RangeError) throw error;
    throw new Error("发送失败，请重新连接电脑。");
  }
}

// Writes plain text to the remote computer's clipboard WITHOUT synthesizing Ctrl+V.
export function writeRemoteClipboardText(text) {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.channel.readyState !== "open") {
    throw new Error("远程电脑尚未准备好接收剪贴板。");
  }
  if (context.pasteJob) throw new Error("正在等待上次剪贴板操作完成。");
  const id = randomUUID();
  const useWriteOnlyPaste = context.session?.clipboardWriteOnlySupported === true;
  const request = useWriteOnlyPaste
    ? { type: "clipboard-paste", id, text, writeOnly: true }
    : { type: "clipboard-write", id, text };
  const encoded = text.length > sizeLimit ? null : JSON.stringify(request);
  if (!useWriteOnlyPaste && (!encoded || encoder.encode(encoded).byteLength > sizeLimit)) {
    throw new Error("单次文字上限为 60 KiB。");
  }
  const job = { id, posted: false, localText: null, localSeq: null, clipboardOnly: true };
  context.pasteJob = job;
  try {
    if (!encoded || encoder.encode(encoded).length > sizeLimit) {
      sendChunkedPaste(context.channel, { id, text, writeOnly: true });
    } else {
      context.channel.send(encoded);
    }
    job.posted = true;
    job.timer = setTimeout(() => finishPaste(context, job, "写入电脑剪贴板超时（请更新电脑端邻桌后重试）", true), 6000);
  } catch (error) {
    finishPaste(context, job);
    if (error instanceof RangeError) throw error;
    throw new Error("发送失败，请重新连接电脑。");
  }
}

function beginCopy(context, seqPromise = readLocalSeq()) {
  const job = {
    id: randomUUID(),
    kind: "copy",
    posted: false,
    localSeqAtStartPromise: null,
    timer: 0,
  };
  job.localSeqAtStartPromise = seqPromise.then((seq) => {
    if (seq !== null && !context.needsLocalCheck && !context.hasPendingLocalPaste && context.copyJob === job) {
      context.consumedLocalSeq = seq;
      context.anchoredLocalSeq = seq;
    }
    return seq;
  });
  job.donePromise = new Promise(resolve => { job.resolveDone = resolve; });
  context.copyJob = job;
  pendingCopy = context;
  return job;
}

function supersedeConfirmation() {
  if (confirmingDirect?.pasteJob?.direct) {
    finishPaste(confirmingDirect, confirmingDirect.pasteJob, "已重新复制", false, "skipped");
  }
}

function performCopy(context) {
  if (context.pasteJob?.reading) return;
  noteClipboardInput(context.channel);
  supersedeConfirmation();
  releaseSource(context, "来源电脑已重新复制");
  if (context.pasteJob?.direct && !context.pasteJob.posted) {
    finishPaste(context, context.pasteJob, "已重新复制", false, "skipped");
  }
  if (selectedRemote) forgetSelection();
  beginRemoteWrite(context);
  const job = beginCopy(context);
  const batchCopy = context.fileBatches && desktopKey && context.session?.id;
  const imageCopy = context.imagesSupported && desktopKey && context.session?.id;
  job.timer = setTimeout(() => finishCopy(context, job, "等待对方剪贴板超时，请重试", true), batchCopy ? 20000 : 6000);

  try {
    context.channel.send(JSON.stringify({
      type: "clipboard-copy", id: job.id,
      ...(batchCopy ? { fileBatches: true } : {}),
      ...(batchCopy && context.folders ? { folders: true } : {}),
      ...(imageCopy ? { images: true } : {}),
    }));
    job.posted = true;
  } catch {
    finishCopy(context, job, "无法发送剪贴板请求，请重新连接", true);
  }
}

async function prepareFilePaste(context, job, request, fileRes) {
  const filePayload = await readFileResponse(fileRes, (event) => {
    if (currentPasteJob(context, job)) updateFileProgress(context, job, event);
  });
  priorityTransfers.delete(job);
  if (!currentPasteJob(context, job)) return;
  if (!fileRes.ok || filePayload?.error || filePayload?.empty) {
    throw new Error(filePayload?.error || "跨设备粘贴文件失败，请重试");
  }
  if (job.direct && (!filePayload?.batch || typeof filePayload.batch !== "string" ||
      filePayload.count !== job.direct.count || filePayload.skipped)) {
    throw new Error("局域网直传结果不完整");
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
  if (job.direct && (clipboard !== context || document.hidden)) job.targetChanged = true;
  if (job.targetChanged && context.folders) request.clipboardOnly = true;
  const card = fileStatus(context, job, "正在请求粘贴", "正在等待对方电脑响应");
  card.meter.hidden = true;
  card.stats.textContent = fileSummary(job.fileData, true);
  card.stats.hidden = !card.stats.textContent;
  clearTimeout(job.timer);
  job.timer = setTimeout(() => finishPaste(context, job, "等待对方粘贴文件超时，请重试", true), request.fileBatch ? 30000 : 6000);
}

async function performPaste(context, onRemotePasteFallback) {
  if (context.pasteJob) {
    return;
  }
  const source = pendingCopy && (pendingCopy !== context || pendingCopy.copyJob?.origin) ? pendingCopy : null;
  const selectedAtStart = selectedRemote;
  const invalidAtStart = invalidSelection;
  const sourceName = source?.session?.name || "上一台电脑";
  if (source?.copyJob?.choose) {
    showMessage(source === context ? "请先确认或取消复制到主控" :
      `请先回到${sourceName}确认或取消复制。经主控中转会占用主控磁盘`);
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
  let copied;
  if (source) {
    // Wait only for the selected copy. On cancel/failure the old local contents
    // must not be forwarded, and a file upload still needs its own confirmation.
    job.reading = false;
    job.waiting = source.copyJob;
    showMessage(`正在从${sourceName}复制，请等复制完成`);
    copied = await source.copyJob.donePromise;
    if (!currentPasteJob(context, job)) return;
    if (!copied || pendingCopy || clipboard !== context) {
      finishPaste(context, job, "复制未完成，已取消粘贴");
      return;
    }
    job.waiting = null;
    job.reading = true;
  }
  job.timer = setTimeout(() => finishPaste(context, job, "剪贴板操作超时，请重试", true), 6000);

  if (previousRemote && previousRemote !== context && previousRemote.leaveProbePromise) {
    await previousRemote.leaveProbePromise;
    if (!currentPasteJob(context, job)) {
      return;
    }
  }

  if (context.localCheckPromise) {
    await context.localCheckPromise;
    if (!currentPasteJob(context, job)) return;
  }
  if (context.copyJob?.localSeqAtStartPromise) {
    await context.copyJob.localSeqAtStartPromise;
    if (!currentPasteJob(context, job)) return;
  }

  let snapshot = null;
  if (windowsClipboard()) {
    try {
      snapshot = await readWindowsPaste(window.lanremoteClipboard, desktopKey, context.consumedLocalSeq);
    } catch (error) {
      // Detection on the controller must never swallow Ctrl+V. Whatever went
      // wrong, paste the target's own clipboard and keep a diagnostic record.
      const detail = error instanceof Error ? error.message : String(error || "unknown");
      const low = detail.toLowerCase();
      logClient("clipboard", `readWindowsPaste failed: ${detail}`, context.session?.name || "", "warn");
      const fallbackSeq = await readLocalSeq();
      if (!currentPasteJob(context, job)) return;
      const tooLarge = low.includes("60 kib") || low.includes("4 mib") || low.includes("exceeds");
      const unreadable = tooLarge || low.includes("invalid unicode") || low.includes("get clipboard text") || low.includes("lock clipboard text");
      // Decide before consuming: consuming clears the focus anchor.
      const quiet = selectedRemote?.source === context ||
        (fallbackSeq !== null && context.consumedLocalSeq !== null && fallbackSeq === context.consumedLocalSeq);
      const anchor = context.anchorSupported ? (context.anchorId || context.focusAnchor) : "";
      // Do not retry an entry that can never be read. Busy clipboards retry.
      if (unreadable && fallbackSeq !== null) consumeLocalPaste(context, fallbackSeq);
      if (!quiet && anchor) {
        // The host pastes its own clipboard itself when it changed since focus.
        const checkResult = await checkRemoteAnchor(context, job, anchor);
        if (!currentPasteJob(context, job)) return;
        if (checkResult?.usedRemote === true) {
          if (fallbackSeq !== null) consumeLocalPaste(context, fallbackSeq);
          finishPaste(context, job, "");
          return;
        }
      }
      job.reading = false;
      const pasted = typeof onRemotePasteFallback === "function" && onRemotePasteFallback(context.channel);
      if (!pasted) {
        finishPaste(context, job, describeLocalClipboardError(error, "read") || "剪贴板暂不可用，请重试", true);
      } else if (quiet) {
        finishPaste(context, job, "");
      } else {
        finishPaste(context, job, tooLarge ? "主控剪贴板文本超过 4 MiB，已改用对方电脑剪贴板粘贴" : "未能读取主控剪贴板，已改用对方电脑剪贴板粘贴");
      }
      return;
    }
  }
  const localSeq = snapshot ? snapshot.seq : await readLocalSeq();
  if (!currentPasteJob(context, job)) {
    return;
  }
  if (copied?.seq && copied.seq !== localSeq) {
    finishPaste(context, job, "本机剪贴板已更改，已取消粘贴");
    return;
  }
  job.localSeq = localSeq;
  const selection = copied?.selection || selectedRemote || selectedAtStart;
  if (selection && selection !== selectedRemote) {
    finishPaste(context, job, "选择已更改，请重新粘贴");
    return;
  }
  if (invalidAtStart && invalidAtStart.sourceSession !== context.session?.id && !selection) {
    const expected = await invalidAtStart.seqPromise;
    if (!currentPasteJob(context, job)) return;
    const localChanged = Boolean(localSeq && expected && localSeq !== expected);
    if (localChanged && invalidAtStart === invalidSelection) {
      invalidSelection = null;
    } else {
      // If the user copied something newer inside this remote PC (right-click,
      // app Copy button, Ctrl+Shift+C, etc.), clear the stale failure guard
      // and paste this device's own clipboard immediately.
      if (context.anchorSupported && context.baselineSeq !== null && context.channel.readyState === "open") {
        const knownTargetSeq = invalidAtStart.targetSession === context.session?.id && invalidAtStart.targetBaselineSeq !== null
          ? invalidAtStart.targetBaselineSeq
          : context.baselineSeq;
        const probed = await probeRemoteClipboard(context, true);
        if (!currentPasteJob(context, job)) return;
        if (probed && typeof probed.seq === "number" && probed.seq > 0 && probed.seq !== knownTargetSeq) {
          if (invalidAtStart === invalidSelection) invalidSelection = null;
          consumeLocalPaste(context, localSeq);
          job.reading = false;
          if (typeof onRemotePasteFallback === "function") {
            onRemotePasteFallback(context.channel);
          }
          finishPaste(context, job, "");
          return;
        }
      }
      // Fail closed once after a cancelled/failed cross-device transfer so we
      // never silently paste stale controller content, then release the guard
      // so subsequent local Ctrl+V on this PC is never permanently blocked.
      if (invalidAtStart === invalidSelection) invalidSelection = null;
      consumeLocalPaste(context, localSeq);
      finishPaste(context, job, "上次传输已取消或失效，请重新复制后再粘贴");
      return;
    }
  }
  if (selection && selection.source !== context) {
    const expected = await selection.seqPromise;
    if (!currentPasteJob(context, job)) return;
    if (selection !== selectedRemote || (expected && expected !== localSeq)) {
      if (selection === selectedRemote) forgetSelection("主控剪贴板已更改");
      finishPaste(context, job, "剪贴板已更改，请重新粘贴");
      return;
    }
    // Honor a newer copy made inside the target PC (e.g. right-click Copy or
    // app Copy button) instead of hijacking Ctrl+V with an older remote file.
    if (context.anchorSupported && context.baselineSeq !== null && context.channel.readyState === "open") {
      const knownTargetSeq = context.baselineSeq;
      const probed = await probeRemoteClipboard(context, true);
      if (!currentPasteJob(context, job)) return;
      if (probed && typeof probed.seq === "number" && probed.seq > 0 && probed.seq !== knownTargetSeq) {
        if (selection === selectedRemote) forgetSelection();
        consumeLocalPaste(context, localSeq);
        job.reading = false;
        if (typeof onRemotePasteFallback === "function") {
          onRemotePasteFallback(context.channel);
        }
        finishPaste(context, job, "");
        return;
      }
    }
    if (!selection.source.ready || selection.source.channel.readyState !== "open" ||
        selection.source.session?.id !== selection.sourceSession) {
      forgetSelection("来源电脑连接已变化");
      finishPaste(context, job, "来源电脑连接已变化，请重新复制", true);
      return;
    }
    if (!context.direct || !context.session?.id || !selection.source.direct) {
      logClient("clipboard", "设备不支持局域网直传，等待用户选择主控中转", context.session?.name || "");
      finishPaste(context, job, "设备不支持局域网直传。请先点「复制到主控」中转，会占用主控磁盘");
      renderFileFeedback(context, selection);
      return;
    }
    forgetSelection();
    job.direct = selection;
    logClient("clipboard", `开始局域网直传 source=${selection.sourceName} target=${context.session?.name || ""}`, context.session?.name || "");
    confirmingDirect = context;
    selection.source.directTarget = context;
  }

  if (!selection && !job.direct && previousRemote && previousRemote !== context &&
      previousRemote.ready && previousRemote.anchorSupported && previousRemote.channel.readyState === "open" &&
      previousRemote.baselineSeq !== null && !previousRemote.leaveProbed &&
      (localSeq === null || localSeq === context.consumedLocalSeq || localSeq === previousRemote.localSeqAtLeave)) {
    const probeSource = previousRemote;
    const probed = await probeRemoteClipboard(probeSource, false);
    if (!currentPasteJob(context, job)) return;
    if (previousRemote !== probeSource || clipboard !== context) {
      finishPaste(context, job);
      return;
    }
    if (probed) {
      if (typeof probed.seq === "number" && probed.seq > 0) {
        previousRemote.baselineSeq = probed.seq;
      }
      previousRemote.leaveProbed = true;
    }
    if (probed?.error) {
      logClient("clipboard", `粘贴前探测来源剪贴板失败: ${probed.error}`, previousRemote.session?.name || "", "warn");
    }
    if (probed && !probed.unchanged && !probed.error) {
      invalidSelection = null;
      if (desktopKey && context.direct && context.session?.id && previousRemote.direct && previousRemote.session?.id &&
          typeof probed.fileBatch === "string" && probed.fileBatch && Number.isSafeInteger(probed.fileCount) && probed.fileCount > 0) {
        const directSel = {
          source: previousRemote,
          sourceSession: previousRemote.session.id,
          sourceInvite: previousRemote.session.invite,
          sourceName: previousRemote.session.name || "来源电脑",
          fileBatch: probed.fileBatch,
          count: probed.fileCount,
          folders: probed.folders,
          name: probed.name,
          seqPromise: Promise.resolve(localSeq),
        };
        job.direct = directSel;
        logClient("clipboard", `检测到右键/剪贴板变化，开始局域网直传 source=${directSel.sourceName} target=${context.session?.name || ""}`, context.session?.name || "");
        confirmingDirect = context;
        previousRemote.directTarget = context;
      } else if (desktopKey && context.imagesSupported && context.session?.id && previousRemote.session?.id &&
          typeof probed.imageId === "string" && probed.imageId) {
        job.probedImage = {
          sourceInvite: previousRemote.session.invite,
          sourceSession: previousRemote.session.id,
          sourceImageId: probed.imageId,
        };
        logClient("clipboard", `检测到来源剪贴板新截图，直接转发粘贴 bytes=${probed.imageBytes || 0}`, context.session?.name || "");
      } else if (typeof probed.text === "string" && probed.text) {
        if (hasNativeBridge()) {
          const written = await writeNativeCopy(localSeq, probed.text).catch(() => null);
          if (!written || written.skipped) {
            finishPaste(context, job, "剪贴板发生变化，请重新粘贴");
            return;
          }
          const afterSeq = written.seq;
          if (previousRemote !== probeSource || clipboard !== context || !currentPasteJob(context, job)) {
            finishPaste(context, job);
            return;
          }
          if (afterSeq !== null) {
            previousRemote.consumedLocalSeq = afterSeq;
            previousRemote.anchoredLocalSeq = afterSeq;
            job.localSeq = afterSeq;
          }
        }
        job.probedText = probed.text;
      }
    }
  }

  const sameSource = selection?.source === context && localSeq === await selection.seqPromise;
  if (!currentPasteJob(context, job)) return;
  if (sameSource || (!job.direct && !job.probedText && !job.probedImage && localSeq !== null && localSeq === context.consumedLocalSeq)) {
    // Nothing new was copied on the controller PC: perform native remote Ctrl+V directly.
    consumeLocalPaste(context, localSeq);
    job.reading = false;
    if (typeof onRemotePasteFallback === "function") {
      onRemotePasteFallback(context.channel);
    }
    finishPaste(context, job, "");
    return;
  }

  const automatic = typeof job.probedText === "string" || Boolean(job.probedImage);
  const protect = !job.direct && needsTargetCheck(context, localSeq, automatic, incomingCopy);
  const anchor = automatic ? context.focusAnchor
    : (context.anchorSupported && (protect || localSeq === null || localSeq === context.anchoredLocalSeq)
      ? (context.anchorId || context.focusAnchor)
      : "");

  if (protect) {
    // Compare only sequence numbers. Do not fetch dictation from the target.
    const expected = context.pasteBaselineSeq;
    const latest = await probeRemoteClipboard(context, true);
    if (!currentPasteJob(context, job)) return;
    if (context !== clipboard || !context.captured || job.targetChanged) {
      finishPaste(context, job, "已切换粘贴位置，请重新粘贴");
      return;
    }
    if (!anchor || preferTarget(expected, latest)) {
      if (!onRemotePasteFallback?.(context.channel)) {
        finishPaste(context, job, "无法确认对方剪贴板，请重新粘贴", true);
        return;
      }
      consumeLocalPaste(context, job.localSeq);
      finishPaste(context, job);
      return;
    }
  }

  const request = { type: "clipboard-paste", id: job.id };
  if (anchor) {
    request.anchor = anchor;
  }

  if (job.direct) {
    clearTimeout(job.timer);
    job.transfer = new AbortController();
    job.reading = false;
    const { sourceInvite, sourceSession, fileBatch, count } = job.direct;
    try {
      // The final paste-files carries the target snapshot. A preflight
      // check-anchor could inject Ctrl+V before the user chooses a speed.
      if (!await confirmTransfer(context, job, job.direct, localSeq)) return;
      confirmingDirect = null;
      updateFileProgress(context, job, { name: job.direct.name, total: count, folders: job.direct.folders, scanning: true });
      const response = await fetch("/api/host/clipboard/direct-files", {
        method: "POST",
        signal: job.transfer.signal,
        headers: fileTransferHeaders(),
        body: JSON.stringify({
          invite: context.session.invite, session: context.session.id, sourceInvite, sourceSession,
          fileBatch, expectedCount: count, fullSpeed: job.fullSpeed,
        }),
      });
      await prepareFilePaste(context, job, request, response);
    } catch (error) {
      finishPaste(context, job, error?.message || "局域网直传失败", true);
      return;
    }
  } else if ((job.probedImage || (snapshot?.kind !== "text" && typeof job.probedText !== "string" && desktopKey && context.session?.id && context.imagesSupported && await localHasImage()))) {
    if (!currentPasteJob(context, job)) return;
    if (anchor) {
      const checkResult = await checkRemoteAnchor(context, job, anchor);
      if (!currentPasteJob(context, job)) return;
      if (!checkResult || checkResult.error) {
        finishPaste(context, job, checkResult?.error || "跨设备粘贴截图失败，请重试", true);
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
    clearTimeout(job.timer);
    job.timer = setTimeout(() => finishPaste(context, job, "跨设备粘贴截图超时，请重试", true), 25000);
    job.transfer = new AbortController();
    job.reading = false;
    try {
      const resp = await fetch("/api/host/clipboard/paste-image", {
        method: "POST",
        signal: job.transfer.signal,
        headers: {
          "Content-Type": "application/json",
          "X-LanRemote-Desktop": desktopKey,
        },
        body: JSON.stringify(job.probedImage ? {
          invite: context.session.invite,
          session: context.session.id,
          ...job.probedImage,
        } : {
          invite: context.session.invite,
          session: context.session.id,
          expectedSeq: Number(localSeq) || 0,
        }),
      });
      const payload = await resp.json();
      if (!currentPasteJob(context, job)) return;
      if (!resp.ok || payload?.error) {
        throw new Error(payload?.error || "跨设备粘贴截图失败，请重试");
      }
      if (payload?.empty) {
        job.transfer = null;
        job.reading = true;
      } else {
        job.kind = "paste-image";
        request.type = "clipboard-paste-image";
        request.imageId = payload.imageId;
        if (job.targetChanged) request.clipboardOnly = true;
        logClient("clipboard", `已上传待粘贴截图 bytes=${payload.bytes || 0}`, context.session?.name || "");
      }
    } catch (error) {
      if (!currentPasteJob(context, job)) return;
      const detail = error instanceof Error ? error.message : String(error || "");
      logClient("clipboard", `paste-image exception: ${detail}`, context.session?.name || "", "warn");
      finishPaste(context, job, detail || "跨设备粘贴截图失败，请重试", true);
      return;
    }
  }

  if (!currentPasteJob(context, job)) return;
  if (job.kind !== "paste-files" && job.kind !== "paste-image" && !job.direct && snapshot?.kind !== "text" && typeof job.probedText !== "string" && desktopKey && context.session?.id && await localHasFiles(context.filesSupported)) {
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
        await prepareFilePaste(context, job, request, fileRes);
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

  if (!currentPasteJob(context, job)) return;
  if (job.kind !== "paste-files" && job.kind !== "paste-image") {
    clearTimeout(job.timer);
    job.timer = setTimeout(() => finishPaste(context, job, "剪贴板操作超时，请重试", true), 6000);
    try {
      // Never replace the user's original choice with text that appeared
      // while we were resolving a file/image or waiting for the peer.
      request.text = job.probedText ?? (snapshot ? snapshot.text || "" : await readLocal());
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error || "unknown");
      const low = detail.toLowerCase();
      const permanentLocalErr = low.includes("60 kib") || low.includes("4 mib") || low.includes("exceeds") || low.includes("invalid unicode");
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
        finishPaste(context, job, "已在对方电脑粘贴（跨设备仅同步文本、截图与文件）");
        return;
      }
      finishPaste(context, job, "本机剪贴板没有可粘贴的文本、截图或文件", true);
      return;
    }
    job.localText = request.text;
  }

  if (!currentPasteJob(context, job)) {
    return;
  }
  if (typeof request.text === "string" && (context !== clipboard || !context.captured || job.targetChanged)) {
    finishPaste(context, job, "已切换粘贴位置，请重新粘贴");
    return;
  }
  const encoded = request.text?.length > sizeLimit ? null : JSON.stringify(request);
  if (!encoded || encoder.encode(encoded).length > sizeLimit) {
    if (job.kind === "paste-files" || job.kind === "paste-image") {
      finishPaste(context, job, "对方版本无法接收此剪贴板内容，请更新后重试", true);
      return;
    }
    const textBytes = encoder.encode(request.text || "").byteLength;
    if (textBytes <= maxTextLimit) {
      try {
        sendChunkedPaste(context.channel, request);
        job.reading = false;
        job.posted = true;
      } catch (error) {
        finishPaste(context, job, error instanceof RangeError ? error.message : "无法发送剪贴板请求，请重新连接", true);
      }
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
    finishPaste(context, job, "文本太长，单次剪贴板传输上限为 4 MiB", true);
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
