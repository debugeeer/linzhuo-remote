// Clean-room ISO/IEC 18004 QR Code SVG encoder (Byte mode, versions 1-10, ECC L/M).
// Zero external dependencies; designed for deterministic offline LAN QR rendering.

const ALIGNMENT_CENTERS = Object.freeze({
  1: [],
  2: [6, 18],
  3: [6, 22],
  4: [6, 26],
  5: [6, 30],
  6: [6, 34],
  7: [6, 22, 38],
  8: [6, 24, 42],
  9: [6, 26, 46],
  10: [6, 28, 50],
});

// [totalDataCodewords, ecCodewordsPerBlock, [[groupCount, dataCodewordsPerBlock], ...]]
const RS_SPEC = Object.freeze({
  L: Object.freeze({
    1: [19, 7, [[1, 19]]],
    2: [34, 10, [[1, 34]]],
    3: [55, 15, [[1, 55]]],
    4: [80, 20, [[1, 80]]],
    5: [108, 26, [[1, 108]]],
    6: [136, 18, [[2, 68]]],
    7: [156, 20, [[2, 78]]],
    8: [194, 24, [[2, 97]]],
    9: [232, 30, [[2, 116]]],
    10: [274, 18, [[2, 68], [2, 69]]],
  }),
  M: Object.freeze({
    1: [16, 10, [[1, 16]]],
    2: [28, 16, [[1, 28]]],
    3: [44, 26, [[1, 44]]],
    4: [64, 18, [[2, 32]]],
    5: [86, 24, [[2, 43]]],
    6: [108, 16, [[4, 27]]],
    7: [124, 18, [[4, 31]]],
    8: [154, 22, [[2, 38], [2, 39]]],
    9: [182, 22, [[3, 36], [2, 37]]],
    10: [216, 26, [[4, 43], [1, 44]]],
  }),
});

// ISO/IEC 18004 Table 12 format ECC indicators: L=01, M=00.
const ECC_FORMAT_BITS = Object.freeze({ L: 1, M: 0 });

// Precompute GF(256) log/antilog tables with primitive polynomial 0x11d.
const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
})();

function gfMul(a, b) {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGeneratorPoly(degree) {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const factor = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], factor);
    }
    poly = next;
  }
  return poly;
}

function rsRemainder(data, ecCount) {
  const gen = rsGeneratorPoly(ecCount);
  const rem = new Uint8Array(ecCount);
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0];
    for (let j = 0; j < ecCount - 1; j++) {
      rem[j] = rem[j + 1] ^ gfMul(gen[j + 1], factor);
    }
    rem[ecCount - 1] = gfMul(gen[ecCount], factor);
  }
  return rem;
}

function utf8Bytes(text) {
  if (typeof TextEncoder !== "undefined") {
    return new TextEncoder().encode(String(text));
  }
  const str = unescape(encodeURIComponent(String(text)));
  const out = new Uint8Array(str.length);
  for (let i = 0; i < str.length; i++) out[i] = str.charCodeAt(i);
  return out;
}

function selectVersion(byteLen, ecc) {
  const table = RS_SPEC[ecc];
  for (let v = 1; v <= 10; v++) {
    const totalDataCW = table[v][0];
    const countBits = v <= 9 ? 8 : 16;
    const neededBits = 4 + countBits + byteLen * 8;
    if (neededBits <= totalDataCW * 8) return v;
  }
  throw new Error("QR payload exceeds version 10 capacity");
}

function buildDataCodewords(bytes, version, totalDataCW) {
  const bits = [];
  const pushBits = (val, len) => {
    for (let i = len - 1; i >= 0; i--) {
      bits.push((val >>> i) & 1);
    }
  };
  // Byte mode indicator (0100).
  pushBits(0b0100, 4);
  pushBits(bytes.length, version <= 9 ? 8 : 16);
  for (let i = 0; i < bytes.length; i++) {
    pushBits(bytes[i], 8);
  }
  const capBits = totalDataCW * 8;
  const term = Math.min(4, capBits - bits.length);
  for (let i = 0; i < term; i++) bits.push(0);
  while (bits.length % 8 !== 0) bits.push(0);

  const out = new Uint8Array(totalDataCW);
  let byteIdx = 0;
  for (let i = 0; i < bits.length; i += 8) {
    let b = 0;
    for (let j = 0; j < 8; j++) b = (b << 1) | bits[i + j];
    out[byteIdx++] = b;
  }
  let pad = 0;
  while (byteIdx < totalDataCW) {
    out[byteIdx++] = pad % 2 === 0 ? 0xec : 0x11;
    pad++;
  }
  return out;
}

