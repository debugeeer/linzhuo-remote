import assert from "node:assert/strict";
import test from "node:test";

import {
  buildTypeKeySteps,
  clamp01,
  computeCaptureSize,
  createDoubleEscDetector,
  evaluateHumanInputDuringAI,
  isModifierOnlyCode,
  mapPointerCoordinates,
  matchSessionDelegation,
  needsClipboardPasteForText,
  resolveKeySpec,
  shortDeviceId,
  shouldAllowBackgroundPause,
} from "./web/hub-agent.js";
import {
  DEFAULT_MCP_COMMANDS,
  buildAIInstallPrompt,
  isWindowsUserProfilePath,
  normalizeTargetOS,
  resolveCommandForOS,
} from "./web/hub-settings.js";
import { translateText } from "./web/i18n.js";

test("mapPointerCoordinates translates pixel and normalized coordinates accurately with clamping", () => {
  // Pixel coordinates with explicit frameWidth/frameHeight
  assert.deepEqual(
    mapPointerCoordinates({ x: 640, y: 360, frameWidth: 1280, frameHeight: 720, normalized: false }, 1920, 1080),
    { x: 0.5, y: 0.5, pixelX: 640, pixelY: 360 },
  );

  // Fallback to video dimensions when frameWidth/frameHeight omitted
  assert.deepEqual(
    mapPointerCoordinates({ x: 960, y: 270 }, 1920, 1080),
    { x: 0.5, y: 0.25, pixelX: 960, pixelY: 270 },
  );

  // Out-of-bounds pixels clamp cleanly to [0, 1]
  assert.deepEqual(
    mapPointerCoordinates({ x: -50, y: 9999, frameWidth: 1000, frameHeight: 500 }, 1000, 500),
    { x: 0, y: 1, pixelX: 0, pixelY: 500 },
  );

  // Normalized mode with drag toX/toY
  assert.deepEqual(
    mapPointerCoordinates({ x: 0.2, y: 0.4, toX: 1.5, toY: -0.1, normalized: true }, 1000, 500),
    { x: 0.2, y: 0.4, pixelX: 200, pixelY: 200, toX: 1, toY: 0, toPixelX: 1000, toPixelY: 0 },
  );

  // Missing dimensions in pixel mode returns null
  assert.equal(mapPointerCoordinates({ x: 100, y: 100 }, 0, 0), null);
  assert.equal(clamp01(Number.NaN), 0);
});

test("computeCaptureSize scales proportionally without upscaling", () => {
  assert.deepEqual(computeCaptureSize(2560, 1440, 1280), { width: 1280, height: 720 });
  assert.deepEqual(computeCaptureSize(1024, 768, 1280), { width: 1024, height: 768 });
  assert.equal(computeCaptureSize(0, 720, 1280), null);
});

test("key mapping resolves named keys, symbols, DOM codes, and routes Unicode to clipboard-paste", () => {
  assert.deepEqual(resolveKeySpec("enter"), { code: "Enter", shift: false });
  assert.deepEqual(resolveKeySpec("CTRL"), { code: "ControlLeft", shift: false });
  assert.deepEqual(resolveKeySpec("cmd"), { code: "MetaLeft", shift: false });
  assert.deepEqual(resolveKeySpec("up"), { code: "ArrowUp", shift: false });
  assert.deepEqual(resolveKeySpec("f12"), { code: "F12", shift: false });
  assert.deepEqual(resolveKeySpec("BracketLeft"), { code: "BracketLeft", shift: false });
  assert.deepEqual(resolveKeySpec("a"), { code: "KeyA", shift: false });
  assert.deepEqual(resolveKeySpec("A"), { code: "KeyA", shift: true });
  assert.deepEqual(resolveKeySpec("?"), { code: "Slash", shift: true });
  assert.equal(resolveKeySpec("中"), null);

  // Pure ASCII builds scan-code steps without clipboard paste
  assert.equal(needsClipboardPasteForText("Hi! 42"), false);
  const steps = buildTypeKeySteps("Hi!");
  assert.deepEqual(steps, [
    { code: "KeyH", shift: true },
    { code: "KeyI", shift: false },
    { code: "Digit1", shift: true },
  ]);

  // Chinese / Unicode or long strings automatically route to clipboard-paste
  assert.equal(needsClipboardPasteForText("你好，邻桌"), true);
  assert.equal(needsClipboardPasteForText("hello 🚀"), true);
  assert.equal(needsClipboardPasteForText("a".repeat(201)), true);
  assert.equal(buildTypeKeySteps("中文"), null);
});

