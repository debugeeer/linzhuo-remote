const ALIAS_STORAGE_KEY = "linzhuo.deviceAliases.v1";

const listeners = new Set();
let aliases = loadAliases();

export function normalizeMac(value) {
  const address = String(value || "").trim().toLowerCase().replaceAll("-", ":");
  const hex = address.replaceAll(":", "");
  if (!/^(?:[0-9a-f]{2}:){5}[0-9a-f]{2}$|^[0-9a-f]{12}$/.test(address)
      || hex === "000000000000" || (Number.parseInt(hex.slice(0, 2), 16) & 1)) {
    return "";
  }
  return hex.match(/.{2}/g).join(":");
}

function loadAliases() {
  const map = new Map();
  try {
    const raw = localStorage.getItem(ALIAS_STORAGE_KEY);
    if (!raw) {
      return map;
    }
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      for (const [k, v] of Object.entries(parsed)) {
        if (typeof k === "string" && k && typeof v === "string") {
          const clean = sanitizeAlias(v);
          if (clean) {
            map.set(k, clean);
          }
        }
      }
    }
  } catch {
    // Ignore storage read errors in restricted environments.
  }
  return map;
}

function saveAliases() {
  try {
    const obj = Object.fromEntries(aliases.entries());
    localStorage.setItem(ALIAS_STORAGE_KEY, JSON.stringify(obj));
  } catch {
    // Ignore storage write errors.
  }
}

export function sanitizeAlias(raw) {
  return String(raw || "")
    .replace(/[\u0000-\u001f\u007f]/g, "")
    .trim()
    .slice(0, 64);
}

function aliasKeys(device) {
  const keys = [];
  const mac = normalizeMac(device?.mac);
  if (mac) {
    keys.push(`mac:${mac}`);
  }
  const id = typeof device?.id === "string" ? device.id.trim() : "";
  if (id) {
    keys.push(`id:${id}`);
  }
  return keys;
}

export function getDeviceAlias(device) {
  for (const key of aliasKeys(device)) {
    const hit = aliases.get(key);
    if (hit) {
      return hit;
    }
  }
  return "";
}

export function displayDeviceName(device) {
  return getDeviceAlias(device) || String(device?.name || "远程电脑");
}

export function setDeviceAlias(device, rawAlias) {
  const keys = aliasKeys(device);
  if (!keys.length) {
    return "";
  }
  const clean = sanitizeAlias(rawAlias);
  for (const key of keys) {
    aliases.delete(key);
  }
  if (clean) {
    aliases.set(keys[0], clean);
  }
  saveAliases();
  for (const cb of listeners) {
    try {
      cb();
    } catch {
      // Never let a listener failure break alias updates.
    }
  }
  return clean;
}

export function reloadAliases() {
  aliases = loadAliases();
  for (const cb of listeners) {
    try {
      cb();
    } catch {
      // Never let a listener failure break alias reload.
    }
  }
  return aliases.size;
}

export function onAliasesChange(callback) {
  if (typeof callback === "function") {
    listeners.add(callback);
  }
  return () => listeners.delete(callback);
}
