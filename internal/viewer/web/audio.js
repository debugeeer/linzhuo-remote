import {
  DEFAULT_AUDIO_DEVICE_LABEL,
  buildMicAudioConstraints,
  enumerateAudioDevices,
  loadAudioInputDeviceId,
  loadAudioOutputDeviceId,
  normalizeDeviceId,
  onAudioDeviceSelectionChange,
  resolveEffectiveDeviceId,
  saveAudioInputDeviceId,
  saveAudioOutputDeviceId,
  supportsAudioOutputSelection,
  watchAudioDeviceChanges,
} from "./audio-devices.js";
import { viewerPlatform } from "./keymap.js";
import { logClient } from "./logs.js";
import { platformShortcuts } from "./shortcuts.js";

const button = globalThis.document?.querySelector("#audio-toggle");
const quickAudio = globalThis.document?.querySelector("#session-audio");
const buttonState = globalThis.document?.querySelector("#audio-toggle-state");
const feedback = globalThis.document?.querySelector("#audio-feedback");
const handoffButton = globalThis.document?.querySelector("#audio-handoff");
const handoffText = globalThis.document?.querySelector("#audio-handoff-text");

const VOICE_KEY = "linzhuo.voiceInput.v3";
// Consider remote audio "actively outputting" if non-silent audio was observed
// within the last 4 seconds (covers short pauses between spoken sentences).
const SOUND_ACTIVE_WINDOW_MS = 4000;
const SOUND_LEVEL_THRESHOLD = 0.003;

const contexts = new WeakMap();
const activeContexts = new Set();
const mountedAudioSettings = new Set();
// activeAudio tracks the currently visible remote session (always owns mic input).
// soundOwner tracks which remote session is currently outputting system audio.
// When switching away from a device that is actively playing sound, soundOwner
// stays pinned to the previous device until the user clicks the top-right prompt.
let activeAudio = null;
let soundOwner = null;
let soundMonitorTimer = 0;
let feedbackTimer = 0;
let stateListener = null;

// Remote voice input is on by default like dedicated remote desktop tools; the
// controller microphone only feeds the visible session and is released when
// the user turns it off (Ctrl+Alt+M) or no session is shown.
const MIC_PROMPT_HINT_DELAY_MS = 2200;
const MIC_OPEN_TIMEOUT_MS = 30000;
const MIC_REPLACE_TIMEOUT_MS = 4000;
const BASE_MIC_AUDIO_CONSTRAINTS = Object.freeze({
  // Echo cancellation and noise suppression stay on; automatic gain is
  // off because it amplifies speaker leakage into a howling loop when
  // the two computers sit next to each other.
  echoCancellation: true,
  noiseSuppression: true,
  autoGainControl: false,
  channelCount: 1,
});
let voiceEnabled = loadVoicePreference();
let micUserDisabled = !voiceEnabled;
let micTimedOut = false;
let sourceMicTrack = null;
let sourceMicDeviceId = "";
let pendingMicRequest = null;
let pendingMicDeviceId = "";
let micOwner = null;
let micQueue = Promise.resolve();

function loadVoicePreference() {
  try {
    return localStorage.getItem(VOICE_KEY) !== "off";
  } catch {
    return true;
  }
}

function saveVoicePreference(enabled) {
  try {
    localStorage.setItem(VOICE_KEY, enabled ? "on" : "off");
  } catch {
    // Ignore unavailable storage.
  }
}

function show(message = "") {
  if (!feedback) {
    return;
  }
  clearTimeout(feedbackTimer);
  feedback.textContent = message;
  feedback.hidden = !message;
  if (message) {
    feedbackTimer = setTimeout(() => show(), 7000);
  }
}

function notify(session = activeAudio?.session) {
  stateListener?.(session || null);
}

function isOutputtingSound(ctx) {
  return Boolean(
    ctx &&
    ctx.enabled &&
    ctx.ready &&
    ctx.supported &&
    !ctx.player.paused &&
    ctx.lastSoundAt > 0 &&
    (Date.now() - ctx.lastSoundAt) <= SOUND_ACTIVE_WINDOW_MS
  );
}

function renderHandoff() {
  if (!handoffButton || !handoffText) {
    return;
  }
  const showPrompt = Boolean(
    activeAudio &&
    soundOwner &&
    soundOwner !== activeAudio &&
    soundOwner.enabled &&
    contexts.has(soundOwner.session)
  );
  if (!showPrompt) {
    handoffButton.hidden = true;
    return;
  }
  const sourceName = soundOwner.session?.name || "原设备";
  const targetName = activeAudio.session?.name || "当前设备";
  handoffText.textContent = `声音来自 ${sourceName}`;
  handoffButton.title = `当前声音输出仍来自 ${sourceName}，点击切换到 ${targetName}`;
  handoffButton.hidden = false;
}

