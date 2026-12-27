// The desktop and service update independently. A running desktop alone
// doesn't tell us which request policy is installed on the service.
export function unattendedNetworkNote(status) {
  const version = /^(\d+)\.(\d+)\.(\d+)(?:\.\d+)?$/.exec(status.serviceVersion || "");
  if (status.state === "starting" || !version) {
    return "正在核对无人值守服务版本。关闭服务后可修改网络范围。";
  }
  if (+version[1] === 0 || (+version[1] === 1 && +version[2] === 0 && +version[3] < 18)) {
    return "本机无人值守服务版本较旧，连接时可能需要确认。请在安装程序中勾选同步升级无人值守服务。";
  }
  return "允许范围内的同网段有线或 Wi-Fi 直连设备可直接控制本机，无需逐次确认。请只在可信网络开启。关闭服务后可修改网络范围。";
}

// The invitation carries a bearer token. Only use its endpoint in diagnostics.
export function pairingEndpoint(invite) {
  try {
    const url = new URL(invite);
    return url.protocol === "lanremote:" && url.port ? url.host : "";
  } catch {
    // WHATWG URL does not accept interface zones on IPv6 literals.
    return /^lanremote:\/\/(\[[a-f\d:.]+%25[A-Za-z\d_.~-]+\]:\d+)(?:\?|$)/i.exec(invite)?.[1] || "";
  }
}

export function pairingFingerprint(invite) {
  if (!invite.startsWith("lanremote://")) return "";
  const query = invite.indexOf("?");
  if (query < 0) return "";
  const fingerprints = new URLSearchParams(invite.slice(query + 1)).getAll("fp");
  return fingerprints.length === 1 && /^[\da-f]{64}$/i.test(fingerprints[0]) ? fingerprints[0].toLowerCase() : "";
}

export function reconnectDevice(entry, deviceList) {
  const fingerprint = String(entry.fingerprint || entry.oldDeviceId || "").toLowerCase();
  if (!/^[\da-f]{64}$/.test(fingerprint)) return null;
  return deviceList.find((device) => device.id?.toLowerCase() === fingerprint) || null;
}

// One request remains in flight through signaling, ICE and first frame.
// Never interpret the return of setRemoteDescription() as a live session.
export function updateReconnectAttempt(entry, now = Date.now()) {
  const controller = new AbortController();
  let resolve;
  const outcome = new Promise(done => { resolve = done; });
  let settled = false;
  const finish = result => {
    if (settled) return;
    settled = true;
    clearTimeout(timer);
    resolve(result);
    if (result === "stop") controller.abort();
  };
  const timer = setTimeout(() => finish("stop"), Math.max(0, entry.expiresAt - now));
  return {
    signal: controller.signal, outcome, finish,
    ready(session) {
      if (entry.fingerprint === session.fingerprint && session.hasFrame &&
          session.peer.connectionState === "connected" && session.control.readyState === "open" &&
          session.recoveryTimer == null) finish("ready");
    },
  };
}

export function retryUpdateReconnect(entry, result, now = Date.now()) {
  if (result !== "retry" || entry.expiresAt <= now) return false;
  entry.failures = (entry.failures || 0) + 1;
  entry.retryAt = now + Math.min(15000, 2500 * 2 ** (entry.failures - 1));
  return entry.retryAt < entry.expiresAt;
}

// One bounded grace period per interruption, even if ICE fluctuates between
// disconnected and connecting. It does not create a new connection.
export function startRecovery(session, expire) {
  if (session.recoveryTimer != null) return;
  const timer = setTimeout(() => {
    if (session.recoveryTimer !== timer) return;
    session.recoveryTimer = null;
    expire();
  }, 5000);
  session.recoveryTimer = timer;
}

export function stopRecovery(session) {
  clearTimeout(session.recoveryTimer);
  session.recoveryTimer = null;
}

