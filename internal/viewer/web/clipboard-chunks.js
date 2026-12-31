// Keep the existing wire limits in sync with internal/host/clipboard.go.
export const sizeLimit = 60 * 1024;
export const maxTextLimit = 4 * 1024 * 1024;
const maxChunks = 256;
const encoder = new TextEncoder();

// Size of a single Unicode code point inside a JSON.stringify string.
function jsonBytes(cp) {
  if (cp < 32) return (cp >= 8 && cp <= 10) || cp === 12 || cp === 13 ? 2 : 6;
  if (cp === 34 || cp === 92) return 2;
  return cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4;
}

export function sendChunkedPaste(channel, { id, anchor, text, writeOnly }) {
  if (text.length > maxTextLimit || encoder.encode(text).length > maxTextLimit) {
    throw new RangeError("单次剪贴板传输上限为 4 MiB");
  }
  // Reserve the largest possible envelope, including the first frame's anchor/writeOnly.
  const frame = { type: "clipboard-paste-chunk", id, seq: maxChunks - 1, total: maxChunks, data: "" };
  if (anchor) frame.anchor = anchor;
  if (writeOnly) frame.writeOnly = true;
  const budget = sizeLimit - encoder.encode(JSON.stringify(frame)).length;
  if (budget < 6) throw new RangeError("剪贴板分片头过长");

  // Compute all boundaries before sending: never leave a partial paste on
  // the peer when escaping pushes a valid 4 MiB string over the frame count.
  const ends = [];
  let bytes = 0;
  for (let i = 0; i < text.length;) {
    const cp = text.codePointAt(i);
    if (cp >= 0xd800 && cp <= 0xdfff) throw new RangeError("剪贴板文本含有不完整的 Unicode 字符");
    const n = jsonBytes(cp);
    if (bytes + n > budget) {
      ends.push(i);
      if (ends.length >= maxChunks) throw new RangeError("文本转义后超过 256 片，请分次粘贴");
      bytes = 0;
    }
    bytes += n;
    i += cp > 0xffff ? 2 : 1;
  }
  ends.push(text.length);
  frame.total = ends.length;
  for (let i = 0; i < ends.length; i++) {
    frame.seq = i;
    frame.data = text.slice(i ? ends[i - 1] : 0, ends[i]);
    channel.send(JSON.stringify(frame));
    if (i === 0) {
      delete frame.anchor;
      delete frame.writeOnly;
    }
  }
}

// Keep partial text on its request, so timeout/cancellation also releases it.
export function appendResultChunk(job, chunk, encoded) {
  const { id, seq, total, data } = chunk;
  const fail = error => {
    job.resultChunk = null;
    return { type: "clipboard-result", id, error };
  };
  if (!Number.isInteger(seq) || !Number.isInteger(total) || total <= 0 || total > maxChunks ||
      seq < 0 || seq >= total || typeof data !== "string" || encoder.encode(encoded).length > sizeLimit) {
    return fail("剪贴板分片无效或超出单包上限");
  }
  if (!job.resultChunk && seq === 0) {
    job.resultChunk = { total, parts: [], bytes: 0, seq: chunk.clipboardSeq };
  }
  const asm = job.resultChunk;
  if (!asm || asm.total !== total || asm.parts.length !== seq) {
    return fail("剪贴板分片顺序异常，请重试");
  }
  asm.bytes += encoder.encode(data).length;
  if (asm.bytes > maxTextLimit) return fail("单次剪贴板传输上限为 4 MiB");
  asm.parts.push(data);
  if (asm.parts.length < total) return null;
  job.resultChunk = null;
  return { type: "clipboard-result", id, text: asm.parts.join(""), seq: asm.seq };
}
