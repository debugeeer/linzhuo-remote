import { hasOwn, timeoutSignal } from "./compat.js";
import { pairingFingerprint, unattendedNetworkNote } from "./connection-status.js";
import { displayDeviceName, getDeviceAlias, onAliasesChange, setDeviceAlias } from "./aliases.js";
import { initializeInteractions, installDeviceSearch } from "./ui-interactions.js";
import { initializeWake, updateWake } from "./wake.js";
import { updateTargetShare } from "./file-inbox.js";
import { initializeUpdates, setSyncPeerCount, setUpdateBusy } from "./updates.js";
import { initializeLanLogs, logClient } from "./logs.js";
import { mountAccess } from "./access-settings.js";
import { openRemoteTerminal } from "./terminal-panel.js";
import { initLibrary, decorateDevice, arrange, rememberSeen, applyLibraryFilter, prepareDeviceEditor } from "./device-library.js";
import { createRelayControls } from "./relay.js";
import {
  SHORTCUT_LABELS, SHORTCUT_SLOTS, formatShortcut, loadShortcuts, platformShortcuts,
  resetShortcuts, sameShortcut, saveShortcuts, setShortcutRecording, shortcutFromEvent,
  syncNativeSwitchShortcuts,
} from "./shortcuts.js";
import {
  CROSS_OS_MODES, loadCrossOSKeymap, loadCrossOSWheelInvert,
  saveCrossOSKeymap, saveCrossOSWheelInvert,
} from "./keymap.js";

const launchParams = new URLSearchParams(location.hash.slice(1));
export const desktopKey = launchParams.get("desktop");
const shareKey = launchParams.get("share");
const nearbyOnly = !desktopKey && !shareKey && window.linzhuoPhoneHost?.nearby === true;
// The peer may take up to 22 seconds to approve a nearby connection.
const discoveryRequestTimeout = 28000;
const localBar = document.querySelector("#local-bar");
const workspaceFooter = document.querySelector("#workspace-footer");
const cliManualHost = document.querySelector("#cli-manual-host");
const deviceCount = document.querySelector("#device-count");
const nearby = document.querySelector("#nearby");
const localName = document.querySelector("#local-name");
const localNameView = document.querySelector("#local-name-view");
const localNameEditBtn = document.querySelector("#local-name-edit");
const localNameForm = document.querySelector("#local-name-form");
const localNameInput = document.querySelector("#local-name-input");
const localNameSaveBtn = document.querySelector("#local-name-save");
const localNameCancelBtn = document.querySelector("#local-name-cancel");
const localState = document.querySelector("#local-state");
const localStateText = document.querySelector("#local-state-text");
const deviceList = document.querySelector("#device-list");
const overlayNotice = document.querySelector("#overlay-notice");
const emptyDevices = document.querySelector("#empty-devices");
const emptyTitle = document.querySelector("#empty-title");
const emptyDetail = document.querySelector("#empty-detail");
const ffmpegProgressBox = document.querySelector("#ffmpeg-progress-box");
const ffmpegProgress = document.querySelector("#ffmpeg-progress");
const ffmpegProgressLabel = document.querySelector("#ffmpeg-progress-label");
const formatMB = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const outgoing = document.querySelector("#outgoing");
const outgoingState = document.querySelector("#outgoing-state");
const cancelButton = document.querySelector("#cancel-request");
const connectError = document.querySelector("#error");
const discoveryError = document.querySelector("#discovery-error");
const relayNotice = document.querySelector("#relay-notice");
const relayTab = document.querySelector('[data-settings-tab="relay"]');
const requestFeedback = document.querySelector("#request-feedback");
const connectButton = document.querySelector("#connect");
const hostSettings = document.querySelector("#host-settings");
const hostSettingsDesc = document.querySelector("#host-settings-desc");
const hostShareControlsSlot = document.querySelector("#host-share-controls-slot");
const openNetworkSettingsBtn = document.querySelector("#open-network-settings");
const hostPortRow = document.querySelector("#host-port-row");
const hostPort = document.querySelector("#host-port");
const hostListenAddress = document.querySelector("#host-listen-address");
const hostNetworkForm = document.querySelector("#host-network-form");
const hostNetworkBadge = document.querySelector("#host-network-badge");
const hostNetworkScope = document.querySelector("#host-network-scope");
const hostNetworkSegButtons = [...document.querySelectorAll(".scope-seg-btn[data-scope-value]")];
const hostNetworkCIDRsRow = document.querySelector("#host-network-cidrs-row");
const hostNetworkCIDRs = document.querySelector("#host-network-cidrs");
const hostNetworkSave = document.querySelector("#host-network-save");
const hostNetworkNote = document.querySelector("#host-network-note");
const hostNetworkFeedback = document.querySelector("#host-network-feedback");
const rememberedControllersRow = document.querySelector("#remembered-controllers-row");
const rememberedControllersLabel = document.querySelector("#remembered-controllers-label");
const pairingAddressRow = document.querySelector("#host-pairing-address-row");
const pairingAddress = document.querySelector("#host-pairing-address");
const shareOnLaunchRow = document.querySelector("#share-on-launch-row");
const shareOnLaunch = document.querySelector("#share-on-launch");
const forgetControllers = document.querySelector("#forget-controllers");
const startButton = document.querySelector("#host-start");
const stopButton = document.querySelector("#host-stop");
const hostCopyQuick = document.querySelector("#host-copy-quick");
const hostQuickFeedback = document.querySelector("#host-quick-feedback");
const hostError = document.querySelector("#host-error");
const hostLink = document.querySelector("#host-link");
const hostLinkEmpty = document.querySelector("#host-link-empty");
const hostInvite = document.querySelector("#host-invite");
const copyButton = document.querySelector("#host-copy");
const copyFeedback = document.querySelector("#copy-feedback");
const incoming = document.querySelector("#incoming");
const requesterName = document.querySelector("#requester-name");
const requesterAddress = document.querySelector("#requester-address");
const allowButton = document.querySelector("#allow-request");
const allowOnceButton = document.querySelector("#allow-once");
const rejectButton = document.querySelector("#reject-request");
const approvalError = document.querySelector("#approval-error");
const windowControls = document.querySelector("#window-controls");
const dragRegion = document.querySelector("#title-drag");
const brandDragRegion = document.querySelector("#brand-drag");


const openSettingsBtn = document.querySelector("#open-settings");
const closeSettingsBtn = document.querySelector("#close-settings");
const settingsBackdrop = document.querySelector("#settings-backdrop");
const settingsModal = document.querySelector("#settings-modal");
const settingsNav = document.querySelector("#settings-nav");
const settingsNavButtons = [...document.querySelectorAll(".settings-nav-item[data-settings-tab]")];
const settingsPanes = [...document.querySelectorAll(".settings-pane[data-settings-pane]")];
const navHostDot = document.querySelector("#nav-host-dot");
const deviceNameDefaultTag = document.querySelector("#device-name-default-tag");
const settingsNameForm = document.querySelector("#settings-name-form");
const settingsNameInput = document.querySelector("#settings-name-input");
const settingsNameSaveBtn = document.querySelector("#settings-name-save");
const settingsNameResetBtn = document.querySelector("#settings-name-reset");
const settingsNameMsg = document.querySelector("#settings-name-msg");
const aliasBackdrop = document.querySelector("#alias-backdrop");
const closeAliasBtn = document.querySelector("#close-alias");
const aliasOrigin = document.querySelector("#alias-origin");
const aliasForm = document.querySelector("#alias-form");
const aliasInput = document.querySelector("#alias-input");
const aliasResetBtn = document.querySelector("#alias-reset");
const quitAppBtn = document.querySelector("#app-quit");
const openLogsBtn = document.querySelector("#open-logs");
const micSection = document.querySelector("#mic-settings");
const micBadge = document.querySelector("#mic-badge");
const micStatus = document.querySelector("#mic-status");
const micActions = document.querySelector("#mic-actions");
const installVBCableBtn = document.querySelector("#install-vbcable");
const micInstallMsg = document.querySelector("#mic-install-msg");
const openVBCableBtn = document.querySelector("#open-vbcable");
const hostAudioSection = document.querySelector("#host-audio-settings");
const hostMuteSpeakerToggle = document.querySelector("#host-mute-speaker-toggle");
const hostMuteSpeakerMsg = document.querySelector("#host-mute-speaker-msg");
const headlessSection = document.querySelector("#headless-settings");
const headlessBadge = document.querySelector("#headless-badge");
const headlessStatus = document.querySelector("#headless-status");
const headlessMsg = document.querySelector("#headless-msg");
const headlessSetupSvcBtn = document.querySelector("#headless-setup-svc");
const headlessSetupAllBtn = document.querySelector("#headless-setup-all");
const headlessRepairSvcBtn = document.querySelector("#headless-repair-svc");
const headlessInstallVDDBtn = document.querySelector("#headless-install-vdd");
const headlessUninstallSvcBtn = document.querySelector("#headless-uninstall-svc");
const macPermSection = document.querySelector("#mac-permissions-settings");
const macPermBadge = document.querySelector("#mac-perm-badge");
const macPermStatus = document.querySelector("#mac-perm-status");
const macPermScreenState = document.querySelector("#mac-perm-screen-state");
const macPermAccessState = document.querySelector("#mac-perm-access-state");
const macPermScreenBtn = document.querySelector("#mac-perm-screen-btn");
const macPermAccessBtn = document.querySelector("#mac-perm-access-btn");
const macPermBanner = document.querySelector("#mac-perm-banner");
const macPermBannerTitle = document.querySelector("#mac-perm-banner-title");
const macPermBannerDesc = document.querySelector("#mac-perm-banner-desc");
const macPermBannerScreenBtn = document.querySelector("#mac-perm-banner-screen");
const macPermBannerAccessBtn = document.querySelector("#mac-perm-banner-access");
const macPermBannerRelaunchBtn = document.querySelector("#mac-perm-banner-relaunch");
const macPermBannerResetBtn = document.querySelector("#mac-perm-banner-reset");
const macPermBannerDismissBtn = document.querySelector("#mac-perm-banner-dismiss");
const macPermFooterActions = document.querySelector("#mac-perm-footer-actions");
const macPermRelaunchBtn = document.querySelector("#mac-perm-relaunch-btn");
const macPermResetBtn = document.querySelector("#mac-perm-reset-btn");
let macPermBannerDismissed = false;
let macPermAttempted = false;
const autoStartDesc = document.querySelector("#autostart-desc");
const trayDesc = document.querySelector("#tray-desc");
const shortcutSlotButtons = [...document.querySelectorAll(".shortcut-key-btn[data-shortcut-slot]")];
const shortcutResetBtn = document.querySelector("#shortcut-reset");
const shortcutError = document.querySelector("#shortcut-error");
const platformShortcutsOs = document.querySelector("#platform-shortcuts-os");
const keymapModeTag = document.querySelector("#keymap-mode-tag");
const keymapModeButtons = [...document.querySelectorAll(".keymap-opt[data-keymap-mode]")];
const keymapWheelInvertToggle = document.querySelector("#keymap-wheel-invert");
const autoStartRow = document.querySelector("#autostart-row");
const autoStartToggle = document.querySelector("#autostart-toggle");
const autoStartError = document.querySelector("#autostart-error");

