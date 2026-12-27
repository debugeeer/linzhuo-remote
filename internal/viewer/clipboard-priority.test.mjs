import test from "node:test";
import assert from "node:assert/strict";
import { needsTargetCheck, observeTarget, preferTarget } from "./web/clipboard-priority.js";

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
});
