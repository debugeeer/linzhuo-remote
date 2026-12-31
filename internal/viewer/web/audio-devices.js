// Optional audio input / output device selection helpers.
// Default for both input and output is "" ("跟随系统默认"), preserving
// 100% identical system-default audio behavior unless explicitly changed.

export const AUDIO_INPUT_DEVICE_KEY = "linzhuo.audio.inputDeviceId.v1";
export const AUDIO_OUTPUT_DEVICE_KEY = "linzhuo.audio.outputDeviceId.v1";

export const DEFAULT_AUDIO_DEVICE_LABEL = "跟随系统默认";
export const FALLBACK_INPUT_LABEL_PREFIX = "麦克风";
export const FALLBACK_OUTPUT_LABEL_PREFIX = "扬声器";

const SYNTHETIC_DEVICE_IDS = new Set(["", "default", "communications"]);
const selectionListeners = new Set();

/**
 * Normalizes a persisted or UI device ID.
 * Maps "", "default", null, undefined (and whitespace/non-strings) to ""
 * (follow system default).
 */
export function normalizeDeviceId(id) {
  if (typeof id !== "string") {
    return "";
  }
  const trimmed = id.trim();
  if (!trimmed || trimmed.toLowerCase() === "default") {
    return "";
  }
  return trimmed;
}

/**
 * Splits a MediaDeviceInfo[] list into `{ inputs, outputs }`:
 * - filters out synthetic "default" / "communications" / empty-ID duplicates
 *   since the UI always renders an explicit first option ("跟随系统默认")
 * - deduplicates by deviceId within each direction
 * - assigns clean fallback labels ("麦克风 1" / "扬声器 1") when the browser
 *   hides native labels before microphone permission is granted
 */
export function partitionAudioDevices(devices) {
  const inputs = [];
  const outputs = [];
  if (!Array.isArray(devices)) {
    return { inputs, outputs };
  }
  const seenInputs = new Set();
  const seenOutputs = new Set();

  for (const device of devices) {
    if (!device || typeof device !== "object") {
      continue;
    }
    const kind = device.kind;
    if (kind !== "audioinput" && kind !== "audiooutput") {
      continue;
    }
    const rawId = typeof device.deviceId === "string" ? device.deviceId.trim() : "";
    if (SYNTHETIC_DEVICE_IDS.has(rawId.toLowerCase())) {
      continue;
    }
    const isInput = kind === "audioinput";
    const seen = isInput ? seenInputs : seenOutputs;
    if (seen.has(rawId)) {
      continue;
    }
    seen.add(rawId);

    const target = isInput ? inputs : outputs;
    const rawLabel = typeof device.label === "string" ? device.label.trim() : "";
    const hasNativeLabel = rawLabel.length > 0;
    const index = target.length + 1;
    const label = hasNativeLabel
      ? rawLabel
      : `${isInput ? FALLBACK_INPUT_LABEL_PREFIX : FALLBACK_OUTPUT_LABEL_PREFIX} ${index}`;

    target.push({
      deviceId: rawId,
      kind,
      label,
      groupId: typeof device.groupId === "string" ? device.groupId : "",
      hasNativeLabel,
    });
  }

  return { inputs, outputs };
}

/**
 * Returns `savedId` if present in `availableDevices`, otherwise "" so an
 * unplugged USB mic or Bluetooth headset gracefully falls back to system default.
 */
export function resolveEffectiveDeviceId(savedId, availableDevices) {
  const normalized = normalizeDeviceId(savedId);
  if (!normalized || !Array.isArray(availableDevices)) {
    return "";
  }
  const found = availableDevices.some((device) => {
    if (typeof device === "string") {
      return normalizeDeviceId(device) === normalized;
    }
    return normalizeDeviceId(device?.deviceId) === normalized;
  });
  return found ? normalized : "";
}

/**
 * Reports whether the current browser engine supports routing `<audio>` output
 * to a specific speaker device via `HTMLMediaElement.prototype.setSinkId`.
 */
export function supportsAudioOutputSelection(mediaProto) {
  if (mediaProto !== undefined) {
    return typeof mediaProto?.setSinkId === "function";
  }
  return (
    typeof globalThis.HTMLMediaElement !== "undefined" &&
    typeof globalThis.HTMLMediaElement?.prototype?.setSinkId === "function"
  );
}

/**
 * Builds microphone `audio` constraints for `getUserMedia`.
 * When `savedInputId` normalizes to "" (follow system default), returns
 * `baseConstraints` untouched (reference-identical to the default flow).
 * When non-empty, merges `{ ...baseConstraints, deviceId: { ideal: id } }`.
 */
