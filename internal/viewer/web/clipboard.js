import { randomUUID } from "./compat.js";
import { desktopKey } from "./host.js";
import { clipboardModifierMatches, viewerPlatform } from "./keymap.js";
import { logClient } from "./logs.js";

const feedback = document.querySelector("#clipboard-feedback");
const fileFeedback = document.querySelector("#clipboard-file-feedback");
const fileFeedbackText = document.querySelector("#clipboard-file-feedback-text");
const fileFeedbackClose = document.querySelector("#clipboard-file-feedback-close");
const fileEventType = "application/x-ndjson";
const sizeLimit = 60 * 1024;
const maxTextLimit = 4 * 1024 * 1024;
const chunkChars = 16 * 1024;
const encoder = new TextEncoder();

const contexts = new WeakMap();
const activeContexts = new Set();
let clipboard = null;
let latestRemoteCopy = null;
let fileFeedbackDismissed = false;
let fileNotice = "";
let fileNoticeFailed = false;
let messageTimer = 0;
let fileMessageTimer = 0;
let snapshotCounter = 0;

if (fileFeedbackClose) {
  fileFeedbackClose.addEventListener("click", (event) => {
    event.preventDefault();
    event.stopPropagation();
    dismissFileFeedback();
  });
}

function dismissFileFeedback() {
  clearTimeout(fileMessageTimer);
  fileFeedbackDismissed = true;
  fileNotice = "";
  fileNoticeFailed = false;
  if (fileFeedback) {
    fileFeedback.hidden = true;
    delete fileFeedback.dataset.error;
  }
}

