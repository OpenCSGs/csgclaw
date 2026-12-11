import { post, request } from "./client";

export type DriveFile = { name: string; path: string; isDir: boolean; size: number; modTime: string; mimeType: string };
const base = "api/v1/local/drive/files/";

export type DriveSearchEntry = { path: string; isDir: boolean };
type DriveSearchResults = {
  status: "calculating" | "ready" | "unavailable";
  entries: DriveSearchEntry[];
  next_cursor?: number;
};

export function searchDriveFiles(resource: string, query: string, cursor: number, signal?: AbortSignal) {
  return post<DriveSearchResults>(base + "search", { resource, query, cursor }, { signal });
}

export function listDriveFiles(resource: string, path: string, signal?: AbortSignal, requireMount = false) {
  return post<DriveFile[]>(base + "list", { resource, path, require_mount: requireMount }, { signal });
}
export function getDriveChildFolderCounts(resource: string, path: string, signal?: AbortSignal) {
  return post<Record<string, number>>(base + "folder-counts", { resource, path, require_mount: true }, { signal });
}
export function createDriveDirectory(resource: string, path: string) {
  return post<void>(base + "mkdir", { resource, path });
}
export function deleteDriveEntry(resource: string, path: string, directory: boolean) {
  return post<void>(base + "delete", { resource, path, directory });
}
export function uploadDriveFile(resource: string, path: string, file: File, signal?: AbortSignal) {
  return request<void>(base + "upload?" + new URLSearchParams({ resource, path }), {
    method: "POST",
    headers: { "Content-Type": "application/octet-stream" },
    body: file,
    signal,
  });
}
export function openDriveEntry(resource: string, path: string) {
  return post<void>(base + "open", { resource, path });
}
