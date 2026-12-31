import {
  canSendRemoteInput,
  disconnectActiveSession,
  releaseRemoteInput,
  sendRemoteKeyCombo,
  sendRemotePointer,
  setTouchMode,
} from "./app.js";
import { pasteTypedText } from "./clipboard.js";
import { reconnectNearby } from "./host.js";
import { NearbyResume } from "./nearby-resume.js";
import {
  attachAndroidTouchpad,
  getQuickKeys,
  resolveAndroidBackAction,
} from "./touchpad.js";

document.body.dataset.platform = "android";
const form = document.querySelector("#connection-form");
const connectPanel = form.closest(".settings-block");
const invite = document.querySelector("#invite");
invite.enterKeyHint = "go";
connectPanel.querySelector(".settings-block-head").hidden = true;
connectPanel.querySelector(".section-desc").textContent = "粘贴对方提供的完整配对链接。";
const manual = document.createElement("details");
manual.className = "phone-panel";
const summary = document.createElement("summary");
summary.textContent = "使用配对链接连接";
connectPanel.before(manual);
manual.append(summary, connectPanel);
manual.open = !window.linzhuoPhoneHost?.nearby || !!invite.value;
const warning = form.querySelector("#manual-connect-error");
new MutationObserver(() => {
  if (!warning.hidden && warning.textContent) manual.open = true;
}).observe(warning, { attributes: true, attributeFilter: ["hidden"], childList: true });
form.addEventListener("invalid", () => { manual.open = true; }, true);
invite.addEventListener("input", () => { warning.hidden = true; });

const sharePanel = document.createElement("details");
sharePanel.className = "phone-panel phone-share";
sharePanel.innerHTML = `
  <summary>共享手机屏幕</summary>
  <div class="settings-block">
  <p class="section-desc">开启后，在电脑的「附近设备」中选择这台手机，在手机上确认连接。</p>
  <label class="phone-consent"><input id="phone-allow-input" type="checkbox"> 允许电脑操作手机</label>
  <div class="phone-actions">
    <button id="phone-enable-accessibility" type="button" class="btn-subtle" hidden>设置远程触控权限</button>
    <button id="phone-start" type="button" class="btn-primary">开启共享</button>
    <button id="phone-copy" type="button" class="btn-subtle" hidden>复制配对链接</button>
    <button id="phone-stop" type="button" class="btn-ghost" hidden>停止共享</button>
  </div>
  <p id="phone-state" role="status" hidden></p></div>`;
manual.after(sharePanel);
const panels = manual.parentElement;
const nearby = document.querySelector("#nearby");
if (nearby && !nearby.hidden) nearby.before(panels);
const allowInput = sharePanel.querySelector("#phone-allow-input");
const accessibility = sharePanel.querySelector("#phone-enable-accessibility");
const start = sharePanel.querySelector("#phone-start");
const copy = sharePanel.querySelector("#phone-copy");
const stop = sharePanel.querySelector("#phone-stop");
const state = sharePanel.querySelector("#phone-state");
let phone = { sharing: false, pending: false, accessibility: false };
const incoming = document.querySelector("#incoming");
const approve = document.querySelector("#allow-request");
const reject = document.querySelector("#reject-request");

function request(action) {
  window.linzhuoPhoneHost.request(action, action === "start" && allowInput.checked);
}

function renderShare() {
  const busy = phone.sharing || phone.pending;
  sharePanel.querySelector("summary").textContent = phone.sharing ? "正在共享手机屏幕" :
    phone.pending ? "正在准备共享…" : "共享手机屏幕";
  const needsAccess = allowInput.checked && !phone.accessibility;
  allowInput.disabled = busy;
  accessibility.hidden = busy || !needsAccess;
  start.hidden = busy;
  start.disabled = needsAccess;
  stop.hidden = !busy;
  copy.hidden = !phone.sharing || !phone.invite;
  state.textContent = phone.message || (busy ? "正在准备屏幕共享…" : "");
  state.hidden = !state.textContent;
  const visitor = phone.sharing && phone.pendingRequest;
  incoming.hidden = !visitor;
  if (visitor) {
    const control = phone.controlRequested ?? phone.inputEnabled;
    document.querySelector("#incoming-title").textContent = control ? "电脑请求操作手机" : "电脑请求观看手机屏幕";
    document.querySelector("#requester-name").textContent = visitor.name;
    document.querySelector("#requester-address").textContent = visitor.address;
    approve.textContent = control ? "允许操作" : "允许观看";
    approve.disabled = reject.disabled = false;
  }
}

