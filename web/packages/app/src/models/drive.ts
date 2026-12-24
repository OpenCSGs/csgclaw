import type { PersonalDrive } from "@/api/driveWorkspace";

// Task IDs follow a user across sites. Listings and recent folders belong to one connection.
export type DriveConnection = PersonalDrive & { site?: readonly [string, string] };

export function driveConnectionKey(drive: DriveConnection) {
  return JSON.stringify([drive.drive_id, drive.site ?? drive.mount_point]);
}

export function isHiddenPath(path: string) {
  return path.startsWith(".") || path.includes("/.");
}
