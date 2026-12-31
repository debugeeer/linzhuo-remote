import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

import { encodeQRMatrix, renderQRSvg, renderQRSvgDataURL } from "./web/qr-svg.js";
import {
  buildEndpointLabel,
  defaultAllowInputForMode,
  formatPinDisplay,
  formatShareStatusBadge,
  normalizeShareMode,
  selectEndpointURL,
} from "./web/browser-share.js";
import { translateText, ZH_TO_EN } from "./web/i18n.js";

const here = dirname(fileURLToPath(import.meta.url));

function assertFinderPattern(modules, size, top, left) {
  for (let dr = 0; dr < 7; dr++) {
    for (let dc = 0; dc < 7; dc++) {
      const onBorder = dr === 0 || dr === 6 || dc === 0 || dc === 6;
      const inCenter = dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4;
      const expected = onBorder || inCenter ? 1 : 0;
      const got = modules[(top + dr) * size + (left + dc)];
      assert.equal(got, expected, `finder mismatch at (${top + dr}, ${left + dc})`);
    }
  }
}

test("qr-svg encodes Byte mode versions 1-10 deterministically with valid ISO patterns", () => {
  const shortUrl = "http://192.168.1.10:48736/w/AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCdE";
  const m1 = encodeQRMatrix(shortUrl, "M");
  const m2 = encodeQRMatrix(shortUrl, "M");

  assert.equal(m1.version, m2.version);
  assert.equal(m1.size, 17 + m1.version * 4);
  assert.equal(m1.mask, m2.mask);
  assert.deepEqual(Array.from(m1.modules), Array.from(m2.modules));
  assert.ok(m1.version >= 1 && m1.version <= 10, `expected version 1..10, got ${m1.version}`);

  // Verify all 3 finder patterns (top-left, top-right, bottom-left).
  assertFinderPattern(m1.modules, m1.size, 0, 0);
  assertFinderPattern(m1.modules, m1.size, 0, m1.size - 7);
  assertFinderPattern(m1.modules, m1.size, m1.size - 7, 0);

  // Verify timing patterns along row 6 and column 6.
  for (let i = 8; i < m1.size - 8; i++) {
    assert.equal(m1.modules[6 * m1.size + i], i % 2 === 0 ? 1 : 0, `horizontal timing at col ${i}`);
    assert.equal(m1.modules[i * m1.size + 6], i % 2 === 0 ? 1 : 0, `vertical timing at row ${i}`);
  }

  // Verify fixed dark module at (size - 8, 8).
  assert.equal(m1.modules[(m1.size - 8) * m1.size + 8], 1, "dark module must be set");

  // Verify version 7+ includes version information blocks without crashing (long URL).
  const longUrl = "http://[fd00:1234:5678:9abc::42]:48736/w/" + "A".repeat(120);
  const mLong = encodeQRMatrix(longUrl, "M");
  assert.ok(mLong.version >= 7 && mLong.version <= 10, `expected v7..10 for long URL, got v${mLong.version}`);
  assertFinderPattern(mLong.modules, mLong.size, 0, 0);
  assertFinderPattern(mLong.modules, mLong.size, 0, mLong.size - 7);
  assertFinderPattern(mLong.modules, mLong.size, mLong.size - 7, 0);

  // Verify Level L works for near-max v10 payload (250 bytes).
  const mL = encodeQRMatrix("x".repeat(250), "L");
  assert.equal(mL.version, 10);
  assert.equal(mL.size, 57);
  assert.throws(() => encodeQRMatrix("x".repeat(300), "L"));
});

