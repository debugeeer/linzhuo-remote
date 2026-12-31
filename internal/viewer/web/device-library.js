import { displayDeviceName, getDeviceAlias, normalizeMac } from "./aliases.js";

const key = "linzhuo.library.v1";
const groupsKey = "linzhuo.groups.v1";
const newProfileLimit = 512;
const maxSavedGroups = 64;
const maxProfileBytes = 512 * 1024;
const labels = {windows:"Windows",linux:"Linux",darwin:"macOS",android:"Android",ios:"iOS",harmony:"鸿蒙"};
const records = new Map();
const savedGroups = new Set();
const liveQuality = new Map();
const MORE_SVG = '<svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"></circle><circle cx="12" cy="12" r="1.8"></circle><circle cx="19" cy="12" r="1.8"></circle></svg>';
const SEARCH_SVG = '<svg class="library-search-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="7"></circle><line x1="20" y1="20" x2="16.2" y2="16.2"></line></svg>';
const STAR_SVG = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="12 2.5 15.1 8.8 22 9.8 17 14.6 18.2 21.5 12 18.2 5.8 21.5 7 14.6 2 9.8 8.9 8.8 12 2.5"></polygon></svg>';
const STAR_FILL_SVG = '<svg width="11" height="11" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><polygon points="12 2.5 15.1 8.8 22 9.8 17 14.6 18.2 21.5 12 18.2 5.8 21.5 7 14.6 2 9.8 8.9 8.8 12 2.5"></polygon></svg>';
const PIN_SVG = '<svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 4h6l-1 5 3 3v1.5H7V12l3-3-1-5Z"></path><path d="M12 13.5V20"></path></svg>';
const HIDE_SVG = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17.94 17.94A10.94 10.94 0 0 1 12 20c-6.5 0-10-8-10-8a19.7 19.7 0 0 1 5.06-6.94"></path><path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c6.5 0 10 8 10 8a19.7 19.7 0 0 1-2.16 3.19"></path><line x1="2" y1="2" x2="22" y2="22"></line></svg>';
const DESKTOP_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="13" rx="2"></rect><path d="M8 20h8M12 17v3"></path></svg>';

let toolbar, filter, groupAction, pending, notice, redrawList, showCount, saveError = "";
let deviceList, wakeSection, wakeList, saved, savedHeading, scroller, editSaved, contextMenu, contextMenuAnchor, hiddenToggleBtn, filterSep;
let cardMenuActions = {};
let filters, clear, groupBox, groupStrip, expand, reset, summary, bottom;
let selected = { tab: "", group: "", status: "" };
let allRows = [], index = [];
let readOnly = false;
const groupNames = new Intl.Collator("zh", { numeric: true });

function profileText(value, limit) {
  if (typeof value !== "string") return "";
  return Array.from(value.replace(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/g, "").trim())
    .slice(0, limit).join("");
}

function withinByteLimit(raw) {
  return raw.length <= maxProfileBytes && new TextEncoder().encode(raw).byteLength <= maxProfileBytes;
}

export function canStoreProfile(profiles, id) {
  return profiles.has(id) || profiles.size < newProfileLimit;
}

// The entry limit applies only to new records. Do not silently truncate
// imported preferences and overwrite the remaining hidden IDs on refresh.
export function parseDeviceLibrary(raw, now = Date.now()) {
  if (raw === null) return { profiles: [], readOnly: false };
  const invalid = { profiles: [], readOnly: true };
  if (typeof raw !== "string" || !withinByteLimit(raw)) return invalid;
  let rows;
  try { rows = JSON.parse(raw); } catch { return invalid; }
  if (!Array.isArray(rows)) return invalid;
  // Keep only display preferences. Cached fields never grant access.
  const clean = new Map();
  for (const row of rows) {
    if (typeof row?.id !== "string" || !/^[a-f0-9]{64}$/i.test(row.id)) continue;
    const id = row.id.toLowerCase();
    const group = profileText(row.group, 18);
    const pin = row.pin === true, favorite = row.favorite === true, hidden = row.hidden === true;
    if (!group && !pin && !favorite && !hidden) continue;
    const last = Number.isSafeInteger(row.last) && row.last > 0 && row.last <= now ? row.last : 0;
    const name = profileText(row.name, 64) || "远程电脑";
    const mac = typeof row.mac === "string" ? normalizeMac(row.mac) : "";
    const address = typeof row.address === "string" && /^[0-9.]{7,15}:\d{1,5}$/.test(row.address) ? row.address : "";
    const profile = { id, name, mac, address, last, group, pin, favorite, hidden };
    if (hidden && group && row.hiddenTogether === true) profile.hiddenTogether = true;
    clean.set(id, profile);
  }
  return { profiles: [...clean.values()], readOnly: false };
}

export function readDeviceProfiles(raw, now = Date.now()) {
  return parseDeviceLibrary(raw, now).profiles;
}

export function readSavedGroups(raw) {
  if (typeof raw !== "string" || !withinByteLimit(raw)) return [];
  let rows;
  try { rows = JSON.parse(raw); } catch { return []; }
  if (!Array.isArray(rows)) return [];
  const clean = new Set();
  for (const row of rows) {
    const name = profileText(row, 18);
    if (name) clean.add(name);
    if (clean.size >= maxSavedGroups) break;
  }
  return [...clean].sort(groupNames.compare);
}

export function allKnownGroups(groupSet, profiles) {
  const merged = new Set();
  if (groupSet) {
    for (const item of groupSet) {
      const name = profileText(item, 18);
      if (name) merged.add(name);
    }
  }
  if (profiles) {
    const iter = typeof profiles.values === "function" ? profiles.values() : profiles;
    for (const row of iter) {
      const name = profileText(row?.group, 18);
      if (name) merged.add(name);
    }
  }
  return [...merged].sort(groupNames.compare);
}

