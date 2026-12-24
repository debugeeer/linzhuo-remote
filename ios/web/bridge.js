// Loaded in <head> before app.js on the local 127.0.0.1 WKWebView origin.
(() => {
  const originalFetch = window.fetch.bind(window);
  let nextId = 0;
  const pending = new Map();
  let bufferedInvite = "";

  function postNative(payload) {
    const handler = window.webkit?.messageHandlers?.linzhuo;
    if (!handler || typeof handler.postMessage !== "function") {
      throw new Error("iOS 原生通道尚未就绪，请重新打开邻桌。");
    }
    handler.postMessage(JSON.stringify(payload));
  }

  window.__linzhuoIosReply = (reply) => {
    if (!reply || typeof reply.id !== "number") return;
    const finish = pending.get(reply.id);
    if (finish) finish(reply);
  };

  window.__linzhuoIosInvite = (detail) => {
    const invite = typeof detail?.invite === "string" ? detail.invite : "";
    if (!invite) return;
    bufferedInvite = invite;
    window.dispatchEvent(new CustomEvent("linzhuo-ios-invite", { detail: { invite } }));
  };

  window.__linzhuoIosSavedHosts = (detail) => {
    const hosts = Array.isArray(detail?.hosts) ? detail.hosts : [];
    window.dispatchEvent(new CustomEvent("linzhuo-ios-saved-hosts", { detail: { hosts } }));
  };

  function invokeNativeUI(action, extra = {}) {
    const id = ++nextId;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(new Error("本机操作超时，请重试。"));
      }, 5000);
      pending.set(id, (reply) => {
        pending.delete(id);
        clearTimeout(timer);
        try {
          resolve(reply.body ? JSON.parse(reply.body) : {});
        } catch {
          resolve({});
        }
      });
      try {
        postNative({ id, ui: action, ...extra });
      } catch (err) {
        pending.delete(id);
        clearTimeout(timer);
        reject(err);
      }
    });
  }

  window.linzhuoPhoneHost = {
    nearby: true,
    addressOverride: true,
    consumePendingInvite() {
      const val = bufferedInvite;
      bufferedInvite = "";
      return val;
    },
    ui: {
      keepScreenOn(active) {
        try { postNative({ ui: "keepScreenOn", active: Boolean(active) }); } catch {}
      },
      setOrientation(mode) {
        try { postNative({ ui: "orientation", mode: String(mode || "auto") }); } catch {}
      },
      writeClipboard(text) {
        if (typeof text !== "string") return false;
        try {
          postNative({ ui: "writeClipboard", text });
          return true;
        } catch {
          return false;
        }
      },
      copyDiagnostics() {
        return invokeNativeUI("copyDiagnostics");
      },
      clearDiagnostics() {
        return invokeNativeUI("clearDiagnostics");
      },
      readClipboard() {
        return invokeNativeUI("readClipboard");
      },
      listSavedHosts(probe = true) {
        return invokeNativeUI("listSavedHosts", { probe: Boolean(probe) });
      },
      getSavedHostInvite(hostId) {
        return invokeNativeUI("getSavedHostInvite", { hostId: String(hostId || "") });
      },
      renameSavedHost(hostId, name) {
        return invokeNativeUI("renameSavedHost", { hostId: String(hostId || ""), name: String(name || "") });
      },
      deleteSavedHost(hostId) {
        return invokeNativeUI("deleteSavedHost", { hostId: String(hostId || "") });
      },
    },
  };

  const POST_PATHS = new Set(["/api/connect", "/api/disconnect", "/api/link", "/api/pairing/address"]);

  window.fetch = async (url, options) => {
    const method = (options?.method || "GET").toUpperCase();
    if (url === "/api/logs/client" && method === "POST") {
      try {
        postNative({ id: ++nextId, path: url, body: typeof options?.body === "string" ? options.body : "" });
      } catch {}
      return new Response(null, { status: 204 });
    }
    const isApproval = url === "/api/host/request" && method === "POST";
    const isScan = url === "/api/host/status" && method === "GET";
    const isSignaling = POST_PATHS.has(url) && method === "POST";
    if (!isApproval && !isScan && !isSignaling) {
      return originalFetch(url, options);
    }

    if (options?.signal?.aborted) {
      throw new DOMException("连接已取消", "AbortError");
    }
    const id = ++nextId;
    return new Promise((resolve, reject) => {
      const abort = () => {
        if (!pending.delete(id)) return;
        clearTimeout(timer);
        if (isApproval) {
          try { postNative({ cancelNearby: id }); } catch {}
        }
        reject(new DOMException("连接请求已取消", "AbortError"));
      };
      const timeoutMs = isApproval ? 29000 : isScan ? 5000 : 23000;
      const timer = setTimeout(() => {
        pending.delete(id);
        options?.signal?.removeEventListener("abort", abort);
        if (isApproval) {
          try { postNative({ cancelNearby: id }); } catch {}
        }
        reject(new Error("iOS 端信令超时，请重试。"));
      }, timeoutMs);

      options?.signal?.addEventListener("abort", abort, { once: true });
      pending.set(id, (reply) => {
        pending.delete(id);
        clearTimeout(timer);
        options?.signal?.removeEventListener("abort", abort);
        resolve(new Response(reply.status === 204 ? null : reply.body, {
          status: reply.status,
          headers: { "Content-Type": "application/json" },
        }));
      });

      try {
        postNative({
          id,
          path: url,
          body: typeof options?.body === "string" ? options.body : "",
        });
      } catch (err) {
        pending.delete(id);
        clearTimeout(timer);
        options?.signal?.removeEventListener("abort", abort);
        reject(err);
      }
    });
  };
})();
