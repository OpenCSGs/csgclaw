import { request } from "@/api/client";

export type DriveDirectory = { bucket: string; prefix: string };
export type DriveWorkspace = DriveDirectory & {
  user_id: string;
  workspace_name?: string;
  use_server_modtime?: boolean;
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
  return request<{ address: string; can_open_locally?: boolean }>("api/v1/local/drive/defaults", {
    method: "POST",
    json: {},
    signal,
  });
}

export function listDriveDirectories(selection: DriveDirectory & { address: string }, signal?: AbortSignal) {
  return request<DriveListing>("api/v1/local/drive/directories", { method: "POST", json: selection, signal });
}

export function connectDrive(address: string, signal: AbortSignal) {
  return request<DriveListing>("api/v1/local/drive/connect", {
    method: "POST",
    json: { address },
    signal,
  });
}

export type SavedDrive = DriveWorkspace & { id: string; mount_point: string };

export type PersonalDrive = Pick<SavedDrive, "id" | "user_id" | "mount_point">;
export function getPersonalDrive(signal: AbortSignal) {
  return request<PersonalDrive>("api/v1/local/drive/personal", { method: "POST", json: {}, signal });
}

export function listCloudDrives(signal?: AbortSignal) {
  return request<SavedDrive[]>("api/v1/local/drive/resources", {
    method: "POST",
    json: {},
    signal,
  });
}

export function saveCloudDrive(id: string, drive: DriveWorkspace, mountPoint: string) {
  const { address, bucket, prefix, use_server_modtime } = drive;
  return request<SavedDrive>("api/v1/local/drive/resources/save", {
    method: "POST",
    json: { id, resource: { address, bucket, prefix, use_server_modtime, mount_point: mountPoint } },
  });
}

export function removeCloudDrive(id: string) {
  return request("api/v1/local/drive/resources/remove", { method: "POST", json: { id } });
}

export function cloudDriveLabel(drive: SavedDrive) {
  return drive.prefix ? drive.bucket + "/" + drive.prefix : drive.bucket;
}
