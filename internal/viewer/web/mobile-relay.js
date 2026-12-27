import { hosts, proxyPort, validIP } from "./relay.js";
import { timeoutSignal } from "./compat.js";

const guide = {
  ios: "在「设置 → 无线局域网」点当前网络旁的信息按钮，选择「配置代理 → 手动」，填写服务器与端口后保存。",
  harmony: "在系统 WLAN 设置中打开当前网络详情。如有代理选项，选择手动并填写主机与端口。",
  android: "在 Wi-Fi 设置中编辑当前网络，展开高级选项，选择「代理 → 手动」，填写主机名和端口。各机型入口可能不同。",
};

export function proxyDescription(status, ip, port) {
  if (!status) return "";
  if (status.state === "manual") {
    const address = status.host + ":" + status.port;
    const match = validIP(ip) && proxyPort(port)
      ? (status.host === ip && status.port === Number(port) ? "，与所填地址一致" : "，与所填地址不同") : "";
    return "系统默认代理为 " + address + match + "。";
  }
  return {
    direct: "当前未检测到系统默认代理。",
    pac: "系统已启用自动代理脚本。请先记下原设置。",
    other: "系统正在使用其他代理。请先记下原设置。",
    unavailable: "无法确认当前 Wi-Fi。请检查网络连接及本机 VPN 状态。",
  }[status.state] || "暂时无法读取系统代理。";
}

async function copyText(text) {
  if (window.linzhuoPhoneHost?.ui?.writeClipboard?.(text)) return;
  if (typeof window.linzhuoHarmony?.copyText === "function") {
    window.linzhuoHarmony.copyText(text);
    return;
  }
  await navigator.clipboard.writeText(text);
}

async function request(path, payload) {
  const headers = {};
  if (path === "/api/host/status" && document.body.dataset.platform === "harmony" && location.hostname === "127.0.0.1") {
    const token = new URLSearchParams(location.hash.slice(1)).get("harmony");
    if (token) headers["X-LanRemote-Desktop"] = token;
  }
  const response = await fetch(path, {
    method: payload ? "POST" : "GET", headers, body: payload ? JSON.stringify(payload) : undefined,
    signal: timeoutSignal(payload ? 22000 : 6000),
  });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error || "读取网络信息失败，请重试。");
  return result;
}