async function sampleSoundOwnerActivity() {
  const ctx = soundOwner;
  if (!ctx || !ctx.enabled || !contexts.has(ctx.session)) {
    return;
  }
  const statsSource = ctx.audioReceiver || ctx.session?.peer;
  if (!statsSource?.getStats) {
    return;
  }
  let report;
  try {
    report = await statsSource.getStats();
  } catch {
    return;
  }
  if (soundOwner !== ctx || !ctx.enabled) {
    return;
  }
  let inbound = null;
  for (const entry of report.values()) {
    if (entry.type === "inbound-rtp" && (entry.kind === "audio" || entry.mediaType === "audio")) {
      inbound = entry;
      break;
    }
  }
  if (!inbound) {
    return;
  }
  const now = Date.now();
  const level = Number(inbound.audioLevel) || 0;
  const energy = Number.isFinite(inbound.totalAudioEnergy) ? Number(inbound.totalAudioEnergy) : null;
  let rms = 0;
  if (energy !== null && ctx.prevEnergy !== null && ctx.prevEnergyAt > 0) {
    const dt = (now - ctx.prevEnergyAt) / 1000;
    if (dt > 0.05) {
      rms = Math.sqrt(Math.max(0, energy - ctx.prevEnergy) / dt);
    }
  }
  if (energy !== null) {
    ctx.prevEnergy = energy;
    ctx.prevEnergyAt = now;
  }
  if (level >= SOUND_LEVEL_THRESHOLD || rms >= SOUND_LEVEL_THRESHOLD) {
    ctx.lastSoundAt = now;
  }
}

function syncSoundMonitor() {
  const need = Boolean(soundOwner && soundOwner.enabled && contexts.has(soundOwner.session));
  if (need && !soundMonitorTimer) {
    soundMonitorTimer = setInterval(() => void sampleSoundOwnerActivity(), 500);
    void sampleSoundOwnerActivity();
  } else if (!need && soundMonitorTimer) {
    clearInterval(soundMonitorTimer);
    soundMonitorTimer = 0;
  }
}

function switchSoundOwner(nextCtx, allowAutoEnable = true) {
  if (soundOwner && soundOwner !== nextCtx) {
    setSessionAudio(soundOwner, false, false);
  }
  soundOwner = nextCtx || null;
  if (soundOwner && allowAutoEnable && soundOwner.ready && soundOwner.supported && !soundOwner.manualMute) {
    setSessionAudio(soundOwner, true, false);
  }
  render();
  renderHandoff();
  syncSoundMonitor();
}

export function switchSoundToActive() {
  if (!activeAudio || soundOwner === activeAudio) {
    renderHandoff();
    return;
  }
  const prevName = soundOwner?.session?.name || "";
  activeAudio.manualMute = false;
  switchSoundOwner(activeAudio, true);
  logClient("audio", `sound output switched ${prevName ? `${prevName} -> ` : ""}${activeAudio.session?.name || ""}`, activeAudio.session?.name || "");
}

export function refreshAudioLabels() {
  render();
}

function render() {
  if (!button) {
    renderHandoff();
    return;
  }
  const target = soundOwner || activeAudio;
  const enabled = Boolean(target?.enabled);
  button.hidden = !target?.ready || !target.supported;
  const source = target?.session?.name || "远端设备";
  for (const control of [button, quickAudio]) {
    if (!control) continue;
    control.hidden = button.hidden;
    control.setAttribute("aria-pressed", String(enabled));
    control.setAttribute("aria-label", `远端声音，来自 ${source}`);
    control.title = `${enabled ? "静音" : "开启声音"} · ${source}`;
  }
  if (quickAudio) quickAudio.textContent = enabled ? "声音开" : "已静音";
  if (buttonState) {
    buttonState.textContent = enabled ? "已开" : "静音";
  } else {
    button.textContent = enabled ? "声音已开" : "声音已关";
  }
  renderHandoff();
}

function sendControl(context, type) {
  const channel = context.session.control;
  if (channel?.readyState !== "open") {
    return false;
  }
  try {
    channel.send(JSON.stringify({ type }));
    return true;
  } catch {
    return false;
  }
}

function send(context, enabled) {
  return sendControl(context, enabled ? "audio-start" : "audio-stop");
}

function applyLowLatencyAudioHints(receiver) {
  if (!receiver) {
    return;
  }
  try {
    if ("playoutDelayHint" in receiver) {
      receiver.playoutDelayHint = 0;
    }
    if ("jitterBufferTarget" in receiver) {
      receiver.jitterBufferTarget = 0;
    }
  } catch {
    // Ignore unsupported low-latency receiver hints.
  }
}

function pausePlayer(context) {
  context.player.muted = true;
  context.player.pause();
}

function playPlayer(context) {
  if (!context.player.srcObject) {
    return;
  }
  const revision = context.revision;
  void context.player.play().catch(() => {
    if (context.revision === revision && context.enabled) {
      setSessionAudio(context, false, false);
      if (activeAudio === context) {
        show("点击画面后将自动开启远端声音");
      }
    }
  });
}

