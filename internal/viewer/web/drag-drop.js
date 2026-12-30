// Drag-and-drop file/folder extraction, capability gating, and dragenter/dragleave
// stability tracking for remote sessions.

export const MAX_DROP_FILES = 500;
export const MAX_DROP_DEPTH = 32;

// Detects whether a DragEvent DataTransfer carries files (and not plain text/HTML).
export function hasDraggedFiles(dataTransfer) {
  if (!dataTransfer) return false;
  const types = dataTransfer.types;
  if (types) {
    for (let i = 0; i < types.length; i++) {
      if (types[i] === "Files") return true;
    }
  }
  const items = dataTransfer.items;
  if (items) {
    for (let i = 0; i < items.length; i++) {
      if (items[i]?.kind === "file") return true;
    }
  }
  return Boolean(dataTransfer.files && dataTransfer.files.length > 0);
}

// Counter-based drag depth tracker prevents overlay flicker when crossing child DOM nodes.
export function createDragDepthTracker() {
  let depth = 0;
  return {
    get depth() { return depth; },
    get active() { return depth > 0; },
    enter(hasFiles) {
      if (!hasFiles) return depth > 0;
      depth += 1;
      return true;
    },
    leave() {
      if (depth > 0) depth -= 1;
      return depth > 0;
    },
    reset() {
      depth = 0;
      return false;
    },
  };
}

// Evaluates whether dropping files onto the active remote viewport is allowed.
export function evaluateDropCapability(session, { remoteHidden = false, busy = false, phone = false } = {}) {
  if (!session || remoteHidden) {
    return { allowed: false, reason: "inactive", toast: "" };
  }
  if (phone) {
    return { allowed: false, reason: "unsupported-platform", toast: "" };
  }
  const ready = Boolean(
    session.hasFrame
    && session.peer?.connectionState === "connected"
    && session.control?.readyState === "open",
  );
  if (!ready) {
    return { allowed: false, reason: "not-ready", toast: "正在等待连接就绪，请稍后再拖放文件" };
  }
  if (session.updating) {
    return { allowed: false, reason: "updating", toast: "被控端正在更新重启，请稍后再拖放文件" };
  }
  if (session.curtain?.state && session.curtain.state !== "active") {
    return { allowed: false, reason: "curtain-pending", toast: "保密屏正在准备中，请等待确认后再拖放文件" };
  }
  if (session.localViewOnly === true) {
    return { allowed: false, reason: "local-view-only", toast: "当前处于仅观看模式，请先关闭仅观看后再拖放文件" };
  }
  if (session.inputSupported === false) {
    return { allowed: false, reason: "host-view-only", toast: "被控端已限制为仅观看，无法拖放发送文件" };
  }
  if (session.filesSupported !== true) {
    return { allowed: false, reason: "files-disabled", toast: "被控端已关闭文件传输，无法拖放发送文件" };
  }
  if (busy) {
    return { allowed: false, reason: "busy", toast: "当前已有文件正在发送，请等待完成或先取消" };
  }
  return { allowed: true, reason: "", toast: "" };
}

// Normalizes a slash-separated relative path from webkitGetAsEntry().fullPath or webkitRelativePath.
// Returns "" for top-level loose files (no subdirectory), or a safe relative path like "dir/sub/a.txt".
export function normalizeRelPath(rawPath, fallbackName = "") {
  const input = typeof rawPath === "string" ? rawPath.replace(/\\/g, "/") : "";
  const rawSegments = input.split("/").filter(Boolean);
  if (rawSegments.length <= 1) {
    return "";
  }
  const clean = [];
  for (const seg of rawSegments) {
    if (seg === "." || seg === "..") {
      return "";
    }
    clean.push(seg);
  }
  if (clean.length <= 1) {
    return "";
  }
  if (fallbackName && clean[clean.length - 1] !== fallbackName) {
    clean[clean.length - 1] = fallbackName;
  }
  return clean.join("/");
}

// Percent-encodes each path segment while preserving '/' delimiters for X-LanRemote-RelPath.
export function encodeRelPathHeader(relPath) {
  if (typeof relPath !== "string" || !relPath) return "";
  return relPath.split("/").map((seg) => encodeURIComponent(seg)).join("/");
}