function hasNativeBridge() {
  return Boolean(desktopKey && typeof window.lanremoteClipboard === "function");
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

function activeFileProgressLines() {
  const lines = [];
  for (const ctx of activeContexts) {
    if (ctx.pasteJob?.fileStatus) lines.push(ctx.pasteJob.fileStatus);
    if (ctx.copyJob?.fileStatus) lines.push(ctx.copyJob.fileStatus);
  }
  return lines;
}

function setFileFeedbackContent(text) {
  if (fileFeedbackText) {
    if (fileFeedbackText.textContent !== text) {
      fileFeedbackText.textContent = text;
    }
  } else if (fileFeedback && fileFeedback.textContent !== text) {
    fileFeedback.textContent = text;
  }
}

function renderFileFeedback(context, message = "", failed = false) {
  if (!fileFeedback) {
    return;
  }
  if (!clipboard) {
    clearTimeout(fileMessageTimer);
    fileFeedback.hidden = true;
    return;
  }
  clearTimeout(fileMessageTimer);
  if (message) {
    fileFeedbackDismissed = false;
    fileNotice = message;
    fileNoticeFailed = failed;
  }
  const progress = activeFileProgressLines();
  if (progress.length) {
    fileNotice = "";
    fileNoticeFailed = false;
  }
  if (fileFeedbackDismissed && !message) {
    fileFeedback.hidden = true;
    return;
  }
  const text = progress.length ? progress.join("\n") : fileNotice;
  setFileFeedbackContent(text);
  fileFeedback.dataset.error = String(!progress.length && fileNoticeFailed);
  fileFeedback.hidden = !text;
  if (fileNotice && !progress.length) {
    fileMessageTimer = setTimeout(() => {
      fileNotice = "";
      fileNoticeFailed = false;
      renderFileFeedback(clipboard);
    }, fileNoticeFailed ? 10000 : 5000);
  }
}

function updateFileProgress(context, job, label, { completed, total } = {}) {
  fileFeedbackDismissed = false;
  job.fileStatus = Number.isSafeInteger(completed) && Number.isSafeInteger(total) && total > 0
    ? `${label} ${completed}/${total} 个文件`
    : `${label}…`;
  renderFileFeedback(context);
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

async function localHasFiles() {
  if (!hasNativeBridge()) {
    return false;
  }
  try {
    const raw = await window.lanremoteClipboard("has-files", "", desktopKey);
    return raw === "1" || raw === true;
  } catch {
    // Older desktop shells without "has-files" fall back to the HTTP probe.
    return true;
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

function finishPaste(context, job, message = "", failed = false) {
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
  if (job.fileStatus) {
    renderFileFeedback(context, message, failed);
  } else if (clipboard === context) {
    showMessage(message, failed);
  }
}

function resolveCopyJobDone(job) {
  if (job?.resolveDone) {
    const resolve = job.resolveDone;
    job.resolveDone = null;
    resolve();
  }
  if (latestRemoteCopy?.job === job) {
    latestRemoteCopy = null;
  }
}

function finishCopy(context, job, message = "", failed = false) {
  if (!currentCopyJob(context, job)) {
    resolveCopyJobDone(job);
    return;
  }
  clearTimeout(job.timer);
  job.transfer?.abort();
  context.copyJob = null;
  resolveCopyJobDone(job);
  if (job.fileStatus) {
    renderFileFeedback(context, message, failed);
  } else if (message || failed) {
    if (clipboard === context) {
      showMessage(message, failed);
    } else if (failed) {
      renderFileFeedback(context, message, true);
    }
  }
}

function cancelCopyJob(context) {
  const job = context?.copyJob;
  if (!job) {
    return;
  }
  clearTimeout(job.timer);
  job.transfer?.abort();
  context.copyJob = null;
  resolveCopyJobDone(job);
  if (job.fileStatus) {
    renderFileFeedback(context);
  }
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
    if (typeof message.error === "string" && message.error) {
      finishPaste(context, pasteJob, message.error, true);
      return;
    }
    consumeLocalPaste(context, pasteJob.localSeq, pasteJob.localText);
    if (message.usedRemote === true) {
      finishPaste(context, pasteJob, "");
    } else {
      const dstName = context.session?.name || "对方电脑";
      finishPaste(context, pasteJob, pasteJob.fileCount ? `已粘贴 ${pasteJob.fileCount} 项到 ${dstName}` : `已粘贴到 ${dstName}`);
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
    if (message.unchanged === true) {
      finishCopy(context, copyJob, "");
    } else if (typeof message.error === "string" && message.error) {
      finishCopy(context, copyJob, message.error, true);
    } else if (desktopKey && context.session?.id && typeof message.fileBatch === "string" && message.fileBatch) {
      void pullRemoteFiles(context, copyJob, { fileBatch: message.fileBatch }, message.fileCount);
    } else if (desktopKey && context.session?.id && Array.isArray(message.files) && message.files.length > 0) {
      void pullRemoteFiles(context, copyJob, { files: message.files }, message.files.length);
    } else if (typeof message.text === "string" && message.text) {
      void writeLocal(context, copyJob, message.text);
    } else if (typeof message.text === "string") {
      finishCopy(context, copyJob, "已在对方电脑复制（图片等非文本保留在对方剪贴板）");
    } else {
      finishCopy(context, copyJob, "");
    }
  }
}

async function pullRemoteFiles(context, job, fileReference, count) {
  clearTimeout(job.timer);
  job.transfer = new AbortController();
  const srcName = context.session?.name || "远端";
  const label = `正在从 ${srcName} 下载`;
  updateFileProgress(context, job, label, { completed: 0, total: count });
  try {
    const expectedSeqStr = await job.localSeqAtStartPromise;
    if (!currentCopyJob(context, job)) {
      return;
    }
    const expectedSeq = expectedSeqStr ? Number(expectedSeqStr) : 0;
    const response = await fetch("/api/host/clipboard/pull-files", {
      method: "POST",
      signal: job.transfer.signal,
      headers: fileTransferHeaders(),
      body: JSON.stringify({
        invite: context.session.invite,
        session: context.session.id,
        ...fileReference,
        expectedSeq: Number.isFinite(expectedSeq) && expectedSeq > 0 ? expectedSeq : 0,
      }),
    });
    const result = await readFileResponse(response, (event) => {
      if (currentCopyJob(context, job)) updateFileProgress(context, job, label, event);
    });
    if (!currentCopyJob(context, job)) {
      return;
    }
    if (!response.ok || result?.error) {
      throw new Error(result?.error || "拉取远端剪贴板文件失败");
    }
    if (result?.skipped) {
      finishCopy(context, job, "");
      return;
    }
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
    const srcName = context.session?.name || "远端";
    finishCopy(context, job, `已从 ${srcName} 复制 ${result.count || count} 项到本机剪贴板，按 ${viewerPlatform() === "darwin" ? "Cmd+V" : "Ctrl+V"} 即可粘贴`);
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
    if (hasNativeBridge()) {
      await window.lanremoteClipboard("write", text, desktopKey);
      const afterSeq = await readLocalSeq();
      if (afterSeq !== null) {
        context.consumedLocalSeq = afterSeq;
        context.anchoredLocalSeq = afterSeq;
        context.hasPendingLocalPaste = false;
        context.anchorId = "";
      }
    } else {
      await navigator.clipboard.writeText(text);
      context.consumedLocalText = text;
      context.hasPendingLocalPaste = false;
      context.anchorId = "";
    }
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
      anchorSupported: false,
      hostOS: "",
      ready: false,
      captured: false,
      pasteJob: null,
      copyJob: null,
      consumedLocalSeq: null,
      anchoredLocalSeq: null,
      anchorId: "",
      consumedLocalText: null,
      needsLocalCheck: true,
      hasPendingLocalPaste: false,
      localCheckPromise: null,
      localCheckToken: 0,
    };
    contexts.set(channel, ctx);
    activeContexts.add(ctx);
  } else {
    ctx.session = session || ctx.session;
    ctx.needsLocalCheck = true;
    activeContexts.add(ctx);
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
    activeContexts.delete(ctx);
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
    cancelCopyJob(ctx);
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
    ctx.anchorSupported = message.clipboardAnchor === true;
    ctx.hostOS = typeof message.hostOS === "string" ? message.hostOS : "";
    if (ctx === clipboard && ctx.captured && ctx.supported && ctx.ready && ctx.needsLocalCheck) {
      clipboardFocusGained();
    }
  } else if (message.type === "clipboard-result" && encoder.encode(encoded).byteLength <= sizeLimit) {
    receiveResult(ctx, message);
  } else if (message.type === "clipboard-result-chunk" && typeof message.id === "string") {
    receiveResultChunk(ctx, message);
  }
}

function receiveResultChunk(ctx, chunk) {
  const { id, seq, total, data } = chunk;
  if (!Number.isInteger(seq) || !Number.isInteger(total) || total <= 0 || seq < 0 || seq >= total || typeof data !== "string") {
    return;
  }
  if (seq === 0) {
    ctx.resultChunk = { id, total, next: 0, parts: [] };
  }
  const asm = ctx.resultChunk;
  if (!asm || asm.id !== id || asm.total !== total || asm.next !== seq) {
    ctx.resultChunk = null;
    return;
  }
  asm.parts.push(data);
  asm.next += 1;
  if (asm.next === asm.total) {
    const text = asm.parts.join("");
    ctx.resultChunk = null;
    receiveResult(ctx, { type: "clipboard-result", id, text });
  }
}

function sendChunkedPaste(channel, request) {
  const text = request.text || "";
  const total = Math.max(1, Math.ceil(text.length / chunkChars));
  for (let i = 0; i < total; i += 1) {
    const slice = text.slice(i * chunkChars, (i + 1) * chunkChars);
    const frame = {
      type: "clipboard-paste-chunk",
      id: request.id,
      seq: i,
      total,
      data: slice,
    };
    if (i === 0 && request.anchor) {
      frame.anchor = request.anchor;
    }
    channel.send(JSON.stringify(frame));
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
    if (!clipboard.needsLocalCheck && !clipboard.hasPendingLocalPaste && !clipboard.pasteJob) {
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
  const encoded = JSON.stringify(request);
  const needsChunk = encoder.encode(encoded).byteLength > sizeLimit;
  if (needsChunk && encoder.encode(text || "").byteLength > maxTextLimit) {
    throw new Error("单次文字上限为 4 MiB。");
  }
  const job = { id, posted: false, localText: null, localSeq: null };
  context.pasteJob = job;
  try {
    if (needsChunk) {
      sendChunkedPaste(context.channel, request);
    } else {
      context.channel.send(encoded);
    }
    job.posted = true;
    job.timer = setTimeout(() => finishPaste(context, job, "粘贴文字超时，请重试", true), 6000);
  } catch {
    finishPaste(context, job);
    throw new Error("发送失败，请重新连接电脑。");
  }
}

function performCopy(context) {
  // Any Ctrl+C inside the remote PC supersedes an unconsumed local copy from the controller.
  context.hasPendingLocalPaste = false;
  context.needsLocalCheck = false;
  context.anchorId = "";
  context.localCheckToken++;

  cancelCopyJob(context);
  let resolveDone = null;
  const donePromise = new Promise((resolve) => { resolveDone = resolve; });
  const job = {
    id: randomUUID(),
    kind: "copy",
    posted: false,
    localSeqAtStartPromise: null,
    donePromise,
    resolveDone,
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
  latestRemoteCopy = { context, job };
  const batchCopy = context.fileBatches && desktopKey && context.session?.id;
  job.timer = setTimeout(() => finishCopy(context, job, batchCopy ? "读取远端文件列表超时，请重试" : "", batchCopy), batchCopy ? 20000 : 6000);

  try {
    context.channel.send(JSON.stringify({
      type: "clipboard-copy", id: job.id,
      ...(batchCopy ? { fileBatches: true } : {}),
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

  if (latestRemoteCopy && latestRemoteCopy.context !== context && latestRemoteCopy.context.copyJob === latestRemoteCopy.job) {
    const srcName = latestRemoteCopy.context.session?.name || "远端";
    clearTimeout(job.timer);
    job.fileStatus = `正在等待从 ${srcName} 拉取文件…`;
    renderFileFeedback(context);
    await latestRemoteCopy.job.donePromise;
    if (!currentPasteJob(context, job)) {
      return;
    }
    job.fileStatus = "";
    renderFileFeedback(context);
    job.timer = setTimeout(() => finishPaste(context, job, "剪贴板操作超时，请重试", true), 6000);
  }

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

  if (desktopKey && context.filesSupported && context.session?.id && await localHasFiles()) {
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
    clearTimeout(job.timer);
    job.transfer = new AbortController();
    const dstName = context.session?.name || "远端";
    const label = `正在上传到 ${dstName}`;
    updateFileProgress(context, job, label);
    try {
      const fileRes = await fetch("/api/host/clipboard/paste-files", {
        method: "POST",
        signal: job.transfer.signal,
        headers: fileTransferHeaders(),
        body: JSON.stringify({
          invite: context.session.invite,
          session: context.session.id,
          ...(context.fileBatches ? { useBatch: true } : {}),
        }),
      });
      const filePayload = await readFileResponse(fileRes, (event) => {
        if (currentPasteJob(context, job)) updateFileProgress(context, job, label, event);
      });
      if (!currentPasteJob(context, job)) {
        return;
      }
      if (!fileRes.ok || filePayload?.error) {
        logClient("clipboard", `paste-files failed status=${fileRes.status} err=${filePayload?.error || ""}`, context.session?.name || "", "warn");
        if (fileRes.status === 400) {
          // Unsupported content should not block subsequent remote-internal pastes.
          consumeLocalPaste(context, localSeq);
        }
        finishPaste(context, job, filePayload?.error || "跨设备粘贴文件失败", true);
        return;
      }
      if (filePayload?.empty) {
        job.fileStatus = "";
        renderFileFeedback(context);
      } else {
        if (typeof filePayload?.batch === "string" && filePayload.batch) {
          request.fileBatch = filePayload.batch;
        } else if (Array.isArray(filePayload?.files) && filePayload.files.length > 0) {
          request.files = filePayload.files;
        } else {
          throw new Error("文件传输未完成，请重试");
        }
        job.kind = "paste-files";
        job.fileCount = filePayload.count || request.files?.length;
        request.type = "clipboard-paste-files";
        if (request.fileBatch) request.fileCount = job.fileCount;
        const dstName = context.session?.name || "远端";
        job.fileStatus = `正在写入 ${dstName} 剪贴板…`;
        renderFileFeedback(context);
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
  const encodedBytes = encoder.encode(encoded).byteLength;
  if (encodedBytes > sizeLimit) {
    if (job.kind === "paste-files") {
      finishPaste(context, job, "对方版本无法接收这批文件，请更新后重试", true);
      return;
    }
    const textBytes = encoder.encode(request.text || "").byteLength;
    if (textBytes <= maxTextLimit) {
      try {
        sendChunkedPaste(context.channel, request);
        job.reading = false;
        job.posted = true;
      } catch {
        finishPaste(context, job, "无法发送剪贴板请求，请重新连接", true);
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