function setSessionAudio(context, enabled, userInitiated = false) {
  if (!context) {
    return;
  }
  if (userInitiated) {
    context.manualMute = !enabled;
  }
  if (enabled && (!context.ready || !context.supported)) {
    return;
  }
  if (context.enabled === enabled) {
    if (enabled) {
      applyLowLatencyAudioHints(context.audioReceiver);
      context.player.muted = false;
      playPlayer(context);
    }
    if (activeAudio === context) {
      render();
    }
    return;
  }
  if (!send(context, enabled)) {
    context.enabled = false;
    pausePlayer(context);
    if (activeAudio === context) {
      render();
      if (userInitiated) {
        show("当前连接无法切换声音");
      }
    }
    return;
  }
  context.enabled = enabled;
  context.revision++;
  if (enabled) {
    applyLowLatencyAudioHints(context.audioReceiver);
    context.player.muted = false;
    playPlayer(context);
  } else {
    pausePlayer(context);
    context.lastSoundAt = 0;
    context.prevEnergy = null;
    context.prevEnergyAt = 0;
  }
  if (activeAudio === context || soundOwner === context) {
    render();
  }
  syncSoundMonitor();
}

// ---------- Controller microphone (remote voice input) ----------

function micTarget() {
  const ctx = activeAudio;
  if (!voiceEnabled || !ctx || globalThis.document?.hidden) {
    return null;
  }
  if (!ctx.ready || !ctx.micSupported || ctx.micPausedError || !ctx.micSender || !contexts.has(ctx.session)) {
    return null;
  }
  return ctx;
}

function micErrorText(error) {
  const name = error?.name || "";
  if (name === "NotFoundError" || name === "DevicesNotFoundError") {
    return "未检测到本机麦克风，无法向对方输入语音";
  }
  if (name === "NotAllowedError" || name === "PermissionDeniedError") {
    const os = viewerPlatform();
    if (os === "darwin") {
      return "本机未允许麦克风权限，请在「系统设置 → 隐私与安全性 → 麦克风」允许邻桌后重试";
    }
    if (os === "linux") {
      return "本机未允许麦克风权限，请在浏览器或系统隐私设置中允许后重试";
    }
    return "本机未允许麦克风权限，请在 Windows「设置 → 隐私和安全性 → 麦克风」允许后重试";
  }
  if (name === "NotReadableError" || name === "TrackStartError") {
    return "本机麦克风正被其他程序独占，暂无法输入语音";
  }
  return "无法打开本机麦克风，暂无法向对方输入语音";
}

const recoveryRequests = new WeakSet();

function stopMediaStream(stream, exceptTrack = null) {
  if (!stream?.getTracks) {
    return;
  }
  for (const track of stream.getTracks()) {
    if (track === exceptTrack || track === sourceMicTrack) {
      continue;
    }
    try {
      track.stop();
    } catch {
      // Ignore already-stopped tracks.
    }
  }
}

function syncMountedAudioSettingsFromStorage() {
  for (const instance of mountedAudioSettings) {
    try {
      instance.syncFromStorage();
    } catch {
      // Ignore UI sync errors.
    }
  }
}

function refreshMountedAudioSettings(reason = "mic-granted") {
  for (const instance of mountedAudioSettings) {
    try {
      void instance.refresh(reason);
    } catch {
      // Ignore UI refresh errors.
    }
  }
}

async function applySinkIdToPlayer(player, deviceId) {
  if (!player || typeof player.setSinkId !== "function") {
    return false;
  }
  const sinkId = normalizeDeviceId(deviceId);
  try {
    await player.setSinkId(sinkId);
    return true;
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error || "unknown");
    logClient("audio", `setSinkId(${sinkId || "default"}) failed: ${detail}`, "", "warn");
    return false;
  }
}

function applySavedOutputIfConfigured(ctx) {
  if (!ctx?.player) {
    return;
  }
  const savedOutputId = loadAudioOutputDeviceId();
  if (!savedOutputId || !supportsAudioOutputSelection()) {
    return;
  }
  if (ctx.appliedSinkId === savedOutputId) {
    return;
  }
  ctx.appliedSinkId = savedOutputId;
  void applySinkIdToPlayer(ctx.player, savedOutputId).then((ok) => {
    if (!ok && ctx.appliedSinkId === savedOutputId) {
      ctx.appliedSinkId = "";
    }
  });
}

export async function applyAudioOutputDevice(deviceId) {
  if (!supportsAudioOutputSelection()) {
    return { supported: false, applied: 0 };
  }
  const sinkId = normalizeDeviceId(deviceId);
  const targets = new Set(activeContexts);
  if (activeAudio) targets.add(activeAudio);
  if (soundOwner) targets.add(soundOwner);
  let applied = 0;
  await Promise.all([...targets].map(async (ctx) => {
    if (!ctx?.player || typeof ctx.player.setSinkId !== "function") {
      return;
    }
    const ok = await applySinkIdToPlayer(ctx.player, sinkId);
    if (ok) {
      ctx.appliedSinkId = sinkId;
      applied += 1;
    }
  }));
  return { supported: true, applied };
}

function isMissingOrOverconstrainedDeviceError(error) {
  const name = error?.name || "";
  return name === "NotFoundError" || name === "DevicesNotFoundError" || name === "OverconstrainedError";
}

function adoptSourceMicTrack(track, deviceId = "") {
  if (!track || track.readyState !== "live") {
    return null;
  }
  track.addEventListener("ended", () => {
    if (sourceMicTrack === track) {
      sourceMicTrack = null;
      sourceMicDeviceId = "";
      void requestMicSync();
    }
  }, { once: true });
  sourceMicTrack = track;
  sourceMicDeviceId = normalizeDeviceId(deviceId);
  return track;
}