const openManualBtn = document.querySelector("#open-manual");
const openManualEmptyBtn = document.querySelector("#open-manual-empty");
const closeManualBtn = document.querySelector("#close-manual");
const manualBackdrop = document.querySelector("#manual-backdrop");
const manualContent = document.querySelector("#manual-content");
const inviteInput = document.querySelector("#invite");

const localLabels = {
  idle: "被控已暂停",
  starting: "正在启动",
  waiting: "可接收连接",
  connected: "正在被控制",
  stopping: "正在暂停",
};

let status = { state: "starting", devices: [] };
let statusVersion = 0;
let timer = 0;
let refreshing = false;
let devices = [];
let connectedDeviceIds = new Set();
let onSelectConnected = null;
let onDevicesChange = null;
let onOpenFileManager = null;
let onCloseFileManager = null;
let connectHandler = null;
let viewerActive = false;
let connectionRequest = null;
let approval = null;
let observedRequest = "";
let requestFeedbackTimer = 0;
let hostAction = "";
let hostActionError = "";
let networkSnapshot = "";
let relayControls;
let micInstalling = false;
let headlessBusy = false;
let localNameEditing = false;
let localNameSaving = false;
let aliasTarget = null;
let commitProfile;
let initialized = false;
let pageAvailable = true;
let viewerShortcuts = loadShortcuts();
let recordingSlot = "";
let activeSettingsTab = "general";
let videoCodecController = null;

export function syncVideoCodecSettings() {
  videoCodecController?.syncStatus();
}

const scopeLabels = {
  private: "局域网与组网",
  lan: "仅直连局域网",
  custom: "自定义网段",
};

let accessControls;
function setSettingsTab(tab) {
  let target = tab || activeSettingsTab || "general";
  if (!desktopKey && !(shareKey && ((accessControls && target === "host") ||
      (relayControls && target === "relay")))) target = "input";
  if (target === "relay" && !relayControls) target = "general";
  activeSettingsTab = target;
  for (const btn of settingsNavButtons) {
    btn.setAttribute("aria-selected", String(btn.dataset.settingsTab === target));
  }
  for (const pane of settingsPanes) {
    pane.hidden = pane.dataset.settingsPane !== target;
  }
  relayControls?.setVisible(!settingsBackdrop.hidden && target === "relay");
  if (!settingsBackdrop.hidden) {
    accessControls?.load(target);
    if (target === "host") void syncHostAudioMute();
  }
}

let hostAudioMuteSaving = false;
async function syncHostAudioMute() {
  if (!hostAudioSection || !hostMuteSpeakerToggle || !(desktopKey || shareKey)) {
    return;
  }
  try {
    const res = await hostRequest("audio-mute", null, timeoutSignal(5000));
    if (res?.supported === false) {
      hostAudioSection.hidden = true;
      return;
    }
    hostAudioSection.hidden = false;
    if (!hostAudioMuteSaving) {
      hostMuteSpeakerToggle.checked = res?.muteLocalSpeaker !== false;
      hostMuteSpeakerToggle.disabled = false;
    }
  } catch {
    // Keep default UI state if endpoint is unavailable on older shells.
  }
}

function renderKeymapControls() {
  const mode = loadCrossOSKeymap();
  const invert = loadCrossOSWheelInvert();
  if (keymapModeTag) {
    keymapModeTag.textContent = mode === CROSS_OS_MODES.physical ? "物理键位" : "快捷键习惯";
  }
  for (const btn of keymapModeButtons) {
    btn.setAttribute("aria-checked", String(btn.dataset.keymapMode === mode));
  }
  if (keymapWheelInvertToggle) {
    keymapWheelInvertToggle.checked = invert;
  }
}

function renderShortcutControls() {
  for (const btn of shortcutSlotButtons) {
    const slot = btn.dataset.shortcutSlot;
    if (!slot) {
      continue;
    }
    btn.dataset.recording = String(recordingSlot === slot);
    btn.textContent = recordingSlot === slot ? "请按下快捷键…" : formatShortcut(viewerShortcuts[slot]);
  }
  const keys = platformShortcuts();
  if (platformShortcutsOs) {
    platformShortcutsOs.textContent = keys.os === "darwin" ? "macOS" : (keys.os === "linux" ? "Linux" : "Windows");
  }
}

function stopShortcutRecording(clearErr = false) {
  if (recordingSlot) {
    recordingSlot = "";
    setShortcutRecording(false);
    renderShortcutControls();
  }
  if (clearErr) {
    showMessage(shortcutError);
  }
}

function beginShortcutRecording(slot) {
  if (recordingSlot === slot) {
    stopShortcutRecording(true);
    return;
  }
  recordingSlot = slot;
  setShortcutRecording(true);
  showMessage(shortcutError);
  renderShortcutControls();
}

function setSettingsOpen(open, tab = "") {
  if (settingsBackdrop) {
    settingsBackdrop.hidden = !open;
    if (open) {
      setSettingsTab(tab || activeSettingsTab);
      closeSettingsBtn?.focus();
      viewerShortcuts = loadShortcuts();
      renderShortcutControls();
      renderKeymapControls();
      showMessage(shortcutError);
      showMessage(settingsNameMsg);
      showMessage(hostNetworkFeedback);
      showMessage(hostMuteSpeakerMsg);
      if (settingsNameInput) {
        settingsNameInput.value = status.customName || status.name || "";
      }
      videoCodecController?.syncStatus();
      void syncAutoStart();
      if (activeSettingsTab === "host") {
        void syncHostAudioMute();
      }
    } else {
      relayControls?.setVisible(false);
      stopShortcutRecording(true);
      openSettingsBtn?.focus();
    }
  }
}

function setLocalNameEditing(editing) {
  localNameEditing = Boolean(editing);
  if (localNameView) {
    localNameView.hidden = localNameEditing;
  }
  if (localNameForm) {
    localNameForm.hidden = !localNameEditing;
  }
  if (localNameEditing && localNameInput) {
    localNameInput.value = status.customName || status.name || "";
    localNameInput.focus();
    localNameInput.select();
  }
}

function openAliasModal(device, options = {}) {
  if (!aliasBackdrop || !aliasInput || !device) {
    return;
  }
  aliasTarget = device;
  const currentAlias = getDeviceAlias(device);
  if (aliasOrigin) {
    const library = !nearbyOnly && Boolean(desktopKey || shareKey);
    aliasOrigin.textContent = library
      ? (device.name || "未知设备")
      : [device.name || "未知设备", device.address].filter(Boolean).join(" · ");
  }
  aliasInput.value = currentAlias;
  if (aliasResetBtn) {
    aliasResetBtn.hidden = !currentAlias;
  }
  commitProfile = prepareDeviceEditor(device, {
    ...options, admin: Boolean(desktopKey), connected: connectedDeviceIds.has(device.id),
    lookup: () => devices.find(d => device.id ? d.id === device.id : d.mac === device.mac),
    close: closeAliasModal,
    exit: relayControls ? current => { setSettingsOpen(true, "relay"); relayControls.selectDevice(current); } : null,
  });
  aliasBackdrop.hidden = false;
  aliasForm.querySelector(".modal-body").scrollTop = 0;
  aliasInput.focus();
  aliasInput.select();
}

function closeAliasModal() {
  aliasTarget = null;
  commitProfile = null;
  if (aliasBackdrop) {
    aliasBackdrop.hidden = true;
  }
}

async function saveLocalDeviceName(rawName, feedbackEl = null) {
  if (localNameSaving) {
    return;
  }
  localNameSaving = true;
  if (localNameSaveBtn) {
    localNameSaveBtn.disabled = true;
  }
  if (settingsNameSaveBtn) {
    settingsNameSaveBtn.disabled = true;
  }
  if (settingsNameResetBtn) {
    settingsNameResetBtn.disabled = true;
  }
  const version = ++statusVersion;
  try {
    const next = await hostRequest("name", { name: String(rawName || "").trim() }, timeoutSignal(8000));
    if (version === statusVersion) {
      statusVersion++;
      updateStatus(next);
    }
    setLocalNameEditing(false);
    if (settingsNameInput) {
      settingsNameInput.value = next.customName || next.name || "";
    }
    if (feedbackEl) {
      feedbackEl.dataset.error = "false";
      showMessage(feedbackEl, next.customName
        ? `已将本机名称修改为「${next.name}」，并已同步广播给局域网设备。`
        : `已恢复默认系统电脑名「${next.name}」。`);
    }
  } catch (error) {
    const msg = errorText(error, "保存本机设备名称失败，请重试。");
    if (feedbackEl) {
      feedbackEl.dataset.error = "true";
      showMessage(feedbackEl, msg);
    } else {
      showMessage(connectError, msg);
    }
  } finally {
    localNameSaving = false;
    if (localNameSaveBtn) {
      localNameSaveBtn.disabled = false;
    }
    if (settingsNameSaveBtn) {
      settingsNameSaveBtn.disabled = false;
    }
    if (settingsNameResetBtn) {
      settingsNameResetBtn.disabled = false;
    }
    void refresh();
  }
}

async function syncAutoStart() {
  if (!desktopKey || typeof window.linzhuoAutoStart !== "function" || !autoStartRow || !autoStartToggle) {
    return;
  }
  autoStartRow.hidden = false;
  showMessage(autoStartError);
  try {
    autoStartToggle.checked = Boolean(await window.linzhuoAutoStart("status", desktopKey));
  } catch (error) {
    showMessage(autoStartError, errorText(error, "无法读取开机自启状态"));
  }
}

function setManualOpen(open) {
  if (manualBackdrop) {
    manualBackdrop.hidden = !open;
    const manualErr = document.querySelector("#manual-connect-error");
    if (manualErr && !open) {
      showMessage(manualErr);
    }
    if (open) {
      inviteInput?.focus();
    }
  }
}

function showMessage(element, message = "") {
  if (element && element.textContent !== message) {
    element.textContent = message;
  }
  if (element) {
    element.hidden = !message;
  }
}

function errorText(error, fallback) {
  return error instanceof Error && error.name === "Error" ? error.message : fallback;
}

