import { timeoutSignal } from "./compat.js";
import { mountSecurityCenter } from "./security-center.js";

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
  let securityCenter = null;
  if (linux) parent.dataset.accessOnly = "true";
  const pane = document.createElement("section");
  pane.className = "settings-block access-controls";
  pane.innerHTML = `
    <div class="settings-block-head">
      <div class="access-head-title">
        <h3>被控权限与安全策略</h3>
        <span class="version-tag">需保存生效</span>
      </div>
      <button type="button" data-refresh class="btn-subtle btn-xs">重新读取</button>
    </div>
    <p class="section-desc" data-source></p>
    <fieldset disabled>
      <div class="access-primary-group">
        <div class="access-option" data-lan hidden>
          <label class="toggle-row access-choice">
            <span class="toggle-copy">
              <strong>允许局域网设备免确认控制</strong>
              <span id="lan-approval-hint" aria-live="polite"></span>
            </span>
            <input name="allowLAN" type="checkbox" aria-describedby="lan-approval-hint">
          </label>
        </div>
        <div class="access-option" data-lock hidden>
          <label class="toggle-row access-choice">
            <span class="toggle-copy">
              <strong>被控结束后自动锁定本机</strong>
              <span>会话结束时请求系统锁屏，短暂掉线后原会话恢复则不锁屏。${linux ? "需要 login1 和支持锁屏的本地图形桌面。" : "仅适用于本机当前物理控制台的登录用户。"}</span>
            </span>
            <input name="lockOnDisconnect" type="checkbox">
          </label>
        </div>
        <div class="access-option" data-curtain hidden>
          <label class="toggle-row access-choice">
            <span class="toggle-copy">
              <strong>允许主控开启保密屏（试用）</strong>
              <span id="curtain-policy-hint" aria-live="polite"></span>
            </span>
            <input name="allowCurtain" type="checkbox" aria-describedby="curtain-policy-hint" aria-controls="curtain-target">
          </label>
          <div id="curtain-target" class="access-subpanel" hidden>
            <label class="access-field-row">
              <span>授权对象</span>
              <select name="curtainFor"></select>
            </label>
            <p class="section-desc" data-curtain-route></p>
            <p class="section-desc" data-platform-note>${requirements}</p>
            <p class="section-desc">${privacyNote}</p>
          </div>
        </div>
      </div>
      <details class="access-subdrawer">
        <summary>高级接入规则、操作限制与代理公布</summary>
        <div class="access-subdrawer-body">
          <div class="access-subgroup">
            <p class="access-subgroup-title">接入校验规则</p>
            <label class="access-field-row">
              <span>附近设备接入方式</span>
              <select name="mode">
                <option value="lan">沿用平台默认</option>
                <option value="known">仅已记住的设备免确认</option>
                <option value="strict">每次确认或使用配对链接</option>
              </select>
            </label>
            <p data-reason class="section-desc"></p>
          </div>
          <div class="access-subgroup" data-scope>
            <p class="access-subgroup-title">限制其他设备的操作</p>
            <label class="toggle-row toggle-row-compact">
              <span class="toggle-copy"><strong>禁止拉取本机诊断日志</strong></span>
              <input name="denyLogs" type="checkbox">
            </label>
            <label class="toggle-row toggle-row-compact">
              <span class="toggle-copy"><strong>禁止远程检查和触发更新</strong></span>
              <input name="denyUpdates" type="checkbox">
            </label>
            <label class="toggle-row toggle-row-compact">
              <span class="toggle-copy"><strong>禁止文件和剪贴板图片传输</strong></span>
              <input name="denyFiles" type="checkbox">
            </label>
          </div>
          <div class="access-subgroup access-proxy-group">
            <p class="access-subgroup-title">局域网代理公布</p>
            <label class="access-field-row">
              <span>公布代理端口</span>
              <input type="number" name="proxyPort" min="1" max="65535" placeholder="留空关闭">
            </label>
            <label class="access-field-row" data-network hidden>
              <span>允许公布的局域网</span>
              <select name="proxyNetwork"></select>
            </label>
            <p class="section-desc">只在所选局域网公布已有的 HTTP 或混合代理端口。换网后暂停公布，回到原网络后恢复。不会开启代理服务。</p>
          </div>
          <div data-trusted></div>
        </div>
      </details>
      <div class="access-footer">
        <p role="status" data-message></p>
        <button type="button" class="btn-primary btn-sm" data-save>保存权限</button>
      </div>
    </fieldset>`;
  const networkCard = parent.querySelector("#host-network-card");
  if (networkCard) networkCard.after(pane);
  else parent.append(pane);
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
      const hasSecurityCard = !linux && Boolean(document.querySelector("#security-trust-card"));
      list.hidden = hasSecurityCard || !(report.trusted && report.trusted.length);
      if (!hasSecurityCard) {
        for (const id of report.trusted || []) {
          const btn = document.createElement("button");
          btn.className = "btn-subtle btn-sm";
          btn.type = "button";
          btn.textContent = "撤销记住的主控 " + id.slice(0,12) + "…";
          btn.title = id;
          btn.onclick = () => sync({ service: report.service, revoke: id });
          list.append(btn);
        }
      }
        feedback.textContent = report.invalid ? "原设置不可读，已限制访问，请重新保存。" :
          payload ? (payload.revoke ? "已撤销记住的授权。其他接入规则保持不变。" :
            report.activeSession ? "已保存权限设置。部分连接类设置将在下次重连后生效。" : "已保存权限设置。") : "";
      find("fieldset").disabled = false;
      if (payload) securityCenter?.refresh();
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
  securityCenter = mountSecurityCenter({
    onMutated() {
      if (!busy) void sync(null);
    },
  });
  mounted = {
    load(tab) {
      if (tab === "host") {
        void sync(null);
        securityCenter?.refresh();
      }
    },
  };
  return mounted;
}