function canAutoRecoverMic() {
  const ctx = activeAudio;
  return Boolean(
    micTimedOut &&
    !micUserDisabled &&
    ctx &&
    !globalThis.document?.hidden &&
    ctx.ready &&
    ctx.micSupported &&
    !ctx.micPausedError &&
    ctx.micSender &&
    contexts.has(ctx.session)
  );
}

function micTimeoutConfig() {
  const overrides = typeof window !== "undefined" ? window.__linzhuoMicTimeouts : null;
  const openMs = Number(overrides?.openMs);
  const hintMs = Number(overrides?.hintMs);
  const replaceMs = Number(overrides?.replaceMs);
  return {
    openMs: Number.isFinite(openMs) && openMs > 0 ? openMs : MIC_OPEN_TIMEOUT_MS,
    hintMs: Number.isFinite(hintMs) && hintMs > 0 ? hintMs : MIC_PROMPT_HINT_DELAY_MS,
    replaceMs: Number.isFinite(replaceMs) && replaceMs > 0 ? replaceMs : MIC_REPLACE_TIMEOUT_MS,
  };
}

async function replaceMicTrack(sender, track) {
  if (!sender?.replaceTrack) {
    throw new Error("missing micSender");
  }
  const { replaceMs } = micTimeoutConfig();
  let timer = 0;
  try {
    await Promise.race([
      Promise.resolve().then(() => sender.replaceTrack(track)),
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error(`replaceTrack timed out after ${replaceMs}ms`)), replaceMs);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

async function requestMicStream(requestedDeviceId) {
  const audio = buildMicAudioConstraints(BASE_MIC_AUDIO_CONSTRAINTS, requestedDeviceId);
  try {
    const stream = await navigator.mediaDevices.getUserMedia({ audio, video: false });
    return { stream, fellBackToDefault: false };
  } catch (error) {
    if (!requestedDeviceId || !isMissingOrOverconstrainedDeviceError(error)) {
      throw error;
    }
    logClient(
      "mic",
      `preferred input device unavailable (${error?.name || "error"}), retrying system default`,
      activeAudio?.session?.name || "",
      "warn",
    );
    const fallbackStream = await navigator.mediaDevices.getUserMedia({
      audio: BASE_MIC_AUDIO_CONSTRAINTS,
      video: false,
    });
    return { stream: fallbackStream, fellBackToDefault: true };
  }
}

async function openSourceMic(requestedDeviceId = loadAudioInputDeviceId()) {
  const targetDeviceId = normalizeDeviceId(requestedDeviceId);
  if (sourceMicTrack?.readyState === "live" && sourceMicDeviceId === targetDeviceId) {
    return sourceMicTrack;
  }
  if (sourceMicTrack) {
    releaseSourceMic();
  }
  if (!navigator.mediaDevices?.getUserMedia) {
    throw new Error("当前环境不支持麦克风采集");
  }
  const { openMs, hintMs } = micTimeoutConfig();
  let request = pendingMicRequest && pendingMicDeviceId === targetDeviceId ? pendingMicRequest : null;
  if (!request) {
    request = requestMicStream(targetDeviceId);
    pendingMicRequest = request;
    pendingMicDeviceId = targetDeviceId;
    void request.finally(() => {
      if (pendingMicRequest === request) {
        pendingMicRequest = null;
        pendingMicDeviceId = "";
      }
    }).catch(() => {});
  }
  let settled = false;
  let shownPromptHint = false;
  let hintTimer = 0;
  let timeoutTimer = 0;
  if (hintMs < openMs) {
    hintTimer = setTimeout(() => {
      if (!settled && activeAudio && voiceEnabled) {
        shownPromptHint = true;
        show("正在等待系统麦克风授权…");
      }
    }, hintMs);
  }
  const timeout = new Promise((_, reject) => {
    timeoutTimer = setTimeout(() => {
      const error = new Error("获取本机麦克风超时，授权完成后将自动开启，或按快捷键重试");
      error.linzhuo = true;
      error.timedOut = true;
      reject(error);
    }, openMs);
  });
  let result;
  try {
    result = await Promise.race([request, timeout]);
    settled = true;
  } catch (error) {
    settled = true;
    if (error?.timedOut) {
      // macOS TCC or browser permission dialogs can stay open longer than our
      // wait window; if the user clicks Allow afterwards, adopt the live track
      // automatically instead of immediately killing it.
      if (!recoveryRequests.has(request)) {
        recoveryRequests.add(request);
        void request.then((lateResult) => {
          const late = lateResult?.stream;
          const lateFallback = Boolean(lateResult?.fellBackToDefault);
          const [lateTrack, ...extras] = late?.getAudioTracks?.() || [];
          for (const extra of extras) {
            try { extra.stop(); } catch { /* ignore */ }
          }
          const effectiveLateDeviceId = lateFallback ? "" : targetDeviceId;
          const currentWantedId = loadAudioInputDeviceId();
          if (
            lateTrack &&
            lateTrack.readyState === "live" &&
            !sourceMicTrack &&
            canAutoRecoverMic() &&
            (lateFallback || currentWantedId === targetDeviceId)
          ) {
            adoptSourceMicTrack(lateTrack, effectiveLateDeviceId);
            if (lateFallback) {
              saveAudioInputDeviceId("", globalThis.localStorage, { notify: false });
              syncMountedAudioSettingsFromStorage();
            }
            micTimedOut = false;
            voiceEnabled = true;
            logClient("mic", "recovered microphone after delayed OS permission grant", activeAudio?.session?.name || "");
            show(lateFallback ? "原定麦克风不可用，已自动切换为跟随系统默认" : "麦克风已授权并自动开启");
            refreshMountedAudioSettings("mic-granted");
            void requestMicSync();
            return;
          }
          stopMediaStream(late);
        }).catch(() => {});
      }
      throw error;
    }
    void request.then((res) => stopMediaStream(res?.stream)).catch(() => {});
    throw new Error(error?.linzhuo ? error.message : micErrorText(error));
  } finally {
    clearTimeout(hintTimer);
    clearTimeout(timeoutTimer);
  }
  if (shownPromptHint && feedback?.textContent === "正在等待系统麦克风授权…") {
    show();
  }
  const stream = result?.stream;
  const fellBackToDefault = Boolean(result?.fellBackToDefault);
  const [track, ...extras] = stream?.getAudioTracks?.() || [];
  for (const extra of extras) {
    try { extra.stop(); } catch { /* ignore */ }
  }
  if (!track) {
    throw new Error("未检测到本机麦克风，无法向对方输入语音");
  }
  const effectiveDeviceId = fellBackToDefault ? "" : targetDeviceId;
  const adopted = adoptSourceMicTrack(track, effectiveDeviceId);
  if (!adopted) {
    throw new Error("本机麦克风采集已中断，请重试");
  }
  if (fellBackToDefault) {
    saveAudioInputDeviceId("", globalThis.localStorage, { notify: false });
    syncMountedAudioSettingsFromStorage();
    show("原定麦克风不可用，已自动切换为跟随系统默认");
  }
  if (mountedAudioSettings.size > 0) {
    refreshMountedAudioSettings("mic-granted");
  }
  return adopted;
}

function releaseSourceMic() {
  const prev = sourceMicTrack;
  sourceMicTrack = null;
  sourceMicDeviceId = "";
  if (prev) {
    try {
      prev.stop();
    } catch {
      // Ignore stop errors.
    }
  }
}

async function detachMic(ctx) {
  if (!ctx) {
    return;
  }
  if (ctx.micEnabled) {
    sendControl(ctx, "mic-stop");
    ctx.micEnabled = false;
  }
  if (ctx.micSender) {
    try {
      await replaceMicTrack(ctx.micSender, null);
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error || "unknown");
      // Never reuse a track with a sender we could not detach.
      releaseSourceMic();
      logClient("mic", `detach replaceTrack(null) failed: ${detail}`, ctx.session?.name || "", "warn");
    }
  }
  if (micOwner === ctx) {
    micOwner = null;
  }
  notify(ctx.session);
}

async function syncMicOnce() {
  const target = micTarget();
  if (micOwner && micOwner !== target) {
    await detachMic(micOwner);
  }
  if (!target) {
    releaseSourceMic();
    notify();
    return;
  }
  const desiredInputId = loadAudioInputDeviceId();
  const deviceChanged = Boolean(sourceMicTrack && sourceMicDeviceId !== desiredInputId);
  const senderMatches = !("track" in target.micSender) || target.micSender.track === sourceMicTrack;
  if (micOwner === target && target.micEnabled && sourceMicTrack?.readyState === "live" && senderMatches && !deviceChanged) {
    sourceMicTrack.enabled = true;
    return;
  }
  if (deviceChanged) {
    releaseSourceMic();
  }
  let track;
  try {
    track = await openSourceMic(desiredInputId);
  } catch (error) {
    if (micOwner) {
      await detachMic(micOwner);
    }
    micTimedOut = Boolean(error?.timedOut);
    voiceEnabled = false;
    const msg = error instanceof Error && error.message ? error.message : "无法打开本机麦克风";
    logClient("mic", `openSourceMic failed: ${msg}`, target.session?.name || "", "error");
    show(msg);
    notify();
    return;
  }
  micTimedOut = false;
  if (micTarget() !== target) {
    // The user switched sessions or turned voice off while the mic opened.
    requestMicSync();
    return;
  }
  // A switch can complete while replaceTrack is pending. Do not feed the
  // former session until its identity and foreground state are rechecked.
  track.enabled = false;
  try {
    await replaceMicTrack(target.micSender, track);
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error || "unknown");
    logClient("mic", `replaceTrack failed: ${detail}`, target.session?.name || "", "error");
    target.micPausedError = true;
    releaseSourceMic();
    if (target.micEnabled) {
      sendControl(target, "mic-stop");
      target.micEnabled = false;
    }
    if (micOwner === target) {
      micOwner = null;
    }
    show("当前连接无法发送麦克风语音，请重试或重新连接");
    notify(target.session);
    return;
  }
  if (micTarget() !== target || sourceMicTrack !== track || track.readyState !== "live") {
    await detachMic(target);
    void requestMicSync();
    return;
  }
  if (deviceChanged) {
    logClient("mic", `switched input device to ${sourceMicDeviceId || "default"}`, target.session?.name || "");
  }
  if (!target.micEnabled) {
    if (!sendControl(target, "mic-start")) {
      logClient("mic", "mic-start skipped: control channel not open", target.session?.name || "", "warn");
      await detachMic(target);
      releaseSourceMic();
      notify(target.session);
      return;
    }
    target.micEnabled = true;
    logClient("mic", "mic-start sent", target.session?.name || "");
  }
  track.enabled = true;
  micOwner = target;
  notify(target.session);
}

