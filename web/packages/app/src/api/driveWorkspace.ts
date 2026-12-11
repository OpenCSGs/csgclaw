import { request, type ApiRequestOptions } from "@/api/client";

const driveAPI = "api/v1/local/drive/";

export function driveRequest<T>(operation: string, options: ApiRequestOptions): Promise<T> {
  const path = driveAPI + operation;
  const page = new URL(window.location.href);
  const token = page.searchParams.get("jwt");
  const sandbox = page.pathname.replace(/\/$/, "");
  if (token && page.protocol === "https:" && /\/v1\/sandboxes\/[a-z0-9-]+$/.test(sandbox)) {
    const target = new URL(path, document.baseURI);
    if (target.origin === page.origin && target.pathname.startsWith(sandbox + "/" + driveAPI)) {
      const headers = new Headers(options.headers);
      headers.set("X-CSGClaw-Hub-Token", token);
      return request<T>(target.href, {
        ...options,
        method: "POST",
        headers,
        mode: "same-origin",
        redirect: "error",
        referrerPolicy: "no-referrer",
      });
    }
  }
  return request<T>(path, { ...options, method: "POST", referrerPolicy: "no-referrer" });
}

export type PersonalDrive = { drive_id: string; user_id: string; mount_point: string; can_open_locally: boolean };
export type DriveScanStatus = "calculating" | "ready" | "unavailable";

export type DriveUsage = {
  quota_bytes?: number;
  used_bytes?: number;
  directory_bytes: Record<string, number> | null;
  calculated_at?: string;
  status: DriveScanStatus;
};

export function getDriveUsage(driveID: string, path: string, signal?: AbortSignal, refresh = false) {
  return driveRequest<DriveUsage>("usage", { json: { drive_id: driveID, path, refresh }, signal });
}

export function getPersonalDrive(signal: AbortSignal) {
  return driveRequest<PersonalDrive>("personal", { json: {}, signal });
}

export async function getMissingDriveDirectories(driveID: string, paths: string[], signal: AbortSignal) {
  const { missing_paths } = await driveRequest<{ missing_paths: string[] }>("missing-directories", {
    json: { drive_id: driveID, paths },
    signal,
  });
  return missing_paths;
}
