import {
  canTypeAsciiText,
  clearStickyModifiers,
  disconnectActiveSession,
  getActiveSessionInfo,
  getPointerStyle,
  getStickyModifiers,
  getViewportZoom,
  resetViewportZoom,
  sendMobileKey,
  setPointerStyle,
  setRemotePinch,
  setStickyModifier,
  setTouchMode,
  triggerRemoteSas,
  typeAsciiText,
} from "./app.js";
import { pasteTypedText, readRemoteClipboardText, writeRemoteClipboardText } from "./clipboard.js";
import { mobileTools } from "./mobile-tools.js";

const POINTER_STORAGE_KEY = "linzhuo.mobile.pointerStyle.v1";

// Reuse the desktop form, nearby actions and native platform panels. Moving
// the nodes preserves their permission checks, submit handlers and live state.
function initMobileHome() {
  const nearby = document.querySelector("#nearby");
  const panels = document.querySelector("#cli-manual-host");
  const form = document.querySelector("#connection-form");
  const block = form?.closest(".settings-block");
  const invite = form?.querySelector("#invite");
  if (!nearby || !block || !invite || !panels?.contains(block)) return;
  const wasFocused = document.activeElement === invite;

  const layout = document.createElement("div");
  layout.className = "mobile-home";
  const devices = document.createElement("div");
  devices.className = "mobile-devices";
  nearby.before(layout);
  layout.append(panels, devices);
  devices.append(nearby);
  const saved = panels.querySelector(".ios-saved-panel");
  if (saved) devices.append(saved);
  const offline = document.querySelector("#offline-section");
  if (offline) devices.append(offline);
  const diagnostics = panels.querySelector(".ios-diag-panel");
  if (diagnostics) layout.append(diagnostics);

  const manual = document.createElement("details");
  manual.className = "mobile-pair";
  const heading = document.createElement("summary");
  heading.textContent = "使用配对链接连接";
  const original = block.querySelector("h3");
  if (original) {
    const head = original.closest(".settings-block-head");
    if (head?.childElementCount === 1) head.hidden = true;
    else original.hidden = true;
  }
  const description = block.querySelector(".section-desc");
  if (description) description.textContent = "粘贴对方提供的完整配对链接。";
  invite.type = "password";
  invite.enterKeyHint = "go";
  invite.setAttribute("autocorrect", "off");
  invite.placeholder = "lanremote://…";
  block.before(manual);
  manual.append(heading, block);
  manual.open = nearby.hidden || !!invite.value || wasFocused;
  if (wasFocused) invite.focus();
  const warning = form.querySelector("#manual-connect-error");
  if (warning) {
    new MutationObserver(() => {
      if (warning.hidden || !warning.textContent) return;
      manual.open = true;
      warning.scrollIntoView({ block: "nearest" });
    }).observe(warning, { attributes: true, attributeFilter: ["hidden"], childList: true });
  }
  invite.addEventListener("input", () => {
    manual.open = true;
    if (warning) warning.hidden = true;
  });
  form.addEventListener("invalid", () => { manual.open = true; }, true);
  const alias = document.querySelector("#alias-input");
  if (alias) alias.enterKeyHint = "done";
  const list = nearby.querySelector("#device-list");
  if (list) addDeviceSearch(devices, list, saved?.querySelector("ul"));
}

