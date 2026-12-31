import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { setImmediate as flush } from "node:timers/promises";
import { fileURLToPath } from "node:url";

import {
  AUDIO_INPUT_DEVICE_KEY,
  AUDIO_OUTPUT_DEVICE_KEY,
  DEFAULT_AUDIO_DEVICE_LABEL,
  buildMicAudioConstraints,
  enumerateAudioDevices,
  loadAudioInputDeviceId,
  loadAudioOutputDeviceId,
  normalizeDeviceId,
  onAudioDeviceSelectionChange,
  partitionAudioDevices,
  resolveEffectiveDeviceId,
  saveAudioInputDeviceId,
  saveAudioOutputDeviceId,
  supportsAudioOutputSelection,
  watchAudioDeviceChanges,
} from "./web/audio-devices.js";
import {
  applyAudioOutputDevice,
  attachAudio,
  detachAudio,
  isMicActive,
  mountAudioDeviceSettings,
  prepareAudio,
  receiveAudio,
  setVoiceInput,
  updateAudio,
} from "./web/audio.js";

const here = dirname(fileURLToPath(import.meta.url));

function createMemoryStorage() {
  const map = new Map();
  return {
    getItem(key) {
      return map.has(key) ? map.get(key) : null;
    },
    setItem(key, value) {
      map.set(key, String(value));
    },
    removeItem(key) {
      map.delete(key);
    },
    _map: map,
  };
}

function createMockElement(tagName = "div") {
  const listeners = new Map();
  const attrs = new Map();
  const children = [];
  let text = "";
  let val = "";
  const el = {
    tagName: tagName.toUpperCase(),
    hidden: false,
    disabled: false,
    children,
    get options() {
      return children;
    },
    get textContent() {
      return text;
    },
    set textContent(next) {
      text = String(next ?? "");
      if (text === "") {
        children.length = 0;
      }
    },
    get value() {
      return val;
    },
    set value(next) {
      val = String(next ?? "");
    },
    appendChild(child) {
      children.push(child);
      return child;
    },
    setAttribute(name, value) {
      attrs.set(name, String(value));
    },
    getAttribute(name) {
      return attrs.has(name) ? attrs.get(name) : null;
    },
    hasAttribute(name) {
      return attrs.has(name);
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      listeners.get(type)?.delete(fn);
    },
    dispatchEvent(type) {
      for (const fn of [...(listeners.get(type) || [])]) {
        fn({ target: el, type });
      }
    },
  };
  return el;
}

test("normalizeDeviceId maps empty, default, null, undefined, and non-strings to empty string", () => {
  assert.equal(normalizeDeviceId(""), "");
  assert.equal(normalizeDeviceId("   "), "");
  assert.equal(normalizeDeviceId("default"), "");
  assert.equal(normalizeDeviceId("DEFAULT"), "");
  assert.equal(normalizeDeviceId("  Default  "), "");
  assert.equal(normalizeDeviceId(null), "");
  assert.equal(normalizeDeviceId(undefined), "");
  assert.equal(normalizeDeviceId(123), "");
  assert.equal(normalizeDeviceId({}), "");
  assert.equal(normalizeDeviceId("usb-mic-1"), "usb-mic-1");
  assert.equal(normalizeDeviceId("  bt-headset-2  "), "bt-headset-2");
});

