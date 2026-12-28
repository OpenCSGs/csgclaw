import { apiErrorCode } from "@/api/client";
import {
  downloadPartSize,
  prepareDownload,
  readDownloadPart,
  releaseDownload,
  startDownload,
  type DownloadSession,
} from "@/api/driveDownloads";
import type { DriveSelectionEntry } from "@/api/driveFiles";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";
import { DRIVE_DOWNLOAD_PREFIX } from "@/shared/storage/keys";

type Selection = DriveSelectionEntry & { directory: string; driveID: string };
export type DownloadCheckpoint = Selection &
  DownloadSession & {
    key: string;
    offset: number;
    hashes: string[];
    lengths: number[];
    paused: boolean;
    size?: number;
    preparing?: boolean;
    prepared?: number;
    saving?: boolean;
    memory?: ArrayBuffer[];
  };
// Only acknowledged writes belong in localStorage. The current response is
// borrowed from the stream until it completes or the user pauses.
const receiving = new WeakMap<DownloadCheckpoint, Uint8Array>();
export const pauseDownload = Symbol("pauseDownload");
const validID = /^[a-f0-9]{32}$/;
function prefix(account: string) {
  return DRIVE_DOWNLOAD_PREFIX + account + ".";
}

export function createDownload(account: string, item: Selection): DownloadCheckpoint | undefined {
  const bridge = getDesktopBridge();
  if (bridge && !bridge.driveDownloadPart) return;
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
  const { driveID, directory, name, is_dir } = item;
  const state: DownloadCheckpoint = {
    id,
    driveID,
    directory,
    name,
    is_dir,
    offset: 0,
    hashes: [],
    lengths: [],
    paused: false,
    key: account ? prefix(account) + id : "",
  };
  if (!bridge && (!navigator.storage?.getDirectory || !crypto.subtle)) state.memory = [];
  persistDownload(state);
  return state;
}

export function persistDownload(state: DownloadCheckpoint) {
  if (!state.key || state.memory) return;
  try {
    localStorage.setItem(state.key, JSON.stringify({ ...state, key: undefined, saving: undefined }));
  } catch {
    // A private browser window can deny storage. The live transfer still works.
  }
}

export function restoreDownloads(account: string) {
  const records: DownloadCheckpoint[] = [];
  if (!account) return records;
  const base = prefix(account);
  try {
    for (const key of Object.keys(localStorage)) {
      if (!key.startsWith(base) || !validID.test(key.slice(base.length))) continue;
      try {
        const state: DownloadCheckpoint = JSON.parse(localStorage.getItem(key) || "null");
        if (
          !state ||
          state.id !== key.slice(base.length) ||
          typeof state.directory !== "string" ||
          typeof state.driveID !== "string" ||
          typeof state.name !== "string" ||
          !state.name ||
          state.name.includes("/") ||
          typeof state.is_dir !== "boolean" ||
          !Number.isSafeInteger(state.offset) ||
          state.offset < 0 ||
          (state.offset > 0 && (!state.version || !state.size || state.offset > state.size)) ||
          (state.version !== undefined && !/^[0-9a-f]{64}$/.test(state.version)) ||
          !Array.isArray(state.hashes)
        )
          continue;
        // Transfers created before within-range pauses used fixed 8 MiB parts.
        if (state.lengths === undefined && state.offset !== state.size && state.offset % downloadPartSize !== 0)
          continue;
        const lengths =
          state.lengths ?? state.hashes.map((_, i) => Math.min(downloadPartSize, state.offset - i * downloadPartSize));
        if (
          !Array.isArray(lengths) ||
          lengths.length !== state.hashes.length ||
          lengths.some((n) => !Number.isSafeInteger(n) || n <= 0 || n > downloadPartSize) ||
          lengths.reduce((s, n) => s + n, 0) !== state.offset
        )
          continue;
        state.lengths = lengths;
        records.push({ ...state, key, saving: false });
      } catch {
        /* A broken record should not prevent other tasks from resuming. */
      }
    }
  } catch {
    /* Storage may be disabled. */
  }
  return records;
}

async function browserFolder(id: string, create: boolean) {
  const root = await navigator.storage.getDirectory();
  return root.getDirectoryHandle("drive-" + id, { create });
}

async function discardDestination(id: string) {
  const native = getDesktopBridge()?.driveDownloadPart;
  if (native) await native({ action: "discard", id });
  else {
    const root = await navigator.storage.getDirectory();
    await root.removeEntry("drive-" + id, { recursive: true });
  }
}

async function release(session: DownloadSession, key: string) {
  try {
    await releaseDownload(session);
    if (key) localStorage.removeItem(key);
  } catch {
    /* Retry after connectivity or the same account returns. */
  }
}

export function retryDownloadCleanup(account: string) {
  if (!account) return;
  const cleanup = prefix(account) + "cleanup.";
  try {
    for (const key of Object.keys(localStorage)) {
      if (!key.startsWith(cleanup)) continue;
      const id = key.slice(cleanup.length);
      const driveID = localStorage.getItem(key);
      if (validID.test(id) && driveID) void release({ driveID, id }, key);
    }
  } catch {
    /* Storage may be disabled. */
  }
}

export function disposeDownload(state: DownloadCheckpoint, completed = false) {
  const { key, id, driveID } = state;
  state.key = "";
  receiving.delete(state);
  const cleanup = key ? key.slice(0, -id.length) + "cleanup." + id : "";
  if (key) {
    try {
      localStorage.removeItem(key);
      localStorage.setItem(cleanup, driveID);
    } catch {
      /* Cleanup can still run immediately. */
    }
  }
  void release({ driveID, id }, cleanup);
  if (!completed && !state.memory) void discardDestination(id).catch(() => {});
}

