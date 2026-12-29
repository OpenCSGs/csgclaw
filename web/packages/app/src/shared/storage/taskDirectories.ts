import { driveConnectionKey, isHiddenPath, type DriveConnection } from "@/models/drive";
import { SCION_RECENT_REPOSITORIES_PREFIX, TASK_DIRECTORIES_STORAGE_KEY } from "./keys";
import { writeWorkspacePreference } from "./workspacePreferences";

function readPaths(key: string, limit: number): string[] {
  try {
    const paths: unknown = JSON.parse(window.localStorage.getItem(key) || "[]");
    return Array.isArray(paths)
      ? [...new Set(paths.filter((path): path is string => typeof path === "string" && Boolean(path.trim())))].slice(
          0,
          limit,
        )
      : [];
  } catch {
    return [];
  }
}

export function readTaskDirectories(): string[] {
  return readPaths(TASK_DIRECTORIES_STORAGE_KEY, 20);
}

export function readRecentScionRepositories(owner?: string): string[] {
  return owner ? readPaths(SCION_RECENT_REPOSITORIES_PREFIX + owner, 5) : [];
}

export function rememberScionRepository(owner: string | undefined, repo: string) {
  if (!owner || !repo) return;
  const recent = [repo, ...readRecentScionRepositories(owner).filter((path) => path !== repo)].slice(0, 5);
  writeWorkspacePreference(SCION_RECENT_REPOSITORIES_PREFIX + owner, JSON.stringify(recent));
}

export function rememberTaskDirectory(path: string): string[] {
  const paths = [...new Set([path, ...readTaskDirectories()].filter(Boolean))].slice(0, 20);
  writeWorkspacePreference(TASK_DIRECTORIES_STORAGE_KEY, JSON.stringify(paths));
  return paths;
}

export type CloudTaskDirectory = { id: string; connection: string; directory: string; path: string };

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

export function cloudTaskDirectory(drive: DriveConnection, path: string): CloudTaskDirectory {
  const directory = [drive.mount_point, ...path.split("/").filter(Boolean)].join(separator(drive.mount_point));
  return { id: drive.drive_id, connection: driveConnectionKey(drive), path, directory };
}

function readCloudFolders(connection: string): string[] {
  try {
    const stored: unknown = JSON.parse(localStorage.getItem("csgclaw.taskEntry.driveFolders." + connection) || "[]");
    return Array.isArray(stored)
      ? stored.filter((path) => typeof path === "string" && validDriveFolder(path)).slice(0, 20)
      : [];
  } catch {
    return [];
  }
}

export function readCloudTaskDirectories(drive: DriveConnection, showHidden = true): CloudTaskDirectory[] {
  return readCloudFolders(driveConnectionKey(drive))
    .filter((path) => showHidden || !isHiddenPath(path))
    .map((path) => cloudTaskDirectory(drive, path));
}

export function forgetCloudTaskDirectories(connection: string, missing: string[]) {
  if (!missing.length) return;
  const paths = readCloudFolders(connection).filter((path) => !missing.includes(path));
  writeWorkspacePreference("csgclaw.taskEntry.driveFolders." + connection, JSON.stringify(paths));
}

export function rememberCloudTaskDirectory({ connection, path }: CloudTaskDirectory) {
  const paths = [path, ...readCloudFolders(connection).filter((item) => item !== path)].slice(0, 20);
  writeWorkspacePreference("csgclaw.taskEntry.driveFolders." + connection, JSON.stringify(paths));
}
