import { apiErrorFromText, post, resolveRequestPath } from "./client";

import type { DriveUsage } from "./driveWorkspace";

export type DriveEntryRef = { path: string; is_dir: boolean };
export type DriveFile = DriveEntryRef & { name: string; size_bytes?: number; modified_at?: string; mime_type: string };
export type DriveSelectionEntry = Pick<DriveFile, "name" | "is_dir">;
const base = "api/v1/local/drive/files/";

export function driveFileContentURL(driveID: string, path: string) {
  return resolveRequestPath(base + "content?" + new URLSearchParams({ drive_id: driveID, path }));
}

type DriveSearchResults = Pick<DriveUsage, "status" | "calculated_at"> & {
  entries: DriveEntryRef[];
  next_cursor?: number;
};

export function searchDriveFiles(
  driveID: string,
  query: string,
  cursor: number,
  signal?: AbortSignal,
  hideHidden = false,
) {
  return post<DriveSearchResults>(
    base + "search",
    { drive_id: driveID, query, cursor, hide_hidden: hideHidden },
    { signal },
  );
}

export async function listDriveFiles(driveID: string, path: string, signal?: AbortSignal, requireMount = false) {
  const { entries } = await post<{ entries: DriveFile[] }>(
    base + "list",
    { drive_id: driveID, path, require_mount: requireMount },
    { signal },
  );
  return entries;
}
export async function getDriveChildFolderCounts(
  driveID: string,
  path: string,
  signal?: AbortSignal,
  hideHidden = false,
) {
  const { folder_counts } = await post<{ folder_counts: Record<string, number> }>(
    base + "folder-counts",
    { drive_id: driveID, path, require_mount: true, hide_hidden: hideHidden },
    { signal },
  );
  return folder_counts;
}
export function createDriveDirectory(driveID: string, path: string, requireMount = false) {
  return post<void>(base + "mkdir", { drive_id: driveID, path, require_mount: requireMount });
}
export function ensureDriveDirectory(driveID: string, path: string, signal: AbortSignal) {
  return post<void>(base + "mkdir", { drive_id: driveID, path, exist_ok: true }, { signal });
}
export function deleteDriveEntry(driveID: string, path: string, isDir: boolean) {
  return post<void>(base + "delete", { drive_id: driveID, path, is_dir: isDir });
}
export function openDriveEntry(driveID: string, path: string) {
  return post<void>(base + "open", { drive_id: driveID, path });
}

type TransferProgress = (loaded: number, total?: number) => void;

// XHR reports bytes in both directions, including uploads of a single large file.
async function transfer(
  url: string,
  body: File | string | null,
  signal: AbortSignal,
  progress: TransferProgress,
  filePath?: string,
) {
  signal.throwIfAborted();
  const xhr = new XMLHttpRequest();
  xhr.open(body === null ? "GET" : "POST", url);
  xhr.responseType = "blob";
  if (body !== null)
    xhr.setRequestHeader("Content-Type", typeof body === "string" ? "application/json" : "application/octet-stream");
  const source = body instanceof File ? xhr.upload : xhr;
  source.onprogress = (event) => progress(event.loaded, event.lengthComputable ? event.total : undefined);
  const abort = () => xhr.abort();
  signal.addEventListener("abort", abort, { once: true });
  try {
    await new Promise<void>((resolve, reject) => {
      xhr.onload = () => resolve();
      xhr.onabort = () => reject(new DOMException("Aborted", "AbortError"));
      xhr.onerror = () => reject({ code: "drive_file_transfer_failed", status: 0 });
      xhr.send(body);
    });
  } finally {
    signal.removeEventListener("abort", abort);
  }
  if (xhr.status < 200 || xhr.status >= 300) {
    const error = apiErrorFromText(xhr.status, (await xhr.response?.text()) || xhr.statusText);
    error.filePath ??= filePath;
    throw error;
  }
  return xhr;
}

export type UploadConflictAction = "overwrite" | "rename";

export async function uploadDriveFile(
  driveID: string,
  path: string,
  file: File,
  signal: AbortSignal,
  progress: TransferProgress,
  conflict?: UploadConflictAction,
): Promise<string | void> {
  const query = new URLSearchParams({ drive_id: driveID, path });
  if (conflict) query.set("conflict", conflict);
  const xhr = await transfer(resolveRequestPath(base + "upload?" + query), file, signal, progress);
  if (conflict === "rename") {
    const saved = JSON.parse(await xhr.response.text()) as { name: string };
    return saved.name;
  }
}

export async function downloadDriveEntries(
  driveID: string,
  path: string,
  entries: DriveSelectionEntry[],
  signal: AbortSignal,
  progress: TransferProgress,
) {
  if (entries.length === 1 && !entries[0].is_dir) {
    const filename = entries[0].name;
    const filePath = path ? path + "/" + filename : filename;
    const xhr = await transfer(driveFileContentURL(driveID, filePath), null, signal, progress, filePath);
    return { filename, blob: xhr.response as Blob };
  }
  const body = JSON.stringify({ drive_id: driveID, path, entries });
  const xhr = await transfer(resolveRequestPath(base + "download"), body, signal, progress);
  const filename = xhr.getResponseHeader("Content-Disposition")?.match(/filename\*=UTF-8''([^;]+)/i)?.[1];
  if (!filename) throw { code: "drive_file_transfer_failed" };
  return { filename: decodeURIComponent(filename), blob: xhr.response as Blob };
}
