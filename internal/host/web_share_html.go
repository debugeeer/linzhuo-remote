package host

// webShareClientHTML is a self-contained, zero-CDN HTML5/JS WebRTC client
// served strictly over the opt-in LAN browser share listener for iPhone,
// Android phones, iPad/tablets, and desktop browsers.
const webShareClientHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no,viewport-fit=cover">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="mobile-web-app-capable" content="yes">
<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent">
<meta name="theme-color" content="#0b0d12">
<link rel="icon" href="data:,">
<title>Linzhuo · LAN Display</title>
<style>
:root{--bg:#090b10;--panel:#141821;--line:rgba(255,255,255,.12);--ink:#f5f7fb;--muted:#9aa3b2;--accent:#0a84ff;--accent-h:#2b95ff;--ok:#30d158;--warn:#ff9f0a;--danger:#ff453a}
*{box-sizing:border-box;-webkit-tap-highlight-color:transparent}
html,body{margin:0;padding:0;width:100vw;width:100dvw;height:100vh;height:100dvh;overflow:hidden;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text","PingFang SC","Microsoft YaHei",sans-serif;-webkit-user-select:none;user-select:none;touch-action:none}
[hidden]{display:none!important}
.stage{position:fixed;inset:0;width:100vw;width:100dvw;height:100vh;height:100dvh;background:#000;overflow:hidden;touch-action:none}
.rot-frame{position:absolute;top:50%;left:50%;width:100%;height:100%;transform:translate(-50%,-50%);transition:transform .24s cubic-bezier(.22,1,.36,1);overflow:hidden;background:#000}
.rot-frame.rotated{width:100vh;width:100dvh;height:100vw;height:100dvw;transform:translate(-50%,-50%) rotate(90deg)}
.canvas-area{position:absolute;inset:0;overflow:hidden;touch-action:none;background:#000}
.zoom-layer{position:relative;width:100%;height:100%;transform-origin:center center;will-change:transform}
#v{width:100%;height:100%;object-fit:contain;background:#000;display:block;pointer-events:none}
#v.fill{object-fit:cover}
.vcursor{position:absolute;top:0;left:0;width:24px;height:24px;margin:-2px 0 0 -2px;pointer-events:none;z-index:12;transform-origin:2px 2px;filter:drop-shadow(0 2px 4px rgba(0,0,0,.7));transition:opacity .12s ease}
.vcursor.pressed svg path{fill:#5ac8fa}
.vcursor.dragging::after{content:"";position:absolute;top:-5px;left:-5px;width:16px;height:16px;border-radius:50%;border:2px solid var(--accent);background:rgba(10,132,255,.24)}
.pill-handle{pointer-events:auto;position:absolute;top:max(2px,env(safe-area-inset-top));left:50%;transform:translateX(-50%);z-index:28;width:96px;height:28px;border:0;border-radius:999px;background:transparent;display:flex;align-items:center;justify-content:center;cursor:pointer;padding:0;opacity:.62;transition:opacity .2s;touch-action:manipulation}
.pill-handle:hover,.pill-handle:active{opacity:1}
.pill-handle::after{content:"";width:44px;height:4px;border-radius:999px;background:rgba(255,255,255,.72);box-shadow:0 1px 4px rgba(0,0,0,.65)}
.stage.immersive .pill-handle{opacity:.42}
.rot-frame.rotated .pill-handle{top:max(2px,env(safe-area-inset-right))}
.pill-wrap{position:absolute;top:max(10px,env(safe-area-inset-top));left:50%;transform:translateX(-50%);z-index:32;display:flex;flex-direction:column;align-items:center;gap:6px;max-width:calc(100% - 16px - env(safe-area-inset-left) - env(safe-area-inset-right));pointer-events:none}
.rot-frame.rotated .pill-wrap{top:max(8px,env(safe-area-inset-right));max-width:calc(100% - 16px - env(safe-area-inset-top) - env(safe-area-inset-bottom))}
.pill{pointer-events:auto;display:flex;align-items:center;gap:5px;padding:5px 9px;border-radius:999px;background:rgba(16,20,28,.88);border:1px solid var(--line);-webkit-backdrop-filter:blur(14px);backdrop-filter:blur(14px);box-shadow:0 10px 30px rgba(0,0,0,.5);transition:opacity .22s ease,transform .22s ease;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch;scrollbar-width:none;touch-action:pan-x}
.pill::-webkit-scrollbar{display:none}
.pill.hidden-bar{opacity:0;transform:translateY(-150%);pointer-events:none}
.quick-keys{pointer-events:auto;display:flex;align-items:center;gap:5px;padding:4px 8px;border-radius:999px;background:rgba(16,20,28,.84);border:1px solid var(--line);-webkit-backdrop-filter:blur(12px);backdrop-filter:blur(12px);box-shadow:0 8px 22px rgba(0,0,0,.44);transition:opacity .2s ease,transform .2s ease;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch;scrollbar-width:none;touch-action:pan-x}
.quick-keys::-webkit-scrollbar{display:none}
.quick-keys.hidden-bar{opacity:0;transform:translateY(-160%);pointer-events:none}
.dot{width:8px;height:8px;border-radius:50%;background:var(--warn);flex:none}
.dot.live{background:var(--ok);box-shadow:0 0 0 3px rgba(48,209,88,.22)}
.dot.err{background:var(--danger)}
.badge{font-size:12px;font-weight:600;white-space:nowrap;color:var(--ink);padding:0 3px;flex:none}
.meta{font-size:11px;color:var(--muted);white-space:nowrap;font-variant-numeric:tabular-nums;padding:0 3px;flex:none}
.sep{width:1px;height:16px;background:var(--line);flex:none}
.pbtn{height:30px;padding:0 10px;border-radius:999px;border:1px solid rgba(255,255,255,.14);background:rgba(255,255,255,.08);color:var(--ink);font:inherit;font-size:12px;font-weight:600;white-space:nowrap;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;gap:4px;flex:none;transition:background .15s,border-color .15s;touch-action:manipulation}
.pbtn:hover{background:rgba(255,255,255,.16)}
.pbtn.on{background:rgba(10,132,255,.28);border-color:rgba(10,132,255,.68);color:#d7ebff}
.pbtn.danger{background:rgba(255,69,58,.18);border-color:rgba(255,69,58,.5);color:#ffb8b2}
.pbtn.danger:hover{background:rgba(255,69,58,.34);color:#fff}
.pbtn.locked{opacity:.72;cursor:default}
.pbtn.icon-only{padding:0 8px;min-width:28px}
.qbtn{height:28px;padding:0 10px;border-radius:999px;border:1px solid rgba(255,255,255,.13);background:rgba(255,255,255,.07);color:#e8eef9;font:inherit;font-size:11.5px;font-weight:600;white-space:nowrap;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;flex:none;transition:background .12s,border-color .12s;touch-action:manipulation}
.qbtn:active{background:rgba(10,132,255,.35);border-color:rgba(10,132,255,.7)}
.qbtn.on{background:rgba(10,132,255,.26);border-color:rgba(10,132,255,.65);color:#cfe6ff}
.zoom-fab{position:absolute;right:max(14px,env(safe-area-inset-right));bottom:max(16px,env(safe-area-inset-bottom));z-index:29;height:34px;padding:0 12px;border-radius:999px;border:1px solid rgba(10,132,255,.65);background:rgba(16,22,34,.88);color:#d7ebff;font:inherit;font-size:12px;font-weight:700;font-variant-numeric:tabular-nums;cursor:pointer;box-shadow:0 8px 20px rgba(0,0,0,.5);-webkit-backdrop-filter:blur(10px);backdrop-filter:blur(10px);touch-action:manipulation}
.rot-frame.rotated .zoom-fab{right:max(14px,env(safe-area-inset-bottom));bottom:max(14px,env(safe-area-inset-left))}
.toast{pointer-events:auto;max-width:min(90%,520px);padding:8px 14px;border-radius:12px;background:rgba(24,28,38,.94);border:1px solid rgba(255,159,10,.45);color:#ffe4b8;font-size:12.5px;line-height:1.45;text-align:center;box-shadow:0 8px 24px rgba(0,0,0,.45)}
.toast.info{border-color:rgba(10,132,255,.45);color:#d7ebff}
.ime-input{position:fixed;top:0;left:0;width:2px;height:2px;opacity:.001;font-size:16px;border:0;padding:0;margin:0;background:transparent;color:transparent;caret-color:transparent;pointer-events:none;z-index:-1}
.overlay{position:fixed;inset:0;z-index:40;display:flex;align-items:center;justify-content:center;padding:max(20px,env(safe-area-inset-top)) max(20px,env(safe-area-inset-right)) max(20px,env(safe-area-inset-bottom)) max(20px,env(safe-area-inset-left));background:radial-gradient(circle at 50% 20%,#161c2a 0%,#090b10 72%)}
.card{width:100%;max-width:390px;padding:24px 22px;border-radius:18px;background:var(--panel);border:1px solid var(--line);box-shadow:0 24px 60px rgba(0,0,0,.55);display:flex;flex-direction:column;gap:14px}
.brand{display:flex;align-items:center;gap:10px}
.logo{width:34px;height:34px;border-radius:9px;background:linear-gradient(135deg,#0a84ff,#38bdf8);display:grid;place-items:center;font-weight:800;font-size:15px;color:#fff;flex:none}
.card h1{margin:0;font-size:18px;font-weight:700;letter-spacing:-.01em}
.sub{margin:0;font-size:13px;line-height:1.5;color:var(--muted)}
.pin-form{display:flex;flex-direction:column;gap:10px}
.pin-input{width:100%;height:48px;padding:0 14px;border-radius:12px;border:1px solid rgba(255,255,255,.16);background:#0c0f16;color:var(--ink);font:inherit;font-size:24px;font-weight:700;letter-spacing:.35em;text-align:center;outline:none;-webkit-user-select:text;user-select:text}
.pin-input:focus{border-color:var(--accent);box-shadow:0 0 0 3px rgba(10,132,255,.25)}
.cta{height:44px;border:0;border-radius:12px;background:var(--accent);color:#fff;font:inherit;font-size:14.5px;font-weight:600;cursor:pointer;transition:background .15s;touch-action:manipulation}
.cta:hover{background:var(--accent-h)}
.cta:disabled{opacity:.55;cursor:wait}
.err-box{padding:10px 12px;border-radius:10px;background:rgba(255,69,58,.14);border:1px solid rgba(255,69,58,.4);color:#ffc2bc;font-size:12.5px;line-height:1.45}
.foot{font-size:11.5px;color:var(--muted);line-height:1.45}
.spinner{width:28px;height:28px;border-radius:50%;border:3px solid rgba(255,255,255,.16);border-top-color:var(--accent);animation:spin .8s linear infinite;margin:4px auto}
@keyframes spin{to{transform:rotate(360deg)}}
@media (pointer:coarse){
  .pbtn{min-height:34px;padding:0 10px;font-size:12px}
  .qbtn{min-height:32px;padding:0 9px;font-size:12px}
}
@media (max-width:480px){
  .badge,.meta,.sep{display:none}
  .pill{gap:4px;padding:5px 7px}
  .quick-keys{gap:4px;padding:4px 6px}
  .pbtn{padding:0 9px;font-size:11.5px}
  .qbtn{padding:0 8px;font-size:11.5px}
}
</style>
</head>
<body>
<div class="stage" id="stage">
  <div class="rot-frame" id="rot-frame">
    <div class="canvas-area" id="canvas-area">
      <div class="zoom-layer" id="zoom-layer">
        <video id="v" autoplay playsinline muted></video>
        <div class="vcursor" id="vcursor" hidden aria-hidden="true">
          <svg viewBox="0 0 24 24" width="24" height="24" fill="none">
            <path d="M4 2.5L4 19.5L8.6 15.2L12.1 21.8L14.9 20.4L11.4 13.8L17.6 13.8Z" fill="#ffffff" stroke="#0b0d12" stroke-width="1.8" stroke-linejoin="round"/>
          </svg>
        </div>
      </div>
    </div>

    <button id="pill-handle" class="pill-handle" type="button" aria-label="Show toolbar" hidden></button>
    <div class="pill-wrap" id="pill-wrap">
      <div class="pill" id="pill" hidden>
        <span class="dot" id="dot"></span>
        <span class="badge" id="mode-badge">Linzhuo</span>
        <span class="meta" id="stats-badge">-- fps</span>
        <span class="sep"></span>
        <button class="pbtn" id="btn-touch-mode" type="button" hidden></button>
        <button class="pbtn" id="btn-kb" type="button" hidden></button>
        <button class="pbtn" id="btn-rotate" type="button" hidden></button>
        <button class="pbtn" id="btn-fs" type="button"></button>
        <button class="pbtn" id="btn-input" type="button"></button>
        <button class="pbtn" id="btn-fit" type="button"></button>
        <button class="pbtn on" id="btn-zoom-reset" type="button" hidden></button>
        <button class="pbtn" id="btn-audio" type="button" hidden></button>
        <button class="pbtn icon-only" id="btn-qkeys" type="button" hidden aria-label="Quick keys"></button>
        <button class="pbtn danger" id="btn-disc" type="button"></button>
      </div>
      <div class="quick-keys" id="quick-keys" hidden>
        <button class="qbtn" id="qk-rclick" type="button"></button>
        <button class="qbtn" id="qk-esc" type="button">Esc</button>
        <button class="qbtn" id="qk-bksp" type="button"></button>
        <button class="qbtn" id="qk-enter" type="button"></button>
        <button class="qbtn" id="qk-tab" type="button">Tab</button>
        <button class="qbtn" id="qk-meta" type="button">Win/Cmd</button>
        <button class="qbtn" id="qk-zoom1x" type="button" title="重置缩放(1×)"></button>
      </div>
      <div class="toast" id="toast" hidden></div>
    </div>
    <button class="zoom-fab" id="zoom-reset-fab" type="button" hidden></button>
  </div>
  <audio id="a" autoplay playsinline></audio>
  <input id="ime-input" class="ime-input" type="text" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false" enterkeyhint="send" aria-label="Keyboard input">
</div>

<div class="overlay" id="overlay">
  <div class="card">
    <div class="brand">
      <div class="logo">L</div>
      <div>
        <h1 id="ov-title"></h1>
        <p class="sub" id="ov-sub"></p>
      </div>
    </div>
    <div id="ov-spin" class="spinner" hidden></div>
    <form id="pin-form" class="pin-form" hidden>
      <input id="pin-input" class="pin-input" type="text" inputmode="numeric" pattern="[0-9]*" maxlength="6" autocomplete="one-time-code" placeholder="000000">
      <button id="pin-submit" class="cta" type="submit"></button>
    </form>
    <div id="ov-err" class="err-box" hidden></div>
    <button id="ov-retry" class="cta" type="button" hidden></button>
    <p class="foot" id="ov-foot"></p>
  </div>
</div>

<script>
(() => {
  const isZH = (navigator.language || "zh").toLowerCase().startsWith("zh");
  const T = isZH ? {
    title: "邻桌 · 无线副屏 / 浏览器直连",
    subPin: "输入主机上显示的 6 位访问码即可直连，无需安装客户端。",
    subConn: "正在通过局域网 WebRTC 加密通道建立连接…",
    subDisc: "连接已断开",
    connect: "立即连接",
    reconnect: "重新连接",
    foot: "仅限当前局域网访问 · 画面与操控全程 WebRTC DTLS-SRTP 端到端加密",
    extendTag: "无线副屏",
    mirrorTag: "镜像远控",
    fit: "适应",
    fill: "铺满",
    fs: "全屏",
    exitFs: "退出全屏",
    landscape: "横屏",
    portrait: "竖屏",
    trackpad: "触控板",
    direct: "直接点",
    kb: "键盘",
    soundOff: "声音",
    soundOn: "静音",
    viewOnly: "仅观看",
    touchOn: "操控已开",
    displayOnly: "仅显示",
    disc: "断开",
    rclick: "右键",
    bksp: "退格",
    enter: "回车",
    zoomReset: "重置缩放(1×)",
    zoomResetShort: "1×",
    invalidPin: "请输入 6 位数字访问码",
    authFail: "访问码无效或链接已关闭",
    connFail: "无法建立连接，请确认两台设备在同一局域网且主机仍在共享。",
    noRtc: "当前浏览器不支持 WebRTC，请改用 Safari、Chrome 或 Edge。",
    disconnected: "已断开与主机的连接。",
    iosFsTip: "已进入沉浸模式；iOS Safari 点底部分享 →「添加到主屏幕」可实现无地址栏真全屏",
    immersiveTip: "已进入沉浸模式，点顶部横条可唤出或隐藏工具栏",
    trackpadHint: "触控板：单指滑光标 · 轻点左键 · 双点按住拖拽 · 双指轻点右键 · 双指滚动 · 捏合缩放",
    directHint: "直接触控：轻点左键 · 长按右键 · 拖拽移动 · 双指捏合缩放与平移",
  } : {
    title: "Linzhuo · Wireless Display & Direct Web",
    subPin: "Enter the 6-digit PIN shown on the host to connect with zero install.",
    subConn: "Establishing encrypted LAN WebRTC connection…",
    subDisc: "Disconnected",
    connect: "Connect",
    reconnect: "Reconnect",
    foot: "LAN-only access · End-to-end encrypted via WebRTC DTLS-SRTP",
    extendTag: "Extended Display",
    mirrorTag: "Mirror Remote",
    fit: "Fit",
    fill: "Fill",
    fs: "Fullscreen",
    exitFs: "Exit Full",
    landscape: "Landscape",
    portrait: "Portrait",
    trackpad: "Trackpad",
    direct: "Direct",
    kb: "Keyboard",
    soundOff: "Sound",
    soundOn: "Mute",
    viewOnly: "View Only",
    touchOn: "Input On",
    displayOnly: "Display Only",
    disc: "Disconnect",
    rclick: "R-Click",
    bksp: "Bksp",
    enter: "Enter",
    zoomReset: "Reset 1×",
    zoomResetShort: "1×",
    invalidPin: "Enter the 6-digit PIN",
    authFail: "Invalid PIN or sharing session closed",
    connFail: "Connection failed. Check that both devices are on the same LAN.",
    noRtc: "WebRTC is unavailable in this browser. Try Safari, Chrome, or Edge.",
    disconnected: "Disconnected from host.",
    iosFsTip: "Immersive mode active. In iOS Safari, tap Share → Add to Home Screen for true barless fullscreen.",
    immersiveTip: "Immersive mode active. Tap the top handle to show or hide the toolbar.",
    trackpadHint: "Trackpad: 1-finger move · tap left-click · double-tap-hold drag · 2-finger tap right-click · scroll & pinch zoom",
    directHint: "Direct touch: tap left-click · long-press right-click · 1-finger drag · 2-finger pinch zoom & pan",
  };

  const $ = (id) => document.getElementById(id);
  const stage = $("stage");
  const rotFrame = $("rot-frame");
  const canvasArea = $("canvas-area");
  const zoomLayer = $("zoom-layer");
  const video = $("v");
  const vcursor = $("vcursor");
  const audio = $("a");
  const imeInput = $("ime-input");
  const pill = $("pill");
  const quickKeys = $("quick-keys");
  const pillHandle = $("pill-handle");
  const dot = $("dot");
  const modeBadge = $("mode-badge");
  const statsBadge = $("stats-badge");
  const btnInput = $("btn-input");
  const btnTouchMode = $("btn-touch-mode");
  const btnKb = $("btn-kb");
  const btnRotate = $("btn-rotate");
  const btnFit = $("btn-fit");
  const btnZoomReset = $("btn-zoom-reset");
  const btnAudio = $("btn-audio");
  const btnFs = $("btn-fs");
  const btnQkeys = $("btn-qkeys");
  const btnDisc = $("btn-disc");
  const qkRclick = $("qk-rclick");
  const qkEsc = $("qk-esc");
  const qkBksp = $("qk-bksp");
  const qkEnter = $("qk-enter");
  const qkTab = $("qk-tab");
  const qkMeta = $("qk-meta");
  const qkZoom1x = $("qk-zoom1x");
  const zoomResetFab = $("zoom-reset-fab");
  const toastEl = $("toast");
  const overlay = $("overlay");
  const ovTitle = $("ov-title");
  const ovSub = $("ov-sub");
  const ovSpin = $("ov-spin");
  const pinForm = $("pin-form");
  const pinInput = $("pin-input");
  const pinSubmit = $("pin-submit");
  const ovErr = $("ov-err");
  const ovRetry = $("ov-retry");
  const ovFoot = $("ov-foot");

  ovTitle.textContent = T.title;
  pinSubmit.textContent = T.connect;
  ovRetry.textContent = T.reconnect;
  ovFoot.textContent = T.foot;
  btnDisc.textContent = T.disc;
  qkRclick.textContent = T.rclick;
  qkBksp.textContent = T.bksp;
  qkEnter.textContent = T.enter;
  qkZoom1x.textContent = T.zoomReset;

  const ua = navigator.userAgent || "";
  const isIOS = /iPhone|iPad|iPod/i.test(ua) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
  const isStandalone = Boolean(window.navigator.standalone || (window.matchMedia && window.matchMedia("(display-mode: standalone)").matches));
  const isIOSSafari = isIOS && /Safari/i.test(ua) && !/CriOS|FxiOS|EdgiOS|OPiOS|MicroMessenger/i.test(ua);
  const isCoarsePointer = Boolean(window.matchMedia && window.matchMedia("(pointer: coarse)").matches);
  const screenMinDim = Math.min((window.screen && window.screen.width) || window.innerWidth || 0, (window.screen && window.screen.height) || window.innerHeight || 0);
  const isPhoneViewport = isCoarsePointer && screenMinDim <= 600;

  const MIN_ZOOM = 1;
  const MAX_ZOOM = 4;
  const IME_SENTINEL = "\u200B";

  let shareToken = "";
  let sessionId = "";
  let serverMode = "extend";
  let hostOS = "";
  let serverAllowInput = false;
  let localInputOn = false;
  let fillMode = false;
  let audioUnmuted = false;
  let immersiveMode = false;
  let manualLandscape = false;
  let iosImmersiveTipShown = false;
  let genericImmersiveTipShown = false;
  let touchMode = isPhoneViewport ? "trackpad" : "direct";
  let quickKeysExpanded = true;
  let kbActive = false;
  let imeComposing = false;
  let lastKbBlurAt = 0;

  let zoomScale = 1;
  let panX = 0;
  let panY = 0;
  let curX = 0.5;
  let curY = 0.5;

  let pc = null;
  let ctrlDC = null;
  let ptrDC = null;
  let statsTimer = 0;
  let hideBarTimer = 0;
  let toastTimer = 0;
  let cursorPressTimer = 0;
  let pendingTapTimer = 0;
  let seq = 0;
  let lastControlSeq = 0;
  let prevStats = null;
  let disconnecting = false;

  // Read token from /w/<token> and immediately scrub URL so it is not kept in history/referrer.
  const pathMatch = location.pathname.match(/^\/w\/([A-Za-z0-9_-]{16,128})$/);
  if (pathMatch) {
    shareToken = pathMatch[1];
    try { history.replaceState(null, "", "/w"); } catch {}
  }

  function clamp(v, lo, hi) {
    return Math.min(hi, Math.max(lo, v));
  }

  function showToast(msg, info = false, duration = 7000) {
    clearTimeout(toastTimer);
    if (!msg) { toastEl.hidden = true; return; }
    toastEl.textContent = msg;
    toastEl.className = "toast" + (info ? " info" : "");
    toastEl.hidden = false;
    if (duration > 0) toastTimer = setTimeout(() => { toastEl.hidden = true; }, duration);
  }

  function isNativeFullscreen() {
    return Boolean(document.fullscreenElement || document.webkitFullscreenElement);
  }

  function isAnyFullscreen() {
    return isNativeFullscreen() || immersiveMode;
  }

  function unlockOrientation() {
    try {
      if (screen.orientation && typeof screen.orientation.unlock === "function") {
        screen.orientation.unlock();
      }
    } catch {}
  }

  function tryLockLandscape() {
    try {
      if (screen.orientation && typeof screen.orientation.lock === "function") {
        const res = screen.orientation.lock("landscape");
        if (res && typeof res.then === "function") {
          res.then(() => {
            if (manualLandscape) {
              manualLandscape = false;
              applyStageTransform();
              updateToolbar();
            }
          }).catch(() => {});
        }
      }
    } catch {}
  }

  function showOverlay(mode, errText = "") {
    overlay.hidden = false;
    pill.hidden = true;
    quickKeys.hidden = true;
    pillHandle.hidden = true;
    zoomResetFab.hidden = true;
    vcursor.hidden = true;
    ovErr.hidden = !errText;
    ovErr.textContent = errText;
    ovSpin.hidden = mode !== "connecting";
    pinForm.hidden = mode !== "pin";
    ovRetry.hidden = mode !== "retry";
    if (mode === "pin") {
      ovSub.textContent = T.subPin;
      setTimeout(() => pinInput.focus(), 50);
    } else if (mode === "connecting") {
      ovSub.textContent = T.subConn;
    } else {
      ovSub.textContent = T.subDisc;
    }
  }

  function hideBarImmediately() {
    clearTimeout(hideBarTimer);
    pill.classList.add("hidden-bar");
    quickKeys.classList.add("hidden-bar");
  }

  function showBar(autoHide = true) {
    if (pill.hidden) return;
    pill.classList.remove("hidden-bar");
    quickKeys.classList.remove("hidden-bar");
    clearTimeout(hideBarTimer);
    if (autoHide) {
      hideBarTimer = setTimeout(() => {
        pill.classList.add("hidden-bar");
        quickKeys.classList.add("hidden-bar");
      }, 3800);
    }
  }

  function inputActive() {
    return Boolean(serverAllowInput && localInputOn && ctrlDC && ctrlDC.readyState === "open");
  }

  function getStageMetrics() {
    const rect = stage.getBoundingClientRect();
    const sw = rect.width || window.innerWidth || 1;
    const sh = rect.height || window.innerHeight || 1;
    const cx = rect.left + sw / 2;
    const cy = rect.top + sh / 2;
    const frameW = manualLandscape ? sh : sw;
    const frameH = manualLandscape ? sw : sh;
    return { rect, sw, sh, cx, cy, frameW, frameH };
  }

  function getVideoBox() {
    const m = getStageMetrics();
    const vw = video.videoWidth || m.frameW;
    const vh = video.videoHeight || m.frameH;
    const fitScale = fillMode
      ? Math.max(m.frameW / vw, m.frameH / vh)
      : Math.min(m.frameW / vw, m.frameH / vh);
    const drawW = vw * fitScale;
    const drawH = vh * fitScale;
    const ox = (m.frameW - drawW) / 2;
    const oy = (m.frameH - drawH) / 2;
    return {
      cx: m.cx, cy: m.cy,
      frameW: m.frameW, frameH: m.frameH,
      drawW, drawH, ox, oy,
    };
  }

  function screenToFrameOffset(clientX, clientY, box) {
    const sx = clientX - box.cx;
    const sy = clientY - box.cy;
    if (!manualLandscape) return { rx: sx, ry: sy };
    // Inverse of CSS rotate(90deg): screenX = cx - ry, screenY = cy + rx.
    return { rx: sy, ry: -sx };
  }

  function screenDeltaToFrame(dx, dy) {
    if (!manualLandscape) return { dfx: dx, dfy: dy };
    return { dfx: dy, dfy: -dx };
  }

  function mapClientPoint(clientX, clientY) {
    const box = getVideoBox();
    if (!box.drawW || !box.drawH) return null;
    const { rx, ry } = screenToFrameOffset(clientX, clientY, box);
    const ux = (rx - panX) / zoomScale;
    const uy = (ry - panY) / zoomScale;
    const lx = ux + box.frameW / 2;
    const ly = uy + box.frameH / 2;
    return {
      x: clamp((lx - box.ox) / box.drawW, 0, 1),
      y: clamp((ly - box.oy) / box.drawH, 0, 1),
    };
  }

  function clampPan() {
    const m = getStageMetrics();
    if (zoomScale <= 1.001) {
      zoomScale = 1;
      panX = 0;
      panY = 0;
      return;
    }
    const maxX = Math.max(0, (m.frameW * (zoomScale - 1)) / 2);
    const maxY = Math.max(0, (m.frameH * (zoomScale - 1)) / 2);
    panX = clamp(panX, -maxX, maxX);
    panY = clamp(panY, -maxY, maxY);
  }

  function updateCursorVisual() {
    const show = !overlay.hidden ? false : Boolean(inputActive() && touchMode === "trackpad");
    vcursor.hidden = !show;
    if (!show) return;
    const box = getVideoBox();
    const lx = box.ox + curX * box.drawW;
    const ly = box.oy + curY * box.drawH;
    vcursor.style.left = lx.toFixed(2) + "px";
    vcursor.style.top = ly.toFixed(2) + "px";
    vcursor.style.transform = "scale(" + (1 / zoomScale).toFixed(4) + ")";
  }

  function flashCursorClick() {
    if (vcursor.hidden) return;
    vcursor.classList.add("pressed");
    clearTimeout(cursorPressTimer);
    cursorPressTimer = setTimeout(() => vcursor.classList.remove("pressed"), 140);
  }

  function followCursorPan() {
    if (zoomScale <= 1.05) return;
    const box = getVideoBox();
    const lx = box.ox + curX * box.drawW;
    const ly = box.oy + curY * box.drawH;
    const ux = lx - box.frameW / 2;
    const uy = ly - box.frameH / 2;
    const vx = ux * zoomScale + panX;
    const vy = uy * zoomScale + panY;
    const margin = 28;
    const limX = Math.max(0, box.frameW / 2 - margin);
    const limY = Math.max(0, box.frameH / 2 - margin);
    if (vx > limX) panX -= (vx - limX);
    else if (vx < -limX) panX -= (vx + limX);
    if (vy > limY) panY -= (vy - limY);
    else if (vy < -limY) panY -= (vy + limY);
    clampPan();
  }

  function updateZoomUI() {
    const zoomed = zoomScale > 1.05 && overlay.hidden;
    const label = zoomScale.toFixed(1) + "× · " + T.zoomResetShort;
    btnZoomReset.hidden = !zoomed;
    btnZoomReset.textContent = T.zoomResetShort;
    zoomResetFab.hidden = !zoomed;
    zoomResetFab.textContent = label;
    qkZoom1x.classList.toggle("on", zoomed);
    const narrow = !manualLandscape && (window.innerWidth || 0) <= 480;
    qkZoom1x.textContent = zoomed ? (zoomScale.toFixed(1) + "×→1×") : (narrow ? T.zoomResetShort : T.zoomReset);
  }

  function applyStageTransform() {
    rotFrame.classList.toggle("rotated", manualLandscape);
    clampPan();
    if (zoomScale <= 1.001 && panX === 0 && panY === 0) {
      zoomLayer.style.transform = "";
    } else {
      zoomLayer.style.transform = "translate3d(" + panX.toFixed(2) + "px," + panY.toFixed(2) + "px,0) scale(" + zoomScale.toFixed(4) + ")";
    }
    updateCursorVisual();
    updateZoomUI();
  }

  function resetZoom(keepBar = false) {
    zoomScale = 1;
    panX = 0;
    panY = 0;
    applyStageTransform();
    if (keepBar) showBar(true);
  }

  function updateToolbar() {
    modeBadge.textContent = serverMode === "extend" ? T.extendTag : T.mirrorTag;
    btnFit.textContent = fillMode ? T.fill : T.fit;
    btnFit.classList.toggle("on", fillMode);
    video.classList.toggle("fill", fillMode);

    const isFs = isAnyFullscreen();
    btnFs.textContent = isFs ? T.exitFs : T.fs;
    btnFs.classList.toggle("on", isFs);

    btnRotate.hidden = !isCoarsePointer;
    btnRotate.textContent = manualLandscape ? T.portrait : T.landscape;
    btnRotate.classList.toggle("on", manualLandscape);

    btnAudio.textContent = audioUnmuted ? T.soundOn : T.soundOff;
    btnAudio.classList.toggle("on", audioUnmuted);

    if (!serverAllowInput) {
      btnInput.textContent = T.displayOnly;
      btnInput.classList.remove("on");
      btnInput.classList.add("locked");
      btnInput.disabled = true;
    } else {
      btnInput.disabled = false;
      btnInput.classList.remove("locked");
      btnInput.textContent = localInputOn ? T.touchOn : T.viewOnly;
      btnInput.classList.toggle("on", localInputOn);
    }

    const canControl = Boolean(serverAllowInput && localInputOn);
    btnTouchMode.hidden = !canControl;
    btnTouchMode.textContent = touchMode === "trackpad" ? T.trackpad : T.direct;
    btnTouchMode.classList.toggle("on", touchMode === "trackpad");

    btnKb.hidden = !canControl;
    btnKb.textContent = T.kb;
    btnKb.classList.toggle("on", kbActive);

    const showQuickRow = Boolean(overlay.hidden && canControl && isCoarsePointer);
    btnQkeys.hidden = !showQuickRow;
    btnQkeys.textContent = quickKeysExpanded ? "▾" : "▸";
    quickKeys.hidden = !(showQuickRow && quickKeysExpanded);
    qkMeta.textContent = hostOS === "darwin" ? "Cmd" : (hostOS ? "Win" : "Win/Cmd");

    updateCursorVisual();
    updateZoomUI();
  }

  function enterImmersiveMode() {
    immersiveMode = true;
    document.documentElement.classList.add("immersive");
    stage.classList.add("immersive");
    try { window.scrollTo(0, 1); } catch {}
    hideBarImmediately();
    applyStageTransform();
    updateToolbar();
    if (isIOSSafari && !isStandalone && !iosImmersiveTipShown) {
      iosImmersiveTipShown = true;
      showToast(T.iosFsTip, true, 9000);
    } else if (!genericImmersiveTipShown) {
      genericImmersiveTipShown = true;
      showToast(T.immersiveTip, true, 4500);
    }
  }

  function exitImmersiveMode() {
    immersiveMode = false;
    document.documentElement.classList.remove("immersive");
    stage.classList.remove("immersive");
    applyStageTransform();
    updateToolbar();
    showBar(true);
  }

  function sendControl(obj) {
    if (ctrlDC && ctrlDC.readyState === "open") {
      try { ctrlDC.send(JSON.stringify(obj)); } catch {}
    }
  }

  function sendPointer(obj) {
    const ch = (ptrDC && ptrDC.readyState === "open") ? ptrDC : ctrlDC;
    if (ch && ch.readyState === "open") {
      try { ch.send(JSON.stringify(obj)); } catch {}
    }
  }

  function sendMouseClick(button, x, y) {
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button, down: true, x, y, seq });
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button, down: false, x, y, seq });
    flashCursorClick();
  }

  function tapKey(code, shift = false) {
    if (!inputActive() || !code) return;
    if (shift) sendControl({ type: "key", code: "ShiftLeft", down: true });
    sendControl({ type: "key", code, down: true });
    sendControl({ type: "key", code, down: false });
    if (shift) sendControl({ type: "key", code: "ShiftLeft", down: false });
  }

  const ASCII_TO_KEY = {
    " ": ["Space", false],
    "a": ["KeyA", false], "b": ["KeyB", false], "c": ["KeyC", false], "d": ["KeyD", false],
    "e": ["KeyE", false], "f": ["KeyF", false], "g": ["KeyG", false], "h": ["KeyH", false],
    "i": ["KeyI", false], "j": ["KeyJ", false], "k": ["KeyK", false], "l": ["KeyL", false],
    "m": ["KeyM", false], "n": ["KeyN", false], "o": ["KeyO", false], "p": ["KeyP", false],
    "q": ["KeyQ", false], "r": ["KeyR", false], "s": ["KeyS", false], "t": ["KeyT", false],
    "u": ["KeyU", false], "v": ["KeyV", false], "w": ["KeyW", false], "x": ["KeyX", false],
    "y": ["KeyY", false], "z": ["KeyZ", false],
    "A": ["KeyA", true], "B": ["KeyB", true], "C": ["KeyC", true], "D": ["KeyD", true],
    "E": ["KeyE", true], "F": ["KeyF", true], "G": ["KeyG", true], "H": ["KeyH", true],
    "I": ["KeyI", true], "J": ["KeyJ", true], "K": ["KeyK", true], "L": ["KeyL", true],
    "M": ["KeyM", true], "N": ["KeyN", true], "O": ["KeyO", true], "P": ["KeyP", true],
    "Q": ["KeyQ", true], "R": ["KeyR", true], "S": ["KeyS", true], "T": ["KeyT", true],
    "U": ["KeyU", true], "V": ["KeyV", true], "W": ["KeyW", true], "X": ["KeyX", true],
    "Y": ["KeyY", true], "Z": ["KeyZ", true],
    "0": ["Digit0", false], "1": ["Digit1", false], "2": ["Digit2", false], "3": ["Digit3", false],
    "4": ["Digit4", false], "5": ["Digit5", false], "6": ["Digit6", false], "7": ["Digit7", false],
    "8": ["Digit8", false], "9": ["Digit9", false],
    ")": ["Digit0", true], "!": ["Digit1", true], "@": ["Digit2", true], "#": ["Digit3", true],
    "$": ["Digit4", true], "%": ["Digit5", true], "^": ["Digit6", true], "&": ["Digit7", true],
    "*": ["Digit8", true], "(": ["Digit9", true],
    "-": ["Minus", false], "_": ["Minus", true],
    "=": ["Equal", false], "+": ["Equal", true],
    "[": ["BracketLeft", false], "{": ["BracketLeft", true],
    "]": ["BracketRight", false], "}": ["BracketRight", true],
    "\\": ["Backslash", false], "|": ["Backslash", true],
    ";": ["Semicolon", false], ":": ["Semicolon", true],
    "'": ["Quote", false], "\"": ["Quote", true],
    "\x60": ["Backquote", false], "~": ["Backquote", true],
    ",": ["Comma", false], "<": ["Comma", true],
    ".": ["Period", false], ">": ["Period", true],
    "/": ["Slash", false], "?": ["Slash", true],
  };

  function sendBrowserText(text) {
    if (!inputActive() || !text) return;
    const chars = Array.from(text);
    for (let i = 0; i < chars.length; i += 256) {
      const chunk = chars.slice(i, i + 256).join("");
      if (chunk) sendControl({ type: "browser-text", text: chunk });
    }
  }

  function dispatchSoftText(text) {
    if (!inputActive() || !text) return;
    if (text === "\n" || text === "\r\n" || text === "\r") {
      tapKey("Enter");
      return;
    }
    if (text === "\t") {
      tapKey("Tab");
      return;
    }
    if (text.length === 1 && Object.prototype.hasOwnProperty.call(ASCII_TO_KEY, text)) {
      const mapped = ASCII_TO_KEY[text];
      tapKey(mapped[0], mapped[1]);
      return;
    }
    sendBrowserText(text);
  }

  function resetImeInput() {
    imeInput.value = IME_SENTINEL;
    try { imeInput.setSelectionRange(1, 1); } catch {}
  }

  function closeSoftKeyboard() {
    kbActive = false;
    imeComposing = false;
    imeInput.value = "";
    if (document.activeElement === imeInput) {
      try { imeInput.blur(); } catch {}
    }
  }

  function reportViewportSize() {
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const w = Math.round(Math.max(window.innerWidth, (window.screen && window.screen.width) || 0) * dpr);
    const h = Math.round(Math.max(window.innerHeight, (window.screen && window.screen.height) || 0) * dpr);
    const winW = Math.round(window.innerWidth * dpr);
    const winH = Math.round(window.innerHeight * dpr);
    const rw = winW >= 640 ? winW : w;
    const rh = winH >= 480 ? winH : h;
    return {
      width: Math.min(3840, Math.max(640, rw & ~1)),
      height: Math.min(2160, Math.max(480, rh & ~1)),
    };
  }

  function waitIceGathering(peer) {
    if (peer.iceGatheringState === "complete") return Promise.resolve();
    return new Promise((resolve) => {
      const done = () => {
        clearTimeout(t);
        peer.removeEventListener("icegatheringstatechange", onChange);
        resolve();
      };
      const onChange = () => {
        if (peer.iceGatheringState === "complete") done();
      };
      const t = setTimeout(done, 2500);
      peer.addEventListener("icegatheringstatechange", onChange);
    });
  }

  function stopStats() {
    clearInterval(statsTimer);
    statsTimer = 0;
    prevStats = null;
  }

  function startStats() {
    stopStats();
    statsTimer = setInterval(async () => {
      if (!pc || pc.connectionState === "closed") return;
      try {
        const report = await pc.getStats();
        let fps = 0, rxPkts = 0, lost = 0, decoded = 0, dropped = 0, bytes = 0, rttMs = -1;
        report.forEach((s) => {
          if (s.type === "inbound-rtp" && s.kind === "video") {
            fps = Math.round(s.framesPerSecond || 0);
            rxPkts = s.packetsReceived || 0;
            lost = s.packetsLost || 0;
            decoded = s.framesDecoded || 0;
            dropped = s.framesDropped || 0;
            bytes = s.bytesReceived || 0;
          } else if (s.type === "candidate-pair" && s.state === "succeeded" && typeof s.currentRoundTripTime === "number") {
            rttMs = Math.round(s.currentRoundTripTime * 1000);
          }
        });
        const now = Date.now();
        let mbps = 0;
        if (prevStats && now > prevStats.at) {
          const dt = (now - prevStats.at) / 1000;
          if (!fps && decoded > prevStats.decoded) fps = Math.round((decoded - prevStats.decoded) / dt);
          mbps = Math.max(0, ((bytes - prevStats.bytes) * 8) / dt / 1e6);
        }
        prevStats = { at: now, decoded, bytes };
        statsBadge.textContent = rttMs >= 0 ? (fps + " fps · " + rttMs + " ms") : (fps + " fps");
        sendControl({
          type: "telemetry",
          res: (video.videoWidth || 0) + "x" + (video.videoHeight || 0),
          fps, rxPkts, lost, decoded, dropped, rttMs,
          mbps: Number(mbps.toFixed(2)),
          hidden: document.hidden,
          paused: video.paused,
          link: "wifi",
        });
      } catch {}
    }, 2000);
  }

  let touchState = null;

  function clearPendingTap() {
    if (pendingTapTimer) {
      clearTimeout(pendingTapTimer);
      pendingTapTimer = 0;
    }
  }

  function releaseTouchState() {
    clearPendingTap();
    if (touchState) {
      if (touchState.longTimer) clearTimeout(touchState.longTimer);
      if (touchState.holdTimer) clearTimeout(touchState.holdTimer);
      if (touchState.dragging && inputActive()) {
        const pt = touchState.lastPt || { x: curX, y: curY };
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: false, x: pt.x, y: pt.y, seq });
      }
      touchState = null;
    }
    vcursor.classList.remove("dragging");
  }

  async function disconnect(showRetry = true) {
    if (disconnecting) return;
    disconnecting = true;
    stopStats();
    releaseTouchState();
    closeSoftKeyboard();
    if (immersiveMode) {
      immersiveMode = false;
      document.documentElement.classList.remove("immersive");
      stage.classList.remove("immersive");
    }
    if (manualLandscape) manualLandscape = false;
    unlockOrientation();
    resetZoom(false);

    const sid = sessionId;
    sessionId = "";
    try { sendControl({ type: "release" }); } catch {}
    if (pc) {
      try { pc.close(); } catch {}
      pc = null;
    }
    ctrlDC = null;
    ptrDC = null;
    video.srcObject = null;
    audio.srcObject = null;
    btnAudio.hidden = true;
    if (sid && shareToken) {
      try {
        await fetch("/w/api/disconnect", {
          method: "POST",
          headers: { "Content-Type": "application/json", "Authorization": "Bearer " + shareToken },
          body: JSON.stringify({ session: sid }),
          keepalive: true,
        });
      } catch {}
    }
    disconnecting = false;
    if (showRetry) {
      showOverlay(shareToken ? "retry" : "pin", "");
    }
  }

  async function connect() {
    if (!window.RTCPeerConnection) {
      showOverlay("retry", T.noRtc);
      return;
    }
    showOverlay("connecting");
    try {
      pc = new RTCPeerConnection({ iceServers: [] });
      pc.addTransceiver("video", { direction: "recvonly" });
      pc.addTransceiver("audio", { direction: "recvonly" });
      ctrlDC = pc.createDataChannel("control", { ordered: true });
      ptrDC = pc.createDataChannel("pointer", { ordered: false, maxRetransmits: 0 });

      pc.ontrack = (ev) => {
        if (ev.track.kind === "video") {
          video.srcObject = new MediaStream([ev.track]);
          video.play().catch(() => {});
        } else if (ev.track.kind === "audio") {
          audio.srcObject = new MediaStream([ev.track]);
          audio.muted = !audioUnmuted;
          btnAudio.hidden = false;
          updateToolbar();
        }
      };

      pc.onconnectionstatechange = () => {
        if (!pc) return;
        const st = pc.connectionState;
        if (st === "connected") {
          dot.className = "dot live";
          overlay.hidden = true;
          pill.hidden = false;
          pillHandle.hidden = false;
          applyStageTransform();
          updateToolbar();
          showBar(true);
          startStats();
        } else if (st === "failed" || st === "closed") {
          dot.className = "dot err";
          if (!disconnecting) {
            void disconnect(true);
          }
        } else if (st === "disconnected") {
          dot.className = "dot";
        }
      };

      ctrlDC.onopen = () => {
        if (audioUnmuted) sendControl({ type: "audio-on" });
        updateToolbar();
      };

      ctrlDC.onmessage = (ev) => {
        let msg;
        try { msg = JSON.parse(ev.data); } catch { return; }
        if (msg.type === "capabilities" || msg.type === "display-mode") {
          if (typeof msg.inputAllowed === "boolean") {
            serverAllowInput = msg.inputAllowed;
            if (!serverAllowInput) {
              localInputOn = false;
              closeSoftKeyboard();
            }
          }
          if (typeof msg.hostOS === "string" && msg.hostOS) {
            hostOS = msg.hostOS;
          }
          if (msg.mode === "extend" || msg.displayMode === "extend") {
            serverMode = msg.extendedActive ? "extend" : (msg.extendedFallbackReason ? "mirror" : "extend");
          } else if (msg.mode === "mirror" || msg.displayMode === "mirror") {
            serverMode = "mirror";
          }
          if (msg.extendedFallbackReason) {
            showToast(msg.extendedFallbackReason, false, 9000);
          }
          updateToolbar();
        } else if ((msg.type === "error" || msg.type === "uipi-blocked") && msg.message) {
          showToast(msg.message, false, 8000);
        }
      };

      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      await waitIceGathering(pc);

      const vp = reportViewportSize();
      const resp = await fetch("/w/api/connect", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "Authorization": "Bearer " + shareToken,
        },
        body: JSON.stringify({
          preset: "auto",
          offer: pc.localDescription,
          viewerWidth: vp.width,
          viewerHeight: vp.height,
        }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) {
        if (resp.status === 401 || resp.status === 403) {
          shareToken = "";
          await disconnect(false);
          showOverlay("pin", data.error || T.authFail);
          return;
        }
        throw new Error(data.error || T.connFail);
      }
      sessionId = data.session || "";
      serverMode = data.mode || serverMode;
      serverAllowInput = Boolean(data.allowInput);
      localInputOn = serverAllowInput;
      if (data.hostName) document.title = data.hostName + " · Linzhuo";
      updateToolbar();
      await pc.setRemoteDescription(data.answer);
    } catch (err) {
      const msg = (err && err.message) ? err.message : T.connFail;
      await disconnect(false);
      showOverlay(shareToken ? "retry" : "pin", msg);
    }
  }

  pinForm.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const pin = pinInput.value.replace(/\D/g, "").slice(0, 6);
    if (pin.length !== 6) {
      ovErr.textContent = T.invalidPin;
      ovErr.hidden = false;
      return;
    }
    pinSubmit.disabled = true;
    ovErr.hidden = true;
    try {
      const resp = await fetch("/w/api/auth", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ pin }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok || !data.token) {
        ovErr.textContent = data.error || T.authFail;
        ovErr.hidden = false;
        return;
      }
      shareToken = data.token;
      serverMode = data.mode || "extend";
      serverAllowInput = Boolean(data.allowInput);
      localInputOn = serverAllowInput;
      await connect();
    } catch {
      ovErr.textContent = T.connFail;
      ovErr.hidden = false;
    } finally {
      pinSubmit.disabled = false;
    }
  });

  ovRetry.addEventListener("click", () => { void connect(); });

  btnFit.addEventListener("click", () => {
    fillMode = !fillMode;
    applyStageTransform();
    updateToolbar();
    showBar(true);
  });

  btnInput.addEventListener("click", () => {
    if (!serverAllowInput) return;
    localInputOn = !localInputOn;
    if (!localInputOn) {
      releaseTouchState();
      closeSoftKeyboard();
      sendControl({ type: "release" });
    }
    updateToolbar();
    showBar(true);
  });

  btnTouchMode.addEventListener("click", () => {
    if (!serverAllowInput || !localInputOn) return;
    releaseTouchState();
    touchMode = touchMode === "trackpad" ? "direct" : "trackpad";
    updateToolbar();
    showBar(true);
    showToast(touchMode === "trackpad" ? T.trackpadHint : T.directHint, true, 3600);
  });

  btnKb.addEventListener("pointerdown", (ev) => {
    // Prevent button tap from blurring imeInput before click toggles state.
    ev.preventDefault();
  });
  btnKb.addEventListener("click", () => {
    if (!serverAllowInput || !localInputOn) return;
    if (kbActive || document.activeElement === imeInput || (Date.now() - lastKbBlurAt < 180)) {
      closeSoftKeyboard();
      updateToolbar();
      showBar(true);
      return;
    }
    kbActive = true;
    resetImeInput();
    try {
      imeInput.focus({ preventScroll: true });
    } catch {
      imeInput.focus();
    }
    updateToolbar();
    showBar(true);
  });

  btnRotate.addEventListener("click", () => {
    releaseTouchState();
    manualLandscape = !manualLandscape;
    applyStageTransform();
    updateToolbar();
    showBar(true);
  });

  btnZoomReset.addEventListener("click", () => resetZoom(true));
  zoomResetFab.addEventListener("click", () => resetZoom(false));

  btnAudio.addEventListener("click", () => {
    audioUnmuted = !audioUnmuted;
    audio.muted = !audioUnmuted;
    if (audioUnmuted) {
      sendControl({ type: "audio-on" });
      audio.play().catch(() => {});
    } else {
      sendControl({ type: "audio-off" });
    }
    updateToolbar();
    showBar(true);
  });

  btnFs.addEventListener("click", () => {
    if (isNativeFullscreen()) {
      const exitFn = document.exitFullscreen || document.webkitExitFullscreen;
      if (exitFn) {
        try {
          const p = exitFn.call(document);
          if (p && typeof p.catch === "function") p.catch(() => {});
        } catch {}
      }
      unlockOrientation();
      updateToolbar();
      showBar(true);
      return;
    }
    if (immersiveMode) {
      exitImmersiveMode();
      return;
    }
    const fsAllowed = document.fullscreenEnabled !== false && document.webkitFullscreenEnabled !== false;
    const reqTarget = (stage.requestFullscreen || stage.webkitRequestFullscreen) ? stage : document.documentElement;
    const reqFn = fsAllowed && (reqTarget.requestFullscreen || reqTarget.webkitRequestFullscreen);
    if (reqFn) {
      try {
        const p = reqFn.call(reqTarget);
        if (p && typeof p.then === "function") {
          p.then(() => {
            tryLockLandscape();
            applyStageTransform();
            updateToolbar();
            showBar(true);
          }).catch(() => {
            enterImmersiveMode();
          });
        } else {
          tryLockLandscape();
          applyStageTransform();
          updateToolbar();
          showBar(true);
        }
        return;
      } catch {
        enterImmersiveMode();
        return;
      }
    }
    enterImmersiveMode();
  });

  btnQkeys.addEventListener("pointerdown", (ev) => { ev.preventDefault(); });
  btnQkeys.addEventListener("click", () => {
    quickKeysExpanded = !quickKeysExpanded;
    updateToolbar();
    showBar(true);
  });

  btnDisc.addEventListener("click", () => { void disconnect(true); });

  // Quick-key actions (keep soft keyboard open by preventing pointerdown blur).
  function bindQuickKey(el, fn) {
    el.addEventListener("pointerdown", (ev) => { ev.preventDefault(); });
    el.addEventListener("click", () => {
      fn();
      showBar(true);
    });
  }
  bindQuickKey(qkRclick, () => {
    if (!inputActive()) return;
    sendMouseClick(2, curX, curY);
  });
  bindQuickKey(qkEsc, () => tapKey("Escape"));
  bindQuickKey(qkBksp, () => tapKey("Backspace"));
  bindQuickKey(qkEnter, () => tapKey("Enter"));
  bindQuickKey(qkTab, () => tapKey("Tab"));
  bindQuickKey(qkMeta, () => tapKey("MetaLeft"));
  bindQuickKey(qkZoom1x, () => resetZoom(true));

  // Generous pull-handle: tap toggles bar, swipe down reveals bar; never intercepted by canvas touch handlers.
  let handleTouchStart = null;
  pillHandle.addEventListener("touchstart", (ev) => {
    ev.stopPropagation();
    if (ev.touches.length === 1) {
      handleTouchStart = { x: ev.touches[0].clientX, y: ev.touches[0].clientY };
    }
  }, { passive: true });
  pillHandle.addEventListener("touchmove", (ev) => {
    ev.stopPropagation();
    if (!handleTouchStart || ev.touches.length !== 1) return;
    const { dfy } = screenDeltaToFrame(ev.touches[0].clientX - handleTouchStart.x, ev.touches[0].clientY - handleTouchStart.y);
    if (dfy > 10) {
      showBar(true);
      handleTouchStart = null;
    }
  }, { passive: true });
  pillHandle.addEventListener("click", (ev) => {
    ev.stopPropagation();
    if (pill.classList.contains("hidden-bar")) {
      showBar(true);
    } else {
      hideBarImmediately();
    }
  });

  pill.addEventListener("pointerenter", (ev) => {
    if (ev.pointerType === "mouse" && !pill.classList.contains("hidden-bar")) showBar(false);
  });
  pill.addEventListener("pointerleave", (ev) => {
    if (ev.pointerType === "mouse" && !pill.classList.contains("hidden-bar")) showBar(true);
  });
  quickKeys.addEventListener("pointerenter", (ev) => {
    if (ev.pointerType === "mouse" && !pill.classList.contains("hidden-bar")) showBar(false);
  });
  quickKeys.addEventListener("pointerleave", (ev) => {
    if (ev.pointerType === "mouse" && !pill.classList.contains("hidden-bar")) showBar(true);
  });

  function onFullscreenChange() {
    if (!isNativeFullscreen()) {
      unlockOrientation();
    }
    applyStageTransform();
    updateToolbar();
  }
  document.addEventListener("fullscreenchange", onFullscreenChange);
  document.addEventListener("webkitfullscreenchange", onFullscreenChange);

  function onViewportChange() {
    applyStageTransform();
  }
  window.addEventListener("resize", onViewportChange);
  window.addEventListener("orientationchange", onViewportChange);
  if (window.visualViewport) {
    window.visualViewport.addEventListener("resize", onViewportChange);
  }
  video.addEventListener("loadedmetadata", updateCursorVisual);
  video.addEventListener("resize", updateCursorVisual);

  // Soft keyboard / IME input listeners.
  imeInput.addEventListener("focus", () => {
    kbActive = true;
    resetImeInput();
    updateToolbar();
  });
  imeInput.addEventListener("blur", () => {
    kbActive = false;
    imeComposing = false;
    lastKbBlurAt = Date.now();
    imeInput.value = "";
    updateToolbar();
  });
  imeInput.addEventListener("keydown", (ev) => {
    if (!inputActive()) return;
    if (ev.isComposing || imeComposing || ev.keyCode === 229) return;
    if (ev.key === "Backspace" || ev.code === "Backspace") {
      ev.preventDefault();
      tapKey("Backspace");
      resetImeInput();
    } else if (ev.key === "Enter" || ev.code === "Enter") {
      ev.preventDefault();
      tapKey("Enter");
      resetImeInput();
    } else if (ev.key === "Tab" || ev.code === "Tab") {
      ev.preventDefault();
      tapKey("Tab");
    } else if (ev.key === "Escape" || ev.code === "Escape") {
      ev.preventDefault();
      tapKey("Escape");
    }
  });
  imeInput.addEventListener("beforeinput", (ev) => {
    if (!inputActive() || imeComposing || ev.isComposing) return;
    if (ev.inputType === "deleteContentBackward") {
      ev.preventDefault();
      tapKey("Backspace");
      resetImeInput();
    } else if (ev.inputType === "insertLineBreak" || ev.inputType === "insertParagraph") {
      ev.preventDefault();
      tapKey("Enter");
      resetImeInput();
    }
  });
  imeInput.addEventListener("compositionstart", () => {
    imeComposing = true;
  });
  imeInput.addEventListener("compositionend", (ev) => {
    imeComposing = false;
    const raw = (ev.data || imeInput.value || "").replace(/\u200B/g, "");
    resetImeInput();
    if (raw) dispatchSoftText(raw);
  });
  imeInput.addEventListener("input", (ev) => {
    if (!inputActive() || imeComposing || ev.isComposing) return;
    if (ev.inputType === "deleteContentBackward") {
      tapKey("Backspace");
      resetImeInput();
      return;
    }
    const val = imeInput.value || "";
    const clean = val.replace(/\u200B/g, "");
    if (!clean && val === "") {
      tapKey("Backspace");
      resetImeInput();
      return;
    }
    if (clean) {
      resetImeInput();
      dispatchSoftText(clean);
    }
  });

  // Mouse input (desktop browsers & iPad trackpad).
  canvasArea.addEventListener("contextmenu", (ev) => ev.preventDefault());
  canvasArea.addEventListener("pointermove", (ev) => {
    const box = getVideoBox();
    const { ry } = screenToFrameOffset(ev.clientX, ev.clientY, box);
    if (ry + box.frameH / 2 <= 16) showBar(true);
    if (ev.pointerType === "touch" || !inputActive()) return;
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    curX = pt.x; curY = pt.y;
    seq++;
    sendPointer({ type: "move", x: pt.x, y: pt.y, seq, afterControl: lastControlSeq });
  });
  canvasArea.addEventListener("pointerdown", (ev) => {
    if (ev.pointerType === "touch" || !inputActive()) return;
    ev.preventDefault();
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    curX = pt.x; curY = pt.y;
    const btn = ev.button >= 0 && ev.button <= 2 ? ev.button : 0;
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button: btn, down: true, x: pt.x, y: pt.y, seq });
  });
  canvasArea.addEventListener("pointerup", (ev) => {
    if (ev.pointerType === "touch" || !inputActive()) return;
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    curX = pt.x; curY = pt.y;
    const btn = ev.button >= 0 && ev.button <= 2 ? ev.button : 0;
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button: btn, down: false, x: pt.x, y: pt.y, seq });
  });
  canvasArea.addEventListener("wheel", (ev) => {
    if (!inputActive()) return;
    ev.preventDefault();
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    curX = pt.x; curY = pt.y;
    seq++; lastControlSeq = seq;
    sendControl({ type: "wheel", deltaX: ev.deltaX, deltaY: ev.deltaY, x: pt.x, y: pt.y, seq });
  }, { passive: false });

  // Pinch-zoom + pan helper anchored to the midpoint between two fingers.
  function applyPinchPan(prevMidX, prevMidY, midX, midY, scaleRatio) {
    const box = getVideoBox();
    const prevOff = screenToFrameOffset(prevMidX, prevMidY, box);
    const curOff = screenToFrameOffset(midX, midY, box);
    const oldZoom = zoomScale;
    const newZoom = clamp(oldZoom * scaleRatio, MIN_ZOOM, MAX_ZOOM);
    const ux = (prevOff.rx - panX) / oldZoom;
    const uy = (prevOff.ry - panY) / oldZoom;
    zoomScale = newZoom;
    panX = curOff.rx - ux * newZoom;
    panY = curOff.ry - uy * newZoom;
    applyStageTransform();
  }

  function startTwoFingerGesture(ev) {
    releaseTouchState();
    const t0 = ev.touches[0];
    const t1 = ev.touches[1];
    const midX = (t0.clientX + t1.clientX) / 2;
    const midY = (t0.clientY + t1.clientY) / 2;
    const dist = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
    const directZoomPan = (touchMode === "direct" || !inputActive()) && zoomScale > 1.05;
    touchState = {
      mode: "two",
      twoMode: directZoomPan ? "pinch" : "undecided",
      startTime: Date.now(),
      midX0: midX, midY0: midY,
      prevMidX: midX, prevMidY: midY,
      dist0: dist, prevDist: dist,
      maxMidMove: 0, maxDistDelta: 0,
      pt: mapClientPoint(midX, midY),
    };
  }

  function beginTrackpadDrag(state) {
    if (state.dragging || !inputActive()) return;
    state.dragging = true;
    state.moved = true;
    vcursor.classList.add("dragging");
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button: 0, down: true, x: curX, y: curY, seq });
  }

  canvasArea.addEventListener("touchstart", (ev) => {
    if (ev.touches.length === 1) {
      const box = getVideoBox();
      const { ry } = screenToFrameOffset(ev.touches[0].clientX, ev.touches[0].clientY, box);
      if (ry + box.frameH / 2 <= 26) showBar(true);
    }
    ev.preventDefault();

    if (ev.touches.length === 2) {
      startTwoFingerGesture(ev);
      return;
    }
    if (ev.touches.length !== 1) return;

    const t = ev.touches[0];

    // View-only / display-only mode: allow local 1-finger pan when zoomed in.
    if (!inputActive()) {
      if (zoomScale > 1.05) {
        touchState = { mode: "view-pan", prevX: t.clientX, prevY: t.clientY };
      } else {
        touchState = null;
      }
      return;
    }

    if (touchMode === "trackpad") {
      const fromPendingTap = Boolean(pendingTapTimer);
      clearPendingTap();
      const state = {
        mode: "tp-single",
        startX: t.clientX, startY: t.clientY,
        prevX: t.clientX, prevY: t.clientY,
        startTime: Date.now(), prevTime: Date.now(),
        moved: false, dragging: false,
        fromPendingTap,
        holdTimer: 0,
      };
      if (fromPendingTap) {
        state.holdTimer = setTimeout(() => {
          if (touchState === state && !state.dragging) {
            beginTrackpadDrag(state);
          }
        }, 180);
      }
      touchState = state;
      return;
    }

    // Direct Touch Mode.
    const pt = mapClientPoint(t.clientX, t.clientY);
    if (!pt) return;
    curX = pt.x; curY = pt.y;
    const state = {
      mode: "direct-single",
      startX: t.clientX, startY: t.clientY,
      startPt: pt, lastPt: pt,
      moved: false, dragging: false, rightClicked: false,
      longTimer: 0,
    };
    state.longTimer = setTimeout(() => {
      if (touchState === state && !state.moved) {
        state.rightClicked = true;
        sendMouseClick(2, state.startPt.x, state.startPt.y);
      }
    }, 450);
    touchState = state;
  }, { passive: false });

  canvasArea.addEventListener("touchmove", (ev) => {
    if (!touchState) return;
    ev.preventDefault();

    if (touchState.mode === "two-ending") {
      touchState.fireRightClick = false;
      return;
    }

    if (touchState.mode === "two" && ev.touches.length === 2) {
      const t0 = ev.touches[0];
      const t1 = ev.touches[1];
      const midX = (t0.clientX + t1.clientX) / 2;
      const midY = (t0.clientY + t1.clientY) / 2;
      const dist = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
      const midMove = Math.hypot(midX - touchState.midX0, midY - touchState.midY0);
      const distDelta = Math.abs(dist - touchState.dist0);
      const totalRatio = touchState.dist0 > 10 ? dist / touchState.dist0 : 1;
      touchState.maxMidMove = Math.max(touchState.maxMidMove, midMove);
      touchState.maxDistDelta = Math.max(touchState.maxDistDelta, distDelta);

      if (touchState.twoMode === "undecided") {
        if (distDelta > 16 || Math.abs(totalRatio - 1) > 0.14) {
          touchState.twoMode = "pinch";
        } else if (midMove > 12) {
          touchState.twoMode = inputActive() ? "scroll" : "pinch";
        }
      }

      if (touchState.twoMode === "pinch") {
        const stepRatio = touchState.prevDist > 10 ? dist / touchState.prevDist : 1;
        applyPinchPan(touchState.prevMidX, touchState.prevMidY, midX, midY, stepRatio);
      } else if (touchState.twoMode === "scroll" && inputActive()) {
        const { dfx, dfy } = screenDeltaToFrame(midX - touchState.prevMidX, midY - touchState.prevMidY);
        const wx = -dfx * 2.2;
        const wy = -dfy * 2.2;
        const targetPt = touchMode === "trackpad" ? { x: curX, y: curY } : (touchState.pt || { x: curX, y: curY });
        if (Math.abs(wx) >= 1 || Math.abs(wy) >= 1) {
          seq++; lastControlSeq = seq;
          sendControl({ type: "wheel", deltaX: wx, deltaY: wy, x: targetPt.x, y: targetPt.y, seq });
        }
      }

      touchState.prevMidX = midX;
      touchState.prevMidY = midY;
      touchState.prevDist = dist;
      return;
    }

    if (touchState.mode === "view-pan" && ev.touches.length === 1) {
      const t = ev.touches[0];
      const { dfx, dfy } = screenDeltaToFrame(t.clientX - touchState.prevX, t.clientY - touchState.prevY);
      touchState.prevX = t.clientX;
      touchState.prevY = t.clientY;
      panX += dfx;
      panY += dfy;
      applyStageTransform();
      return;
    }

    if (touchState.mode === "tp-single" && ev.touches.length === 1 && inputActive()) {
      const t = ev.touches[0];
      const totalDist = Math.hypot(t.clientX - touchState.startX, t.clientY - touchState.startY);
      if (!touchState.moved && totalDist > 6) {
        touchState.moved = true;
        if (touchState.holdTimer) {
          clearTimeout(touchState.holdTimer);
          touchState.holdTimer = 0;
        }
        if (touchState.fromPendingTap && !touchState.dragging) {
          beginTrackpadDrag(touchState);
        }
      }
      if (touchState.moved || touchState.dragging) {
        const now = Date.now();
        const dt = Math.max(4, now - touchState.prevTime);
        const rawDx = t.clientX - touchState.prevX;
        const rawDy = t.clientY - touchState.prevY;
        const { dfx, dfy } = screenDeltaToFrame(rawDx, rawDy);
        const speed = Math.hypot(dfx, dfy) / dt;
        const gain = Math.min(2.6, 0.85 + Math.pow(Math.max(0, speed - 0.15), 1.15) * 1.45);
        const box = getVideoBox();
        const effW = Math.max(box.drawW, 240) * zoomScale;
        const effH = Math.max(box.drawH, 180) * zoomScale;
        curX = clamp(curX + (dfx * gain) / effW, 0, 1);
        curY = clamp(curY + (dfy * gain) / effH, 0, 1);
        followCursorPan();
        applyStageTransform();
        seq++;
        sendPointer({ type: "move", x: curX, y: curY, seq, afterControl: lastControlSeq });
        touchState.prevTime = now;
      }
      touchState.prevX = t.clientX;
      touchState.prevY = t.clientY;
      return;
    }

    if (touchState.mode === "direct-single" && ev.touches.length === 1 && inputActive()) {
      const t = ev.touches[0];
      const pt = mapClientPoint(t.clientX, t.clientY);
      if (!pt) return;
      const dist = Math.hypot(t.clientX - touchState.startX, t.clientY - touchState.startY);
      if (!touchState.moved && dist > 8) {
        touchState.moved = true;
        clearTimeout(touchState.longTimer);
        if (!touchState.rightClicked) {
          touchState.dragging = true;
          seq++; lastControlSeq = seq;
          sendControl({ type: "button", button: 0, down: true, x: touchState.startPt.x, y: touchState.startPt.y, seq });
        }
      }
      touchState.lastPt = pt;
      curX = pt.x; curY = pt.y;
      if (touchState.dragging) {
        seq++;
        sendPointer({ type: "move", x: pt.x, y: pt.y, seq, afterControl: lastControlSeq });
      }
    }
  }, { passive: false });

  function finishTouch(ev, canceled) {
    if (!touchState) return;
    ev.preventDefault();
    const st = touchState;

    if (st.mode === "two-ending") {
      if (ev.touches.length === 0) {
        if (!canceled && st.fireRightClick && inputActive()) {
          sendMouseClick(2, curX, curY);
        }
        touchState = null;
      }
      return;
    }

    if (st.mode === "two") {
      const isShortTwoTap = !canceled && st.twoMode === "undecided" &&
        touchMode === "trackpad" && inputActive() &&
        Date.now() - st.startTime < 280 && st.maxMidMove < 12 && st.maxDistDelta < 16;
      if (ev.touches.length === 0) {
        if (isShortTwoTap) sendMouseClick(2, curX, curY);
        touchState = null;
      } else {
        // Avoid turning the second lifted finger of a 2-finger gesture into a stray 1-finger drag.
        touchState = { mode: "two-ending", fireRightClick: isShortTwoTap };
      }
      return;
    }

    if (st.longTimer) clearTimeout(st.longTimer);
    if (st.holdTimer) clearTimeout(st.holdTimer);

    if (st.mode === "tp-single" && ev.touches.length === 0) {
      vcursor.classList.remove("dragging");
      if (st.dragging && inputActive()) {
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: false, x: curX, y: curY, seq });
      } else if (!canceled && !st.moved && inputActive() && Date.now() - st.startTime < 280) {
        if (st.fromPendingTap) {
          // Clean double-click.
          sendMouseClick(0, curX, curY);
          sendMouseClick(0, curX, curY);
        } else {
          // Short grace window so double-tap-and-hold drag fires without an accidental double-click.
          pendingTapTimer = setTimeout(() => {
            pendingTapTimer = 0;
            if (inputActive()) sendMouseClick(0, curX, curY);
          }, 190);
        }
      }
      touchState = null;
      return;
    }

    if (st.mode === "direct-single" && ev.touches.length === 0) {
      const pt = st.lastPt || st.startPt;
      if (st.dragging && inputActive()) {
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: false, x: pt.x, y: pt.y, seq });
      } else if (!canceled && !st.moved && !st.rightClicked && pt && inputActive()) {
        sendMouseClick(0, pt.x, pt.y);
      }
      touchState = null;
      return;
    }

    if (ev.touches.length === 0) {
      touchState = null;
    }
  }

  canvasArea.addEventListener("touchend", (ev) => finishTouch(ev, false), { passive: false });
  canvasArea.addEventListener("touchcancel", (ev) => finishTouch(ev, true), { passive: false });

  // Hardware keyboard input (laptops and iPad Magic Keyboard); skip while soft keyboard input is active.
  window.addEventListener("keydown", (ev) => {
    if (!inputActive() || !overlay.hidden || !ev.code) return;
    if (ev.target === imeInput || ev.target === pinInput) return;
    ev.preventDefault();
    sendControl({ type: "key", code: ev.code, down: true });
  });
  window.addEventListener("keyup", (ev) => {
    if (!inputActive() || !overlay.hidden || !ev.code) return;
    if (ev.target === imeInput || ev.target === pinInput) return;
    ev.preventDefault();
    sendControl({ type: "key", code: ev.code, down: false });
  });
  window.addEventListener("blur", () => {
    releaseTouchState();
    if (inputActive()) sendControl({ type: "release" });
  });
  document.addEventListener("visibilitychange", () => {
    sendControl({ type: "visibility", hidden: document.hidden });
  });
  window.addEventListener("pagehide", () => { void disconnect(false); });

  applyStageTransform();
  updateToolbar();
  if (shareToken) {
    void connect();
  } else {
    showOverlay("pin");
  }
})();
</script>
</body>
</html>
`
