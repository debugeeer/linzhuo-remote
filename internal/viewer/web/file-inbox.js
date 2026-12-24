import { fileSizeLimit, startRawUpload } from "./files.js";

const download = document.querySelector("#file-download");
const downloadName = document.querySelector("#file-download-name");
const shareSlot = document.querySelector("#target-file-slot");
const shareButton = document.querySelector("#target-file-send");
const shareInput = document.querySelector("#target-file-input");
const shareFeedback = document.querySelector("#target-file-feedback");
const shareStatus = document.querySelector("#target-file-status");
const shareCancel = document.querySelector("#target-file-cancel");

let inbox = null;
let downloadFrame = null;
let sharingKey = "";
let sharing = null;
let shareTimer = 0;

function inboxReady(context) {
  return context && inbox === context && context.ready && context.supported && context.session.id;
}

function renderInbox() {
  const file = inboxReady(inbox) && inbox.file;
  download.hidden = !file;
  downloadName.textContent = file ? file.name : "";
  download.title = file ? "下载 " + file.name : "";
  download.disabled = Boolean(file && inbox.downloading === file.id);
}

function haltPolling(context) {
  clearTimeout(context?.timer);
  context?.reader?.abort();
  if (context) {
    context.reader = null;
    context.file = null;
  }
}

export function attachInbox(session) {
  haltPolling(inbox);
  inbox = session ? { session, ready: false, supported: false } : null;
  renderInbox();
}

export function updateInbox(session, options) {
  if (inbox?.session !== session) {
    return;
  }
  const wasReady = inboxReady(inbox);
  Object.assign(inbox, options);
  if (!inboxReady(inbox)) {
    haltPolling(inbox);
  } else if (!wasReady) {
    void poll(inbox);
  }
  renderInbox();
}

async function poll(context) {
  if (!inboxReady(context) || context.reader) {
    return;
  }
  const reader = new AbortController();
  const timeout = setTimeout(() => reader.abort(), 5000);
  context.reader = reader;
  try {
    const response = await fetch("/api/files/inbox", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ invite: context.session.invite, session: context.session.id }),
      signal: reader.signal,
    });
    if (response.ok) {
      const { file } = await response.json();
      if (inboxReady(context) && context.reader === reader) {
        context.file = typeof file?.id === "string" && typeof file?.name === "string" ? file : null;
        renderInbox();
      }
    }
  } catch {
    // A later poll can recover from a temporary network interruption.
  } finally {
    clearTimeout(timeout);
    if (context.reader === reader) {
      context.reader = null;
      if (inboxReady(context)) {
        context.timer = setTimeout(() => void poll(context), 1300);
      }
    }
  }
}

function requestDownload() {
  const context = inbox;
  const file = context?.file;
  if (!inboxReady(context) || !file || context.downloading === file.id) {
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
  sharingKey = status.state === "connected" ? key : "";
  shareSlot.hidden = !sharingKey;
  if (!sharingKey && sharing) {
    sharing.abort();
  }
}

function offerFile(file) {
  if (!sharingKey || sharing) {
    return;
  }
  if (file.size > fileSizeLimit) {
    shareMessage("文件超过单次发送上限 512 MiB", true);
    return;
  }
  const request = new XMLHttpRequest();
  sharing = request;
  shareButton.disabled = true;
  shareMessage("正在准备 " + file.name + "…", false, true);

  function finish(message, failed = false) {
    if (sharing === request) {
      sharing = null;
      shareButton.disabled = false;
      shareMessage(message, failed);
    }
  }

  request.addEventListener("load", () => {
    const result = request.response;
    if (request.status >= 200 && request.status < 300 && typeof result?.file?.name === "string") {
      finish("主控端可以下载 " + result.file.name);
    } else {
      finish(typeof result?.error === "string" ? result.error : "无法发送给主控，请重试", true);
    }
  });
  request.addEventListener("abort", () => finish("已取消发送文件"));
  request.addEventListener("error", () => finish("无法准备文件，请重试", true));
  try {
    startRawUpload(request, "/api/host/files/share", file, { "X-LanRemote-Desktop": sharingKey });
  } catch {
    finish("无法选择此文件，请重试", true);
  }
}

download.addEventListener("click", requestDownload);
shareButton.addEventListener("click", () => shareInput.click());
shareInput.addEventListener("change", () => {
  const file = shareInput.files?.[0];
  shareInput.value = "";
  if (file) {
    offerFile(file);
  }
});
shareCancel.addEventListener("click", () => sharing?.abort());
