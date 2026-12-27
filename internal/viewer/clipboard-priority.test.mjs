import test from "node:test";
import assert from "node:assert/strict";
import { needsTargetCheck, observeTarget, preferTarget, readWindowsPaste, writeWindowsCopy } from "./web/clipboard-priority.js";

test("a focus probe cannot adopt dictation as a safe overwrite point", () => {
  const ctx = { anchorSupported: true, anchoredLocalSeq: "17", localSeqAtLeave: "17" };
  observeTarget(ctx, 51);
  observeTarget(ctx, 52);
  observeTarget(ctx, 52);
  assert.equal(ctx.baselineSeq, 52);
  assert.equal(ctx.pasteBaselineSeq, 51);
  assert.ok(needsTargetCheck(ctx, "17", false, { seq: "17", automatic: false }));
  assert.ok(preferTarget(ctx.pasteBaselineSeq, { seq: 52 }));
  assert.ok(preferTarget(ctx.pasteBaselineSeq, null));
  assert.ok(preferTarget(null, { seq: 51 }));
  assert.ok(preferTarget(51, { seq: 51, error: "busy" }));
  observeTarget(ctx, 53, true);
  assert.equal(preferTarget(ctx.pasteBaselineSeq, { seq: 53 }), false);
});

test("automatic import differs from a fresh controller or peer copy", () => {
  const ctx = { anchorSupported: true, anchoredLocalSeq: "19", localSeqAtLeave: "17" };
  assert.ok(needsTargetCheck(ctx, "19", false, { seq: "19", automatic: true }));
  assert.ok(needsTargetCheck(ctx, "18", true, null));
  assert.equal(needsTargetCheck(ctx, "19", false, { seq: "19", automatic: false }), false);
  assert.equal(needsTargetCheck(ctx, "20", false, null), false);
  assert.equal(needsTargetCheck(ctx, "19", false, null), false);
  assert.ok(needsTargetCheck({ anchorSupported: true }, "19", false, null));
  assert.equal(needsTargetCheck({ anchorSupported: false }, null, false, null), false);
  observeTarget(ctx, 51);
  observeTarget(ctx, 52);
  assert.equal(needsTargetCheck(ctx, "19", false, { seq: "19", automatic: false }), true);
});

test("same focus receives fresh controller dictation after a previous paste", async () => {
  const ctx = { anchorSupported: true, anchoredLocalSeq: "10", consumedLocalSeq: "10" };
  let seq = "10";
  const bridge = async (action, consumed, key) => {
    assert.equal(action, "paste-snapshot");
    assert.equal(key, "test");
    return JSON.stringify(seq === consumed ? { seq, kind:"unchanged" } : { seq, kind:"text", text:"new" });
  };
  assert.equal((await readWindowsPaste(bridge, "test", ctx.consumedLocalSeq)).kind, "unchanged");
  seq = "11";
  const value = await readWindowsPaste(bridge, "test", ctx.consumedLocalSeq);
  assert.equal(value.text, "new");
  assert.equal(needsTargetCheck(ctx, value.seq, false, null), false);
  assert.equal((await readWindowsPaste(bridge, "test", value.seq)).kind, "unchanged");
});

test("a late peer response never claims the next local sequence", async () => {
  const bridge = async (action, request, key) => {
    assert.equal(action,"write-if-current");
    assert.equal(key,"test");
    const {expectedSeq} = JSON.parse(request);
    return JSON.stringify({ skipped: expectedSeq !== "11", seq: "12" });
  };
  assert.deepEqual(await writeWindowsCopy(bridge, "test", "10", "old"), { skipped:true });
  assert.deepEqual(await writeWindowsCopy(bridge, "test", "11", "new"), { skipped:false, seq:"12" });
  assert.deepEqual(await writeWindowsCopy(null, "test", "0", "old"), { skipped:true });
  await assert.rejects(readWindowsPaste(async () => '{"seq":"12","kind":"unchanged"}', "test", "11"));
  await assert.rejects(readWindowsPaste(async () => '{"seq":"0","kind":"text","text":"old"}', "test", null));
});
