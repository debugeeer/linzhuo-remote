import {
  canSendRemoteInput,
  getActiveSessionInfo,
  releaseRemoteInput,
  sendRemoteKeyCombo,
  sendRemotePointer,
  setTouchMode,
} from "./app.js";
import { reconnectNearby } from "./host.js";
import { initMobileRemoteControls } from "./mobile.js";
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
connectPanel.querySelector(".section-desc").textContent = "也可以粘贴对方手机或电脑上复制的邻桌配对链接。";
document.querySelector("#device-list")?.setAttribute("aria-label", "可连接的设备");

const manual = document.createElement("details");
manual.className = "phone-panel";
const summary = document.createElement("summary");
summary.textContent = "使用配对链接连接";
connectPanel.before(manual);
manual.append(summary, connectPanel);
manual.open = !window.linzhuoPhoneHost?.nearby || !!invite.value;

const warning = form.querySelector("#manual-connect-error");
const errorBanner = document.querySelector("#error");
const openManualOnAlert = (el) => {
  if (!el) return;
  new MutationObserver(() => {
    if (!el.hidden && el.textContent) manual.open = true;
  }).observe(el, { attributes: true, attributeFilter: ["hidden"], childList: true });
};
openManualOnAlert(warning);
openManualOnAlert(errorBanner);
form.addEventListener("invalid", () => { manual.open = true; }, true);
invite.addEventListener("input", () => { warning.hidden = true; });

const sharePanel = document.createElement("details");
sharePanel.className = "phone-panel phone-share";
sharePanel.innerHTML = `
  <summary>共享手机屏幕</summary>
  <div class="settings-block">
  <p class="section-desc">在另一台手机或电脑的「附近设备」中选择这台手机，再在这里确认连接。默认仅观看。</p>
  <label class="phone-consent"><input id="phone-allow-input" type="checkbox"> 允许对方操作这台手机</label>
  <div class="phone-actions">
    <button id="phone-enable-accessibility" type="button" class="btn-subtle" hidden>设置远程触控权限</button>
    <button id="phone-start" type="button" class="btn-primary">开启共享</button>
    <button id="phone-copy" type="button" class="btn-subtle" hidden>复制配对链接</button>
    <button id="phone-view-only" type="button" class="btn-subtle" hidden>改为仅观看</button>
    <button id="phone-stop" type="button" class="btn-ghost" hidden>停止共享</button>
  </div>
  <p id="phone-state" role="status" hidden></p>
  <p id="phone-link-warning" class="section-desc" hidden>持有配对链接的设备可直接连接，无需再次确认。请只发给信任的人。</p></div>`;
sharePanel.open = !window.linzhuoPhoneHost?.nearby;
manual.after(sharePanel);
const panels = manual.parentElement;
const nearby = document.querySelector("#nearby");
if (nearby && !nearby.hidden) nearby.before(panels);

const allowInput = sharePanel.querySelector("#phone-allow-input");
const accessibility = sharePanel.querySelector("#phone-enable-accessibility");
const start = sharePanel.querySelector("#phone-start");
const copy = sharePanel.querySelector("#phone-copy");
const viewOnlyBtn = sharePanel.querySelector("#phone-view-only");
const stop = sharePanel.querySelector("#phone-stop");
const state = sharePanel.querySelector("#phone-state");
const linkWarning = sharePanel.querySelector("#phone-link-warning");
let phone = { sharing: false, pending: false, accessibility: false };
const incoming = document.querySelector("#incoming");
const approve = document.querySelector("#allow-request");
const reject = document.querySelector("#reject-request");

function request(action) {
  window.linzhuoPhoneHost.request(action, action === "start" && allowInput.checked);
}