test("partitionAudioDevices splits inputs/outputs, filters synthetics, deduplicates, and assigns fallback labels", () => {
  assert.deepEqual(partitionAudioDevices(null), { inputs: [], outputs: [] });
  assert.deepEqual(partitionAudioDevices(undefined), { inputs: [], outputs: [] });

  const { inputs, outputs } = partitionAudioDevices([
    { kind: "audioinput", deviceId: "default", label: "Default - USB Mic" },
    { kind: "audioinput", deviceId: "communications", label: "Communications - USB Mic" },
    { kind: "audioinput", deviceId: "", label: "" },
    { kind: "videoinput", deviceId: "cam-1", label: "HD Webcam" },
    { kind: "audioinput", deviceId: "mic-1", label: "  Blue Yeti  ", groupId: "g1" },
    { kind: "audioinput", deviceId: "mic-1", label: "Duplicate Yeti", groupId: "g1" },
    { kind: "audioinput", deviceId: "mic-2", label: "", groupId: "g2" },
    { kind: "audiooutput", deviceId: "default", label: "Default - Speakers" },
    { kind: "audiooutput", deviceId: "COMMUNICATIONS", label: "Communications - Headset" },
    { kind: "audiooutput", deviceId: "", label: "" },
    { kind: "audiooutput", deviceId: "spk-1", label: "", groupId: "g3" },
    { kind: "audiooutput", deviceId: "spk-2", label: "Sony WH-1000XM5", groupId: "g4" },
    { kind: "audiooutput", deviceId: "spk-2", label: "Sony Duplicate", groupId: "g4" },
    // Same deviceId in both directions should remain separate.
    { kind: "audiooutput", deviceId: "mic-1", label: "Blue Yeti Headphone Jack", groupId: "g1" },
  ]);

  assert.deepEqual(inputs, [
    { deviceId: "mic-1", kind: "audioinput", label: "Blue Yeti", groupId: "g1", hasNativeLabel: true },
    { deviceId: "mic-2", kind: "audioinput", label: "麦克风 2", groupId: "g2", hasNativeLabel: false },
  ]);
  assert.deepEqual(outputs, [
    { deviceId: "spk-1", kind: "audiooutput", label: "扬声器 1", groupId: "g3", hasNativeLabel: false },
    { deviceId: "spk-2", kind: "audiooutput", label: "Sony WH-1000XM5", groupId: "g4", hasNativeLabel: true },
    { deviceId: "mic-1", kind: "audiooutput", label: "Blue Yeti Headphone Jack", groupId: "g1", hasNativeLabel: true },
  ]);

  // Pre-permission unlabeled devices get clean 1-based fallback labels.
  const unlabeled = partitionAudioDevices([
    { kind: "audioinput", deviceId: "id-in-1", label: "" },
    { kind: "audiooutput", deviceId: "id-out-1", label: "   " },
  ]);
  assert.equal(unlabeled.inputs[0].label, "麦克风 1");
  assert.equal(unlabeled.inputs[0].hasNativeLabel, false);
  assert.equal(unlabeled.outputs[0].label, "扬声器 1");
  assert.equal(unlabeled.outputs[0].hasNativeLabel, false);
});

test("resolveEffectiveDeviceId keeps present saved devices and falls back cleanly when unplugged", () => {
  const available = [
    { deviceId: "mic-1", label: "Built-in Mic" },
    { deviceId: "mic-usb", label: "USB Mic" },
  ];
  assert.equal(resolveEffectiveDeviceId("", available), "");
  assert.equal(resolveEffectiveDeviceId("default", available), "");
  assert.equal(resolveEffectiveDeviceId("mic-usb", available), "mic-usb");
  // Unplugged headset / USB mic falls back to "" (system default).
  assert.equal(resolveEffectiveDeviceId("bt-headset-unplugged", available), "");
  assert.equal(resolveEffectiveDeviceId("mic-usb", []), "");
  assert.equal(resolveEffectiveDeviceId("mic-usb", null), "");
});

test("buildMicAudioConstraints leaves default path untouched and merges ideal deviceId when configured", () => {
  const base = Object.freeze({
    echoCancellation: true,
    noiseSuppression: true,
    autoGainControl: false,
    channelCount: 1,
  });

  // Default / empty / null / undefined -> reference-identical baseConstraints!
  assert.strictEqual(buildMicAudioConstraints(base, ""), base);
  assert.strictEqual(buildMicAudioConstraints(base, "default"), base);
  assert.strictEqual(buildMicAudioConstraints(base, null), base);
  assert.strictEqual(buildMicAudioConstraints(base, undefined), base);

  // Specific device -> merged copy with { ideal: id } and original untouched.
  const merged = buildMicAudioConstraints(base, "mic-usb-42");
  assert.notStrictEqual(merged, base);
  assert.deepEqual(merged, {
    echoCancellation: true,
    noiseSuppression: true,
    autoGainControl: false,
    channelCount: 1,
    deviceId: { ideal: "mic-usb-42" },
  });
  assert.equal("deviceId" in base, false);
});

