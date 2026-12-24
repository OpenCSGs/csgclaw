import { post, request } from "./client";
import type { UploadConflictAction } from "./driveFiles";

export const uploadPartSize = 8 * 1024 * 1024;

export type UploadProgress = {
  path: string;
  offset: number;
  digests?: string[];
  done: boolean;
};

function endpoint(drive: string, id: string, action: string) {
  if (!/^[0-9a-f]{32}$/.test(id)) throw new Error("Invalid upload ID");
  return "api/v1/local/drive/files/uploads/" + id + "/" + action + "?" + new URLSearchParams({ drive_id: drive });
}

export function startUpload(
  drive: string,
  id: string,
  path: string,
  size: number,
  conflict: UploadConflictAction | undefined,
  signal: AbortSignal,
) {
  return post<UploadProgress>(endpoint(drive, id, "start"), { path, size, conflict }, { signal });
}

export function sendUploadPart(drive: string, id: string, number: number, body: Blob, signal: AbortSignal) {
  return request<UploadProgress>(endpoint(drive, id, "part") + "&number=" + number, {
    method: "POST",
    body,
    headers: { "Content-Type": "application/octet-stream" },
    signal,
  });
}

export function completeUpload(drive: string, id: string, signal: AbortSignal) {
  return post<UploadProgress>(endpoint(drive, id, "complete"), undefined, { signal });
}

export function releaseUpload(drive: string, id: string) {
  return post<void>(endpoint(drive, id, "cancel"), undefined, { keepalive: true });
}