// Filter existing cards only. Discovery, saved credentials and reconnect
// are independent of what is visible in the list.
function addDeviceSearch(devices, nearby, saved) {
  const lists = [nearby, saved].filter(Boolean);
  const search = document.createElement("div");
  search.className = "mobile-search";
  search.innerHTML = `
    <input type="search" autocomplete="off" autocapitalize="off" spellcheck="false"
           placeholder="搜索名称、备注或地址" aria-label="搜索设备" enterkeyhint="search">
    <span role="status"></span>
    <button type="button" class="link-btn" aria-label="清除设备搜索" hidden>清除</button>`;
  const input = search.querySelector("input");
  const result = search.querySelector("span");
  const clear = search.querySelector("button");
  devices.prepend(search);
  function matches(row, query) {
    if (!query) return true;
    const title = row.querySelector(".device-card")?.title || "";
    if (title.toLowerCase().includes(query)) return true;
    const fields = row.querySelectorAll(".device-name, .device-address, .ios-saved-name, .ios-saved-addr");
    return Array.from(fields).some(field => field.textContent.toLowerCase().includes(query));
  }
  function filter() {
    const query = input.value.trim().toLowerCase();
    let total = 0;
    let visible = 0;
    for (const list of lists) {
      for (const row of list.children) {
        total++;
        const match = matches(row, query);
        row.classList.toggle("mobile-filtered", !match);
        if (match) visible++;
      }
    }
    search.hidden = !query && total < 6 && document.activeElement !== input;
    result.textContent = query ? (visible ? "匹配 " + visible : "无匹配") : "";
    result.hidden = !query;
    clear.hidden = !input.value;
  }
  const observer = new MutationObserver(filter);
  for (const list of lists) observer.observe(list, { childList: true });
  input.addEventListener("input", filter);
  input.addEventListener("blur", filter);
  clear.addEventListener("click", () => {
    input.value = "";
    filter();
    if (!search.hidden) input.focus();
  });
  filter();
}