if (typeof window.linzhuoPhoneHost?.request === "function") {
  if (window.linzhuoPhoneHost.nearby) {
    window.linzhuoPhoneHost.resume = new NearbyResume(localStorage, reconnectNearby, () => !document.hidden);
    form.addEventListener("submit", () => window.linzhuoPhoneHost.resume.forget(), true);
  }
  function respond(action) {
    const id = phone.pendingRequest?.id;
    if (!id || !phone.sharing) return;
    approve.disabled = reject.disabled = true;
    window.linzhuoPhoneHost.request(action, false, id);
  }
  approve.addEventListener("click", () => respond("approve"));
  reject.addEventListener("click", () => respond("reject"));
  window.addEventListener("linzhuo-phone-host", ({ detail }) => {
    if (!detail) return;
    if ((phone.sharing || phone.pending) && !detail.sharing && !detail.pending) allowInput.checked = false;
    if (detail.sharing) allowInput.checked = Boolean(detail.controlRequested ?? detail.inputEnabled);
    phone = detail;
    renderShare();
  });
  allowInput.addEventListener("change", renderShare);
  accessibility.addEventListener("click", () => request("accessibility"));
  start.addEventListener("click", () => request("start"));
  stop.addEventListener("click", () => request("stop"));
  copy.addEventListener("click", () => request("copy"));
  request("status");
} else {
  sharePanel.hidden = true;
}

const remote = document.querySelector("#remote");
const screen = document.querySelector("#screen");
const screenStage = document.querySelector("#screen-stage");
const hud = document.querySelector("#remote-hud");
remote.prepend(hud);
const disconnect = document.createElement("button");
disconnect.type = "button";
disconnect.id = "android-disconnect";
disconnect.className = "hud-btn phone-disconnect-btn";
disconnect.textContent = "断开";
disconnect.addEventListener("click", disconnectActiveSession);
hud.append(disconnect);

let inputMode = "touchpad";
let directTouchMode = "left";
let quickKeysOpen = false;
let lastHostOS = "";

const quickKeysBar = document.createElement("div");
quickKeysBar.id = "android-quick-keys";
quickKeysBar.className = "phone-quick-keys";
quickKeysBar.setAttribute("role", "toolbar");
quickKeysBar.setAttribute("aria-label", "快捷按键");
quickKeysBar.dataset.viewerUi = "";
quickKeysBar.hidden = true;

function renderQuickKeys(hostOS = "") {
  const keys = getQuickKeys(hostOS);
  const frag = new DocumentFragment();
  for (const item of keys) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "phone-qkey";
    btn.dataset.quickKey = item.id;
    btn.textContent = item.label;
    btn.addEventListener("pointerdown", (ev) => {
      ev.preventDefault();
    });
    btn.addEventListener("click", () => {
      sendRemoteKeyCombo(item.codes);
    });
    frag.append(btn);
  }
  quickKeysBar.replaceChildren(frag);
}
renderQuickKeys();

const toolbar = document.createElement("div");
toolbar.className = "phone-tools";
toolbar.setAttribute("role", "group");
toolbar.setAttribute("aria-label", "触控模式");
toolbar.dataset.viewerUi = "";

const viewOnly = document.createElement("span");
viewOnly.className = "phone-view-only";
viewOnly.textContent = "仅观看";
toolbar.append(viewOnly);

const modeSwitch = document.createElement("div");
modeSwitch.className = "phone-mode-switch";
modeSwitch.setAttribute("role", "group");
modeSwitch.setAttribute("aria-label", "操控方式");
const inputModes = [["touchpad", "触控板"], ["direct", "直触"]];
const inputModeButtons = inputModes.map(([mode, label]) => {
  const button = document.createElement("button");
  button.type = "button";
  button.id = `android-mode-${mode}`;
  button.className = "hud-btn phone-mode-btn";
  button.dataset.inputMode = mode;
  button.textContent = label;
  button.addEventListener("click", () => selectInputMode(mode));
  modeSwitch.append(button);
  return button;
});
toolbar.append(modeSwitch);

const directGroup = document.createElement("div");
directGroup.className = "phone-direct-modes";
directGroup.setAttribute("role", "group");
directGroup.setAttribute("aria-label", "直触操作");
const modes = [["left", "左键"], ["right", "右键"], ["scroll", "滚动"]];
const directButtons = modes.map(([mode, label]) => {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "hud-btn";
  button.dataset.touchMode = mode;
  button.textContent = label;
  button.addEventListener("click", () => selectDirectMode(mode));
  directGroup.append(button);
  return button;
});
toolbar.append(directGroup);

const quickKeysToggle = document.createElement("button");
quickKeysToggle.type = "button";
quickKeysToggle.id = "android-quick-keys-toggle";
quickKeysToggle.className = "hud-btn";
quickKeysToggle.textContent = "快捷键";
quickKeysToggle.setAttribute("aria-controls", "android-quick-keys");
quickKeysToggle.setAttribute("aria-expanded", "false");
quickKeysToggle.setAttribute("aria-pressed", "false");
quickKeysToggle.addEventListener("pointerdown", (ev) => {
  ev.preventDefault();
});
quickKeysToggle.addEventListener("click", () => {
  setQuickKeysOpen(!quickKeysOpen);
});
toolbar.append(quickKeysToggle);