test("supportsAudioOutputSelection safely inspects HTMLMediaElement.prototype.setSinkId", () => {
  assert.equal(supportsAudioOutputSelection({ setSinkId() {} }), true);
  assert.equal(supportsAudioOutputSelection({}), false);
  assert.equal(supportsAudioOutputSelection(null), false);

  const prev = Object.getOwnPropertyDescriptor(globalThis, "HTMLMediaElement");
  try {
    delete globalThis.HTMLMediaElement;
    assert.equal(supportsAudioOutputSelection(), false);

    Object.defineProperty(globalThis, "HTMLMediaElement", {
      configurable: true,
      value: { prototype: {} },
    });
    assert.equal(supportsAudioOutputSelection(), false);

    Object.defineProperty(globalThis, "HTMLMediaElement", {
      configurable: true,
      value: { prototype: { setSinkId() {} } },
    });
    assert.equal(supportsAudioOutputSelection(), true);
  } finally {
    if (prev) Object.defineProperty(globalThis, "HTMLMediaElement", prev);
    else delete globalThis.HTMLMediaElement;
  }
});

test("storage persistence, selection change callbacks, and debounced watchAudioDeviceChanges work cleanly", async () => {
  const storage = createMemoryStorage();
  const events = [];
  const unsub = onAudioDeviceSelectionChange((detail) => events.push(detail));

  assert.equal(loadAudioInputDeviceId(storage), "");
  assert.equal(loadAudioOutputDeviceId(storage), "");

  saveAudioInputDeviceId("mic-a", storage);
  assert.equal(storage.getItem(AUDIO_INPUT_DEVICE_KEY), "mic-a");
  assert.equal(loadAudioInputDeviceId(storage), "mic-a");

  saveAudioOutputDeviceId("spk-b", storage);
  assert.equal(storage.getItem(AUDIO_OUTPUT_DEVICE_KEY), "spk-b");
  assert.equal(loadAudioOutputDeviceId(storage), "spk-b");

  // Resetting to default removes the key from storage.
  saveAudioInputDeviceId("default", storage);
  assert.equal(storage.getItem(AUDIO_INPUT_DEVICE_KEY), null);
  assert.equal(loadAudioInputDeviceId(storage), "");

  unsub();
  saveAudioOutputDeviceId("", storage);
  assert.equal(storage.getItem(AUDIO_OUTPUT_DEVICE_KEY), null);

  assert.equal(events.length, 3);
  assert.equal(events[0].kind, "input");
  assert.equal(events[0].deviceId, "mic-a");
  assert.equal(events[1].kind, "output");
  assert.equal(events[1].deviceId, "spk-b");
  assert.equal(events[2].kind, "input");
  assert.equal(events[2].deviceId, "");

  // Debounced devicechange watcher + safe cleanup
  const listeners = new Set();
  const mediaDevices = {
    async enumerateDevices() {
      return [{ kind: "audioinput", deviceId: "mic-1", label: "USB Mic" }];
    },
    addEventListener(type, fn) {
      if (type === "devicechange") listeners.add(fn);
    },
    removeEventListener(type, fn) {
      if (type === "devicechange") listeners.delete(fn);
    },
  };
  const enumerated = await enumerateAudioDevices(mediaDevices);
  assert.equal(enumerated.inputs.length, 1);

  let scheduled = null;
  let cleared = 0;
  let fires = 0;
  const dispose = watchAudioDeviceChanges(() => {
    fires += 1;
  }, {
    mediaDevices,
    debounceMs: 120,
    setTimer(fn) {
      scheduled = fn;
      return 1;
    },
    clearTimer() {
      cleared += 1;
      scheduled = null;
    },
  });

  assert.equal(listeners.size, 1);
  const [handler] = [...listeners];
  handler();
  handler();
  handler();
  assert.equal(fires, 0);
  assert.equal(cleared, 2);
  scheduled();
  assert.equal(fires, 1);

  handler();
  dispose();
  assert.equal(listeners.size, 0);
  assert.equal(scheduled, null);
});

