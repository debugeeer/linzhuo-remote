import { timeoutSignal } from "./compat.js";
import { renderQRSvgDataURL } from "./qr-svg.js";

export const SHARE_MODES = Object.freeze(["extend", "mirror"]);
const MODAL_POLL_MS = 2500;
const IDLE_POLL_MS = 8000;

export function normalizeShareMode(mode) {
  return String(mode || "").trim().toLowerCase() === "mirror" ? "mirror" : "extend";
}

export function defaultAllowInputForMode(mode) {
  return normalizeShareMode(mode) === "mirror";
}

export function formatPinDisplay(pin) {
  const digits = String(pin || "").replace(/\D/g, "").slice(0, 6);
  if (digits.length !== 6) return digits || "------";
  return digits.slice(0, 3) + " " + digits.slice(3);
}

export function formatShareStatusBadge(status) {
  if (!status || !status.enabled) {
    return { text: "未开启", state: "checking" };
  }
  if (status.activeClient || (status.activeCount || 0) > 0) {
    return { text: "已连接：1 台浏览器", state: "ok" };
  }
  return { text: "等待扫码连接…", state: "info" };
}

export function buildEndpointLabel(ep, index = 0) {
  if (!ep) return `局域网地址 ${index + 1}`;
  const linkMap = { wired: "有线", wifi: "Wi-Fi", vpn: "组网" };
  const linkText = linkMap[ep.link] || "";
  const parts = [ep.ip || ep.url];
  if (linkText) parts.push(linkText);
  else if (ep.name) parts.push(ep.name);
  return parts.filter(Boolean).join(" · ");
}

export function selectEndpointURL(status, selectedUrl = "") {
  const endpoints = Array.isArray(status?.endpoints) && status.endpoints.length > 0
    ? status.endpoints
    : (Array.isArray(status?.urls) ? status.urls.map((u) => ({ url: u, pinUrl: status?.pinUrl || "", ip: u })) : []);
  if (endpoints.length === 0) {
    return {
      url: status?.url || "",
      pinUrl: status?.pinUrl || "",
      endpoints: [],
    };
  }
  const matched = selectedUrl ? endpoints.find((ep) => ep.url === selectedUrl) : null;
  const active = matched || endpoints[0];
  return {
    url: active.url || status?.url || "",
    pinUrl: active.pinUrl || status?.pinUrl || "",
    endpoints,
  };
}

function desktopAuthKey() {
  if (typeof location === "undefined") return "";
  const params = new URLSearchParams(location.hash.slice(1));
  return params.get("desktop") || params.get("share") || "";
}

async function webShareRequest(path, payload, signal) {
  const key = desktopAuthKey();
  const headers = key ? { "X-LanRemote-Desktop": key } : {};
  if (payload !== undefined && payload !== null) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch(
    "/api/web-share/" + path,
    payload !== undefined && payload !== null
      ? { method: "POST", headers, body: JSON.stringify(payload), signal }
      : { headers, signal },
  );
  let result = null;
  try {
    result = await response.json();
  } catch {
    result = null;
  }
  if (!response.ok) {
    const err = new Error(result?.error || "浏览器直连请求失败。");
    err.status = response.status;
    throw err;
  }
  return result;
}

async function copyText(text) {
  if (!text) return false;
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to legacy selection copy.
    }
  }
  if (typeof document === "undefined") return false;
  const temp = document.createElement("textarea");
  temp.value = text;
  temp.setAttribute("readonly", "");
  temp.style.position = "fixed";
  temp.style.opacity = "0";
  document.body.appendChild(temp);
  temp.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  document.body.removeChild(temp);
  return ok;
}

let mountedBrowserShare = null;

