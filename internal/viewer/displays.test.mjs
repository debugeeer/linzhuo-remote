import assert from "node:assert/strict";
import test from "node:test";

import {
  clearPreferredResolution,
  formatAspectRatio,
  normalizeDisplaysMessage,
  partitionDisplayModes,
  pickBestMatchingMode,
  readPreferredResolution,
  savePreferredResolution,
} from "./web/displays.js";

function memoryStorage() {
  const map = new Map();
  return {
    getItem: k => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => map.set(k, String(v)),
    removeItem: k => map.delete(k),
  };
}

test("normalizeDisplaysMessage validates display inventory and falls back active ID safely", () => {
  const parsed = normalizeDisplaysMessage({
    type: "displays",
    active: "99",
    canSwitchDisplay: true,
    canSwitchResolution: true,
    resolutionModified: true,
    original: { width: 3840, height: 2160, hz: 60 },
    displays: [
      {
        id: "0",
        name: "显示器 1（主屏）",
        primary: true,
        width: 1920,
        height: 1080,
        hz: 60,
        modes: [
          { width: 3840, height: 2160, hz: 60 },
          { width: 1920, height: 1080, hz: 60 },
          { width: 640, height: 480, hz: 60 }, // ignored
        ],
      },
      {
        id: "1",
        name: "显示器 2",
        primary: false,
        left: 1920,
        width: 1920,
        height: 1080,
        hz: 60,
        modes: [{ width: 1920, height: 1080, hz: 60 }],
      },
    ],
  });
  assert.equal(parsed.active, "0");
  assert.equal(parsed.canSwitchDisplay, true);
  assert.equal(parsed.canSwitchResolution, true);
  assert.equal(parsed.resolutionModified, true);
  assert.deepEqual(parsed.original, { width: 3840, height: 2160, hz: 60 });
  assert.equal(parsed.displays.length, 2);
  assert.equal(parsed.displays[0].modes.length, 2);
});

test("pickBestMatchingMode selects exact or closest aspect-ratio mode", () => {
  const modes = [
    { width: 3840, height: 2160, hz: 60 },
    { width: 2560, height: 1600, hz: 60 },
    { width: 2560, height: 1440, hz: 60 },
    { width: 1920, height: 1080, hz: 60 },
  ];
  assert.deepEqual(pickBestMatchingMode(modes, 2560, 1440), { width: 2560, height: 1440, hz: 60 });
  assert.deepEqual(pickBestMatchingMode(modes, 2880, 1800), { width: 2560, height: 1600, hz: 60 });
  assert.deepEqual(pickBestMatchingMode(modes, 1920, 1080), { width: 1920, height: 1080, hz: 60 });
});

test("preferred resolution persistence round-trips and clears per device fingerprint + display", () => {
  const store = memoryStorage();
  savePreferredResolution("fp-abc", "0", { width: 1920, height: 1080, hz: 60 }, true, store);
  assert.deepEqual(readPreferredResolution("fp-abc", "0", store), {
    width: 1920,
    height: 1080,
    hz: 60,
    autoApply: true,
  });
  assert.equal(readPreferredResolution("fp-abc", "1", store), null);
  clearPreferredResolution("fp-abc", "0", store);
  assert.equal(readPreferredResolution("fp-abc", "0", store), null);
});

test("formatAspectRatio and partitionDisplayModes separate modern ratios from legacy modes", () => {
  assert.equal(formatAspectRatio(2560, 1440), "16:9");
  assert.equal(formatAspectRatio(2560, 1600), "16:10");
  assert.equal(formatAspectRatio(1600, 1200), "4:3");
  assert.equal(formatAspectRatio(1280, 1024), "5:4");
  const modes = [
    { width: 2560, height: 1600, hz: 60 },
    { width: 2560, height: 1440, hz: 60 },
    { width: 2048, height: 1536, hz: 60 },
    { width: 1920, height: 1200, hz: 60 },
    { width: 1920, height: 1080, hz: 60 },
    { width: 1600, height: 1200, hz: 60 },
    { width: 1600, height: 900, hz: 60 },
    { width: 1280, height: 720, hz: 60 },
    { width: 1024, height: 768, hz: 60 },
    { width: 800, height: 600, hz: 60 },
  ];
  const { common, more } = partitionDisplayModes(
    modes,
    { width: 2560, height: 1440, hz: 165 },
    null,
    { width: 1920, height: 1080, hz: 60 },
  );
  assert.deepEqual(common.map(m => `${m.width}x${m.height}`), [
    "2560x1600", "2560x1440", "1920x1200", "1920x1080", "1600x900", "1280x720",
  ]);
  assert.deepEqual(more.map(m => `${m.width}x${m.height}`), [
    "2048x1536", "1600x1200", "1024x768", "800x600",
  ]);
});
