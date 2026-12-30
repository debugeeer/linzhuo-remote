import { timeoutSignal } from "./compat.js";

function hubAuthKey() {
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function hubRequest(path, payload, signal) {
  const key = hubAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  if (payload !== undefined && payload !== null) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch("/api/hub/" + path, payload !== undefined && payload !== null
    ? { method: "POST", headers, body: JSON.stringify(payload), signal }
    : { headers, signal });
  const result = await response.json();
  if (!response.ok) {
    const err = new Error(result?.error || "AI 跨机委派枢纽请求失败。");
    err.snapshot = result;
    throw err;
  }
  return result;
}

async function copyHubText(text) {
  const key = hubAuthKey();
  try {
    if (key && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", text, key);
      return true;
    }
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    try {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.append(ta);
      ta.select();
      const ok = document.execCommand("copy");
      ta.remove();
      return Boolean(ok);
    } catch {
      return false;
    }
  }
}

function mountHubCard(parent, anchorEl) {
  if (!hubAuthKey()) return null;
  const card = document.createElement("section");
  card.id = "hub-delegation-settings";
  card.className = "settings-block hub-settings-card";
  card.setAttribute("aria-labelledby", "hub-delegation-title");
  card.innerHTML = `
    <div class="settings-block-head">
      <h3 id="hub-delegation-title">AI 跨机委派枢纽（Hub）</h3>
      <span data-hub-badge class="perm-pill" data-state="checking">已关闭</span>
    </div>
    <p class="section-desc">开启后，本机作为局域网 TLS 1.3 安全枢纽，允许局域网内已授权的大脑机 AI 通过本机已配对会话协助操控其他电脑。默认关闭，不开放任何局域网端口。</p>
    <fieldset data-hub-fieldset>
      <label class="toggle-row">
        <span class="toggle-copy">
          <strong>启用 AI 跨机委派枢纽（Hub）</strong>
          <span>仅接收局域网私有地址与固定证书指纹连接</span>
        </span>
        <input name="hubEnabled" type="checkbox">
      </label>
      <div class="hub-row">
        <label for="hub-port-input">监听端口（TLS 1.3）</label>
        <span class="hub-port-wrap">
          <input id="hub-port-input" name="hubPort" type="number" min="1" max="65535" value="48739" inputmode="numeric" autocomplete="off">
          <button type="button" class="btn-subtle btn-sm" data-hub-save-port>应用端口</button>
        </span>
      </div>
      <label class="toggle-row">
        <span class="toggle-copy">
          <strong>仅只读观屏</strong>
          <span>仅允许 AI 截屏与查询状态，禁止所有键鼠输入与剪贴板写入</span>
        </span>
        <input name="hubReadOnly" type="checkbox">
      </label>
      <label class="toggle-row">
        <span class="toggle-copy">
          <strong>新委派默认暂停</strong>
          <span>AI 接入目标设备后默认处于暂停状态，待机主点击「继续 AI」再操控</span>
        </span>
        <input name="hubAutoPause" type="checkbox">
      </label>
      <div class="hub-cred-box" data-hub-cred hidden>
        <p class="hub-cred-warn">请勿将接入凭据粘贴到 AI 对话框或公开聊天中；请在目标大脑机本地终端执行保存命令，存入受保护本机配置。</p>
        <code class="hub-cred-cmd" data-hub-cmd>lanremote.exe mcp --save-hub "linzhuo-hub://..."</code>
        <div class="hub-cred-actions">
          <button type="button" class="btn-primary btn-sm" data-hub-copy-link>复制大脑机接入凭据</button>
          <button type="button" class="btn-subtle btn-sm" data-hub-copy-cmd>复制终端保存命令</button>
          <button type="button" class="btn-subtle btn-sm" data-hub-rotate>轮换凭据</button>
        </div>
      </div>
      <p class="copy-feedback" role="status" data-hub-msg hidden></p>
      <div class="hub-delegations-box">
        <div class="hub-delegations-head">
          <span>当前活跃的 AI 委派任务</span>
          <span data-hub-count class="count-badge" hidden>0</span>
        </div>
        <p class="section-desc" data-hub-empty>当前没有正在运行的 AI 委派任务。</p>
        <ul class="hub-delegations-list" data-hub-list hidden></ul>
      </div>
    </fieldset>`;
  if (anchorEl) anchorEl.after(card);
  else parent.append(card);

  const find = (sel) => card.querySelector(sel);
  const enabledInput = find('[name="hubEnabled"]');
  const portInput = find('[name="hubPort"]');
  const savePortBtn = find('[data-hub-save-port]');
  const readOnlyInput = find('[name="hubReadOnly"]');
  const autoPauseInput = find('[name="hubAutoPause"]');
  const badge = find('[data-hub-badge]');
  const credBox = find('[data-hub-cred]');
  const cmdEl = find('[data-hub-cmd]');
  const copyLinkBtn = find('[data-hub-copy-link]');
  const copyCmdBtn = find('[data-hub-copy-cmd]');
  const rotateBtn = find('[data-hub-rotate]');
  const msgEl = find('[data-hub-msg]');
  const countBadge = find('[data-hub-count]');
  const emptyEl = find('[data-hub-empty]');
  const listEl = find('[data-hub-list]');
  const fieldset = find('[data-hub-fieldset]');

  let currentSnap = null;
  let busy = false;

  function showHubMsg(text = "", isError = false) {
    if (!msgEl) return;
    msgEl.textContent = text;
    msgEl.dataset.error = String(Boolean(isError));
    msgEl.hidden = !text;
  }

  function renderDelegations(sessions) {
    const items = Array.isArray(sessions) ? sessions : [];
    countBadge.textContent = String(items.length);
    countBadge.hidden = items.length === 0;
    emptyEl.hidden = items.length > 0;
    listEl.hidden = items.length === 0;
    const frag = new DocumentFragment();
    for (const s of items) {
      const li = document.createElement("li");
      li.className = "hub-delegation-item";

      const meta = document.createElement("div");
      meta.className = "hub-delegation-meta";
      const top = document.createElement("div");
      top.className = "hub-delegation-top";
      const name = document.createElement("strong");
      name.textContent = s.deviceName || s.deviceId;
      const statePill = document.createElement("span");
      statePill.className = "perm-pill";
      statePill.dataset.state = s.paused ? "warn" : "ok";
      statePill.textContent = s.paused ? "已暂停" : "运行中";
      top.append(name, statePill);

      const sub = document.createElement("span");
      sub.className = "hub-delegation-sub";
      sub.textContent = [s.caller ? `调用方：${s.caller}` : "", s.paused ? (s.pausedReason || "等待机主恢复") : (s.lastAction || "")].filter(Boolean).join(" · ");
      meta.append(top, sub);

      const actions = document.createElement("div");
      actions.className = "hub-delegation-actions";

      const viewBtn = document.createElement("button");
      viewBtn.type = "button";
      viewBtn.className = "btn-subtle btn-xs";
      viewBtn.textContent = "查看";
      viewBtn.addEventListener("click", () => {
        window.dispatchEvent(new CustomEvent("linzhuo:hub-focus-device", { detail: { deviceId: s.deviceId } }));
      });

      const toggleBtn = document.createElement("button");
      toggleBtn.type = "button";
      toggleBtn.className = s.paused ? "btn-primary btn-xs" : "btn-subtle btn-xs";
      toggleBtn.textContent = s.paused ? "继续" : "暂停";
      toggleBtn.addEventListener("click", () => void doIntervene(s.deviceId, s.paused ? "resume" : "pause"));

      const stopBtn = document.createElement("button");
      stopBtn.type = "button";
      stopBtn.className = "btn-danger-subtle btn-xs";
      stopBtn.textContent = "终止";
      stopBtn.addEventListener("click", () => void doIntervene(s.deviceId, "terminate"));

      actions.append(viewBtn, toggleBtn, stopBtn);
      li.append(meta, actions);
      frag.append(li);
    }
    listEl.replaceChildren(frag);
  }

  function renderSnapshot(snap) {
    if (!snap) return;
    currentSnap = snap;
    enabledInput.checked = Boolean(snap.enabled);
    if (document.activeElement !== portInput && snap.port) {
      portInput.value = String(snap.port);
    }
    readOnlyInput.checked = Boolean(snap.readOnly);
    autoPauseInput.checked = Boolean(snap.autoPause);

    if (snap.running) {
      badge.textContent = `运行中 · :${snap.port}`;
      badge.dataset.state = "ok";
    } else if (snap.error) {
      badge.textContent = "启动失败";
      badge.dataset.state = "warn";
    } else {
      badge.textContent = "已关闭";
      badge.dataset.state = "checking";
    }

    const hasLink = Boolean(snap.enabled && snap.running && snap.hubLink);
    credBox.hidden = !hasLink;
    if (hasLink) {
      const maskedLink = snap.hubLink.replace(/#[0-9a-f]+$/i, "#••••••••");
      cmdEl.textContent = `lanremote.exe mcp --save-hub "${maskedLink}"`;
    }
    renderDelegations(snap.activeDelegations);
  }

  async function doIntervene(deviceId, action) {
    try {
      const res = await hubRequest("intervene", { deviceId, action }, timeoutSignal(6000));
      if (Array.isArray(res?.sessions)) {
        renderDelegations(res.sessions);
      }
    } catch (err) {
      showHubMsg(err?.message || "操作委派任务失败。", true);
    }
  }

  async function syncHub(payload = null, successText = "") {
    if (busy) return;
    busy = true;
    fieldset.disabled = true;
    try {
      const snap = await hubRequest("config", payload, timeoutSignal(8500));
      renderSnapshot(snap);
      if (snap.error) {
        showHubMsg(snap.error, true);
      } else if (successText) {
        showHubMsg(successText, false);
      } else if (!payload) {
        showHubMsg("");
      }
    } catch (err) {
      if (err?.snapshot) renderSnapshot(err.snapshot);
      showHubMsg(err?.message || "无法读取 Hub 配置。", true);
    } finally {
      fieldset.disabled = false;
      busy = false;
    }
  }

  enabledInput.addEventListener("change", () => {
    const enabled = enabledInput.checked;
    void syncHub({ enabled }, enabled ? "已开启 AI 跨机委派枢纽（仅局域网 TLS 1.3）。" : "已关闭 AI 跨机委派枢纽。");
  });
  readOnlyInput.addEventListener("change", () => {
    void syncHub({ readOnly: readOnlyInput.checked }, readOnlyInput.checked ? "已切换为仅只读观屏模式。" : "已允许授权 AI 执行键鼠操作。");
  });
  autoPauseInput.addEventListener("change", () => {
    void syncHub({ autoPause: autoPauseInput.checked }, autoPauseInput.checked ? "已开启新委派默认暂停。" : "已关闭新委派默认暂停。");
  });
  savePortBtn.addEventListener("click", () => {
    const port = Number(portInput.value);
    if (!Number.isInteger(port) || port < 1 || port > 65535 || (port >= 48731 && port <= 48735)) {
      showHubMsg("Hub 端口需在 1–65535 之间，且需避开邻桌保留端口 48731–48735。", true);
      return;
    }
    void syncHub({ port }, `已更新 Hub 监听端口为 ${port}。`);
  });
  copyLinkBtn.addEventListener("click", async () => {
    if (!currentSnap?.hubLink) return;
    const ok = await copyHubText(currentSnap.hubLink);
    showHubMsg(ok ? "已复制大脑机接入凭据，请勿粘贴到 AI 对话框。" : "复制失败，请稍后重试。", !ok);
  });
  copyCmdBtn.addEventListener("click", async () => {
    if (!currentSnap?.hubLink) return;
    const cmd = `lanremote.exe mcp --save-hub "${currentSnap.hubLink}"`;
    const ok = await copyHubText(cmd);
    showHubMsg(ok ? "已复制大脑机保存命令，请在大脑机本地终端运行。" : "复制失败，请稍后重试。", !ok);
  });
  rotateBtn.addEventListener("click", () => {
    void syncHub({ rotateToken: true }, "已轮换 Hub 凭据，旧大脑机凭据已立即失效。");
  });

  window.addEventListener("linzhuo:hub-delegations", (event) => {
    if (Array.isArray(event?.detail?.sessions)) {
      renderDelegations(event.detail.sessions);
    }
  });

  return { load: () => void syncHub(null) };
}

let mounted;
export function mountAccess(request, platform) {
  if (mounted) return mounted;
  const linux = platform === "linux";
  const mac = platform === "darwin";
  const requirements = linux
    ? "仅支持机主在 X11 中单独启动的 Xvfb 虚拟桌面。开启后锁定实体桌面并暂停系统声音。普通 X11 和 Wayland 桌面不可用。"
    : mac ? "需要 macOS 13 或更高版本、单屏、原生采集和系统锁屏能力。请在系统设置的「隐私与安全性」中检查屏幕录制、输入监控权限。"
    : "需要 Windows 10 2004 或更高版本、桌面合成和系统锁屏能力。";
  const privacyNote = linux
    ? "现场解锁会中断远控。最长 15 分钟，结束时断开并请求锁屏。"
    : "现场键鼠仍可能生效。检测到现场活动、" + (mac ? "现场点击退出" : "按 Ctrl+Shift+F10") +
      "或满 15 分钟会结束连接并请求锁屏。";
  const parent = document.querySelector('[data-settings-pane="host"]');
  if (!parent) return;
  if (linux) parent.dataset.accessOnly = "true";
  const pane = document.createElement("section");
  pane.className = "settings-block access-controls";
  pane.innerHTML = `
    <div class="settings-block-head">
      <h3>被控权限</h3>
      <button type="button" data-refresh class="btn-subtle btn-sm">重新读取</button>
    </div>
    <p class="section-desc" data-source></p>
    <fieldset disabled>
      <div class="access-option" data-lan hidden>
        <label class="access-choice"><input name="allowLAN" type="checkbox" aria-describedby="lan-approval-hint">允许局域网设备免确认控制</label>
        <p id="lan-approval-hint" class="section-desc" aria-live="polite"></p>
      </div>
      <div class="access-option" data-curtain hidden>
        <label class="access-choice">
          <input name="allowCurtain" type="checkbox" aria-describedby="curtain-policy-hint" aria-controls="curtain-target">
          <span>允许主控开启保密屏（试用）</span>
        </label>
        <p id="curtain-policy-hint" class="section-desc" aria-live="polite"></p>
        <p class="section-desc" data-platform-note>${requirements}</p>
        <div id="curtain-target" hidden>
          <label>授权对象 <select name="curtainFor"></select></label>
          <p class="section-desc" data-curtain-route></p>
          <p class="section-desc">${privacyNote}</p>
        </div>
      </div>
      <div class="access-option" data-lock hidden>
        <label class="access-choice"><input name="lockOnDisconnect" type="checkbox"> 被控结束后自动锁定本机</label>
        <p class="section-desc">会话结束时请求系统锁屏，短暂掉线后原会话恢复则不锁屏。${linux ? "需要 login1 和支持锁屏的本地图形桌面。" : "仅适用于本机当前物理控制台的登录用户。"}</p>
      </div>
      <details>
      <summary>其他接入规则、操作权限与代理端口</summary>
      <label>附近设备接入方式
        <select name="mode">
          <option value="lan">沿用平台默认</option>
          <option value="known">仅已记住的设备免确认</option>
          <option value="strict">每次确认或使用配对链接</option>
        </select>
      </label>
      <p data-reason class="section-desc"></p>
      <div data-scope>
        <p>限制其他设备的操作</p>
        <label><input name="denyLogs" type="checkbox"> 禁止拉取本机诊断日志</label>
        <label><input name="denyUpdates" type="checkbox"> 禁止远程检查和触发更新</label>
        <label><input name="denyFiles" type="checkbox"> 禁止文件和剪贴板图片传输</label>
      </div>
        <label>公布代理端口
        <input type="number" name="proxyPort" min="1" max="65535" placeholder="留空关闭">
      </label>
        <label data-network hidden>允许公布的局域网
          <select name="proxyNetwork"></select>
        </label>
        <p class="section-desc">只在所选局域网公布已有的 HTTP 或混合代理端口。换网后暂停公布，回到原网络后恢复。不会开启代理服务。</p>
      <div data-trusted></div>
      </details>
      <button type="button" class="btn-primary btn-sm" data-save>保存权限</button>
    </fieldset>
    <p role="status" data-message></p>`;
  const networkCard = parent.querySelector("#host-network-card");
  if (networkCard) networkCard.after(pane);
  else parent.append(pane);
  const hubCard = mountHubCard(parent, pane);
  const find = selector => pane.querySelector(selector);
  const field = name => find('[name="'+name+'"]');
  const flags = ["denyLogs","denyUpdates","denyFiles"];
  const feedback = find("[data-message]");
  const scope = find("[data-scope]");
  scope.hidden = linux;
  let report, busy = false;
  const updateCurtain = () => {
    const allowed = field("allowCurtain");
    const target = field("curtainFor");
    const checked = allowed.checked;
    const blocked = report.service && report.canRequireLANApproval && !field("allowLAN").checked;
    const strict = field("mode").value === "strict";
    find("#curtain-target").hidden = !checked;
    target.disabled = !checked;
    find("#curtain-policy-hint").textContent = report.curtainUnavailable && checked
      ? "已保存授权，当前环境不支持开启。可取消勾选以撤销授权。"
      : allowed.disabled
      ? "当前环境不支持开启保密屏。"
      : !checked ? "默认关闭。普通远控不会自动遮挡现场屏幕。"
      : "保存后仅授予使用权限。主控还需在每次连接时手动开启并确认画面。";
    find("[data-curtain-route]").textContent = blocked
      ? "当前局域网逐次确认使用临时桌面，不支持保密屏。"
      : target.value === "owner"
      ? "主控需用「配对链接连接」接入。任何持有本机机主链接的人都具有这项权限，请妥善保管链接。"
      : target.value && strict ? "当前接入规则忽略已记住的设备，这项授权暂不生效。"
      : target.value ? "使用授权的主控从附近设备连接。"
      : "请先选择授权对象。普通局域网连接不会自动获得权限。";
  };
  field("curtainFor").onchange = updateCurtain;
  field("allowCurtain").onchange = updateCurtain;
  const hint = () => {
    updateCurtain();
    const mode = field("mode").value;
    const force = report.canRequireLANApproval && !field("allowLAN").checked;
    find("#lan-approval-hint").textContent = force
      ? "每次局域网连接都需在本机确认，已记住的设备和配对链接也一样。无人确认时无法连接。" + (report.service ? "请保持普通桌面已登录并解锁。" : "")
      : mode !== "lan" || linux
        ? "仍按下方接入规则和系统限制执行。取消勾选后，局域网每次连接都要确认。"
        : "同一有线或 Wi-Fi 局域网内的设备可以直接控制本机。仅建议在可信网络中开启。";
    find("[data-reason]").textContent = force
      ? "此规则仍适用于组网等其他连接。局域网连接始终需要本机确认。" +
        (mode === "known" && report.service ? "无人值守服务还需要机主配对链接。" : "")
      : mode === "strict"
      ? "忽略已记住的设备。有效配对链接仍可直接接入。" + (report?.service ? "临时确认需要机主已登录并解锁。" : "")
      : mode === "known" && report?.service ? "无人值守仅允许使用机主配对链接。"
      : mode === "known" || linux ? "未记住的设备需要机主确认，可在确认时选择记住。"
      : "允许范围内的同一物理局域网设备可免确认连接，仅适合可信网络。";
  };
  field("mode").onchange = hint;
  field("allowLAN").onchange = hint;
  find("fieldset").addEventListener("change", () => { feedback.textContent = "修改后请保存权限。"; });
    const showNetwork = () => {
      find("[data-network]").hidden = !field("proxyPort").value;
    };
    field("proxyPort").oninput = showNetwork;
    function loadNetworks() {
      const network = field("proxyNetwork");
      const selected = report.networks?.[0] || "";
      const available = report.available || [];
      network.replaceChildren(new Option("选择可信的局域网", ""));
      if (selected && !available.some(n => n.id === selected)) {
        network.add(new Option("原网络当前不可用，暂停公布", selected));
      }
      for (const n of available) network.add(new Option(n.name + " · " + n.address, n.id));
      network.value = selected || (available.length === 1 ? available[0].id : "");
      showNetwork();
    }
  async function sync(payload) {
    if (busy) return;
    busy = true;
    find("fieldset").disabled = true;
    feedback.textContent = payload ? "正在保存…" : "正在读取…";
    try {
      report = await request("access",payload,timeoutSignal(8500));
      const baseSource = report.service ? "当前管理无人值守服务。" : "当前管理普通桌面。";
      const activeHint = report.activeSession
        ? (report.activePeer
          ? `当前正被 ${report.activePeer} 远程控制，修改后可直接保存；部分连接类规则将在下次重连后生效。`
          : "当前正处于被控连接中，修改后可直接保存；部分连接类规则将在下次重连后生效。")
        : "修改后点击保存立即生效。";
      find("[data-source]").textContent = baseSource + activeHint;
      field("mode").value = report.mode;
      find("[data-lan]").hidden = report.canRequireLANApproval !== true;
      field("allowLAN").checked = !report.requireLANApproval;
      if (!report.canRequireLANApproval || report.invalid) find("details").open = true;
      find("[data-curtain]").hidden = false;
      field("allowCurtain").disabled = !report.canCurtain;
      field("allowCurtain").checked = Boolean(report.curtainFor);
      const curtain = field("curtainFor");
      curtain.replaceChildren(new Option("请选择授权对象", ""), new Option("持有本机机主配对链接的主控", "owner"));
      for (const id of report.trusted || []) {
        const option = new Option("已记住的主控 " + id.slice(0, 12) + "…", id);
        option.title = id;
        curtain.add(option);
      }
      curtain.value = report.curtainFor || "";
      if (curtain.selectedIndex < 0) curtain.selectedIndex = 0;
      find("[data-lock]").hidden = report.canLock !== true;
      field("lockOnDisconnect").checked = report.lockOnDisconnect === true;
      for (const name of flags) field(name).checked = !!report[name];
      field("proxyPort").value = report.proxyPort || "";
        loadNetworks();
      hint();
      const list = find("[data-trusted]");
      list.replaceChildren();
      for (const id of report.trusted || []) {
        const btn = document.createElement("button");
        btn.className = "btn-subtle btn-sm";
        btn.type = "button";
        btn.textContent = "撤销记住的主控 " + id.slice(0,12) + "…";
        btn.title = id;
          btn.onclick = () => sync({ service: report.service, revoke: id });
        list.append(btn);
      }
        feedback.textContent = report.invalid ? "原设置不可读，已限制访问，请重新保存。" :
          payload ? (payload.revoke ? "已撤销记住的授权。其他接入规则保持不变。" :
            report.activeSession ? "已保存权限设置。部分连接类设置将在下次重连后生效。" : "已保存权限设置。") : "";
      find("fieldset").disabled = false;
    } catch (error) {
      feedback.textContent = error.message || "无法读取权限。请稍后重试。";
      if (report) {
        find("fieldset").disabled = false;
      }
    } finally {
      busy = false;
    }
  }
  find("[data-refresh]").onclick = () => sync(null);
  find("[data-save]").onclick = () => {
    const port = field("proxyPort");
    const proxyPort = Number(port.value);
    if (!port.checkValidity() || (proxyPort >= 48731 && proxyPort <= 48735)) {
      feedback.textContent = "请输入有效代理端口并避开 48731–48735。";
      return;
    }
    const change = { mode: field("mode").value, service: report.service, proxyPort };
      if (proxyPort) {
        change.proxyNetwork = field("proxyNetwork").value;
        if (!change.proxyNetwork) {
          feedback.textContent = "请选择可信的物理局域网，或清空端口关闭公布。";
          return;
        }
      }
    for (const name of flags) change[name] = field(name).checked;
    if (report.canRequireLANApproval) change.requireLANApproval = !field("allowLAN").checked;
    if (report.canCurtain) {
      change.curtainFor = field("allowCurtain").checked ? field("curtainFor").value : "";
      if (field("allowCurtain").checked && !change.curtainFor) {
        feedback.textContent = "请先选择允许开启保密屏的主控，或关闭保密屏授权。";
        field("curtainFor").focus();
        return;
      }
    }
    if (report.canLock === true) change.lockOnDisconnect = field("lockOnDisconnect").checked;
    void sync(change);
  };
  mounted = { load(tab) { if (tab === "host") { void sync(null); hubCard?.load(); } } };
  return mounted;
}