function windowAction(action) {
  if (typeof window.lanremoteWindow === "function") {
    void Promise.resolve(window.lanremoteWindow(action)).catch(() => {});
  }
}

function isMacPlatform() {
  return window.__linzhuoPlatform === "darwin"
    || status.platform === "darwin"
    || /Mac/i.test(navigator.platform || "");
}

function applyPlatformUI() {
  if (!isMacPlatform()) {
    return;
  }
  document.body.dataset.platform = "darwin";
  if (autoStartDesc) {
    autoStartDesc.textContent = "登录 macOS 时自动运行邻桌并常驻顶部菜单栏";
  }
  if (trayDesc) {
    trayDesc.textContent = "点击窗口左上角关闭按钮时，邻桌会常驻顶部菜单栏继续待命，随时接收局域网远控请求。";
  }
}

function installWindowControls() {
  applyPlatformUI();
  if (typeof window.lanremoteWindow !== "function") {
    return;
  }
  for (const el of [dragRegion, brandDragRegion]) {
    if (el && !el.dataset.dragBound) {
      el.dataset.dragBound = "true";
      el.addEventListener("pointerdown", (event) => {
        if (event.button === 0 && event.isPrimary) {
          windowAction("drag");
        }
      });
      el.addEventListener("dblclick", () => windowAction("toggleMaximize"));
    }
  }
  if (window.__linzhuoPlatform === "darwin") {
    windowControls.hidden = true;
    return;
  }
  if (!windowControls.hidden) {
    return;
  }
  windowControls.hidden = false;
  for (const button of windowControls.querySelectorAll("button")) {
    button.addEventListener("click", () => windowAction(button.dataset.windowAction));
  }
}

function updateButtons() {
  const requesting = Boolean(connectionRequest);
  for (const button of deviceList.querySelectorAll("button.device-card")) {
    const isConnected = connectedDeviceIds.has(button.dataset.device);
    button.parentElement.classList.toggle("is-connected", isConnected);
    if (button.disabled !== (requesting && !isConnected)) button.disabled = requesting && !isConnected;
    const badge = button.querySelector(".device-connect");
    if (badge && badge.textContent !== (isConnected ? "切换" : "连接")) {
      badge.textContent = isConnected ? "切换" : "连接";
    }
  }
  connectButton.disabled = requesting;
  setUpdateBusy(viewerActive || requesting || status.state === "connected" || Boolean(status.request));
}

export function setViewerActive(active, deviceIds = []) {
  viewerActive = active;
  connectedDeviceIds = new Set(deviceIds);
  for (const label of deviceList.querySelectorAll("[data-device-quality]")) {
    if (!connectedDeviceIds.has(label.dataset.deviceQuality)) label.textContent = "";
  }
  if (connectionRequest && connectedDeviceIds.has(connectionRequest.deviceId)) {
    endOutgoing();
  }
  if (active) {
    setManualOpen(false);
    setSettingsOpen(false);
    closeAliasModal();
    setLocalNameEditing(false);
    onCloseFileManager?.();
  }
  updateButtons();
}

const MORE_DOTS_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"></circle><circle cx="12" cy="12" r="1.8"></circle><circle cx="19" cy="12" r="1.8"></circle></svg>';
const FILES_FOLDER_SVG = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path></svg>';

function osIconSVG(os) {
  switch (os) {
    case "windows":
      return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linejoin="round" aria-hidden="true"><rect x="3.5" y="4.5" width="7.5" height="6.5" rx="1"></rect><rect x="13" y="4.5" width="7.5" height="6.5" rx="1"></rect><rect x="3.5" y="13" width="7.5" height="6.5" rx="1"></rect><rect x="13" y="13" width="7.5" height="6.5" rx="1"></rect></svg>';
    case "darwin":
      return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="5" width="16" height="11" rx="1.8"></rect><path d="M2 18.5h20"></path></svg>';
    case "linux":
      return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="14" rx="2"></rect><path d="M7.5 9.5l3 2.5-3 2.5M12.5 14.5h4"></path></svg>';
    case "android":
    case "ios":
    case "harmony":
      return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="7" y="2.8" width="10" height="18.4" rx="2.2"></rect><line x1="11" y1="18" x2="13" y2="18"></line></svg>';
    default:
      return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="13" rx="2"></rect><path d="M8 20h8M12 17v3"></path></svg>';
  }
}

let showingRuntimeProgress = false;
function updateDevices(next, forceRender = false) {
  const library = !nearbyOnly && Boolean(desktopKey || shareKey);
  const progressChanged = showingRuntimeProgress !== Boolean(status.runtimeProgress);
  showingRuntimeProgress = Boolean(status.runtimeProgress);
  if (library) {
    initLibrary(deviceList, showNearbyCount, openAliasModal);
    rememberSeen(next);
  }
  const labeled = next.map((device) => ({
    ...device,
    displayName: displayDeviceName(device),
  }));
  const same = (device, old) => old && device.id === old.id && device.name === old.name &&
    device.displayName === old.displayName && device.address === old.address &&
    (device.mac || "") === (old.mac || "") && (device.link || "") === (old.link || "") &&
    ["os", "appVersion", "proxyPort", "paired"].every(key => device[key] === old[key]);
  const unchanged = !forceRender && labeled.length === devices.length &&
    labeled.every((device, index) => same(device, devices[index]));
  if (unchanged) {
    if (library && progressChanged) applyLibraryFilter();
    onDevicesChange?.(devices);
    return;
  }

  const reuse = library && !forceRender;
  const prior = reuse ? new Map(devices.map(d => [d.id, d])) : null;
  const mounted = reuse ? new Map(Array.from(deviceList.children, el => [el.dataset.peerKey, el])) : null;
  devices = labeled;
  const cards = [];
  for (const device of devices) {
    if (reuse && same(device, prior.get(device.id)) && mounted.has(device.id)) {
      cards.push(mounted.get(device.id));
      continue;
    }
    const item = document.createElement("li");
    item.className = "device-item";

    const button = document.createElement("button");
    button.className = "device-card";
    button.type = "button";
    button.dataset.device = device.id;
    button.title = device.displayName !== device.name
      ? `${device.displayName}（原名：${device.name}）`
      : device.name;

    const icon = document.createElement("span");
    icon.className = "computer-icon";
    icon.setAttribute("aria-hidden", "true");
    if (device.os) icon.dataset.os = device.os;
    icon.innerHTML = osIconSVG(device.os);
    const label = document.createElement("span");
    const nameRow = document.createElement("span");
    nameRow.className = "device-name-row";
    const name = document.createElement("span");
    name.className = "device-name";
    name.textContent = device.displayName;
    nameRow.append(name);
    const addressRow = document.createElement("span");
    addressRow.className = "device-address-row";
    const address = document.createElement("span");
    address.className = "device-address";
    address.textContent = device.address;
    addressRow.append(address);
    if (device.link === "vpn" || device.link === "routed") {
      const tag = document.createElement("span");
      tag.className = "device-link-tag";
      tag.textContent = device.link === "vpn" ? "组网" : "跨网段";
      addressRow.append(tag);
    }
    label.append(nameRow, addressRow);
    const connect = document.createElement("span");
    connect.className = "device-connect";
    connect.textContent = "连接";
    button.append(icon, label, connect);

    const renameBtn = document.createElement("button");
    renameBtn.className = "device-rename";
    renameBtn.type = "button";
    renameBtn.dataset.renameDevice = device.id;
    renameBtn.innerHTML = MORE_DOTS_SVG;
    renameBtn.title = library ? "编辑备注、分组和设备偏好" : "编辑备注名";
    renameBtn.setAttribute("aria-haspopup", "dialog");
    renameBtn.setAttribute("aria-label", device.displayName + " · " + renameBtn.title);

    const isDesktopPeer = Boolean(device.id) && device.os !== "android" && device.os !== "ios";
    if (isDesktopPeer && (device.paired === true || Boolean(device.address)) && (library || desktopKey)) {
      const tools = document.createElement("div");
      tools.className = "device-item-tools";
      if (library) {
        const filesBtn = document.createElement("button");
        filesBtn.className = "device-files-btn";
        filesBtn.type = "button";
        filesBtn.dataset.filesDevice = device.id;
        filesBtn.innerHTML = FILES_FOLDER_SVG + "<span>文件</span>";
        filesBtn.title = "打开无画面双栏文件管理器（不占视频和显卡）";
        filesBtn.setAttribute("aria-haspopup", "dialog");
        filesBtn.setAttribute("aria-label", device.displayName + " · 文件管理（无画面）");
        tools.append(filesBtn);
      }
      if (desktopKey) {
        const termBtn = document.createElement("button");
        termBtn.className = "device-terminal-btn";
        termBtn.type = "button";
        termBtn.dataset.terminalDevice = device.id;
        termBtn.textContent = "终端";
        termBtn.title = "打开免 SSH 远程终端";
        termBtn.setAttribute("aria-label", device.displayName + " · 打开远程终端");
        tools.append(termBtn);
      }
      tools.append(renameBtn);
      item.append(button, tools);
    } else {
      item.append(button, renameBtn);
    }
    if (library) decorateDevice(item, label, device);
    cards.push(item);
  }
  if (library) arrange(deviceList, devices, cards, () => { updateDevices(devices,true); updateButtons(); });
  else deviceList.replaceChildren(...cards);
  onDevicesChange?.(devices);
}

function showRequestFeedback(message = "", warn = false) {
  clearTimeout(requestFeedbackTimer);
  requestFeedback.classList.toggle("alert-warn", warn);
  showMessage(requestFeedback, message);
  if (message) {
    requestFeedbackTimer = setTimeout(() => showMessage(requestFeedback), 8000);
  }
}

function renderIncoming(request) {
  incoming.hidden = !request;
  if (!request) {
    if (observedRequest && !approval) {
      showRequestFeedback(approvalError.textContent || `来自 ${requesterName.textContent} 的请求已结束，如需连接请对方重试。`, true);
    }
    observedRequest = "";
  } else {
    if (request.id !== observedRequest) {
      requesterName.textContent = request.name;
      requesterAddress.textContent = request.link === "vpn"
        ? `${request.address} · 私有组网（需确认）`
        : request.link === "routed"
        ? `${request.address} · 跨网段（需确认）`
        : request.address;
      observedRequest = request.id;
      showRequestFeedback();
      showMessage(approvalError);
      windowAction("attention");
    }
    allowButton.disabled = Boolean(approval);
    allowButton.textContent = request.canRemember ? "允许并记住" : "允许本次连接";
    allowOnceButton.hidden = !request.canRemember;
    allowOnceButton.disabled = Boolean(approval);
    rejectButton.disabled = Boolean(approval);
  }
}

