import { normalizeMac } from "./aliases.js";

const key = "linzhuo.library.v1";
const labels = {windows:"Windows",linux:"Linux",darwin:"macOS",android:"Android",ios:"iOS",harmony:"鸿蒙"};
const records = new Map();
const liveQuality = new Map();
let toolbar, filter, group, groupAction, pending, notice, redrawList, showCount, saveError = "";

function profileText(value, limit) {
  if (typeof value !== "string") return "";
  return Array.from(value.replace(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/g, "").trim())
    .slice(0, limit).join("");
}

// Keep only display preferences. Cached fields never establish pairing or
// grant access to logs, updates, remote control or the system proxy.
export function readDeviceProfiles(raw, now = Date.now()) {
  if (typeof raw !== "string" || raw.length > 256 * 1024) return [];
  let rows;
  try { rows = JSON.parse(raw); } catch { return []; }
  if (!Array.isArray(rows)) return [];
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
    if (clean.size === 128) break;
  }
  return [...clean.values()];
}

try {
  for (const row of readDeviceProfiles(localStorage.getItem(key))) records.set(row.id, row);
} catch {}
function save() {
  clearTimeout(pending);
  pending = undefined;
  try {
    localStorage.setItem(key,JSON.stringify([...records.values()]));
    saveError = "";
  } catch {
    saveError = "本机无法保存设备资料。";
    if (notice) notice.textContent = saveError;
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
function refreshGroups() {
  const rows = [...records.values()];
  const names = [...new Set(rows.filter(row => !row.hidden).map(row=>row.group).filter(Boolean))].sort();
  const hidden = rows.filter(row => row.hidden).length;
  const hiddenGroups = [...new Set(rows.filter(row => row.hiddenTogether && row.hidden).map(row => row.group).filter(Boolean))].sort();
  const current = group.value;
  group.replaceChildren(new Option("全部设备",""),new Option("已收藏","fav"),new Option(hidden ? "已隐藏 ("+hidden+")" : "已隐藏","hidden"),
    ...names.map(name=>new Option(name,"g:"+name)),
    ...hiddenGroups.map(name=>new Option("已隐藏 · "+name,"h:"+name)));
  if ((current !== "hidden" || hidden) && [...group.options].some(o=>o.value===current)) group.value=current;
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
export function applyLibraryFilter() {
  if (!toolbar) return;
  const term=filter.value.trim().toLowerCase();
  const restore = group.value.startsWith("h:");
  groupAction.hidden = !restore && !group.value.startsWith("g:");
  groupAction.textContent = restore ? "恢复整组" : "隐藏整组";
  groupAction.title = restore ? "仅恢复整组隐藏的设备" : "隐藏该组当前的所有设备，包括离线设备和搜索未匹配的设备";
  let onlineCount = 0, wakeCount = 0, savedCount = 0, hiddenOnline = false;
  // The wake list is capped independently and may be refreshed after this
  // list. Hide duplicates only when there is an actual matching wake card.
  const wakeIDs = new Set(), legacyMACs = new Set();
  const wakeSection = document.querySelector("#offline-section");
  const wakeVisible = wakeSection?.hidden === false;
  for (const card of document.querySelectorAll("#device-list > li, #offline-list > li, #saved-devices > li")) {
    const wake = card.parentElement.id === "offline-list";
    const row = wake ? wakeProfile(records, card.dataset.peerKey, card.dataset.mac) : records.get(card.dataset.peerKey);
    if (card.parentElement.id === "device-list" && row?.hidden) hiddenOnline = true;
    const text=[card.dataset.search,card.querySelector(".device-name")?.textContent,
      card.querySelector(".device-address")?.textContent,row?.name,row?.address,row?.group].join(" ").toLowerCase();
    // In the hidden view an offline device is represented by its saved card
    // with an explicit restore action, never by its wake button.
    card.hidden = (wake && (!wakeVisible || row?.hidden)) ||
      !matchesDeviceFilter(row, group.value) || !text.includes(term);
    if (card.hidden) continue;
    if (wake) {
      wakeCount++;
      if (card.dataset.peerKey) wakeIDs.add(card.dataset.peerKey);
      else if (card.dataset.mac) legacyMACs.add(card.dataset.mac);
    } else if (card.parentElement.id === "device-list") onlineCount++;
  }
  for (const card of document.querySelectorAll("#saved-devices > li")) {
    const row = records.get(card.dataset.peerKey);
    if (wakeIDs.has(card.dataset.peerKey) || legacyMACs.has(row?.mac)) card.hidden = true;
    if (!card.hidden) savedCount++;
  }
  wakeSection?.classList.toggle("library-empty", !wakeCount);
  document.querySelector("#saved-devices").hidden = !savedCount;
  const filtered = Boolean(term || group.value);
  showCount(onlineCount, filtered || hiddenOnline);
  const empty = !onlineCount && !savedCount && !wakeCount;
  notice.textContent = saveError || (empty && filtered ? "没有匹配的设备" :
    !filtered && !onlineCount && hiddenOnline ? "附近设备均已隐藏，可在「已隐藏」中找回。" :
    group.value === "hidden" ? "仅在本机列表隐藏，不更改配对或连接权限。" : "");
}
export function initLibrary(list, updateCount) {
  if (toolbar) return;
  showCount = updateCount;
  toolbar=document.createElement("div");
  toolbar.className="library-tools";
  toolbar.innerHTML='<input type="search" maxlength="100" placeholder="搜索名称、备注、分组或 IP" aria-label="搜索设备"><select aria-label="筛选设备"></select><span role="status"></span>';
  list.before(toolbar);
  filter=toolbar.querySelector("input");
  group=toolbar.querySelector("select");
  notice=toolbar.querySelector("span");
  groupAction = button("隐藏整组", () => {
    const selection = group.value;
    changeGroupVisibility(records, selection);
    save();
    refreshGroups();
    filter.value = "";
    if (selection.startsWith("h:")) group.value = "g:" + selection.slice(2);
    redrawList();
  });
  notice.before(groupAction);
  refreshGroups();
  filter.oninput = applyLibraryFilter;
  group.onchange = () => {
    if (group.value === "hidden" || group.value.startsWith("h:")) filter.value = "";
    applyLibraryFilter();
  };
  const saved=document.createElement("ul");
  saved.className="device-list"; saved.id="saved-devices";
  saved.setAttribute("aria-label","已保存的离线设备");
  list.after(saved);
  // The first status can contain zero peers, in which case the host skips
  // rebuilding the unchanged online list.
  const initial = () => arrange(list, [], false, initial);
  initial();
  // Do not overwrite unreadable or newer cached data on a read-only visit.
  window.addEventListener("pagehide", () => {
    if (pending !== undefined || saveError) save();
  });
}
function saveProfile(row, redraw) {
  if (!records.has(row.id) && records.size>=128) {
    notice.textContent="已保存 128 台设备，请先移除不用的记录。"; return;
  }
  if (!row.favorite && !row.pin && !row.group && !row.hidden) records.delete(row.id);
  else records.set(row.id,row);
  save();refreshGroups();redraw();
}
export function arrange(list, online, _wakeEnabled, redraw) {
  if (!toolbar) return;
  redrawList = redraw;
  const onlineIDs=new Set(online.map(dev=>dev.id));
  const ordered=[...list.children].sort((a,b)=>{
    const x=records.get(a.dataset.peerKey), y=records.get(b.dataset.peerKey);
    return Number(!!y?.pin)-Number(!!x?.pin);
  });
  if (ordered.some((item,i)=>list.children[i]!==item)) list.append(...ordered);
  const saved=document.querySelector("#saved-devices");
  saved.replaceChildren();
  for (const row of records.values()) {
    if (onlineIDs.has(row.id)) continue;
    const item=document.createElement("li");item.className="offline-card";
    item.dataset.peerKey=row.id;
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
  let changed=false;
  for (const d of list) {
    const row=records.get(d.id);
    if (row && Date.now()-row.last>30000) {row.last=Date.now();changed=true;}
  }
  if (changed) {clearTimeout(pending);pending=setTimeout(save,500);}
}
export function decorateDevice(item, label, d, options) {
  const existing=records.get(d.id);
  const row={group:"",...existing,id:d.id,name:d.displayName,mac:d.mac,address:d.address,last:Date.now()};
  if (existing) Object.assign(existing,row);
  item.classList.add("library-item");
  item.dataset.peerKey=d.id;
  item.dataset.search=[d.name,d.displayName,d.address,row.group].join(" ");
  const line=document.createElement("span");
  line.className="library-meta";
  const platform = Object.prototype.hasOwnProperty.call(labels, d.os) ? labels[d.os] : "";
  const version = typeof d.appVersion === "string" ? d.appVersion.replace(/^v/i, "") : "";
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