test("audio.js preserves zero-impact default flow, switches live mic, falls back on NotFound/Overconstrained, and applies setSinkId safely", async (t) => {
  const storage = createMemoryStorage();
  const gumCalls = [];
  const sinkCalls = [];
  let nextGumError = null;
  let rejectSink = false;
  let trackSeq = 0;
  const createdTracks = [];

  const mediaDevices = {
    async getUserMedia(constraints) {
      gumCalls.push(constraints);
      if (nextGumError) {
        const err = new Error(nextGumError);
        err.name = nextGumError;
        nextGumError = null;
        throw err;
      }
      const id = ++trackSeq;
      const track = {
        id,
        kind: "audio",
        readyState: "live",
        enabled: true,
        addEventListener() {},
        stop() {
          this.readyState = "ended";
        },
      };
      createdTracks.push(track);
      return {
        getAudioTracks: () => [track],
        getTracks: () => [track],
      };
    },
    async enumerateDevices() {
      return [];
    },
  };

  class FakeAudio {
    paused = true;
    muted = true;
    srcObject = null;
    async play() {
      this.paused = false;
    }
    pause() {
      this.paused = true;
    }
    async setSinkId(id) {
      sinkCalls.push(id);
      if (rejectSink) {
        const err = new Error("Sink unavailable");
        err.name = "NotFoundError";
        throw err;
      }
      this.sinkId = id;
    }
  }

  const old = new Map();
  for (const [key, value] of Object.entries({
    localStorage: storage,
    navigator: { mediaDevices },
    fetch: undefined,
    MediaStream: class {
      constructor(tracks) {
        this.tracks = tracks;
      }
    },
    HTMLMediaElement: { prototype: { setSinkId: FakeAudio.prototype.setSinkId } },
    Audio: FakeAudio,
  })) {
    old.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, { configurable: true, value });
  }

  const sent = [];
  const session = {
    name: "studio-pc",
    control: {
      readyState: "open",
      send(raw) {
        sent.push(JSON.parse(raw).type);
      },
    },
  };
  const sender = {
    track: null,
    replaced: [],
    async replaceTrack(track) {
      this.track = track;
      this.replaced.push(track);
    },
  };

  t.after(async () => {
    saveAudioInputDeviceId("", storage, { notify: false });
    saveAudioOutputDeviceId("", storage, { notify: false });
    detachAudio(session);
    attachAudio(null);
    await flush();
    for (const [key, descriptor] of old) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor);
      else delete globalThis[key];
    }
  });

  // 1. Default flow (""): exact default mic constraints, zero setSinkId calls!
  setVoiceInput(true);
  const ctx = prepareAudio(session);
  updateAudio(session, { micSender: sender, supported: true, micSupported: true, ready: true });
  receiveAudio(session, { kind: "audio" });
  attachAudio(session);
  await flush();

  assert.equal(isMicActive(session), true);
  assert.equal(gumCalls.length, 1);
  assert.deepEqual(gumCalls[0], {
    audio: {
      echoCancellation: true,
      noiseSuppression: true,
      autoGainControl: false,
      channelCount: 1,
    },
    video: false,
  });
  assert.equal("deviceId" in gumCalls[0].audio, false);
  assert.deepEqual(sinkCalls, []);

  // 2. Live microphone switch while voice input is active
  saveAudioInputDeviceId("mic-usb-2", storage);
  await flush();
  assert.equal(gumCalls.length, 2);
  assert.deepEqual(gumCalls[1].audio.deviceId, { ideal: "mic-usb-2" });
  assert.equal(createdTracks[0].readyState, "ended");
  assert.equal(sender.track, createdTracks[1]);
  assert.equal(isMicActive(session), true);

  // 3. NotFoundError on a selected mic transparently retries ONCE with system default & resets saved ID
  nextGumError = "NotFoundError";
  saveAudioInputDeviceId("mic-unplugged", storage);
  await flush();
  assert.equal(gumCalls.length, 4);
  assert.deepEqual(gumCalls[2].audio.deviceId, { ideal: "mic-unplugged" });
  assert.equal("deviceId" in gumCalls[3].audio, false);
  assert.equal(loadAudioInputDeviceId(storage), "");
  assert.equal(isMicActive(session), true);

  // 4. OverconstrainedError also transparently retries ONCE with system default
  nextGumError = "OverconstrainedError";
  saveAudioInputDeviceId("mic-bad-constraint", storage);
  await flush();
  assert.equal(gumCalls.length, 6);
  assert.deepEqual(gumCalls[4].audio.deviceId, { ideal: "mic-bad-constraint" });
  assert.equal("deviceId" in gumCalls[5].audio, false);
  assert.equal(loadAudioInputDeviceId(storage), "");
  assert.equal(isMicActive(session), true);

  // 5. Output speaker selection via saveAudioOutputDeviceId + applyAudioOutputDevice
  saveAudioOutputDeviceId("spk-headset-1", storage);
  await flush();
  assert.deepEqual(sinkCalls, ["spk-headset-1"]);
  assert.equal(ctx.player.sinkId, "spk-headset-1");
  assert.equal(ctx.player.paused, false);

  // Switching back to system default ("") calls setSinkId("")
  const resetRes = await applyAudioOutputDevice("");
  assert.equal(resetRes.supported, true);
  assert.equal(resetRes.applied, 1);
  assert.deepEqual(sinkCalls, ["spk-headset-1", ""]);

  // 6. setSinkId failure is caught gracefully without disrupting playback
  rejectSink = true;
  const errRes = await applyAudioOutputDevice("spk-broken");
  assert.equal(errRes.supported, true);
  assert.equal(errRes.applied, 0);
  assert.equal(ctx.player.paused, false);
  assert.equal(ctx.player.muted, false);
  rejectSink = false;

  // 7. New session receiving audio applies saved non-empty outputDeviceId automatically
  saveAudioOutputDeviceId("spk-usb-9", storage, { notify: false });
  const session2 = {
    name: "render-box",
    control: { readyState: "open", send() {} },
  };
  const ctx2 = prepareAudio(session2);
  receiveAudio(session2, { kind: "audio" });
  await flush();
  assert.equal(ctx2.player.sinkId, "spk-usb-9");
  detachAudio(session2);

  // 8. When setSinkId is unsupported (e.g. Safari/WebKit), applyAudioOutputDevice is a safe no-op
  Object.defineProperty(globalThis, "HTMLMediaElement", {
    configurable: true,
    value: { prototype: {} },
  });
  const countBefore = sinkCalls.length;
  const unsupportedRes = await applyAudioOutputDevice("spk-any");
  assert.deepEqual(unsupportedRes, { supported: false, applied: 0 });
  assert.equal(sinkCalls.length, countBefore);
});