function notifyLibraryChanged() {
  if (typeof window !== "undefined" && typeof window.dispatchEvent === "function") {
    window.dispatchEvent(new CustomEvent("linzhuo:library-changed"));
  }
}

export function getDeviceGroup(id) {
  if (typeof id !== "string") return "";
  const clean = id.trim().toLowerCase();
  if (!clean) return "";
  const exact = records.get(clean);
  if (exact?.group) return exact.group;
  if (clean.length >= 8) {
    let matched = "";
    for (const [recId, row] of records) {
      if (recId.startsWith(clean)) {
        if (matched && matched !== (row?.group || "")) return "";
        matched = row?.group || "";
      }
    }
    return matched;
  }
  return "";
}

export function getKnownGroups() {
  return allKnownGroups(savedGroups, records);
}

function saveGroups() {
  if (readOnly) return;
  try {
    localStorage.setItem(groupsKey, JSON.stringify([...savedGroups].sort(groupNames.compare)));
    notifyLibraryChanged();
  } catch {
    // Ignore storage write errors.
  }
}

function loadFromStorage() {
  records.clear();
  savedGroups.clear();
  try {
    const library = parseDeviceLibrary(localStorage.getItem(key));
    readOnly = library.readOnly;
    for (const row of library.profiles) {
      records.set(row.id, row);
      if (row.group) savedGroups.add(row.group);
    }
    for (const name of readSavedGroups(localStorage.getItem(groupsKey))) {
      savedGroups.add(name);
    }
  } catch {
    readOnly = true;
  }
  saveError = readOnly ? "无法读取设备资料，原档已保留。隐藏状态可能不完整，本次更改仅在当前窗口有效。" : "";
}

loadFromStorage();

export function reloadDeviceLibrary() {
  loadFromStorage();
  notifyLibraryChanged();
  redrawList?.();
}
function save() {
  clearTimeout(pending);
  pending = undefined;
  if (readOnly) return;
  try {
    const data = JSON.stringify([...records.values()]);
    if (!withinByteLimit(data)) throw new Error("设备资料过大");
    localStorage.setItem(key, data);
    saveError = "";
    notifyLibraryChanged();
  } catch {
    saveError = "设备资料过大或存储空间不足，本次更改尚未保存。";
    if (notice) {
      notice.textContent = saveError;
      notice.hidden = false;
    }
  }
}
function button(label, fn) {
  const b = document.createElement("button");
  b.type="button";
  b.className="btn-subtle btn-sm";
  b.textContent=label;
  b.onclick=fn;
  return b;
}
export function qualityForDevice(id, text) {
  if (!id || !toolbar) return;
  liveQuality.set(id,text);
  if (liveQuality.size > 128) liveQuality.delete(liveQuality.keys().next().value);
  for (const line of document.querySelectorAll("[data-device-quality]")) {
    if (line.dataset.deviceQuality === id) line.textContent=text;
  }
}

// Apply to current members only. Restoring a group leaves devices the
// owner had already hidden individually untouched, even after a reload.
export function changeGroupVisibility(profiles, selection) {
  const hide = selection.startsWith("g:");
  if (!hide && !selection.startsWith("h:")) return;
  const name = selection.slice(2);
  for (const row of profiles.values()) {
    if (!name || row.group !== name) continue;
    if (hide && !row.hidden) {
      row.hidden = true;
      row.hiddenTogether = true;
    } else if (!hide && row.hiddenTogether) {
      row.hidden = false;
      delete row.hiddenTogether;
    }
  }
}

// These filters only affect display. A hidden device remains discoverable for
// an active controller, updates and other independently authorized operations.
export function matchesDeviceFilter(row, selection) {
  if (selection === "hidden") return row?.hidden === true;
  if (selection.startsWith("h:")) return !!(row?.hidden && row.hiddenTogether && selection === "h:" + row.group);
  if (row?.hidden) return false;
  if (selection === "fav") return row?.favorite === true;
  return !selection || (!!row?.group && selection === "g:" + row.group);
}

export function wakeProfile(profiles, id, mac) {
  if (id) return profiles.get(id);
  // Legacy wake records did not carry a fingerprint. A MAC may suppress
  // a duplicate card, but must never authorize actions or identify a peer.
  if (!mac) return;
  for (const row of profiles.values()) {
    if (row.hidden && row.mac === mac) return row;
  }
}

// Wake history is a small, independent cache. On large LANs, devices
// outside the retained set must not displace the same 24 records on
// every discovery tick. Newly arrived devices can still take a slot.
export function nextWakeHistory(previous, lastOnline, devices, now = Date.now()) {
  const limit = 24;
  const online = new Set();
  const history = new Map(previous);
  const arrivals = new Map();
  for (const device of devices) {
    const mac = normalizeMac(typeof device.mac === "string" ? device.mac : "");
    if (!mac) continue;
    online.add(mac);
    const prev = previous.get(mac);
    if (!prev && lastOnline.has(mac) && history.size >= limit) continue;
    const address = device.address || "";
    if (!prev) {
      arrivals.set(mac, { name: device.name, address, id: device.id, lastSeen: now });
      continue;
    }
    const unchanged = prev.id === device.id && prev.name === device.name &&
      prev.address === address && now - (prev.lastSeen || 0) < 30000;
    history.delete(mac);
    history.set(mac, unchanged ? prev : { name: device.name, address, id: device.id, lastSeen: now });
  }
  for (const [mac, record] of arrivals) history.set(mac, record);
  while (history.size > limit) history.delete(history.keys().next().value);
  const changed = history.size !== previous.size ||
    [...history].some(([mac, record]) => previous.get(mac) !== record);
  return { history, online, changed };
}

