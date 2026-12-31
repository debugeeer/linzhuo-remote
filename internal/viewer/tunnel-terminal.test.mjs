import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  TUNNEL_PRESETS,
  formatTrafficBytes,
  formatTunnelPeerOption,
  formatTunnelStatusSummary,
  formatTunnelUrl,
  validateTunnelForm,
} from "./web/tunnel-settings.js";
import { translateText, ZH_TO_EN } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

test("validateTunnelForm enforces port ranges, blocked ports, and duplicate localPort", () => {
  const validDev = "aabbccddeeff";
  const ok = validateTunnelForm({
    deviceId: validDev,
    localPort: "8188",
    remotePort: "8188",
    label: "ComfyUI",
    existingRules: [],
  });
  assert.equal(ok.ok, true);
  assert.deepEqual(ok.payload, {
    deviceId: validDev,
    localPort: 8188,
    remotePort: 8188,
    label: "ComfyUI",
    enabled: true,
  });

  // Privileged local port < 1024 rejected.
  assert.equal(
    validateTunnelForm({ deviceId: validDev, localPort: 80, remotePort: 80 }).ok,
    false,
  );
  // Blocked Linzhuo MCP bridge port 48738 rejected on both local and remote.
  assert.equal(
    validateTunnelForm({ deviceId: validDev, localPort: 48738, remotePort: 8188 }).ok,
    false,
  );
  assert.equal(
    validateTunnelForm({ deviceId: validDev, localPort: 9000, remotePort: 48738 }).ok,
    false,
  );
  // Duplicate localPort rejected.
  const dup = validateTunnelForm({
    deviceId: validDev,
    localPort: 8188,
    remotePort: 3000,
    existingRules: [{ localPort: 8188 }],
  });
  assert.equal(dup.ok, false);
  assert.match(dup.error, /8188/);

  // Invalid device ID rejected.
  assert.equal(
    validateTunnelForm({ deviceId: "not-hex!", localPort: 9001, remotePort: 3000 }).ok,
    false,
  );
});

test("formatTrafficBytes, formatTunnelUrl, and formatTunnelStatusSummary render clean telemetry", () => {
  assert.equal(formatTrafficBytes(0), "0 B");
  assert.equal(formatTrafficBytes(512), "512 B");
  assert.equal(formatTrafficBytes(2048), "2.0 KB");
  assert.equal(formatTrafficBytes(5 * 1024 * 1024), "5.0 MB");

  assert.equal(formatTunnelUrl(8188), "http://127.0.0.1:8188");
  assert.equal(formatTunnelUrl(0), "");

  assert.deepEqual(formatTunnelStatusSummary([]), { text: "暂无规则", state: "checking", activeCount: 0 });
  assert.deepEqual(formatTunnelStatusSummary([{ listening: true }, { listening: false }]), {
    text: "监听中 · 1 条",
    state: "ok",
    activeCount: 1,
  });
  assert.deepEqual(formatTunnelStatusSummary([{ listening: false }]), {
    text: "已保存 1 条",
    state: "checking",
    activeCount: 0,
  });
  assert.equal(TUNNEL_PRESETS.length, 4);

  assert.equal(formatTunnelPeerOption({ id: "aabbccddeeff", name: "eagle", paired: true, online: true }), "eagle · 已配对（在线）");
  assert.equal(formatTunnelPeerOption({ id: "aabbccddeeff", name: "eagle", paired: true, online: false }), "eagle · 已配对（离线）");
  assert.equal(formatTunnelPeerOption({ id: "112233445566", name: "pc2", paired: false, trustedLan: true, online: true }), "pc2 · 局域网（在线）");
});

test("index.html wires host tools policy switches, tunnels tab, terminal modal, and i18n", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");

  // Host opt-in toggles in Settings -> Host tab (allowTerminal default OFF, allowTunnel default ON).
  assert.match(html, /id="host-tools-policy-card"/);
  assert.match(html, /<input id="host-allow-terminal" type="checkbox">/);
  assert.match(html, /<input id="host-allow-tunnel" type="checkbox" checked>/);

  // Port Forwarding standalone tool modal entry & presets (moved out of Settings tabs into topbar tools menu).
  assert.match(html, /id="open-tools-menu"/);
  assert.match(html, /data-tool-action="tunnels"/);
  assert.match(html, /data-tool-pane="tunnels"/);
  assert.match(html, /data-settings-pane="tunnels"/);
  assert.doesNotMatch(html, /data-settings-tab="tunnels"/);
  assert.doesNotMatch(html, /data-settings-tab="ai-hub"/);
  for (const preset of TUNNEL_PRESETS) {
    assert.match(html, new RegExp(`data-tunnel-preset="${preset.id}"`));
  }

  // Zero-SSH terminal modal elements.
  assert.match(html, /id="terminal-backdrop"/);
  assert.match(html, /id="terminal-modal"/);
  assert.match(html, /id="terminal-banner"/);
  assert.match(html, /id="terminal-output"/);

  // Bilingual English translations exist.
  for (const zh of [
    "终端",
    "远程终端",
    "端口转发",
    "加密端口转发",
    "允许远程终端（免 SSH 命令行）",
    "允许加密端口转发",
    "被控端未开启「允许远程终端」，请先在对方设置 → 被控中开启",
    "添加并启用",
    "复制地址",
    "清屏",
    "重连",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, zh), `Missing ZH_TO_EN entry for ${zh}`);
  }

  assert.equal(translateText("监听中 · 2 条", "en"), "Listening · 2 active");
  assert.equal(translateText("已复制 http://127.0.0.1:8188", "en"), "Copied http://127.0.0.1:8188");
  assert.equal(
    translateText("本机端口 8188 已被其他转发规则占用。", "en"),
    "Local port 8188 is already used by another rule.",
  );
  assert.equal(translateText("Lab-PC · 打开远程终端", "en"), "Lab-PC · Open Remote Terminal");
  assert.equal(translateText("pc2 · 局域网（在线）", "en"), "pc2 · LAN (Online)");
  assert.equal(translateText("eagle · 已配对（离线）", "en"), "eagle · Paired (Offline)");

  const deviceLibraryJS = readFileSync(join(here, "web", "device-library.js"), "utf8");
  assert.match(deviceLibraryJS, /远程终端/);
  assert.match(deviceLibraryJS, /端口转发…/);
  assert.match(deviceLibraryJS, /无界漫游布局…/);
});
