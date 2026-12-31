// Only the packaged page receives this port, from the Activity at its exact HTTPS origin.
(() => {
  let port;
  let nextId = 0;
  const pending = new Map();
  const originalFetch = window.fetch.bind(window);
  const ready = new Promise(resolve => {
    window.addEventListener("message", function bind(event) {
      if (event.data !== "linzhuo-native" || !event.ports[0]) return;
      window.removeEventListener("message", bind);
      port = event.ports[0];
      port.onmessage = ({data}) => {
        const reply = JSON.parse(data);
        if (reply.host) {
          window.dispatchEvent(new CustomEvent("linzhuo-phone-host", { detail: reply.host }));
          return;
        }
        if (typeof reply.pip === "boolean") {
          if (reply.pip) {
            document.body.dataset.pip = "true";
          } else {
            delete document.body.dataset.pip;
          }
          window.dispatchEvent(new CustomEvent("linzhuo-phone-pip", { detail: { active: reply.pip } }));
          return;
        }
        const finish = pending.get(reply.id);
        if (finish) finish(reply);
      };
      resolve();
    });
  });

  async function nativePort() {
    if (port) return port;
    let timer;
    try {
      await Promise.race([ready, new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error("手机端尚未就绪，请重新打开邻桌。")), 5000);
      })]);
    } finally { clearTimeout(timer); }
    return port;
  }

  let lastPipKey = "";

  window.linzhuoPhoneHost = {
    nearby: true,
    wifiProxy: true,
    async request(action, allowInput = false, requestId) {
      try {
        (await nativePort()).postMessage(JSON.stringify({action, allowInput, requestId}));
      } catch (error) {
        window.dispatchEvent(new CustomEvent("linzhuo-phone-host", {detail: {message: error.message}}));
      }
    },
    async setRemotePipState(active, width = 0, height = 0) {
      const normalizedActive = Boolean(active);
      const w = normalizedActive ? Math.max(0, Math.round(Number(width) || 0)) : 0;
      const h = normalizedActive ? Math.max(0, Math.round(Number(height) || 0)) : 0;
      const key = `${normalizedActive}:${w}x${h}`;
      if (key === lastPipKey) return;
      lastPipKey = key;
      try {
        (await nativePort()).postMessage(JSON.stringify({pip: {active: normalizedActive, width: w, height: h}}));
      } catch {
        lastPipKey = "";
      }
    },
    ui: {
      keepScreenOn(active) {
        void nativePort().then(ch => ch.postMessage(JSON.stringify({ui: "keepScreenOn", active: Boolean(active)}))).catch(() => {});
      },
      setOrientation(mode) {
        void nativePort().then(ch => ch.postMessage(JSON.stringify({ui: "orientation", mode: String(mode || "auto")}))).catch(() => {});
      },
      async writeClipboard(text) {
        if (typeof text !== "string" || text.length > 64 * 1024) return false;
        const channel = await nativePort();
        const id = ++nextId;
        const request = JSON.stringify({id, ui: "writeClipboard", text});
        if (request.length > 256 * 1024) return false;
        return new Promise(resolve => {
          const finish = reply => {
            clearTimeout(timer);
            pending.delete(id);
            resolve(reply?.status === 204);
          };
          const timer = setTimeout(finish, 3000);
          pending.set(id, finish);
          try { channel.postMessage(request); } catch { finish(); }
        });
      }
    }
  };

  window.fetch = async (url, options) => {
    if (url === "/api/logs/client") return new Response(null, {status: 204});
    const approval = url === "/api/host/request" && options?.method === "POST";
    const scan = url === "/api/host/status" && (options?.method || "GET") === "GET";
    const readProxy = url === "/api/phone/relay" && (options?.method || "GET") === "GET";
    const proxyAction = ["/api/phone/relay/test", "/api/phone/relay/wifi"].includes(url) && options?.method === "POST";
    if (!approval && !scan && !readProxy && !proxyAction && !(["/api/connect", "/api/disconnect", "/api/link"].includes(url) && options?.method === "POST")) {
      return originalFetch(url, options);
    }
    const channel = await nativePort();
    if (options?.signal?.aborted) throw new DOMException("连接已取消", "AbortError");
    const id = ++nextId;
    // Let an already-issued offer finish after cancellation. app.js disconnects
    // the returned session if the viewer has since closed it.
    return new Promise((resolve, reject) => {
      const abort = () => {
        if (!pending.delete(id)) return;
        clearTimeout(timer);
        channel.postMessage(JSON.stringify({cancelNearby: id}));
        reject(new DOMException("连接请求已取消", "AbortError"));
      };
      const timer = setTimeout(() => {
        pending.delete(id);
        if (approval) {
          options.signal?.removeEventListener("abort", abort);
          channel.postMessage(JSON.stringify({cancelNearby: id}));
        }
        reject(new Error("手机端信令超时，请重试。"));
      }, approval ? 29000 : scan ? 5000 : 23000);
      if (approval) options.signal?.addEventListener("abort", abort, {once:true});
      pending.set(id, reply => {
        pending.delete(id);
        clearTimeout(timer);
        if (approval) options.signal?.removeEventListener("abort", abort);
        resolve(new Response(reply.status === 204 ? null : reply.body, {
          status: reply.status, headers: {"Content-Type": "application/json"}
        }));
      });
      channel.postMessage(JSON.stringify({id, path: url, body: options?.body || ""}));
    });
  };
})();