function requestMicSync() {
  micQueue = micQueue.then(syncMicOnce).catch((error) => {
    const detail = error instanceof Error ? error.message : String(error || "unknown");
    logClient("mic", `syncMicOnce unexpected error: ${detail}`, activeAudio?.session?.name || "", "error");
  });
  return micQueue;
}

export function voiceInputEnabled() {
  return voiceEnabled;
}

export function setVoiceInput(enabled) {
  voiceEnabled = Boolean(enabled);
  micUserDisabled = !voiceEnabled;
  micTimedOut = false;
  saveVoicePreference(voiceEnabled);
  if (voiceEnabled && activeAudio) {
    activeAudio.micPausedError = false;
  }
  logClient(
    "mic",
    `toggle enabled=${voiceEnabled} ready=${Boolean(activeAudio?.ready)} supported=${Boolean(activeAudio?.micSupported)} hidden=${Boolean(globalThis.document?.hidden)}`,
    activeAudio?.session?.name || "",
  );
  if (voiceEnabled && activeAudio?.ready && !activeAudio.micSupported) {
    show(activeAudio.micProblem || "对方电脑暂未安装虚拟麦克风：请在对方电脑的「设置与更新」点「一键安装虚拟麦克风」（主控电脑无需安装）");
  } else if (activeAudio?.ready) {
    const micKey = platformShortcuts().mic;
    show(voiceEnabled ? "麦克风语音输入已开启" : `麦克风语音输入已关闭（${micKey} 可重新开启）`);
  } else {
    show();
  }
  notify();
  void requestMicSync();
}

