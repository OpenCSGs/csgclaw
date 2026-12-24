import { post } from "@/api/client";

export type PersonalDrive = {
  drive_id: string;
  legacy_drive_ids?: string[];
  user_id: string;
  mount_point: string;
  can_open_locally: boolean;
  mount_status?: "mounted" | "not_mounted" | "unknown";
};
export type DriveScanStatus = "calculating" | "ready" | "unavailable";

export type DriveUsage = {
  quota_bytes?: number;
  used_bytes?: number;
  directory_bytes: Record<string, number> | null;
  calculated_at?: string;
  status: DriveScanStatus;
};

export function getDriveUsage(driveID: string, path: string, signal?: AbortSignal, refresh = false) {
  return post<DriveUsage>("api/v1/local/drive/usage", { drive_id: driveID, path, refresh }, { signal });
}

export function getPersonalDrive(signal: AbortSignal) {
  return post<PersonalDrive>("api/v1/local/drive/personal", {}, { signal });
}

export async function getMissingDriveDirectories(driveID: string, paths: string[], signal: AbortSignal) {
  const { missing_paths } = await post<{ missing_paths: string[] }>(
    "api/v1/local/drive/missing-directories",
    { drive_id: driveID, paths },
    { signal },
  );
  return missing_paths;
}
