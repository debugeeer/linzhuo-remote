// A probe on refocus can observe dictation that arrived while the controller
// was elsewhere. Only the first observation or an actual user copy/paste sets
// the reference for an incoming clipboard write.
export function observeTarget(ctx, seq, explicit = false) {
  // Windows reports 0 until the first copy after boot. It is a real value.
  if (!Number.isSafeInteger(seq) || seq < 0) return;
  ctx.baselineSeq = seq;
  if (explicit || ctx.pasteBaselineSeq === null || ctx.pasteBaselineSeq === undefined) ctx.pasteBaselineSeq = seq;
}

export function needsTargetCheck(ctx, localSeq, automatic, incoming) {
  if (!ctx.anchorSupported) return false;
  if (automatic || !localSeq) return true;
  // A deliberate copy arriving from another session, or a newer copy on the
  // controller since the last focus boundary, still supports cross-PC paste.
  if (localSeq === ctx.localSeqAtLeave) return true;
  if (localSeq === incoming?.seq) return incoming.automatic || ctx.baselineSeq !== ctx.pasteBaselineSeq;
  if (ctx.anchoredLocalSeq && localSeq !== ctx.anchoredLocalSeq) return false;
  return !ctx.localSeqAtLeave;
}

export function preferTarget(expected, reply) {
  // Neither an unavailable snapshot nor a lost probe permits a stale write.
  return !Number.isSafeInteger(expected) || expected < 0 || !reply || !!reply.error || reply.seq !== expected;
}

// "0" is valid: Windows has not changed the clipboard since boot. Only an
// empty or malformed value means the sequence is unknown.
function validSequence(seq) {
  return typeof seq === "string" && /^(0|[1-9]\d{0,9})$/.test(seq) && Number(seq) <= 0xffffffff;
}

export async function readWindowsPaste(bridge, key, consumed) {
  const previous = validSequence(consumed) ? consumed : "";
  const raw = await bridge("paste-snapshot", previous, key);
  let result;
  try {
    result = JSON.parse(raw);
  } catch {
    throw new Error("未收到剪贴板状态");
  }
  if (!validSequence(result?.seq) ||
      !(result.kind === "unchanged" && previous !== "" && result.seq === previous ||
        result.kind === "text" && typeof result.text === "string" ||
        result.kind === "other")) {
    throw new Error("无法确认本机剪贴板状态，请重试");
  }
  return result;
}

// Compare while the OS lock is held. A separate read after a write could
// wrongly mark new dictation as already consumed.
export async function writeWindowsCopy(bridge, key, expectedSeq, text) {
  if (!validSequence(expectedSeq)) return { skipped: true };
  const raw = await bridge("write-if-current", JSON.stringify({ expectedSeq, text }), key);
  let result;
  try {
    result = JSON.parse(raw);
  } catch {
    throw new Error("未收到剪贴板写入回执");
  }
  if (result?.skipped === true) return { skipped: true };
  if (result?.skipped !== false || !validSequence(result.seq)) throw new Error("无法确认复制结果");
  return result;
}
