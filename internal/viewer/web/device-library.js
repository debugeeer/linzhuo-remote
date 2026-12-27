import { normalizeMac } from "./aliases.js";

const key = "linzhuo.library.v1";
const labels = {windows:"Windows",linux:"Linux",darwin:"macOS",android:"Android",ios:"iOS",harmony:"鸿蒙"};
const records = new Map();
const liveQuality = new Map();
let toolbar, filter, group, pending, notice, saveError = "";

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
    const pin = row.pin === true, favorite = row.favorite === true;
    if (!group && !pin && !favorite) continue;
    const last = Number.isSafeInteger(row.last) && row.last > 0 && row.last <= now ? row.last : 0;
    const name = profileText(row.name, 64) || "远程电脑";
    const mac = typeof row.mac === "string" ? normalizeMac(row.mac) : "";
    const address = typeof row.address === "string" && /^[0-9.]{7,15}:\d{1,5}$/.test(row.address) ? row.address : "";
    clean.set(id, { id, name, mac, address, last, group, pin, favorite });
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
  const names = [...new Set([...records.values()].map(row=>row.group).filter(Boolean))].sort();
  const current = group.value;
  group.replaceChildren(new Option("全部设备",""),new Option("已收藏","fav"),
    ...names.map(name=>new Option(name,"g:"+name)));
  if ([...group.options].some(o=>o.value===current)) group.value=current;
}
export function applyLibraryFilter() {
  if (!toolbar) return;
  const term=filter.value.trim().toLowerCase();
  let count=0;
  // The wake list is capped independently and may be refreshed after this
  // list. Hide duplicates only when there is an actual matching wake card.
  const wakeIDs = new Set(), legacyMACs = new Set();
  const wakeVisible = document.querySelector("#offline-section")?.hidden === false;
  for (const card of document.querySelectorAll("#device-list > li, #offline-list > li, #saved-devices > li")) {
    if (card.parentElement.id === "offline-list") {
      if (!wakeVisible) continue;
      if (card.dataset.peerKey) wakeIDs.add(card.dataset.peerKey);
      else if (card.dataset.mac) legacyMACs.add(card.dataset.mac);
    }
    const row=records.get(card.dataset.peerKey);
    const text=[card.dataset.search,card.querySelector(".device-name")?.textContent,
      card.querySelector(".device-address")?.textContent,row?.name,row?.address,row?.group].join(" ").toLowerCase();
    const match=!group.value || (group.value==="fav" ? row?.favorite : row && group.value==="g:"+row.group);
    card.hidden=!match || !text.includes(term);
    if (card.parentElement.id !== "saved-devices" && !card.hidden) count++;
  }
  for (const card of document.querySelectorAll("#saved-devices > li")) {
    const row = records.get(card.dataset.peerKey);
    if (wakeIDs.has(card.dataset.peerKey) || legacyMACs.has(row?.mac)) card.hidden = true;
    if (!card.hidden) count++;
  }
  notice.textContent=saveError || (!count && (term || group.value) ? "没有匹配的设备" : "");
}
export function initLibrary(list) {
  if (toolbar) return;
  toolbar=document.createElement("div");
  toolbar.className="library-tools";
  toolbar.innerHTML='<input type="search" maxlength="100" placeholder="搜索名称、备注、分组或 IP" aria-label="搜索设备"><select aria-label="筛选设备"></select><span role="status"></span>';
  list.before(toolbar);
  filter=toolbar.querySelector("input");
  group=toolbar.querySelector("select");
  notice=toolbar.querySelector("span");
  refreshGroups();
  filter.oninput=group.onchange=applyLibraryFilter;
  const saved=document.createElement("ul");
  saved.className="device-list"; saved.id="saved-devices";
  saved.setAttribute("aria-label","已收藏的离线设备");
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
  if (!row.favorite && !row.pin && !row.group) records.delete(row.id);
  else records.set(row.id,row);
  save();refreshGroups();redraw();
}
export function arrange(list, online, _wakeEnabled, redraw) {
  if (!toolbar) return;
  const onlineIDs=new Set(online.map(dev=>dev.id));
  const ordered=[...list.children].sort((a,b)=>{
    const x=records.get(a.dataset.peerKey), y=records.get(b.dataset.peerKey);
    return Number(!!y?.pin)-Number(!!x?.pin) || Number(!!y?.favorite)-Number(!!x?.favorite);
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
    item.append(label,button("移除",()=>saveProfile({id:row.id},redraw)));
    saved.append(item);
  }
  saved.hidden=!saved.children.length;
  applyLibraryFilter();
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
  actions.append(button(row.pin?"取消置顶":"置顶",()=>saveAs({pin:!row.pin})),
    button(row.favorite?"取消收藏":"收藏",()=>saveAs({favorite:!row.favorite})));
  if (options.admin) actions.append(
    button("检查更新",()=>window.dispatchEvent(new CustomEvent("linzhuo:review-update",{detail:{id:d.id}}))),
    button("诊断日志",()=>window.dispatchEvent(new CustomEvent("linzhuo:device-log",{detail:{id:d.id}}))));
  if (options.exit && !["vpn","routed"].includes(d.link)) actions.append(button("选为出口",options.exit));
  actions.append(field,button("保存分组",()=>saveAs({group:profileText(field.value,18)})));
  extra.append(summary,actions);
  item.append(extra);
}
