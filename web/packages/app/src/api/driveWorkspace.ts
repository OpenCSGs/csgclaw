import { request } from "@/api/client";

export type DriveDirectory = { bucket: string; prefix: string };
export type DriveWorkspace = DriveDirectory & { user_id: string };
export type DriveListing = {
  user_id: string;
  roots: DriveDirectory[];
  children: string[];
  platform: string;
};

export function listDriveDirectories(directory?: DriveDirectory, signal?: AbortSignal) {
  return request<DriveListing>("api/v1/local/drive/directories", { method: "POST", json: directory ?? {}, signal });
}
