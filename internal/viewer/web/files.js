import { encodeRelPathHeader, MAX_DROP_FILES } from "./drag-drop.js";

const slot = document.querySelector("#file-slot");
const sendButton = document.querySelector("#file-send");
const input = document.querySelector("#file-input");
const feedback = document.querySelector("#file-feedback");
const status = document.querySelector("#file-status");
const cancelButton = document.querySelector("#file-cancel");
const legacyLimit = 512 * 1024 * 1024;

let files = null;
let selectedSession;
let statusTimer = 0;

function show(message = "", failed = false, busy = false) {
  if (!feedback) return;
  clearTimeout(statusTimer);
  feedback.hidden = !message;
  feedback.dataset.error = String(failed);
  status.textContent = message;
  cancelButton.hidden = !busy;
  if (message && !busy) statusTimer = setTimeout(() => show(), 7000);
}

function refresh() {
  if (slot) slot.hidden = !files?.supported || !files.ready;
  if (sendButton) {
    sendButton.disabled = Boolean(files?.transfer);
    sendButton.title = files?.session.serviceMode
      ? "无人值守服务使用系统账户的下载目录，普通用户可能无权访问。建议用剪贴板复制粘贴文件"
      : "发送到对方的下载文件夹";
  }
}

export function attachFiles(session) {
  const previous = files?.transfer;
  files = session ? { session, ready: false, supported: false, transfer: null } : null;
  previous?.abort();
  selectedSession = null;
  if (input) input.value = "";
  show();
  refresh();
}

export function updateFiles(session, options) {
  if (files?.session !== session) return;
  Object.assign(files, options);
  if (!files.ready || !files.supported) files.transfer?.abort();
  refresh();
}

export function fileProgress(loaded, total, started) {
  if (!total || loaded >= total) return "正在确认保存…";
  const seconds = (performance.now() - started) / 1000;
  const pct = Math.min(99, Math.floor(100 * loaded / total)) + "%";
  if (seconds < 0.8 || !loaded) return pct;
  const rate = loaded / seconds;
  const remaining = Math.ceil((total - loaded) / rate);
  const eta = remaining < 60 ? remaining + " 秒" : Math.ceil(remaining / 60) + " 分钟";
  const speed = rate >= 1048576 ? (rate / 1048576).toFixed(1) + " MiB/s" : Math.ceil(rate / 1024) + " KiB/s";
  return pct + " · " + speed + " · 约剩 " + eta;
}

// Keep the browser File objects in the active session. Each request sends a
// single stream so neither a batch nor a large file is buffered in JavaScript.
export async function sendFileQueue(list, path, headers, signal, update, staging = false) {
  const maxFiles = staging ? 16 : MAX_DROP_FILES;
  if (!list.length || list.length > maxFiles) {
    throw new Error(staging ? "每次请选择 1 至 16 个文件" : `每次最多发送 ${maxFiles} 个文件`);
  }
  for (const [index, entry] of list.entries()) {
    signal.throwIfAborted?.();
    if (signal.aborted) throw new Error("已取消");
    const file = entry?.file && typeof entry.file.size === "number" ? entry.file : entry;
    const name = typeof entry?.name === "string" && entry.name ? entry.name : file.name;
    const relPath = typeof entry?.relPath === "string" ? entry.relPath : "";
    const displayName = relPath || name;
    const label = (index + 1) + "/" + list.length + " " + displayName;
    const prefix = staging ? "正在准备 " : "正在发送 ";
    update(prefix + label);
    await new Promise((resolve, reject) => {
      const request = new XMLHttpRequest();
      const started = performance.now();
      const stop = () => request.abort();
      request.open("POST", path);
      request.responseType = "json";
      for (const [headerName, value] of Object.entries(headers)) request.setRequestHeader(headerName, value);
      request.setRequestHeader("X-LanRemote-Filename", encodeURIComponent(name));
      if (!staging && relPath && relPath.includes("/")) {
        request.setRequestHeader("X-LanRemote-RelPath", encodeRelPathHeader(relPath));
      }
      request.setRequestHeader("Content-Type", "application/octet-stream");
      request.upload.addEventListener("progress", (event) => {
        if (event.lengthComputable) update(prefix + label + " · " + fileProgress(event.loaded, event.total, started));
      });
      request.addEventListener("load", () => {
        const result = request.response;
        const saved = staging ? result?.file : result;
        if (request.status >= 200 && request.status < 300 && typeof saved?.name === "string") {
          resolve();
        } else {
          reject(new Error(label + " · " + (result?.error || "传输失败，请重试")));
        }
      });
      request.addEventListener("error", () => reject(new Error(label + " · 传输中断，请检查连接")));
      request.addEventListener("abort", () => reject(new Error("已取消剩余队列")));
      request.addEventListener("loadend", () => signal.removeEventListener("abort", stop));
      signal.addEventListener("abort", stop, { once: true });
      request.send(file);
    });
  }
}

function entryFile(entry) {
  return entry?.file && typeof entry.file.size === "number" ? entry.file : entry;
}

async function transfer(list, context, { folderCount = 0 } = {}) {
  if (!context?.ready || context !== files || !context.supported || context.transfer || !context.session.id) return false;
  const headers = {
    "X-LanRemote-Invite": context.session.invite,
    "X-LanRemote-Session": context.session.id,
  };
  if (context.session.fileStream) {
    headers["X-LanRemote-File-Stream"] = "1";
  } else if (list.some((item) => {
    const f = entryFile(item);
    return f.size > legacyLimit || !f.size;
  })) {
    show("旧版被控端仅支持不超过 512 MiB 的非空文件", true);
    return false;
  }
  const task = new AbortController();
  context.transfer = task;
  refresh();
  try {
    await sendFileQueue(list, "/api/files/upload", headers, task.signal, (text) => {
      if (files === context) show(text, false, true);
    });
    if (files === context) {
      const folder = context.session.serviceMode
        ? "系统账户的 Downloads/Linzhuo，访问可能需要管理员权限。建议用剪贴板复制粘贴"
        : "Downloads/Linzhuo";
      const summary = folderCount > 0
        ? `已发送 ${list.length} 个文件（含 ${folderCount} 个文件夹），保存到对方${folder}`
        : `已发送 ${list.length} 个文件，保存到对方${folder}`;
      show(summary);
    }
    return true;
  } catch (error) {
    if (files === context) show(task.signal.aborted ? "已取消剩余队列" : error.message, !task.signal.aborted);
    return false;
  } finally {
    context.transfer = null;
    refresh();
  }
}

export function isFileTransferBusy(session) {
  return Boolean(files && files.session === session && files.transfer);
}

export function sendDroppedFiles(session, list, options = {}) {
  if (!files || files.session !== session || !Array.isArray(list) || list.length === 0) {
    return Promise.resolve(false);
  }
  return transfer(list, files, options);
}

sendButton?.addEventListener("click", () => {
  selectedSession = files;
  input?.click();
});
input?.addEventListener("change", () => {
  const list = Array.from(input.files || []);
  input.value = "";
  if (list.length) void transfer(list, selectedSession);
});
cancelButton?.addEventListener("click", () => files?.transfer?.abort());
