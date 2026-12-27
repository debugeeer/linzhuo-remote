// A probe on refocus can observe dictation that arrived while the controller
// was elsewhere. Only the first observation or an actual user copy/paste sets
// the reference for an incoming clipboard write.
export function observeTarget(ctx, seq, explicit = false) {
  if (!Number.isSafeInteger(seq) || seq <= 0) return;
  ctx.baselineSeq = seq;
  if (explicit || !ctx.pasteBaselineSeq) ctx.pasteBaselineSeq = seq;
}

export function needsTargetCheck(ctx, localSeq, automatic, incoming) {
  if (!ctx.anchorSupported) return false;
  if (automatic || !localSeq) return true;
  // A deliberate copy arriving from another session, or a newer copy on the
  // controller since the last focus boundary, still supports cross-PC paste.
  if (localSeq === ctx.localSeqAtLeave) return true;
  if (localSeq === incoming?.seq) return incoming.automatic;
  if (ctx.anchoredLocalSeq && localSeq !== ctx.anchoredLocalSeq) return false;
  return !ctx.localSeqAtLeave;
}

export function preferTarget(expected, reply) {
  // Neither an unavailable snapshot nor a lost probe permits a stale write.
  return !Number.isSafeInteger(expected) || expected <= 0 || !reply || !!reply.error || reply.seq !== expected;
}
