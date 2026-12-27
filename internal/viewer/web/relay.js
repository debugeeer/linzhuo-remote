import { timeoutSignal } from "./compat.js";

// Packaged phone shells supply the platform after their module starts.
// Keep this optional panel independent of the remote-control startup path.
if (typeof document !== "undefined") {
  document.addEventListener("DOMContentLoaded", () => {
    const platform = document.body.dataset.platform;
    if (!["android", "ios", "harmony"].includes(platform)) return;
    void import("./mobile-relay.js").then(({ initializeMobileRelay }) => initializeMobileRelay(platform))
      .catch(() => console.warn("无法载入 Wi-Fi 代理指引"));
  }, { once: true });
}

const element = name => document.getElementById("relay-" + name);
export const validIP = text => {
  const parts = text.split(".");
  if (parts.length !== 4 || !parts.every(n => /^(0|[1-9]\d{0,2})$/.test(n) && Number(n) <= 255)) return false;
  const [first, second] = parts.map(Number);
  return first === 10 || (first === 172 && second >= 16 && second <= 31) || (first === 192 && second === 168);
};
const validPort = text => /^\d{1,5}$/.test(text) && Number(text) > 0 && Number(text) <= 65535;
export const proxyPort = value => validPort(value) && (Number(value) < 48731 || Number(value) > 48735);

// Shell input must never contain a host name, description, or port string
// supplied by discovery. Only use validated numeric addresses and ports.
export function temporaryProxyCommand(ip, port) {
  if (!validIP(ip) || !proxyPort(port)) return "";
  const proxy = "http://" + ip + ":" + Number(port);
  const bypass = "localhost,127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,.local";
  return "env http_proxy=" + proxy + " https_proxy=" + proxy + " HTTP_PROXY=" + proxy +
    " HTTPS_PROXY=" + proxy + " NO_PROXY=" + bypass + " no_proxy=" + bypass + ' "$SHELL"';
}

function show(node, text) {
  if (node.textContent !== text) node.textContent = text;
  node.hidden = !text;
}

// The advertised port belongs to remote control. It is never a proxy port.
export function hosts(devices) {
  const result = new Map();
  for (const d of devices || []) {
    const [ip, controlPort] = (d.address || "").split(":");
    if (!validIP(ip)) continue;
    const key = (d.id || "") + "@" + ip;
    const announced = proxyPort(d.proxyPort) && Number(d.proxyPort) !== Number(controlPort) ? Number(d.proxyPort) : 0;
    result.set(key, { id: d.id || "", ip, announced, label: d.name ? d.name + " · " + ip : ip });
  }
  return result;
}