export function initMobileRemoteControls(options = {}) {
  if (document.body.dataset.mobileUi === "true") {
    return window.__linzhuoMobileControls;
  }
  document.body.dataset.mobileUi = "true";
  initMobileHome();

  const {
    onKeepScreenOn = null,
    onSetOrientation = null,
    onWriteClipboard = null,
    onBackStateChange = null,
  } = options;

  const remote = document.querySelector("#remote");
  const hud = document.querySelector("#remote-hud");
  const screen = document.querySelector("#screen");
  const qualityPopover = document.querySelector("#hud-quality-popover");

  // Move HUD directly under #remote so CSS grid stacks status / screen / drawer / tools cleanly.
  remote.prepend(hud);

  let landscapeLocked = false;
  let orientationOverridden = false;
  let drawerOpen = false;
  let fnRowOpen = false;
  let collapsed = false;
  let desktopPointerStyle = null;
  let tipTimer = 0;

  // Floating zoom reset pill inside #screen so zooming never crowds the top HUD bar
  const zoomBtn = document.createElement("button");
  zoomBtn.type = "button";
  zoomBtn.id = "mobile-zoom-reset";
  zoomBtn.className = "mobile-zoom-pill";
  zoomBtn.setAttribute("data-viewer-ui", "");
  zoomBtn.hidden = true;
  zoomBtn.addEventListener("click", () => {
    resetViewportZoom(true);
    showTip("已还原 100% 画面");
  });
  screen.append(zoomBtn);

  let rotateBtn = null;
  if (typeof onSetOrientation === "function") {
    rotateBtn = document.createElement("button");
    rotateBtn.type = "button";
    rotateBtn.id = "mobile-rotate";
    rotateBtn.className = "hud-btn mobile-hud-chip";
    rotateBtn.textContent = "横屏";
    rotateBtn.addEventListener("click", () => {
      orientationOverridden = true;
      landscapeLocked = !landscapeLocked;
      rotateBtn.textContent = landscapeLocked ? "竖屏" : "横屏";
      rotateBtn.setAttribute("aria-pressed", String(landscapeLocked));
      onSetOrientation(landscapeLocked ? "landscape" : "portrait");
    });
    hud.append(rotateBtn);
  }

  const collapseBtn = document.createElement("button");
  collapseBtn.type = "button";
  collapseBtn.id = "mobile-collapse";
  collapseBtn.className = "hud-btn mobile-hud-chip";
  collapseBtn.textContent = "收起";
  collapseBtn.addEventListener("click", () => setCollapsed(true));
  hud.append(collapseBtn);

  const disconnectBtn = document.createElement("button");
  disconnectBtn.type = "button";
  disconnectBtn.id = "android-disconnect";
  disconnectBtn.className = "hud-btn mobile-disconnect-btn";
  disconnectBtn.textContent = "断开";
  disconnectBtn.addEventListener("click", () => {
    disconnectActiveSession();
  });
  hud.append(disconnectBtn);

  // Floating expand handle when bars are collapsed
  const expandBtn = document.createElement("button");
  expandBtn.type = "button";
  expandBtn.id = "mobile-expand";
  expandBtn.className = "mobile-expand-btn";
  expandBtn.setAttribute("data-viewer-ui", "");
  expandBtn.textContent = "展开工具栏";
  expandBtn.hidden = true;
  expandBtn.addEventListener("click", () => setCollapsed(false));
  screen.append(expandBtn);

  // Subtle ephemeral mobile tip banner
  const tipEl = document.createElement("div");
  tipEl.id = "mobile-tip";
  tipEl.className = "mobile-tip";
  tipEl.setAttribute("role", "status");
  tipEl.setAttribute("data-viewer-ui", "");
  tipEl.hidden = true;
  screen.append(tipEl);

  function showTip(message, isError = false) {
    clearTimeout(tipTimer);
    tipEl.textContent = message;
    tipEl.dataset.error = String(Boolean(isError));
    tipEl.hidden = !message;
    if (message) {
      tipTimer = setTimeout(() => {
        tipEl.hidden = true;
      }, isError ? 4200 : 2200);
    }
  }

  // Collapsible Keyboard & Hotkey Drawer
  const drawer = document.createElement("section");
  drawer.id = "mobile-kbd-drawer";
  drawer.className = "mobile-kbd-drawer";
  drawer.setAttribute("aria-label", "远程键盘与快捷键");
  drawer.setAttribute("data-viewer-ui", "");
  drawer.hidden = true;
  drawer.innerHTML = `
    <div class="kbd-input-row">
      <input id="mobile-live-input" type="text" autocomplete="off" autocapitalize="off" autocorrect="off"
             spellcheck="false" enterkeyhint="send" placeholder="输入文字发送，空输入框按退格/回车直发远端…">
      <button id="mobile-live-send" type="button" class="kbd-key kbd-key-accent">发送</button>
      <button id="mobile-live-copy" type="button" class="kbd-key" title="仅写入电脑剪贴板，不自动按 Ctrl+V，适合微信等敏感窗口" hidden>仅复制</button>
      <button id="mobile-clip-pull" type="button" class="kbd-key" hidden>取剪贴板</button>
      <button id="mobile-kbd-close" type="button" class="kbd-key" aria-label="收起键盘">收起</button>
    </div>
    <div class="kbd-strip kbd-mod-row" role="group" aria-label="修饰键与方向键">
      <button type="button" class="kbd-key kbd-mod" data-mod="ControlLeft">Ctrl</button>
      <button type="button" class="kbd-key kbd-mod" data-mod="AltLeft">Alt</button>
      <button type="button" class="kbd-key kbd-mod" data-mod="ShiftLeft">Shift</button>
      <button type="button" class="kbd-key kbd-mod" data-mod="MetaLeft" id="mobile-meta-key">Win</button>
      <button type="button" class="kbd-key" data-key="Escape">Esc</button>
      <button type="button" class="kbd-key" data-key="Tab">Tab</button>
      <button type="button" class="kbd-key" data-key="Backspace">退格</button>
      <button type="button" class="kbd-key" data-key="Enter">回车</button>
      <button type="button" class="kbd-key" data-key="Delete">Del</button>
      <button type="button" class="kbd-key" data-key="ArrowLeft" aria-label="左方向键">←</button>
      <button type="button" class="kbd-key" data-key="ArrowUp" aria-label="上方向键">↑</button>
      <button type="button" class="kbd-key" data-key="ArrowDown" aria-label="下方向键">↓</button>
      <button type="button" class="kbd-key" data-key="ArrowRight" aria-label="右方向键">→</button>
      <button type="button" class="kbd-key" data-key="Home">Home</button>
      <button type="button" class="kbd-key" data-key="End">End</button>
      <button type="button" class="kbd-key" data-key="PageUp">PgUp</button>
      <button type="button" class="kbd-key" data-key="PageDown">PgDn</button>
    </div>
    <div class="kbd-strip kbd-combo-row" role="group" aria-label="常用组合键">
      <button type="button" class="kbd-key" data-combo="copy">复制</button>
      <button type="button" class="kbd-key" data-combo="paste">粘贴</button>
      <button type="button" class="kbd-key" data-combo="cut">剪切</button>
      <button type="button" class="kbd-key" data-combo="undo">撤销</button>
      <button type="button" class="kbd-key" data-combo="select-all">全选</button>
      <button type="button" class="kbd-key" data-combo="save">保存</button>
      <button type="button" class="kbd-key" data-combo="switch-app">切窗口</button>
      <button type="button" class="kbd-key" data-combo="desktop">桌面</button>
      <button type="button" class="kbd-key" data-combo="taskmgr" id="mobile-combo-taskmgr">任务管理</button>
      <button type="button" class="kbd-key kbd-key-warn" id="mobile-combo-sas" hidden>Ctrl+Alt+Del</button>
      <button type="button" class="kbd-key" id="mobile-fn-toggle" aria-expanded="false">F1–F12</button>
    </div>
    <div class="kbd-strip kbd-fn-row" id="mobile-fn-row" role="group" aria-label="功能键 F1 到 F12" hidden>
      ${Array.from({ length: 12 }, (_, i) => `<button type="button" class="kbd-key" data-key="F${i + 1}">F${i + 1}</button>`).join("")}
    </div>
  `;
  remote.append(drawer);

  // Bottom Control Toolbar
  const toolbar = document.createElement("div");
  toolbar.className = "phone-tools";
  toolbar.setAttribute("role", "group");
  toolbar.setAttribute("aria-label", "触控模式");
  toolbar.setAttribute("data-viewer-ui", "");

  const viewOnlyEl = document.createElement("span");
  viewOnlyEl.className = "phone-view-only";
  viewOnlyEl.textContent = "仅观看";
  toolbar.append(viewOnlyEl);

  function phoneButton(label, onClick) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "hud-btn";
    button.textContent = label;
    button.hidden = true;
    button.addEventListener("click", onClick);
    toolbar.append(button);
    return button;
  }
  const navigation = [
    ["BrowserBack", "返回"],
    ["Home", "桌面"],
    ["AppSwitch", "最近任务"],
  ].map(([code, label]) => {
    const button = phoneButton(label, () => {
      const info = getActiveSessionInfo();
      if (info.hostOS !== "android" || info.viewOnly || (code === "AppSwitch" && !info.androidRecents)) return;
      if (!sendMobileKey(code)) showTip("正在等待手机画面和控制权限", true);
    });
    button.dataset.androidKey = code;
    return button;
  });
  const pinchButton = phoneButton("双指控对方", () => {
    const next = !getActiveSessionInfo().remotePinch;
    if (!setRemotePinch(next)) {
      showTip("正在等待手机画面和控制权限", true);
      return;
    }
    showTip(next ? "双指滑动、捏合会操作对方手机" : "双指只缩放和移动本机画面");
  });
  pinchButton.id = "mobile-remote-pinch";

  const modes = [
    ["left", "左键"],
    ["right", "右键"],
    ["scroll", "滚动"],
    ["middle", "中键"],
  ];
  const modeButtons = modes.map(([mode, label]) => {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "hud-btn";
    btn.dataset.touchMode = mode;
    btn.textContent = label;
    btn.addEventListener("click", () => selectMode(mode));
    toolbar.append(btn);
    return btn;
  });

  function selectMode(mode) {
    setTouchMode(mode);
    for (const btn of modeButtons) {
      btn.setAttribute("aria-pressed", String(btn.dataset.touchMode === mode));
    }
  }

  const pointerBtn = document.createElement("button");
  pointerBtn.type = "button";
  pointerBtn.id = "mobile-pointer-style";
  pointerBtn.className = "hud-btn";
  pointerBtn.addEventListener("click", () => {
    const next = getPointerStyle() === "trackpad" ? "touch" : "trackpad";
    setPointerStyle(next);
    try { localStorage.setItem(POINTER_STORAGE_KEY, next); } catch {}
    showTip(next === "trackpad"
      ? "触控板模式：单指移光标，轻点左键，长按右键，双击按住拖动"
      : "直触模式：点哪按哪，双指轻点右键，双指捏合缩放/滚动");
  });
  toolbar.append(pointerBtn);

  const kbdBtn = document.createElement("button");
  kbdBtn.type = "button";
  kbdBtn.id = "mobile-keyboard";
  kbdBtn.className = "hud-btn";
  kbdBtn.textContent = "键盘";
  kbdBtn.setAttribute("aria-expanded", "false");
  kbdBtn.addEventListener("click", () => setDrawerOpen(!drawerOpen));
  toolbar.append(kbdBtn);

  // Preserve #android-type + .phone-text-dialog for multi-line CJK/Emoji clipboard paste
  const typeButton = document.createElement("button");
  typeButton.type = "button";
  typeButton.id = "android-type";
  typeButton.className = "hud-btn";
  typeButton.textContent = "输入";
  toolbar.append(typeButton);
  remote.append(toolbar);

  const dialog = document.createElement("dialog");
  dialog.className = "phone-text-dialog";
  dialog.setAttribute("aria-labelledby", "phone-text-title");
  dialog.innerHTML = `
    <form>
      <label id="phone-text-title" for="phone-text">发送文字到电脑</label>
      <textarea id="phone-text" rows="2" required autofocus placeholder="输入要发送的文字"></textarea>
      <p class="phone-text-hint">点「仅复制」后，可在电脑的输入框里右键粘贴。</p>
      <p role="alert" hidden></p>
      <div class="phone-actions">
        <button type="button" class="btn-ghost" data-dialog-action="cancel">取消</button>
        <button type="button" class="btn-subtle" data-dialog-action="copy-only">仅复制</button>
        <button type="submit" class="btn-primary">发送粘贴</button>
      </div>
    </form>`;
  document.body.append(dialog);
  const textField = dialog.querySelector("textarea");
  const textError = dialog.querySelector("[role=alert]");
  const copyOnlyButton = dialog.querySelector('[data-dialog-action="copy-only"]');
  const copyHint = dialog.querySelector(".phone-text-hint");
  function openTextDialog() {
    if (typeof dialog.showModal === "function") dialog.showModal();
    else dialog.setAttribute("open", "");
  }
  function closeTextDialog() {
    if (typeof dialog.close === "function") dialog.close();
    else dialog.removeAttribute("open");
    notifyBackState();
  }
  typeButton.addEventListener("click", () => {
    textError.hidden = true;
    openTextDialog();
    textField.focus();
    notifyBackState();
  });
  dialog.addEventListener("close", notifyBackState);
  dialog.querySelector('[data-dialog-action="cancel"]').addEventListener("click", () => closeTextDialog());
  copyOnlyButton.addEventListener("click", () => {
    if (!mobileTools(getActiveSessionInfo()).copyOnly) return;
    textError.hidden = true;
    const val = textField.value;
    if (!val) {
      textError.textContent = "请先输入文字";
      textError.hidden = false;
      return;
    }
    try {
      writeRemoteClipboardText(val);
      textField.value = "";
      closeTextDialog();
    } catch (error) {
      textError.textContent = error.message;
      textError.hidden = false;
    }
  });
  dialog.querySelector("form").addEventListener("submit", event => {
    event.preventDefault();
    try {
      pasteTypedText(textField.value);
      textField.value = "";
      closeTextDialog();
    } catch (error) {
      textError.textContent = error.message;
      textError.hidden = false;
    }
  });

  // Wire Keyboard Drawer Controls
  const liveInput = drawer.querySelector("#mobile-live-input");
  const liveSendBtn = drawer.querySelector("#mobile-live-send");
  const liveCopyBtn = drawer.querySelector("#mobile-live-copy");
  const clipPullBtn = drawer.querySelector("#mobile-clip-pull");
  const kbdCloseBtn = drawer.querySelector("#mobile-kbd-close");
  const metaKeyBtn = drawer.querySelector("#mobile-meta-key");
  const sasComboBtn = drawer.querySelector("#mobile-combo-sas");
  const taskMgrBtn = drawer.querySelector("#mobile-combo-taskmgr");
  const fnToggleBtn = drawer.querySelector("#mobile-fn-toggle");
  const fnRow = drawer.querySelector("#mobile-fn-row");
  const modButtons = Array.from(drawer.querySelectorAll(".kbd-mod[data-mod]"));

  function sendTextFromLiveInput() {
    const val = liveInput.value;
    if (!val) {
      if (sendMobileKey("Enter")) {
        showTip("已发送回车");
      }
      return;
    }
    const info = getActiveSessionInfo();
    if (canTypeAsciiText(val) && (!info.clipboardSupported || info.serviceMode)) {
      if (typeAsciiText(val)) {
        liveInput.value = "";
        showTip("已逐键输入到电脑");
      } else {
        showTip("发送按键失败，请检查连接", true);
      }
      return;
    }
    if (info.clipboardSupported) {
      try {
        pasteTypedText(val);
        liveInput.value = "";
        showTip("已发送文字到电脑");
      } catch (err) {
        if (canTypeAsciiText(val) && typeAsciiText(val)) {
          liveInput.value = "";
          showTip("已逐键输入到电脑");
        } else {
          showTip(err instanceof Error ? err.message : "发送文字失败", true);
        }
      }
      return;
    }
    if (canTypeAsciiText(val)) {
      if (typeAsciiText(val)) {
        liveInput.value = "";
        showTip("已逐键输入到电脑");
      }
    } else {
      showTip("对方系统暂不支持剪贴板，仅支持直接输入英文、数字与符号", true);
    }
  }

  liveSendBtn.addEventListener("click", () => {
    sendTextFromLiveInput();
    liveInput.focus();
  });

  liveCopyBtn.addEventListener("click", () => {
    if (!mobileTools(getActiveSessionInfo()).copyOnly) return;
    const val = liveInput.value;
    if (!val) {
      showTip("请先输入文字");
      return;
    }
    try {
      writeRemoteClipboardText(val);
      liveInput.value = "";
    } catch (err) {
      showTip(err instanceof Error ? err.message : "写入电脑剪贴板失败", true);
    }
  });

  liveInput.addEventListener("keydown", event => {
    if (event.isComposing) return;
    if (event.key === "Enter") {
      event.preventDefault();
      sendTextFromLiveInput();
    } else if (event.key === "Backspace" && !liveInput.value) {
      event.preventDefault();
      sendMobileKey("Backspace");
    } else if (event.key === "Escape") {
      event.preventDefault();
      sendMobileKey("Escape");
    } else if (event.key === "Tab") {
      event.preventDefault();
      sendMobileKey("Tab");
    }
  });

  clipPullBtn.addEventListener("click", async () => {
    clipPullBtn.disabled = true;
    try {
      const text = await readRemoteClipboardText();
      if (!text) {
        showTip("电脑剪贴板里没有纯文本");
        return;
      }
      liveInput.value = text;
      let copied = false;
      if (typeof onWriteClipboard === "function") {
        copied = Boolean(await Promise.resolve(onWriteClipboard(text)));
      } else if (navigator.clipboard?.writeText) {
        try {
          await navigator.clipboard.writeText(text);
          copied = true;
        } catch {}
      }
      showTip(copied ? "已将电脑剪贴板复制到手机" : "已读取到输入框，可长按复制");
    } catch (err) {
      showTip(err instanceof Error ? err.message : "读取电脑剪贴板失败", true);
    } finally {
      clipPullBtn.disabled = false;
    }
  });

  kbdCloseBtn.addEventListener("click", () => setDrawerOpen(false));

  modButtons.forEach(btn => {
    btn.addEventListener("click", () => {
      const code = btn.dataset.mod;
      const cur = getStickyModifiers()[code] || "off";
      const next = cur === "off" ? "once" : cur === "once" ? "locked" : "off";
      setStickyModifier(code, next);
    });
  });

  drawer.addEventListener("click", event => {
    const keyBtn = event.target.closest("[data-key]");
    if (keyBtn) {
      sendMobileKey(keyBtn.dataset.key);
      return;
    }
    const comboBtn = event.target.closest("[data-combo]");
    if (comboBtn) {
      const info = getActiveSessionInfo();
      const mac = info.hostOS === "darwin";
      const primary = mac ? "MetaLeft" : "ControlLeft";
      const combos = {
        copy: ["KeyC", [primary]],
        paste: ["KeyV", [primary]],
        cut: ["KeyX", [primary]],
        undo: ["KeyZ", [primary]],
        "select-all": ["KeyA", [primary]],
        save: ["KeyS", [primary]],
        "switch-app": ["Tab", [mac ? "MetaLeft" : "AltLeft"]],
        desktop: mac ? ["F11", []] : ["KeyD", ["MetaLeft"]],
        taskmgr: ["Escape", ["ControlLeft", "ShiftLeft"]],
      };
      const entry = combos[comboBtn.dataset.combo];
      if (entry) sendMobileKey(entry[0], entry[1]);
    }
  });

  sasComboBtn.addEventListener("click", () => {
    triggerRemoteSas();
  });

  fnToggleBtn.addEventListener("click", () => {
    fnRowOpen = !fnRowOpen;
    fnRow.hidden = !fnRowOpen;
    fnToggleBtn.setAttribute("aria-expanded", String(fnRowOpen));
  });

  function setDrawerOpen(open) {
    drawerOpen = Boolean(open);
    drawer.hidden = !drawerOpen;
    kbdBtn.setAttribute("aria-expanded", String(drawerOpen));
    kbdBtn.setAttribute("aria-pressed", String(drawerOpen));
    if (!drawerOpen) {
      liveInput.blur();
      clearStickyModifiers();
    }
    notifyBackState();
  }

  function setCollapsed(next) {
    collapsed = Boolean(next);
    remote.dataset.collapsed = String(collapsed);
    expandBtn.hidden = !collapsed;
    if (collapsed && drawerOpen) setDrawerOpen(false);
    notifyBackState();
  }

  function renderPointerButton() {
    const style = getPointerStyle();
    pointerBtn.dataset.pointerStyle = style;
    pointerBtn.textContent = style === "trackpad" ? "触控板" : "直触";
    pointerBtn.setAttribute("aria-pressed", String(style === "trackpad"));
  }

  function renderModifiers(mods) {
    modButtons.forEach(btn => {
      const state = mods[btn.dataset.mod] || "off";
      btn.dataset.modState = state;
      btn.setAttribute("aria-pressed", String(state !== "off"));
    });
  }

  function renderZoom(zoom) {
    const zoomed = zoom > 1.04;
    zoomBtn.hidden = !zoomed;
    if (zoomed) {
      zoomBtn.textContent = `${zoom.toFixed(1)}× 还原`;
    }
  }

  function syncSessionUi(info = getActiveSessionInfo()) {
    const active = info.active && !remote.hidden;
    const tools = mobileTools({ ...info, active });
    const { phone } = tools;
    remote.dataset.androidHost = String(phone);
    toolbar.setAttribute("aria-label", phone ? "远程手机操作" : "触控模式");
    viewOnlyEl.textContent = phone ? "仅观看 · 双指缩放画面" : "仅观看";
    for (const button of navigation) {
      button.hidden = button.dataset.androidKey === "AppSwitch" ? !tools.recents : !tools.navigation;
    }
    pinchButton.hidden = !tools.pinch;
    pinchButton.setAttribute("aria-pressed", String(Boolean(info.remotePinch)));
    for (const button of [...modeButtons, pointerBtn, kbdBtn]) button.hidden = !tools.desktop;
    typeButton.hidden = !tools.clipboard;
    clipPullBtn.hidden = !tools.clipboard;
    liveCopyBtn.hidden = copyOnlyButton.hidden = copyHint.hidden = !tools.copyOnly;
    if (!tools.clipboard && dialog.open) {
      closeTextDialog();
      textField.value = "";
    }
    if (phone && desktopPointerStyle === null) {
      desktopPointerStyle = getPointerStyle();
      setPointerStyle("touch");
      selectMode("left");
      clearStickyModifiers();
      if (drawerOpen) setDrawerOpen(false);
      liveInput.value = textField.value = "";
    } else if (!phone && desktopPointerStyle !== null) {
      setPointerStyle(desktopPointerStyle);
      desktopPointerStyle = null;
    }
    if (typeof onKeepScreenOn === "function") {
      onKeepScreenOn(active);
    }
    if (!active) {
      if (drawerOpen) setDrawerOpen(false);
      if (collapsed) setCollapsed(false);
      if (dialog.open) closeTextDialog();
      if (orientationOverridden && typeof onSetOrientation === "function") {
        orientationOverridden = false;
        landscapeLocked = false;
        if (rotateBtn) {
          rotateBtn.textContent = "横屏";
          rotateBtn.setAttribute("aria-pressed", "false");
        }
        onSetOrientation("auto");
      }
      selectMode("left");
      liveInput.value = "";
      textField.value = "";
      renderZoom(1);
    } else {
      const mac = info.hostOS === "darwin";
      metaKeyBtn.textContent = mac ? "Cmd" : "Win";
      sasComboBtn.hidden = !tools.windows;
      taskMgrBtn.hidden = !tools.windows;
      if (info.viewOnly && drawerOpen) setDrawerOpen(false);
    }
    notifyBackState();
  }

  function hasOpenOverlayOrSession() {
    return Boolean(
      document.querySelector("#alias-backdrop:not([hidden])") ||
      dialog.open ||
      drawerOpen ||
      (qualityPopover && !qualityPopover.hidden) ||
      !remote.hidden
    );
  }

  function notifyBackState() {
    if (typeof onBackStateChange === "function") {
      onBackStateChange(hasOpenOverlayOrSession());
    }
  }

  function handleBack() {
    if (document.querySelector("#alias-backdrop:not([hidden])")) {
      document.querySelector("#close-alias")?.click();
      return true;
    }
    if (dialog.open) {
      closeTextDialog();
      return true;
    }
    if (drawerOpen) {
      setDrawerOpen(false);
      return true;
    }
    if (qualityPopover && !qualityPopover.hidden) {
      qualityPopover.hidden = true;
      notifyBackState();
      return true;
    }
    if (collapsed && !remote.hidden) {
      setCollapsed(false);
      return true;
    }
    return disconnectActiveSession();
  }

  window.addEventListener("linzhuo-viewport-change", ({ detail }) => {
    renderZoom(detail?.zoom ?? getViewportZoom());
  });
  window.addEventListener("linzhuo-pointer-style-change", renderPointerButton);
  window.addEventListener("linzhuo-modifiers-change", ({ detail }) => renderModifiers(detail || {}));
  window.addEventListener("linzhuo-session-change", ({ detail }) => syncSessionUi(detail));

  const aliasBackdrop = document.querySelector("#alias-backdrop");
  if (aliasBackdrop && onBackStateChange) {
    new MutationObserver(notifyBackState).observe(aliasBackdrop, { attributes: true, attributeFilter: ["hidden"] });
  }

  new MutationObserver(() => {
    if (remote.hidden) {
      syncSessionUi(getActiveSessionInfo());
    } else {
      if (remote.dataset.textInput !== "true" && dialog.open) {
        closeTextDialog();
        textField.value = "";
      }
      notifyBackState();
    }
  }).observe(remote, { attributes: true, attributeFilter: ["hidden", "data-text-input", "data-view-only"] });

  // Restore saved pointer style (default "touch" so first-time UX & existing tests remain direct touch)
  try {
    const saved = localStorage.getItem(POINTER_STORAGE_KEY);
    if (saved === "trackpad" || saved === "touch") {
      setPointerStyle(saved);
    }
  } catch {}
  selectMode("left");
  renderPointerButton();
  renderModifiers(getStickyModifiers());
  renderZoom(getViewportZoom());
  syncSessionUi(getActiveSessionInfo());

  const api = { handleBack, setDrawerOpen, setCollapsed, showTip };
  window.__linzhuoMobileControls = api;
  return api;
}
