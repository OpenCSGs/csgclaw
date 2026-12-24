import type { DriveSelectionEntry, UploadConflictAction } from "@/api/driveFiles";
import { completeUpload, releaseUpload, sendUploadPart, startUpload, uploadPartSize } from "@/api/driveUploads";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";
import { DRIVE_UPLOAD_PREFIX } from "@/shared/storage/keys";
import { originalFile, type UploadItem } from "./folderSelection";

type SourceInfo = { name: string; webkitRelativePath: string; size: number; lastModified: number };
export type UploadEntry = UploadItem | SourceInfo;
export type Checkpoint = {
  source?: string;
  selected?: File;
  upload?: string;
  offset: number;
  conflict?: UploadConflictAction;
};

export type Upload = {
  direction: "upload";
  files: UploadEntry[];
  failures: { file: UploadEntry; error: unknown }[];
  pending: Map<UploadEntry, Checkpoint>;
  record?: string;
  skipped: number;
  uploaded: number;
  bytes: number;
  total: number;
  saving?: boolean;
  paused?: boolean;
};

type QueuedUpload = Upload & DriveSelectionEntry & { driveID: string; directory: string };
type Manifest = Pick<
  QueuedUpload,
  "driveID" | "directory" | "name" | "is_dir" | "skipped" | "uploaded" | "bytes" | "total" | "paused"
> & {
  entries: [Exclude<UploadEntry, File>, Omit<Checkpoint, "selected">][];
};

function randomID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (v) => v.toString(16).padStart(2, "0")).join("");
}

function prefix(account: string) {
  return DRIVE_UPLOAD_PREFIX + account + ".";
}

// Serialize only unfinished items. Neither source bytes nor absolute paths
// nor storage credentials are written to browser storage.
export function persistUpload(task: QueuedUpload) {
  if (!task.record) return;
  try {
    if (!task.pending.size) {
      localStorage.removeItem(task.record);
      return;
    }
    const { driveID, directory, name, is_dir, skipped, uploaded, bytes, total } = task;
    const entries: Manifest["entries"] = Array.from(task.pending, ([file, { source, offset, upload, conflict }]) => [
      "directory" in file
        ? file
        : {
            name: file.name,
            webkitRelativePath: file.webkitRelativePath || "",
            size: file.size,
            lastModified: file.lastModified,
          },
      { source, offset, upload, conflict },
    ]);
    localStorage.setItem(
      task.record,
      JSON.stringify({
        driveID,
        directory,
        name,
        is_dir,
        skipped,
        uploaded,
        bytes,
        total,
        entries,
        paused: task.paused,
      } satisfies Manifest),
    );
  } catch {
    // Storage may be disabled. Keep the in-memory transfer usable.
  }
}

function forgetSource(source?: string) {
  if (source)
    void getDesktopBridge()
      ?.forgetDriveUpload?.(source)
      .catch(() => {});
}

export function rememberUpload(task: QueuedUpload, account: string) {
  if (account) task.record = prefix(account) + randomID();
  for (const file of task.files) task.pending.set(file, { offset: 0 });
  persistUpload(task);
  rememberSources(task);
}

function rememberSources(task: QueuedUpload) {
  const remember = getDesktopBridge()?.rememberDriveUpload;
  if (!remember || !task.record) return;
  for (const [file, state] of task.pending) {
    const selected = state.selected ?? (file instanceof File ? file : undefined);
    if (!selected || state.source) continue;
    void remember(originalFile(selected))
      .then((source) => {
        if (!task.pending.has(file)) return forgetSource(source);
        state.source = source;
        persistUpload(task);
      })
      .catch(() => {});
  }
}

export function restoredUploads(account: string) {
  const restored: QueuedUpload[] = [];
  if (!account) return restored;
  try {
    for (const record of Object.keys(localStorage)) {
      if (!record.startsWith(prefix(account)) || !/^[a-f0-9]{32}$/.test(record.slice(prefix(account).length))) continue;
      try {
        const { entries, driveID, directory, name, is_dir, skipped, uploaded, bytes, total, paused }: Manifest =
          JSON.parse(localStorage.getItem(record) || "null");
        if (
          !directory ||
          !driveID ||
          !Array.isArray(entries) ||
          !entries.length ||
          !entries.every(
            ([file, state]) =>
              typeof file.name === "string" &&
              Number.isSafeInteger(file.size) &&
              file.size >= 0 &&
              Number.isSafeInteger(state.offset) &&
              state.offset >= 0 &&
              state.offset <= file.size &&
              (!state.upload || /^[a-f0-9]{32}$/.test(state.upload)),
          )
        )
          continue;
        const pending = new Map<UploadEntry, Checkpoint>(entries);
        restored.push({
          name,
          is_dir,
          driveID,
          directory,
          skipped,
          uploaded,
          bytes,
          total,
          direction: "upload",
          record,
          pending,
          paused,
          files: Array.from(pending.keys()),
          failures: [],
        });
      } catch {
        /* Ignore an incomplete record without losing the other tasks. */
      }
    }
  } catch {
    /* Access to storage is optional. */
  }
  return restored;
}

export function confirmedBytes(task: Upload) {
  let total = task.bytes;
  for (const state of task.pending.values()) total += state.offset;
  return total;
}