export function mountBrowserShare() {
  if (mountedBrowserShare) return mountedBrowserShare;
  if (typeof document === "undefined") return null;

  const openBtn = document.querySelector("#open-browser-share");
  const entryDot = document.querySelector("#browser-share-entry-dot");
  const backdrop = document.querySelector("#browser-share-backdrop");
  const modal = document.querySelector("#browser-share-modal");
  if (!openBtn || !backdrop || !modal) return null;

  const authKey = desktopAuthKey();
  if (!authKey) {
    openBtn.hidden = true;
    return null;
  }
  openBtn.hidden = false;

  const closeBtn = modal.querySelector("#close-browser-share");
  const modeButtons = Array.from(modal.querySelectorAll("[data-browser-share-mode]"));
  const modeDescEl = modal.querySelector("#browser-share-mode-desc");
  const allowInputEl = modal.querySelector("#browser-share-allow-input");
  const vddTipEl = modal.querySelector("#browser-share-vdd-tip");
  const vddTipTextEl = modal.querySelector("#browser-share-vdd-tip-text");
  const vddSettingsBtn = modal.querySelector("#browser-share-open-vdd");
  const toggleBtn = modal.querySelector("#browser-share-toggle");
  const errorEl = modal.querySelector("#browser-share-error");
  const feedbackEl = modal.querySelector("#browser-share-feedback");
  const activePanel = modal.querySelector("#browser-share-active");
  const statusPill = modal.querySelector("#browser-share-status-pill");
  const clientEl = modal.querySelector("#browser-share-client");
  const qrImg = modal.querySelector("#browser-share-qr-img");
  const ifaceRow = modal.querySelector("#browser-share-iface-row");
  const ifaceSelect = modal.querySelector("#browser-share-iface");
  const urlInput = modal.querySelector("#browser-share-url");
  const copyUrlBtn = modal.querySelector("#browser-share-copy-url");
  const pinCodeEl = modal.querySelector("#browser-share-pin");
  const pinHintEl = modal.querySelector("#browser-share-pin-url");

  let currentStatus = null;
  let selectedMode = "extend";
  let selectedAllowInput = defaultAllowInputForMode("extend");
  let selectedUrl = "";
  let busy = false;
  let modalOpen = false;
  let pollTimer = 0;
  let feedbackTimer = 0;

  function showError(text = "") {
    if (!errorEl) return;
    errorEl.textContent = text;
    errorEl.hidden = !text;
  }

  function showFeedback(text = "") {
    if (!feedbackEl) return;
    clearTimeout(feedbackTimer);
    feedbackEl.textContent = text;
    feedbackEl.hidden = !text;
    if (text) {
      feedbackTimer = setTimeout(() => {
        feedbackEl.textContent = "";
        feedbackEl.hidden = true;
      }, 3500);
    }
  }

  function syncModeCopy() {
    if (!modeDescEl) return;
    modeDescEl.textContent = selectedMode === "extend"
      ? "把局域网内的 iPad、平板或电脑浏览器变成第二块独立扩展屏幕，断开自动还原。"
      : "免装客户端，同局域网设备扫码或输入访问码即可用浏览器查看或操控本机画面。";
  }

  function render() {
    const enabled = Boolean(currentStatus?.enabled);
    if (entryDot) entryDot.hidden = !enabled;
    openBtn.classList.toggle("is-active", enabled);

    for (const btn of modeButtons) {
      const m = btn.dataset.browserShareMode;
      btn.setAttribute("aria-checked", String(m === selectedMode));
      btn.disabled = busy;
    }
    syncModeCopy();

    if (allowInputEl) {
      allowInputEl.checked = Boolean(selectedAllowInput);
      allowInputEl.disabled = busy;
    }

    const showVddTip = selectedMode === "extend" && currentStatus && !currentStatus.vddReady;
    if (vddTipEl) {
      vddTipEl.hidden = !showVddTip;
      if (showVddTip && vddTipTextEl) {
        const isWin = currentStatus.platform === "windows";
        vddTipTextEl.textContent = isWin
          ? "本机尚未安装虚拟显示器驱动（Parsec VDD），开启扩展副屏时将自动回退为镜像模式；可在「设置 → 被控」一键安装。"
          : "当前系统未检测到可用的虚拟显示器后端，开启无线扩展副屏时将自动回退为镜像模式。";
        if (vddSettingsBtn) vddSettingsBtn.hidden = !isWin;
      }
    }

    if (toggleBtn) {
      toggleBtn.disabled = busy;
      if (busy) {
        toggleBtn.textContent = enabled ? "正在停止…" : "正在开启…";
      } else if (enabled) {
        toggleBtn.textContent = "停止共享";
        toggleBtn.className = "btn-danger-subtle btn-sm browser-share-cta";
      } else {
        toggleBtn.textContent = selectedMode === "extend" ? "开启无线副屏" : "开启浏览器直连";
        toggleBtn.className = "btn-primary btn-sm browser-share-cta";
      }
    }

    if (activePanel) activePanel.hidden = !enabled;
    if (!enabled) return;

    const badge = formatShareStatusBadge(currentStatus);
    if (statusPill) {
      statusPill.textContent = badge.text;
      statusPill.dataset.state = badge.state;
    }
    if (clientEl) {
      const clientText = currentStatus.activeClient || "";
      clientEl.textContent = clientText;
      clientEl.hidden = !clientText;
    }

    const picked = selectEndpointURL(currentStatus, selectedUrl);
    selectedUrl = picked.url;

    if (ifaceRow && ifaceSelect) {
      ifaceRow.hidden = picked.endpoints.length < 2;
      if (picked.endpoints.length >= 2) {
        const sig = picked.endpoints.map((ep) => ep.url).join("\n");
        if (ifaceSelect.dataset.sig !== sig) {
          const frag = new DocumentFragment();
          picked.endpoints.forEach((ep, idx) => {
            const opt = document.createElement("option");
            opt.value = ep.url;
            opt.setAttribute("data-i18n-ignore", "");
            opt.textContent = buildEndpointLabel(ep, idx);
            frag.append(opt);
          });
          ifaceSelect.replaceChildren(frag);
          ifaceSelect.dataset.sig = sig;
        }
        ifaceSelect.value = picked.url;
      }
    }

    if (urlInput && urlInput.value !== picked.url) {
      urlInput.value = picked.url;
    }
    if (qrImg && picked.url && qrImg.dataset.qrUrl !== picked.url) {
      try {
        qrImg.src = renderQRSvgDataURL(picked.url, { ecc: "M" });
        qrImg.dataset.qrUrl = picked.url;
      } catch {
        qrImg.removeAttribute("src");
        qrImg.dataset.qrUrl = "";
      }
    }
    if (pinCodeEl) {
      pinCodeEl.textContent = formatPinDisplay(currentStatus.pin);
    }
    if (pinHintEl) {
      pinHintEl.textContent = picked.pinUrl || "";
    }
  }

  function applyStatus(status, syncForm = false) {
    if (!status) return;
    currentStatus = status;
    if (syncForm || status.enabled) {
      selectedMode = normalizeShareMode(status.mode);
      selectedAllowInput = Boolean(status.allowInput);
    }
    render();
    schedulePoll();
  }

  async function fetchStatus({ quiet = true, syncForm = false } = {}) {
    try {
      const snap = await webShareRequest("status", null, timeoutSignal(5000));
      applyStatus(snap, syncForm);
      if (snap.lastError && !quiet) showError(snap.lastError);
      else if (!quiet) showError("");
    } catch (err) {
      if (!quiet) showError(err?.message || "无法读取浏览器直连状态。");
    }
  }

  async function startShare(mode, allowInput) {
    if (busy) return;
    busy = true;
    showError("");
    render();
    try {
      const snap = await webShareRequest("start", { mode, allowInput }, timeoutSignal(12000));
      selectedUrl = "";
      applyStatus(snap, true);
      showFeedback(mode === "extend" ? "已开启无线扩展副屏，请用平板或手机扫码连接。" : "已开启浏览器直连，扫码或输入 6 位访问码即可连接。");
    } catch (err) {
      showError(err?.message || "开启浏览器直连失败，请重试。");
    } finally {
      busy = false;
      render();
    }
  }

  async function stopShare() {
    if (busy) return;
    busy = true;
    showError("");
    render();
    try {
      const snap = await webShareRequest("stop", {}, timeoutSignal(6000));
      selectedUrl = "";
      applyStatus(snap, false);
      showFeedback("已停止浏览器直连共享，访问链接与虚拟副屏已关闭。");
    } catch (err) {
      showError(err?.message || "停止共享失败。");
    } finally {
      busy = false;
      render();
    }
  }

  function schedulePoll() {
    clearTimeout(pollTimer);
    pollTimer = 0;
    const interval = modalOpen ? MODAL_POLL_MS : (currentStatus?.enabled ? IDLE_POLL_MS : 0);
    if (!interval) return;
    pollTimer = setTimeout(() => {
      if (!busy) void fetchStatus({ quiet: true });
      else schedulePoll();
    }, interval);
  }

  function setModalOpen(open) {
    modalOpen = Boolean(open);
    backdrop.hidden = !modalOpen;
    if (modalOpen) {
      showError("");
      void fetchStatus({ quiet: false, syncForm: Boolean(currentStatus?.enabled) });
      schedulePoll();
    } else {
      schedulePoll();
    }
  }

  openBtn.addEventListener("click", () => setModalOpen(true));
  closeBtn?.addEventListener("click", () => setModalOpen(false));
  backdrop.addEventListener("click", (ev) => {
    if (ev.target === backdrop) setModalOpen(false);
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && modalOpen && !ev.defaultPrevented) {
      ev.preventDefault();
      setModalOpen(false);
    }
  });

  for (const btn of modeButtons) {
    btn.addEventListener("click", () => {
      if (busy) return;
      const nextMode = normalizeShareMode(btn.dataset.browserShareMode);
      if (nextMode === selectedMode) return;
      selectedMode = nextMode;
      selectedAllowInput = defaultAllowInputForMode(nextMode);
      if (currentStatus?.enabled) {
        void startShare(selectedMode, selectedAllowInput);
      } else {
        render();
      }
    });
  }

  allowInputEl?.addEventListener("change", () => {
    if (busy) return;
    selectedAllowInput = Boolean(allowInputEl.checked);
    if (currentStatus?.enabled) {
      void startShare(selectedMode, selectedAllowInput);
    } else {
      render();
    }
  });

  toggleBtn?.addEventListener("click", () => {
    if (currentStatus?.enabled) {
      void stopShare();
    } else {
      void startShare(selectedMode, selectedAllowInput);
    }
  });

  ifaceSelect?.addEventListener("change", () => {
    selectedUrl = ifaceSelect.value || "";
    render();
  });

  copyUrlBtn?.addEventListener("click", async () => {
    if (!selectedUrl) return;
    const copied = await copyText(selectedUrl);
    showFeedback(copied ? "已复制局域网直连链接。" : "请手动复制链接。");
  });

  vddSettingsBtn?.addEventListener("click", () => {
    setModalOpen(false);
    const settingsBtn = document.querySelector("#open-settings");
    const hostTab = document.querySelector('[data-settings-tab="host"]');
    settingsBtn?.click();
    hostTab?.click();
  });

  // Hydrate initial state quietly so the status dot reflects any active share.
  void fetchStatus({ quiet: true, syncForm: false });

  mountedBrowserShare = {
    open() { setModalOpen(true); },
    close() { setModalOpen(false); },
    refresh() { return fetchStatus({ quiet: true }); },
  };
  return mountedBrowserShare;
}