// One rendered device per identity. A fingerprint takes precedence over
// hardware address, and a wake action can never reveal a hidden device.
export function uniqueLibraryRows(rows) {
  const ids = new Set(), macs = new Set(), result = [];
  for (const item of rows) {
    if (item.wake && item.profile?.hidden) continue;
    if (item.id ? ids.has(item.id) : item.mac && macs.has(item.mac)) continue;
    if (item.id) ids.add(item.id);
    if (item.mac) macs.add(item.mac);
    result.push(item);
  }
  return result;
}

// Availability and collection are independent. "All" clears both without
// discarding the search or group. Clicking a selected option removes it.
export function toggleLibraryFilter(selection, value) {
  if (value === "all") return { ...selection, tab: "", status: "" };
  const key = value === "online" || value === "offline" ? "status" : "tab";
  return { ...selection, [key]: selection[key] === value ? "" : value };
}

// Counts reflect the other active choice, independent of group and search.
// Typing a query must never disclose matches among hidden devices.
export function libraryResults(rows, { tab = "", group = "", status = "", query = "" } = {}) {
  const totals = { all: 0, fav: 0, hidden: 0 };
  const counts = { online: 0, offline: 0, fav: 0, hidden: 0 };
  const groups = new Map();
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const shown = [];
  let online = 0, actionable = 0;
  for (const item of rows) {
    const row = item.profile;
    if (row?.hidden) totals.hidden++;
    else {
      totals.all++;
      if (row?.favorite) totals.fav++;
    }
    const availability = item.online ? "online" : "offline";
    const matchesStatus = !status || status === availability;
    if (matchesStatus) {
      if (row?.hidden) counts.hidden++;
      else if (row?.favorite) counts.fav++;
    }
    // Keep an explicitly selected group even when this category has no
    // members there. Silently dropping it could show unrelated devices.
    if (group && row?.group === group && !groups.has(group)) groups.set(group, 0);
    if (!matchesDeviceFilter(row, tab)) continue;
    counts[availability]++;
    if (row?.group) groups.set(row.group, (groups.get(row.group) || 0) + 1);
    if (group && row?.group !== group) continue;
    if (group && (!row.hidden || row.hiddenTogether)) actionable++;
    if (!matchesStatus) continue;
    if (!terms.every(word => item.search.includes(word))) continue;
    shown.push(item);
    if (item.online) online++;
  }
  return { totals, counts: { all: totals.all, ...counts }, groups, shown, online, actionable };
}

function collectRows(list) {
  return Array.from(list.children, card => {
    const { peerKey: id, mac } = card.dataset;
    const wake = list === wakeList;
    const profile = wake ? wakeProfile(records, id, mac) : records.get(id);
    const search = [card.dataset.search, profile?.name, profile?.address, profile?.group].join(" ").toLowerCase();
    return { card, profile, search, id, mac, wake, online: list === deviceList };
  });
}

function resetSelection() {
  selected = { tab: "", group: "", status: "" };
  filter.value = "";
  setExpanded(false);
  renderResults(true);
}

function setExpanded(open) {
  groupStrip.classList.toggle("expanded", open);
  expand.setAttribute("aria-expanded", String(open));
  expand.textContent = open ? "收起分组 ▴" : "展开分组 ▾";
}

function renderGroups(groups) {
  groupBox.hidden = !groups.size;
  expand.hidden = groups.size <= 1;
  const entries = [...groups].sort(([a], [b]) => groupNames.compare(a, b));
  const key = JSON.stringify(entries);
  if (key !== groupStrip.dataset.groups) {
    groupStrip.dataset.groups = key;
    const buttons = [["", 0], ...entries].map(([name, count]) => {
      const pick = button(name ? name + " · " + count : "全部分组", () => {
        selected.group = name;
        setExpanded(false);
        renderResults(true);
        // Reveal the active chip without scrolling the whole window.
        groupStrip.scrollLeft = Math.max(0, pick.offsetLeft - 8);
      });
      pick.dataset.group = name;
      pick.title = name || "全部分组";
      return pick;
    });
    groupStrip.replaceChildren(...buttons);
    const active = buttons.find(pick => pick.dataset.group === selected.group);
    groupStrip.scrollLeft = Math.max(0, (active?.offsetLeft || 0) - 8);
  }
  for (const pick of groupStrip.children) {
    const pressed = String(pick.dataset.group === selected.group);
    if (pick.getAttribute("aria-pressed") !== pressed) pick.setAttribute("aria-pressed", pressed);
  }
}