// Keep only the pinned identity and display preset, never an invite/grant.
export function manualReconnectTarget(session) {
  if (session.updating || session.setupStage !== "ready" || !session.hasFrame ||
      !["wired", "wifi"].includes(session.hostLink) ||
      (session.viewerLink && !["wired", "wifi"].includes(session.viewerLink))) return null;
  const id = session.fingerprint;
  if (!/^[\da-f]{64}$/.test(id) || (session.deviceId && session.deviceId !== id)) return null;
  return { id, preset: session.preset };
}

export function offerManualReconnect(banner, { id, preset }, request) {
  // A fresh request requires a click; the peer may have deliberately ended
  // the session. It follows the normal, cancellable authorization flow.
  const button = banner.ownerDocument.createElement("button");
  button.type = "button";
  button.className = "link-btn";
  button.textContent = "重新连接";
  button.addEventListener("click", () => {
    if (!button.isConnected || button.disabled) return;
    button.disabled = true;
    if (!request(id, preset)) {
      button.textContent = "设备暂不可用，点击重试";
      button.disabled = false;
    }
  });
  banner.append(" ", button);
}

export function waitForIce(peer, signal) {
  return new Promise((resolve, reject) => {
    // The answer contains the host's fixed UDP endpoint. Even with no local
    // candidate in this snapshot, the browser can check that endpoint as its
    // interfaces come up; Pion learns the source of those authenticated checks.
    // Bound this wait so a one-time discovery grant can be redeemed in time.
    const timer = setTimeout(finish, 6000);

    function cleanup() {
      clearTimeout(timer);
      peer.removeEventListener("icegatheringstatechange", check);
      signal.removeEventListener("abort", abort);
    }

    function check() {
      if (peer.iceGatheringState === "complete") {
        finish();
      }
    }

    function finish() {
      cleanup();
      resolve();
    }

    function abort() {
      cleanup();
      reject(signal.reason || new DOMException("连接已取消", "AbortError"));
    }

    peer.addEventListener("icegatheringstatechange", check);
    signal.addEventListener("abort", abort, { once: true });
    if (signal.aborted) {
      abort();
    } else {
      check();
    }
  });
}

export function connectionProblem(session) {
  const endpoint = session.endpoint || "被控端";
  switch (session.setupStage) {
    case "local":
      if (session.peer?.iceGatheringState === "gathering") {
        return "浏览器收集局域网 UDP 地址超时。请检查本机网络接口和局域网访问权限。";
      }
      return "浏览器准备本机 WebRTC 连接超时。";
    case "signaling":
      return `等待 ${endpoint} 的配对信令超时。请确认已开启被控，并检查该 TCP 端口的连通性。`;
    case "ice": {
      if (["connected", "completed"].includes(session.peer.iceConnectionState)) {
        return "已找到 UDP 路径，WebRTC 安全连接未能建立。请检查两端的会话日志。";
      }
      const candidates = [...(session.peer.remoteDescription?.sdp || "").matchAll(/^a=candidate:\S+ 1 udp \d+ ([\da-f:.]+) (\d+) typ host\b/gim)]
        .slice(0, 4).map(([, ip, port]) => `${ip.includes(":") ? `[${ip}]` : ip}:${port}`);
      const target = candidates.length ? `被控端公布的 UDP 地址为 ${candidates.join("、")}` : `配对地址为 ${endpoint}`;
      return `配对信令已完成，未能建立 UDP 路径。${target}。请检查路由及该端口的 UDP 入站规则。`;
    }
    case "media":
      if (session.hasFrame) {
        return "已收到远程画面，控制通道未就绪。请检查两端的会话日志。";
      }
      if (session.prevStats?.decoded > 0) {
        return "已解码远程视频，浏览器尚未显示首帧。请检查浏览器的播放状态。";
      }
      if (session.prevStats?.pktsRx > 0) {
        return "已收到 H.264 视频包，尚未解码首帧。请检查被控端编码与主控浏览器的解码日志。";
      }
      if (!session.prevStats) {
        return "WebRTC 已连通，等待视频首帧超时。请检查两端的会话日志。";
      }
      return "WebRTC 已连通，尚未收到视频包。请检查被控端的桌面采集与编码日志。";
    default:
      return "远程连接已中断，请重新连接。";
  }
}