export function initializeMobileRelay(platform) {
  const container = document.getElementById("cli-manual-host");
  if (!container || !guide[platform] || document.getElementById("mobile-relay")) return;
  const native = platform === "android" && window.linzhuoPhoneHost?.wifiProxy === true;
  const panel = document.createElement("details");
  panel.id = "mobile-relay";
  panel.className = "settings-block";
  panel.innerHTML = `
    <summary>网络出口 · Wi-Fi 代理</summary>
    <p class="section-desc">选择可信的代理主机，或输入同一 Wi-Fi 内的 IPv4 地址和 HTTP 或混合代理端口。主机需允许局域网连接。</p>
    <p class="section-desc" data-part="system" role="status"></p>
    <label class="relay-field">附近主机<select data-part="devices"><option value="">手动填写</option></select></label>
    <label class="relay-field">主机 IPv4 地址<input data-part="host" inputmode="decimal" maxlength="15" autocomplete="off" placeholder="例如 192.168.1.6"></label>
    <label class="relay-field">代理端口<input data-part="port" inputmode="numeric" maxlength="5" autocomplete="off" placeholder="例如 7890"></label>
    <p class="section-desc" data-part="hint"></p>
    <div class="relay-row">
      <button type="button" class="btn-subtle" data-part="copy-ip">复制地址</button>
      <button type="button" class="btn-subtle" data-part="copy-port">复制端口</button>
      <button type="button" class="btn-subtle" data-part="refresh">刷新</button>
    </div>
    <p class="section-desc" data-part="instructions"></p>
    <p class="section-desc">请先记录原设置。仅使用系统代理的应用会跟随，退出邻桌后设置仍保留。停用时需在系统中手动还原。</p>
    <div data-part="android" hidden>
      <p class="section-desc">检查会通过填写的代理连接 www.example.com 并验证 HTTPS 证书，不会改动设置。保存后返回这里核对系统读数。</p>
      <div class="relay-row">
        <button type="button" class="btn-primary" data-part="test">检查连接</button>
        <button type="button" class="btn-subtle" data-part="wifi">打开 Wi-Fi 设置</button>
      </div>
    </div>
    <p data-part="result" class="section-desc" role="status"></p>`;
  container.append(panel);
  const part = key => panel.querySelector('[data-part="' + key + '"]');
  const host = part("host"), port = part("port"), devices = part("devices");
  const result = part("result"), test = part("test");
  part("instructions").textContent = guide[platform];
  part("android").hidden = !native;
  let peers = new Map(), system = null, checking = false, revision = 0;
  let suggested = false, selected = "";

  function update() {
    const ip = host.value.trim();
    part("system").textContent = proxyDescription(system, ip, port.value);
    const validHost = validIP(ip), validPort = proxyPort(port.value);
    part("copy-ip").disabled = !validHost || checking;
    part("copy-port").disabled = !validPort || checking;
    const stale = Boolean(selected && !peers.has(selected));
    test.disabled = !validHost || !validPort || checking || stale || system?.state === "unavailable";
    for (const node of [devices, host, port, part("wifi"), part("refresh")]) node.disabled = checking;
    part("hint").textContent = stale ? "设备尚未重新出现。请稍后刷新，或选择手动填写并核对地址。" :
      !validHost && ip ? "请输入局域网 IPv4 地址。" :
      !validPort && port.value ? "代理端口需为 1–65535，避开远控保留端口 48731–48735。" :
      suggested ? "已填入设备声明的端口，请核对后使用。" : "请以主机代理软件的端口为准，远控端口不能用于代理。";
  }

  async function refresh() {
    if (!panel.open || document.hidden || checking) return;
    const version = ++revision;
    const [nearby, state] = await Promise.allSettled([
      request("/api/host/status"), native ? request("/api/phone/relay") : Promise.resolve(null),
    ]);
    if (version !== revision) return;
    system = state.status === "fulfilled" ? state.value : {};
    peers = hosts(nearby.value?.devices);
    devices.replaceChildren(new Option(peers.size ? "手动填写" : "未发现主机，可手动填写", ""));
    for (const [key, peer] of peers) {
      devices.append(new Option(peer.label + (peer.announced ? " · 代理 " + peer.announced : ""), key));
    }
    if (selected) {
      if (!peers.has(selected)) devices.append(new Option("等待设备重新出现", selected));
      devices.value = selected;
      if (suggested && peers.has(selected) && peers.get(selected).announced !== Number(port.value)) {
        suggested = false;
        port.value = "";
        result.textContent = "主机声明的端口已变化，请重新核对。";
      }
    }
    update();
  }

  devices.addEventListener("change", () => {
    selected = devices.value;
    const peer = peers.get(devices.value);
    host.value = peer?.ip || "";
    port.value = peer?.announced || "";
    suggested = Boolean(peer?.announced);
    result.textContent = "";
    update();
  });
  for (const field of [host, port]) field.addEventListener("input", () => {
    if (field === host) selected = devices.value = "";
    suggested = false;
    result.textContent = "";
    update();
  });
  for (const [key, field] of [["copy-ip", host], ["copy-port", port]]) {
    part(key).addEventListener("click", async () => {
      try {
        await copyText(field.value.trim());
        result.textContent = field === host ? "已复制主机地址。" : "已复制代理端口。";
      } catch {
        field.focus();
        field.select();
        result.textContent = "请长按所选内容复制。";
      }
    });
  }
  test.addEventListener("click", async () => {
    if (!native || test.disabled) return;
    const version = ++revision;
    checking = true;
    update();
    result.textContent = "正在检查代理和 HTTPS 证书…";
    try {
      const response = await request("/api/phone/relay/test", {
        host: host.value.trim(), port: Number(port.value), deviceId: peers.get(devices.value)?.id || "",
      });
      if (version === revision) {
        system = response;
        result.textContent = "指定代理 HTTPS 验证通过 · " + response.latencyMs + " ms。系统设置未改动。";
      }
    } catch (error) {
      if (version === revision) result.textContent = error.message;
    } finally {
      checking = false;
      if (version !== revision) void refresh();
      update();
    }
  });
  part("wifi").addEventListener("click", async () => {
    if (!native) return;
    try { await request("/api/phone/relay/wifi", {}); }
    catch { result.textContent = "请在系统设置中打开当前 Wi-Fi。"; }
  });
  panel.addEventListener("toggle", refresh);
  part("refresh").addEventListener("click", refresh);
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      revision++;
      system = null;
      result.textContent = "";
      update();
    } else void refresh();
  });
  update();
}