function renderResults(userAction = false) {
  const query = filter.value.trim();
  let result = libraryResults(index, { ...selected, query });
  if (selected.group && !result.groups.has(selected.group)) {
    selected.group = "";
    result = libraryResults(index, { ...selected, query });
  }
  const { totals, counts, groups, shown, online, actionable } = result;
  const { tab, group, status } = selected;
  const showHiddenBtn = totals.hidden > 0 || tab === "hidden";
  if (hiddenToggleBtn) hiddenToggleBtn.hidden = !showHiddenBtn;
  if (filterSep) filterSep.hidden = false;
  for (const pick of filters) {
    const value = pick.dataset.filter;
    const active = value === "all" ? !tab && !status : value === tab || value === status;
    const count = pick.querySelector("span");
    if (pick.getAttribute("aria-pressed") !== String(active)) pick.setAttribute("aria-pressed", String(active));
    const n = counts[value];
    const hideZero = (value === "offline" || value === "fav") && n === 0 && !active;
    if (count) {
      if (count.textContent !== String(n)) count.textContent = String(n);
      count.hidden = hideZero;
    }
  }
  renderGroups(groups);
  const restore = tab === "hidden";
  groupAction.hidden = !actionable || tab === "fav";
  groupAction.textContent = (restore ? "恢复整组" : "隐藏整组") + "（" + actionable + "）";
  groupAction.title = restore ? "仅恢复整组隐藏的设备，保留单独隐藏的设备" : "包含本组离线设备和搜索未匹配的设备";
  const visible = new Set(shown.map(item => item.card));
  for (const row of allRows) {
    const hide = !visible.has(row.card);
    if (row.card.hidden !== hide) row.card.hidden = hide;
  }
  wakeSection.classList.toggle("library-empty", !shown.some(item => item.wake));
  saved.hidden = savedHeading.hidden = !shown.some(item => !item.wake && !item.online);
  const filtered = Boolean(tab || group || status || query);
  showCount(online, filtered || totals.hidden > 0 || shown.length > 0);
  clear.hidden = !filter.value;
  bottom.hidden = !query && !group;
  const summaryText = bottom.hidden ? "" : "匹配 " + shown.length + " 台";
  if (summary.textContent !== summaryText) summary.textContent = summaryText;
  const empty = !shown.length;
  let message = "";
  if (empty && (group || query)) message = "没有匹配的设备，可重置筛选。";
  else if (empty && status) message = "没有匹配的设备。再次点击已选条件即可取消。";
  else if (empty && restore) message = "暂无隐藏设备。右键设备或点「···」即可隐藏。";
  else if (empty && tab === "fav") message = "暂无收藏。右键设备即可快速收藏。";
  else if (empty && totals.hidden) message = "设备均已隐藏，点击「已隐藏」查看。";
  else if (restore) message = "仅在本机列表隐藏，配对和连接权限不变。";
  notice.textContent = saveError || message;
  notice.hidden = !notice.textContent;
  if (userAction && scroller) {
    // On a long list, retain the filter bar while bringing the first
    // result back into view. Avoid scrollIntoView on the enclosing window.
    const top = scroller.getBoundingClientRect().top;
    const first = [notice, deviceList, savedHeading, wakeSection].find(el => !el.hidden)?.getBoundingClientRect().top;
    if (first < top + toolbar.offsetHeight) scroller.scrollTop += first - top - toolbar.offsetHeight - 8;
  }
}

export function applyLibraryFilter() {
  if (!toolbar) return;
  const online = collectRows(deviceList);
  const wake = collectRows(wakeList);
  const offline = collectRows(saved);
  allRows = [...online, ...wake, ...offline];
  // Prefer an actionable wake card to a saved record with the same ID.
  // A legacy wake card with no fingerprint ranks below a known record.
  index = uniqueLibraryRows([...online, ...wake.filter(row => !wakeSection.hidden && row.id),
    ...offline, ...wake.filter(row => !wakeSection.hidden && !row.id)]);
  renderResults();
}

export function toggleDeviceFlag(device, flag) {
  const id = device?.id;
  if (!toolbar || !/^[a-f0-9]{64}$/.test(id || "") || !["pin", "favorite", "hidden"].includes(flag)) return false;
  if (!canStoreProfile(records, id)) {
    saveError = "已达到 " + newProfileLimit + " 台设备的保存上限，请先清理离线记录。";
    if (notice) {
      notice.textContent = saveError;
      notice.hidden = false;
    }
    return false;
  }
  const previous = records.get(id);
  const nextChoices = {
    group: previous?.group || "",
    pin: Boolean(previous?.pin),
    favorite: Boolean(previous?.favorite),
    hidden: Boolean(previous?.hidden),
  };
  nextChoices[flag] = !nextChoices[flag];
  const updated = editedProfile(previous, device, nextChoices, Date.now());
  if (updated) records.set(id, updated);
  else records.delete(id);
  save();
  redrawList?.();
  return true;
}

function closeContextMenu() {
  if (contextMenu) {
    contextMenu.remove();
    contextMenu = null;
  }
  if (contextMenuAnchor) {
    contextMenuAnchor.setAttribute("aria-expanded", "false");
    contextMenuAnchor = null;
  }
}

