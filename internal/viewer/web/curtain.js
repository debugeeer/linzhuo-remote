// The host owns the physical displays. A request, even a successful send,
// is never proof of protection. Keep each exchange bound to one data channel.
export function makeCurtain({ current, send, ready, release, forget, disconnect, changed }) {
  const el = id => document.getElementById("curtain-" + id);
  const toggle = document.getElementById("hud-curtain");
  const panel = el("panel");
  const badge = el("badge");
  const request = el("request"), confirm = el("confirm"), end = el("end"), dismiss = el("dismiss");
  const labels = {
    requested: "等待响应", starting: "正在准备", verify: "请确认画面",
    confirming: "等待确认", active: "已开启", ending: "正在结束",
  };
  const ownership = "请机主在被控电脑空闲时，打开「设置 → 被控 → 被控权限」，勾选「允许主控开启保密屏」，选择授权对象并保存。若授权给机主链接，请用「配对链接连接」重新接入。";
  const protecting = s => Boolean(s?.curtain?.state);
  const tabName = s => protecting(s) ? s.name + " · 保密屏" + labels[s.curtain.state] : s.name;

  function render() {
    const s = current(), c = s?.curtain;
    const state = c?.state, busy = Boolean(state);
    toggle.hidden = !c || (!c.support && !busy);
    panel.hidden = toggle.hidden || (!c.open && !busy);
    toggle.setAttribute("aria-expanded", String(!panel.hidden));
    badge.textContent = labels[state] || (c?.allowed ? "未开启" : "需授权");
    badge.classList.toggle("is-accent", state === "active");
    if (panel.hidden) return;
    panel.dataset.state = state;
    el("device").textContent = s.name;
    el("title").textContent = busy ? "保密屏 · " + labels[state] : "保密屏（试用）";
    const count = c.monitors ? c.monitors + " 块屏幕" : "被控端的屏幕";
    const isolated = s.hostOS === "linux";
    const exit = isolated ? "现场解锁会中止远控。" : s.hostOS === "darwin"
      ? "现场可点击退出。" : "现场可按 Ctrl+Shift+F10 退出。";
    const limit = "最长 15 分钟。" + exit + "结束时断开会话并请求锁屏。";
    const texts = {
      requested: "请求已发出。收到确认前，请勿打开敏感内容。",
      starting: "正在准备遮挡。请等待被控端返回结果。",
      verify: "请确认远程画面仍正常，且能看到正在更新的桌面。黑屏、画面冻结或出现遮罩时，请立即结束。",
      confirming: "正在等待被控端确认，请勿打开敏感内容。",
      active: isolated ? "实体桌面已锁定，当前控制独立虚拟桌面。" : "被控端报告已遮挡" + count + "。现场键鼠活动会中止会话。",
      ending: "正在结束会话并请求系统锁屏。尚未确认锁屏结果。",
    };
    const review = !c.allowed ? ownership : !ready(s) ? "请先等待画面和控制通道就绪。" :
      isolated ? "将锁定实体桌面并停用系统声音，仅保留当前独立虚拟桌面的远控。" :
      "尝试遮挡被控端的所有物理屏幕。无法彻底隔离现场键鼠，检测到现场活动会中止会话。";
    el("text").textContent = texts[state] || c.message || review;
    el("note").textContent = busy ? (state === "active" ? limit : c.message) :
      c.allowed && !c.message ? limit + " 保护期间不会自动重连。" : "";
    request.hidden = busy || !c.allowed || !ready(s) || Boolean(c.message);
    confirm.hidden = state !== "verify";
    end.hidden = !busy || state === "ending";
    dismiss.hidden = busy;
    dismiss.textContent = request.hidden ? "知道了" : "取消";
  }

  function transition(s, state, message = "") {
    const c = s.curtain;
    clearTimeout(c.timer);
    clearInterval(c.countdown);
    c.state = state;
    c.message = message;
    c.open = true;
    if (state === "verify") {
      const deadline = performance.now() + 20000;
      c.deadline = deadline;
      const tick = () => {
        if (s !== current()) return;
        const left = Math.max(0, Math.ceil((deadline - performance.now()) / 1000));
        confirm.textContent = "画面正常，继续（" + left + " 秒）";
      };
      tick();
      c.countdown = setInterval(tick, 500);
    }
    if (state === "ending") {
      c.timer = setTimeout(() => disconnect(s), 6000);
    } else if (state && state !== "active") {
      c.timer = setTimeout(() => finish(s), state === "verify" ? 20000 : 15000);
    }
    if (s === current()) render();
    changed();
  }

  function finish(s) {
    if (!protecting(s) || s.curtain.state === "ending") return;
    if (s === current()) release();
    transition(s, "ending");
    if (!send(s.control, { type: "curtain-end" })) disconnect(s);
  }

  toggle.onclick = () => {
    const s = current();
    if (!s?.curtain || protecting(s)) return;
    release();
    s.curtain.open = !s.curtain.open;
    s.curtain.message = "";
    render();
  };
  dismiss.onclick = () => {
    const s = current();
    if (!s?.curtain || protecting(s)) return;
    s.curtain.open = false;
    render();
  };
  request.onclick = () => {
    const s = current(), c = s?.curtain;
    if (!c?.open || c.state || c.message || !c.allowed || !ready(s)) return;
    release();
    if (!forget(s)) {
      transition(s, "", "无法清除已保存的自动重连记录。请检查本机存储后重试。");
      return;
    }
    c.monitors = 0;
    transition(s, "requested");
    if (!send(s.control, { type: "curtain-start" })) transition(s, "", "请求未发送，保密屏未开启。");
  };
  confirm.onclick = () => {
    const s = current();
    if (s?.curtain?.state !== "verify") return;
    if (performance.now() >= s.curtain.deadline || !ready(s) || document.hidden) return finish(s);
    transition(s, "confirming");
    if (!send(s.control, { type: "curtain-confirm" })) finish(s);
  };
  end.onclick = () => finish(current());

  function receive(s, packet) {
    const c = s.curtain;
    if (!c?.state) return;
    const next = packet.state;
    const message = typeof packet.message === "string" ? packet.message.trim().slice(0, 160) : "";
    if (Number.isSafeInteger(packet.monitors) && packet.monitors > 0) c.monitors = packet.monitors;
    if (next === "off") {
      if (["ending", "active", "confirming", "verify"].includes(c.state)) return disconnect(s);
      transition(s, "", message || "保密屏未开启。");
    } else if (next === "ending" && c.state !== "ending") {
      transition(s, next, message);
    } else if ((next === "starting" && c.state === "requested") ||
               (next === "verify" && ["starting", "requested"].includes(c.state)) ||
               (next === "active" && c.state === "confirming")) {
      transition(s, next, message);
    }
  }

  function capabilities(s, message) {
    const c = s.curtain ??= { state: "", open: false };
    c.support = message.curtainSupport === true;
    c.allowed = c.support && message.curtainAllowed === true;
    if (!c.allowed && protecting(s)) finish(s);
    if (s === current()) render();
  }

  function dispose(s) {
    clearTimeout(s.curtain?.timer);
    clearInterval(s.curtain?.countdown);
    delete s.curtain;
  }
  return { render, protecting, capabilities, receive, dispose, finish, tabName };
}