function showNearbyCount(count, filtered = false) {
  if (deviceCount) {
    deviceCount.textContent = desktopKey || shareKey ? count + " 在线" : String(count);
    deviceCount.hidden = count === 0;
  }
  deviceList.hidden = !count;
  emptyDevices.hidden = Boolean(count || (filtered && !status.runtimeProgress));
}

function renderNearby(title, detail) {
  updateDevices(status.devices);
  window.linzhuoPhoneHost?.resume?.seen(devices);
  updateButtons();
  if (nearbyOnly || !(desktopKey || shareKey)) showNearbyCount(devices.length);
  if (emptyTitle.textContent !== title) {
    emptyTitle.textContent = title;
  }
  if (emptyDetail.textContent !== detail) {
    emptyDetail.textContent = detail;
  }
  showMessage(discoveryError, status.discoveryError);
}

function renderPairingLink(invite) {
  if (pairingAddress) {
    const addresses = invite && Array.isArray(status.pairingAddresses) ? status.pairingAddresses : [];
    if (addresses.join("\n") !== pairingAddress.dataset.addresses) {
      const selected = pairingAddress.value;
      pairingAddress.replaceChildren(...addresses.map((address) => new Option(address, address)));
      pairingAddress.dataset.addresses = addresses.join("\n");
      if (addresses.includes(selected)) pairingAddress.value = selected;
    }
    pairingAddressRow.hidden = addresses.length < 2;
    if (pairingAddress.value) {
      invite = invite.replace(/^lanremote:\/\/[^?]+/, () => `lanremote://${pairingAddress.value}`);
    }
  }
  if (hostInvite.value !== invite) {
    hostInvite.value = invite;
    showMessage(copyFeedback);
    showMessage(hostQuickFeedback);
  }
  hostLink.hidden = !invite;
  if (hostLinkEmpty) {
    hostLinkEmpty.hidden = Boolean(invite);
  }
  if (hostCopyQuick) {
    hostCopyQuick.hidden = !invite;
  }
}

function renderHostNetwork(phase) {
  if (!hostNetworkForm) return;
  hostNetworkForm.hidden = !status.network;
  if (hostNetworkForm.hidden) return;
  const snapshot = JSON.stringify(status.network);
  if (snapshot !== networkSnapshot) {
    networkSnapshot = snapshot;
    hostNetworkScope.value = status.network.scope;
    hostNetworkCIDRs.value = (status.network.cidrs || []).join(", ");
  }
  const activeScope = hostNetworkScope.value || "private";
  for (const btn of hostNetworkSegButtons) {
    btn.setAttribute("aria-checked", String(btn.dataset.scopeValue === activeScope));
  }
  if (hostNetworkBadge) {
    const savedScope = status.network.scope || "private";
    hostNetworkBadge.textContent = scopeLabels[savedScope] || savedScope;
    hostNetworkBadge.dataset.state = savedScope === "custom" ? "info" : "ok";
  }
  if (hostSettingsDesc && desktopKey && status.network) {
    const label = scopeLabels[status.network.scope] || "局域网与组网";
    hostSettingsDesc.textContent = `当前允许：${label}。复制到信任设备即可连接，重启后指纹不变。`;
  }
  const managed = Boolean(status.serviceManaged);
  const busyPhase = phase === "connected" || phase === "starting" || phase === "stopping";
  const disabled = Boolean(hostAction) || managed || busyPhase;
  hostNetworkCIDRsRow.hidden = activeScope !== "custom";
  hostNetworkScope.disabled = disabled;
  for (const btn of hostNetworkSegButtons) {
    btn.disabled = disabled;
  }
  hostNetworkCIDRs.disabled = disabled;
  hostNetworkSave.disabled = disabled;
  hostNetworkSave.textContent = hostAction === "network" ? "保存中…" : (phase === "waiting" ? "保存并生效" : "保存");
  if (managed) {
    hostNetworkNote.textContent = unattendedNetworkNote(status);
    hostNetworkNote.hidden = false;
  } else if (phase === "connected") {
    hostNetworkNote.textContent = "当前正在被控制，断开连接后再修改。";
    hostNetworkNote.hidden = false;
  } else if (phase === "waiting") {
    hostNetworkNote.textContent = "保存后将自动重启本机被控并立即生效。";
    hostNetworkNote.hidden = false;
  } else {
    hostNetworkNote.hidden = true;
  }
}