function buildAndOpenCardMenu(card, source, pos) {
  const id = card?.dataset?.peerKey || card?.querySelector(".device-rename")?.dataset?.renameDevice || "";
  if (!id) return false;
  const canPersistProfile = /^[a-f0-9]{64}$/.test(id);
  closeContextMenu();
  const row = canPersistProfile ? records.get(id) : null;
  const isWake = source === "wake";
  const isOnline = source === "online";
  const isDesktopPeer = card.dataset.desktopPeer === "1";
  const displayName = card.querySelector(".device-name")?.textContent || row?.name || "远程电脑";
  const device = {
    id,
    name: row?.name || card.querySelector(".device-card")?.title || displayName,
    mac: card.dataset.mac || row?.mac || "",
    address: row?.address || card.querySelector(".device-address")?.textContent || "",
  };
  const menu = document.createElement("div");
  menu.className = "device-context-menu";
  menu.setAttribute("role", "menu");
  menu.setAttribute("aria-label", displayName + " 操作");
  const addItem = (label, handler, danger = false) => {
    const item = document.createElement("button");
    item.type = "button";
    item.setAttribute("role", "menuitem");
    if (danger) item.className = "is-danger";
    item.textContent = label;
    item.onclick = () => {
      closeContextMenu();
      handler();
    };
    menu.append(item);
  };
  const addSep = () => {
    const sep = document.createElement("div");
    sep.className = "device-context-sep";
    sep.setAttribute("role", "separator");
    menu.append(sep);
  };
  if (isOnline && isDesktopPeer) {
    let addedTools = false;
    if (cardMenuActions.openFiles) {
      addItem("文件管理（无画面）", () => cardMenuActions.openFiles(id));
      addedTools = true;
    }
    if (cardMenuActions.hasDesktopKey) {
      if (cardMenuActions.openTerminal) {
        addItem("远程终端", () => cardMenuActions.openTerminal(id));
        addedTools = true;
      }
      if (cardMenuActions.openTunnels) {
        addItem("端口转发…", () => cardMenuActions.openTunnels(id));
        addedTools = true;
      }
      if (cardMenuActions.openKvm) {
        addItem("无界漫游布局…", () => cardMenuActions.openKvm(id));
        addedTools = true;
      }
    }
    if (addedTools) addSep();
  } else if (isWake) {
    const wakeBtn = card.querySelector('button[data-wake-action="wake"]');
    if (wakeBtn) {
      addItem("唤醒开机", () => wakeBtn.click());
      addSep();
    }
  }
  if (canPersistProfile) {
    addItem(row?.favorite ? "取消收藏" : "收藏", () => toggleDeviceFlag(device, "favorite"));
    addItem(row?.pin ? "取消置顶" : "置顶", () => toggleDeviceFlag(device, "pin"));
  }
  addItem("编辑备注与分组…", () => {
    if (isOnline && cardMenuActions.editAlias) {
      cardMenuActions.editAlias(id);
    } else if (source === "saved") {
      const known = row && row.name !== getDeviceAlias(row);
      editSaved?.({ ...(row || device), name: known ? row.name : "远程电脑" }, { offline: true, saved: true });
    } else {
      const trigger = card.querySelector(".offline-rename, .device-more, .device-rename");
      trigger?.click();
    }
  });
  if (canPersistProfile) {
    addSep();
    addItem(row?.hidden ? "取消隐藏" : "隐藏设备", () => toggleDeviceFlag(device, "hidden"), !row?.hidden);
  }
  document.body.append(menu);
  contextMenu = menu;
  const rect = menu.getBoundingClientRect();
  let x, y;
  if (pos.anchor) {
    const ar = pos.anchor.getBoundingClientRect();
    x = Math.max(8, Math.min(ar.right - rect.width, window.innerWidth - rect.width - 8));
    y = ar.bottom + 6;
    if (y + rect.height > window.innerHeight - 8) {
      y = Math.max(8, ar.top - rect.height - 6);
    }
    contextMenuAnchor = pos.anchor;
    pos.anchor.setAttribute("aria-expanded", "true");
  } else {
    x = Math.max(8, Math.min(pos.x, window.innerWidth - rect.width - 8));
    y = Math.max(8, Math.min(pos.y, window.innerHeight - rect.height - 8));
  }
  menu.style.left = x + "px";
  menu.style.top = y + "px";
  menu.querySelector("button")?.focus({ preventScroll: true });
  return true;
}

export function openCardMenu(anchorEl, card, source = "online") {
  if (contextMenu && contextMenuAnchor === anchorEl) {
    closeContextMenu();
    return false;
  }
  return buildAndOpenCardMenu(card, source, { anchor: anchorEl });
}

function openContextMenu(event, card, source) {
  if (!card) return;
  event.preventDefault();
  buildAndOpenCardMenu(card, source, { x: event.clientX, y: event.clientY });
}

export function initLibrary(list, updateCount, edit, menuActions = {}) {
  cardMenuActions = menuActions || {};
  if (toolbar) return;
  showCount = updateCount;
  editSaved = edit;
  deviceList = list;
  wakeSection = document.querySelector("#offline-section");
  wakeList = document.querySelector("#offline-list");
  scroller = list.closest(".stage-body");
  const nearby = list.closest("#nearby");
  nearby.classList.add("has-library");
  nearby.append(wakeSection);
  document.querySelector("#offline-heading").textContent = "可唤醒的离线设备";
  toolbar = document.createElement("div");
  toolbar.className = "library-tools";
  toolbar.innerHTML = `
    <div class="library-top">
      <div class="library-filters">
        <div class="library-seg" role="group" aria-label="按在线状态筛选">
          <button type="button" data-filter="all" title="清除状态和收藏筛选，保留搜索与分组">全部 <span></span></button>
          <button type="button" data-filter="online">在线 <span></span></button>
          <button type="button" data-filter="offline">离线 <span></span></button>
        </div>
        <span class="library-sep" aria-hidden="true"></span>
        <div class="library-toggles" role="group" aria-label="按集合筛选">
          <button type="button" class="library-toggle-btn" data-filter="fav" title="仅显示已收藏设备">${STAR_SVG} 收藏 <span></span></button>
          <button type="button" class="library-toggle-btn" data-filter="hidden" title="查看已隐藏的设备" hidden>${HIDE_SVG} 已隐藏 <span></span></button>
        </div>
      </div>
      <div class="library-search">
        ${SEARCH_SVG}
        <input type="search" maxlength="100" placeholder="搜索设备、备注或 IP" aria-label="搜索设备">
        <button type="button" aria-label="清除搜索" title="清除搜索" hidden>×</button>
      </div>
    </div>
    <div class="library-groups">
      <div class="library-strip" id="library-strip" role="group" aria-label="设备分组"></div>
      <button type="button" class="library-expand" aria-controls="library-strip" aria-expanded="false">展开分组 ▾</button>
    </div>
    <div class="library-bottom" hidden>
      <button type="button" class="library-group-action" hidden></button>
      <span class="library-count" role="status"></span>
      <button type="button" class="library-reset">重置筛选</button>
    </div>`;
  notice = document.createElement("p");
  notice.className = "library-notice";
  notice.setAttribute("role", "status");
  list.before(toolbar, notice);
  filter = toolbar.querySelector("input");
  filters = toolbar.querySelectorAll("[data-filter]");
  hiddenToggleBtn = toolbar.querySelector('[data-filter="hidden"]');
  filterSep = toolbar.querySelector(".library-sep");
  bottom = toolbar.querySelector(".library-bottom");
  clear = toolbar.querySelector(".library-search button");
  groupBox = toolbar.querySelector(".library-groups");
  groupStrip = toolbar.querySelector(".library-strip");
  expand = toolbar.querySelector(".library-expand");
  reset = toolbar.querySelector(".library-reset");
  summary = toolbar.querySelector(".library-count");
  groupAction = toolbar.querySelector(".library-group-action");
  for (const pick of filters) pick.onclick = () => {
    selected = toggleLibraryFilter(selected, pick.dataset.filter);
    renderResults(true);
  };
  expand.onclick = () => setExpanded(expand.getAttribute("aria-expanded") !== "true");
  clear.onclick = () => { filter.value = ""; filter.focus(); renderResults(true); };
  reset.onclick = resetSelection;
  filter.oninput = () => renderResults(true);
  groupAction.onclick = () => {
    if (!selected.group || selected.tab === "fav") return;
    const restore = selected.tab === "hidden", name = selected.group;
    changeGroupVisibility(records, (restore ? "h:" : "g:") + name);
    save();
    selected = { tab: "", group: restore ? name : "", status: "" };
    filter.value = "";
    setExpanded(false);
    redrawList();
  };
  savedHeading = document.createElement("h2");
  savedHeading.className = "library-offline-heading";
  savedHeading.textContent = "已保存的离线设备";
  saved = document.createElement("ul");
  saved.className = "device-list"; saved.id = "saved-devices";
  saved.setAttribute("aria-label", "已保存的离线设备");
  list.after(savedHeading, saved);
  deviceList.addEventListener("contextmenu", event => openContextMenu(event, event.target.closest("li.device-item"), "online"));
  saved.addEventListener("contextmenu", event => openContextMenu(event, event.target.closest("li.offline-card"), "saved"));
  wakeList.addEventListener("contextmenu", event => openContextMenu(event, event.target.closest("li.offline-card"), "wake"));
  document.addEventListener("pointerdown", event => {
    if (contextMenu && !contextMenu.contains(event.target) && (!contextMenuAnchor || !contextMenuAnchor.contains(event.target))) {
      closeContextMenu();
    }
  }, true);
  document.addEventListener("keydown", event => {
    if (!contextMenu) return;
    if (event.key === "Escape") {
      event.preventDefault();
      const prevAnchor = contextMenuAnchor;
      closeContextMenu();
      prevAnchor?.focus({ preventScroll: true });
      return;
    }
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      const items = Array.from(contextMenu.querySelectorAll('button[role="menuitem"]'));
      if (!items.length) return;
      event.preventDefault();
      const idx = items.indexOf(document.activeElement);
      const next = event.key === "ArrowDown"
        ? (idx + 1) % items.length
        : (idx - 1 + items.length) % items.length;
      items[next].focus({ preventScroll: true });
    }
  }, true);
  window.addEventListener("blur", closeContextMenu);
  window.addEventListener("resize", closeContextMenu);
  scroller?.addEventListener("scroll", closeContextMenu, { passive: true });
  const initial = () => arrange(list, [], [], initial);
  initial();
  window.addEventListener("pagehide", () => {
    if (!readOnly && (pending !== undefined || saveError)) save();
  });
}