export function toggleVoiceInput() {
  if (voiceEnabled && activeAudio?.micPausedError) {
    setVoiceInput(true);
    return;
  }
  setVoiceInput(!voiceEnabled);
}

export function onAudioStateChange(listener) {
  stateListener = listener;
}

export function isMicActive(session) {
  const ctx = session && contexts.get(session);
  return Boolean(ctx && ctx.micEnabled && micOwner === ctx && sourceMicTrack?.readyState === "live");
}

export function getActiveAudioTrack(session) {
  const ctx = session && contexts.get(session);
  if (!ctx || !ctx.enabled || ctx.player.muted) {
    return null;
  }
  const stream = ctx.player.srcObject;
  const tracks = typeof stream?.getAudioTracks === "function" ? stream.getAudioTracks() : [];
  return tracks.find((track) => track && track.readyState === "live" && track.enabled !== false) || null;
}

// ---------- Session lifecycle ----------

// A background reconnect negotiates tracks before it is ever selected.
// Register it without selecting a sound owner or opening the microphone.
export function prepareAudio(session) {
  let ctx = contexts.get(session);
  if (!ctx) {
    const player = new Audio();
    player.preload = "none";
    player.muted = true;
    ctx = {
      session,
      player,
      audioReceiver: null,
      ready: false,
      supported: false,
      enabled: false,
      manualMute: false,
      revision: 0,
      lastSoundAt: 0,
      prevEnergy: null,
      prevEnergyAt: 0,
      micSupported: false,
      micPausedError: false,
      micDevice: "",
      micProblem: "",
      micSender: null,
      micEnabled: false,
      reportedReady: false,
      appliedSinkId: "",
    };
    contexts.set(session, ctx);
    activeContexts.add(ctx);
  }
  return ctx;
}

export function attachAudio(session) {
  if (!session) {
    if (soundOwner) {
      setSessionAudio(soundOwner, false, false);
      soundOwner = null;
    }
    if (sourceMicTrack) sourceMicTrack.enabled = false;
    activeAudio = null;
    render();
    syncSoundMonitor();
    show();
    void requestMicSync();
    return;
  }
  const ctx = prepareAudio(session);
  applySavedOutputIfConfigured(ctx);
  if (ctx !== activeAudio && sourceMicTrack) sourceMicTrack.enabled = false;
  const keepPreviousSound = Boolean(
    soundOwner &&
    soundOwner !== ctx &&
    contexts.has(soundOwner.session) &&
    isOutputtingSound(soundOwner)
  );
  ctx.micPausedError = false;
  activeAudio = ctx;
  show();
  if (keepPreviousSound) {
    // Keep sound output on the previous device that is actively playing audio,
    // while voice input (microphone) switches immediately to the newly active device.
    logClient("audio", `keep sound output on ${soundOwner.session?.name || ""} while viewing ${ctx.session?.name || ""}`, ctx.session?.name || "");
    render();
    syncSoundMonitor();
  } else {
    switchSoundOwner(ctx, true);
  }
  void requestMicSync();
}

