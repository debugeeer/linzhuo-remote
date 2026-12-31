import { timeoutSignal } from "./compat.js";

export const TUNNEL_PRESETS = Object.freeze([
  { id: "comfyui", label: "ComfyUI", chipText: "ComfyUI (8188)", localPort: 8188, remotePort: 8188 },
  { id: "ollama", label: "Ollama", chipText: "Ollama (11434)", localPort: 11434, remotePort: 11434 },
  { id: "webdev", label: "Web 开发", chipText: "Web 开发 (3000)", localPort: 3000, remotePort: 3000 },
  { id: "jupyter", label: "Jupyter", chipText: "Jupyter (8888)", localPort: 8888, remotePort: 8888 },
]);

const BLOCKED_PORTS = new Set([48733, 48738]);
const POLL_INTERVAL_MS = 2500;

export function formatTunnelUrl(localPort) {
  const port = Number(localPort);
  if (!Number.isInteger(port) || port < 1 || port > 65535) return "";
  return `http://127.0.0.1:${port}`;
}

export function formatTrafficBytes(rawBytes) {
  const n = Number(rawBytes);
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  if (n < 1024) return `${Math.round(n)} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function validateTunnelForm({ deviceId, localPort, remotePort, label = "", existingRules = [] }) {
  const cleanDevice = String(deviceId || "").trim().toLowerCase();
  if (!/^[a-f0-9]{8,64}$/.test(cleanDevice)) {
    return { ok: false, error: "请选择有效的已配对目标设备。" };
  }
  const local = Number.parseInt(String(localPort ?? "").trim(), 10);
  if (!Number.isInteger(local) || local < 1024 || local > 65535) {
    return { ok: false, error: "本机端口必须在 1024 到 65535 之间。" };
  }
  if (BLOCKED_PORTS.has(local)) {
    return { ok: false, error: `本机端口 ${local} 为邻桌保留端口，请换用其他端口。` };
  }
  const remote = Number.parseInt(String(remotePort ?? "").trim(), 10);
  if (!Number.isInteger(remote) || remote < 1 || remote > 65535) {
    return { ok: false, error: "远端端口必须在 1 到 65535 之间。" };
  }
  if (BLOCKED_PORTS.has(remote)) {
    return { ok: false, error: `出于安全限制，禁止转发远端敏感端口 ${remote}。` };
  }
  if (Array.isArray(existingRules) && existingRules.some((r) => Number(r?.localPort) === local)) {
    return { ok: false, error: `本机端口 ${local} 已被其他转发规则占用。` };
  }
  const cleanLabel = String(label || "").trim().slice(0, 64) || `端口 ${remote}`;
  return {
    ok: true,
    error: "",
    payload: {
      deviceId: cleanDevice,
      localPort: local,
      remotePort: remote,
      label: cleanLabel,
      enabled: true,
    },
  };
}

export function formatTunnelPeerOption(peer) {
  const name = String(peer?.name || peer?.id || "").trim();
  if (!name) return "";
  if (peer?.paired) {
    return peer.online ? `${name} · 已配对（在线）` : `${name} · 已配对（离线）`;
  }
  if (peer?.trustedLan) {
    return `${name} · 局域网（在线）`;
  }
  return peer?.online ? `${name}（在线）` : `${name}（离线）`;
}

export function formatTunnelStatusSummary(rules) {
  const list = Array.isArray(rules) ? rules : [];
  if (list.length === 0) {
    return { text: "暂无规则", state: "checking", activeCount: 0 };
  }
  const activeCount = list.filter((r) => Boolean(r?.listening)).length;
  if (activeCount > 0) {
    return { text: `监听中 · ${activeCount} 条`, state: "ok", activeCount };
  }
  return { text: `已保存 ${list.length} 条`, state: "checking", activeCount: 0 };
}

function desktopAuthKey() {
  if (typeof location === "undefined") return "";
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function apiRequest(url, { method = "GET", payload = null, signal } = {}) {
  const key = desktopAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  const init = { method, headers, signal };
  if (payload !== null && payload !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(payload);
  }
  const resp = await fetch(url, init);
  let body = null;
  try {
    body = await resp.json();
  } catch {
    body = null;
  }
  if (!resp.ok) {
    const err = new Error(body?.error || "请求失败，请稍后重试。");
    err.status = resp.status;
    throw err;
  }
  return body;
}

async function copyText(value) {
  const key = desktopAuthKey();
  try {
    if (key && typeof window !== "undefined" && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", value, key);
      return true;
    }
    if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(value);
      return true;
    }
  } catch {
    return false;
  }
  return false;
}

let mountedToolsPolicy = null;

export function mountHostToolsPolicy() {
  if (mountedToolsPolicy) return mountedToolsPolicy;
  if (typeof document === "undefined") return null;

  const card = document.querySelector("#host-tools-policy-card");
  const allowTerminalEl = document.querySelector("#host-allow-terminal");
  const allowTunnelEl = document.querySelector("#host-allow-tunnel");
  const msgEl = document.querySelector("#host-tools-policy-msg");
  if (!card || !allowTerminalEl || !allowTunnelEl) return null;

  const authKey = desktopAuthKey();
  if (!authKey) {
    card.hidden = true;
    return null;
  }

  let busy = false;
  let current = { allowTerminal: false, allowTunnel: true };

  function showMsg(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    msgEl.dataset.error = String(Boolean(isError));
    msgEl.hidden = !text;
  }

  function render() {
    allowTerminalEl.checked = Boolean(current.allowTerminal);
    allowTunnelEl.checked = Boolean(current.allowTunnel);
    allowTerminalEl.disabled = busy;
    allowTunnelEl.disabled = busy;
  }

  async function load() {
    try {
      const data = await apiRequest("/api/host/tools-policy", { signal: timeoutSignal(5000) });
      current = {
        allowTerminal: Boolean(data?.allowTerminal),
        allowTunnel: data?.allowTunnel !== false,
      };
      render();
    } catch {
      // Keep defaults visible until host is reachable.
    }
  }

  async function save(patch, successText) {
    if (busy) return;
    busy = true;
    render();
    showMsg("");
    try {
      const data = await apiRequest("/api/host/tools-policy", {
        method: "POST",
        payload: patch,
        signal: timeoutSignal(6500),
      });
      current = {
        allowTerminal: Boolean(data?.allowTerminal),
        allowTunnel: data?.allowTunnel !== false,
      };
      showMsg(successText, false);
    } catch (err) {
      showMsg(err?.message || "保存被控工具权限失败。", true);
    } finally {
      busy = false;
      render();
    }
  }

  allowTerminalEl.addEventListener("change", () => {
    const enabled = allowTerminalEl.checked;
    void save(
      { allowTerminal: enabled },
      enabled
        ? "已开启远程终端权限，仅持有本机机主配对链接的设备可接入。"
        : "已关闭远程终端权限。",
    );
  });

  allowTunnelEl.addEventListener("change", () => {
    const enabled = allowTunnelEl.checked;
    void save(
      { allowTunnel: enabled },
      enabled
        ? "已开启加密端口转发权限（仅限本机 127.0.0.1 服务）。"
        : "已关闭加密端口转发权限。",
    );
  });

  render();
  void load();

  mountedToolsPolicy = { load };
  return mountedToolsPolicy;
}

let mountedTunnels = null;

export function mountTunnelSettings() {
  if (mountedTunnels) return mountedTunnels;
  if (typeof document === "undefined") return null;

  const pane = document.querySelector('[data-settings-pane="tunnels"]');
  const tabBtn = document.querySelector('[data-settings-tab="tunnels"]');
  if (!pane) return null;

  const authKey = desktopAuthKey();
  if (!authKey) {
    if (tabBtn) tabBtn.hidden = true;
    return null;
  }

  const navDot = document.querySelector("#nav-tunnels-dot");
  const statusBadge = pane.querySelector("#tunnels-status-badge");
  const refreshBtn = pane.querySelector("#tunnels-refresh");
  const formEl = pane.querySelector("#tunnel-create-form");
  const deviceSelect = pane.querySelector("#tunnel-device");
  const localPortInput = pane.querySelector("#tunnel-local-port");
  const remotePortInput = pane.querySelector("#tunnel-remote-port");
  const labelInput = pane.querySelector("#tunnel-label");
  const submitBtn = pane.querySelector("#tunnel-submit");
  const presetButtons = Array.from(pane.querySelectorAll("[data-tunnel-preset]"));
  const msgEl = pane.querySelector("#tunnels-msg");
  const listEl = pane.querySelector("#tunnels-list");
  const emptyEl = pane.querySelector("#tunnels-empty");
  const peersEmptyEl = pane.querySelector("#tunnels-peers-empty");

  let rules = [];
  let peers = [];
  let busy = false;
  let visible = false;
  let pollTimer = 0;

  let pendingDeviceId = "";

  function showMsg(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    msgEl.dataset.error = String(Boolean(isError));
    msgEl.hidden = !text;
  }

  function matchPeerId(targetId) {
    const want = String(targetId || "").trim().toLowerCase();
    if (!want) return "";
    const exact = peers.find((p) => String(p.id || "").toLowerCase() === want);
    if (exact) return exact.id;
    const prefix = peers.find((p) => {
      const pid = String(p.id || "").toLowerCase();
      return pid && (want.startsWith(pid) || pid.startsWith(want));
    });
    return prefix ? prefix.id : "";
  }

  function renderPeers() {
    if (!deviceSelect) return;
    const prev = deviceSelect.value;
    const frag = document.createDocumentFragment();
    if (peers.length === 0) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "暂无可用设备";
      frag.append(opt);
    } else {
      for (const p of peers) {
        const opt = document.createElement("option");
        opt.value = p.id;
        opt.textContent = formatTunnelPeerOption(p);
        frag.append(opt);
      }
    }
    deviceSelect.replaceChildren(frag);
    const wanted = matchPeerId(pendingDeviceId);
    if (wanted) {
      deviceSelect.value = wanted;
      pendingDeviceId = "";
    } else if (prev && peers.some((p) => p.id === prev)) {
      deviceSelect.value = prev;
    } else if (peers.length > 0) {
      deviceSelect.value = peers[0].id;
    }
    deviceSelect.disabled = busy || peers.length === 0;
    if (submitBtn) submitBtn.disabled = busy || peers.length === 0;
    if (peersEmptyEl) peersEmptyEl.hidden = peers.length > 0;
  }

  function renderRules() {
    const summary = formatTunnelStatusSummary(rules);
    if (statusBadge) {
      statusBadge.textContent = summary.text;
      statusBadge.dataset.state = summary.state;
    }
    if (navDot) {
      navDot.hidden = summary.activeCount === 0;
    }
    if (!listEl) return;
    if (emptyEl) emptyEl.hidden = rules.length > 0;

    const frag = document.createDocumentFragment();
    for (const rule of rules) {
      const li = document.createElement("li");
      li.className = "tunnel-rule-item";
      li.dataset.listening = String(Boolean(rule.listening));

      const main = document.createElement("div");
      main.className = "tunnel-rule-main";

      const head = document.createElement("div");
      head.className = "tunnel-rule-head";

      const labelEl = document.createElement("strong");
      labelEl.className = "tunnel-rule-label";
      labelEl.setAttribute("data-i18n-ignore", "");
      labelEl.textContent = rule.label || `端口 ${rule.remotePort}`;

      const devEl = document.createElement("span");
      devEl.className = "tunnel-rule-device";
      devEl.setAttribute("data-i18n-ignore", "");
      devEl.textContent = rule.deviceName || rule.deviceId;

      const statePill = document.createElement("span");
      statePill.className = "perm-pill tunnel-rule-pill";
      statePill.dataset.state = rule.listening ? "ok" : "checking";
      statePill.textContent = rule.listening ? "监听中" : "已停用";

      head.append(labelEl, devEl, statePill);

      const mapping = document.createElement("div");
      mapping.className = "tunnel-rule-mapping";
      const code = document.createElement("code");
      code.textContent = `127.0.0.1:${rule.localPort} → 远端:${rule.remotePort}`;
      const stats = document.createElement("span");
      stats.className = "tunnel-rule-stats";
      stats.setAttribute("data-i18n-ignore", "");
      stats.textContent = `连接 ${rule.activeConns || 0} · ↓ ${formatTrafficBytes(rule.bytesIn)} / ↑ ${formatTrafficBytes(rule.bytesOut)}`;
      mapping.append(code, stats);

      main.append(head, mapping);

      if (rule.lastError) {
        const errLine = document.createElement("p");
        errLine.className = "tunnel-rule-error";
        errLine.textContent = rule.lastError;
        main.append(errLine);
      }

      const actions = document.createElement("div");
      actions.className = "tunnel-rule-actions";

      const copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "btn-subtle btn-xs";
      copyBtn.textContent = "复制地址";
      copyBtn.title = formatTunnelUrl(rule.localPort);
      copyBtn.addEventListener("click", async () => {
        const url = formatTunnelUrl(rule.localPort);
        const ok = await copyText(url);
        showMsg(ok ? `已复制 ${url}` : "复制失败，请手动复制地址。", !ok);
      });

      const toggleBtn = document.createElement("button");
      toggleBtn.type = "button";
      toggleBtn.className = rule.enabled ? "btn-subtle btn-xs" : "btn-primary btn-xs";
      toggleBtn.textContent = rule.enabled ? "停用" : "启用";
      toggleBtn.disabled = busy;
      toggleBtn.addEventListener("click", () => {
        void toggleRule(rule.id, !rule.enabled);
      });

      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "btn-danger-subtle btn-xs";
      delBtn.textContent = "删除";
      delBtn.disabled = busy;
      delBtn.addEventListener("click", () => {
        void deleteRule(rule.id);
      });

      actions.append(copyBtn, toggleBtn, delBtn);
      li.append(main, actions);
      frag.append(li);
    }
    listEl.replaceChildren(frag);
  }

  function applySnapshot(snap) {
    if (!snap) return;
    rules = Array.isArray(snap.rules) ? snap.rules : [];
    peers = Array.isArray(snap.peers) ? snap.peers : [];
    renderPeers();
    renderRules();
  }

  async function fetchTunnels({ quiet = true } = {}) {
    try {
      const snap = await apiRequest("/api/tunnels", { signal: timeoutSignal(5000) });
      applySnapshot(snap);
      if (!quiet) showMsg("");
    } catch (err) {
      if (!quiet) showMsg(err?.message || "无法读取端口转发规则。", true);
    }
  }

  async function toggleRule(id, enabled) {
    if (busy) return;
    busy = true;
    renderRules();
    try {
      const snap = await apiRequest("/api/tunnels/toggle", {
        method: "POST",
        payload: { id, enabled },
        signal: timeoutSignal(6000),
      });
      applySnapshot(snap);
      showMsg(enabled ? "已启用端口转发规则。" : "已停用端口转发规则。", false);
    } catch (err) {
      showMsg(err?.message || "切换规则状态失败。", true);
    } finally {
      busy = false;
      renderRules();
    }
  }

  async function deleteRule(id) {
    if (busy) return;
    busy = true;
    renderRules();
    try {
      const snap = await apiRequest(`/api/tunnels?id=${encodeURIComponent(id)}`, {
        method: "DELETE",
        signal: timeoutSignal(6000),
      });
      applySnapshot(snap);
      showMsg("已删除端口转发规则。", false);
    } catch (err) {
      showMsg(err?.message || "删除规则失败。", true);
    } finally {
      busy = false;
      renderRules();
    }
  }

  for (const chip of presetButtons) {
    chip.addEventListener("click", () => {
      const preset = TUNNEL_PRESETS.find((p) => p.id === chip.dataset.tunnelPreset);
      if (!preset) return;
      if (localPortInput) localPortInput.value = String(preset.localPort);
      if (remotePortInput) remotePortInput.value = String(preset.remotePort);
      if (labelInput) labelInput.value = preset.label;
      showMsg("");
    });
  }

  formEl?.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (busy) return;
    const check = validateTunnelForm({
      deviceId: deviceSelect?.value,
      localPort: localPortInput?.value,
      remotePort: remotePortInput?.value,
      label: labelInput?.value,
      existingRules: rules,
    });
    if (!check.ok) {
      showMsg(check.error, true);
      return;
    }
    const peer = peers.find((p) => p.id === check.payload.deviceId);
    if (peer?.name) check.payload.deviceName = peer.name;

    busy = true;
    renderPeers();
    renderRules();
    try {
      const snap = await apiRequest("/api/tunnels", {
        method: "POST",
        payload: check.payload,
        signal: timeoutSignal(6500),
      });
      applySnapshot(snap);
      if (localPortInput) localPortInput.value = "";
      if (remotePortInput) remotePortInput.value = "";
      if (labelInput) labelInput.value = "";
      showMsg(`已创建并监听 ${formatTunnelUrl(check.payload.localPort)}`, false);
    } catch (err) {
      showMsg(err?.message || "创建端口转发规则失败。", true);
    } finally {
      busy = false;
      renderPeers();
      renderRules();
    }
  });

  refreshBtn?.addEventListener("click", () => {
    void fetchTunnels({ quiet: false }).then(() => {
      if (!msgEl?.dataset.error || msgEl.dataset.error === "false") {
        showMsg("已刷新端口转发列表与设备状态。", false);
      }
    });
  });

  function stopPolling() {
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = 0;
    }
  }

  function startPolling() {
    stopPolling();
    pollTimer = setInterval(() => {
      if (!visible || busy) return;
      void fetchTunnels({ quiet: true });
    }, POLL_INTERVAL_MS);
  }

  void fetchTunnels({ quiet: true });

  mountedTunnels = {
    load() {
      void fetchTunnels({ quiet: true });
    },
    selectDevice(deviceId) {
      pendingDeviceId = String(deviceId || "").trim();
      const matched = matchPeerId(pendingDeviceId);
      if (matched && deviceSelect) {
        deviceSelect.value = matched;
        pendingDeviceId = "";
      }
    },
    setVisible(isVisible) {
      const next = Boolean(isVisible);
      if (next === visible) return;
      visible = next;
      if (visible) {
        void fetchTunnels({ quiet: true });
        startPolling();
      } else {
        stopPolling();
      }
    },
  };
  return mountedTunnels;
}
