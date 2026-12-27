import { normalizeMac } from "./aliases.js";

const key = "linzhuo.library.v1";
const newProfileLimit = 512;
const maxProfileBytes = 512 * 1024;
const labels = {windows:"Windows",linux:"Linux",darwin:"macOS",android:"Android",ios:"iOS",harmony:"鸿蒙"};
const records = new Map();
const liveQuality = new Map();
let toolbar, filter, groupAction, pending, notice, redrawList, showCount, saveError = "";
let deviceList, wakeSection, wakeList, saved, savedHeading, scroller;
let tabs, statuses, clear, groupBox, groupStrip, expand, reset, summary;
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

try {
  const library = parseDeviceLibrary(localStorage.getItem(key));
  readOnly = library.readOnly;
  for (const row of library.profiles) records.set(row.id, row);
} catch {
  readOnly = true;
}
if (readOnly) saveError = "无法读取设备资料，原档已保留。隐藏状态可能不完整，本次更改仅在当前窗口有效。";
function save() {
  clearTimeout(pending);
  pending = undefined;
  if (readOnly) return;
  try {
    const data = JSON.stringify([...records.values()]);
    if (!withinByteLimit(data)) throw new Error("设备资料过大");
    localStorage.setItem(key, data);
    saveError = "";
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

// The three primary totals stay stable as the user types. Group counts
// describe the selected category, including offline members.
export function libraryResults(rows, { tab = "", group = "", status = "", query = "" } = {}) {
  const totals = { all: 0, fav: 0, hidden: 0 };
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
    if (!matchesDeviceFilter(row, tab)) continue;
    if (row?.group) groups.set(row.group, (groups.get(row.group) || 0) + 1);
    if (group && row?.group !== group) continue;
    if (group && (!row.hidden || row.hiddenTogether)) actionable++;
    if (status && (status === "online") !== item.online) continue;
    if (!terms.every(word => item.search.includes(word))) continue;
    shown.push(item);
    if (item.online) online++;
  }
  return { totals, groups, shown, online, actionable };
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

function setSelection(tab = "") {
  selected = { tab, group: "", status: "" };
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
  const { totals, groups, shown, online, actionable } = result;
  const { tab, group, status } = selected;
  for (const pick of tabs) {
    pick.setAttribute("aria-pressed", String(pick.dataset.tab === tab));
    pick.querySelector("span").textContent = totals[pick.dataset.tab || "all"];
  }
  for (const pick of statuses) pick.setAttribute("aria-pressed", String(pick.dataset.status === status));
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
  reset.hidden = !filtered;
  summary.textContent = (filtered ? "匹配 " : "共 ") + shown.length + " 台 · 在线 " + online + " · 离线 " + (shown.length - online);
  const empty = !shown.length;
  let message = "";
  if (empty && (group || status || query)) message = "没有匹配的设备，可清除搜索或重置筛选。";
  else if (empty && restore) message = "暂无隐藏设备。在设备的「管理」中可隐藏单台，也可选中分组后隐藏整组。";
  else if (empty && tab === "fav") message = "暂无收藏。在设备的「管理」中点「收藏」，就能在这里快速找到它。";
  else if (empty && totals.hidden) message = "设备均已隐藏，请选择「已隐藏」查看。";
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

export function initLibrary(list, updateCount) {
  if (toolbar) return;
  showCount = updateCount;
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
      <div class="library-tabs" role="group" aria-label="设备分类">
        <button type="button" data-tab="">全部设备 <span></span></button>
        <button type="button" data-tab="fav">已收藏 <span></span></button>
        <button type="button" data-tab="hidden">已隐藏 <span></span></button>
      </div>
      <div class="library-search">
        <input type="search" maxlength="100" placeholder="搜索名称、备注、分组或 IP" aria-label="搜索设备">
        <button type="button" aria-label="清除搜索" title="清除搜索" hidden>×</button>
      </div>
    </div>
    <div class="library-groups">
      <div class="library-strip" id="library-strip" role="group" aria-label="设备分组"></div>
      <button type="button" class="library-expand" aria-controls="library-strip" aria-expanded="false">展开分组 ▾</button>
    </div>
    <div class="library-bottom">
      <div class="library-status" role="group" aria-label="连接状态">
        <button type="button" data-status="">不限</button>
        <button type="button" data-status="online">在线</button>
        <button type="button" data-status="offline">离线</button>
      </div>
      <button type="button" class="library-group-action" hidden></button>
      <span class="library-count" role="status"></span>
      <button type="button" class="library-reset" hidden>重置筛选</button>
    </div>`;
  notice = document.createElement("p");
  notice.className = "library-notice";
  notice.setAttribute("role", "status");
  list.before(toolbar, notice);
  filter = toolbar.querySelector("input");
  tabs = toolbar.querySelectorAll("[data-tab]");
  statuses = toolbar.querySelectorAll("[data-status]");
  clear = toolbar.querySelector(".library-search button");
  groupBox = toolbar.querySelector(".library-groups");
  groupStrip = toolbar.querySelector(".library-strip");
  expand = toolbar.querySelector(".library-expand");
  reset = toolbar.querySelector(".library-reset");
  summary = toolbar.querySelector(".library-count");
  groupAction = toolbar.querySelector(".library-group-action");
  for (const pick of tabs) pick.onclick = () => setSelection(pick.dataset.tab);
  for (const pick of statuses) pick.onclick = () => {
    selected.status = pick.dataset.status;
    renderResults(true);
  };
  expand.onclick = () => setExpanded(expand.getAttribute("aria-expanded") !== "true");
  clear.onclick = () => { filter.value = ""; filter.focus(); renderResults(true); };
  reset.onclick = () => setSelection();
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
  const initial = () => arrange(list, [], [], initial);
  initial();
  window.addEventListener("pagehide", () => {
    if (!readOnly && (pending !== undefined || saveError)) save();
  });
}

function saveProfile(row, redraw) {
  if (!canStoreProfile(records, row.id)) {
    notice.textContent = "已达到 " + newProfileLimit + " 台设备的保存上限，请先移除不用的记录。";
    notice.hidden = false;
    return;
  }
  if (!row.favorite && !row.pin && !row.group && !row.hidden) records.delete(row.id);
  else records.set(row.id,row);
  save();
  redraw();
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
    const item=document.createElement("li");item.className="offline-card";
    item.dataset.peerKey=row.id;
    item.dataset.mac = row.mac || "";
    const label=document.createElement("span");
    label.textContent=[row.name,row.group,row.address,"离线",row.last && new Date(row.last).toLocaleString()].filter(Boolean).join(" · ");
    item.append(label, visibilityButton(row));
    if (!row.hidden) item.append(button("移除",()=>saveProfile({id:row.id},redraw)));
    saved.append(item);
  }
  saved.hidden=!saved.children.length;
  applyLibraryFilter();
}
function visibilityButton(row) {
  const toggle = button(row.hidden ? "取消隐藏" : "隐藏", () => {
    const current = records.get(row.id) || row;
    saveProfile({ ...current, hidden: !current.hidden, hiddenTogether: false }, redrawList);
  });
  toggle.title = row.hidden ? "在本机列表重新显示" : "从本机设备列表隐藏，可在「已隐藏」中找回";
  toggle.setAttribute("aria-label", toggle.textContent + " " + row.name);
  return toggle;
}
export function wakeVisibilityButton(device, mac) {
  if (!toolbar || !/^[a-f0-9]{64}$/.test(device.id || "")) return null;
  return visibilityButton({ id: device.id, mac, name: device.displayName,
    address: device.address, last: device.lastSeen });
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
export function decorateDevice(item, label, d, options) {
  const existing=records.get(d.id);
  const row={group:"",...existing,id:d.id,name:d.displayName,mac:normalizeMac(d.mac) || existing?.mac,address:d.address,last:Date.now()};
  if (existing) Object.assign(existing,row);
  item.classList.add("library-item");
  item.dataset.peerKey=d.id;
  item.dataset.mac = row.mac || "";
  const line=document.createElement("span");
  line.className="library-meta";
  const platform = Object.prototype.hasOwnProperty.call(labels, d.os) ? labels[d.os] : "";
  const version = typeof d.appVersion === "string" ? d.appVersion.replace(/^v/i, "") : "";
  item.dataset.search = [d.name, d.displayName, d.address, row.group, platform, version,
    d.link === "vpn" ? "组网" : d.link === "routed" ? "跨网段" : ""].join(" ");
  line.textContent=[row.pin?"置顶":"",row.favorite?"★":"",row.group,platform,version?"v"+version:"",
    d.paired?"已存配对":"已发现",d.proxyPort?"代理 "+d.proxyPort:""].filter(Boolean).join(" · ");
  line.title="设备广播的信息仅供识别，管理权限以对方响应为准。";
  const quality=document.createElement("span");
  quality.className="library-meta";
  quality.dataset.deviceQuality=d.id;
  quality.textContent=options.connected ? liveQuality.get(d.id)||"已连接" : "";
  label.append(line,quality);
  const extra=document.createElement("details");
  extra.className="library-actions";
  const summary=document.createElement("summary");
  summary.textContent="管理";
  summary.setAttribute("aria-label", "管理 " + d.displayName);
  const actions=document.createElement("div");
  const field=document.createElement("input");
  field.value=row.group; field.maxLength=18;field.placeholder="分组名称";field.setAttribute("aria-label","分组名称");
  const saveAs=patch=>saveProfile({...row,...patch},options.redraw);
  const pin = button(row.pin?"取消置顶":"置顶",()=>saveAs({pin:!row.pin}));
  pin.title = "在附近设备列表中优先显示";
  const favorite = button(row.favorite?"取消收藏":"收藏",()=>saveAs({favorite:!row.favorite}));
  favorite.title = "加入「已收藏」筛选，离线时仍然保留";
  actions.append(pin, favorite, visibilityButton(row));
  if (options.admin) actions.append(
    button("检查更新",()=>window.dispatchEvent(new CustomEvent("linzhuo:review-update",{detail:{id:d.id}}))),
    button("诊断日志",()=>window.dispatchEvent(new CustomEvent("linzhuo:device-log",{detail:{id:d.id}}))));
  if (options.exit && !["vpn","routed"].includes(d.link)) actions.append(button("选为出口",options.exit));
  actions.append(field,button("保存分组",()=>saveAs({group:profileText(field.value,18), hiddenTogether: false})));
  extra.append(summary,actions);
  item.append(extra);
}