export function detachAudio(session) {
  const ctx = session && contexts.get(session);
  if (!ctx) {
    return;
  }
  pausePlayer(ctx);
  ctx.player.srcObject = null;
  contexts.delete(session);
  activeContexts.delete(ctx);
  if (micOwner === ctx) {
    micOwner = null;
    ctx.micEnabled = false;
  }
  const wasActive = activeAudio === ctx;
  if (wasActive) {
    activeAudio = null;
  }
  if (soundOwner === ctx) {
    soundOwner = null;
    if (activeAudio && contexts.has(activeAudio.session)) {
      switchSoundOwner(activeAudio, true);
    } else {
      render();
      syncSoundMonitor();
    }
  } else if (wasActive) {
    render();
    show();
  }
  void requestMicSync();
}

export function updateAudio(session, options) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  Object.assign(ctx, options);
  if (!ctx.reportedReady && ctx.ready && ctx.supported && ctx.micSender && ctx.player.srcObject) {
    ctx.reportedReady = true;
    logClient("audio", `audio session ready background=${activeAudio !== ctx} mic=${ctx.micSupported}`, session.name);
  }
  if (!ctx.ready || !ctx.supported) {
    if (ctx.enabled) {
      send(ctx, false);
    }
    ctx.enabled = false;
    ctx.revision++;
    pausePlayer(ctx);
    if (soundOwner === ctx && activeAudio && activeAudio !== ctx && contexts.has(activeAudio.session)) {
      switchSoundOwner(activeAudio, true);
    }
  } else if (soundOwner === ctx && !ctx.manualMute && !ctx.enabled) {
    // Automatically activate audio for the session that currently owns sound output.
    setSessionAudio(ctx, true, false);
  } else if (!soundOwner && activeAudio === ctx && !ctx.manualMute && !ctx.enabled) {
    switchSoundOwner(ctx, true);
  }
  if (activeAudio === ctx || soundOwner === ctx) {
    render();
  }
  syncSoundMonitor();
  void requestMicSync();
}

export function receiveAudio(session, track, receiver = null) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  if (receiver) {
    ctx.audioReceiver = receiver;
    applyLowLatencyAudioHints(receiver);
  }
  ctx.player.srcObject = new MediaStream([track]);
  applySavedOutputIfConfigured(ctx);
  track.addEventListener?.("unmute", () => {
    if (soundOwner === ctx && ctx.enabled && ctx.player.paused) {
      playPlayer(ctx);
    }
  });
  if (soundOwner === ctx && ctx.enabled) {
    playPlayer(ctx);
  }
  syncSoundMonitor();
}

export function retryActiveAudio() {
  const target = soundOwner || activeAudio;
  if (!target) {
    return;
  }
  if (target.ready && target.supported && !target.manualMute && !target.enabled) {
    setSessionAudio(target, true, false);
  }
}

export function audioError(session, message) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  ctx.enabled = false;
  ctx.manualMute = true;
  ctx.revision++;
  pausePlayer(ctx);
  logClient("audio", `audio-error: ${typeof message === "string" ? message : "unknown"}`, session?.name || "", "error");
  if (soundOwner === ctx && activeAudio && activeAudio !== ctx && contexts.has(activeAudio.session)) {
    switchSoundOwner(activeAudio, true);
  } else if (activeAudio === ctx || soundOwner === ctx) {
    render();
    show(typeof message === "string" && message ? message : "对方电脑未能共享声音");
  }
  syncSoundMonitor();
}

export function micError(session, message, reason = "") {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  ctx.micEnabled = false;
  logClient("mic", `mic-error reason=${reason || "none"}: ${typeof message === "string" ? message : "unknown"}`, session?.name || "", "error");
  if (reason === "feedback") {
    // Howling was detected on the host: switch voice input off for this run
    // so the loop stops; the user can turn it back on with Ctrl+Alt+M.
    voiceEnabled = false;
  } else {
    // Pause voice input for this session without permanently locking out retries
    // via Ctrl+Alt+M or switching sessions if the host error was transient.
    ctx.micPausedError = true;
  }
  if (activeAudio === ctx || reason === "feedback") {
    show(typeof message === "string" && message ? message : "对方电脑未能开启远端语音输入");
  }
  notify(session);
  void requestMicSync();
}

