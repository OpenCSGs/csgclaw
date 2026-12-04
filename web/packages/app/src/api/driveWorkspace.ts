import { request } from "@/api/client";

export type DriveDirectory = { bucket: string; prefix: string };
export type DriveWorkspace = DriveDirectory & {
  user_id: string;
  workspace_name?: string;
  key_ref?: string;
  address?: string;
};
export type DriveListing = {
  user_id: string;
  workspace_name: string;
  roots: DriveDirectory[];
  children: string[];
  platform: string;
};

export function getDriveDefaults(signal: AbortSignal) {
  return request<{ address: string }>("api/v1/local/drive/defaults", { method: "POST", json: {}, signal });
}

export function listDriveDirectories(
  selection: DriveDirectory & { address: string; user_id: string },
  signal?: AbortSignal,
) {
  return request<DriveListing>("api/v1/local/drive/directories", { method: "POST", json: selection, signal });
}

export function connectDrive(address: string, workspaceName: string, signal: AbortSignal) {
  return request<DriveListing>("api/v1/local/drive/connect", {
    method: "POST",
    json: { address, user_id: workspaceName },
    signal,
  });
}
