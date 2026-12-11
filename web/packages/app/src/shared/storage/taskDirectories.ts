import type { PersonalDrive } from "@/api/driveWorkspace";
import { TASK_DIRECTORIES_STORAGE_KEY } from "./keys";
import { writeWorkspacePreference } from "./workspacePreferences";

export function readTaskDirectories(): string[] {
  try {
    const paths: unknown = JSON.parse(window.localStorage.getItem(TASK_DIRECTORIES_STORAGE_KEY) || "[]");
    return Array.isArray(paths)
      ? [...new Set(paths.filter((path): path is string => typeof path === "string" && Boolean(path.trim())))].slice(
          0,
          20,
        )
      : [];
  } catch {
    return [];
  }
}

export function rememberTaskDirectory(path: string): string[] {
  const paths = [...new Set([path, ...readTaskDirectories()].filter(Boolean))].slice(0, 20);
  writeWorkspacePreference(TASK_DIRECTORIES_STORAGE_KEY, JSON.stringify(paths));
  return paths;
}

export type CloudTaskDirectory = { id: string; directory: string; path: string };

function separator(mount: string) {
  return mount.startsWith("/") ? "/" : "\\";
}

function validDriveFolder(path: string) {
  return (
    path === "" ||
    (!path.includes("\\") && path.split("/").every((part) => part !== "" && part !== "." && part !== ".."))
  );
}

export function relativeDriveFolder(mount: string, directory: string): string | undefined {
  if (directory === mount) return "";
  const prefix = mount + separator(mount);
  if (!directory.startsWith(prefix)) return undefined;
  const path = directory.slice(prefix.length).split(separator(mount)).join("/");
  return validDriveFolder(path) ? path : undefined;
}

export function cloudTaskDirectory(drive: PersonalDrive, path: string): CloudTaskDirectory {
  const directory = [drive.mount_point, ...path.split("/").filter(Boolean)].join(separator(drive.mount_point));
  return { id: drive.drive_id, path, directory };
}

function readCloudFolders(id: string): string[] {
  try {
    const stored: unknown = JSON.parse(localStorage.getItem("csgclaw.taskEntry.driveFolders." + id) || "[]");
    return Array.isArray(stored)
      ? stored.filter((path) => typeof path === "string" && validDriveFolder(path)).slice(0, 20)
      : [];
  } catch {
    return [];
  }
}

export function readCloudTaskDirectories(drive: PersonalDrive): CloudTaskDirectory[] {
  return readCloudFolders(drive.drive_id).map((path) => cloudTaskDirectory(drive, path));
}

export function forgetCloudTaskDirectories(id: string, missing: string[]) {
  if (!missing.length) return;
  const paths = readCloudFolders(id).filter((path) => !missing.includes(path));
  writeWorkspacePreference("csgclaw.taskEntry.driveFolders." + id, JSON.stringify(paths));
}

export function rememberCloudTaskDirectory({ id, path }: CloudTaskDirectory) {
  const paths = [path, ...readCloudFolders(id).filter((item) => item !== path)].slice(0, 20);
  writeWorkspacePreference("csgclaw.taskEntry.driveFolders." + id, JSON.stringify(paths));
}