export function mountAudioDeviceSettings(doc = globalThis.document, options = {}) {
  if (!doc) {
    return null;
  }
  const inputSelect = doc.querySelector("#audio-input-select");
  const outputSelect = doc.querySelector("#audio-output-select");
  const outputUnsupported = doc.querySelector("#audio-output-unsupported");
  const refreshBtn = doc.querySelector("#audio-devices-refresh");
  const settingsBackdrop = doc.querySelector("#settings-backdrop");
  if (!inputSelect && !outputSelect) {
    return null;
  }

  const storage = options.storage !== undefined ? options.storage : globalThis.localStorage;
  const mediaDevices = options.mediaDevices !== undefined
    ? options.mediaDevices
    : globalThis.navigator?.mediaDevices;
  let lastDevices = { inputs: [], outputs: [] };
  let refreshToken = 0;

  function outputSelectionSupported() {
    if (options.supportsOutput !== undefined) {
      return Boolean(options.supportsOutput);
    }
    return supportsAudioOutputSelection();
  }

  function syncOutputSupport() {
    const supported = outputSelectionSupported();
    if (outputSelect) {
      outputSelect.hidden = !supported;
      outputSelect.disabled = !supported;
    }
    if (outputUnsupported) {
      outputUnsupported.hidden = supported;
    }
    return supported;
  }

  function populateSelect(select, devices, savedId) {
    if (!select) {
      return "";
    }
    select.textContent = "";
    const defaultOpt = doc.createElement("option");
    defaultOpt.value = "";
    defaultOpt.textContent = DEFAULT_AUDIO_DEVICE_LABEL;
    select.appendChild(defaultOpt);

    for (const device of devices) {
      const opt = doc.createElement("option");
      opt.value = device.deviceId;
      opt.textContent = device.label;
      if (device.hasNativeLabel) {
        opt.setAttribute("data-i18n-ignore", "");
      }
      select.appendChild(opt);
    }
    const effective = resolveEffectiveDeviceId(savedId, devices);
    select.value = effective;
    return effective;
  }

  function syncFromStorage() {
    if (inputSelect) {
      inputSelect.value = resolveEffectiveDeviceId(loadAudioInputDeviceId(storage), lastDevices.inputs);
    }
    if (outputSelect && outputSelectionSupported()) {
      outputSelect.value = resolveEffectiveDeviceId(loadAudioOutputDeviceId(storage), lastDevices.outputs);
    }
  }

  async function refresh(reason = "manual") {
    const token = ++refreshToken;
    if (refreshBtn && reason === "manual") {
      refreshBtn.disabled = true;
    }
    try {
      const devices = await enumerateAudioDevices(mediaDevices);
      if (token !== refreshToken) {
        return devices;
      }
      lastDevices = devices;
      const outputSupported = syncOutputSupport();
      if (inputSelect) {
        populateSelect(inputSelect, devices.inputs, loadAudioInputDeviceId(storage));
      }
      if (outputSelect && outputSupported) {
        const savedOut = loadAudioOutputDeviceId(storage);
        const effectiveOut = populateSelect(outputSelect, devices.outputs, savedOut);
        if (reason === "devicechange" && savedOut) {
          if (!effectiveOut && devices.outputs.length > 0) {
            void applyAudioOutputDevice("");
          } else if (effectiveOut === savedOut) {
            void applyAudioOutputDevice(savedOut);
          }
        }
      }
      return devices;
    } finally {
      if (refreshBtn && token === refreshToken) {
        refreshBtn.disabled = false;
      }
    }
  }

  const onInputChange = () => {
    saveAudioInputDeviceId(inputSelect.value, storage);
  };
  const onOutputChange = () => {
    saveAudioOutputDeviceId(outputSelect.value, storage);
  };
  const onRefreshClick = () => {
    void refresh("manual");
  };

  inputSelect?.addEventListener("change", onInputChange);
  outputSelect?.addEventListener("change", onOutputChange);
  refreshBtn?.addEventListener("click", onRefreshClick);

  const unwatchChanges = watchAudioDeviceChanges(() => {
    void refresh("devicechange");
  }, {
    mediaDevices,
    debounceMs: options.debounceMs,
  });

  const unsubSelection = onAudioDeviceSelectionChange((detail) => {
    if (detail?.storage === storage) {
      syncFromStorage();
    }
  });

  let backdropObserver = null;
  if (settingsBackdrop && typeof MutationObserver !== "undefined") {
    let wasHidden = settingsBackdrop.hidden;
    backdropObserver = new MutationObserver(() => {
      const isHidden = settingsBackdrop.hidden;
      if (wasHidden && !isHidden) {
        void refresh("open");
      }
      wasHidden = isHidden;
    });
    backdropObserver.observe(settingsBackdrop, {
      attributes: true,
      attributeFilter: ["hidden"],
    });
  }

  const instance = {
    refresh,
    syncFromStorage,
    destroy() {
      refreshToken += 1;
      mountedAudioSettings.delete(instance);
      inputSelect?.removeEventListener("change", onInputChange);
      outputSelect?.removeEventListener("change", onOutputChange);
      refreshBtn?.removeEventListener("click", onRefreshClick);
      unwatchChanges();
      unsubSelection();
      backdropObserver?.disconnect();
    },
  };

  mountedAudioSettings.add(instance);
  syncOutputSupport();
  void refresh("init");
  return instance;
}

onAudioDeviceSelectionChange((detail) => {
  if (detail?.storage && detail.storage !== globalThis.localStorage) {
    return;
  }
  if (detail?.kind === "input") {
    void requestMicSync();
  } else if (detail?.kind === "output") {
    void applyAudioOutputDevice(detail.deviceId);
  }
});

globalThis.document?.addEventListener("visibilitychange", () => {
  void requestMicSync();
});

globalThis.navigator?.mediaDevices?.addEventListener?.("devicechange", () => {
  void requestMicSync();
});

function toggleSoundOutput() {
  show();
  const target = soundOwner || activeAudio;
  if (target) {
    setSessionAudio(target, !target.enabled, true);
  }
}

button?.addEventListener("click", toggleSoundOutput);
quickAudio?.addEventListener("click", toggleSoundOutput);

handoffButton?.addEventListener("click", (event) => {
  event.stopPropagation();
  switchSoundToActive();
  globalThis.document?.querySelector("#screen")?.focus?.({ preventScroll: true });
});
