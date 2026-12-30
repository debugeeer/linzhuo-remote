import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import { normalizeLangPreference, resolveLocale, translateText, ZH_TO_EN } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

test("resolveLocale respects explicit preference and system fallback", () => {
  assert.equal(normalizeLangPreference("en"), "en");
  assert.equal(normalizeLangPreference("zh-CN"), "zh-CN");
  assert.equal(normalizeLangPreference("unexpected"), "system");

  assert.equal(resolveLocale("en", ["zh-CN"]), "en");
  assert.equal(resolveLocale("zh-CN", ["en-US"]), "zh-CN");
  assert.equal(resolveLocale("system", ["zh-CN", "en-US"]), "zh-CN");
  assert.equal(resolveLocale("system", ["zh-Hant"]), "zh-CN");
  assert.equal(resolveLocale("system", ["en-US", "zh-CN"]), "en");
  assert.equal(resolveLocale("system", ["de-DE"]), "en");
  assert.equal(resolveLocale("system", []), "zh-CN");
});

test("translateText converts static UI labels and dynamic templates cleanly", () => {
  assert.equal(translateText("附近设备", "zh-CN"), "附近设备");
  assert.equal(translateText("附近设备", "en"), "Nearby Devices");
  assert.equal(translateText("  开启被控  ", "en"), "  Start Sharing  ");
  assert.equal(translateText("已记住 3 台已信任设备", "en"), "3 trusted devices remembered");
  assert.equal(translateText("已记住 1 台已信任设备", "en"), "1 trusted device remembered");
  assert.equal(translateText("发现新版 v1.0.80", "en"), "Update v1.0.80 available");
  assert.equal(translateText("本机已安装 v1.0.79", "en"), "Installed v1.0.79");
  assert.equal(translateText("eagle → pc2 局域网直传", "en"), "eagle → pc2 · Direct LAN");
  assert.equal(translateText("1 个文件夹 · 1/22 个文件 · 512 B / 2 KiB", "en"), "1 folder · 1/22 files · 512 B / 2 KiB");
  assert.equal(translateText("100.88.1.9 · 私有组网（需确认）", "en"), "100.88.1.9 · Private Mesh (Approval Required)");
  assert.equal(translateText("画面正常，继续（12 秒）", "en"), "Screen OK, continue (12s)");
  assert.equal(translateText("发送进度 65%", "en"), "Sending 65%");
  assert.equal(translateText("远端限制", "en"), "Host Restricted");
  assert.equal(translateText("已开启仅观看（防误触）", "en"), "View-Only Lock enabled");
  assert.equal(translateText("已恢复键鼠控制", "en"), "Keyboard & mouse control restored");
  assert.equal(translateText("松开即可发送文件到 Studio-PC", "en"), "Drop files to send to Studio-PC");
  assert.equal(
    translateText("当前处于仅观看模式，请先关闭仅观看后再拖放文件", "en"),
    "View-Only Lock is active; disable it before dropping files",
  );
  assert.equal(
    translateText("单次拖放文件数量超过上限（500 个），请压缩或分批发送", "en"),
    "Too many dropped files (limit 500); compress or send in smaller batches",
  );
  assert.equal(
    translateText("已发送 3 个文件（含 1 个文件夹），保存到对方Downloads/Linzhuo", "en"),
    "Sent 3 files (1 folder) to remote Downloads/Linzhuo",
  );
});

test("web index.html embeds language selector and core labels exist in dictionary", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  assert.match(html, /id="lang-settings"/);
  assert.match(html, /data-lang-value="system"/);
  assert.match(html, /data-lang-value="zh-CN"/);
  assert.match(html, /data-lang-value="en"/);
  for (const key of ["附近设备", "离线设备", "手动连接", "设置", "通用", "被控", "键鼠与快捷", "网络出口", "更新与诊断", "开启被控", "暂停被控", "保密屏（试用）"]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing translation for ${key}`);
  }
});
