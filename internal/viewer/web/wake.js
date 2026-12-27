import { displayDeviceName, normalizeMac, onAliasesChange } from "./aliases.js";
import { applyLibraryFilter, nextWakeHistory } from "./device-library.js";

const STORAGE_KEY = "linzhuo.knownDevices.v1";
const section = document.querySelector("#offline-section");
const list = document.querySelector("#offline-list");
const feedback = document.querySelector("#wake-feedback");

let remembered = new Map();
let sendWake = null;
let editAlias = null;
let wakeEnabled = false;
let renderedKey = "";
let feedbackTimer = 0;

function macAddress(value) {
  return normalizeMac(value);
}

function loadRemembered() {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) {
      return;
    }
    const items = JSON.parse(raw);
    if (!Array.isArray(items)) {
      return;
    }
    for (const item of items) {
      const mac = macAddress(item?.mac);
      if (mac && typeof item?.name === "string" && item.name) {
        remembered.set(mac, {
          name: item.name,
          id: item.id, lastSeen: item.lastSeen,
          address: typeof item.address === "string" ? item.address : "",
        });
      }
    }
  } catch {
    // Ignore storage read errors in restricted environments.
  }
}

function saveRemembered() {
  try {
    const items = [...remembered].map(([mac, info]) => ({
      mac,
      name: info.name,
      id: info.id, lastSeen: info.lastSeen,
      address: info.address,
    }));
    localStorage.setItem(STORAGE_KEY, JSON.stringify(items));
  } catch {
    // Ignore storage write errors.
  }
}

function showFeedback(message = "", failed = false) {
  clearTimeout(feedbackTimer);
  feedback.textContent = message;
  feedback.dataset.error = String(failed);
  feedback.hidden = !message;
  if (message) {
    feedbackTimer = setTimeout(() => showFeedback(), failed ? 6000 : 4000);
  }
}


const WAKE_DESKTOP_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="13" rx="2"></rect><path d="M8 20h8M12 17v3"></path></svg>';
const WAKE_MORE_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"></circle><circle cx="12" cy="12" r="1.8"></circle><circle cx="19" cy="12" r="1.8"></circle></svg>';

function renderOffline(offline) {
  const labeled = offline.map(([mac, device]) => [
    mac,
    { ...device, displayName: displayDeviceName({ ...device, mac }) },
  ]);
  const nextKey = JSON.stringify(labeled);
  const wasHidden = section.hidden;
  section.hidden = !wakeEnabled || labeled.length === 0;
  if (nextKey === renderedKey) {
    if (section.hidden !== wasHidden) applyLibraryFilter();
    return;
  }
  renderedKey = nextKey;
  const fragment = new DocumentFragment();
  for (const [mac, device] of labeled) {
    const item = document.createElement("li");
    item.className = "offline-card";
    item.dataset.mac = mac;
    item.dataset.peerKey = device.id || "";
    item.dataset.search = [device.name, device.displayName, device.address].join(" ");

    const icon = document.createElement("span");
    icon.className = "computer-icon";
    icon.setAttribute("aria-hidden", "true");
    icon.innerHTML = WAKE_DESKTOP_SVG;

    const info = document.createElement("div");
    info.className = "offline-info";
    const nameRow = document.createElement("span");
    nameRow.className = "device-name-row";
    const name = document.createElement("span");
    name.className = "device-name";
    name.textContent = device.displayName;
    name.title = device.displayName !== device.name ? `${device.displayName}（原名：${device.name}）` : device.name;
    nameRow.append(name);
    const address = document.createElement("span");
    address.className = "device-address";
    address.textContent = device.address ? `${device.address} · 离线` : "离线";
    if (device.lastSeen) {
      const last = new Date(device.lastSeen).toLocaleString();
      address.textContent += " · " + last;
      address.title = "最后在线 " + last;
    }
    info.append(nameRow, address);

    const actions = document.createElement("div");
    actions.className = "offline-actions";

    const wakeBtn = document.createElement("button");
    wakeBtn.type = "button";
    wakeBtn.className = "btn-subtle btn-sm";
    wakeBtn.dataset.wakeAction = "wake";
    wakeBtn.textContent = "唤醒";

    const renameBtn = document.createElement("button");
    renameBtn.type = "button";
    renameBtn.className = "offline-rename device-more";
    renameBtn.dataset.wakeAction = "rename";
    renameBtn.title = "更多操作";
    renameBtn.setAttribute("aria-haspopup", "dialog");
    renameBtn.setAttribute("aria-label", device.displayName + " 的更多操作");
    renameBtn.innerHTML = WAKE_MORE_SVG;
    actions.append(wakeBtn, renameBtn);
    item.append(icon, info, actions);
    fragment.append(item);
  }
  list.replaceChildren(fragment);
  applyLibraryFilter();
}

let lastOnline = new Set();

export function updateWake(status) {
  wakeEnabled = status.wake === true;
  const { history, online, changed } = nextWakeHistory(remembered, lastOnline, status.devices);
  remembered = history;
  if (changed) saveRemembered();
  lastOnline = online;
  const offline = [...remembered].filter(([mac]) => !online.has(mac)).reverse();
  renderOffline(offline);
}

export function initializeWake(send, onEditAlias = null) {
  sendWake = send;
  editAlias = typeof onEditAlias === "function" ? onEditAlias : null;
  loadRemembered();
  onAliasesChange(() => {
    const offline = [...remembered].filter(([mac]) => !lastOnline.has(mac)).reverse();
    renderOffline(offline);
  });

  list.addEventListener("click", async (event) => {
    const button = event.target.closest("button[data-wake-action]");
    const card = button?.closest(".offline-card");
    const mac = card?.dataset.mac;
    if (!button || !mac) {
      return;
    }
    const device = remembered.get(mac);
    if (!device) {
      return;
    }
    if (button.dataset.wakeAction === "rename") {
      editAlias?.({ ...device, mac }, {
        offline:true,
        forget: () => {
          // A device with the same MAC may have replaced the record.
          if (remembered.get(mac)?.id !== device.id || lastOnline.has(mac)) return;
          remembered.delete(mac);
          saveRemembered();
          renderOffline([...remembered].filter(([key]) => !lastOnline.has(key)).reverse());
        },
      });
      return;
    }
    if (button.disabled || !sendWake) {
      return;
    }
    button.disabled = true;
    button.textContent = "唤醒中…";
    try {
      const payload = device.address ? { mac, address: device.address } : { mac };
      const result = await sendWake(payload);
      if (result?.sent !== true) {
        throw new Error("未能发送唤醒请求。");
      }
      showFeedback(`已向「${device.name}」发送开机指令，上线后会自动出现在上方。`);
    } catch (error) {
      showFeedback(error instanceof Error && error.name === "Error" ? error.message : "未能发送唤醒请求，请重试。", true);
    } finally {
      button.disabled = false;
      button.textContent = "唤醒";
    }
  });
}
