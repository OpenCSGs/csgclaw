import { request } from "@/api/client";

export type DriveDirectory = { bucket: string; prefix: string };
export type DriveWorkspace = DriveDirectory & { user_id: string; address?: string };
export type DriveListing = {
  user_id: string;
  roots: DriveDirectory[];
  children: string[];
  platform: string;
};

export function getDriveDefaults(signal: AbortSignal) {
  return request<{ address: string }>("api/v1/local/drive/defaults", { method: "POST", json: {}, signal });
}

export function listDriveDirectories(selection: DriveWorkspace, signal?: AbortSignal) {
  return request<DriveListing>("api/v1/local/drive/directories", { method: "POST", json: selection, signal });
}