function removeSaved(id) {
  records.delete(id);
  save();
  redrawList();
}

export function arrange(list, online, cards, redraw) {
  if (!toolbar) return;
  redrawList = redraw;
  const onlineIDs = new Set(online.map(dev => dev.id));
  const pinned = item => records.get(item.dataset.peerKey)?.pin === true;
  cards.sort((a, b) => Number(pinned(b)) - Number(pinned(a)));
  // Keep unchanged elements mounted. Otherwise one arriving peer can
  // dismiss a group editor or interrupt keyboard navigation elsewhere.
  const keep = new Set(cards);
  for (const child of Array.from(list.children)) if (!keep.has(child)) child.remove();
  let anchor = list.firstElementChild;
  for (const card of cards) {
    if (card !== anchor) list.insertBefore(card, anchor);
    anchor = card.nextElementSibling;
  }
  saved.replaceChildren();
  for (const row of records.values()) {
    if (onlineIDs.has(row.id)) continue;
    const item = document.createElement("li");
    item.className = "offline-card";
    item.dataset.peerKey = row.id;
    item.dataset.mac = row.mac || "";
    const icon = document.createElement("span");
    icon.className = "computer-icon";
    icon.setAttribute("aria-hidden", "true");
    icon.innerHTML = DESKTOP_SVG;
    const info = document.createElement("span");
    info.className = "offline-info";
    const nameRow = document.createElement("span");
    nameRow.className = "device-name-row";
    const name = document.createElement("span");
    name.className = "device-name";
    name.textContent = displayDeviceName(row);
    name.title = name.textContent;
    nameRow.append(name);
    appendProfileBadges(nameRow, row);
    item.dataset.search = name.textContent;
    const address = document.createElement("span");
    address.className = "device-address";
    address.textContent = row.address ? row.address + " · 离线" : "离线";
    info.append(nameRow, address);
    const more = button("", () => {
      // Older records cached the alias as the name. A true broadcast name
      // cannot be recovered until the peer is seen again.
      const known = row.name !== getDeviceAlias(row);
      editSaved({ ...row, name:known ? row.name : "远程电脑" }, { offline:true, saved:true });
    });
    more.classList.add("device-more");
    more.title = "更多操作";
    more.innerHTML = MORE_SVG;
    more.setAttribute("aria-label", name.textContent + " 的更多操作");
    more.setAttribute("aria-haspopup", "dialog");
    item.append(icon, info, more);
    saved.append(item);
  }
  saved.hidden=!saved.children.length;
  applyLibraryFilter();
}
export function rememberSeen(list) {
  if (readOnly) return;
  let changed=false;
  for (const d of list) {
    const row=records.get(d.id);
    if (row && Date.now()-row.last>30000) {row.last=Date.now();changed=true;}
  }
  if (changed) {clearTimeout(pending);pending=setTimeout(save,500);}
}
function platformName(d) {
  return Object.prototype.hasOwnProperty.call(labels, d.os) ? labels[d.os] : "";
}