async function digest(bytes: ArrayBuffer) {
  const hash = await crypto.subtle.digest("SHA-256", bytes);
  return Array.from(new Uint8Array(hash), (b) => b.toString(16).padStart(2, "0")).join("");
}

async function savePart(state: DownloadCheckpoint, bytes: ArrayBuffer) {
  const { id, offset } = state;
  const native = getDesktopBridge()?.driveDownloadPart;
  if (native) {
    if ((await native({ action: "write", id, offset, bytes })) === "invalid")
      throw { code: "drive_download_partial_invalid" };
  } else {
    if (state.memory) {
      state.memory[state.hashes.length] = bytes;
      return;
    }
    let dir;
    try {
      dir = await browserFolder(id, true);
    } catch (error) {
      if (offset || !(error instanceof DOMException) || !["SecurityError", "NotAllowedError"].includes(error.name))
        throw error;
      // Storage can be unavailable in a private window. Retain this tab's parts only.
      state.memory = [bytes];
      try {
        if (state.key) localStorage.removeItem(state.key);
      } catch {
        /* Storage unavailable. */
      }
      return;
    }
    const part = await dir.getFileHandle(String(offset), { create: true });
    const writer = await part.createWritable();
    try {
      await writer.write(bytes);
      await writer.close();
    } catch (error) {
      await writer.abort().catch(() => {});
      throw error;
    }
  }
}

async function publish(state: DownloadCheckpoint, signal: AbortSignal) {
  const { name, is_dir, id, hashes, offset } = state;
  const filename = name + (is_dir ? ".zip" : "");
  const native = getDesktopBridge()?.driveDownloadPart;
  if (native) {
    const result = await native({ action: "publish", id, filename, size: offset, hashes, lengths: state.lengths });
    if (result === "invalid") throw { code: "drive_download_partial_invalid" };
    if (!result) throw { code: "drive_download_save_failed" };
    return result;
  }
  const parts: BlobPart[] = state.memory ?? [];
  const dir = !state.memory && hashes.length ? await browserFolder(id, false) : undefined;
  let position = 0;
  for (let i = 0; dir && i < hashes.length; i++) {
    signal.throwIfAborted();
    const file = await (await dir.getFileHandle(String(position))).getFile();
    position += state.lengths[i];
    if ((await digest(await file.arrayBuffer())) !== hashes[i]) throw { code: "drive_download_partial_invalid" };
    parts.push(file);
  }
  signal.throwIfAborted();
  const blob = new Blob(parts, { type: "application/octet-stream" });
  if (blob.size !== offset) throw { code: "drive_download_partial_invalid" };
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  // Keep OPFS snapshots alive until the browser has taken the download.
  setTimeout(() => {
    URL.revokeObjectURL(url);
    if (dir) void discardDestination(id).catch(() => {});
  }, 60000);
}

export function downloadProgress(state: DownloadCheckpoint) {
  return {
    loaded: state.preparing ? (state.prepared ?? 0) : state.offset + (receiving.get(state)?.byteLength ?? 0),
    total: state.size,
    preparing: state.preparing,
    saving: state.saving,
  };
}

function destinationError(error: unknown) {
  if (
    apiErrorCode(error) === "drive_download_partial_invalid" ||
    (error instanceof DOMException && error.name === "NotFoundError")
  )
    return { code: "drive_download_partial_invalid" };
  return { code: "drive_download_save_failed" };
}

async function receivePart(state: DownloadCheckpoint, size: number, signal: AbortSignal, report: () => void) {
  let bytes: ArrayBuffer;
  try {
    bytes = await readDownloadPart(state, state.offset, size, signal, (prefix) => {
      if (signal.aborted) return;
      receiving.set(state, prefix);
      report();
    });
  } catch (error) {
    const prefix = receiving.get(state);
    if (signal.reason !== pauseDownload || !prefix) throw error;
    // A manual pause keeps the exact prefix displayed to the user.
    bytes = prefix.slice().buffer;
  }
  const hash = state.memory ? "" : await digest(bytes);
  if (signal.reason !== pauseDownload || !receiving.has(state)) signal.throwIfAborted();
  try {
    await savePart(state, bytes);
  } catch (error) {
    throw destinationError(error);
  }
  state.hashes.push(hash);
  state.lengths.push(bytes.byteLength);
  state.offset += bytes.byteLength;
  persistDownload(state);
}

export async function receiveDownload(state: DownloadCheckpoint, signal: AbortSignal, report: () => void) {
  const { directory, name, is_dir } = state;
  const path = directory ? directory + "/" + name : name;
  let info = await startDownload(state, path, is_dir, signal);
  signal.throwIfAborted();
  if (state.version && state.version !== info.version) throw { code: "drive_download_changed" };
  state.version = info.version;
  for (;;) {
    if (info.version !== state.version) throw { code: "drive_download_changed" };
    state.size = info.size;
    state.preparing = info.preparing;
    state.prepared = info.prepared;
    persistDownload(state);
    report();
    if (!info.preparing) break;
    signal.throwIfAborted();
    info = await prepareDownload(state, signal);
    signal.throwIfAborted();
  }
  if (state.offset > info.size) throw { code: "drive_download_partial_invalid" };
  while (state.offset < info.size) {
    signal.throwIfAborted();
    try {
      await receivePart(state, info.size, signal, report);
    } finally {
      receiving.delete(state);
    }
    report();
  }
  signal.throwIfAborted();
  state.saving = true;
  report();
  try {
    const result = await publish(state, signal);
    disposeDownload(state, true);
    return result;
  } catch (error) {
    throw destinationError(error);
  } finally {
    state.saving = false;
  }
}