test("mountAudioDeviceSettings populates options, handles unsupported output, and responds to devicechange", async () => {
  const storage = createMemoryStorage();
  saveAudioInputDeviceId("mic-2", storage, { notify: false });
  saveAudioOutputDeviceId("spk-unplugged", storage, { notify: false });

  const inputSelect = createMockElement("select");
  const outputSelect = createMockElement("select");
  const outputUnsupported = createMockElement("p");
  const refreshBtn = createMockElement("button");
  const doc = {
    querySelector(sel) {
      if (sel === "#audio-input-select") return inputSelect;
      if (sel === "#audio-output-select") return outputSelect;
      if (sel === "#audio-output-unsupported") return outputUnsupported;
      if (sel === "#audio-devices-refresh") return refreshBtn;
      return null;
    },
    createElement(tag) {
      return createMockElement(tag);
    },
  };

  let deviceList = [
    { kind: "audioinput", deviceId: "default", label: "Default" },
    { kind: "audioinput", deviceId: "mic-1", label: "MacBook Pro Microphone" },
    { kind: "audioinput", deviceId: "mic-2", label: "" },
    { kind: "audiooutput", deviceId: "spk-1", label: "Studio Display Speakers" },
  ];
  const changeListeners = new Set();
  const mediaDevices = {
    async enumerateDevices() {
      return deviceList;
    },
    addEventListener(type, fn) {
      if (type === "devicechange") changeListeners.add(fn);
    },
    removeEventListener(type, fn) {
      if (type === "devicechange") changeListeners.delete(fn);
    },
  };

  const mounted = mountAudioDeviceSettings(doc, {
    storage,
    mediaDevices,
    supportsOutput: true,
    debounceMs: 0,
  });
  await flush();

  assert.equal(inputSelect.options.length, 3);
  assert.equal(inputSelect.options[0].value, "");
  assert.equal(inputSelect.options[0].textContent, DEFAULT_AUDIO_DEVICE_LABEL);
  assert.equal(inputSelect.options[1].value, "mic-1");
  assert.equal(inputSelect.options[1].hasAttribute("data-i18n-ignore"), true);
  assert.equal(inputSelect.options[2].value, "mic-2");
  assert.equal(inputSelect.options[2].textContent, "麦克风 2");
  assert.equal(inputSelect.options[2].hasAttribute("data-i18n-ignore"), false);
  assert.equal(inputSelect.value, "mic-2");

  // Unplugged saved output gracefully falls back to "" in dropdown.
  assert.equal(outputSelect.hidden, false);
  assert.equal(outputUnsupported.hidden, true);
  assert.equal(outputSelect.value, "");

  // User picks a speaker -> persisted cleanly.
  outputSelect.value = "spk-1";
  outputSelect.dispatchEvent("change");
  assert.equal(loadAudioOutputDeviceId(storage), "spk-1");

  // Plugging in a headset triggers devicechange -> dropdown refreshes.
  deviceList = [
    ...deviceList,
    { kind: "audiooutput", deviceId: "spk-bt", label: "AirPods Pro" },
  ];
  for (const fn of changeListeners) fn();
  await flush();
  assert.equal(outputSelect.options.length, 3);
  assert.equal(outputSelect.options[2].textContent, "AirPods Pro");

  mounted.destroy();
  assert.equal(changeListeners.size, 0);

  // When setSinkId is unsupported, hide output select and show muted note.
  const unsupportedMount = mountAudioDeviceSettings(doc, {
    storage,
    mediaDevices,
    supportsOutput: false,
    debounceMs: 0,
  });
  await flush();
  assert.equal(outputSelect.hidden, true);
  assert.equal(outputSelect.disabled, true);
  assert.equal(outputUnsupported.hidden, false);
  unsupportedMount.destroy();
});

