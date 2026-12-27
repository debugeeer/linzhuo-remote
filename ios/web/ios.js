import { reconnectNearby } from "./host.js";
import { initMobileRemoteControls } from "./mobile.js";
import { NearbyResume } from "./nearby-resume.js";

document.body.dataset.platform = "ios";

const form = document.querySelector("#connection-form");
const inviteInput = document.querySelector("#invite");
const connectPanel = form?.closest(".settings-block");
const nativeUi = window.linzhuoPhoneHost?.ui;

function pairingMessage(text) {
  const warning = form?.querySelector("#manual-connect-error");
  if (!warning) return;
  warning.textContent = text;
  warning.hidden = !text;
}

// One-tap paste button using native UIPasteboard (avoids WebKit paste-permission flicker).
const linkRow = form?.querySelector(".link-row");
if (linkRow && inviteInput && typeof nativeUi?.readClipboard === "function") {
  const pasteBtn = document.createElement("button");
  pasteBtn.type = "button";
  pasteBtn.id = "ios-paste-invite";
  pasteBtn.className = "btn-subtle";
  pasteBtn.textContent = "粘贴";
  pasteBtn.addEventListener("click", async () => {
    pasteBtn.disabled = true;
    try {
      const res = await nativeUi.readClipboard();
      const text = typeof res?.text === "string" ? res.text.trim() : "";
      if (!prefillInvite(text)) pairingMessage("剪贴板里没有完整的邻桌配对链接。");
    } catch {
      pairingMessage("无法读取剪贴板，请长按输入框手动粘贴。");
    } finally {
      pasteBtn.disabled = false;
    }
  });
  linkRow.insertBefore(pasteBtn, linkRow.querySelector("#connect"));
}

// Enable verified-fingerprint automatic nearby reconnection on LAN.
if (window.linzhuoPhoneHost?.nearby) {
  window.linzhuoPhoneHost.resume = new NearbyResume(
    localStorage,
    reconnectNearby,
    () => !document.hidden,
    globalThis,
    "linzhuo.ios.nearbyResume.v1"
  );
  form?.addEventListener("submit", () => window.linzhuoPhoneHost.resume.forget(), true);
}

// Saved computers panel (Keychain-backed + automatic TLS 1.3 fingerprint online probe).
if (connectPanel && typeof nativeUi?.listSavedHosts === "function") {
  const savedPanel = document.createElement("section");
  savedPanel.className = "settings-block ios-saved-panel";
  savedPanel.hidden = true;
  savedPanel.innerHTML = `
    <div class="settings-block-head">
      <h3>已保存电脑</h3>
      <button id="ios-saved-refresh" type="button" class="link-btn">检测在线</button>
    </div>
    <p id="ios-saved-status" class="section-desc" role="status" hidden></p>
    <ul id="ios-saved-list" class="ios-saved-list" aria-label="已保存的电脑"></ul>
  `;
  connectPanel.before(savedPanel);

  const savedList = savedPanel.querySelector("#ios-saved-list");
  const refreshBtn = savedPanel.querySelector("#ios-saved-refresh");
  const feedback = savedPanel.querySelector("#ios-saved-status");

  function savedMessage(text) {
    feedback.textContent = text;
    feedback.hidden = !text;
  }

  function renderSavedHosts(hosts) {
    savedList.textContent = "";
    if (!Array.isArray(hosts) || hosts.length === 0) {
      savedPanel.hidden = true;
      return;
    }
    savedPanel.hidden = false;
    for (const host of hosts) {
      const li = document.createElement("li");
      li.className = "ios-saved-item";

      const meta = document.createElement("details");
      meta.className = "ios-saved-meta";

      const titleRow = document.createElement("summary");
      titleRow.className = "ios-saved-title-row";

      const nameEl = document.createElement("strong");
      nameEl.className = "ios-saved-name";
      nameEl.textContent = host.name || host.address;

      const badge = document.createElement("span");
      badge.className = "ios-saved-badge";
      badge.textContent = host.online === true ? "在线" : host.online === false ? "离线" : "检测中";
      badge.dataset.online = String(host.online === true);

      titleRow.append(nameEl, badge);

      const addrEl = document.createElement("span");
      addrEl.className = "ios-saved-addr";
      addrEl.textContent = host.address || "";

      meta.append(titleRow);
      if (host.address && host.address !== nameEl.textContent) meta.append(addrEl);

      const actions = document.createElement("div");
      actions.className = "ios-saved-actions";

      const connectBtn = document.createElement("button");
      connectBtn.type = "button";
      connectBtn.className = "btn-primary btn-xs";
      connectBtn.textContent = "连接";
      connectBtn.setAttribute("aria-label", "连接 " + nameEl.textContent);
      connectBtn.addEventListener("click", async () => {
        connectBtn.disabled = true;
        savedMessage("");
        try {
          const detail = await nativeUi.getSavedHostInvite(host.id);
          if (typeof detail?.invite === "string" && detail.invite && inviteInput && form) {
            inviteInput.type = "password";
            inviteInput.value = detail.invite;
            const addrBox = document.querySelector("#pairing-address-options");
            if (addrBox) addrBox.open = false;
            form.requestSubmit ? form.requestSubmit() : form.dispatchEvent(new Event("submit", { cancelable: true, bubbles: true }));
          } else {
            savedMessage("无法读取已保存的配对信息，请重新配对。");
          }
        } catch {
          savedMessage("无法读取已保存的配对信息，请稍后再试。");
        } finally {
          connectBtn.disabled = false;
        }
      });

      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "btn-ghost btn-xs";
      delBtn.textContent = "移除保存记录";
      delBtn.addEventListener("click", async () => {
        delBtn.disabled = true;
        try {
          const res = await nativeUi.deleteSavedHost(host.id);
          renderSavedHosts(res?.hosts || []);
          savedMessage("");
        } catch {
          savedMessage("未能移除保存记录，请稍后重试。");
        } finally {
          delBtn.disabled = false;
        }
      });

      meta.append(delBtn);
      actions.append(connectBtn);
      li.append(meta, actions);
      savedList.append(li);
    }
  }

  async function refreshSaved(probe = true) {
    refreshBtn.disabled = true;
    try {
      const res = await nativeUi.listSavedHosts(probe);
      renderSavedHosts(res?.hosts || []);
      savedMessage("");
    } catch {
      savedMessage("无法检测在线状态，请稍后重试。");
    } finally {
      refreshBtn.disabled = false;
    }
  }

  refreshBtn.addEventListener("click", () => void refreshSaved(true));
  window.addEventListener("linzhuo-ios-saved-hosts", ({ detail }) => {
    renderSavedHosts(detail?.hosts || []);
  });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) void refreshSaved(true);
  });
  void refreshSaved(true);
}