function interleaveCodewords(dataCW, ecPerBlock, groups) {
  const dataBlocks = [];
  const ecBlocks = [];
  let offset = 0;
  let maxDataLen = 0;
  for (const [count, cwLen] of groups) {
    for (let i = 0; i < count; i++) {
      const slice = dataCW.subarray(offset, offset + cwLen);
      offset += cwLen;
      dataBlocks.push(slice);
      ecBlocks.push(rsRemainder(slice, ecPerBlock));
      if (cwLen > maxDataLen) maxDataLen = cwLen;
    }
  }
  const totalLen = dataCW.length + dataBlocks.length * ecPerBlock;
  const result = new Uint8Array(totalLen);
  let pos = 0;
  for (let col = 0; col < maxDataLen; col++) {
    for (let b = 0; b < dataBlocks.length; b++) {
      if (col < dataBlocks[b].length) result[pos++] = dataBlocks[b][col];
    }
  }
  for (let col = 0; col < ecPerBlock; col++) {
    for (let b = 0; b < ecBlocks.length; b++) {
      result[pos++] = ecBlocks[b][col];
    }
  }
  return result;
}

function bchFormatBits(eccBits, maskId) {
  const data = (eccBits << 3) | maskId;
  let rem = data << 10;
  for (let i = 14; i >= 10; i--) {
    if ((rem >>> i) & 1) rem ^= 0x537 << (i - 10);
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function golayVersionBits(version) {
  let rem = version << 12;
  for (let i = 17; i >= 12; i--) {
    if ((rem >>> i) & 1) rem ^= 0x1f25 << (i - 12);
  }
  return (version << 12) | rem;
}

function createBaseMatrix(version) {
  const size = 17 + version * 4;
  const modules = new Uint8Array(size * size);
  const isFunc = new Uint8Array(size * size);

  const setFunc = (r, c, dark) => {
    if (r < 0 || c < 0 || r >= size || c >= size) return;
    const idx = r * size + c;
    modules[idx] = dark ? 1 : 0;
    isFunc[idx] = 1;
  };

  // Finder patterns (7x7) + 1-module white separator.
  const drawFinder = (top, left) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const r = top + dr;
        const c = left + dc;
        if (r < 0 || c < 0 || r >= size || c >= size) continue;
        const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
        const onBorder = dr === 0 || dr === 6 || dc === 0 || dc === 6;
        const inCenter = dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4;
        setFunc(r, c, inOuter && (onBorder || inCenter));
      }
    }
  };
  drawFinder(0, 0);
  drawFinder(0, size - 7);
  drawFinder(size - 7, 0);

  // Timing patterns.
  for (let i = 8; i < size - 8; i++) {
    setFunc(6, i, i % 2 === 0);
    setFunc(i, 6, i % 2 === 0);
  }

  // Alignment patterns.
  const centers = ALIGNMENT_CENTERS[version];
  for (let i = 0; i < centers.length; i++) {
    for (let j = 0; j < centers.length; j++) {
      const cr = centers[i];
      const cc = centers[j];
      if (isFunc[cr * size + cc]) continue;
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const dist = Math.max(Math.abs(dr), Math.abs(dc));
          setFunc(cr + dr, cc + dc, dist !== 1);
        }
      }
    }
  }

  // Reserve format info modules + fixed dark module.
  for (let i = 0; i <= 8; i++) {
    if (i !== 6) {
      setFunc(8, i, false);
      setFunc(i, 8, false);
    }
  }
  for (let i = size - 8; i < size; i++) {
    setFunc(8, i, false);
  }
  for (let i = size - 7; i < size; i++) {
    setFunc(i, 8, false);
  }
  setFunc(size - 8, 8, true);

  // Version information blocks for versions 7-10.
  if (version >= 7) {
    const vBits = golayVersionBits(version);
    for (let i = 0; i < 18; i++) {
      const bit = ((vBits >>> i) & 1) === 1;
      const a = Math.floor(i / 3);
      const b = size - 11 + (i % 3);
      setFunc(a, b, bit);
      setFunc(b, a, bit);
    }
  }

  return { size, modules, isFunc };
}