function render() {
  if (nearbyOnly) {
    const title = status.state === "starting" ? "正在查找附近设备…" : "暂未发现附近设备";
    renderNearby(title, "请在同一局域网的对方设备上开启被控或共享，也可以使用配对链接。");
    return;
  }
  const syncCount = Number.isFinite(Number(status.syncUpdatePeerCount)) && status.syncUpdatePeerCount > 0
    ? Number(status.syncUpdatePeerCount)
    : Math.max(Number(status.pairedPeerCount) || 0, Array.isArray(status.devices) ? status.devices.length : 0);
  setSyncPeerCount(syncCount);
  const phase = hostAction === "start" ? "starting" : hostAction === "stop" ? "stopping" : status.state;
  const accepting = phase === "waiting" || phase === "connected";
  const name = status.name || "本机";
  if (localName.textContent !== name) {
    localName.textContent = name;
    localName.title = status.defaultName && status.customName
      ? `${name}（默认电脑名：${status.defaultName}）`
      : name;
  }
  if (deviceNameDefaultTag) {
    const hasCustom = Boolean(status.customName && status.defaultName && status.customName !== status.defaultName);
    deviceNameDefaultTag.hidden = !hasCustom;
    if (hasCustom) {
      deviceNameDefaultTag.textContent = `原名：${status.defaultName}`;
    }
  }
  if (settingsNameResetBtn) {
    settingsNameResetBtn.hidden = !status.customName;
  }
  if (settingsNameInput && document.activeElement !== settingsNameInput && settingsBackdrop?.hidden) {
    settingsNameInput.value = status.customName || status.name || "";
  }
  let label = localLabels[phase];
  if (status.serviceManaged) {
    label = phase === "starting" ? "系统服务启动中" : "无人值守服务运行中";
    if (phase === "connected") {
      label = status.interactive ? "正在被控制（仅本次，锁屏即断开）" : "正在被控制（系统服务）";
    }
  }
  if (localStateText.textContent !== label) {
    localStateText.textContent = label;
  }
  localState.dataset.state = phase;
  hostSettings.hidden = !status.available;
  startButton.hidden = Boolean(status.serviceManaged) || (phase !== "idle" && phase !== "starting");
  startButton.disabled = phase === "starting";
  startButton.textContent = phase === "starting" ? "开启中…" : "开启被控";
  stopButton.hidden = Boolean(status.serviceManaged) || (!accepting && phase !== "stopping");
  stopButton.disabled = phase === "stopping";
  stopButton.textContent = phase === "stopping" ? "暂停中…" : "暂停被控";

  renderPairingLink(accepting ? status.invite || "" : "");
  if (status.platform === "windows" && hostLinkEmpty) {
    hostLinkEmpty.textContent = status.serviceManaged && accepting && status.address
      ? (status.serviceOwnerMissing ? "请在无人值守设置中登记机主。" : "请使用开启无人值守服务的机主账号查看配对链接。")
      : phase === "starting" ? status.detail || "正在准备本机被控服务…" : "开启本机被控后将自动生成配对链接。";
    if (phase === "starting" && !status.serviceManaged) {
      startButton.hidden = true;
      stopButton.hidden = false;
      stopButton.textContent = "取消开启";
    }
  }
  renderHostNetwork(phase);
  showMessage(hostError, hostActionError || status.error);

  const rememberedCount = Number(status.rememberedControllers) || 0;
  if (rememberedControllersRow) {
    rememberedControllersRow.hidden = rememberedCount <= 0;
  }
  if (rememberedControllersLabel && rememberedCount > 0) {
    rememberedControllersLabel.textContent = `已记住 ${rememberedCount} 台已信任设备`;
  }
  if (forgetControllers) {
    forgetControllers.hidden = rememberedCount <= 0;
    forgetControllers.disabled = Boolean(hostAction);
  }

  const windowsDesktop = status.platform === "windows" && !status.serviceInstalled && !status.serviceRunning;
  shareOnLaunchRow.hidden = !(windowsDesktop || (shareKey && status.platform === "linux"));
  if (!shareOnLaunchRow.hidden) {
    shareOnLaunch.disabled = Boolean(hostAction);
    const caption = shareOnLaunchRow.querySelector(".toggle-copy > span");
    if (caption) caption.textContent = windowsDesktop
      ? "下次启动或升级重启时生效。手动暂停被控会同时关闭此选项。"
      : "从下次启动生效";
    if (hostAction !== "share-on-launch") {
      shareOnLaunch.checked = status.shareOnLaunch === true;
    }
  }
  if (shareKey) {
    hostPortRow.hidden = !status.listenPort || accepting;
    hostPort.disabled = phase !== "idle";
    if (status.listenPort && hostPort.defaultValue !== String(status.listenPort)) {
      hostPort.defaultValue = String(status.listenPort);
      hostPort.value = hostPort.defaultValue;
    }
    hostListenAddress.hidden = !accepting || !status.address;
    hostListenAddress.textContent = hostListenAddress.hidden ? "" : `当前监听 ${status.address}（TCP / UDP）`;
    if (phase === "starting") {
      startButton.hidden = true;
      stopButton.hidden = false;
      stopButton.textContent = "取消开启";
    }
    hostLinkEmpty.textContent = phase === "starting"
      ? status.detail || "正在准备本机桌面共享…"
      : "开启本机被控后将自动生成配对链接。";
  }
  const rt = phase === "starting" ? status.runtimeProgress : null;
  const title = rt
    ? (rt.phase === "extracting" ? "正在解压视频组件…" : "正在下载 FFmpeg 视频组件…")
    : (phase === "starting" ? "正在查找附近设备…" : "暂未发现附近设备");
  const detail = status.error || (phase === "starting" ? status.detail : "") || (shareKey
    ? "请确认对方在同一局域网打开邻桌并开启被控。也可以使用对方的配对链接连接。"
    : phase === "idle"
    ? "请在对方设备上开启被控。连接其他设备时，本机可以保持暂停被控。"
    : "请在同一局域网的对方设备上打开邻桌并开启被控。");
  renderNearby(title, detail);
  if (ffmpegProgressBox) {
    ffmpegProgressBox.hidden = !rt;
    if (rt) {
      const total = Number(rt.total) || 0;
      const received = Number(rt.received) || 0;
      if (rt.phase === "extracting") {
        ffmpegProgress.value = 100;
        ffmpegProgressLabel.textContent = isMacPlatform()
          ? "100% · 正在校验并解压 ffmpeg…"
          : "100% · 正在校验并解压 ffmpeg.exe…";
      } else if (total > 0) {
        const pct = Math.min(100, Math.floor((100 * received) / total));
        ffmpegProgress.value = pct;
        ffmpegProgressLabel.textContent = `${pct}% · ${formatMB.format(received / 1_048_576)} / ${formatMB.format(total / 1_048_576)} MiB`;
      } else {
        ffmpegProgress.removeAttribute("value");
        ffmpegProgressLabel.textContent = "正在连接下载服务器…";
      }
    }
  }
  renderIncoming(status.request);
  if (!desktopKey) {
    return;
  }
  if (micBadge && micStatus && micActions) {
    const mac = isMacPlatform();
    if (status.micDevice && status.micProblem) {
      if (micSection) micSection.dataset.compact = "false";
      micBadge.textContent = "需调整设置";
      micBadge.dataset.state = "warn";
      micStatus.textContent = `作为被控端时：${status.micProblem}`;
      micActions.hidden = true;
    } else if (status.micDevice) {
      if (micSection) micSection.dataset.compact = "true";
      micBadge.textContent = `已就绪 · ${status.micDevice}`;
      micBadge.dataset.state = "ok";
      micStatus.textContent = `已检测到虚拟麦克风驱动（${status.micDevice}）。`;
      micActions.hidden = true;
    } else {
      if (micSection) micSection.dataset.compact = "false";
      micBadge.textContent = "未安装";
      micBadge.dataset.state = "checking";
      micStatus.textContent = mac
        ? "主控无需驱动；本机作为被控端接收语音时可一键安装免费驱动 BlackHole 2ch（约 100 KB）。"
        : "主控无需驱动；本机作为被控端接收语音时可一键安装免费虚拟声卡（1.3 MB）。";
      micActions.hidden = false;
      if (installVBCableBtn) {
        installVBCableBtn.disabled = micInstalling;
        installVBCableBtn.textContent = micInstalling ? "正在下载并安装…" : (mac ? "一键安装 BlackHole 2ch" : "一键安装虚拟麦克风");
      }
    }
  }
  const macHost = isMacPlatform();
  applyPlatformUI();
  if (headlessSection) {
    headlessSection.hidden = macHost;
  }
  let hostNeedsAttention = false;
  if (macPermSection) {
    macPermSection.hidden = !macHost;
    if (macHost) {
      const scrKnown = typeof status.screenPermission === "boolean";
      const accKnown = typeof status.accessibilityPermission === "boolean";
      const scrOk = status.screenPermission === true;
      const scrPending = !scrOk && status.screenPermissionPendingRestart === true;
      const accOk = status.accessibilityPermission === true;
      const allReady = scrKnown && accKnown && scrOk && accOk;
      macPermSection.dataset.compact = String(allReady);
      hostNeedsAttention = scrKnown && accKnown && !allReady;
      if (macPermBadge) {
        if (!scrKnown || !accKnown) {
          macPermBadge.textContent = "检测中…";
          macPermBadge.dataset.state = "checking";
        } else if (allReady) {
          macPermBadge.textContent = "已全部授权";
          macPermBadge.dataset.state = "ok";
        } else if (scrPending && accOk) {
          macPermBadge.textContent = "需重启生效";
          macPermBadge.dataset.state = "info";
        } else {
          macPermBadge.textContent = "待授权";
          macPermBadge.dataset.state = "warn";
        }
      }
      if (macPermScreenState) {
        macPermScreenState.textContent = !scrKnown ? "检测中" : (scrOk ? "已授权" : (scrPending ? "已勾选 · 待重启" : "未授权"));
        macPermScreenState.dataset.state = !scrKnown ? "checking" : (scrOk ? "ok" : (scrPending ? "info" : "warn"));
      }
      if (macPermAccessState) {
        macPermAccessState.textContent = !accKnown ? "检测中" : (accOk ? "已授权" : "未授权");
        macPermAccessState.dataset.state = !accKnown ? "checking" : (accOk ? "ok" : "warn");
      }
      if (macPermScreenBtn) {
        macPermScreenBtn.textContent = scrOk ? "打开设置" : (scrPending ? "立即重启生效" : "弹出系统授权");
        macPermScreenBtn.className = scrPending ? "btn-primary btn-sm" : "btn-subtle btn-sm";
      }
      if (macPermAccessBtn) {
        macPermAccessBtn.textContent = accOk ? "打开设置" : "弹出系统授权";
      }
      if (macPermFooterActions) {
        const needAny = scrKnown && accKnown && (!scrOk || !accOk);
        macPermFooterActions.hidden = !needAny;
      }
      if (macPermRelaunchBtn) {
        macPermRelaunchBtn.hidden = !scrPending;
      }
      if (macPermResetBtn) {
        macPermResetBtn.hidden = !(scrKnown && accKnown && ((!scrOk && !scrPending) || !accOk));
      }
      if (macPermStatus) {
        if (scrKnown && accKnown && scrOk && accOk) {
          macPermStatus.textContent = "屏幕录制与辅助功能均已授权，这台 Mac 可随时作为被控端接收其他电脑连接，也可作为主控端控制 Windows / Mac 设备。";
        } else if (scrPending && accOk) {
          macPermStatus.textContent = "系统已收到「屏幕录制」勾选，macOS 需重启邻桌后才能激活屏幕采集；点击下方「立即重启邻桌生效」即可。";
        } else {
          macPermStatus.textContent = "作为主控端连接其他电脑无需任何权限；若希望其他电脑远程控制这台 Mac，点下方按钮在系统设置中勾选「邻桌 Linzhuo」。若升级覆盖后已勾选仍显示未授权，请点「重置旧权限并重启」清理旧签名条目。";
        }
      }
      if (macPermBanner) {
        const missingScreen = scrKnown && !scrOk && !scrPending;
        const missingAccess = accKnown && !accOk;
        const needBanner = (missingScreen || scrPending || missingAccess) && !macPermBannerDismissed;
        macPermBanner.hidden = !needBanner;
        if (needBanner) {
          macPermBanner.dataset.tone = (scrPending && !missingAccess) ? "info" : "warn";
          if (scrPending && !missingAccess) {
            if (macPermBannerTitle) {
              macPermBannerTitle.textContent = "屏幕录制已勾选，重启邻桌后生效";
            }
            if (macPermBannerDesc) {
              macPermBannerDesc.textContent = "macOS 规定勾选「屏幕录制」后需重启应用才能开始共享画面，点下方按钮 1 秒自动重启。";
            }
          } else if (scrPending && missingAccess) {
            if (macPermBannerTitle) {
              macPermBannerTitle.textContent = "屏幕录制待重启生效，另需授予「辅助功能」";
            }
            if (macPermBannerDesc) {
              macPermBannerDesc.textContent = "先勾选「辅助功能」（立即生效），再点「立即重启邻桌生效」激活屏幕录制即可。";
            }
          } else {
            const missingNames = [];
            if (missingScreen) missingNames.push("屏幕录制");
            if (missingAccess) missingNames.push("辅助功能");
            if (macPermBannerTitle) {
              macPermBannerTitle.textContent = `仅被控时需要授权：${missingNames.join("、")}`;
            }
            if (macPermBannerDesc) {
              macPermBannerDesc.textContent = "主控其他电脑无需授权；点击按钮在系统设置中勾选「邻桌 Linzhuo」。勾选「屏幕录制」后需重启邻桌生效；若升级后已勾选仍未生效，可点右侧重置并重启。";
            }
          }
          if (macPermBannerScreenBtn) {
            macPermBannerScreenBtn.hidden = !missingScreen;
          }
          if (macPermBannerAccessBtn) {
            macPermBannerAccessBtn.hidden = !missingAccess;
            macPermBannerAccessBtn.className = (missingScreen || scrPending) ? "btn-subtle btn-sm" : "btn-primary btn-sm";
          }
          if (macPermBannerRelaunchBtn) {
            macPermBannerRelaunchBtn.hidden = !scrPending;
            macPermBannerRelaunchBtn.className = missingAccess ? "btn-subtle btn-sm" : "btn-primary btn-sm";
          }
          if (macPermBannerResetBtn) {
            macPermBannerResetBtn.hidden = !((missingScreen || missingAccess) && macPermAttempted);
          }
        }
      }
    }
  } else if (macPermBanner) {
    macPermBanner.hidden = true;
  }
  if (!macHost && headlessBadge && headlessStatus) {
    const svcRunning = Boolean(status.serviceRunning);
    const svcInstalled = Boolean(status.serviceInstalled);
    const vddInstalled = Boolean(status.vddInstalled);
    const listenerReady = Boolean(status.serviceManaged && accepting && status.address);
    if (svcRunning) {
      const missingLink = listenerReady && !status.invite;
      headlessBadge.textContent = !listenerReady ? "正在启动" : missingLink ? "已运行 · 需机主确认" : "服务运行中";
      headlessBadge.dataset.state = listenerReady && !missingLink ? "ok" : "warn";
      if (!listenerReady) {
        headlessStatus.textContent = status.detail || "正在等待系统服务发布监听地址。";
      } else if (missingLink) {
        hostNeedsAttention = true;
        headlessStatus.textContent = status.serviceOwnerMissing
          ? "旧版服务未登记机主。请由机主在本机授权修复一次，再将新配对链接复制到主控端。"
          : "服务已在监听，当前账号暂时读不到配对链接。请使用开启服务的机主账号登录。";
      } else {
        headlessStatus.textContent = "系统级服务已运行，支持控制所有管理员权限弹窗（如升级提示、安装器、任务管理器）、UAC 确认与锁屏界面。";
      }
      if (status.serviceVersion && status.appVersion && status.serviceVersion !== status.appVersion) {
        headlessStatus.textContent += `（桌面端 v${status.appVersion}，服务 v${status.serviceVersion}）`;
      }
    } else {
      headlessBadge.textContent = svcInstalled ? "服务已停止" : "未开启";
      headlessBadge.dataset.state = svcInstalled ? "warn" : "checking";
      headlessStatus.textContent = svcInstalled
        ? "服务已安装。升级期间会短暂停止，若一直未恢复，可由机主启动并修复服务。"
        : "首次开启需要管理员授权。开启后支持远控点击管理员权限弹窗（软件升级弹窗、安装向导、任务管理器）、UAC 与锁屏，并随开机自动启动。";
    }
    if (vddInstalled) {
      headlessStatus.textContent += " 虚拟显示器已安装。";
    }
    if (headlessSetupSvcBtn) {
      headlessSetupSvcBtn.hidden = svcRunning;
      headlessSetupSvcBtn.textContent = svcInstalled ? "启动并修复服务" : "开启系统级远控服务（推荐）";
    }
    if (headlessSetupAllBtn) {
      headlessSetupAllBtn.hidden = svcRunning || vddInstalled;
    }
    if (headlessRepairSvcBtn) {
      headlessRepairSvcBtn.hidden = !svcRunning;
      headlessRepairSvcBtn.textContent = status.serviceOwnerMissing ? "登记机主并重启服务" : "修复并重启服务";
    }
    if (headlessInstallVDDBtn) {
      headlessInstallVDDBtn.hidden = vddInstalled;
    }
    if (headlessUninstallSvcBtn) {
      headlessUninstallSvcBtn.hidden = !svcInstalled;
    }
    for (const button of [headlessSetupSvcBtn, headlessSetupAllBtn, headlessRepairSvcBtn, headlessInstallVDDBtn, headlessUninstallSvcBtn]) {
      if (button) {
        button.disabled = headlessBusy;
      }
    }
  }
  if (navHostDot) {
    navHostDot.hidden = !hostNeedsAttention;
  }
  updateWake(status);
  updateTargetShare(status, desktopKey);
}

