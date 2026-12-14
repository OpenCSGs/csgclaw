import { apiErrorFromText, post, readResponseText, request, resolveRequestPath } from "./client";

import type { DriveUsage } from "./driveWorkspace";

export type DriveEntryRef = { path: string; is_dir: boolean };
export type DriveFile = DriveEntryRef & { name: string; size_bytes?: number; modified_at: string; mime_type: string };
export type DriveSelectionEntry = Pick<DriveFile, "name" | "is_dir">;
const base = "api/v1/local/drive/files/";

export function driveFileContentURL(driveID: string, path: string) {
  return resolveRequestPath(base + "content?" + new URLSearchParams({ drive_id: driveID, path }));
}

type DriveSearchResults = Pick<DriveUsage, "status" | "calculated_at"> & {
  entries: DriveEntryRef[];
  next_cursor?: number;
};

export function searchDriveFiles(driveID: string, query: string, cursor: number, signal?: AbortSignal) {
  return post<DriveSearchResults>(base + "search", { drive_id: driveID, query, cursor }, { signal });
}

export async function listDriveFiles(driveID: string, path: string, signal?: AbortSignal, requireMount = false) {
  const { entries } = await post<{ entries: DriveFile[] }>(
    base + "list",
    { drive_id: driveID, path, require_mount: requireMount },
    { signal },
  );
  return entries;
}
export async function getDriveChildFolderCounts(driveID: string, path: string, signal?: AbortSignal) {
  const { folder_counts } = await post<{ folder_counts: Record<string, number> }>(
    base + "folder-counts",
    { drive_id: driveID, path, require_mount: true },
    { signal },
  );
  return folder_counts;
}
export function createDriveDirectory(driveID: string, path: string, requireMount = false) {
  return post<void>(base + "mkdir", { drive_id: driveID, path, require_mount: requireMount });
}
export function deleteDriveEntry(driveID: string, path: string, isDir: boolean) {
  return post<void>(base + "delete", { drive_id: driveID, path, is_dir: isDir });
}
export function uploadDriveFile(driveID: string, path: string, file: File, signal?: AbortSignal) {
  return request<void>(base + "upload?" + new URLSearchParams({ drive_id: driveID, path }), {
    method: "POST",
    headers: { "Content-Type": "application/octet-stream" },
    body: file,
    signal,
  });
}
export function openDriveEntry(driveID: string, path: string) {
  return post<void>(base + "open", { drive_id: driveID, path });
}

export async function downloadDriveEntries(
  driveID: string,
  path: string,
  entries: DriveSelectionEntry[],
  signal: AbortSignal,
) {
  const response = await fetch(resolveRequestPath(base + "download"), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ drive_id: driveID, path, entries }),
    signal,
  });
  if (!response.ok) {
    throw apiErrorFromText(response.status, (await readResponseText(response)) || response.statusText);
  }
  const filename = response.headers.get("Content-Disposition")?.match(/filename\*=UTF-8''([^;]+)/i)?.[1];
  if (!filename) throw { code: "drive_file_transfer_failed" };
  return { filename: decodeURIComponent(filename), blob: await response.blob() };
}
