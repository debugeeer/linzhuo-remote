// One-click non-secret user configuration backup & migration (linzhuo-config-v1).
// Strictly allowlists safe personal preferences and scrubs any secret/credential
// material before export and on import. Never reads arbitrary localStorage keys.

export const CONFIG_BACKUP_SCHEMA = "linzhuo-config-v1";
export const MAX_CONFIG_BACKUP_BYTES = 1024 * 1024; // 1 MiB

export const ALLOWLISTED_STORAGE_KEYS = Object.freeze({
  theme: "linzhuo.theme.v1",
  lang: "linzhuo.lang.v1",
  deviceAliases: "linzhuo.deviceAliases.v1",
  deviceLibrary: "linzhuo.library.v1",
  deviceGroups: "linzhuo.groups.v1",
  shortcuts: "linzhuo.shortcuts.v2",
  legacySwitchShortcuts: "linzhuo.switchShortcuts.v1", // read-only migration source
  terminalSnippets: "linzhuo.terminal.snippets.v1",
  preset: "linzhuo.preset.v2",
  preferH265: "linzhuo.preferH265.v1",
  prefer444: "linzhuo.prefer444.v1",
  displayResolutions: "linzhuo.display-res.v1",
  displayScale: "linzhuo.display.scaleMode.v1",
  autoMatchRes: "linzhuo.display.autoMatchRes.v1",
  voiceInput: "linzhuo.voiceInput.v3",
  hostMute: "linzhuo.hostMuteSpeaker.v1",
  audioDevices: "linzhuo.audioDevices.v1",
  audioInputDevice: "linzhuo.audio.inputDeviceId.v1",
  audioOutputDevice: "linzhuo.audio.outputDeviceId.v1",
  crossOSKeymap: "linzhuo.crossOSKeymap.v1",
  crossOSWheelInvert: "linzhuo.crossOSWheelInvert.v1",
  hudPinned: "linzhuo.hudPinned.v1",
  deskWallDensity: "linzhuo.deskWallDensity.v1",
  tunnelTemplates: "linzhuo.tunnelTemplates.v1",
});

export const FORBIDDEN_SECRET_KEY_RE =
  /(?:token|secret|password|passwd|private|auth|cookie|credential|invite|pem)/i;

export const FORBIDDEN_SECRET_VALUE_RE =
  /(?:lanremote:\/\/|linzhuo-hub:\/\/|\bBearer\s|-----BEGIN\s|PRIVATE\s+KEY)/i;

const DANGEROUS_PROTO_KEYS = new Set(["__proto__", "constructor", "prototype"]);
const ALLOWED_DEVICE_ENTRY_KEYS = new Set(["alias", "group", "favorite", "pinned", "hidden"]);
const ALLOWED_TUNNEL_TEMPLATE_KEYS = new Set(["label", "localPort", "remotePort", "deviceName"]);

const ALLOWED_THEMES = new Set(["system", "light", "dark"]);
const ALLOWED_LANGS = new Set(["system", "zh-CN", "en"]);
const ALLOWED_WALL_DENSITIES = new Set(["auto", "large", "medium", "compact"]);
const ALLOWED_PRESETS = new Set(["auto", "quality", "qhd", "wired", "balanced", "wifi", "smooth120"]);
const ALLOWED_KEYMAP_MODES = new Set(["physical", "habit"]);
const ALLOWED_SHORTCUT_SLOTS = Object.freeze(["fullscreen", "release", "mic", "sas", "prev", "next"]);
const MODIFIER_CODES = new Set([
  "ControlLeft", "ControlRight",
  "AltLeft", "AltRight",
  "ShiftLeft", "ShiftRight",
  "MetaLeft", "MetaRight",
]);
const BLOCKED_TUNNEL_PORTS = new Set([48733, 48738]);

const MAX_DEVICE_ENTRIES = 512;
const MAX_GROUPS = 64;
const MAX_SNIPPETS = 40;
const MAX_TUNNEL_TEMPLATES = 64;
const MAX_DISPLAY_RESOLUTIONS = 64;
const MAX_LIBRARY_BYTES = 512 * 1024;

const GROUP_COLLATOR = new Intl.Collator("zh", { numeric: true });
const TEXT_ENCODER = new TextEncoder();

function isPlainObject(value) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  return proto === Object.prototype || proto === null;
}

function hasOwn(obj, key) {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

export function isForbiddenSecretKey(key) {
  return typeof key === "string" && FORBIDDEN_SECRET_KEY_RE.test(key);
}

export function containsSecretPattern(value) {
  return typeof value === "string" && FORBIDDEN_SECRET_VALUE_RE.test(value);
}

/**
 * Defense-in-depth recursive scanner: throws if any key name or string value
 * anywhere in the export payload matches a forbidden secret/credential pattern,
 * or if device/tunnel entries contain unexpected properties.
 */
export function assertNoSecretsInExport(obj) {
  const seen = new WeakSet();

  function walk(node, path) {
    if (typeof node === "string") {
      if (containsSecretPattern(node)) {
        throw new Error(`Export blocked: forbidden secret value at ${path}`);
      }
      return;
    }
    if (!node || typeof node !== "object") return;
    if (seen.has(node)) {
      throw new Error(`Export blocked: cyclic reference at ${path}`);
    }
    seen.add(node);

    if (Array.isArray(node)) {
      for (let i = 0; i < node.length; i++) {
        walk(node[i], `${path}[${i}]`);
      }
      return;
    }

    for (const key of Object.keys(node)) {
      if (DANGEROUS_PROTO_KEYS.has(key) || isForbiddenSecretKey(key)) {
        throw new Error(`Export blocked: forbidden secret key "${key}" at ${path}`);
      }
      walk(node[key], `${path}.${key}`);
    }
  }

  walk(obj, "$");

  const library = obj?.preferences?.devices?.library;
  if (isPlainObject(library)) {
    for (const [devId, entry] of Object.entries(library)) {
      if (!isPlainObject(entry)) {
        throw new Error(`Export blocked: invalid device entry at $.preferences.devices.library.${devId}`);
      }
      for (const k of Object.keys(entry)) {
        if (!ALLOWED_DEVICE_ENTRY_KEYS.has(k)) {
          throw new Error(`Export blocked: disallowed device entry field "${k}"`);
        }
      }
    }
  }

  const templates = obj?.preferences?.tunnels?.templates;
  if (Array.isArray(templates)) {
    for (let i = 0; i < templates.length; i++) {
      const tpl = templates[i];
      if (!isPlainObject(tpl)) {
        throw new Error(`Export blocked: invalid tunnel template at index ${i}`);
      }
      for (const k of Object.keys(tpl)) {
        if (!ALLOWED_TUNNEL_TEMPLATE_KEYS.has(k)) {
          throw new Error(`Export blocked: disallowed tunnel template field "${k}"`);
        }
      }
    }
  }

  return obj;
}

function sanitizeText(value, maxLen) {
  if (typeof value !== "string") return "";
  const cleaned = Array.from(
    value
      .replace(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/g, "")
      .trim(),
  )
    .slice(0, maxLen)
    .join("");
  if (!cleaned || containsSecretPattern(cleaned)) return "";
  return cleaned;
}

function sanitizeCommand(value, maxLen = 512) {
  if (typeof value !== "string") return "";
  const cleaned = value
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, "")
    .trim()
    .slice(0, maxLen);
  if (!cleaned || containsSecretPattern(cleaned)) return "";
  return cleaned;
}