export async function rememberOwnerLink(invite) {
  if (desktopKey) {
    const { count } = await hostRequest("owner-link", { invite }, timeoutSignal(3000));
    const current = Number(status.syncUpdatePeerCount) || (Array.isArray(status.devices) ? status.devices.length : 0);
    setSyncPeerCount(Math.max(Number(count) || 0, current));
  }
}

async function hostRequest(path, payload, signal) {
  const key = desktopKey || shareKey;
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  if (payload) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch("/api/host/" + path, payload
    ? { method: "POST", headers, body: JSON.stringify(payload), signal }
    : { headers, signal });
  const result = await response.json();
  if (!response.ok) {
    const error = new Error(result?.error || "本机远控服务请求失败。");
    error.status = response.status;
    error.retryable = response.headers.get("X-LanRemote-Retryable") === "1";
    if (path === "relay/config" && response.status === 409 && typeof result?.confirmation === "string") {
      error.confirmation = result.confirmation;
      error.adoption = result.adoption === true;
    }
    throw error;
  }
  return result;
}

function updateStatus(result) {
  if (result?.available !== true || !hasOwn(localLabels, result.state)) {
    throw new Error("无法读取本机远控状态。");
  }
  status = { ...result, devices: Array.isArray(result.devices) ? result.devices : [] };
  showMessage(overlayNotice, desktopKey ? result.overlayNotice : "");
  if (!nearbyOnly && (desktopKey || shareKey)) {
    showMessage(relayNotice, result.relayNotice ? "网络出口 · " + result.relayNotice : "");
  }
  if (!nearbyOnly && !accessControls && (desktopKey || shareKey) && status.platform) {
    accessControls = mountAccess(hostRequest, status.platform);
    if (!desktopKey && accessControls) {
      const title = "被控与连接设置";
      document.querySelector("#settings-title").textContent = title;
      openSettingsBtn.title = title;
      openSettingsBtn.setAttribute("aria-label", title);
      delete settingsModal.dataset.viewerOnly;
      for (const btn of settingsNavButtons) {
        const tab = btn.dataset.settingsTab;
        btn.hidden = tab !== "input" && tab !== "host" && !(tab === "relay" && relayControls);
        if (["host", "input", "relay"].includes(tab)) btn.addEventListener("click", () => setSettingsTab(tab));
      }
      settingsNav.hidden = false;
    }
    if (!settingsBackdrop.hidden) accessControls?.load(activeSettingsTab);
  }
  if (!nearbyOnly && (desktopKey || shareKey) && result.relayAvailable === true) {
    if (!relayControls) {
      relayControls = createRelayControls(hostRequest);
      relayTab.hidden = false;
    }
    if (activeSettingsTab === "relay" && !settingsBackdrop.hidden && !document.hidden) {
      void relayControls.refresh();
    }
  }
  render();
}

async function refresh() {
  clearTimeout(timer);
  if (refreshing || !pageAvailable) {
    return;
  }
  refreshing = true;
  const version = statusVersion;
  try {
    const result = await hostRequest("status", null, timeoutSignal(5000));
    if (version === statusVersion) {
      updateStatus(result);
    }
  } catch (error) {
    if (version === statusVersion) {
      showMessage(discoveryError, errorText(error, shareKey ? "无法读取本机共享状态，请确认邻桌正在运行。" : "无法读取附近设备，请尝试使用配对链接连接。"));
    }
  } finally {
    refreshing = false;
    if (pageAvailable) {
      // While accepting connections, keep checking for approval requests.
      const idle = status.state === "idle" && !status.request && !connectionRequest && !hostAction && !viewerActive;
      const delay = !document.hidden ? 950 : idle ? 6000 : 1500;
      timer = setTimeout(() => void refresh(), delay);
    }
  }
}

async function changeHost(action, payload = {}) {
  if (hostAction) {
    return;
  }
  if (action === "start" && shareKey && status.listenPort) {
    if (!hostPort.reportValidity()) {
      return;
    }
    payload.port = hostPort.valueAsNumber;
  }
  hostAction = action;
  hostActionError = "";
  render();
  const version = ++statusVersion;
  try {
    const next = await hostRequest(action, payload, timeoutSignal(10000));
    if (action === "forget-controllers") {
      showRequestFeedback("已清除记住的设备，下次通过组网或附近请求连接时需重新允许。");
    }
    if (action === "network" && hostNetworkFeedback) {
      hostNetworkFeedback.dataset.error = "false";
      showMessage(hostNetworkFeedback, "网络范围已保存并生效。");
    }
    if (version === statusVersion) {
      statusVersion++;
      updateStatus(next);
    }
  } catch (error) {
    const msg = errorText(error, "无法更改本机被控状态。");
    if (action === "network" && hostNetworkFeedback) {
      hostNetworkFeedback.dataset.error = "true";
      showMessage(hostNetworkFeedback, msg);
    } else {
      hostActionError = msg;
    }
  } finally {
    hostAction = "";
    render();
    void refresh();
  }
}

async function approve(allow, remember = false) {
  if (!status.request || approval) {
    return;
  }
  approval = status.request;
  showMessage(approvalError);
  renderIncoming(status.request);
  const version = ++statusVersion;
  try {
    const choice = { id: approval.id, allow };
    if (remember) choice.remember = true;
    const next = await hostRequest("approve", choice, timeoutSignal(8000));
    if (version === statusVersion) {
      statusVersion++;
      updateStatus(next);
    }
    if (!status.request) {
      const allowed = remember ? `已允许并记住 ${approval.name}，下次可直接连接。` : `已允许 ${approval.name} 本次连接。`;
      showRequestFeedback(allow ? allowed : `已拒绝 ${approval.name} 的连接请求。`);
    }
  } catch (error) {
    const message = errorText(error, "无法处理此请求，请重试。");
    if (status.request?.id === approval.id) {
      showMessage(approvalError, message);
    } else if (!status.request) {
      showRequestFeedback(message, true);
    }
  } finally {
    approval = null;
    renderIncoming(status.request);
    void refresh();
  }
}

function endOutgoing() {
  const current = connectionRequest;
  connectionRequest = null;
  current?.abort.abort();
  outgoing.hidden = true;
  updateButtons();
}

export function reconnectNearby(id, presetOverride = "") {
  const device = devices.find(d => d.id === id);
  if (!device || !connectHandler || connectionRequest || viewerActive) return false;
  const connect = desktopKey ? (invite, meta) => {
    if (viewerActive) return;
    if (pairingFingerprint(invite) !== id) {
      throw new Error("连接目标已变化，请从附近设备重新选择。");
    }
    return connectHandler(invite, { ...meta, presetOverride });
  } : connectHandler;
  void requestDevice(device, connect, true);
  return true;
}

async function requestDevice(device, connect, reconnect = false) {
  if (connectedDeviceIds.has(device.id) && onSelectConnected) {
    onSelectConnected(device.id);
    return;
  }
  if (connectionRequest) {
    return;
  }
  if (!reconnect) window.linzhuoPhoneHost?.resume?.forget();
  const current = { deviceId: device.id, abort: new AbortController() };
  connectionRequest = current;
  showMessage(connectError);
  const label = displayDeviceName(device);
  outgoingState.textContent = reconnect ? `正在重新连接 ${label}…` :
    `正在连接 ${label}…`;
  outgoing.hidden = false;
  updateButtons();
  logClient("request", `requestDevice start address=${device.address}`, label);
  const timeout = setTimeout(() => current.abort.abort(new Error("连接对方设备超时。")), discoveryRequestTimeout);
  let invite;
  try {
    const result = await hostRequest("request", { id: device.id }, current.abort.signal);
    if (connectionRequest !== current) {
      return;
    }
    if (typeof result?.invite !== "string" || !result.invite.startsWith("lanremote://")) {
      throw new Error("对方返回了无效的配对链接。");
    }
    invite = result.invite;
  } catch (error) {
    const msg = errorText(error, "连接请求失败，请重试。");
    logClient("request", `requestDevice failed: ${msg}`, label, "error");
    if (connectionRequest === current) {
      showMessage(connectError, msg);
      window.linzhuoPhoneHost?.resume?.lost(device.id, error.status);
    }
  } finally {
    clearTimeout(timeout);
    if (connectionRequest === current) {
      endOutgoing();
    }
  }
  if (invite) {
    try {
      await connect(invite, { deviceId: device.id, name: label, rawName: device.name, mac: device.mac || "", address: device.address || "" });
    } catch (error) {
      const msg = errorText(error, "无法开启远程桌面。");
      logClient("request", `connect threw: ${msg}`, label, "error");
      showMessage(connectError, msg);
      window.linzhuoPhoneHost?.resume?.lost(device.id);
    }
  }
}

export async function connectDiscoveredDevice(device, entry, attempt) {
  if (!device || !connectHandler || attempt.signal.aborted) return "stop";
  const timer = setTimeout(() => attempt.finish("stop"), discoveryRequestTimeout);
  try {
    const result = await hostRequest("request", { id: device.id }, attempt.signal);
    clearTimeout(timer);
    if (attempt.signal.aborted) return "stop";
    // A Windows service may delegate to an approved temporary desktop.
    // Its certificate changes, but Go has pinned the original service.
    if (typeof result?.invite !== "string" || !pairingFingerprint(result.invite) ||
        (result.sourceFingerprint || pairingFingerprint(result.invite)) !== entry.fingerprint) {
      throw new Error("设备身份已变化，请核实后重新连接。");
    }
    await connectHandler(result.invite, {
      deviceId: device.id,
      name: displayDeviceName(device),
      rawName: device.name,
      mac: device.mac || "",
      address: device.address || "",
      presetOverride: entry.preset,
      reconnect: attempt,
      background: !entry.wasActive,
    });
    return await attempt.outcome;
  } catch (error) {
    if (attempt.signal.aborted) return "stop";
    logClient("reconnect", `auto-reconnect failed for ${device.name}: ${errorText(error, "request failed")}`, device.name, "warn");
    if (!error.retryable) showMessage(connectError, errorText(error, "请手动重新连接。"));
    return error.retryable ? "retry" : "stop";
  } finally {
    clearTimeout(timer);
  }
}