// Synchronously captures DataTransfer entries and FileList inside the drop event handler
// before any async microtask clears DataTransferItemList.
export function snapshotDataTransfer(dataTransfer) {
  const entries = [];
  const fallbackFiles = [];
  if (!dataTransfer) {
    return { entries, fallbackFiles };
  }
  const items = dataTransfer.items;
  if (items && items.length) {
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (!item || item.kind !== "file") continue;
      const entry = typeof item.webkitGetAsEntry === "function"
        ? item.webkitGetAsEntry()
        : (typeof item.getAsEntry === "function" ? item.getAsEntry() : null);
      if (entry) {
        entries.push(entry);
      } else if (typeof item.getAsFile === "function") {
        const file = item.getAsFile();
        if (file) fallbackFiles.push(file);
      }
    }
  }
  if (dataTransfer.files && dataTransfer.files.length) {
    if (!entries.length && !fallbackFiles.length) {
      for (let i = 0; i < dataTransfer.files.length; i++) {
        const file = dataTransfer.files[i];
        if (file) fallbackFiles.push(file);
      }
    }
  }
  return { entries, fallbackFiles };
}

function readEntryFile(fileEntry) {
  return new Promise((resolve, reject) => {
    fileEntry.file(resolve, reject);
  });
}

// Chromium's DirectoryReader returns at most 100 entries per call; loop until empty.
async function readAllDirectoryEntries(dirEntry) {
  const reader = dirEntry.createReader();
  const collected = [];
  for (;;) {
    const batch = await new Promise((resolve, reject) => {
      reader.readEntries(resolve, reject);
    });
    if (!batch || batch.length === 0) break;
    for (const child of batch) {
      collected.push(child);
    }
  }
  return collected;
}

// Extracts loose files and recursively traverses dropped directories.
// Preserves relative paths for files inside folders so updated hosts recreate
// subdirectories under Downloads/Linzhuo while older hosts fall back to basename.
export async function extractDroppedFiles(dataTransferOrSnapshot, options = {}) {
  const maxFiles = Number.isInteger(options.maxFiles) && options.maxFiles > 0 ? options.maxFiles : MAX_DROP_FILES;
  const maxDepth = Number.isInteger(options.maxDepth) && options.maxDepth > 0 ? options.maxDepth : MAX_DROP_DEPTH;

  const snapshot = dataTransferOrSnapshot && Array.isArray(dataTransferOrSnapshot.entries) && Array.isArray(dataTransferOrSnapshot.fallbackFiles)
    ? dataTransferOrSnapshot
    : snapshotDataTransfer(dataTransferOrSnapshot);

  const files = [];
  let folderCount = 0;
  let emptyFolderCount = 0;
  let skippedErrors = 0;

  function pushFile(file, rawPath) {
    if (!file || typeof file.name !== "string" || !file.name) return;
    if (files.length >= maxFiles) {
      throw new Error(`单次拖放文件数量超过上限（${maxFiles} 个），请压缩或分批发送`);
    }
    const relPath = normalizeRelPath(rawPath, file.name);
    files.push({
      file,
      name: file.name,
      relPath,
    });
  }

  async function walkEntry(entry, prefix, depth) {
    if (!entry) return 0;
    if (entry.isFile) {
      try {
        const file = await readEntryFile(entry);
        const pathCandidate = prefix ? `${prefix}/${file.name}` : (entry.fullPath || "");
        pushFile(file, pathCandidate);
        return 1;
      } catch (err) {
        if (err instanceof Error && err.message.includes("单次拖放文件数量超过上限")) {
          throw err;
        }
        skippedErrors += 1;
        return 0;
      }
    }
    if (entry.isDirectory) {
      if (depth > maxDepth) {
        skippedErrors += 1;
        return 0;
      }
      const nextPrefix = prefix ? `${prefix}/${entry.name}` : entry.name;
      let children;
      try {
        children = await readAllDirectoryEntries(entry);
      } catch {
        skippedErrors += 1;
        return 0;
      }
      let added = 0;
      for (const child of children) {
        added += await walkEntry(child, nextPrefix, depth + 1);
      }
      return added;
    }
    return 0;
  }

  if (snapshot.entries.length > 0) {
    for (const entry of snapshot.entries) {
      if (entry.isDirectory) {
        folderCount += 1;
        const added = await walkEntry(entry, "", 0);
        if (added === 0) emptyFolderCount += 1;
      } else {
        await walkEntry(entry, "", 0);
      }
    }
  }

  // Fallback for browsers or items where webkitGetAsEntry is unavailable.
  if (snapshot.fallbackFiles.length > 0) {
    for (const file of snapshot.fallbackFiles) {
      pushFile(file, file.webkitRelativePath || "");
    }
  }

  return {
    files,
    folderCount,
    emptyFolderCount,
    skippedErrors,
  };
}