function renderShare() {
  const busy = phone.sharing || phone.pending;
  if (busy) sharePanel.open = true;
  sharePanel.querySelector("summary").textContent = phone.sharing ? "正在共享手机屏幕" :
    phone.pending ? "正在准备共享…" : "共享手机屏幕";
  const needsAccess = allowInput.checked && !phone.accessibility;
  allowInput.disabled = busy;
  accessibility.hidden = busy || !needsAccess;
  start.hidden = busy;
  start.disabled = needsAccess;
  stop.hidden = !busy;
  copy.hidden = !phone.sharing || !phone.invite;
  viewOnlyBtn.hidden = !phone.sharing || !phone.controlRequested;
  linkWarning.hidden = copy.hidden;
  state.textContent = phone.message || (busy ? "正在准备屏幕共享…" : "");
  state.hidden = !state.textContent;
  const visitor = phone.sharing && phone.pendingRequest;
  incoming.hidden = !visitor;
  if (visitor) {
    const control = phone.controlRequested ?? phone.inputEnabled;
    document.querySelector("#incoming-title").textContent = control ? "对方请求操作这台手机" : "对方请求观看手机屏幕";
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
  viewOnlyBtn.addEventListener("click", () => request("viewOnly"));
  copy.addEventListener("click", () => request("copy"));
  request("status");
} else {
  sharePanel.hidden = true;
}

const remote = document.querySelector("#remote");
const screen = document.querySelector("#screen");
const screenStage = document.querySelector("#screen-stage");

let inputMode = "touchpad";
let directTouchMode = "left";
let quickKeysOpen = false;
let lastHostOS = "";
let mobileControls = null;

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

const directGroup = document.createElement("div");
directGroup.className = "phone-direct-modes";
directGroup.setAttribute("role", "group");
directGroup.setAttribute("aria-label", "直触操作");
const directModes = [["left", "左键"], ["right", "右键"], ["scroll", "滚动"], ["middle", "中键"]];
const directButtons = directModes.map(([mode, label]) => {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "hud-btn";
  button.dataset.touchMode = mode;
  button.textContent = label;
  button.addEventListener("click", () => selectDirectMode(mode));
  directGroup.append(button);
  return button;
});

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

const touchpad = attachAndroidTouchpad({
  remote,
  screen,
  screenStage,
  canControl: () => remote.dataset.viewOnly !== "true" && canSendRemoteInput(),
  getInputMode: () => (getActiveSessionInfo().hostOS === "android" ? "direct" : inputMode),
  isAndroidHost: () => getActiveSessionInfo().hostOS === "android",
  isRemotePinch: () => getActiveSessionInfo().remotePinch === true,
  sendPointer: sendRemotePointer,
  releaseDirectInput: releaseRemoteInput,
});

function setQuickKeysOpen(open) {
  const blocked = remote.hidden || remote.dataset.viewOnly === "true" || document.body.dataset.pip === "true";
  quickKeysOpen = Boolean(open) && !blocked;
  if (quickKeysOpen) {
    mobileControls?.closeDrawerIfOpen?.();
  }
  quickKeysBar.hidden = !quickKeysOpen;
  quickKeysToggle.setAttribute("aria-expanded", String(quickKeysOpen));
  quickKeysToggle.setAttribute("aria-pressed", String(quickKeysOpen));
}

function selectDirectMode(mode) {
  if (!["left", "right", "scroll", "middle"].includes(mode)) return;
  directTouchMode = mode;
  for (const button of directButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.touchMode === mode));
  }
  if (inputMode === "direct" || getActiveSessionInfo().hostOS === "android") {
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
  const phoneHost = getActiveSessionInfo().hostOS === "android";
  directGroup.hidden = phoneHost || next !== "direct";
  setTouchMode(phoneHost ? "left" : (next === "touchpad" ? "touchpad" : directTouchMode));
  touchpad.refresh();
}

selectDirectMode("left");
selectInputMode("touchpad");

const nativeUi = window.linzhuoPhoneHost?.ui;
mobileControls = initMobileRemoteControls({
  platform: "android",
  onKeepScreenOn: nativeUi?.keepScreenOn ? active => nativeUi.keepScreenOn(active) : null,
  onSetOrientation: nativeUi?.setOrientation ? mode => nativeUi.setOrientation(mode) : null,
  onWriteClipboard: nativeUi?.writeClipboard ? text => nativeUi.writeClipboard(text) : null,
  touchpad: {
    quickKeysBar,
    modeSwitch,
    directGroup,
    quickKeysToggle,
    getInputMode: () => inputMode,
    selectDirectMode,
    getQuickKeysOpen: () => quickKeysOpen,
    setQuickKeysOpen,
    getZoom: () => touchpad.getZoom(),
    resetZoom: () => touchpad.resetZoom(),
    setPipActive: (active) => touchpad.setPipActive(active),
    resolveBackAction: resolveAndroidBackAction,
    enterPhoneHost() {
      touchpad.cancelGestures();
      setTouchMode("left");
      touchpad.refresh();
    },
    leavePhoneHost(prevMode) {
      selectInputMode(prevMode || "touchpad");
    },
    onDisconnect() {
      setQuickKeysOpen(false);
      selectDirectMode("left");
      selectInputMode("touchpad");
      touchpad.resetSession();
    },
    onActiveSync(info) {
      const hostOS = info.hostOS || "";
      if (hostOS !== lastHostOS) {
        lastHostOS = hostOS;
        renderQuickKeys(hostOS);
      }
      if (info.viewOnly) {
        setQuickKeysOpen(false);
        touchpad.cancelGestures();
      }
      touchpad.refresh();
    },
  },
});

window.linzhuoAndroidBack = () => mobileControls.handleBack();

window.addEventListener("linzhuo-phone-pip", ({ detail }) => {
  mobileControls.handlePipChange(Boolean(detail?.active));
});