function placeDataBits(size, modules, isFunc, codewords) {
  let bitIdx = 0;
  const totalBits = codewords.length * 8;
  let upward = true;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = right - dx;
        const idx = r * size + c;
        if (isFunc[idx]) continue;
        let bit = 0;
        if (bitIdx < totalBits) {
          bit = (codewords[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1;
          bitIdx++;
        }
        modules[idx] = bit;
      }
    }
    upward = !upward;
  }
}

function maskBit(maskId, r, c) {
  switch (maskId) {
    case 0: return (r + c) % 2 === 0;
    case 1: return r % 2 === 0;
    case 2: return c % 3 === 0;
    case 3: return (r + c) % 3 === 0;
    case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    case 7: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
    default: return false;
  }
}

function applyMaskAndFormat(size, baseModules, isFunc, eccBits, maskId) {
  const out = new Uint8Array(baseModules);
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      const idx = r * size + c;
      if (!isFunc[idx] && maskBit(maskId, r, c)) {
        out[idx] ^= 1;
      }
    }
  }
  const fmt = bchFormatBits(eccBits, maskId);
  const bit = (pos) => (fmt >>> pos) & 1;

  // Copy 1 around top-left finder (bit 14 -> bit 0).
  const tlHorizontal = [0, 1, 2, 3, 4, 5, 7, 8];
  for (let i = 0; i < tlHorizontal.length; i++) {
    out[8 * size + tlHorizontal[i]] = bit(14 - i);
  }
  const tlVertical = [7, 5, 4, 3, 2, 1, 0];
  for (let i = 0; i < tlVertical.length; i++) {
    out[tlVertical[i] * size + 8] = bit(6 - i);
  }

  // Copy 2: bottom-left vertical (bits 14..8) and top-right horizontal (bits 7..0).
  for (let k = 0; k < 7; k++) {
    out[(size - 1 - k) * size + 8] = bit(14 - k);
  }
  for (let k = 0; k < 8; k++) {
    out[8 * size + (size - 8 + k)] = bit(7 - k);
  }
  return out;
}

function evaluatePenalty(size, m) {
  let penalty = 0;
  // Rule 1: runs of 5+ same-colored modules in rows and columns.
  for (let r = 0; r < size; r++) {
    let runVal = m[r * size];
    let runLen = 1;
    for (let c = 1; c < size; c++) {
      const v = m[r * size + c];
      if (v === runVal) {
        runLen++;
      } else {
        if (runLen >= 5) penalty += 3 + (runLen - 5);
        runVal = v;
        runLen = 1;
      }
    }
    if (runLen >= 5) penalty += 3 + (runLen - 5);
  }
  for (let c = 0; c < size; c++) {
    let runVal = m[c];
    let runLen = 1;
    for (let r = 1; r < size; r++) {
      const v = m[r * size + c];
      if (v === runVal) {
        runLen++;
      } else {
        if (runLen >= 5) penalty += 3 + (runLen - 5);
        runVal = v;
        runLen = 1;
      }
    }
    if (runLen >= 5) penalty += 3 + (runLen - 5);
  }

  // Rule 2: 2x2 same-colored blocks.
  for (let r = 0; r < size - 1; r++) {
    for (let c = 0; c < size - 1; c++) {
      const v = m[r * size + c];
      if (v === m[r * size + c + 1] && v === m[(r + 1) * size + c] && v === m[(r + 1) * size + c + 1]) {
        penalty += 3;
      }
    }
  }

  // Rule 3: finder-like 1:1:3:1:1 with 4 light modules on either side.
  const matchFinderPattern = (get, len) => {
    let hits = 0;
    for (let i = 0; i <= len - 11; i++) {
      const p1 = get(i) === 1 && get(i + 1) === 0 && get(i + 2) === 1 && get(i + 3) === 1 &&
        get(i + 4) === 1 && get(i + 5) === 0 && get(i + 6) === 1 &&
        get(i + 7) === 0 && get(i + 8) === 0 && get(i + 9) === 0 && get(i + 10) === 0;
      const p2 = get(i) === 0 && get(i + 1) === 0 && get(i + 2) === 0 && get(i + 3) === 0 &&
        get(i + 4) === 1 && get(i + 5) === 0 && get(i + 6) === 1 && get(i + 7) === 1 &&
        get(i + 8) === 1 && get(i + 9) === 0 && get(i + 10) === 1;
      if (p1 || p2) hits++;
    }
    return hits * 40;
  };
  for (let r = 0; r < size; r++) {
    const rowOff = r * size;
    penalty += matchFinderPattern((c) => m[rowOff + c], size);
  }
  for (let c = 0; c < size; c++) {
    penalty += matchFinderPattern((r) => m[r * size + c], size);
  }

  // Rule 4: balance of dark modules vs 50%.
  let dark = 0;
  for (let i = 0; i < m.length; i++) dark += m[i];
  const pct = (dark * 100) / (size * size);
  const steps = Math.floor(Math.abs(pct - 50) / 5);
  penalty += steps * 10;
  return penalty;
}

