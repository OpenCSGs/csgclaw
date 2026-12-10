import { apiErrorFromText, post, request, resolveRequestPath } from "./client";

export type DriveFile = { name: string; path: string; isDir: boolean; size: number; modTime: string; mimeType: string };
const base = "api/v1/local/drive/files/";

export function listDriveFiles(resource: string, path: string, signal?: AbortSignal) {
  return post<DriveFile[]>(base + "list", { resource, path }, { signal });
}
export function getDriveChildFolderCounts(resource: string, path: string, signal?: AbortSignal) {
  return post<Record<string, number>>(base + "folder-counts", { resource, path }, { signal });
}
export function createDriveDirectory(resource: string, path: string) {
  return post<void>(base + "mkdir", { resource, path });
}
export function uploadDriveFile(resource: string, path: string, file: File, signal?: AbortSignal) {
  return request<void>(base + "upload?" + new URLSearchParams({ resource, path }), {
    method: "POST",
    headers: { "Content-Type": "application/octet-stream" },
    body: file,
    signal,
  });
}
export async function readDriveContent(resource: string, path: string, names?: string[], signal?: AbortSignal) {
  const response = await fetch(resolveRequestPath(base + "content"), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ resource, path, names }),
    signal,
  });
  if (!response.ok) throw apiErrorFromText(response.status, await response.text());
  return response.blob();
}

export function openDriveEntry(resource: string, path: string) {
  return post<void>(base + "open", { resource, path });
}
