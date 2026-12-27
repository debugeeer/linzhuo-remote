import { fileProgress, sendFileQueue } from "./files.js";

const download = document.querySelector("#file-download");
const downloadName = document.querySelector("#file-download-name");
const shareSlot = document.querySelector("#target-file-slot");
const shareButton = document.querySelector("#target-file-send");
const shareInput = document.querySelector("#target-file-input");
const shareFeedback = document.querySelector("#target-file-feedback");
const shareStatus = document.querySelector("#target-file-status");
const shareCancel = document.querySelector("#target-file-cancel");
const receiveFeedback = document.querySelector("#file-receive-feedback");
const receiveStatus = document.querySelector("#file-receive-status");
const receiveCancel = document.querySelector("#file-receive-cancel");

let inbox = null;
let downloadFrame = null;
let sharingKey = "";
let shareSession = "";
let selectedSession = "";
let sharing = null;
let shareTimer = 0;
let receiveTimer = 0;

function inboxReady(context) {
  return context && inbox === context && context.ready && context.supported && context.session.id;
}

function renderInbox() {
  const file = inboxReady(inbox) && inbox.file;
  const wasHidden = download.hidden;
  download.hidden = !file;
  downloadName.textContent = file ? (inbox.count > 1 ? "待收 " + inbox.count + " 个 · " : "") + file.name : "";
  download.title = file ? "下载 " + file.name + (inbox.stream ? " 到 Downloads/Linzhuo" : "") : "";
  download.disabled = Boolean(file && inbox.downloading === file.id);
  const hotzone = document.querySelector("#hud-hotzone");
  if (hotzone) {
    if (file) {
      hotzone.dataset.hasFile = "true";
    } else {
      delete hotzone.dataset.hasFile;
    }
  }
  if (wasHidden && file) {
    window.dispatchEvent(new CustomEvent("linzhuo:hud-reveal"));
  }
}

function haltPolling(context) {
  clearTimeout(context?.timer);
  context?.reader?.abort();
  if (context) {
    context.receiving?.abort();
    context.reader = null;
    context.file = null;
    context.dirty = false;
  }
}

export function attachInbox(session, desktopKey) {
  haltPolling(inbox);
  inbox = session ? { session, desktopKey, ready: false, supported: false } : null;
  receiveMessage();
  renderInbox();
}

export function updateInbox(session, options) {
  if (inbox?.session !== session) {
    return;
  }
  const wasReady = inboxReady(inbox);
  Object.assign(inbox, options);
  inbox.stream = Boolean(inbox.desktopKey && session.fileStream);
  if (!inboxReady(inbox)) {
    haltPolling(inbox);
  } else if (!wasReady) {
    void poll(inbox);
  }
  renderInbox();
}

export function fileInboxChanged(session) {
  if (!inboxReady(inbox) || inbox.session !== session || !session.fileInboxEvents) return;
  const context = inbox;
  if (context.reader) {
    context.dirty = true;
  } else {
    clearTimeout(context.timer);
    context.timer = setTimeout(() => void poll(context), 160);
  }
}

async function poll(context) {
  if (!inboxReady(context) || context.reader) {
    return;
  }
  const reader = new AbortController();
  const timeout = setTimeout(() => reader.abort(), 5000);
  context.reader = reader;
  let received = false;
  try {
    const response = await fetch("/api/files/inbox", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ invite: context.session.invite, session: context.session.id, stream: context.session.fileStream === true }),
      signal: reader.signal,
    });
    if (response.ok) {
      const { file, count } = await response.json();
      if (inboxReady(context) && context.reader === reader) {
        received = true;
        context.count = Number(count) || 0;
        context.file = typeof file?.id === "string" && typeof file?.name === "string" ? file : null;
        renderInbox();
      }
    } else if (response.status === 403 || response.status === 401) {
      updateInbox(context.session, { supported: false });
    }
  } catch {
    // A later poll can recover from a temporary network interruption.
  } finally {
    clearTimeout(timeout);
    if (context.reader === reader) {
      context.reader = null;
      if (inboxReady(context) && (context.dirty || !received || !context.session.fileInboxEvents)) {
        context.delay = context.dirty || context.file ? 1300 : Math.min(15000, (context.delay || 650) * 2);
        const delay = context.dirty ? 160 : context.delay;
        context.dirty = false;
        context.timer = setTimeout(() => void poll(context), delay);
      }
    }
  }
}

function receiveMessage(message = "", failed = false, busy = false) {
  if (!receiveFeedback) return;
  clearTimeout(receiveTimer);
  receiveFeedback.hidden = !message;
  receiveFeedback.dataset.error = String(failed);
  receiveStatus.textContent = message;
  receiveCancel.hidden = !busy;
  if (message && !busy) receiveTimer = setTimeout(() => receiveMessage(), 7000);
}