// Built-in diagnostics panel for remote testing: one-tap sanitized log copy.
if (connectPanel && typeof nativeUi?.copyDiagnostics === "function") {
  const diagPanel = document.createElement("details");
  diagPanel.className = "settings-block ios-diag-panel";
  diagPanel.innerHTML = `
    <summary>连接诊断</summary>
    <p class="section-desc">诊断日志会隐藏配对密钥。</p>
    <div class="ios-diag-actions">
      <button id="ios-copy-diag" type="button" class="btn-subtle">复制诊断日志</button>
      <button id="ios-clear-diag" type="button" class="btn-ghost">清空日志</button>
    </div>
    <p id="ios-diag-status" role="status" hidden></p>
  `;
  connectPanel.after(diagPanel);

  const copyBtn = diagPanel.querySelector("#ios-copy-diag");
  const clearBtn = diagPanel.querySelector("#ios-clear-diag");
  const statusEl = diagPanel.querySelector("#ios-diag-status");
  let statusTimer = 0;

  function showDiagStatus(text) {
    clearTimeout(statusTimer);
    statusEl.textContent = text;
    statusEl.hidden = !text;
    if (text) {
      statusTimer = setTimeout(() => { statusEl.hidden = true; }, 4000);
    }
  }

  copyBtn.addEventListener("click", async () => {
    copyBtn.disabled = true;
    try {
      const res = await nativeUi.copyDiagnostics();
      const count = Number(res?.lines) || 0;
      showDiagStatus(count > 0 ? `已复制诊断日志（共 ${count} 行，已自动隐藏配对密钥）。` : "已复制诊断日志。");
    } catch (err) {
      showDiagStatus(err instanceof Error ? err.message : "复制诊断日志失败。");
    } finally {
      copyBtn.disabled = false;
    }
  });

  clearBtn.addEventListener("click", async () => {
    clearBtn.disabled = true;
    try {
      await nativeUi.clearDiagnostics();
      showDiagStatus("已清空本机诊断日志。");
    } catch {
      showDiagStatus("清空日志失败。");
    } finally {
      clearBtn.disabled = false;
    }
  });
}

function prefillInvite(raw) {
  if (!inviteInput || typeof raw !== "string" || !raw.trim().toLowerCase().startsWith("lanremote://")) {
    return false;
  }
  inviteInput.type = "password";
  inviteInput.value = raw.trim();
  inviteInput.dispatchEvent(new Event("input", { bubbles: true }));
  inviteInput.focus();
  return true;
}

window.addEventListener("linzhuo-ios-invite", ({ detail }) => {
  prefillInvite(detail?.invite);
});
if (typeof window.linzhuoPhoneHost?.consumePendingInvite === "function") {
  prefillInvite(window.linzhuoPhoneHost.consumePendingInvite());
}

initMobileRemoteControls({
  platform: "ios",
  onKeepScreenOn: nativeUi?.keepScreenOn ? active => nativeUi.keepScreenOn(active) : null,
  onSetOrientation: nativeUi?.setOrientation ? mode => nativeUi.setOrientation(mode) : null,
  onWriteClipboard: nativeUi?.writeClipboard ? text => nativeUi.writeClipboard(text) : null,
});