export function buildMicAudioConstraints(baseConstraints, savedInputId) {
  const deviceId = normalizeDeviceId(savedInputId);
  if (!deviceId) {
    return baseConstraints;
  }
  if (baseConstraints && typeof baseConstraints === "object") {
    return {
      ...baseConstraints,
      deviceId: { ideal: deviceId },
    };
  }
  return {
    deviceId: { ideal: deviceId },
  };
}

function readStoredDeviceId(key, storage) {
  if (!storage || typeof storage.getItem !== "function") {
    return "";
  }
  try {
    return normalizeDeviceId(storage.getItem(key));
  } catch {
    return "";
  }
}

function writeStoredDeviceId(key, deviceId, storage) {
  const normalized = normalizeDeviceId(deviceId);
  if (!storage) {
    return normalized;
  }
  try {
    if (!normalized) {
      storage.removeItem?.(key);
    } else {
      storage.setItem?.(key, normalized);
    }
  } catch {
    // Ignore unavailable storage.
  }
  return normalized;
}

export function loadAudioInputDeviceId(storage = globalThis.localStorage) {
  return readStoredDeviceId(AUDIO_INPUT_DEVICE_KEY, storage);
}

export function loadAudioOutputDeviceId(storage = globalThis.localStorage) {
  return readStoredDeviceId(AUDIO_OUTPUT_DEVICE_KEY, storage);
}

function notifySelectionChange(kind, deviceId, storage) {
  const detail = {
    kind,
    deviceId,
    inputDeviceId: kind === "input" ? deviceId : loadAudioInputDeviceId(storage),
    outputDeviceId: kind === "output" ? deviceId : loadAudioOutputDeviceId(storage),
    storage,
  };
  for (const listener of [...selectionListeners]) {
    try {
      listener(detail);
    } catch {
      // Isolate listener errors.
    }
  }
}

export function saveAudioInputDeviceId(deviceId, storage = globalThis.localStorage, options = {}) {
  const normalized = writeStoredDeviceId(AUDIO_INPUT_DEVICE_KEY, deviceId, storage);
  if (options?.notify !== false) {
    notifySelectionChange("input", normalized, storage);
  }
  return normalized;
}

export function saveAudioOutputDeviceId(deviceId, storage = globalThis.localStorage, options = {}) {
  const normalized = writeStoredDeviceId(AUDIO_OUTPUT_DEVICE_KEY, deviceId, storage);
  if (options?.notify !== false) {
    notifySelectionChange("output", normalized, storage);
  }
  return normalized;
}

/**
 * Subscribes to live audio input/output device selection changes.
 * Returns an unsubscribe function.
 */
export function onAudioDeviceSelectionChange(listener) {
  if (typeof listener !== "function") {
    return () => {};
  }
  selectionListeners.add(listener);
  return () => {
    selectionListeners.delete(listener);
  };
}

/**
 * Enumerates currently available audio input/output devices without prompting
 * for microphone permission.
 */
export async function enumerateAudioDevices(mediaDevices = globalThis.navigator?.mediaDevices) {
  if (!mediaDevices || typeof mediaDevices.enumerateDevices !== "function") {
    return { inputs: [], outputs: [] };
  }
  try {
    const list = await mediaDevices.enumerateDevices();
    return partitionAudioDevices(list);
  } catch {
    return { inputs: [], outputs: [] };
  }
}

/**
 * Listens for `mediaDevices` `devicechange` events with debouncing and returns
 * a safe cleanup function that clears any pending timer and detaches the listener.
 */
export function watchAudioDeviceChanges(onChange, options = {}) {
  if (typeof onChange !== "function") {
    return () => {};
  }
  const mediaDevices = options.mediaDevices !== undefined
    ? options.mediaDevices
    : globalThis.navigator?.mediaDevices;
  if (!mediaDevices || typeof mediaDevices.addEventListener !== "function") {
    return () => {};
  }
  const debounceMs = Number.isFinite(options.debounceMs) && options.debounceMs >= 0
    ? options.debounceMs
    : 150;
  const setTimer = typeof options.setTimer === "function" ? options.setTimer : setTimeout;
  const clearTimer = typeof options.clearTimer === "function" ? options.clearTimer : clearTimeout;

  let timer = null;
  let disposed = false;

  const handler = () => {
    if (disposed) {
      return;
    }
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
    if (debounceMs === 0) {
      onChange();
      return;
    }
    timer = setTimer(() => {
      timer = null;
      if (!disposed) {
        onChange();
      }
    }, debounceMs);
  };

  mediaDevices.addEventListener("devicechange", handler);
  return () => {
    disposed = true;
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
    mediaDevices.removeEventListener?.("devicechange", handler);
  };
}