async function receiveStream(context, file) {
  const task = new AbortController();
  context.downloading = file.id;
  context.receiving = task;
  renderInbox();
  const started = performance.now();
  receiveMessage("正在接收 " + file.name, false, true);
  try {
    const response = await fetch("/api/host/files/receive", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-LanRemote-Desktop": context.desktopKey },
      body: JSON.stringify({
        invite: context.session.invite, session: context.session.id,
        id: file.id, name: file.name, size: file.size,
      }),
      signal: task.signal,
    });
    if (!response.ok) throw new Error((await response.json()).error || "无法开始接收文件");
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let rest = "";
    while (true) {
      const { done, value } = await reader.read();
      if (done) throw new Error("接收中断，请核对下载目录后重试");
      if (inbox !== context || task.signal.aborted) return;
      const lines = (rest + decoder.decode(value, { stream: true })).split("\n");
      rest = lines.pop();
      for (const line of lines) {
        if (!line.trim()) continue;
        const p = JSON.parse(line);
        if (p.error) throw new Error(p.error);
        if (p.saved) {
          receiveMessage("已保存到 Downloads/Linzhuo/" + p.saved + (p.unconfirmed ? "，对方尚未确认，请勿重复下载" : ""));
          return;
        }
        const prefix = p.retries ? "续传 " : "正在接收 ";
        receiveMessage(prefix + file.name + " · " + fileProgress(p.bytes, p.size, started), false, true);
      }
    }
  } catch (error) {
    if (inbox === context) receiveMessage(task.signal.aborted ? "已取消接收" : error.message, !task.signal.aborted);
  } finally {
    context.downloading = "";
    context.receiving = null;
    if (inbox === context) {
      renderInbox();
      fileInboxChanged(context.session);
    }
  }
}

function requestDownload() {
  const context = inbox;
  const file = context?.file;
  if (!inboxReady(context) || !file || context.downloading === file.id) {
    return;
  }
  if (context.stream) {
    if (!context.receiving) void receiveStream(context, file);
    return;
  }
  if (!downloadFrame) {
    downloadFrame = document.createElement("iframe");
    downloadFrame.name = "lanremote-download";
    downloadFrame.title = "远程文件下载";
    downloadFrame.hidden = true;
    document.body.append(downloadFrame);
  }
  const form = document.createElement("form");
  form.method = "POST";
  form.action = "/api/files/download";
  form.target = downloadFrame.name;
  form.hidden = true;
  for (const [name, value] of Object.entries({
    invite: context.session.invite,
    session: context.session.id,
    id: file.id,
    ...(context.session.fileStream ? { stream: "1", name: file.name, size: String(file.size) } : {}),
  })) {
    const field = document.createElement("input");
    field.type = "hidden";
    field.name = name;
    field.value = value;
    form.append(field);
  }
  document.body.append(form);
  form.submit();
  setTimeout(() => form.remove(), 0);
  context.downloading = file.id;
  renderInbox();
  setTimeout(() => {
    if (inbox === context && context.downloading === file.id) {
      context.downloading = "";
      renderInbox();
    }
  }, 3000);
}

function shareMessage(message = "", failed = false, busy = false) {
  clearTimeout(shareTimer);
  shareFeedback.hidden = !message;
  shareFeedback.dataset.error = String(failed);
  shareStatus.textContent = message;
  shareCancel.hidden = !busy;
  if (message && !busy) {
    shareTimer = setTimeout(() => shareMessage(), 6500);
  }
}

export function updateTargetShare(status, key) {
  const session = status.state === "connected" ? status.fileShareSession || "" : "";
  if (session !== shareSession) {
    sharing?.abort();
    selectedSession = "";
  }
  shareSession = session;
  sharingKey = session ? key : "";
  shareSlot.hidden = !sharingKey;
  if (!sharingKey && sharing) {
    sharing.abort();
  }
}

async function offerFiles(list) {
  if (!sharingKey || sharing || shareSession !== selectedSession) return;
  const task = new AbortController();
  sharing = task;
  shareButton.disabled = true;
  try {
    await sendFileQueue(list, "/api/host/files/share", {
      "X-LanRemote-Desktop": sharingKey,
      "X-LanRemote-Session": shareSession,
    }, task.signal, (message) => shareMessage(message, false, true), true);
    shareMessage("主控端可以依次下载 " + list.length + " 个文件");
  } catch (error) {
    shareMessage(task.signal.aborted ? "已取消剩余队列" : error.message, !task.signal.aborted);
  } finally {
    sharing = null;
    shareButton.disabled = false;
  }
}

download.addEventListener("click", requestDownload);
receiveCancel?.addEventListener("click", () => inbox?.receiving?.abort());
shareButton.addEventListener("click", () => {
  selectedSession = shareSession;
  shareInput.click();
});
shareInput.addEventListener("change", () => {
  const list = Array.from(shareInput.files || []);
  shareInput.value = "";
  if (list.length) void offerFiles(list);
});
shareCancel.addEventListener("click", () => sharing?.abort());
