import { post, request } from "@/api/client";

export type PersonalDrive = { id: string; user_id: string; mount_point: string; can_open_locally: boolean };

export type DriveUsage = {
  quota_bytes?: number;
  used_bytes?: number;
  directory_bytes: Record<string, number> | null;
  calculated_at?: string;
  status: "calculating" | "ready" | "unavailable";
};

export function getDriveUsage(resource: string, path: string, signal?: AbortSignal, refresh = false) {
  return post<DriveUsage>("api/v1/local/drive/usage", { resource, path, refresh }, { signal });
}

export function getPersonalDrive(signal: AbortSignal) {
  return request<PersonalDrive>("api/v1/local/drive/personal", { method: "POST", json: {}, signal });
}

export function getMissingDriveDirectories(resource: string, paths: string[], signal: AbortSignal) {
  return post<string[]>("api/v1/local/drive/missing-directories", { resource, paths }, { signal });
}