function versionName(d) {
  return typeof d.appVersion === "string" && d.appVersion ? "v" + d.appVersion.replace(/^v/i, "") : "";
}

function appendProfileBadges(container, row) {
  if (!row || (!row.pin && !row.favorite && !row.group)) return;
  const badges = document.createElement("span");
  badges.className = "device-badges";
  if (row.pin) {
    const pin = document.createElement("span");
    pin.className = "device-badge-pin";
    pin.title = "已置顶";
    pin.innerHTML = PIN_SVG;
    badges.append(pin);
  }
  if (row.favorite) {
    const fav = document.createElement("span");
    fav.className = "device-badge-fav";
    fav.title = "已收藏";
    fav.innerHTML = STAR_FILL_SVG;
    badges.append(fav);
  }
  if (row.group) {
    const grp = document.createElement("span");
    grp.className = "device-group-tag";
    grp.textContent = row.group;
    grp.title = "分组：" + row.group;
    badges.append(grp);
  }
  container.append(badges);
}

export function decorateDevice(item, label, d) {
  const row = records.get(d.id);
  if (row) Object.assign(row, {name:d.name, mac:normalizeMac(d.mac) || row.mac, address:d.address, last:Date.now()});
  item.classList.add("library-item");
  item.dataset.peerKey = d.id;
  item.dataset.mac = normalizeMac(d.mac) || row?.mac || "";
  const platform = platformName(d);
  const pairing = d.paired ? "已存配对" : "已发现";
  item.dataset.search = [d.name, d.displayName, d.address, row?.group, platform, versionName(d), pairing,
    d.link === "vpn" ? "组网" : d.link === "routed" ? "跨网段" : ""].join(" ");
  const nameRow = label.querySelector(".device-name-row");
  if (nameRow) appendProfileBadges(nameRow, row);
  const addressRow = label.querySelector(".device-address-row");
  if (addressRow && platform) {
    const meta = document.createElement("span");
    meta.className = "device-meta-sep";
    meta.textContent = "· " + platform;
    meta.title = [platform, pairing].filter(Boolean).join(" · ");
    addressRow.append(meta);
  }
}

// Store only display preferences, never the full discovery response.
export function editedProfile(previous, device, choices, last) {
  const group = profileText(choices.group, 18);
  const {pin, favorite, hidden} = choices;
  if (!group && !pin && !favorite && !hidden) return null;
  const profile = {
    id:device.id, name:profileText(device.name, 64) || "远程电脑",
    mac:normalizeMac(device.mac) || previous?.mac || "", address:device.address || "",
    last, group, pin, favorite, hidden,
  };
  if (hidden && previous?.hiddenTogether && group === previous.group) profile.hiddenTogether = true;
  return profile;
}

function editorOsSVG(os) {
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
      return DESKTOP_SVG;
  }
}