test("double-Esc detector triggers within 600ms and rejects stale, repeated, modified, or interrupted presses", () => {
  const det = createDoubleEscDetector(600);

  // First Esc arms detector
  assert.equal(det.record({ code: "Escape" }, 1000), false);
  // Auto-repeat must not trigger
  assert.equal(det.record({ code: "Escape", repeat: true }, 1100), false);
  // Second Esc within 600ms triggers takeover and resets
  assert.equal(det.record({ code: "Escape" }, 1550), true);
  // Subsequent single Esc does NOT immediately re-trigger
  assert.equal(det.record({ code: "Escape" }, 1700), false);

  // Expired (> 600ms) does not trigger
  assert.equal(det.record({ code: "Escape" }, 2400), false);

  // Intervening key resets armed state
  assert.equal(det.record({ code: "KeyA" }, 2500), false);
  assert.equal(det.record({ code: "Escape" }, 2600), false);

  // Modified Ctrl+Esc resets and does not trigger
  assert.equal(det.record({ code: "Escape", ctrlKey: true }, 2700), false);
  assert.equal(det.record({ code: "Escape" }, 2800), false);
  assert.equal(det.record({ code: "Escape" }, 3100), true);
});

test("human input gating ignores passive hover/modifiers while AI runs and takes over on click or key", () => {
  const runningDeleg = { deviceId: "aabbccddeeff", paused: false };
  const pausedDeleg = { deviceId: "aabbccddeeff", paused: true };

  // Passive mouse hover / wheel during active AI: never pause, never forward
  assert.deepEqual(
    evaluateHumanInputDuringAI({ delegation: runningDeleg, inputKind: "pointermove", event: {} }),
    { mode: "ignore", pauseAI: false, blockForwarding: true, reason: "" },
  );
  assert.deepEqual(
    evaluateHumanInputDuringAI({ delegation: runningDeleg, inputKind: "wheel", event: {} }),
    { mode: "ignore", pauseAI: false, blockForwarding: true, reason: "" },
  );

  // Bare modifier keys do not interrupt AI (e.g. preparing Ctrl+Alt+Right tab switch)
  for (const mod of ["ControlLeft", "ControlRight", "AltLeft", "ShiftLeft", "MetaLeft"]) {
    assert.equal(isModifierOnlyCode(mod), true);
    assert.equal(
      evaluateHumanInputDuringAI({ delegation: runningDeleg, inputKind: "keydown", event: { code: mod } }).mode,
      "ignore",
    );
  }

  // Unmodified Escape delegates to double-Esc check
  assert.equal(
    evaluateHumanInputDuringAI({ delegation: runningDeleg, inputKind: "keydown", event: { code: "Escape" } }).mode,
    "esc-check",
  );

  // Intentional canvas click pauses AI immediately
  const clickRes = evaluateHumanInputDuringAI({ delegation: runningDeleg, inputKind: "pointerdown", event: { button: 0 } });
  assert.equal(clickRes.mode, "takeover");
  assert.equal(clickRes.pauseAI, true);

  // Intentional non-modifier key pauses AI immediately
  const keyRes = evaluateHumanInputDuringAI({ delegation: runningDeleg, inputKind: "keydown", event: { code: "KeyK" } });
  assert.equal(keyRes.mode, "takeover");
  assert.equal(keyRes.pauseAI, true);

  // When AI is paused or absent, human has 100% normal passthrough control
  assert.deepEqual(
    evaluateHumanInputDuringAI({ delegation: pausedDeleg, inputKind: "pointermove", event: {} }),
    { mode: "passthrough", pauseAI: false, blockForwarding: false, reason: "" },
  );
  assert.deepEqual(
    evaluateHumanInputDuringAI({ delegation: null, inputKind: "pointerdown", event: {} }),
    { mode: "passthrough", pauseAI: false, blockForwarding: false, reason: "" },
  );
});

test("background pause protection prevents bgPaused on delegated sessions and restores afterwards", () => {
  const fullFP = "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899";
  const otherFP = "1122334455660011223344556677889911223344556600112233445566778899";
  const delegatedSession = { key: fullFP, deviceId: fullFP, fingerprint: fullFP };
  const normalSession = { key: otherFP, deviceId: otherFP, fingerprint: otherFP };

  assert.equal(shortDeviceId(fullFP, "", ""), "aabbccddeeff");

  const activeDelegations = new Map([
    ["aabbccddeeff", { deviceId: "aabbccddeeff", caller: "eagle", paused: false }],
  ]);

  assert.ok(matchSessionDelegation(delegatedSession, activeDelegations));
  assert.equal(shouldAllowBackgroundPause(delegatedSession, activeDelegations), false);
  assert.equal(shouldAllowBackgroundPause(normalSession, activeDelegations), true);

  // Even when paused, delegated session remains protected from bgPaused until delegation ends
  activeDelegations.set("aabbccddeeff", { deviceId: "aabbccddeeff", caller: "eagle", paused: true });
  assert.equal(shouldAllowBackgroundPause(delegatedSession, activeDelegations), false);

  // Once delegation ends, normal background pause resumes
  activeDelegations.clear();
  assert.equal(shouldAllowBackgroundPause(delegatedSession, activeDelegations), true);
});

