import { displayDeviceName, normalizeMac, onAliasesChange } from "./aliases.js";
import { applyLibraryFilter, wakeVisibilityButton } from "./device-library.js";

const STORAGE_KEY = "linzhuo.knownDevices.v1";
const section = document.querySelector("#offline-section");
const list = document.querySelector("#offline-list");
const feedback = document.querySelector("#wake-feedback");

const remembered = new Map();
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

const PENCIL_SVG = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"></path><path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z"></path></svg>';
const CLOSE_SVG = '<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18"></line><line x1="6" y1="6" x2="18" y2="18"></line></svg>';

function renderOffline(offline) {
  const labeled = offline.map(([mac, device]) => [
    mac,
    { ...device, displayName: displayDeviceName({ mac, name: device.name }) },
  ]);
  const nextKey = JSON.stringify(labeled);
  section.hidden = !wakeEnabled || labeled.length === 0;
  if (nextKey === renderedKey) {
    return;
  }
  renderedKey = nextKey;
  const fragment = new DocumentFragment();
  for (const [mac, device] of labeled) {
    const item = document.createElement("li");
    item.className = "offline-card";
    item.dataset.mac = mac;
    item.dataset.peerKey = device.id || "";
    item.dataset.search = device.name;

    const icon = document.createElement("span");
    icon.className = "computer-icon";
    icon.setAttribute("aria-hidden", "true");

    const info = document.createElement("div");
    info.className = "offline-info";
    const name = document.createElement("span");
    name.className = "device-name";
    name.textContent = device.displayName;
    name.title = device.displayName !== device.name ? `${device.displayName}（原名：${device.name}）` : device.name;
    const address = document.createElement("span");
    address.className = "device-address";
    address.textContent = device.address ? `${device.address} · 离线` : "离线";
    if (device.lastSeen) {
      const last = new Date(device.lastSeen).toLocaleString();
      address.textContent += " · " + last;
      address.title = "最后在线 " + last;
    }
    info.append(name, address);

    const actions = document.createElement("div");
    actions.className = "offline-actions";

    const wakeBtn = document.createElement("button");
    wakeBtn.type = "button";
    wakeBtn.className = "btn-subtle btn-sm";
    wakeBtn.dataset.wakeAction = "wake";
    wakeBtn.textContent = "唤醒";

    const renameBtn = document.createElement("button");
    renameBtn.type = "button";
    renameBtn.className = "offline-rename";
    renameBtn.dataset.wakeAction = "rename";
    renameBtn.title = "编辑备注名";
    renameBtn.setAttribute("aria-label", `编辑离线设备 ${device.displayName} 的备注名`);
    renameBtn.innerHTML = PENCIL_SVG;

    const forgetBtn = document.createElement("button");
    forgetBtn.type = "button";
    forgetBtn.className = "offline-forget";
    forgetBtn.dataset.wakeAction = "forget";
    forgetBtn.title = "移除此记录";
    forgetBtn.setAttribute("aria-label", `移除离线设备 ${device.displayName}`);
    forgetBtn.innerHTML = CLOSE_SVG;

    const hide = wakeVisibilityButton(device, mac);
    actions.append(wakeBtn);
    if (hide) actions.append(hide);
    actions.append(renameBtn, forgetBtn);
    item.append(icon, info, actions);
    fragment.append(item);
  }
  list.replaceChildren(fragment);
  applyLibraryFilter();
}

let lastOnline = new Set();

export function updateWake(status) {
  wakeEnabled = status.wake === true;
  const online = new Set();
  let changed = false;
  for (const device of status.devices) {
    const mac = macAddress(typeof device.mac === "string" ? device.mac : "");
    if (mac) {
      online.add(mac);
      const prev = remembered.get(mac);
      const nextAddress = device.address || "";
      if (!prev || prev.id !== device.id || prev.name !== device.name || prev.address !== nextAddress || Date.now() - (prev.lastSeen || 0) >= 30000) {
        changed = true;
      }
      remembered.delete(mac);
      remembered.set(mac, { name: device.name, address: nextAddress, id:device.id,
        lastSeen: changed ? Date.now() : prev.lastSeen });
    }
  }
  while (remembered.size > 24) {
    remembered.delete(remembered.keys().next().value);
    changed = true;
  }
  if (changed) {
    saveRemembered();
  }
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
      editAlias?.({ mac, name: device.name, address: device.address || "" });
      return;
    }
    if (button.dataset.wakeAction === "forget") {
      remembered.delete(mac);
      saveRemembered();
      const offline = [...remembered].filter(([key]) => !lastOnline.has(key)).reverse();
      renderOffline(offline);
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