// Keep drafts outside the list. Discovery can replace a card while its editor
// is open. Always resolve management actions against the current device list.
export function prepareDeviceEditor(device, options) {
  const form = document.querySelector("#alias-form");
  const summaryCard = form.querySelector(".device-summary-card");
  const summaryIcon = form.querySelector("#alias-device-icon");
  const summaryStatus = form.querySelector("#alias-device-status");
  const fields = form.querySelector("#device-profile");
  const prefsCard = form.querySelector("#device-prefs-card");
  const actions = form.querySelector("#device-actions");
  const details = form.querySelector("#device-details");
  const hint = form.querySelector("#device-action-hint");
  const error = form.querySelector("#profile-error");
  const id = device.id;
  const editable = toolbar && /^[a-f0-9]{64}$/.test(id || "");
  const row = editable && records.get(id);
  const group = form.querySelector("#profile-group");
  const groupChips = form.querySelector("#profile-group-chips");
  const groupAddBtn = form.querySelector("#profile-group-add");
  const choices = ["pin", "favorite", "hidden"].map(name => [name, form.querySelector("#profile-" + name)]);
  document.querySelector("#alias-title").textContent = editable || options.forget ? "管理设备" : "设备备注";
  fields.hidden = !editable;
  if (prefsCard) prefsCard.hidden = !editable;
  error.hidden = true;
  actions.replaceChildren();
  form.oninput = null;

  // Populate summary card (icon, live status badge, expanded metadata)
  const showMeta = editable || Boolean(options.forget);
  if (summaryCard) {
    summaryCard.dataset.status = options.offline ? "offline" : options.connected ? "connected" : "online";
  }
  if (summaryIcon) {
    summaryIcon.innerHTML = showMeta ? editorOsSVG(device.os) : "";
  }
  if (summaryStatus) {
    summaryStatus.hidden = !showMeta;
    if (showMeta) {
      summaryStatus.textContent = options.offline ? "离线" : options.connected ? "已连接" : "在线";
      summaryStatus.dataset.state = options.offline ? "checking" : options.connected ? "info" : "ok";
    }
  }
  const info = form.querySelector("#device-info");
  if (info) {
    info.hidden = !showMeta;
    if (showMeta) {
      const last = device.lastSeen || row?.last;
      const state = options.offline ? "" : (device.paired ? "已存配对" : "已发现");
      info.textContent = [
        device.address || "",
        platformName(device),
        versionName(device),
        state,
        device.proxyPort && "代理端口 " + device.proxyPort,
        options.offline && last && "上次在线 " + new Date(last).toLocaleString(),
      ].filter(Boolean).join(" · ");
      if (!options.offline && editable) {
        const quality = document.createElement("span");
        quality.dataset.deviceQuality = id;
        quality.textContent = options.connected ? liveQuality.get(id) || "" : "";
        info.append(quality);
      }
    }
  }

  if (!showMeta) {
    details.hidden = true;
    return;
  }

  let selectedGroup = row?.group || "";
  group.value = "";
  for (const [key, field] of choices) field.checked = Boolean(row?.[key]);
  const hiddenDesc = form.querySelector("#profile-hidden-desc");
  if (hiddenDesc) {
    hiddenDesc.textContent = row?.hidden ? "关闭开关恢复在列表中显示" : "仅在本机列表隐藏，不影响连接权限";
  }

  const usedGroups = () => {
    const used = new Set();
    for (const entry of records.values()) {
      if (entry.group) used.add(entry.group);
    }
    return used;
  };
  const draft = () => Object.fromEntries(choices.map(([key, field]) => [key, field.checked]));
  const initialAlias = form.querySelector("#alias-input").value;
  const effectiveGroup = () => profileText(group.value, 18) || selectedGroup;
  const changed = () => effectiveGroup() !== (row?.group || "") || choices.some(([key, field]) => field.checked !== Boolean(row?.[key]));
  const syncDirty = () => {
    error.hidden = true;
    const dirty = changed() || initialAlias !== form.querySelector("#alias-input").value;
    for (const control of actions.children) control.disabled = dirty;
    hint.textContent = dirty ? "有未保存的修改，请先保存或取消后再执行操作。" : description;
  };

  function renderGroupChips() {
    if (!groupChips) return;
    const groups = allKnownGroups(savedGroups, records);
    const used = usedGroups();
    const frag = document.createDocumentFragment();
    const addChip = (name, label) => {
      const wrap = document.createElement("span");
      wrap.className = "group-chip";
      const canRemove = Boolean(name && !used.has(name) && name !== selectedGroup);
      if (canRemove) wrap.classList.add("group-chip-has-remove");
      wrap.dataset.selected = String(selectedGroup === name);
      const pick = document.createElement("button");
      pick.type = "button";
      pick.className = "group-chip-select";
      pick.textContent = label;
      pick.setAttribute("aria-pressed", String(selectedGroup === name));
      pick.onclick = () => {
        selectedGroup = name;
        group.value = "";
        renderGroupChips();
        syncDirty();
      };
      wrap.append(pick);
      if (canRemove) {
        const rm = document.createElement("button");
        rm.type = "button";
        rm.className = "group-chip-remove";
        rm.textContent = "×";
        rm.title = `删除分组「${name}」`;
        rm.setAttribute("aria-label", `删除未使用分组 ${name}`);
        rm.onclick = (event) => {
          event.stopPropagation();
          savedGroups.delete(name);
          saveGroups();
          renderGroupChips();
        };
        wrap.append(rm);
      }
      frag.append(wrap);
    };
    addChip("", "无分组");
    for (const name of groups) addChip(name, name);
    groupChips.replaceChildren(frag);
  }

  function addTypedGroup() {
    const name = profileText(group.value, 18);
    if (!name) {
      group.focus();
      return;
    }
    if (!savedGroups.has(name) && savedGroups.size >= maxSavedGroups) {
      error.textContent = "最多可保存 " + maxSavedGroups + " 个分组，请先删除未使用的分组。";
      error.hidden = false;
      return;
    }
    savedGroups.add(name);
    saveGroups();
    selectedGroup = name;
    group.value = "";
    renderGroupChips();
    syncDirty();
  }

  if (groupAddBtn) {
    groupAddBtn.onclick = addTypedGroup;
  }
  group.onkeydown = (event) => {
    if (event.key === "Enter" && group.value.trim()) {
      event.preventDefault();
      addTypedGroup();
    }
  };

  const fail = message => {
    error.textContent = message;
    error.hidden = false;
    error.scrollIntoView({block:"nearest"});
    return false;
  };
  function action(label, run, localOnly = false) {
    actions.append(button(label, () => {
      const current = options.lookup();
      if (!options.offline && !current) return fail("设备已离线，请在它上线后重试。");
      if (options.offline && current) return fail("设备已上线，请从在线列表重新打开。");
      if (localOnly && ["vpn","routed"].includes(current?.link)) return fail("网络范围已变更，请重新选择局域网出口。");
      options.close();
      run(current);
    }));
  }
  if (options.offline) {
    if (options.forget) action("移除唤醒记录", options.forget);
    if (options.saved && !row?.hidden) action("移除本机记录", () => removeSaved(id));
  } else {
    const send = name => window.dispatchEvent(new CustomEvent("linzhuo:" + name, {detail:{id}}));
    if (options.admin) {
      action("检查更新", () => send("review-update"));
      action("诊断日志", () => send("device-log"));
    }
    if (options.exit && !["vpn","routed"].includes(device.link)) action("选为出口", options.exit, true);
  }
  const description = options.offline ? "移除记录不会取消配对。" : "操作权限以对方设备的授权为准。";
  details.hidden = !actions.childElementCount;
  hint.hidden = !actions.childElementCount;
  hint.textContent = description;

  renderGroupChips();
  form.oninput = () => {
    const typed = profileText(group.value, 18);
    if (groupChips && typed) {
      for (const chip of groupChips.children) chip.dataset.selected = "false";
    } else {
      renderGroupChips();
    }
    syncDirty();
  };
  return () => {
    const finalGroup = effectiveGroup();
    const clearedLegacyName = options.saved && row?.name === initialAlias && initialAlias !== form.querySelector("#alias-input").value;
    if (!editable || (!changed() && !clearedLegacyName)) return true;
    if (!canStoreProfile(records, id)) return fail("已达到 " + newProfileLimit + " 台设备的保存上限，请先清理离线记录。");
    if (finalGroup) {
      if (!savedGroups.has(finalGroup) && savedGroups.size < maxSavedGroups) savedGroups.add(finalGroup);
      saveGroups();
    }
    const current = options.lookup();
    const updated = editedProfile(row, current || device, { ...draft(), group: finalGroup },
      current ? Date.now() : last || (options.offline ? 0 : Date.now()));
    if (updated) records.set(id, updated);
    else records.delete(id);
    save();
    redrawList();
    return true;
  };
}