test("qr-svg matrix round-trips format info and Byte-mode UTF-8 payload bit-for-bit", () => {
  // Independent minimal ISO/IEC 18004 reader for Version 1-5 single/multi-block verification.
  const url = "http://192.168.1.10:48736/w/AbCdEf0123456789"; // 44 bytes -> Version 4-M (2x32 data blocks)
  const { version, size, mask, modules } = encodeQRMatrix(url, "M");
  assert.equal(version, 4);
  assert.equal(size, 33);

  // Read Copy 1 and Copy 2 of 15-bit format info and verify they match each other and BCH decode to (M=0, mask).
  const readBit = (r, c) => modules[r * size + c];
  const tlH = [0, 1, 2, 3, 4, 5, 7, 8];
  const tlV = [7, 5, 4, 3, 2, 1, 0];
  let fmt1 = 0;
  for (const c of tlH) fmt1 = (fmt1 << 1) | readBit(8, c);
  for (const r of tlV) fmt1 = (fmt1 << 1) | readBit(r, 8);
  let fmt2 = 0;
  for (let k = 0; k < 7; k++) fmt2 = (fmt2 << 1) | readBit(size - 1 - k, 8);
  for (let k = 0; k < 8; k++) fmt2 = (fmt2 << 1) | readBit(8, size - 8 + k);
  assert.equal(fmt1, fmt2, "both format copies must match");

  const unmaskedFmt = fmt1 ^ 0x5412;
  assert.equal((unmaskedFmt >>> 13) & 3, 0, "ECC bits for M must be 00");
  assert.equal((unmaskedFmt >>> 10) & 7, mask, "format mask ID must match chosen mask");

  // Reconstruct function-module mask for Version 4 (alignment at [6, 26]).
  const isFunc = new Uint8Array(size * size);
  const markRect = (r0, c0, r1, c1) => {
    for (let r = Math.max(0, r0); r <= Math.min(size - 1, r1); r++) {
      for (let c = Math.max(0, c0); c <= Math.min(size - 1, c1); c++) isFunc[r * size + c] = 1;
    }
  };
  markRect(0, 0, 8, 8);
  markRect(0, size - 8, 8, size - 1);
  markRect(size - 8, 0, size - 1, 8);
  markRect(6, 0, 6, size - 1);
  markRect(0, 6, size - 1, 6);
  markRect(24, 24, 28, 28); // Alignment pattern centered at (26, 26)

  const maskFn = (mId, r, c) => [
    (r + c) % 2 === 0,
    r % 2 === 0,
    c % 3 === 0,
    (r + c) % 3 === 0,
    (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
    ((r * c) % 2) + ((r * c) % 3) === 0,
    (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
    (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
  ][mId];

  const bits = [];
  let upward = true;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = right - dx;
        if (isFunc[r * size + c]) continue;
        bits.push(readBit(r, c) ^ (maskFn(mask, r, c) ? 1 : 0));
      }
    }
    upward = !upward;
  }
  const cw = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) {
    let b = 0;
    for (let j = 0; j < 8; j++) b = (b << 1) | bits[i + j];
    cw.push(b);
  }
  // De-interleave Version 4-M (2 blocks of 32 data codewords + 18 EC codewords each).
  const dataBytes = [];
  for (let b = 0; b < 2; b++) {
    for (let i = 0; i < 32; i++) dataBytes.push(cw[i * 2 + b]);
  }
  // Verify Byte mode (0100), 8-bit length == url.length, and exact UTF-8 bytes!
  assert.equal((dataBytes[0] >>> 4) & 0xf, 0b0100);
  const decodedLen = ((dataBytes[0] & 0xf) << 4) | ((dataBytes[1] >>> 4) & 0xf);
  assert.equal(decodedLen, url.length);
  const decoded = new Uint8Array(decodedLen);
  for (let i = 0; i < decodedLen; i++) {
    decoded[i] = ((dataBytes[i + 1] & 0xf) << 4) | ((dataBytes[i + 2] >>> 4) & 0xf);
  }
  assert.equal(new TextDecoder().decode(decoded), url);

  // Verify Reed-Solomon syndromes over GF(256) are identically zero for both blocks!
  const exp = new Uint8Array(512);
  const log = new Uint8Array(256);
  let x = 1;
  for (let i = 0; i < 255; i++) {
    exp[i] = x;
    log[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) exp[i] = exp[i - 255];
  const mul = (a, b) => (a === 0 || b === 0 ? 0 : exp[log[a] + log[b]]);
  for (let b = 0; b < 2; b++) {
    const block = [];
    for (let i = 0; i < 32; i++) block.push(cw[i * 2 + b]);
    for (let i = 0; i < 18; i++) block.push(cw[64 + i * 2 + b]);
    for (let root = 0; root < 18; root++) {
      let acc = 0;
      const alpha = exp[root];
      for (const byte of block) acc = mul(acc, alpha) ^ byte;
      assert.equal(acc, 0, `non-zero RS syndrome for block ${b}, root ${root}`);
    }
  }
});