async function copyInvite(feedbackTarget = copyFeedback) {
  const value = hostInvite.value;
  if (!value) {
    return;
  }
  let copied = false;
  try {
    if (desktopKey && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", value, desktopKey);
    } else {
      await navigator.clipboard.writeText(value);
    }
    copied = true;
  } catch {
    if (hostInvite.value === value) {
      // Password inputs cannot be copied by the legacy browser command.
      const masked = hostInvite.type === "password";
      try {
        if (masked) hostInvite.type = "text";
        hostInvite.select();
        copied = document.execCommand("copy");
      } catch {
        copied = false;
      } finally {
        if (masked) hostInvite.type = "password";
      }
    }
  }
  if (hostInvite.value === value && feedbackTarget) {
    feedbackTarget.dataset.error = String(!copied);
    showMessage(feedbackTarget, copied ? "已复制本机链接" : "复制失败，请在手动连接中显示本机链接并手动复制。");
    if (copied && feedbackTarget === hostQuickFeedback) {
      setTimeout(() => showMessage(hostQuickFeedback), 2400);
    }
  }
}

function initializeViewerSettings() {
  if (!desktopKey) {
    const title = "键鼠设置";
    document.querySelector("#settings-title").textContent = title;
    openSettingsBtn.title = title;
    openSettingsBtn.setAttribute("aria-label", title);
    if (settingsModal) {
      settingsModal.dataset.viewerOnly = "true";
    }
    if (settingsNav) {
      settingsNav.hidden = true;
    }
    setSettingsTab("input");
  } else {
    setSettingsTab("general");
    for (const btn of settingsNavButtons) {
      btn.addEventListener("click", () => setSettingsTab(btn.dataset.settingsTab));
    }
  }
  openSettingsBtn.hidden = false;
  openSettingsBtn.addEventListener("click", () => setSettingsOpen(true));
  window.addEventListener("linzhuo:open-shortcuts-settings", () => setSettingsOpen(true, "input"));
  closeSettingsBtn.addEventListener("click", () => setSettingsOpen(false));
  settingsBackdrop.addEventListener("click", (event) => {
    if (event.target === settingsBackdrop) {
      setSettingsOpen(false);
    }
  });
  for (const btn of keymapModeButtons) {
    btn.addEventListener("click", () => {
      saveCrossOSKeymap(btn.dataset.keymapMode);
      renderKeymapControls();
    });
  }
  keymapWheelInvertToggle?.addEventListener("change", () => {
    saveCrossOSWheelInvert(keymapWheelInvertToggle.checked);
    renderKeymapControls();
  });
  for (const btn of shortcutSlotButtons) {
    btn.addEventListener("click", () => {
      const slot = btn.dataset.shortcutSlot;
      if (slot) {
        beginShortcutRecording(slot);
      }
    });
  }
  shortcutResetBtn?.addEventListener("click", () => {
    viewerShortcuts = resetShortcuts();
    stopShortcutRecording(true);
    renderShortcutControls();
  });
  document.addEventListener("keydown", (event) => {
    if (settingsBackdrop.hidden) {
      return;
    }
    if (event.code === "Escape" && !event.ctrlKey && !event.altKey && !event.shiftKey && !event.metaKey) {
      event.preventDefault();
      event.stopPropagation();
      if (recordingSlot) {
        stopShortcutRecording(true);
      } else {
        setSettingsOpen(false);
      }
      return;
    }
    if (!recordingSlot) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    const parsed = shortcutFromEvent(event, recordingSlot);
    if (parsed.ignore) {
      return;
    }
    if (parsed.error) {
      showMessage(shortcutError, parsed.error);
      return;
    }
    const conflict = SHORTCUT_SLOTS.find(
      (slot) => slot !== recordingSlot && sameShortcut(parsed.spec, viewerShortcuts[slot])
    );
    if (conflict) {
      showMessage(shortcutError, `该快捷键已用于「${SHORTCUT_LABELS[conflict] || conflict}」，请换用其他组合键`);
      return;
    }
    viewerShortcuts = saveShortcuts({ ...viewerShortcuts, [recordingSlot]: parsed.spec });
    stopShortcutRecording(true);
  }, true);
}

export function initializeDesktop(connect, selectConnected = null, options = {}) {
  if (initialized) {
    return;
  }
  initialized = true;
  const interactions = initializeInteractions({
    getActiveSession: options.getActiveSession,
    onReconnectVideoCodec: () => {
      setSettingsOpen(false);
      options.onReconnectVideoCodec?.();
    },
    onVideoCodecPreferenceChange: options.onVideoCodecPreferenceChange,
  });
  videoCodecController = interactions?.videoCodec || null;
  connectHandler = connect;
  onSelectConnected = selectConnected;
  onDevicesChange = typeof options.onDevicesUpdated === "function" ? options.onDevicesUpdated : null;
  onOpenFileManager = typeof options.onOpenFileManager === "function" ? options.onOpenFileManager : null;
  onCloseFileManager = typeof options.onCloseFileManager === "function" ? options.onCloseFileManager : null;
  initializeViewerSettings();
  if (!desktopKey) {
    if (shareKey && hostShareControlsSlot) {
      hostShareControlsSlot.hidden = false;
      hostShareControlsSlot.append(hostPortRow, hostNetworkForm, shareOnLaunchRow, forgetControllers);
    }
    cliManualHost.hidden = false;
    cliManualHost.append(...manualContent.children);
    if (nearbyOnly) {
      nearby.hidden = false;
      openManualEmptyBtn.hidden = true;
      initializeNearby(connect);
      return;
    }
    if (!shareKey) {
      return;
    }
    initializeLanLogs(shareKey, { localOnly: true });
    localNameEditBtn.hidden = true;
    openManualEmptyBtn.hidden = true;
    if (hostSettingsDesc) {
      hostSettingsDesc.textContent =
        "第一次连接时可选「允许并记住」，这台设备下次可直接连接。旧版主控可选择仅允许本次，也可使用本次共享的配对链接；暂停被控后链接失效。";
    }
  }

  localBar.hidden = false;
  nearby.hidden = false;
  initializeNearby(connect);
  if (!desktopKey) {
    return;
  }
  workspaceFooter.hidden = false;
  if (openNetworkSettingsBtn) {
    openNetworkSettingsBtn.hidden = false;
    openNetworkSettingsBtn.addEventListener("click", () => {
      setManualOpen(false);
      setSettingsOpen(true, "host");
    });
  }

  openManualBtn?.addEventListener("click", () => setManualOpen(true));
  openManualEmptyBtn?.addEventListener("click", () => setManualOpen(true));
  closeManualBtn?.addEventListener("click", () => setManualOpen(false));
  manualBackdrop?.addEventListener("click", (event) => {
    if (event.target === manualBackdrop) {
      setManualOpen(false);
    }
  });

  localNameEditBtn?.addEventListener("click", () => setLocalNameEditing(true));
  localName?.addEventListener("dblclick", () => setLocalNameEditing(true));
  localNameCancelBtn?.addEventListener("click", () => setLocalNameEditing(false));
  localNameForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    void saveLocalDeviceName(localNameInput?.value || "");
  });
  settingsNameForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    void saveLocalDeviceName(settingsNameInput?.value || "", settingsNameMsg);
  });
  settingsNameResetBtn?.addEventListener("click", () => {
    void saveLocalDeviceName("", settingsNameMsg);
  });

  quitAppBtn?.addEventListener("click", () => windowAction("quit"));
  openLogsBtn?.addEventListener("click", () => windowAction("open-logs"));
  installVBCableBtn?.addEventListener("click", async () => {
    if (micInstalling) {
      return;
    }
    micInstalling = true;
    if (micInstallMsg) {
      micInstallMsg.dataset.error = "false";
      showMessage(micInstallMsg, "正在从官方源下载并安装虚拟声卡（请在弹出的管理员授权窗口点「是」）…");
    }
    render();
    try {
      const next = await hostRequest("mic/install", {}, timeoutSignal(80000));
      updateStatus(next);
      if (micInstallMsg) {
        micInstallMsg.dataset.error = "false";
        showMessage(micInstallMsg, "虚拟麦克风驱动安装成功，已自动识别且原默认扬声器未受影响。");
      }
    } catch (error) {
      if (micInstallMsg) {
        micInstallMsg.dataset.error = "true";
        showMessage(micInstallMsg, errorText(error, "自动安装未完成，可点击「官网手动下载」安装。"));
      }
    } finally {
      micInstalling = false;
      render();
      void refresh();
    }
  });
  openVBCableBtn?.addEventListener("click", () => windowAction("open-vbcable"));
  hostMuteSpeakerToggle?.addEventListener("change", async () => {
    if (hostAudioMuteSaving || !(desktopKey || shareKey)) {
      return;
    }
    const want = hostMuteSpeakerToggle.checked;
    hostAudioMuteSaving = true;
    hostMuteSpeakerToggle.disabled = true;
    showMessage(hostMuteSpeakerMsg);
    try {
      const res = await hostRequest("audio-mute", { muteLocalSpeaker: want }, timeoutSignal(6000));
      const actual = res?.muteLocalSpeaker !== false;
      hostMuteSpeakerToggle.checked = actual;
      if (hostMuteSpeakerMsg) {
        hostMuteSpeakerMsg.dataset.error = "false";
        showMessage(
          hostMuteSpeakerMsg,
          actual
            ? "已开启：被控传声时将自动静音本机扬声器（断连自动恢复）。"
            : "已关闭：被控传声时将保留本机扬声器外放。",
        );
      }
    } catch (error) {
      hostMuteSpeakerToggle.checked = !want;
      if (hostMuteSpeakerMsg) {
        hostMuteSpeakerMsg.dataset.error = "true";
        showMessage(hostMuteSpeakerMsg, errorText(error, "无法保存本机扬声器静音设置"));
      }
    } finally {
      hostAudioMuteSaving = false;
      hostMuteSpeakerToggle.disabled = false;
    }
  });
  void syncHostAudioMute();
  const triggerMacPerm = (kind) => {
    if (kind === "screen" && status.screenPermission !== true && status.screenPermissionPendingRestart === true) {
      windowAction("relaunch");
      return;
    }
    const granted = kind === "screen" ? status.screenPermission === true : status.accessibilityPermission === true;
    const action = granted
      ? (kind === "screen" ? "open-privacy-screen" : "open-privacy-accessibility")
      : (kind === "screen" ? "request-privacy-screen" : "request-privacy-accessibility");
    if (!granted) {
      macPermAttempted = true;
      render();
    }
    windowAction(action);
    setTimeout(() => void refresh(), 700);
    setTimeout(() => void refresh(), 1800);
    setTimeout(() => void refresh(), 3500);
  };
  macPermScreenBtn?.addEventListener("click", () => triggerMacPerm("screen"));
  macPermAccessBtn?.addEventListener("click", () => triggerMacPerm("access"));
  macPermBannerScreenBtn?.addEventListener("click", () => triggerMacPerm("screen"));
  macPermBannerAccessBtn?.addEventListener("click", () => triggerMacPerm("access"));
  macPermBannerRelaunchBtn?.addEventListener("click", () => windowAction("relaunch"));
  macPermRelaunchBtn?.addEventListener("click", () => windowAction("relaunch"));
  macPermBannerResetBtn?.addEventListener("click", () => windowAction("reset-privacy-relaunch"));
  macPermResetBtn?.addEventListener("click", () => windowAction("reset-privacy-relaunch"));
  macPermBannerDismissBtn?.addEventListener("click", () => {
    macPermBannerDismissed = true;
    if (macPermBanner) {
      macPermBanner.hidden = true;
    }
  });
  const setupService = async (installVDD) => {
    if (headlessBusy) {
      return;
    }
    headlessBusy = true;
    if (headlessMsg) {
      headlessMsg.dataset.error = "false";
      showMessage(headlessMsg, installVDD
        ? "正在配置无人值守服务与虚拟显示器，请确认 Windows 管理员授权…"
        : "正在配置无人值守服务，请确认 Windows 管理员授权…");
    }
    render();
    try {
      const next = await hostRequest("headless/setup", { installVDD, installService: true }, timeoutSignal(95000));
      updateStatus(next);
      showMessage(headlessMsg);
    } catch (error) {
      if (headlessMsg) {
        headlessMsg.dataset.error = "true";
        showMessage(headlessMsg, errorText(error, "配置无人值守服务失败。请确认 Windows 管理员授权后重试。"));
      }
    } finally {
      headlessBusy = false;
      render();
      void refresh();
    }
  };
  headlessSetupSvcBtn?.addEventListener("click", () => setupService(false));
  headlessSetupAllBtn?.addEventListener("click", () => setupService(true));
  headlessRepairSvcBtn?.addEventListener("click", () => setupService(false));
  headlessInstallVDDBtn?.addEventListener("click", async () => {
    if (headlessBusy) {
      return;
    }
    headlessBusy = true;
    if (headlessMsg) {
      headlessMsg.dataset.error = "false";
      showMessage(headlessMsg, "正在下载并安装 Parsec WHQL 签名虚拟显示器驱动（请在弹出的管理员授权窗口点「是」）…");
    }
    render();
    try {
      const next = await hostRequest("vdd/install", {}, timeoutSignal(95000));
      updateStatus(next);
      if (headlessMsg) {
        headlessMsg.dataset.error = "false";
        showMessage(headlessMsg, "虚拟显示器驱动已安装并写入自动分辨率预设，连接无显示器电脑时将自动按主控最佳分辨率挂载。");
      }
    } catch (error) {
      if (headlessMsg) {
        headlessMsg.dataset.error = "true";
        showMessage(headlessMsg, errorText(error, "虚拟显示器驱动安装未完成，请重试。"));
      }
    } finally {
      headlessBusy = false;
      render();
      void refresh();
    }
  });
  headlessUninstallSvcBtn?.addEventListener("click", async () => {
    if (headlessBusy) {
      return;
    }
    headlessBusy = true;
    if (headlessMsg) {
      headlessMsg.dataset.error = "false";
      showMessage(headlessMsg, "正在停止并移除无人值守系统服务（请在管理员授权窗口点「是」）…");
    }
    render();
    try {
      const next = await hostRequest("headless/uninstall", {}, timeoutSignal(65000));
      updateStatus(next);
      if (headlessMsg) {
        headlessMsg.dataset.error = "false";
        showMessage(headlessMsg, "已关闭无人值守系统服务，已切回普通应用内被控模式。");
      }
    } catch (error) {
      if (headlessMsg) {
        headlessMsg.dataset.error = "true";
        showMessage(headlessMsg, errorText(error, "关闭无人值守系统服务失败，请重试。"));
      }
    } finally {
      headlessBusy = false;
      render();
      void refresh();
    }
  });
  syncNativeSwitchShortcuts(viewerShortcuts);
  window.addEventListener("load", () => syncNativeSwitchShortcuts(viewerShortcuts), { once: true });
  autoStartToggle?.addEventListener("change", async () => {
    if (!desktopKey || typeof window.linzhuoAutoStart !== "function") {
      return;
    }
    const want = autoStartToggle.checked;
    autoStartToggle.disabled = true;
    showMessage(autoStartError);
    try {
      autoStartToggle.checked = Boolean(await window.linzhuoAutoStart(want ? "enable" : "disable", desktopKey));
    } catch (error) {
      autoStartToggle.checked = !want;
      showMessage(autoStartError, errorText(error, "无法修改开机自启设置"));
    } finally {
      autoStartToggle.disabled = false;
    }
  });

  initializeUpdates(desktopKey, () => setSettingsOpen(true, "about"));
  initializeLanLogs(desktopKey);
  installWindowControls();
  window.addEventListener("load", installWindowControls, { once: true });
  initializeWake((payload) => hostRequest("wake", payload, timeoutSignal(5000)), openAliasModal);
}

