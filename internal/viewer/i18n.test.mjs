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
  // Keep legacy-host fallback SAS button intact for hosts without systemActions.
  assert.match(html, /id="hud-send-sas"/);
  for (const key of ["附近设备", "离线设备", "手动连接", "设置", "通用", "被控", "键鼠与快捷", "网络出口", "更新与诊断", "开启被控", "暂停被控", "保密屏（试用）"]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, key), `Missing translation for ${key}`);
  }
});

test("v1.0.115-v1.0.119 UI labels translate cleanly to English without residual CJK", () => {
  const labels = [
    // Topbar & navigation
    "工具",
    "工具与更多",
    "设备",
    "桌面墙",
    "多机桌面墙",
    "AI 枢纽（MCP）",
    "手动连接 / 配对链接",
    "本机日志",
    "无界漫游",
    "端口转发",
    // Card More (···) menu items
    "文件管理（无画面）",
    "远程终端",
    "端口转发…",
    "无界漫游布局…",
    "编辑备注与分组…",
    "收藏",
    "取消收藏",
    "置顶",
    "取消置顶",
    "隐藏设备",
    "取消隐藏",
    // Audio & Video Codec (4:4:4 / H.265)
    "远端静音",
    "远端声音",
    "声音开",
    "已静音",
    "立即重连当前设备",
    "锐利文字 · 4:4:4 原色模式",
    "已切换编码/色彩设置，需重连当前会话后生效",
    // File Manager preview & OS drag-drop upload
    "预览",
    "自动换行",
    "复制文本",
    "松开即可上传到当前远程目录",
    "支持拖拽本机文件直传到当前打开的远端文件夹",
    "文件过大，暂不支持预览，请直接下载",
    "暂不支持预览此文件类型",
    "文件过大（6.5 MB，图片预览上限 4 MB），暂不支持预览，请直接下载",
    "文件过大（800.0 KB，文本预览上限 512 KB），暂不支持预览，请直接下载",
    "42 行",
    "上传 report.pdf 失败 (413)",
    // Borderless KVM anti-mis-trigger controls
    "跨屏触发方式",
    "直接撞边",
    "按住 Ctrl 撞边",
    "按住 Alt 撞边",
    "边缘防误触停留",
    "四角防误触死区（避开开始菜单与关闭按钮）",
    "拖拽窗口/选字时不跨屏",
    "暂停漫游 (Ctrl+Alt+P)",
    "恢复漫游 (Ctrl+Alt+P)",
    "已设置边缘防误触停留为 120 ms。",
    "已切换跨屏触发方式为「按住 Ctrl 撞边」。",
    // Device library & host controls
    "全部",
    "已隐藏",
    "重置筛选",
    "Studio-PC 的更多操作",
    "声音来自 Studio-PC",
    "静音 · Studio-PC",
  ];

  for (const zh of labels) {
    const en = translateText(zh, "en");
    assert.notEqual(en, zh, `Label remained untranslated: ${zh}`);
    assert.doesNotMatch(en, /[\u4e00-\u9fff]/, `Residual CJK in translation for "${zh}": "${en}"`);
  }
});