test("renderQRSvg and renderQRSvgDataURL emit crisp CSP-safe SVG markup", () => {
  const url = "http://192.168.1.25:48736/w/testToken1234567890abcdef";
  const svg = renderQRSvg(url, { ecc: "M" });
  assert.match(svg, /^<svg xmlns="http:\/\/www\.w3\.org\/2000\/svg" viewBox="0 0 \d+ \d+"/);
  assert.match(svg, /<rect width="\d+" height="\d+" fill="#ffffff"\/>/);
  assert.match(svg, /<path d="M\d+,\d+h\d+v1h-\d+z/);
  assert.ok(!svg.includes("<script"), "SVG must never contain scripts");
  assert.ok(!svg.includes("style="), "SVG must avoid inline style attributes for strict CSP");

  const dataUrl = renderQRSvgDataURL(url);
  assert.ok(dataUrl.startsWith("data:image/svg+xml;charset=utf-8,"));
  assert.equal(decodeURIComponent(dataUrl.slice("data:image/svg+xml;charset=utf-8,".length)), svg);
});

test("browser-share state helpers enforce sensible mode defaults and formatting", () => {
  assert.equal(normalizeShareMode("extend"), "extend");
  assert.equal(normalizeShareMode("mirror"), "mirror");
  assert.equal(normalizeShareMode("MIRROR"), "mirror");
  assert.equal(normalizeShareMode("unknown"), "extend");

  // Extend defaults to display-only (allowInput = false); mirror defaults to remote control (true).
  assert.equal(defaultAllowInputForMode("extend"), false);
  assert.equal(defaultAllowInputForMode("mirror"), true);

  assert.equal(formatPinDisplay("123456"), "123 456");
  assert.equal(formatPinDisplay("009812"), "009 812");
  assert.equal(formatPinDisplay(""), "------");

  assert.deepEqual(formatShareStatusBadge({ enabled: false }), { text: "未开启", state: "checking" });
  assert.deepEqual(formatShareStatusBadge({ enabled: true, activeClient: "" }), { text: "等待扫码连接…", state: "info" });
  assert.deepEqual(
    formatShareStatusBadge({ enabled: true, activeClient: "iPad (192.168.1.42)", activeCount: 1 }),
    { text: "已连接：1 台浏览器", state: "ok" },
  );

  const picked = selectEndpointURL({
    url: "http://192.168.1.10:48736/w/tok",
    endpoints: [
      { url: "http://192.168.1.10:48736/w/tok", pinUrl: "http://192.168.1.10:48736/w", ip: "192.168.1.10", link: "wired" },
      { url: "http://10.0.0.8:48736/w/tok", pinUrl: "http://10.0.0.8:48736/w", ip: "10.0.0.8", link: "wifi" },
    ],
  }, "http://10.0.0.8:48736/w/tok");
  assert.equal(picked.url, "http://10.0.0.8:48736/w/tok");
  assert.equal(picked.pinUrl, "http://10.0.0.8:48736/w");
  assert.equal(buildEndpointLabel(picked.endpoints[0]), "192.168.1.10 · 有线");
  assert.equal(buildEndpointLabel(picked.endpoints[1]), "10.0.0.8 · Wi-Fi");
});

test("index.html mounts browser-share modal & entry button and i18n covers all labels", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  for (const id of [
    'id="open-browser-share"',
    'id="browser-share-backdrop"',
    'id="browser-share-modal"',
    'data-browser-share-mode="extend"',
    'data-browser-share-mode="mirror"',
    'id="browser-share-allow-input"',
    'id="browser-share-toggle"',
    'id="browser-share-qr-img"',
    'id="browser-share-url"',
    'id="browser-share-pin"',
    'id="browser-share-iface"',
    'id="browser-share-vdd-tip"',
  ]) {
    assert.ok(html.includes(id), `index.html missing ${id}`);
  }

  for (const label of [
    "无线副屏",
    "无线副屏 / 浏览器直连",
    "无线扩展副屏",
    "浏览器远控",
    "允许浏览器键鼠 / 触控操作",
    "开启无线副屏",
    "开启浏览器直连",
    "停止共享",
    "等待扫码连接…",
    "已连接：1 台浏览器",
    "复制链接",
    "6 位访问码",
  ]) {
    assert.ok(Object.prototype.hasOwnProperty.call(ZH_TO_EN, label), `i18n.js missing ZH_TO_EN entry for ${label}`);
    assert.notEqual(translateText(label, "en"), label, `translateText did not translate ${label}`);
  }
});