function initializeNearby(connect) {
  if (nearbyOnly) installDeviceSearch(deviceList);
  closeAliasBtn?.addEventListener("click", closeAliasModal);
  document.querySelector("#alias-cancel")?.addEventListener("click", closeAliasModal);
  aliasBackdrop?.addEventListener("click", (event) => {
    if (event.target === aliasBackdrop) {
      closeAliasModal();
    }
  });
  aliasForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    if (commitProfile && !commitProfile()) return;
    if (aliasTarget && aliasInput.value !== getDeviceAlias(aliasTarget)) {
      setDeviceAlias(aliasTarget, aliasInput.value);
    }
    closeAliasModal();
  });
  aliasResetBtn?.addEventListener("click", () => {
    aliasInput.value = "";
    aliasInput.dispatchEvent(new Event("input", { bubbles:true }));
    aliasInput.focus();
  });
  onAliasesChange(() => {
    updateDevices(status.devices || [], true);
    updateButtons();
  });

  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      if (localNameEditing) {
        setLocalNameEditing(false);
      }
      if (aliasBackdrop && !aliasBackdrop.hidden) {
        closeAliasModal();
      }
      if (manualBackdrop && !manualBackdrop.hidden) {
        setManualOpen(false);
      }
    }
  }, true);
  deviceList.addEventListener("click", (event) => {
    const filesBtn = event.target.closest(".device-files-btn");
    if (filesBtn) {
      event.stopPropagation();
      const target = devices.find(({ id }) => id === filesBtn.dataset.filesDevice);
      if (target) {
        onOpenFileManager?.(target);
      }
      return;
    }
    const termBtn = event.target.closest(".device-terminal-btn");
    if (termBtn) {
      event.stopPropagation();
      const target = devices.find(({ id }) => id === termBtn.dataset.terminalDevice);
      if (target) {
        openRemoteTerminal(target);
      }
      return;
    }
    const renameBtn = event.target.closest(".device-rename");
    if (renameBtn) {
      event.stopPropagation();
      const target = devices.find(({ id }) => id === renameBtn.dataset.renameDevice);
      if (target) {
        openAliasModal(target);
      }
      return;
    }
    const card = event.target.closest(".device-card");
    const device = card && devices.find(({ id }) => id === card.dataset.device);
    if (device) {
      void requestDevice(device, connect);
    }
  });
  cancelButton.addEventListener("click", () => {
    window.linzhuoPhoneHost?.resume?.forget();
    endOutgoing();
  });
  if (!nearbyOnly) {
    pairingAddress?.addEventListener("change", render);
    hostNetworkScope?.addEventListener("change", () => {
      showMessage(hostNetworkFeedback);
      render();
    });
    for (const btn of hostNetworkSegButtons) {
      btn.addEventListener("click", () => {
        if (btn.disabled) return;
        hostNetworkScope.value = btn.dataset.scopeValue;
        showMessage(hostNetworkFeedback);
        render();
        if (btn.dataset.scopeValue === "custom") {
          hostNetworkCIDRs?.focus();
        }
      });
    }
    hostNetworkForm?.addEventListener("submit", (event) => {
      event.preventDefault();
      if (hostNetworkSave.disabled) return;
      showMessage(hostNetworkFeedback);
      const scope = hostNetworkScope.value;
      const cidrs = scope === "custom" ? hostNetworkCIDRs.value.split(/[\s,，]+/).filter(Boolean) : [];
      void changeHost("network", { scope, cidrs });
    });
    startButton.addEventListener("click", () => void changeHost("start"));
    stopButton.addEventListener("click", () => void changeHost("stop"));
    shareOnLaunch.addEventListener("change", () => void changeHost("share-on-launch", { enabled: shareOnLaunch.checked }));
    copyButton.addEventListener("click", () => void copyInvite(copyFeedback));
    hostCopyQuick?.addEventListener("click", () => void copyInvite(hostQuickFeedback));
    allowButton.addEventListener("click", () => void approve(true, status.request?.canRemember === true));
    allowOnceButton.addEventListener("click", () => void approve(true));
    forgetControllers.addEventListener("click", () => void changeHost("forget-controllers"));
    rejectButton.addEventListener("click", () => void approve(false));
  }
  window.addEventListener("focus", () => {
    void refresh();
    if (desktopKey && isMacPlatform() && (status.screenPermission !== true || status.accessibilityPermission !== true)) {
      setTimeout(() => void refresh(), 650);
    }
  });
  document.addEventListener("visibilitychange", () => void refresh());
  document.addEventListener("fullscreenchange", () => {
    (document.fullscreenElement || document.body).append(incoming);
  });
  window.addEventListener("pagehide", () => {
    pageAvailable = false;
    clearTimeout(timer);
    endOutgoing();
  });
  window.addEventListener("pageshow", () => {
    pageAvailable = true;
    void refresh();
  });
  void refresh();
}
