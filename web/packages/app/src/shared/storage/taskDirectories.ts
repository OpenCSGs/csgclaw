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

export function readCloudTaskDirectories(account: string): CloudTaskDirectory[] {
  try {
    const items: unknown = JSON.parse(localStorage.getItem(account) || "[]");
    return Array.isArray(items)
      ? items
          .filter(
            (x): x is CloudTaskDirectory =>
              x && typeof x.id === "string" && typeof x.directory === "string" && typeof x.path === "string",
          )
          .slice(0, 20)
      : [];
  } catch {
    return [];
  }
}

export function rememberCloudTaskDirectory(account: string, choice: CloudTaskDirectory) {
  const items = readCloudTaskDirectories(account).filter((x) => x.id !== choice.id || x.directory !== choice.directory);
  writeWorkspacePreference(account, JSON.stringify([choice, ...items].slice(0, 20)));
}
