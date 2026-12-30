import { disconnectActiveSession, setTouchMode } from "./app.js";
import { pasteTypedText } from "./clipboard.js";
import { reconnectNearby } from "./host.js";
import { NearbyResume } from "./nearby-resume.js";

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
}).observe(warning, {attributes:true, attributeFilter:["hidden"], childList:true});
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
const hud = document.querySelector("#remote-hud");
remote.prepend(hud);
const disconnect = document.createElement("button");
disconnect.type = "button";
disconnect.id = "android-disconnect";
disconnect.className = "hud-btn";
disconnect.textContent = "断开";
disconnect.addEventListener("click", disconnectActiveSession);
hud.append(disconnect);

const toolbar = document.createElement("div");
toolbar.className = "phone-tools";
toolbar.setAttribute("role", "group");
toolbar.setAttribute("aria-label", "触控模式");
const viewOnly = document.createElement("span");
viewOnly.className = "phone-view-only";
viewOnly.textContent = "仅观看";
toolbar.append(viewOnly);
const modes = [["left", "左键"], ["right", "右键"], ["scroll", "滚动"]];
const buttons = modes.map(([mode, label]) => {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "hud-btn";
  button.dataset.touchMode = mode;
  button.textContent = label;
  button.addEventListener("click", () => selectMode(mode));
  toolbar.append(button);
  return button;
});
function selectMode(mode) {
  setTouchMode(mode);
  for (const button of buttons) {
    button.setAttribute("aria-pressed", String(button.dataset.touchMode === mode));
  }
}
remote.append(toolbar);
selectMode("left");

const typeButton = document.createElement("button");
typeButton.type = "button";
typeButton.id = "android-type";
typeButton.className = "hud-btn";
typeButton.textContent = "输入";
toolbar.append(typeButton);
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
dialog.querySelector("form").addEventListener("submit", event => {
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
  if (!dialog.open) return disconnectActiveSession();
  dialog.close();
  return true;
};
window.addEventListener("linzhuo-phone-pip", ({ detail }) => {
  if (detail?.active && dialog.open) {
    dialog.close();
  }
});
new MutationObserver(() => {
  if (remote.hidden) selectMode("left");
  if (remote.hidden || remote.dataset.textInput !== "true") {
    if (dialog.open) dialog.close();
    textField.value = "";
  }
}).observe(remote, { attributes: true, attributeFilter: ["hidden", "data-text-input"] });