const typeButton = document.createElement("button");
typeButton.type = "button";
typeButton.id = "android-type";
typeButton.className = "hud-btn";
typeButton.textContent = "输入";
toolbar.append(typeButton);

remote.append(quickKeysBar, toolbar);

const touchpad = attachAndroidTouchpad({
  remote,
  screen,
  screenStage,
  canControl: () => remote.dataset.viewOnly !== "true" && canSendRemoteInput(),
  getInputMode: () => inputMode,
  sendPointer: sendRemotePointer,
  releaseDirectInput: releaseRemoteInput,
});

function setQuickKeysOpen(open) {
  const blocked = remote.hidden || remote.dataset.viewOnly === "true" || document.body.dataset.pip === "true";
  quickKeysOpen = Boolean(open) && !blocked;
  quickKeysBar.hidden = !quickKeysOpen;
  quickKeysToggle.setAttribute("aria-expanded", String(quickKeysOpen));
  quickKeysToggle.setAttribute("aria-pressed", String(quickKeysOpen));
}

function selectDirectMode(mode) {
  if (!["left", "right", "scroll"].includes(mode)) return;
  directTouchMode = mode;
  for (const button of directButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.touchMode === mode));
  }
  if (inputMode === "direct") {
    setTouchMode(mode);
  }
}

function selectInputMode(mode) {
  const next = mode === "direct" ? "direct" : "touchpad";
  inputMode = next;
  touchpad.cancelGestures();
  remote.dataset.androidInputMode = next;
  for (const button of inputModeButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.inputMode === next));
  }
  directGroup.hidden = next !== "direct";
  setTouchMode(next === "touchpad" ? "touchpad" : directTouchMode);
  touchpad.refresh();
}

selectDirectMode("left");
selectInputMode("touchpad");

const dialog = document.createElement("dialog");
dialog.className = "phone-text-dialog";
dialog.setAttribute("aria-labelledby", "phone-text-title");
dialog.innerHTML = `
  <form>
    <label id="phone-text-title" for="phone-text">粘贴文字到电脑</label>
    <textarea id="phone-text" rows="2" required autofocus placeholder="输入要粘贴的文字"></textarea>
    <p role="alert" hidden></p>
    <div class="phone-actions">
      <button type="button" class="btn-ghost">取消</button>
      <button type="submit" class="btn-primary">发送</button>
    </div>
  </form>`;
document.body.append(dialog);
const textField = dialog.querySelector("textarea");
const textError = dialog.querySelector("[role=alert]");
typeButton.addEventListener("click", () => {
  textError.hidden = true;
  dialog.showModal();
  textField.focus();
});
dialog.querySelector("button").addEventListener("click", () => dialog.close());
dialog.querySelector("form").addEventListener("submit", (event) => {
  event.preventDefault();
  try {
    pasteTypedText(textField.value);
    textField.value = "";
    dialog.close();
  } catch (error) {
    textError.textContent = error.message;
    textError.hidden = false;
  }
});

window.linzhuoAndroidBack = () => {
  const action = resolveAndroidBackAction({
    dialogOpen: dialog.open,
    quickKeysOpen,
    zoom: touchpad.getZoom(),
  });
  if (action === "close-dialog") {
    dialog.close();
    return true;
  }
  if (action === "close-quick-keys") {
    setQuickKeysOpen(false);
    return true;
  }
  if (action === "reset-zoom") {
    touchpad.resetZoom();
    return true;
  }
  return disconnectActiveSession();
};

window.addEventListener("linzhuo-phone-pip", ({ detail }) => {
  const pipActive = Boolean(detail?.active);
  if (pipActive) {
    if (dialog.open) dialog.close();
    setQuickKeysOpen(false);
  }
  touchpad.setPipActive(pipActive);
});

new MutationObserver(() => {
  const hostOS = remote.dataset.hostOs || "";
  if (hostOS !== lastHostOS) {
    lastHostOS = hostOS;
    renderQuickKeys(hostOS);
  }
  if (remote.hidden) {
    setQuickKeysOpen(false);
    selectDirectMode("left");
    selectInputMode("touchpad");
    touchpad.resetSession();
  } else if (remote.dataset.viewOnly === "true") {
    setQuickKeysOpen(false);
    touchpad.cancelGestures();
    touchpad.refresh();
  } else {
    touchpad.refresh();
  }
  if (remote.hidden || remote.dataset.textInput !== "true") {
    if (dialog.open) dialog.close();
    textField.value = "";
  }
}).observe(remote, {
  attributes: true,
  attributeFilter: ["hidden", "data-text-input", "data-view-only", "data-host-os"],
});
