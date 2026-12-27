// Only the original pin may complete a pending update. An unreachable peer
// is never evidence that a request reached its destination.
export function validPeerID(id) {
  return typeof id === "string" && /^[0-9a-f]{64}$/.test(id);
}

export function describeRuntime(status) {
  if (!status) return "";
  const parts = [];
  if (status.desktopVersion) parts.push("桌面 v" + status.desktopVersion);
  else if (status.serviceInstalled) parts.push("桌面版本待核实");
  else if (status.currentVersion) parts.push("v" + status.currentVersion);
  if (status.serviceInstalled) parts.push(status.serviceVersion ? "服务 v" + status.serviceVersion : "服务版本待核实");
  if (status.hostState === "waiting") parts.push("已开启被控");
  if (status.hostState === "connected") parts.push("被控中");
  if (status.channel === "beta") parts.push("Beta");
  return parts.join(" · ");
}

export function reviewPeer(peer) {
  const st = peer.status;
  const base = { id: peer.id, name: peer.name || peer.id?.slice(0, 8), address: peer.address, status: st };
  if (peer.error || !st || !validPeerID(peer.id)) {
    return { ...base, tone: "error", stateText: peer.error || "设备信息无效" };
  }
  const states = {
    idle: "可检查更新", current: "上次检查已是最新", available: "可更新", ready: "已下载",
    error: "上次检查失败，可重试", unconfigured: "不支持自动更新", installing: "正在安装",
    checking: "正在检查", downloading: "正在下载", connecting: "正在连接", verifying: "正在校验",
  };
  const selectable = ["idle", "current", "available", "ready", "error"].includes(st.state);
  const label = (states[st.state] || "状态未知") + (st.version ? " v" + st.version : "");
  return { ...base, selectable, stateText: [describeRuntime(st), label].filter(Boolean).join(" · ") };
}

const lifetime = 180000;
export function beginUpdate(peer, now = Date.now()) {
  const st = peer.status;
  return {
    id: peer.id, name: peer.name, address: peer.address,
    previous: st.currentVersion, instance: st.instanceId, service: !!st.serviceInstalled,
    target: ["ready", "available"].includes(st.state) ? st.version : undefined,
    serviceMode: !!st.serviceMode, expires: now + lifetime, stateText: "正在发送更新请求…",
  };
}

// Persist only the receipt, never a pairing link, a token, or a command to
// reissue the POST. A controller restart resumes read-only polling.
export function savedReceipts(entries) {
  return entries.filter(e => !e.done).map(({ id, previous, instance, service, serviceMode, target, expires, accepted }) =>
    ({ id, previous, instance, service, serviceMode, target, expires, accepted }));
}

export function restoreReceipts(raw, now = Date.now()) {
  let entries;
  try { entries = JSON.parse(raw); } catch { return []; }
  if (!Array.isArray(entries) || entries.length > 64) return [];
  return entries.filter(e => e && validPeerID(e.id) && Number.isFinite(e.expires) && e.expires > now && e.expires <= now + lifetime)
    .map(e => ({ ...e, name: e.id.slice(0, 8), stateText: "正在回查原设备…", done: false }));
}

export function checkReceipt(entry, peer, now = Date.now()) {
  if (entry.done) return entry;
  const st = peer?.status;
  const name = peer?.name || entry.name;
  const address = peer?.address || entry.address;
  const next = { ...entry, name, address };
  const result = (stateText, tone = "", done = false) => ({ ...next, stateText, tone, done });
  if (now >= entry.expires) {
    const reason = entry.stateText?.includes("等待") ? " · " + entry.stateText : "";
    return result("核验超时，未确认更新结果" + reason, "warn", true);
  }
  if (peer && entry.id !== peer.id) return result("设备身份不符，请核对配对信息", "error", true);
  if (peer?.error && !["offline", "unreachable"].includes(peer.errorCode)) {
    return result(peer.error, "error", true);
  }
  if (!st || peer?.error) {
    return result(entry.accepted ? "设备暂不可达，等待回查" : "未收到请求回执，正在核实", "warn");
  }
  if (st.state === "unconfigured" || st.state === "error" || (st.message && ["ready", "available"].includes(st.state))) {
    return result(st.message || "此设备不支持自动更新", "error", true);
  }
  const runtime = describeRuntime(st);
  const changed = !!st.currentVersion && !!entry.previous && st.currentVersion !== entry.previous;
  const restarted = !!st.instanceId && !!entry.instance && st.instanceId !== entry.instance;
  if (changed || restarted) {
    if (entry.target && st.currentVersion !== entry.target) return result(runtime + " · 尚未达到目标版本", "warn");
    if (!entry.target || !entry.accepted) return result(runtime + " · 缺少目标版本或回执，请核对", "warn", true);
    if (entry.instance && !restarted) return result(runtime + " · 等待重启", "warn");
    if (!["waiting", "connected"].includes(st.hostState)) return result(runtime + " · 被控状态待核实", "warn");
    if (st.desktopVersion !== entry.target) return result(runtime + " · 等待桌面版本确认", "warn");
    if ((entry.service || st.serviceInstalled) && st.serviceVersion !== entry.target) {
      return result(runtime + " · 等待服务版本确认", "warn");
    }
    if (entry.serviceMode && !st.serviceMode) return result(runtime + " · 等待无人值守服务", "warn");
    return result("已核验 · " + runtime, "ok", true);
  }
  if (st.state === "current" && entry.accepted && !entry.target) {
    return result("无需升级 · " + runtime, "ok", true);
  }
  if (st.version && ["available", "ready", "installing", "downloading", "verifying", "connecting"].includes(st.state)) {
    if (next.target && next.target !== st.version) return result("更新目标版本发生变化，请核对", "warn", true);
    next.target = st.version;
  }
  const version = next.target ? " v" + next.target : "";
  switch (st.state) {
    case "checking": return result("正在检查更新…");
    case "connecting": return result("正在连接下载" + version);
    case "downloading": {
      const pct = st.totalBytes > 0 ? " · " + Math.floor(100 * st.receivedBytes / st.totalBytes) + "%" : "";
      return result("正在下载" + version + pct);
    }
    case "verifying": return result("正在校验签名" + version);
    case "ready": return result("已下载" + version + "，等待安装");
    case "installing": return result("正在安装" + version + "，等待重启核验");
    default: return result(runtime + " · 等待更新回执", "warn");
  }
}
