package host

// webShareClientHTML is a self-contained, zero-CDN HTML5/JS WebRTC client
// served strictly over the opt-in LAN browser share listener for iPad, Android
// tablets, phones, and laptop browsers.
const webShareClientHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no,viewport-fit=cover">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent">
<meta name="theme-color" content="#0b0d12">
<title>Linzhuo · LAN Display</title>
<style>
:root{--bg:#090b10;--panel:#141821;--line:rgba(255,255,255,.12);--ink:#f5f7fb;--muted:#9aa3b2;--accent:#0a84ff;--accent-h:#2b95ff;--ok:#30d158;--warn:#ff9f0a;--danger:#ff453a}
*{box-sizing:border-box;-webkit-tap-highlight-color:transparent}
html,body{margin:0;padding:0;width:100%;height:100%;overflow:hidden;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text","PingFang SC","Microsoft YaHei",sans-serif;-webkit-user-select:none;user-select:none;touch-action:none}
[hidden]{display:none!important}
.stage{position:fixed;inset:0;background:#000;display:flex;align-items:center;justify-content:center;overflow:hidden}
#v{width:100%;height:100%;object-fit:contain;background:#000;display:block;touch-action:none}
#v.fill{object-fit:cover}
.pill-wrap{position:fixed;top:max(10px,env(safe-area-inset-top));left:50%;transform:translateX(-50%);z-index:30;display:flex;flex-direction:column;align-items:center;gap:8px;max-width:calc(100vw - 16px);pointer-events:none}
.pill{pointer-events:auto;display:flex;align-items:center;gap:6px;padding:6px 10px;border-radius:999px;background:rgba(16,20,28,.86);border:1px solid var(--line);-webkit-backdrop-filter:blur(14px);backdrop-filter:blur(14px);box-shadow:0 10px 30px rgba(0,0,0,.48);transition:opacity .22s ease,transform .22s ease;max-width:100%;overflow-x:auto;scrollbar-width:none}
.pill::-webkit-scrollbar{display:none}
.pill.hidden-bar{opacity:0;transform:translateY(-140%);pointer-events:none}
.pill-handle{pointer-events:auto;position:fixed;top:max(4px,env(safe-area-inset-top));left:50%;transform:translateX(-50%);z-index:25;width:54px;height:18px;border:0;border-radius:999px;background:transparent;display:flex;align-items:center;justify-content:center;cursor:pointer;padding:0;opacity:.45;transition:opacity .2s}
.pill-handle:hover,.pill-handle:active{opacity:.95}
.pill-handle::after{content:"";width:36px;height:4px;border-radius:999px;background:rgba(255,255,255,.65)}
.dot{width:8px;height:8px;border-radius:50%;background:var(--warn);flex:none}
.dot.live{background:var(--ok);box-shadow:0 0 0 3px rgba(48,209,88,.22)}
.dot.err{background:var(--danger)}
.badge{font-size:12px;font-weight:600;white-space:nowrap;color:var(--ink);padding:0 4px}
.meta{font-size:11.5px;color:var(--muted);white-space:nowrap;font-variant-numeric:tabular-nums;padding:0 4px}
.sep{width:1px;height:16px;background:var(--line);flex:none}
.pbtn{height:30px;padding:0 11px;border-radius:999px;border:1px solid rgba(255,255,255,.14);background:rgba(255,255,255,.08);color:var(--ink);font:inherit;font-size:12px;font-weight:600;white-space:nowrap;cursor:pointer;display:inline-flex;align-items:center;gap:5px;transition:background .15s,border-color .15s}
.pbtn:hover{background:rgba(255,255,255,.16)}
.pbtn.on{background:rgba(10,132,255,.26);border-color:rgba(10,132,255,.65);color:#cfe6ff}
.pbtn.danger{background:rgba(255,69,58,.18);border-color:rgba(255,69,58,.5);color:#ffb8b2}
.pbtn.danger:hover{background:rgba(255,69,58,.34);color:#fff}
.pbtn.locked{opacity:.72;cursor:default}
.toast{pointer-events:auto;max-width:min(92vw,520px);padding:8px 14px;border-radius:12px;background:rgba(24,28,38,.94);border:1px solid rgba(255,159,10,.45);color:#ffe4b8;font-size:12.5px;line-height:1.45;text-align:center;box-shadow:0 8px 24px rgba(0,0,0,.45)}
.toast.info{border-color:rgba(10,132,255,.45);color:#d7ebff}
.overlay{position:fixed;inset:0;z-index:40;display:flex;align-items:center;justify-content:center;padding:20px;background:radial-gradient(circle at 50% 20%,#161c2a 0%,#090b10 72%)}
.card{width:100%;max-width:390px;padding:24px 22px;border-radius:18px;background:var(--panel);border:1px solid var(--line);box-shadow:0 24px 60px rgba(0,0,0,.55);display:flex;flex-direction:column;gap:14px}
.brand{display:flex;align-items:center;gap:10px}
.logo{width:34px;height:34px;border-radius:9px;background:linear-gradient(135deg,#0a84ff,#38bdf8);display:grid;place-items:center;font-weight:800;font-size:15px;color:#fff;flex:none}
.card h1{margin:0;font-size:18px;font-weight:700;letter-spacing:-.01em}
.sub{margin:0;font-size:13px;line-height:1.5;color:var(--muted)}
.pin-form{display:flex;flex-direction:column;gap:10px}
.pin-input{width:100%;height:48px;padding:0 14px;border-radius:12px;border:1px solid rgba(255,255,255,.16);background:#0c0f16;color:var(--ink);font:inherit;font-size:24px;font-weight:700;letter-spacing:.35em;text-align:center;outline:none;-webkit-user-select:text;user-select:text}
.pin-input:focus{border-color:var(--accent);box-shadow:0 0 0 3px rgba(10,132,255,.25)}
.cta{height:44px;border:0;border-radius:12px;background:var(--accent);color:#fff;font:inherit;font-size:14.5px;font-weight:600;cursor:pointer;transition:background .15s}
.cta:hover{background:var(--accent-h)}
.cta:disabled{opacity:.55;cursor:wait}
.err-box{padding:10px 12px;border-radius:10px;background:rgba(255,69,58,.14);border:1px solid rgba(255,69,58,.4);color:#ffc2bc;font-size:12.5px;line-height:1.45}
.foot{font-size:11.5px;color:var(--muted);line-height:1.45}
.spinner{width:28px;height:28px;border-radius:50%;border:3px solid rgba(255,255,255,.16);border-top-color:var(--accent);animation:spin .8s linear infinite;margin:4px auto}
@keyframes spin{to{transform:rotate(360deg)}}
@media (pointer:coarse){.pbtn{min-height:36px;padding:0 13px;font-size:12.5px}}
</style>
</head>
<body>
<div class="stage" id="stage">
  <video id="v" autoplay playsinline muted></video>
  <audio id="a" autoplay playsinline></audio>
</div>

<button id="pill-handle" class="pill-handle" type="button" aria-label="Show toolbar" hidden></button>
<div class="pill-wrap" id="pill-wrap">
  <div class="pill" id="pill" hidden>
    <span class="dot" id="dot"></span>
    <span class="badge" id="mode-badge">Linzhuo</span>
    <span class="meta" id="stats-badge">-- fps</span>
    <span class="sep"></span>
    <button class="pbtn" id="btn-fit" type="button"></button>
    <button class="pbtn" id="btn-audio" type="button" hidden></button>
    <button class="pbtn" id="btn-input" type="button"></button>
    <button class="pbtn" id="btn-fs" type="button"></button>
    <button class="pbtn danger" id="btn-disc" type="button"></button>
  </div>
  <div class="toast" id="toast" hidden></div>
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
    fit: "适应画面",
    fill: "铺满屏幕",
    fs: "全屏",
    exitFs: "退出全屏",
    soundOff: "开启声音",
    soundOn: "静音",
    viewOnly: "仅观看",
    touchOn: "操控已开",
    displayOnly: "仅显示",
    disc: "断开",
    invalidPin: "请输入 6 位数字访问码",
    authFail: "访问码无效或链接已关闭",
    connFail: "无法建立连接，请确认两台设备在同一局域网且主机仍在共享。",
    noRtc: "当前浏览器不支持 WebRTC，请改用 Safari、Chrome 或 Edge。",
    disconnected: "已断开与主机的连接。",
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
    exitFs: "Exit Fullscreen",
    soundOff: "Sound",
    soundOn: "Mute",
    viewOnly: "View Only",
    touchOn: "Input On",
    displayOnly: "Display Only",
    disc: "Disconnect",
    invalidPin: "Enter the 6-digit PIN",
    authFail: "Invalid PIN or sharing session closed",
    connFail: "Connection failed. Check that both devices are on the same LAN.",
    noRtc: "WebRTC is unavailable in this browser. Try Safari, Chrome, or Edge.",
    disconnected: "Disconnected from host.",
  };

  const $ = (id) => document.getElementById(id);
  const video = $("v");
  const audio = $("a");
  const stage = $("stage");
  const pill = $("pill");
  const pillHandle = $("pill-handle");
  const dot = $("dot");
  const modeBadge = $("mode-badge");
  const statsBadge = $("stats-badge");
  const btnFit = $("btn-fit");
  const btnAudio = $("btn-audio");
  const btnInput = $("btn-input");
  const btnFs = $("btn-fs");
  const btnDisc = $("btn-disc");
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

  let shareToken = "";
  let sessionId = "";
  let serverMode = "extend";
  let serverAllowInput = false;
  let localInputOn = false;
  let fillMode = false;
  let audioUnmuted = false;
  let pc = null;
  let ctrlDC = null;
  let ptrDC = null;
  let statsTimer = 0;
  let hideBarTimer = 0;
  let toastTimer = 0;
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

  function showToast(msg, info = false, duration = 7000) {
    clearTimeout(toastTimer);
    if (!msg) { toastEl.hidden = true; return; }
    toastEl.textContent = msg;
    toastEl.className = "toast" + (info ? " info" : "");
    toastEl.hidden = false;
    if (duration > 0) toastTimer = setTimeout(() => { toastEl.hidden = true; }, duration);
  }

  function showOverlay(mode, errText = "") {
    overlay.hidden = false;
    pill.hidden = true;
    pillHandle.hidden = true;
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

  function showBar(autoHide = true) {
    if (pill.hidden) return;
    pill.classList.remove("hidden-bar");
    clearTimeout(hideBarTimer);
    if (autoHide) {
      hideBarTimer = setTimeout(() => pill.classList.add("hidden-bar"), 3500);
    }
  }

  function updateToolbar() {
    modeBadge.textContent = serverMode === "extend" ? T.extendTag : T.mirrorTag;
    btnFit.textContent = fillMode ? T.fill : T.fit;
    btnFit.classList.toggle("on", fillMode);
    video.classList.toggle("fill", fillMode);

    const isFs = Boolean(document.fullscreenElement || document.webkitFullscreenElement);
    btnFs.textContent = isFs ? T.exitFs : T.fs;
    btnFs.classList.toggle("on", isFs);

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

  function inputActive() {
    return Boolean(serverAllowInput && localInputOn && ctrlDC && ctrlDC.readyState === "open");
  }

  function mapClientPoint(clientX, clientY) {
    const rect = video.getBoundingClientRect();
    const vw = video.videoWidth || rect.width;
    const vh = video.videoHeight || rect.height;
    if (!rect.width || !rect.height || !vw || !vh) return null;
    const scale = fillMode
      ? Math.max(rect.width / vw, rect.height / vh)
      : Math.min(rect.width / vw, rect.height / vh);
    const drawW = vw * scale;
    const drawH = vh * scale;
    const ox = rect.left + (rect.width - drawW) / 2;
    const oy = rect.top + (rect.height - drawH) / 2;
    const x = Math.min(1, Math.max(0, (clientX - ox) / drawW));
    const y = Math.min(1, Math.max(0, (clientY - oy) / drawH));
    return { x, y };
  }

  function reportViewportSize() {
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const w = Math.round(Math.max(window.innerWidth, window.screen?.width || 0) * dpr);
    const h = Math.round(Math.max(window.innerHeight, window.screen?.height || 0) * dpr);
    // Keep landscape orientation dimensions aligned with actual window aspect.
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

  async function disconnect(showRetry = true) {
    if (disconnecting) return;
    disconnecting = true;
    stopStats();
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
      };

      ctrlDC.onmessage = (ev) => {
        let msg;
        try { msg = JSON.parse(ev.data); } catch { return; }
        if (msg.type === "capabilities" || msg.type === "display-mode") {
          if (typeof msg.inputAllowed === "boolean") {
            serverAllowInput = msg.inputAllowed;
            if (!serverAllowInput) localInputOn = false;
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
        } else if (msg.type === "error" && msg.message) {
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
  btnFit.addEventListener("click", () => { fillMode = !fillMode; updateToolbar(); showBar(true); });
  btnInput.addEventListener("click", () => {
    if (!serverAllowInput) return;
    localInputOn = !localInputOn;
    if (!localInputOn) sendControl({ type: "release" });
    updateToolbar();
    showBar(true);
  });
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
    const isFs = Boolean(document.fullscreenElement || document.webkitFullscreenElement);
    if (isFs) {
      (document.exitFullscreen || document.webkitExitFullscreen || (() => {})).call(document);
    } else if (stage.requestFullscreen) {
      stage.requestFullscreen().catch(() => {});
    } else if (stage.webkitRequestFullscreen) {
      stage.webkitRequestFullscreen();
    } else if (video.webkitEnterFullscreen) {
      video.webkitEnterFullscreen();
    }
    showBar(true);
  });
  btnDisc.addEventListener("click", () => { void disconnect(true); });
  pillHandle.addEventListener("click", () => showBar(true));
  pill.addEventListener("pointerenter", () => showBar(false));
  pill.addEventListener("pointerleave", () => showBar(true));
  document.addEventListener("fullscreenchange", updateToolbar);
  document.addEventListener("webkitfullscreenchange", updateToolbar);

  // Mouse input (laptop/desktop browsers and iPad trackpad).
  video.addEventListener("contextmenu", (ev) => ev.preventDefault());
  video.addEventListener("pointermove", (ev) => {
    if (ev.clientY <= 14) showBar(true);
    if (ev.pointerType === "touch" || !inputActive()) return;
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    seq++;
    sendPointer({ type: "move", x: pt.x, y: pt.y, seq, afterControl: lastControlSeq });
  });
  video.addEventListener("pointerdown", (ev) => {
    if (ev.pointerType === "touch" || !inputActive()) return;
    ev.preventDefault();
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    const btn = ev.button >= 0 && ev.button <= 2 ? ev.button : 0;
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button: btn, down: true, x: pt.x, y: pt.y, seq });
  });
  video.addEventListener("pointerup", (ev) => {
    if (ev.pointerType === "touch" || !inputActive()) return;
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    const btn = ev.button >= 0 && ev.button <= 2 ? ev.button : 0;
    seq++; lastControlSeq = seq;
    sendControl({ type: "button", button: btn, down: false, x: pt.x, y: pt.y, seq });
  });
  video.addEventListener("wheel", (ev) => {
    if (!inputActive()) return;
    ev.preventDefault();
    const pt = mapClientPoint(ev.clientX, ev.clientY);
    if (!pt) return;
    seq++; lastControlSeq = seq;
    sendControl({ type: "wheel", deltaX: ev.deltaX, deltaY: ev.deltaY, x: pt.x, y: pt.y, seq });
  }, { passive: false });

  // Touch input for iPad / Android tablets & phones:
  // Tap = left click, long press = right click, 1-finger drag = left drag, 2-finger drag = scroll.
  let touchState = null;
  video.addEventListener("touchstart", (ev) => {
    if (ev.touches.length === 1 && ev.touches[0].clientY <= 24) showBar(true);
    if (!inputActive()) return;
    ev.preventDefault();
    if (ev.touches.length === 2) {
      if (touchState?.longTimer) clearTimeout(touchState.longTimer);
      if (touchState?.dragging && touchState.lastPt) {
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: false, x: touchState.lastPt.x, y: touchState.lastPt.y, seq });
      }
      const midX = (ev.touches[0].clientX + ev.touches[1].clientX) / 2;
      const midY = (ev.touches[0].clientY + ev.touches[1].clientY) / 2;
      touchState = { mode: "scroll", x: midX, y: midY, pt: mapClientPoint(midX, midY) };
      return;
    }
    if (ev.touches.length === 1) {
      const t = ev.touches[0];
      const pt = mapClientPoint(t.clientX, t.clientY);
      if (!pt) return;
      const state = {
        mode: "single",
        startX: t.clientX, startY: t.clientY,
        startPt: pt, lastPt: pt,
        moved: false, dragging: false, rightClicked: false,
        longTimer: 0,
      };
      state.longTimer = setTimeout(() => {
        if (touchState === state && !state.moved) {
          state.rightClicked = true;
          seq++; lastControlSeq = seq;
          sendControl({ type: "button", button: 2, down: true, x: state.startPt.x, y: state.startPt.y, seq });
          seq++; lastControlSeq = seq;
          sendControl({ type: "button", button: 2, down: false, x: state.startPt.x, y: state.startPt.y, seq });
        }
      }, 450);
      touchState = state;
    }
  }, { passive: false });

  video.addEventListener("touchmove", (ev) => {
    if (!inputActive() || !touchState) return;
    ev.preventDefault();
    if (touchState.mode === "scroll" && ev.touches.length === 2) {
      const midX = (ev.touches[0].clientX + ev.touches[1].clientX) / 2;
      const midY = (ev.touches[0].clientY + ev.touches[1].clientY) / 2;
      const dx = (touchState.x - midX) * 2.2;
      const dy = (touchState.y - midY) * 2.2;
      touchState.x = midX; touchState.y = midY;
      if (touchState.pt && (Math.abs(dx) >= 1 || Math.abs(dy) >= 1)) {
        seq++; lastControlSeq = seq;
        sendControl({ type: "wheel", deltaX: dx, deltaY: dy, x: touchState.pt.x, y: touchState.pt.y, seq });
      }
      return;
    }
    if (touchState.mode === "single" && ev.touches.length === 1) {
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
      if (touchState.dragging) {
        seq++;
        sendPointer({ type: "move", x: pt.x, y: pt.y, seq, afterControl: lastControlSeq });
      }
    }
  }, { passive: false });

  video.addEventListener("touchend", (ev) => {
    if (!inputActive() || !touchState) return;
    ev.preventDefault();
    if (touchState.longTimer) clearTimeout(touchState.longTimer);
    if (touchState.mode === "single" && ev.touches.length === 0) {
      const pt = touchState.lastPt || touchState.startPt;
      if (touchState.dragging) {
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: false, x: pt.x, y: pt.y, seq });
      } else if (!touchState.moved && !touchState.rightClicked && pt) {
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: true, x: pt.x, y: pt.y, seq });
        seq++; lastControlSeq = seq;
        sendControl({ type: "button", button: 0, down: false, x: pt.x, y: pt.y, seq });
      }
      touchState = null;
    } else if (ev.touches.length === 0) {
      touchState = null;
    }
  }, { passive: false });

  // Keyboard input (hardware keyboards on laptops and iPad Magic Keyboard).
  window.addEventListener("keydown", (ev) => {
    if (!inputActive() || !overlay.hidden || !ev.code) return;
    ev.preventDefault();
    sendControl({ type: "key", code: ev.code, down: true });
  });
  window.addEventListener("keyup", (ev) => {
    if (!inputActive() || !overlay.hidden || !ev.code) return;
    ev.preventDefault();
    sendControl({ type: "key", code: ev.code, down: false });
  });
  window.addEventListener("blur", () => { if (inputActive()) sendControl({ type: "release" }); });
  document.addEventListener("visibilitychange", () => {
    sendControl({ type: "visibility", hidden: document.hidden });
  });
  window.addEventListener("pagehide", () => { void disconnect(false); });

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