test("index.html and ui-interactions.js wire Audio Device settings cleanly in Settings -> General", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  const generalPaneMatch = html.match(/data-settings-pane="general"[\s\S]*?data-settings-pane="host"/);
  assert.ok(generalPaneMatch, "Settings General pane should exist");
  const generalPane = generalPaneMatch[0];

  assert.match(generalPane, /id="audio-device-settings"/);
  assert.match(generalPane, /id="audio-device-title"[^>]*>音频设备</);
  assert.match(generalPane, /id="audio-input-select"/);
  assert.match(generalPane, /id="audio-output-select"/);
  assert.match(generalPane, /id="audio-output-unsupported"[^>]*hidden>当前平台自动跟随系统默认输出</);
  assert.match(generalPane, /id="audio-devices-refresh"/);
  assert.match(generalPane, /本机麦克风输入/);
  assert.match(generalPane, /远端声音输出/);
  assert.match(generalPane, /<option value="">跟随系统默认<\/option>/);
  assert.match(generalPane, /默认跟随系统音频设置；如设备名称未显示，开启一次麦克风授权后即可识别完整名称。/);

  const interactionsJs = readFileSync(join(here, "web", "ui-interactions.js"), "utf8");
  assert.match(interactionsJs, /mountAudioDeviceSettings/);
});