function normalizeMac(value) {
  const address = String(value || "").trim().toLowerCase().replaceAll("-", ":");
  const hex = address.replaceAll(":", "");
  if (
    !/^(?:[0-9a-f]{2}:){5}[0-9a-f]{2}$|^[0-9a-f]{12}$/.test(address) ||
    hex === "000000000000" ||
    (Number.parseInt(hex.slice(0, 2), 16) & 1)
  ) {
    return "";
  }
  return hex.match(/.{2}/g).join(":");
}

function sanitizeSafeDeviceId(raw) {
  if (typeof raw !== "string") return "";
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > 64) return "";
  if (DANGEROUS_PROTO_KEYS.has(trimmed) || isForbiddenSecretKey(trimmed) || containsSecretPattern(trimmed)) {
    return "";
  }
  if (/^[a-f0-9]{64}$/i.test(trimmed)) {
    return trimmed.toLowerCase();
  }
  if (!/^[a-z0-9][a-z0-9._-]{1,63}$/i.test(trimmed)) {
    return "";
  }
  return trimmed;
}

function sanitizeAliasKey(raw) {
  if (typeof raw !== "string") return "";
  const trimmed = raw.trim();
  if (!trimmed || containsSecretPattern(trimmed)) return "";
  if (trimmed.startsWith("mac:")) {
    const mac = normalizeMac(trimmed.slice(4));
    return mac ? `mac:${mac}` : "";
  }
  if (trimmed.startsWith("id:")) {
    const id = sanitizeSafeDeviceId(trimmed.slice(3));
    return id ? `id:${id}` : "";
  }
  return "";
}

function sanitizeDeviceEntry(raw) {
  if (!isPlainObject(raw)) return null;
  const alias = sanitizeText(raw.alias, 64);
  const group = sanitizeText(raw.group, 18);
  const favorite = raw.favorite === true;
  const pinned = raw.pinned === true || raw.pin === true;
  const hidden = raw.hidden === true;
  if (!alias && !group && !favorite && !pinned && !hidden) {
    return null;
  }
  return { alias, group, favorite, pinned, hidden };
}

function sanitizeDisplayScale(raw) {
  if (typeof raw === "number" && Number.isFinite(raw) && raw >= 50 && raw <= 400) {
    return String(Math.round(raw));
  }
  if (typeof raw !== "string") return "";
  const trimmed = raw.trim().toLowerCase();
  if (trimmed === "auto" || trimmed === "fit" || trimmed === "native" || trimmed === "fill") return trimmed;
  if (/^\d{2,3}$/.test(trimmed)) {
    const num = Number.parseInt(trimmed, 10);
    if (num >= 50 && num <= 400) return String(num);
  }
  return "";
}

function sanitizeDisplayMode(raw) {
  if (!isPlainObject(raw)) return null;
  const width = Math.trunc(Number(raw.width) || 0);
  const height = Math.trunc(Number(raw.height) || 0);
  const hz = Math.trunc(Number(raw.hz) || 60);
  if (width < 800 || width > 16384 || height < 600 || height > 16384 || width % 2 !== 0 || height % 2 !== 0) {
    return null;
  }
  return {
    width,
    height,
    hz: hz >= 24 && hz <= 360 ? hz : 60,
    autoApply: raw.autoApply === true,
  };
}

function sanitizeDisplayResolutions(raw) {
  if (!isPlainObject(raw)) return {};
  const out = {};
  let count = 0;
  for (const [k, v] of Object.entries(raw)) {
    if (count >= MAX_DISPLAY_RESOLUTIONS) break;
    if (typeof k !== "string" || isForbiddenSecretKey(k) || containsSecretPattern(k)) continue;
    const colonIdx = k.indexOf(":");
    if (colonIdx <= 0 || colonIdx !== k.lastIndexOf(":")) continue;
    const devPart = sanitizeSafeDeviceId(k.slice(0, colonIdx));
    const dispPart = k.slice(colonIdx + 1).trim();
    if (!devPart || !/^[a-z0-9._-]{1,64}$/i.test(dispPart) || isForbiddenSecretKey(dispPart)) continue;
    const mode = sanitizeDisplayMode(v);
    if (!mode) continue;
    out[`${devPart}:${dispPart}`] = mode;
    count += 1;
  }
  return out;
}

function sanitizeShortcutSpec(raw) {
  if (!isPlainObject(raw)) return null;
  if (typeof raw.code !== "string") return null;
  const code = raw.code.trim();
  if (!code || code.length > 32 || !/^[A-Za-z0-9]+$/.test(code) || MODIFIER_CODES.has(code)) {
    return null;
  }
  if (isForbiddenSecretKey(code) || containsSecretPattern(code)) return null;
  const ctrl = Boolean(raw.ctrl);
  const alt = Boolean(raw.alt);
  const shift = Boolean(raw.shift);
  const meta = Boolean(raw.meta);
  const hasModifier = ctrl || alt || meta;
  if (code === "Escape" && !hasModifier) return null;
  const isFunctionKey = /^F([1-9]|1[0-2])$/.test(code);
  if (!isFunctionKey && !hasModifier) return null;
  return { code, ctrl, alt, shift, meta };
}

function sanitizeShortcutsMap(raw) {
  if (!isPlainObject(raw)) return {};
  const out = {};
  for (const slot of ALLOWED_SHORTCUT_SLOTS) {
    if (!hasOwn(raw, slot)) continue;
    const spec = sanitizeShortcutSpec(raw[slot]);
    if (spec) out[slot] = spec;
  }
  return out;
}

function sanitizeSnippetsList(raw) {
  if (!Array.isArray(raw)) return [];
  const out = [];
  const seenIds = new Set();
  for (let i = 0; i < raw.length; i++) {
    if (out.length >= MAX_SNIPPETS) break;
    const item = raw[i];
    if (!isPlainObject(item)) continue;
    const name = sanitizeText(item.name, 32);
    const command = sanitizeCommand(item.command, 512);
    if (!name || !command) continue;
    let id = typeof item.id === "string" ? item.id.trim().slice(0, 64) : "";
    if (!id || !/^[a-z0-9._-]+$/i.test(id) || isForbiddenSecretKey(id) || containsSecretPattern(id)) {
      id = `snip-${out.length + 1}`;
    }
    if (seenIds.has(id)) {
      id = `snip-${out.length + 1}-${i}`;
    }
    seenIds.add(id);
    out.push({ id, name, command });
  }
  return out;
}