export function createRelayControls(hostRequest) {
  const panel = element("settings");
  const form = element("options");
  const start = element("start");
  const stop = element("stop");
  const test = element("test");
  const verify = element("verify");
  const reclaim = element("reclaim");
  const device = element("device");
  const host = element("host");
  const port = element("port");
  const presets = element("presets").querySelectorAll("button");
  const conflict = element("conflict");
  const cancel = element("cancel");
  const confirm = element("replace");
  const temporary = element("temporary");
  const restore = element("restore");
  const machine = element("machine");
  const follow = element("follow");
  const unfollow = element("unfollow");
  const auto = element("auto");
  const env = element("env");
  const win = element("win");
  const wait = element("wait");
  const save = element("save");
  const favoriteName = element("favorite-name");
  const change = element("change");
  const back = element("back");
  let current;
  let peers = new Map();
  let pending = null;
  let visible = false;
  let busy = false;
  let polling = false;
  let revision = 0;
  let nextPoll = 0;
  let customPort = false;
  let switching = false;
  let requestedPeer = null;
  panel.hidden = false;

  function message(text, error = false) {
    element("message").dataset.error = String(error);
    show(element("message"), text);
  }

  function suggestPort() {
    const ip = host.value.trim();
    if (ip && current.config.host === ip && validPort(current.config.port)) {
      return { value: current.config.port, note: "已填入上次使用的端口。" };
    }
    const peer = peers.get(device.value);
    if (peer?.ip === ip && peer.announced) {
      return { value: peer.announced, note: "主机声明的代理端口。请先核对并检查连接。" };
    }
    if (ip && current.detectedHost === ip && validPort(current.detectedPort)) {
      return { value: current.detectedPort, note: "已从本机系统代理读取端口。" };
    }
    const hint = current.portHints?.[ip];
    if (ip && validPort(hint)) {
      return { value: hint, note: "本机正连接该端口，可能是代理端口。请先检查连接。" };
    }
    return { value: 7890, note: "7890 为常用端口，请以主机 VPN 软件显示的端口为准。" };
  }

  function target() {
    return { host: host.value.trim(), port: Number(port.value), deviceId: peers.get(device.value)?.id || "" };
  }

  function selectDevice(peer) {
    if (busy || pending) {
      message("请先完成正在进行的出口操作。", true);
      return;
    }
    requestedPeer = peer;
    visible = true;
    void refresh(true);
  }

  function choosePeer(peer) {
    const ip = (peer.address || "").split(":")[0];
    const key = (peer.id || "") + "@" + ip;
    if (!peers.has(key) || current.paused) {
      message(current.paused ? "请先断开暂停的网络出口。" : "所选设备不在当前局域网或地址已变化，请重新选择。", true);
      return;
    }
    switching = current.config.mode === "client";
    device.value = key;
    host.value = ip;
    customPort = false;
    port.value = suggestPort().value;
    controls();
    port.focus();
    message("已填入所选设备。请核对代理端口，检查连接后再切换。");
  }

  function renderFavorites(active) {
    const rows = current?.favorites || [];
    const disabled = busy || Boolean(pending);
    const same = row => active && row.host === current.config.host && row.port === current.config.port &&
      row.network === current.config.network && (row.deviceId || "") === (current.config.deviceId || "");
    const selected = rows.find(same);
    show(element("favorite-error"), current?.favoriteError || "");
    element("favorite-add").hidden = !active || switching || Boolean(pending) || current.paused ||
      !current.online || current.verification !== "ok" || Boolean(current.favoriteError);
    favoriteName.disabled = save.disabled = disabled;
    favoriteName.placeholder = selected?.name || "出口名称（可选）";
    save.textContent = selected ? "更新收藏名称" : "收藏当前出口";
    save.disabled = disabled || Boolean(selected && !favoriteName.value.trim());
    element("favorites").hidden = !rows.length || Boolean(pending);
    const list = element("list");
    const blocked = Boolean(current?.paused || current?.unsupportedReason || current?.reconnectPending);
    const stamp = JSON.stringify([rows, selected?.id, disabled, blocked, current?.endpoint]);
    if (list.dataset.rows === stamp) return;
    list.dataset.rows = stamp;
    list.replaceChildren();
    rows.forEach((row, i) => {
      const line = document.createElement("div");
      line.className = "relay-row";
      const label = document.createElement("span");
      const address = row.host + ":" + row.port;
      label.textContent = (i + 1) + ". " + (row.name ? row.name + " · " : "") + address +
        (row.unavailable ? " · " + row.unavailable : "");
      line.append(label);
      const button = (title, unavailable, callback) => {
        const node = document.createElement("button");
        node.type = "button";
        node.className = "btn-subtle btn-xs";
        node.textContent = title;
        node.setAttribute("aria-label", title + " " + (row.name || address));
        node.disabled = disabled || unavailable;
        node.addEventListener("click", callback);
        line.append(node);
      };
      button(same(row) ? "当前出口" : "切换", blocked || Boolean(row.unavailable) || current.endpoint === address, () => {
        connect({
          mode: "client", system: true, favoriteId: row.id, host: row.host, port: row.port,
          deviceId: row.deviceId || "", environment: env.checked, winHTTP: !win.disabled && win.checked, wait: wait.checked,
        });
      });
      const edit = name => void action("favorites", { action: name, id: row.id });
      button("上移", i === 0, () => edit("up"));
      button("下移", i === rows.length - 1, () => edit("down"));
      button("移除", false, () => edit("remove"));
      list.append(line);
    });
  }

  function canRestore() {
    return current?.platform === "windows" && current.config.mode === "off" &&
      current.hasProxyBackup && !current.reconnectPending;
  }

  // A disconnected user may clear only a matching LAN address explicitly
  // returned by the service. Never infer a machine target from the form.
  function machineAction() {
    if (current?.platform !== "windows" || current.reconnectPending || current.machineFollow) return null;
    const { config, endpoint, machineEndpoint, machineProxy } = current;
    const active = config.mode === "client";
    if (machineProxy === "direct" && active && current.online && !current.paused &&
        !current.canReclaim && current.verification !== "failed" && endpoint) {
      return { action: "sync", endpoint };
    }
    if (machineProxy !== "matching") return null;
    const address = machineEndpoint || (active && endpoint);
    if (!address || (active && address !== endpoint)) return null;
    return { action: "clear", endpoint: address };
  }

  function followAction(remove) {
    if (current?.platform !== "windows" || current.reconnectPending) return null;
    const { machineFollow: state, config, machineProxy } = current;
    if (state === "foreign" || !config.host || !config.port) return null;
    if (remove) return state ? { action: "unfollow", endpoint: config.host + ":" + config.port } : null;
    if (config.mode !== "client" || !current.online || current.paused || current.verification !== "ok" ||
        (state && state !== "approval") || (!state && !["direct","matching","legacy"].includes(machineProxy))) return null;
    return { action: "follow", endpoint: current.endpoint };
  }

  function maintenance(active) {
    const request = machineAction();
    const offerBackup = canRestore();
    const showMachine = current?.platform === "windows" && (active || request || current.machineFollow);
    follow.hidden = !followAction(false);
    unfollow.hidden = !followAction(true);
    follow.disabled = unfollow.disabled = busy;
    follow.textContent = current?.machineFollow === "approval" ? "授权新出口" : "联动机器级 WinHTTP";
    unfollow.textContent = current?.machineFollow === "blocked" ? "解除联动并保留现状" : "解除联动并恢复备份";
    element("maintenance").hidden = Boolean(pending) || (!showMachine && !offerBackup);
    element("maintenance-title").textContent = offerBackup
      ? (showMachine ? "代理备份与机器级 WinHTTP" : "代理备份") : "机器级 WinHTTP";
    restore.hidden = !offerBackup;
    machine.hidden = !request;
    machine.disabled = restore.disabled = busy;
    const sync = request?.action === "sync";
    machine.textContent = sync ? "同步到机器级 WinHTTP" : "移除同址机器级代理";
    const state = request ? (sync ? "当前直连，可同步到 " : "当前代理为 ") + request.endpoint + "。" :
      current?.machineProxy === "other" ? "已有其他机器级代理，邻桌不会覆盖。" :
      current?.machineProxy === "direct" ? "当前直连，出口连接正常后可同步。" : "当前无法读取机器级代理。";
    const notes = {
      active: "机器级 WinHTTP 已跟随当前出口。断开后将改为直连。",
      idle: "联动授权已保留。请在重新连接后核对全机状态。",
      pending: "等待邻桌服务同步。若长时间未生效，请检查无人值守服务。",
      approval: "此出口尚未获得全机授权，确认后可自动联动。",
      foreign: "其他账户已管理机器级代理，请联系机主。",
      blocked: "全机设置发生变化或无法核实，联动已暂停。解除时会保留外部修改。",
    };
    const legacy = current?.machineProxy === "legacy";
    const note = notes[current?.machineFollow] || (legacy ? "检测到旧代理的同址设置和绕过规则。" : state) +
      (!follow.hidden ? " 可备份并联动，断开时全机改为直连。需管理员确认。" : "") +
      (request ? " 单独修改会持续生效。" : "");
    show(element("machine-note"), showMachine ? note : "");
  }

  function controls() {
    const active = current?.config.mode === "client";
    const reconnecting = current?.reconnectPending && !pending;
    const noNetwork = !current?.networks?.length;
    const stale = device.value && !peers.has(device.value);
    const badIP = !validIP(host.value.trim());
    const reserved = Number(port.value) >= 48731 && Number(port.value) <= 48735;
    const badPort = !validPort(port.value) || reserved;
    const issue = stale ? "这台设备已离线或地址已变，请重新选择主机或手动填写地址。" :
      badIP && host.value ? "请输入局域网 IPv4 地址。" :
      reserved ? "48731–48735 是邻桌保留端口，请填写主机的代理端口。" :
      badPort ? "端口范围为 1 至 65535。" : "";
    const hint = element("hint");
    hint.dataset.error = String(Boolean(issue));
    const suggested = !customPort && current ? suggestPort() : null;
    show(hint, issue || (suggested?.value === Number(port.value) ? suggested.note : ""));
    for (const button of presets) button.setAttribute("aria-pressed", String(button.dataset.port === port.value));
    form.disabled = busy || Boolean(pending) || !current || (active && !switching);
    form.hidden = !current || (active && !switching) || Boolean(pending);
    back.hidden = !switching;
    change.hidden = !active || switching || Boolean(pending) || current.paused;
    change.disabled = busy;
    conflict.hidden = !pending;
    temporary.hidden = !pending?.adoption;
    show(element("reconnecting"), reconnecting ?
      "正在等待重连上次的代理。取消后，下次手动连接才会重新启用自动重连。" : "");
    const showActive = active && !pending;
    element("active").hidden = !showActive;
    verify.hidden = !showActive || current.paused || current.suspended;
    element("verify-note").hidden = verify.hidden;
    reclaim.hidden = !showActive || !current.canReclaim;
    verify.disabled = reclaim.disabled = busy;
    stop.hidden = Boolean(pending) || (!active && !current?.error && !reconnecting);
    show(element("no-network"), noNetwork && current ? current.networkReason || "暂未识别到可用局域网。" : "");
    test.disabled = Boolean(noNetwork || stale || badIP || badPort);
    start.disabled = test.disabled || Boolean(current?.unsupportedReason) ||
      (active && current.endpoint === host.value.trim() + ":" + Number(port.value));
    const command = current && !pending && current.platform !== "windows" && !test.disabled &&
      (!active || switching || (current.online && !current.paused))
      ? temporaryProxyCommand(host.value.trim(), port.value) : "";
    element("terminal").hidden = !command;
    if (element("command").value !== command) element("command").value = command;
    renderFavorites(active);
    stop.disabled = busy;
    element("refresh").disabled = busy;
    maintenance(active);
    element("auto-note").hidden = !auto.checked;
    const scopes = [env.checked && "环境变量", !win.disabled && win.checked && "当前用户 WinHTTP"].filter(Boolean);
    element("advanced").querySelector("summary").textContent = scopes.length
      ? "高级设置 · 同步" + scopes.join("、") : "高级设置";
    show(element("scope"), env.checked ? (current?.platform === "linux"
      ? "写入 environment.d，供读取此配置的用户服务使用，可能需要重新登录。已打开的终端不受影响。"
      : "合并 NO_PROXY，保留已有例外。已打开的终端可能需要重新启动。") : "");
    show(element("fallback"), wait.checked ? "代理离线时请求可能失败。" :
      "离线时恢复原设置，流量可能直连。代理恢复后自动重连。");
  }

  // Keep the exact selection across discovery refreshes, even for devices with multiple addresses.
  function updateHosts(selected) {
    peers = hosts(current.devices);
    const rows = [...peers].map(([key, peer]) => [key, peer.label]);
    if (selected && !peers.has(selected)) rows.push([selected, "上次选择的主机不可用"]);
    const stamp = JSON.stringify(rows);
    if (device.dataset.rows !== stamp) {
      const placeholder = peers.size ? "选择主机或手动输入 IP" : "未发现主机，可手动输入 IP";
      device.replaceChildren(new Option(placeholder, ""), ...rows.map(([key, label]) => new Option(label, key)));
      device.dataset.rows = stamp;
    }
    if (device.value !== selected) device.value = selected;
  }

  function renderVerification(data) {
    const result = element("verification");
    const failed = data.verification === "failed";
    const passed = data.verification === "ok" && data.online && !data.paused && !data.canReclaim;
    const when = data.verifiedAt > 0 ? new Date(data.verifiedAt).toLocaleString() + " · " : "";
    result.dataset.error = String(failed);
    show(result, failed ? when + (data.verificationError || "出口验证失败，请检查系统代理。") :
      passed ? when + "系统代理与 HTTPS 验证通过" + (data.latencyMs ? " · " + data.latencyMs + " ms" : "") : "");
    const time = data.portCheckedAt ? new Date(data.portCheckedAt).toLocaleTimeString() : "";
    const health = data.suspended ? "已恢复原代理，等待 HTTPS 验证通过。" :
      data.portFailures ? "连续 " + data.portFailures + " 次端口检查失败。" :
      data.online ? "代理端口可达。定期检查仅连接主机端口。" : "";
    show(element("health"), health && !data.paused ? time + " · " + health : "");
  }

  function confirmationChanged(active) {
    if (pending.path === "restore-backup") return !canRestore();
    const { payload } = pending;
    if (pending.path === "machine") {
      const request = ["follow","unfollow"].includes(payload.action) ? followAction(payload.action === "unfollow") : machineAction();
      return request?.action !== payload.action || request.endpoint !== payload.endpoint;
    }
    if (payload.replace) {
      if (!active || current.paused || current.endpoint !== payload.replace) return true;
    } else if (active && !current.canReclaim) return true;
    if (payload.favoriteId && !current.favorites?.some(row => row.id === payload.favoriteId && !row.unavailable)) return true;
    return payload.deviceId && [...peers.values()].some(peer =>
      (peer.id === payload.deviceId) !== (peer.ip === payload.host));
  }

  function render(data) {
    if (!["off", "client"].includes(data?.config?.mode)) throw new Error("无法确认网络出口状态，请检查邻桌版本。");
    const { config, platform, online, endpoint } = data;
    const active = config.mode === "client";
    const changed = current?.endpoint !== data.endpoint || current?.config.mode !== config.mode;
    if (changed || data.paused) {
      switching = false;
      favoriteName.value = "";
    }
    const reset = !current || changed || (active && !switching);
    const windows = platform === "windows";
    current = data;
    let selection = device.value;
    if (reset) {
      host.value = config.host || data.detectedHost || "";
      selection = config.deviceId && config.host ? config.deviceId + "@" + config.host : "";
      customPort = false;
      port.value = suggestPort().value;
      win.checked = windows && Boolean(config.winHTTP);
      auto.checked = Boolean(config.autoReconnect);
      env.checked = platform !== "darwin" && Boolean(config.environment);
      wait.checked = Boolean(config.wait);
    }
    updateHosts(selection);
    if (requestedPeer) {
      const request = requestedPeer;
      requestedPeer = null;
      choosePeer(request);
    }
    // Reclaim first releases the previous settings. A confirmation then
    // belongs to the requested address, not to the preferences returned by /status.
    if (pending && confirmationChanged(active)) {
      pending = null;
      message("代理状态已变化，请重新核对。", true);
    }
    element("env-row").hidden = platform !== "windows" && platform !== "linux";
    element("win-row").hidden = !windows;
    element("auto-row").hidden = false;
    show(element("desktop"), data.desktopScope || "");
    show(element("unsupported"), data.unsupportedReason || "");
    win.disabled = !windows || data.winHTTPAvailable !== true;
    const reason = data.winHTTPReason || "当前系统不支持用户级 WinHTTP 同步。";
    show(element("win-note"), !windows ? "" : win.disabled ?
      reason + " 连接后可单独授权机器级联动。" : "仅影响当前用户。连接后可单独授权机器级联动。");
    const badge = element("state");
    const warning = data.paused || data.canReclaim || data.verification === "failed" || (online && data.portFailures > 0);
    badge.dataset.tone = data.error || (active && (!online || warning)) ? "warn" : active ? "ok" : "";
    show(badge, data.paused ? "已暂停" : data.reconnectPending ? "等待重连" : !active ? (data.error ? "需检查" : "未切换") :
      warning ? "需检查" : online ? "已接入" : "代理离线");
    show(element("error"), pending ? "" : data.error || "");
    show(element("apps"), data.proxyApps?.length ?
      "本机代理端口由 " + data.proxyApps.join("、") + " 监听。邻桌不会关闭这些程序。" : "");
    element("refresh").hidden = true;
    const existing = data.proxySource === "existing";
    const adopted = data.proxySource === "adopted";
    stop.textContent = data.reconnectPending ? "取消自动重连" : !active ? "重试还原" :
      existing || data.canReclaim ? "断开" : adopted ? "断开并移除同址代理" : "断开并恢复原设置";
    if (active) {
      const peer = peers.get(config.deviceId + "@" + config.host);
      show(element("peer"), peer ? peer.label + ":" + config.port : endpoint || config.host + ":" + config.port);
      const policy = config.wait ? "代理离线时等待重连。" : "代理离线时恢复原设置，流量可能直连。";
      const source = existing ? "已沿用原有系统代理，断开后保留原设置。" :
        adopted ? "已备份并接管同址代理，断开后移除该代理，保留原有例外。" :
        data.proxySource === "managed" ? "邻桌已设置系统代理。" + policy : "";
      const review = platform === "darwin"
        ? "请核对 macOS 当前网络的代理设置。要保留你修改的项目，请选择“断开”。要再次使用所选出口，请重新接管。"
        : "重新接管前，建议先暂停其他程序的自动设置代理功能。";
      show(element("policy"), data.canReclaim ? review :
        data.paused || (!online && !adopted) ? "" : source);
      const enabled = [
        config.environment && "代理环境变量",
        config.winHTTP && "当前用户 WinHTTP",
        config.autoReconnect && "登录后自动重连",
        data.machineFollow === "active" && "机器级 WinHTTP 联动",
      ].filter(Boolean);
      show(element("enabled"), !data.paused && online && enabled.length ? "已启用 " + enabled.join("、") : "");
      renderVerification(data);
    } else {
      show(element("verification"), "");
    }
    controls();
  }

  async function refresh(force = false) {
    if (!visible || polling || busy || (!force && Date.now() < nextPoll)) return;
    const version = revision;
    polling = true;
    try {
      const data = await hostRequest("relay/status", null, timeoutSignal(6000));
      if (version === revision) render(data);
    } catch (error) {
      if (version !== revision) return;
      pending = null;
      conflict.hidden = true;
      show(element("apps"), "");
      show(element("verification"), "");
      show(element("health"), "");
      show(element("policy"), "");
      show(element("enabled"), "");
      show(element("reconnecting"), "");
      element("maintenance").hidden = true;
      element("favorites").hidden = element("favorite-add").hidden = element("terminal").hidden = true;
      change.disabled = true;
      verify.disabled = reclaim.disabled = true;
      show(element("error"), error.message || "读取网络出口状态失败。");
      show(element("state"), "状态未知");
      element("state").dataset.tone = "warn";
      form.disabled = true;
      element("refresh").hidden = false;
    } finally {
      polling = false;
      nextPoll = Date.now() + 1500;
    }
  }

  function ask(path, payload, text, label, adoption = false) {
    pending = { path, payload, adoption };
    confirm.textContent = label;
    show(element("conflict-text"), text);
    show(element("error"), "");
    message("");
    controls();
    cancel.focus();
  }

  async function action(path, payload) {
    if (busy) return;
    pending = null;
    busy = true;
    revision++;
    controls();
    const probing = path === "test";
    const keepSettings = current?.proxySource === "existing" || current?.canReclaim;
    const adopted = current?.proxySource === "adopted";
    const reconnecting = current?.reconnectPending;
    if (!probing) show(element("verification"), "");
    const progress = {
      test: "正在检查代理连接…",
      verify: "正在核对系统代理并验证 HTTPS…",
      favorites: "正在保存收藏…",
      config: payload.mode === "off" ? "正在断开…" : "正在验证并切换代理…",
      machine: "请在系统提示中确认管理员权限…",
      "restore-backup": "正在恢复接管前的配置…",
    };
    message(progress[path]);
    try {
      const timeout = path === "machine" || path === "config" ? 120000 : probing ? 15000 : 60000;
      const result = await hostRequest("relay/" + path, payload, timeoutSignal(timeout));
      if (probing) {
        message(result.endpoint + " 已通过 HTTPS 验证，用时 " + result.latencyMs + " ms。系统代理未更改。");
      } else {
        render(result);
        if (path === "favorites") {
          favoriteName.value = "";
          message(payload.action === "remove" ? "已移除收藏，当前连接和重连授权不变。" : "已更新出口收藏。");
        } else if (path === "machine" && ["follow","unfollow"].includes(payload.action)) {
          message(payload.action === "unfollow" ? "已解除全机联动，请核对机器级代理。" :
            result.machineFollow === "active" ? "已备份并接管机器级 WinHTTP。" : "请核对机器级联动状态。");
        } else if (path === "machine") {
          const synced = payload.action === "sync";
          const matched = synced ? (result.machineProxy === "matching" &&
            (result.machineEndpoint || result.endpoint) === payload.endpoint) : result.machineProxy === "direct";
          message(matched ? (synced ? "已同步机器级 WinHTTP。" : "已移除同址机器级代理。") :
            "未确认机器级 WinHTTP 变更，请核对当前状态。", !matched);
        } else if (path === "restore-backup") {
          message(result.error ? "" : "已恢复接管前的配置。");
        } else {
          message(result.error || payload.mode !== "off" ? "" : reconnecting ? "已取消自动重连。" :
            keepSettings ? "已断开，保留现有系统代理设置。" :
            adopted ? "已移除接管的同址代理，保留原有例外。" : "已恢复原设置。");
        }
      }
    } catch (error) {
      if (payload.mode === "client" && error.confirmation && visible) {
        const { reclaim: _reclaim, replace: _previous, ...request } = payload;
        const adoption = error.adoption === true && request.adopt === true;
        const address = payload.host + ":" + payload.port;
        const note = adoption ? " 备份并接管 " + address +
          " 后，断开会移除同址代理，保留原有例外。仅临时使用会在断开时保留原代理。" :
          " 确认切换到 " + address + "？";
        ask("config", { ...request, confirmation: error.confirmation }, error.message + note,
          adoption ? "备份并接管" : "临时替换并切换", adoption);
      } else {
        message(error.message || "操作失败，请刷新后重试。", true);
      }
    } finally {
      busy = false;
      controls();
      nextPoll = 0;
      if (!probing) void refresh(true);
    }
  }

  form.addEventListener("input", event => {
    if (event.target === device) {
      const peer = peers.get(device.value);
      if (peer) {
        host.value = peer.ip;
        customPort = false;
        port.value = suggestPort().value;
      } else {
        host.focus();
      }
    } else if (event.target === host) {
      device.value = "";
      if (!customPort) port.value = suggestPort().value;
    } else if (event.target === port) {
      customPort = true;
    }
    message("");
    controls();
  });
  for (const button of presets) {
    button.addEventListener("click", () => {
      port.value = button.dataset.port;
      customPort = true;
      message("");
      controls();
    });
  }
  function connect(config) {
    if (current.platform === "windows") config.adopt = true;
    config.autoReconnect = auto.checked;
    if (!config.reclaim && current.config.mode === "client") {
      config.replace = current.endpoint;
      const address = config.host + ":" + config.port;
      ask("config", config, "确认从 " + current.endpoint + " 切换至 " + address +
        "？先验证新出口，再断开当前连接。切换期间可能短暂使用原代理或直连。" +
        (config.autoReconnect ? "下次启动将尝试重连新出口。" : ""), "确认切换");
      return;
    }
    void action("config", config);
  }
  start.addEventListener("click", () => connect({
    mode: "client", ...target(), system: true, environment: env.checked, winHTTP: !win.disabled && win.checked, wait: wait.checked,
  }));
  save.addEventListener("click", () => void action("favorites", {
    action: "add", endpoint: current.endpoint, name: favoriteName.value.trim(),
  }));
  favoriteName.addEventListener("input", controls);
  change.addEventListener("click", () => {
    switching = true;
    message("");
    controls();
    device.focus();
  });
  back.addEventListener("click", () => {
    switching = false;
    message("");
    render(current);
    change.focus();
  });
  element("copy").addEventListener("click", async () => {
    const command = element("command");
    try {
      await navigator.clipboard.writeText(command.value);
      message("已复制临时代理命令。");
    } catch {
      command.focus();
      command.select();
      message("已选中命令，请手动复制。");
    }
  });
  test.addEventListener("click", () => void action("test", target()));
  verify.addEventListener("click", () => void action("verify", {}));
  reclaim.addEventListener("click", () => {
    if (!current?.canReclaim || current.config.mode !== "client") return;
    const { network, confirmation, ...config } = current.config;
    connect({ ...config, reclaim: true });
  });
  stop.addEventListener("click", () => void action("config", { mode: "off" }));
  restore.addEventListener("click", () => {
    if (!busy && canRestore()) ask("restore-backup", {},
      "确认恢复接管前的代理配置？如果配置已经变化，邻桌会停止恢复。", "确认恢复");
  });
  function confirmFollow(remove) {
    const request = followAction(remove);
    if (!request) return;
    ask("machine", request, remove ?
      "解除全部全机联动授权？恢复首次备份，外部更改会保留。" :
      "授权邻桌服务跟随 " + request.endpoint + "？影响所有用户和系统服务。断开时全机改为直连，重连该地址无需再次授权。",
      remove ? "确认解除" : "备份并联动");
  }
  follow.addEventListener("click", () => confirmFollow(false));
  unfollow.addEventListener("click", () => confirmFollow(true));
  machine.addEventListener("click", () => {
    const request = machineAction();
    if (busy || !request) return;
    const sync = request.action === "sync";
    const note = sync ? "将机器级 WinHTTP 代理设为 " + request.endpoint : "移除机器级 WinHTTP 代理 " + request.endpoint + " 并改为直连";
    ask("machine", request, "确认" + note + "？需要管理员确认，影响所有用户和服务。断开个人代理不会撤销这项更改。",
      sync ? "确认同步" : "确认移除");
  });
  cancel.addEventListener("click", () => {
    const origin = pending?.path;
    pending = null;
    controls();
    message("已取消，保留当前设置。");
    (origin === "machine" ? machine : origin === "restore-backup" ? restore : start).focus();
  });
  temporary.addEventListener("click", () => {
    if (!pending?.adoption) return;
    // Choosing temporary use is a fresh request, never consent to a
    // different conflict that may exist in the other proxy settings.
    const { adopt, confirmation, ...config } = pending.payload;
    void action("config", config);
  });
  confirm.addEventListener("click", () => {
    if (pending && !confirmationChanged(current.config.mode === "client")) void action(pending.path, pending.payload);
  });
  element("refresh").addEventListener("click", () => void refresh(true));
  function setVisible(value) {
    visible = value && (!panel.matches("details") || panel.open);
    if (visible) void refresh(true);
    else {
      requestedPeer = null;
      switching = false;
      pending = null;
      controls();
    }
  }
  if (panel.matches("details")) panel.addEventListener("toggle", () => setVisible(panel.open));
  return { refresh, setVisible, selectDevice };
}
