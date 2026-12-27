// Register each control channel before it can receive capabilities or a
// first frame. Background registration must never select a paste destination.
export const contexts = new WeakMap();

export function prepareClipboard(channel, session) {
  let ctx = contexts.get(channel);
  if (!ctx) {
    ctx = {
      channel,
      session,
      supported: false,
      filesSupported: false,
      imagesSupported: false,
      fileBatches: false,
      folders: false,
      direct: false,
      fileCards: new Map(),
      anchorSupported: false,
      hostOS: "",
      ready: false,
      captured: false,
      pasteJob: null,
      copyJob: null,
      probeJob: null,
      baselineSeq: null,
      pasteBaselineSeq: null,
      leaveProbePromise: null,
      leaveProbed: false,
      localSeqAtLeave: null,
      consumedLocalSeq: null,
      anchoredLocalSeq: null,
      anchorId: "",
      focusAnchor: "",
      consumedLocalText: null,
      needsLocalCheck: true,
      hasPendingLocalPaste: false,
      localCheckPromise: null,
      localCheckToken: 0,
    };
    contexts.set(channel, ctx);
  } else if (session) {
    ctx.session = session;
  }
  return ctx;
}

export function setClipboardCapabilities(ctx, message) {
  ctx.supported = message.clipboard === true;
  ctx.filesSupported = message.clipboardFiles === true;
  ctx.imagesSupported = message.clipboardImages === true;
  ctx.fileBatches = ctx.filesSupported && message.clipboardFileBatches === true;
  ctx.folders = ctx.fileBatches && message.clipboardFolders === true;
  ctx.direct = ctx.folders && message.clipboardDirect === true;
  ctx.anchorSupported = message.clipboardAnchor === true;
  ctx.hostOS = typeof message.hostOS === "string" ? message.hostOS : "";
}