test("Hub delegation Chinese labels translate cleanly to English", () => {
  assert.equal(translateText("AI 跨机委派枢纽（Hub）", "en"), "AI Cross-Machine Delegation Hub");
  assert.equal(translateText("仅只读观屏", "en"), "Read-Only Observation");
  assert.equal(translateText("新委派默认暂停", "en"), "Auto-Pause New Delegations");
  assert.equal(translateText("暂停 AI", "en"), "Pause AI");
  assert.equal(translateText("继续 AI", "en"), "Resume AI");
  assert.equal(translateText("终止委派", "en"), "End Delegation");
  assert.equal(translateText("AI 操控中 · eagle", "en"), "AI Controlling · eagle");
  assert.equal(translateText("运行中 · :48739", "en"), "Running · :48739");
  assert.equal(translateText("输入文本 (12 字符)", "en"), "Type text (12 chars)");
  assert.equal(translateText("点击 (640, 360)", "en"), "Click (640, 360)");
  assert.equal(translateText("AI 枢纽", "en"), "AI Hub");
  assert.equal(translateText("一键授权", "en"), "Authorize");
  assert.equal(translateText("已授权", "en"), "Authorized");
  assert.equal(translateText("复制安装提示词（直接发给 AI 即可）", "en"), "Copy AI Auto-Install Prompt");
  assert.equal(translateText("AI（来自 eagle）→ pc2", "en"), "AI (from eagle) → pc2");
  assert.equal(translateText("切去查看", "en"), "Watch Live");
  assert.equal(translateText("已开启 · 本机已自动就绪", "en"), "Enabled · Local Ready");
  assert.equal(translateText("连接后可授权", "en"), "Connect First to Authorize");
});

test("buildAIInstallPrompt generates OS-aware, cross-user-safe, 100% secret-free MCP install prompts", () => {
  assert.equal(normalizeTargetOS("Windows"), "windows");
  assert.equal(normalizeTargetOS("macOS"), "darwin");
  assert.equal(normalizeTargetOS("Linux"), "linux");

  assert.equal(isWindowsUserProfilePath("C:\\Users\\eagle\\AppData\\Local\\Programs\\Linzhuo\\Linzhuo.exe"), true);
  assert.equal(isWindowsUserProfilePath("C:\\Program Files\\Linzhuo\\Linzhuo.exe"), false);
  assert.equal(isWindowsUserProfilePath("D:\\Custom\\Linzhuo.exe"), false);

  assert.equal(resolveCommandForOS("windows", "darwin", "/custom/Linzhuo"), DEFAULT_MCP_COMMANDS.windows);
  assert.equal(resolveCommandForOS("darwin", "windows", "D:\\Linzhuo\\Linzhuo.exe"), DEFAULT_MCP_COMMANDS.darwin);
  assert.equal(resolveCommandForOS("linux", "windows", "D:\\Linzhuo\\Linzhuo.exe"), DEFAULT_MCP_COMMANDS.linux);
  assert.equal(resolveCommandForOS("windows", "windows", "D:\\Custom\\Linzhuo.exe"), "D:\\Custom\\Linzhuo.exe");
  // Must NEVER leak Host's per-user Windows username path (e.g. C:\Users\eagle\...) into cross-PC prompts!
  assert.equal(
    resolveCommandForOS("windows", "windows", "C:\\Users\\eagle\\AppData\\Local\\Programs\\Linzhuo\\Linzhuo.exe"),
    DEFAULT_MCP_COMMANDS.windows,
  );

  const zhPrompt = buildAIInstallPrompt({
    os: "windows",
    hubName: "Studio-Host",
    localPlatform: "windows",
    defaultCommand: "C:\\Users\\eagle\\AppData\\Local\\Programs\\Linzhuo\\Linzhuo.exe",
    locale: "zh-CN",
  });
  assert.match(zhPrompt, /linzhuo/);
  assert.match(zhPrompt, /stdio/);
  assert.match(zhPrompt, /%LOCALAPPDATA%\\Programs\\Linzhuo\\Linzhuo\.exe/);
  assert.match(zhPrompt, /C:\\Program Files\\Linzhuo\\Linzhuo\.exe/);
  assert.doesNotMatch(zhPrompt, /Users\\eagle/i);
  assert.match(zhPrompt, /\["mcp", "--hub", "auto"\]/);
  assert.match(zhPrompt, /initialize/);
  assert.match(zhPrompt, /list_devices/);
  assert.match(zhPrompt, /Studio-Host/);
  assert.doesNotMatch(zhPrompt, /linzhuo-hub:\/\//i);
  assert.doesNotMatch(zhPrompt, /[0-9a-f]{32,}/i);

  const macPrompt = buildAIInstallPrompt({
    os: "darwin",
    hubName: "Studio-Host",
    localPlatform: "windows",
    defaultCommand: DEFAULT_MCP_COMMANDS.windows,
    locale: "en",
  });
  assert.match(macPrompt, /\/Applications\/Linzhuo\.app\/Contents\/MacOS\/Linzhuo/);
  assert.match(macPrompt, /\["mcp", "--hub", "auto"\]/);
  assert.match(macPrompt, /initialize/);
  assert.match(macPrompt, /list_devices/);
  assert.match(macPrompt, /Studio-Host/);
  assert.doesNotMatch(macPrompt, /linzhuo-hub:\/\//i);
  assert.doesNotMatch(macPrompt, /[0-9a-f]{32,}/i);
});