function sanitizeTunnelTemplate(raw) {
  if (!isPlainObject(raw)) return null;
  const localPort = Number.parseInt(String(raw.localPort ?? "").trim(), 10);
  const remotePort = Number.parseInt(String(raw.remotePort ?? "").trim(), 10);
  if (!Number.isInteger(localPort) || localPort < 1024 || localPort > 65535 || BLOCKED_TUNNEL_PORTS.has(localPort)) {
    return null;
  }
  if (!Number.isInteger(remotePort) || remotePort < 1 || remotePort > 65535 || BLOCKED_TUNNEL_PORTS.has(remotePort)) {
    return null;
  }
  const label = sanitizeText(raw.label, 64) || `端口 ${remotePort}`;
  const deviceName = sanitizeText(raw.deviceName, 64);
  if (containsSecretPattern(label) || containsSecretPattern(deviceName)) return null;
  return { label, localPort, remotePort, deviceName };
}

function sanitizeTunnelTemplatesList(raw) {
  if (!Array.isArray(raw)) return [];
  const out = [];
  const seen = new Set();
  for (const item of raw) {
    if (out.length >= MAX_TUNNEL_TEMPLATES) break;
    const clean = sanitizeTunnelTemplate(item);
    if (!clean) continue;
    const dedupeKey = `${clean.localPort}:${clean.remotePort}:${clean.deviceName}:${clean.label}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    out.push(clean);
  }
  return out;
}

function sanitizeAudioDevices(raw) {
  if (!isPlainObject(raw)) return null;
  const inputDeviceId = sanitizeText(raw.inputDeviceId, 128);
  const outputDeviceId = sanitizeText(raw.outputDeviceId, 128);
  const out = {};
  if (inputDeviceId) out.inputDeviceId = inputDeviceId;
  if (outputDeviceId) out.outputDeviceId = outputDeviceId;
  return Object.keys(out).length ? out : null;
}

function sanitizeGroupsList(raw) {
  if (!Array.isArray(raw)) return [];
  const set = new Set();
  for (const item of raw) {
    const name = sanitizeText(item, 18);
    if (name) set.add(name);
    if (set.size >= MAX_GROUPS) break;
  }
  return [...set].sort(GROUP_COLLATOR.compare);
}

function sanitizeAliasesMap(raw) {
  if (!isPlainObject(raw)) return {};
  const out = {};
  let count = 0;
  for (const [k, v] of Object.entries(raw)) {
    if (count >= MAX_DEVICE_ENTRIES) break;
    const cleanKey = sanitizeAliasKey(k);
    if (!cleanKey) continue;
    const cleanVal = sanitizeText(v, 64);
    if (!cleanVal) continue;
    out[cleanKey] = cleanVal;
    count += 1;
  }
  return out;
}

function safeStorageGet(storage, key) {
  if (!storage || typeof storage.getItem !== "function") return null;
  try {
    return storage.getItem(key);
  } catch {
    return null;
  }
}

function safeParseJson(raw) {
  if (typeof raw !== "string" || !raw) return null;
  try {
    return JSON.parse(raw);
  } catch {
    return null;
  }
}

function parseBoolFlag(raw) {
  if (raw === true || raw === "1" || raw === "true" || raw === "on") return true;
  if (raw === false || raw === "0" || raw === "false" || raw === "off") return false;
  return null;
}

export function summarizeConfigBackup(preferences) {
  const prefs = isPlainObject(preferences) ? preferences : {};
  const appearance = isPlainObject(prefs.appearance) ? prefs.appearance : {};
  const video = isPlainObject(prefs.video) ? prefs.video : {};
  const audio = isPlainObject(prefs.audio) ? prefs.audio : {};
  const input = isPlainObject(prefs.input) ? prefs.input : {};
  const devices = isPlainObject(prefs.devices) ? prefs.devices : {};
  const terminal = isPlainObject(prefs.terminal) ? prefs.terminal : {};
  const tunnels = isPlainObject(prefs.tunnels) ? prefs.tunnels : {};

  const aliases = isPlainObject(devices.aliases) ? devices.aliases : {};
  const library = isPlainObject(devices.library) ? devices.library : {};
  const groups = Array.isArray(devices.groups) ? devices.groups : [];
  const shortcuts = isPlainObject(input.shortcuts) ? input.shortcuts : {};
  const snippets = Array.isArray(terminal.snippets) ? terminal.snippets : [];
  const templates = Array.isArray(tunnels.templates) ? tunnels.templates : [];
  const displayResolutions = isPlainObject(video.displayResolutions) ? video.displayResolutions : {};

  const aliasCount = Object.keys(aliases).length;
  const libraryCount = Object.keys(library).length;
  const groupCount = groups.length;

  const uniqueDevices = new Set();
  const usedGroups = new Set();
  for (const [devId, entry] of Object.entries(library)) {
    uniqueDevices.add(`id:${devId}`);
    if (entry?.group) usedGroups.add(entry.group);
  }
  for (const aliasKey of Object.keys(aliases)) {
    uniqueDevices.add(aliasKey);
  }
  let standaloneGroups = 0;
  for (const g of groups) {
    if (!usedGroups.has(g)) standaloneGroups += 1;
  }
  const deviceMetadataCount = uniqueDevices.size + standaloneGroups;

  const shortcutCount = Object.keys(shortcuts).length;
  const snippetCount = snippets.length;
  const tunnelTemplateCount = templates.length;
  const displayResolutionCount = Object.keys(displayResolutions).length;

  const hasAppearancePrefs = Object.keys(appearance).length > 0;
  const hasVideoPrefs =
    hasOwn(video, "preset") ||
    hasOwn(video, "preferH265") ||
    hasOwn(video, "prefer444") ||
    hasOwn(video, "displayScale") ||
    hasOwn(video, "autoMatchRes") ||
    displayResolutionCount > 0;
  const hasAudioPrefs = Object.keys(audio).length > 0;
  const hasInputPrefs =
    hasOwn(input, "crossOSKeymap") ||
    hasOwn(input, "crossOSWheelInvert") ||
    shortcutCount > 0;

  let totalCategories = 0;
  if (deviceMetadataCount > 0) totalCategories += 1;
  if (shortcutCount > 0) totalCategories += 1;
  if (snippetCount > 0) totalCategories += 1;
  if (tunnelTemplateCount > 0) totalCategories += 1;
  if (hasVideoPrefs) totalCategories += 1;
  if (hasAppearancePrefs) totalCategories += 1;
  if (hasAudioPrefs) totalCategories += 1;
  if (hasInputPrefs && shortcutCount === 0) totalCategories += 1;

  return {
    deviceMetadataCount,
    aliasCount,
    libraryCount,
    groupCount,
    shortcutCount,
    snippetCount,
    tunnelTemplateCount,
    displayResolutionCount,
    hasVideoPrefs,
    hasAppearancePrefs,
    hasInputPrefs,
    hasAudioPrefs,
    totalCategories,
  };
}

export function formatConfigBackupSummary(summary) {
  if (!summary || typeof summary !== "object") return "";
  const parts = [];
  if (summary.deviceMetadataCount > 0) {
    parts.push(`设备备注/分组 ${summary.deviceMetadataCount} 项`);
  }
  if (summary.shortcutCount > 0) {
    parts.push("自定义快捷键");
  }
  if (summary.snippetCount > 0) {
    parts.push(`终端命令 ${summary.snippetCount} 条`);
  }
  if (summary.tunnelTemplateCount > 0) {
    parts.push(`端口转发模板 ${summary.tunnelTemplateCount} 条`);
  }
  if (summary.hasVideoPrefs && summary.hasAppearancePrefs) {
    parts.push("画质与外观偏好");
  } else if (summary.hasVideoPrefs) {
    parts.push("画质与编码偏好");
  } else if (summary.hasAppearancePrefs) {
    parts.push("外观与界面偏好");
  }
  if (summary.hasAudioPrefs) {
    parts.push("音频偏好");
  }
  if (summary.hasInputPrefs && summary.shortcutCount === 0) {
    parts.push("键鼠映射偏好");
  }
  if (!parts.length) return "";
  return `包含：${parts.join("、")}`;
}

export function buildConfigBackupFilename(now = new Date()) {
  const date = now instanceof Date && !Number.isNaN(now.getTime()) ? now : new Date();
  const y = String(date.getFullYear());
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `linzhuo-config-${y}-${m}-${d}.json`;
}

/**
 * Builds a strictly zero-secret configuration backup object from allowlisted
 * storage keys only. Never enumerates arbitrary localStorage keys.
 */
export function buildConfigBackup(storage = globalThis.localStorage, meta = {}) {
  const preferences = {};

  // 1. Appearance (theme, lang, desk wall density, HUD pin)
  const appearance = {};
  const rawTheme = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.theme);
  if (rawTheme !== null && ALLOWED_THEMES.has(rawTheme)) {
    appearance.theme = rawTheme;
  }
  const rawLang = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.lang);
  if (rawLang !== null && ALLOWED_LANGS.has(rawLang)) {
    appearance.lang = rawLang;
  }
  const rawWallDensity = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deskWallDensity);
  if (rawWallDensity !== null) {
    const normalized = String(rawWallDensity).trim().toLowerCase();
    if (ALLOWED_WALL_DENSITIES.has(normalized)) {
      appearance.deskWallDensity = normalized;
    }
  }
  const rawHudPinned = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.hudPinned);
  const hudPinned = parseBoolFlag(rawHudPinned);
  if (hudPinned !== null) {
    appearance.hudPinned = hudPinned;
  }
  if (Object.keys(appearance).length > 0) {
    preferences.appearance = appearance;
  }

  // 2. Video (quality preset, H.265, 4:4:4, optional display scale & per-display resolutions)
  const video = {};
  const rawPreset = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.preset);
  if (rawPreset !== null && ALLOWED_PRESETS.has(rawPreset)) {
    video.preset = rawPreset;
  }
  const preferH265 = parseBoolFlag(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.preferH265));
  if (preferH265 !== null) {
    video.preferH265 = preferH265;
  }
  const prefer444 = parseBoolFlag(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.prefer444));
  if (prefer444 !== null) {
    video.prefer444 = prefer444;
  }
  const rawScale = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.displayScale);
  if (rawScale !== null) {
    const cleanScale = sanitizeDisplayScale(rawScale);
    if (cleanScale) video.displayScale = cleanScale;
  }
  const autoMatchRes = parseBoolFlag(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.autoMatchRes));
  if (autoMatchRes !== null) {
    video.autoMatchRes = autoMatchRes;
  }
  const rawDisplayRes = safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.displayResolutions));
  const displayResolutions = sanitizeDisplayResolutions(rawDisplayRes);
  if (Object.keys(displayResolutions).length > 0) {
    video.displayResolutions = displayResolutions;
  }
  if (Object.keys(video).length > 0) {
    preferences.video = video;
  }

  // 3. Audio (voice input, optional host mute mirror, optional input/output device preference)
  const audio = {};
  const rawVoice = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.voiceInput);
  if (rawVoice === "on" || rawVoice === "off") {
    audio.voiceInput = rawVoice === "on";
  }
  const hostMute = parseBoolFlag(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.hostMute));
  if (hostMute !== null) {
    audio.hostMute = hostMute;
  }
  const legacyAudioDevices = sanitizeAudioDevices(
    safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.audioDevices)),
  ) || {};
  const directAudioDevices = sanitizeAudioDevices({
    inputDeviceId: safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.audioInputDevice) || "",
    outputDeviceId: safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.audioOutputDevice) || "",
  }) || {};
  const mergedAudioDevices = { ...legacyAudioDevices, ...directAudioDevices };
  if (Object.keys(mergedAudioDevices).length > 0) {
    audio.devices = mergedAudioDevices;
  }
  if (Object.keys(audio).length > 0) {
    preferences.audio = audio;
  }

  // 4. Input (cross-OS keymap, wheel invert, custom keyboard shortcuts)
  const input = {};
  const rawKeymap = safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.crossOSKeymap);
  if (rawKeymap !== null && ALLOWED_KEYMAP_MODES.has(rawKeymap)) {
    input.crossOSKeymap = rawKeymap;
  }
  const wheelInvert = parseBoolFlag(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.crossOSWheelInvert));
  if (wheelInvert !== null) {
    input.crossOSWheelInvert = wheelInvert;
  }
  const rawShortcuts = safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.shortcuts));
  let shortcuts = sanitizeShortcutsMap(rawShortcuts);
  if (Object.keys(shortcuts).length === 0) {
    const legacy = safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.legacySwitchShortcuts));
    if (isPlainObject(legacy)) {
      const legacyMap = {};
      if (hasOwn(legacy, "prev")) legacyMap.prev = legacy.prev;
      if (hasOwn(legacy, "next")) legacyMap.next = legacy.next;
      shortcuts = sanitizeShortcutsMap(legacyMap);
    }
  }
  if (Object.keys(shortcuts).length > 0) {
    input.shortcuts = shortcuts;
  }
  if (Object.keys(input).length > 0) {
    preferences.input = input;
  }

  // 5. Devices (aliases, saved groups, device library metadata strictly sanitized)
  const devices = {};
  const aliases = sanitizeAliasesMap(
    safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deviceAliases)),
  );
  const groupSet = new Set(
    sanitizeGroupsList(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deviceGroups))),
  );
  const rawLibrary = safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deviceLibrary));
  const library = {};
  if (Array.isArray(rawLibrary)) {
    let count = 0;
    for (const row of rawLibrary) {
      if (count >= MAX_DEVICE_ENTRIES) break;
      if (!isPlainObject(row)) continue;
      const devId = sanitizeSafeDeviceId(row.id);
      if (!devId) continue;
      const rowMac = normalizeMac(row.mac);
      const linkedAlias =
        aliases[`id:${devId}`] ||
        (rowMac ? aliases[`mac:${rowMac}`] : "") ||
        "";
      const entry = sanitizeDeviceEntry({
        alias: linkedAlias,
        group: row.group,
        favorite: row.favorite === true,
        pinned: row.pin === true || row.pinned === true,
        hidden: row.hidden === true,
      });
      if (!entry) continue;
      library[devId] = entry;
      if (entry.group && groupSet.size < MAX_GROUPS) {
        groupSet.add(entry.group);
      }
      count += 1;
    }
  }
  const groups = [...groupSet].sort(GROUP_COLLATOR.compare);
  if (groups.length > 0) devices.groups = groups;
  if (Object.keys(aliases).length > 0) devices.aliases = aliases;
  if (Object.keys(library).length > 0) devices.library = library;
  if (Object.keys(devices).length > 0) {
    preferences.devices = devices;
  }

  // 6. Terminal saved command snippets
  const snippets = sanitizeSnippetsList(
    safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.terminalSnippets)),
  );
  if (snippets.length > 0) {
    preferences.terminal = { snippets };
  }

  // 7. Optional non-secret tunnel rule templates
  const templates = sanitizeTunnelTemplatesList(
    safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.tunnelTemplates)),
  );
  if (templates.length > 0) {
    preferences.tunnels = { templates };
  }

  const exportedAt =
    typeof meta?.exportedAt === "string" && meta.exportedAt.trim() && !containsSecretPattern(meta.exportedAt)
      ? meta.exportedAt.trim().slice(0, 64)
      : new Date().toISOString();
  const appVersion = sanitizeText(String(meta?.appVersion || ""), 32);
  const summary = summarizeConfigBackup(preferences);

  const backup = {
    schema: CONFIG_BACKUP_SCHEMA,
    exportedAt,
    appVersion,
    preferences,
    summary,
  };

  return assertNoSecretsInExport(backup);
}

function sanitizeImportedPreferences(rawPrefs) {
  const preferences = {};

  if (isPlainObject(rawPrefs.appearance)) {
    const src = rawPrefs.appearance;
    const appearance = {};
    if (typeof src.theme === "string" && ALLOWED_THEMES.has(src.theme)) {
      appearance.theme = src.theme;
    }
    if (typeof src.lang === "string" && ALLOWED_LANGS.has(src.lang)) {
      appearance.lang = src.lang;
    }
    if (typeof src.deskWallDensity === "string") {
      const normalized = src.deskWallDensity.trim().toLowerCase();
      if (ALLOWED_WALL_DENSITIES.has(normalized)) {
        appearance.deskWallDensity = normalized;
      }
    }
    if (typeof src.hudPinned === "boolean") {
      appearance.hudPinned = src.hudPinned;
    }
    if (Object.keys(appearance).length > 0) {
      preferences.appearance = appearance;
    }
  }

  if (isPlainObject(rawPrefs.video)) {
    const src = rawPrefs.video;
    const video = {};
    if (typeof src.preset === "string" && ALLOWED_PRESETS.has(src.preset)) {
      video.preset = src.preset;
    }
    if (typeof src.preferH265 === "boolean") {
      video.preferH265 = src.preferH265;
    }
    if (typeof src.prefer444 === "boolean") {
      video.prefer444 = src.prefer444;
    }
    if (hasOwn(src, "displayScale")) {
      const scale = sanitizeDisplayScale(src.displayScale);
      if (scale) video.displayScale = scale;
    }
    if (typeof src.autoMatchRes === "boolean") {
      video.autoMatchRes = src.autoMatchRes;
    }
    if (isPlainObject(src.displayResolutions)) {
      const res = sanitizeDisplayResolutions(src.displayResolutions);
      if (Object.keys(res).length > 0) video.displayResolutions = res;
    }
    if (Object.keys(video).length > 0) {
      preferences.video = video;
    }
  }

  if (isPlainObject(rawPrefs.audio)) {
    const src = rawPrefs.audio;
    const audio = {};
    if (typeof src.voiceInput === "boolean") {
      audio.voiceInput = src.voiceInput;
    }
    if (typeof src.hostMute === "boolean") {
      audio.hostMute = src.hostMute;
    }
    if (isPlainObject(src.devices)) {
      const dev = sanitizeAudioDevices(src.devices);
      if (dev) audio.devices = dev;
    }
    if (Object.keys(audio).length > 0) {
      preferences.audio = audio;
    }
  }

  if (isPlainObject(rawPrefs.input)) {
    const src = rawPrefs.input;
    const input = {};
    if (typeof src.crossOSKeymap === "string" && ALLOWED_KEYMAP_MODES.has(src.crossOSKeymap)) {
      input.crossOSKeymap = src.crossOSKeymap;
    }
    if (typeof src.crossOSWheelInvert === "boolean") {
      input.crossOSWheelInvert = src.crossOSWheelInvert;
    }
    if (isPlainObject(src.shortcuts)) {
      const sc = sanitizeShortcutsMap(src.shortcuts);
      if (Object.keys(sc).length > 0) input.shortcuts = sc;
    }
    if (Object.keys(input).length > 0) {
      preferences.input = input;
    }
  }

  if (isPlainObject(rawPrefs.devices)) {
    const src = rawPrefs.devices;
    const devices = {};
    const groupSet = new Set(sanitizeGroupsList(src.groups));
    const aliases = sanitizeAliasesMap(src.aliases);
    const library = {};
    if (isPlainObject(src.library)) {
      let count = 0;
      for (const [rawId, rawEntry] of Object.entries(src.library)) {
        if (count >= MAX_DEVICE_ENTRIES) break;
        const devId = sanitizeSafeDeviceId(rawId);
        if (!devId) continue;
        const cleanEntry = sanitizeDeviceEntry(rawEntry);
        if (!cleanEntry) continue;
        library[devId] = cleanEntry;
        if (cleanEntry.group && groupSet.size < MAX_GROUPS) {
          groupSet.add(cleanEntry.group);
        }
        count += 1;
      }
    }
    const groups = [...groupSet].sort(GROUP_COLLATOR.compare);
    if (groups.length > 0) devices.groups = groups;
    if (Object.keys(aliases).length > 0) devices.aliases = aliases;
    if (Object.keys(library).length > 0) devices.library = library;
    if (Object.keys(devices).length > 0) {
      preferences.devices = devices;
    }
  }

  if (isPlainObject(rawPrefs.terminal)) {
    const snippets = sanitizeSnippetsList(rawPrefs.terminal.snippets);
    if (snippets.length > 0) {
      preferences.terminal = { snippets };
    }
  }

  if (isPlainObject(rawPrefs.tunnels)) {
    const templates = sanitizeTunnelTemplatesList(rawPrefs.tunnels.templates);
    if (templates.length > 0) {
      preferences.tunnels = { templates };
    }
  }

  return preferences;
}

/**
 * Parses, strictly validates, and sanitizes an imported config backup JSON string.
 * Enforces UTF-8 size <= 1 MiB, schema === "linzhuo-config-v1", allowlisted shapes,
 * and strips all unknown/disallowed keys and secret material.
 */
export function parseAndValidateConfigBackup(rawJson) {
  const fail = (error) => ({ ok: false, backup: null, summary: null, error });
  if (typeof rawJson !== "string") {
    return fail("配置文件格式无效。");
  }
  const byteLength = TEXT_ENCODER.encode(rawJson).byteLength;
  if (byteLength === 0) {
    return fail("配置文件为空。");
  }
  if (byteLength > MAX_CONFIG_BACKUP_BYTES) {
    return fail("配置文件过大（上限 1 MB），已拒绝导入。");
  }

  let parsed;
  try {
    parsed = JSON.parse(rawJson);
  } catch {
    return fail("配置文件不是有效的 JSON 格式。");
  }

  if (!isPlainObject(parsed)) {
    return fail("配置文件根结构必须为 JSON 对象。");
  }
  if (parsed.schema !== CONFIG_BACKUP_SCHEMA) {
    return fail("不支持的配置格式，仅支持 linzhuo-config-v1 备份文件。");
  }
  if (!isPlainObject(parsed.preferences)) {
    return fail("配置文件缺少有效的偏好设置字段。");
  }

  const preferences = sanitizeImportedPreferences(parsed.preferences);
  const summary = summarizeConfigBackup(preferences);
  const exportedAt =
    typeof parsed.exportedAt === "string" && !containsSecretPattern(parsed.exportedAt)
      ? sanitizeText(parsed.exportedAt, 64)
      : "";
  const appVersion = sanitizeText(String(parsed.appVersion || ""), 32);

  const backup = {
    schema: CONFIG_BACKUP_SCHEMA,
    exportedAt,
    appVersion,
    preferences,
    summary,
  };

  try {
    assertNoSecretsInExport(backup);
  } catch {
    return fail("配置文件包含受禁止的敏感字段，已拒绝导入。");
  }

  return { ok: true, backup, summary, error: "" };
}

/**
 * Safely applies a validated config backup to storage using only allowlisted keys.
 * Supports mode = "merge" (default, merges collections with existing local values)
 * or mode = "overwrite" (replaces present allowlisted categories directly).
 */
export function applyConfigBackup(backup, storage = globalThis.localStorage, { mode = "merge" } = {}) {
  if (!storage || typeof storage.setItem !== "function" || typeof storage.getItem !== "function") {
    throw new Error("当前环境不支持本地存储，无法写入配置。");
  }
  if (!isPlainObject(backup) || backup.schema !== CONFIG_BACKUP_SCHEMA || !isPlainObject(backup.preferences)) {
    throw new Error("无效的配置备份对象。");
  }

  const effectiveMode = mode === "overwrite" ? "overwrite" : "merge";
  const preferences = sanitizeImportedPreferences(backup.preferences);
  const sanitizedBackup = assertNoSecretsInExport({
    schema: CONFIG_BACKUP_SCHEMA,
    exportedAt: sanitizeText(String(backup.exportedAt || ""), 64),
    appVersion: sanitizeText(String(backup.appVersion || ""), 32),
    preferences,
    summary: summarizeConfigBackup(preferences),
  });

  const applied = new Set();
  let needsReloadHint = false;

  const setKey = (key, value) => {
    storage.setItem(key, value);
    applied.add(key);
  };
  const removeKey = (key) => {
    if (typeof storage.removeItem === "function") {
      storage.removeItem(key);
    } else {
      storage.setItem(key, "");
    }
    applied.add(key);
  };

  // 1. Appearance
  const appearance = preferences.appearance;
  if (appearance) {
    if (hasOwn(appearance, "theme")) {
      if (appearance.theme === "system") removeKey(ALLOWLISTED_STORAGE_KEYS.theme);
      else setKey(ALLOWLISTED_STORAGE_KEYS.theme, appearance.theme);
    }
    if (hasOwn(appearance, "lang")) {
      if (appearance.lang === "system") removeKey(ALLOWLISTED_STORAGE_KEYS.lang);
      else setKey(ALLOWLISTED_STORAGE_KEYS.lang, appearance.lang);
    }
    if (hasOwn(appearance, "deskWallDensity")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.deskWallDensity, appearance.deskWallDensity);
    }
    if (hasOwn(appearance, "hudPinned")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.hudPinned, appearance.hudPinned ? "1" : "0");
      needsReloadHint = true;
    }
  }

  // 2. Video
  const video = preferences.video;
  if (video) {
    if (hasOwn(video, "preset")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.preset, video.preset);
    }
    if (hasOwn(video, "preferH265")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.preferH265, video.preferH265 ? "1" : "0");
      needsReloadHint = true;
    }
    if (hasOwn(video, "prefer444")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.prefer444, video.prefer444 ? "1" : "0");
      needsReloadHint = true;
    }
    if (hasOwn(video, "displayScale")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.displayScale, video.displayScale);
      needsReloadHint = true;
    }
    if (hasOwn(video, "autoMatchRes")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.autoMatchRes, video.autoMatchRes ? "1" : "0");
    }
    if (hasOwn(video, "displayResolutions")) {
      const existing = effectiveMode === "merge"
        ? sanitizeDisplayResolutions(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.displayResolutions)))
        : {};
      const merged = { ...existing, ...video.displayResolutions };
      const keys = Object.keys(merged);
      if (keys.length > MAX_DISPLAY_RESOLUTIONS) {
        for (const drop of keys.slice(0, keys.length - MAX_DISPLAY_RESOLUTIONS)) {
          delete merged[drop];
        }
      }
      setKey(ALLOWLISTED_STORAGE_KEYS.displayResolutions, JSON.stringify(merged));
      needsReloadHint = true;
    }
  }

  // 3. Audio
  const audio = preferences.audio;
  if (audio) {
    if (hasOwn(audio, "voiceInput")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.voiceInput, audio.voiceInput ? "on" : "off");
      needsReloadHint = true;
    }
    if (hasOwn(audio, "hostMute")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.hostMute, audio.hostMute ? "1" : "0");
      needsReloadHint = true;
    }
    if (hasOwn(audio, "devices")) {
      const existing = effectiveMode === "merge"
        ? sanitizeAudioDevices(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.audioDevices))) || {}
        : {};
      const merged = { ...existing, ...audio.devices };
      setKey(ALLOWLISTED_STORAGE_KEYS.audioDevices, JSON.stringify(merged));
      if (merged.inputDeviceId) {
        setKey(ALLOWLISTED_STORAGE_KEYS.audioInputDevice, merged.inputDeviceId);
      }
      if (merged.outputDeviceId) {
        setKey(ALLOWLISTED_STORAGE_KEYS.audioOutputDevice, merged.outputDeviceId);
      }
      needsReloadHint = true;
    }
  }

  // 4. Input
  const input = preferences.input;
  if (input) {
    if (hasOwn(input, "crossOSKeymap")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.crossOSKeymap, input.crossOSKeymap);
    }
    if (hasOwn(input, "crossOSWheelInvert")) {
      setKey(ALLOWLISTED_STORAGE_KEYS.crossOSWheelInvert, input.crossOSWheelInvert ? "1" : "0");
    }
    if (hasOwn(input, "shortcuts")) {
      const existing = effectiveMode === "merge"
        ? sanitizeShortcutsMap(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.shortcuts)))
        : {};
      const merged = { ...existing, ...input.shortcuts };
      setKey(ALLOWLISTED_STORAGE_KEYS.shortcuts, JSON.stringify(merged));
    }
  }

  // 5. Devices (groups, aliases, library)
  const devices = preferences.devices;
  if (devices) {
    const incomingGroups = new Set(devices.groups || []);
    if (devices.library) {
      for (const entry of Object.values(devices.library)) {
        if (entry.group) incomingGroups.add(entry.group);
      }
    }
    if (incomingGroups.size > 0 || (effectiveMode === "overwrite" && hasOwn(devices, "groups"))) {
      const existingGroups = effectiveMode === "merge"
        ? sanitizeGroupsList(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deviceGroups)))
        : [];
      const mergedGroups = [...new Set([...existingGroups, ...incomingGroups])]
        .sort(GROUP_COLLATOR.compare)
        .slice(0, MAX_GROUPS);
      setKey(ALLOWLISTED_STORAGE_KEYS.deviceGroups, JSON.stringify(mergedGroups));
    }

    const incomingAliases = { ...(devices.aliases || {}) };
    if (devices.library) {
      for (const [devId, entry] of Object.entries(devices.library)) {
        if (entry.alias && !hasOwn(incomingAliases, `id:${devId}`)) {
          incomingAliases[`id:${devId}`] = entry.alias;
        }
      }
    }
    if (Object.keys(incomingAliases).length > 0 || (effectiveMode === "overwrite" && hasOwn(devices, "aliases"))) {
      const existingAliases = effectiveMode === "merge"
        ? sanitizeAliasesMap(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deviceAliases)))
        : {};
      const mergedEntries = Object.entries({ ...existingAliases, ...incomingAliases }).slice(0, MAX_DEVICE_ENTRIES);
      setKey(ALLOWLISTED_STORAGE_KEYS.deviceAliases, JSON.stringify(Object.fromEntries(mergedEntries)));
    }

    if (devices.library && Object.keys(devices.library).length > 0) {
      const rowMap = new Map();
      if (effectiveMode === "merge") {
        const existingRaw = safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.deviceLibrary));
        if (Array.isArray(existingRaw)) {
          for (const row of existingRaw) {
            if (!isPlainObject(row) || typeof row.id !== "string" || !/^[a-f0-9]{64}$/i.test(row.id)) continue;
            const id = row.id.toLowerCase();
            const group = sanitizeText(row.group, 18);
            const pin = row.pin === true;
            const favorite = row.favorite === true;
            const hidden = row.hidden === true;
            if (!group && !pin && !favorite && !hidden) continue;
            rowMap.set(id, {
              id,
              name: sanitizeText(row.name, 64) || "远程电脑",
              mac: normalizeMac(row.mac),
              address: typeof row.address === "string" && /^[0-9.]{7,15}:\d{1,5}$/.test(row.address) ? row.address : "",
              last: Number.isSafeInteger(row.last) && row.last > 0 ? row.last : 0,
              group,
              pin,
              favorite,
              hidden,
              ...(hidden && group && row.hiddenTogether === true ? { hiddenTogether: true } : {}),
            });
          }
        }
      }

      let wroteLibraryEntry = false;
      for (const [devId, entry] of Object.entries(devices.library)) {
        // device-library.js stores profiles strictly keyed by 64-hex public device IDs.
        if (!/^[a-f0-9]{64}$/i.test(devId)) continue;
        const id = devId.toLowerCase();
        const hasLibFields = Boolean(entry.group || entry.pinned || entry.favorite || entry.hidden);
        if (!hasLibFields) continue;
        if (!rowMap.has(id) && rowMap.size >= MAX_DEVICE_ENTRIES) continue;
        const prev = rowMap.get(id);
        rowMap.set(id, {
          id,
          name: prev?.name || "远程电脑",
          mac: prev?.mac || "",
          address: prev?.address || "",
          last: prev?.last || 0,
          group: entry.group,
          pin: Boolean(entry.pinned),
          favorite: Boolean(entry.favorite),
          hidden: Boolean(entry.hidden),
        });
        wroteLibraryEntry = true;
      }

      if (wroteLibraryEntry || effectiveMode === "overwrite") {
        const serialized = JSON.stringify([...rowMap.values()]);
        if (TEXT_ENCODER.encode(serialized).byteLength <= MAX_LIBRARY_BYTES) {
          setKey(ALLOWLISTED_STORAGE_KEYS.deviceLibrary, serialized);
        }
      }
    }
  }

  // 6. Terminal command snippets
  const terminal = preferences.terminal;
  if (terminal && Array.isArray(terminal.snippets) && terminal.snippets.length > 0) {
    const existing = effectiveMode === "merge"
      ? sanitizeSnippetsList(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.terminalSnippets)))
      : [];
    const byId = new Map();
    const byContent = new Set();
    for (const s of existing) {
      byId.set(s.id, s);
      byContent.add(`${s.name}\0${s.command}`);
    }
    for (const s of terminal.snippets) {
      const contentKey = `${s.name}\0${s.command}`;
      if (byId.has(s.id)) {
        byId.set(s.id, s);
        byContent.add(contentKey);
      } else if (!byContent.has(contentKey) && byId.size < MAX_SNIPPETS) {
        byId.set(s.id, s);
        byContent.add(contentKey);
      }
    }
    setKey(ALLOWLISTED_STORAGE_KEYS.terminalSnippets, JSON.stringify([...byId.values()].slice(0, MAX_SNIPPETS)));
  }

  // 7. Optional non-secret tunnel rule templates
  const tunnels = preferences.tunnels;
  if (tunnels && Array.isArray(tunnels.templates) && tunnels.templates.length > 0) {
    const existing = effectiveMode === "merge"
      ? sanitizeTunnelTemplatesList(safeParseJson(safeStorageGet(storage, ALLOWLISTED_STORAGE_KEYS.tunnelTemplates)))
      : [];
    const merged = sanitizeTunnelTemplatesList([...existing, ...tunnels.templates]);
    setKey(ALLOWLISTED_STORAGE_KEYS.tunnelTemplates, JSON.stringify(merged));
  }

  return {
    appliedKeys: [...applied],
    summary: sanitizedBackup.summary,
    needsReloadHint,
  };
}

function defaultDownloadJson(filename, jsonText, doc) {
  const blob = new Blob([jsonText], { type: "application/json;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  try {
    const a = doc.createElement("a");
    a.href = url;
    a.download = filename;
    a.rel = "noopener";
    a.style.display = "none";
    doc.body?.append(a);
    a.click();
    a.remove();
  } finally {
    setTimeout(() => {
      try {
        URL.revokeObjectURL(url);
      } catch {
        // Ignore revoke errors.
      }
    }, 1000);
  }
}

function readFileAsText(file) {
  if (file && typeof file.text === "function") {
    return file.text();
  }
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result || ""));
    reader.onerror = () => reject(reader.error || new Error("读取文件失败"));
    reader.readAsText(file, "utf-8");
  });
}

/**
 * Mounts the one-click Config Export & Import UI inside Settings -> 更新与诊断.
 */
export function mountConfigBackup(
  doc = globalThis.document,
  storage = globalThis.localStorage,
  hooks = {},
) {
  if (!doc) return null;
  const section = doc.querySelector("#config-backup-section");
  const exportBtn = doc.querySelector("#config-export-btn");
  const importBtn = doc.querySelector("#config-import-btn");
  const importInput = doc.querySelector("#config-import-input");
  const confirmBox = doc.querySelector("#config-import-confirm");
  const metaEl = doc.querySelector("#config-import-meta");
  const summaryEl = doc.querySelector("#config-import-summary");
  const applyBtn = doc.querySelector("#config-import-apply-btn");
  const cancelBtn = doc.querySelector("#config-import-cancel-btn");
  const msgEl = doc.querySelector("#config-backup-msg");

  if (!section || !exportBtn || !importBtn || !importInput) {
    return null;
  }

  let pending = null;

  function showMessage(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    if (msgEl.dataset) {
      msgEl.dataset.error = String(Boolean(isError));
    }
    msgEl.hidden = !text;
  }

  function clearPending() {
    pending = null;
    if (confirmBox) confirmBox.hidden = true;
    if (metaEl) metaEl.textContent = "";
    if (summaryEl) summaryEl.textContent = "";
  }

  function exportBackup() {
    clearPending();
    try {
      const appVersion =
        typeof hooks.getAppVersion === "function"
          ? String(hooks.getAppVersion() || "")
          : String(doc.querySelector("#software-version")?.textContent || "").trim();
      const backup = buildConfigBackup(storage, { appVersion });
      const jsonText = `${JSON.stringify(backup, null, 2)}\n`;
      const filename = buildConfigBackupFilename();
      if (typeof hooks.downloadFile === "function") {
        hooks.downloadFile(filename, jsonText, backup);
      } else {
        defaultDownloadJson(filename, jsonText, doc);
      }
      showMessage("已导出配置备份，不含任何配对密钥或凭据。", false);
      return { ok: true, filename, backup };
    } catch (err) {
      showMessage(err?.message || "导出配置失败，请重试。", true);
      return { ok: false, error: err?.message || "导出配置失败" };
    }
  }

  function handleFileText(rawText, fileName = "") {
    clearPending();
    const parsed = parseAndValidateConfigBackup(rawText);
    if (!parsed.ok) {
      showMessage(parsed.error || "配置文件无效。", true);
      return parsed;
    }
    const previewText = formatConfigBackupSummary(parsed.summary);
    if (!previewText) {
      showMessage("该配置文件中不包含可恢复的偏好项。", true);
      return { ok: false, backup: null, summary: parsed.summary, error: "该配置文件中不包含可恢复的偏好项。" };
    }

    pending = {
      fileName: sanitizeText(fileName, 120) || "linzhuo-config.json",
      backup: parsed.backup,
      summary: parsed.summary,
    };

    if (metaEl) {
      const metaParts = [pending.fileName];
      if (parsed.backup.appVersion) metaParts.push(parsed.backup.appVersion);
      metaEl.textContent = metaParts.join(" · ");
    }
    if (summaryEl) {
      summaryEl.textContent = previewText;
    }
    if (confirmBox) {
      confirmBox.hidden = false;
    }
    showMessage("");
    applyBtn?.focus?.({ preventScroll: true });
    return parsed;
  }

  function applyPending() {
    if (!pending) return null;
    const target = pending;
    try {
      const result = applyConfigBackup(target.backup, storage, { mode: "merge" });
      clearPending();
      hooks.onApplied?.(result, target.backup);
      showMessage(
        result.needsReloadHint
          ? "配置已导入并生效；部分画质或侧边栏偏好将在下次连接或刷新后生效。"
          : "配置已导入并生效。",
        false,
      );
      return result;
    } catch (err) {
      showMessage(err?.message || "导入配置失败，请重试。", true);
      return null;
    }
  }

  function cancelPending() {
    clearPending();
    showMessage("");
  }

  exportBtn.addEventListener("click", () => {
    exportBackup();
  });

  importBtn.addEventListener("click", () => {
    importInput.value = "";
    importInput.click();
  });

  importInput.addEventListener("change", async () => {
    const file = importInput.files?.[0];
    importInput.value = "";
    if (!file) return;
    if (typeof file.size === "number" && file.size > MAX_CONFIG_BACKUP_BYTES) {
      clearPending();
      showMessage("配置文件过大（上限 1 MB），已拒绝导入。", true);
      return;
    }
    try {
      const text = await readFileAsText(file);
      handleFileText(text, file.name || "");
    } catch {
      clearPending();
      showMessage("读取配置文件失败，请重试。", true);
    }
  });

  applyBtn?.addEventListener("click", () => {
    applyPending();
  });

  cancelBtn?.addEventListener("click", () => {
    cancelPending();
  });

  return {
    exportBackup,
    handleFileText,
    applyPending,
    cancelPending,
  };
}
