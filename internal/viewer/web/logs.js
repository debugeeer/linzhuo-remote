// Client-side diagnostic logger and LAN multi-device log viewer modal.
import { timeoutSignal } from "./compat.js";

export function logClient(tag, message, session = "", level = "info") {
  if (typeof fetch !== "function" || !message) {
    return;
  }
  try {
    void fetch("/api/logs/client", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      keepalive: true,
      body: JSON.stringify({
        level: String(level || "info"),
        tag: String(tag || "ui"),
        session: String(session || ""),
        message: String(message),
      }),
    }).catch(() => {});
  } catch {
    // Never let diagnostic logging disrupt remote control.
  }
}

export function initializeLanLogs(desktopKey, { localOnly = false } = {}) {
  const openBtn = document?.querySelector?.(localOnly ? "#open-local-logs" : "#open-lan-logs");
  const backdrop = document?.querySelector?.("#logs-backdrop");
  const closeBtn = document?.querySelector?.("#close-logs");
  const refreshBtn = document?.querySelector?.("#logs-refresh");
  const copyBtn = document?.querySelector?.("#logs-copy");
  const downloadBtn = document?.querySelector?.("#logs-download");
  const modeSelect = document?.querySelector?.("#logs-mode");
  const tabsEl = document?.querySelector?.("#logs-tabs");
  const metaEl = document?.querySelector?.("#logs-meta");
  const contentEl = document?.querySelector?.("#logs-content");
  const feedbackEl = document?.querySelector?.("#logs-feedback");
  if (!openBtn || !backdrop || !desktopKey) {
    return;
  }

  const fetchingText = localOnly ? "正在读取本机诊断日志…" : "正在向已配对设备拉取诊断日志…";
  const refreshText = localOnly ? "刷新" : "刷新全部";
  if (localOnly) {
    openBtn.hidden = false;
    backdrop.querySelector("#logs-title").textContent = "本机诊断日志";
    tabsEl.hidden = true;
    refreshBtn.textContent = refreshText;
    copyBtn.textContent = "复制日志";
  }

  let reports = [];
  let formatted = "";
  let selectedIdx = 0;
  let loading = false;
  let feedbackTimer = 0;

  function showFeedback(text = "", isError = false) {
    if (!feedbackEl) {
      return;
    }
    clearTimeout(feedbackTimer);
    feedbackEl.textContent = text;
    feedbackEl.dataset.error = String(isError);
    feedbackEl.hidden = !text;
    if (text) {
      feedbackTimer = setTimeout(() => showFeedback(), isError ? 5000 : 2800);
    }
  }

  function renderSelected() {
    if (!tabsEl || !metaEl || !contentEl) {
      return;
    }
    if (!localOnly) {
      const frag = new DocumentFragment();
      reports.forEach((rep, idx) => {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "logs-tab";
        btn.setAttribute("aria-selected", String(idx === selectedIdx));
        const dot = document.createElement("span");
        dot.className = "logs-tab-dot";
        dot.dataset.state = rep.error ? "error" : "ok";
        const title = document.createElement("span");
        const prefix = rep.local ? "本机 · " : "";
        const ver = rep.version ? ` v${rep.version}` : "";
        title.textContent = `${prefix}${rep.device || rep.address || "设备"}${ver}`;
        btn.append(dot, title);
        btn.addEventListener("click", () => {
          selectedIdx = idx;
          renderSelected();
        });
        frag.append(btn);
      });
      tabsEl.replaceChildren(frag);
    }

    const cur = reports[selectedIdx];
    if (!cur) {
      metaEl.textContent = loading ? fetchingText : "暂无可显示的设备日志。";
      contentEl.textContent = "";
      return;
    }
    if (cur.error) {
      metaEl.textContent = `${cur.device || "远端设备"} (${cur.address || "未知地址"}) · 拉取失败`;
      contentEl.textContent = `无法获取该设备的日志：\n${cur.error}`;
      return;
    }
    const parts = [
      cur.local ? "本机" : "远端设备",
      `v${cur.version || "?"}`,
      `${cur.os || ""}/${cur.arch || ""}`.replace(/^\/|\/$/g, ""),
      cur.address || "",
      cur.link ? `网络:${cur.link}` : "",
      cur.state ? `状态:${cur.state}` : "",
      cur.serviceMode ? "系统服务" : "",
      cur.activePeer ? `当前主控:${cur.activePeer}` : "",
      cur.display ? `桌面:${cur.display}` : "",
      cur.vdd ? `虚拟屏:${cur.vdd}` : "",
      Array.isArray(cur.peers) ? `已发现${cur.peers.length}台` : "",
      `${Array.isArray(cur.lines) ? cur.lines.length : 0}/${cur.totalLines || 0}行`,
    ].filter(Boolean);
    metaEl.textContent = parts.join(" · ");
    contentEl.textContent = Array.isArray(cur.lines) && cur.lines.length > 0
      ? cur.lines.join("\n")
      : "（该设备当前暂无日志记录）";
    contentEl.scrollTop = contentEl.scrollHeight;
  }

  let requestedDevice = "";
  async function fetchLogs() {
    if (loading) {
      return;
    }
    loading = true;
    if (refreshBtn) {
      refreshBtn.disabled = true;
      refreshBtn.textContent = "读取中…";
    }
    if (modeSelect) modeSelect.disabled = true;
    if (copyBtn) copyBtn.disabled = true;
    if (downloadBtn) downloadBtn.disabled = true;
    formatted = "";
    showFeedback(fetchingText);
    renderSelected();
    try {
      const mode = modeSelect?.value === "raw" ? "raw" : "summary";
      const target = localOnly ? "local" : requestedDevice || "all";
      const lines = localOnly ? 2000 : 400;
      const response = await fetch(`/api/host/logs?target=${target}&mode=${mode}&lines=${lines}`, {
        headers: { "X-LanRemote-Desktop": desktopKey },
        signal: timeoutSignal(10000),
      });
      const result = await response.json();
      if (!response.ok) {
        throw new Error(result?.error || "读取诊断日志失败");
      }
      const prevAddr = reports[selectedIdx]?.address;
      reports = Array.isArray(result.reports) ? result.reports : [];
      formatted = typeof result.formatted === "string" ? result.formatted : "";
      const keptIdx = prevAddr ? reports.findIndex((r) => r.address === prevAddr) : -1;
      selectedIdx = keptIdx >= 0 ? keptIdx : 0;
      const okCount = reports.filter((r) => !r.error).length;
      if (!localOnly && reports.length === 1 && reports[0].local && reports[0].peers?.length) {
        showFeedback("仅有本机日志。读取附近设备的日志需要机主配对。");
        return;
      }
      showFeedback(localOnly ? "已读取本机诊断日志" : `已拉取 ${okCount}/${reports.length} 台设备日志`);
    } catch (error) {
      showFeedback(error instanceof Error && error.message ? error.message : "读取诊断日志失败", true);
    } finally {
      loading = false;
      if (refreshBtn) {
        refreshBtn.disabled = false;
        refreshBtn.textContent = refreshText;
      }
      if (modeSelect) modeSelect.disabled = false;
      if (copyBtn) copyBtn.disabled = !formatted;
      if (downloadBtn) downloadBtn.disabled = !formatted;
      renderSelected();
    }
  }

  function setOpen(open) {
    backdrop.hidden = !open;
    if (open) {
      void fetchLogs();
    }
  }

  function showSource(id) {
    if (loading) return;
    reports = [];
    formatted = "";
    selectedIdx = 0;
    requestedDevice = id;
    setOpen(true);
  }
  if (!localOnly) window.addEventListener("linzhuo:device-log", event => {
    const id = event.detail?.id;
    if (/^[a-f0-9]{64}$/.test(id)) showSource(id);
  });
  openBtn.addEventListener("click", () => showSource(""));
  closeBtn?.addEventListener("click", () => setOpen(false));
  backdrop.addEventListener("click", (event) => {
    if (event.target === backdrop) {
      setOpen(false);
    }
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && !backdrop.hidden) {
      setOpen(false);
    }
  }, true);
  refreshBtn?.addEventListener("click", () => void fetchLogs());
  modeSelect?.addEventListener("change", () => void fetchLogs());
  copyBtn?.addEventListener("click", async () => {
    if (!formatted) {
      showFeedback("暂无可复制的日志", true);
      return;
    }
    try {
      if (typeof window.lanremoteClipboard === "function") {
        const supportsReport = reports.some((r) => r.local && (r.os === "windows" || r.os === "darwin"));
        await window.lanremoteClipboard(supportsReport ? "write-report" : "write", formatted, desktopKey);
      } else {
        await navigator.clipboard.writeText(formatted);
      }
      showFeedback(localOnly || reports.length === 1 ? "已复制本机诊断日志到剪贴板" : "已复制本次读取的诊断日志到剪贴板");
    } catch {
      logClient("logs", "copy failed bytes=" + new TextEncoder().encode(formatted).length, "", "error");
      showFeedback("无法写入剪贴板，请重试或导出报告。", true);
    }
  });
  downloadBtn?.addEventListener("click", () => {
    if (!formatted) {
      showFeedback("暂无可导出的日志", true);
      return;
    }
    const blob = new Blob([formatted], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    a.href = url;
    a.download = `linzhuo-${localOnly ? "local" : "lan"}-logs-${stamp}.txt`;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    showFeedback(localOnly || reports.length === 1 ? "已导出本机诊断日志报告" : "已导出本次读取的诊断日志报告");
  });
}