export function needsSelection(task: Upload) {
  for (const [entry, state] of task.pending) {
    if (!("directory" in entry) && !(entry instanceof File) && !state.selected && !state.source) return true;
  }
  return false;
}

export function selectSources(task: QueuedUpload, files: UploadItem[]) {
  const byPath = new Map(files.map((file) => [file.webkitRelativePath || file.name, file]));
  const selected = new Map<Checkpoint, File>();
  for (const [entry, state] of task.pending) {
    if ("directory" in entry) continue;
    const file = byPath.get(entry.webkitRelativePath || entry.name);
    if (!(file instanceof File) || file.size !== entry.size || file.lastModified !== entry.lastModified) return false;
    selected.set(state, file);
  }
  for (const [state, file] of selected) {
    forgetSource(state.source);
    state.source = undefined;
    state.selected = file;
  }
  rememberSources(task);
  return true;
}

// A canceled upload may be offline. Retain its cleanup request until the
// same account can reach the server, even if the transfer row is removed.
async function release(driveID: string, id: string, record?: string) {
  try {
    await releaseUpload(driveID, id);
    if (record) localStorage.removeItem(record);
  } catch {
    /* Retried on reconnect and next sign-in. */
  }
}

export function retryReleases(account: string) {
  if (!account) return;
  try {
    const key = prefix(account) + "cleanup.";
    for (const record of Object.keys(localStorage)) {
      if (!record.startsWith(key)) continue;
      const id = record.slice(key.length);
      const driveID = localStorage.getItem(record);
      if (driveID && /^[a-f0-9]{32}$/.test(id)) void release(driveID, id, record);
    }
  } catch {
    /* Browser storage is optional. */
  }
}

export function resetParts(task: QueuedUpload, state: Checkpoint) {
  if (state.upload) {
    const record = task.record?.replace(/[a-f0-9]{32}$/, "cleanup." + state.upload);
    try {
      if (record) localStorage.setItem(record, task.driveID);
    } catch {
      /* Attempt cleanup immediately. */
    }
    void release(task.driveID, state.upload, record);
  }
  state.upload = undefined;
  state.offset = 0;
}

export function finishEntry(task: QueuedUpload, file: UploadEntry) {
  const state = task.pending.get(file);
  if (!state) return;
  task.pending.delete(file);
  forgetSource(state.source);
  resetParts(task, state);
}

export function discardUpload(task: QueuedUpload) {
  for (const file of task.pending.keys()) finishEntry(task, file);
  persistUpload(task);
}

async function sourcePart(file: SourceInfo, state: Checkpoint, offset: number) {
  const selected = state.selected ?? (file instanceof File ? file : undefined);
  if (selected) return selected.slice(offset, offset + uploadPartSize);
  const read = getDesktopBridge()?.readDriveUpload;
  if (state.source && read) {
    try {
      return new Blob([await read(state.source, offset)]);
    } catch {
      forgetSource(state.source);
      state.source = undefined;
    }
  }
  throw { code: "drive_upload_changed" };
}

export async function sourceFile(file: SourceInfo, state: Checkpoint) {
  if (state.selected) return state.selected;
  if (file instanceof File) return file;
  return new File([await sourcePart(file, state, 0)], file.name, { lastModified: file.lastModified });
}

async function digest(part: Blob) {
  const bytes = await crypto.subtle.digest("SHA-256", await part.arrayBuffer());
  return Array.from(new Uint8Array(bytes), (b) => b.toString(16).padStart(2, "0")).join("");
}

export async function uploadParts(
  task: QueuedUpload,
  path: string,
  file: SourceInfo,
  state: Checkpoint,
  signal: AbortSignal,
  report: () => void,
) {
  const { driveID } = task;
  const id = (state.upload ??= randomID());
  persistUpload(task);
  const start = await startUpload(driveID, id, path, file.size, state.conflict, signal);
  signal.throwIfAborted();
  if (start.done) return start.path.split("/").pop();
  // A browser picker supplies a new File after reload. Verify the confirmed
  // prefix locally before sending any bytes from the replacement selection.
  if (state.selected || !(file instanceof File)) {
    for (const [index, hash] of (start.digests || []).entries()) {
      signal.throwIfAborted();
      if ((await digest(await sourcePart(file, state, index * uploadPartSize))) !== hash)
        throw { code: "drive_upload_changed" };
    }
  }
  signal.throwIfAborted();
  state.offset = start.offset;
  report();
  while (state.offset < file.size) {
    signal.throwIfAborted();
    const chunk = await sourcePart(file, state, state.offset);
    signal.throwIfAborted();
    const number = state.offset / uploadPartSize + 1;
    const result = await sendUploadPart(driveID, id, number, chunk, signal);
    signal.throwIfAborted();
    if (result.offset !== state.offset + chunk.size) throw { code: "drive_upload_changed" };
    state.offset = result.offset;
    persistUpload(task);
    report();
  }
  signal.throwIfAborted();
  if (!task.is_dir) task.saving = true;
  try {
    report();
    const result = await completeUpload(driveID, id, signal);
    return result.path.split("/").pop();
  } finally {
    task.saving = false;
  }
}