/**
 * Encodes UTF-8 text into a deterministic QR Code module matrix.
 * Supports Byte mode versions 1-10 with ECC level "L" or "M".
 */
export function encodeQRMatrix(text, eccLevel = "M") {
  const ecc = eccLevel === "L" ? "L" : "M";
  const bytes = utf8Bytes(text);
  const version = selectVersion(bytes.length, ecc);
  const [totalDataCW, ecPerBlock, groups] = RS_SPEC[ecc][version];
  const dataCW = buildDataCodewords(bytes, version, totalDataCW);
  const finalCW = interleaveCodewords(dataCW, ecPerBlock, groups);

  const { size, modules, isFunc } = createBaseMatrix(version);
  placeDataBits(size, modules, isFunc, finalCW);

  let bestMask = 0;
  let bestModules = null;
  let bestPenalty = Infinity;
  const eccBits = ECC_FORMAT_BITS[ecc];
  for (let maskId = 0; maskId < 8; maskId++) {
    const candidate = applyMaskAndFormat(size, modules, isFunc, eccBits, maskId);
    const penalty = evaluatePenalty(size, candidate);
    if (penalty < bestPenalty) {
      bestPenalty = penalty;
      bestMask = maskId;
      bestModules = candidate;
    }
  }
  return { version, size, ecc, mask: bestMask, modules: bestModules };
}

/**
 * Renders UTF-8 text as a crisp standalone SVG QR Code string with quiet zone.
 */
export function renderQRSvg(text, options = {}) {
  const ecc = options.ecc === "L" ? "L" : "M";
  const quiet = Number.isInteger(options.quietZone) && options.quietZone >= 2 ? options.quietZone : 4;
  const fg = typeof options.foreground === "string" && options.foreground ? options.foreground : "#111318";
  const bg = typeof options.background === "string" && options.background ? options.background : "#ffffff";
  const { size, modules } = encodeQRMatrix(text, ecc);
  const dim = size + quiet * 2;

  // Merge adjacent dark modules along each row into compact horizontal segments.
  const parts = [];
  for (let r = 0; r < size; r++) {
    const rowOff = r * size;
    let c = 0;
    while (c < size) {
      if (!modules[rowOff + c]) {
        c++;
        continue;
      }
      let run = 1;
      while (c + run < size && modules[rowOff + c + run]) run++;
      parts.push(`M${c + quiet},${r + quiet}h${run}v1h-${run}z`);
      c += run;
    }
  }

  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${dim} ${dim}" width="188" height="188" shape-rendering="crispEdges" role="img" aria-label="QR Code"><rect width="${dim}" height="${dim}" fill="${bg}"/><path d="${parts.join("")}" fill="${fg}"/></svg>`;
}

/**
 * Returns a CSP-safe data:image/svg+xml URL for rendering inside an <img>.
 */
export function renderQRSvgDataURL(text, options = {}) {
  return "data:image/svg+xml;charset=utf-8," + encodeURIComponent(renderQRSvg(text, options));
}
