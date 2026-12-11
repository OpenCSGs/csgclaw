import { driveRequest, type DriveScanStatus } from "./driveWorkspace";

export type DriveEntryRef = { path: string; is_dir: boolean };
export type DriveFile = DriveEntryRef & { name: string; size_bytes?: number; modified_at: string; mime_type: string };
const base = "files/";

type DriveSearchResults = {
  status: DriveScanStatus;
  entries: DriveEntryRef[];
  next_cursor?: number;
};

export function searchDriveFiles(driveID: string, query: string, cursor: number, signal?: AbortSignal) {
  return driveRequest<DriveSearchResults>(base + "search", { json: { drive_id: driveID, query, cursor }, signal });
}

export async function listDriveFiles(driveID: string, path: string, signal?: AbortSignal, requireMount = false) {
  const { entries } = await driveRequest<{ entries: DriveFile[] }>(base + "list", {
    json: { drive_id: driveID, path, require_mount: requireMount },
    signal,
  });
  return entries;
}
export async function getDriveChildFolderCounts(driveID: string, path: string, signal?: AbortSignal) {
  const { folder_counts } = await driveRequest<{ folder_counts: Record<string, number> }>(base + "folder-counts", {
    json: { drive_id: driveID, path, require_mount: true },
    signal,
  });
  return folder_counts;
}
export function createDriveDirectory(driveID: string, path: string) {
  return driveRequest<void>(base + "mkdir", { json: { drive_id: driveID, path } });
}
export function deleteDriveEntry(driveID: string, path: string, isDir: boolean) {
  return driveRequest<void>(base + "delete", { json: { drive_id: driveID, path, is_dir: isDir } });
}
export function uploadDriveFile(driveID: string, path: string, file: File, signal?: AbortSignal) {
  return driveRequest<void>(base + "upload?" + new URLSearchParams({ drive_id: driveID, path }), {
    headers: { "Content-Type": "application/octet-stream" },
    body: file,
    signal,
  });
}
export function openDriveEntry(driveID: string, path: string) {
  return driveRequest<void>(base + "open", { json: { drive_id: driveID, path } });
}
