import type { CSSProperties } from "react";

export const fileSortOptions = ["updated-desc", "updated-asc", "name-asc", "name-desc"] as const;
export type FileSort = (typeof fileSortOptions)[number];

export function compareFiles(
  left: { name: string; date?: string },
  right: { name: string; date?: string },
  sort: FileSort,
): number {
  const nameOrder = left.name.localeCompare(right.name, undefined, { sensitivity: "base" });
  if (sort === "name-asc") return nameOrder;
  if (sort === "name-desc") return -nameOrder;
  const a = Date.parse(left.date ?? "");
  const b = Date.parse(right.date ?? "");
  const missing = Number(!Number.isFinite(a)) - Number(!Number.isFinite(b));
  return missing || (sort === "updated-asc" ? a - b : b - a) || nameOrder;
}

export type WorkspaceEntry = {
  modified_at?: string;
  depth?: number;
  name?: string;
  path: string;
  size?: number | null;
  type: "dir" | "file" | string;
};

export type FileOpenTarget = { id: string; label?: string; default?: boolean };

export type WorkspaceListing = {
  drive_root?: string;
  entries?: WorkspaceEntry[];
  absolute_path?: string;
  open_targets?: FileOpenTarget[];
  kind?: string | null;
  path?: string | null;
};

export type WorkspaceFile = {
  binary?: boolean | null;
  content?: string | null;
  path: string;
  size?: number | null;
  truncated?: boolean | null;
};

export type WorkspaceTreeDepthStyle = CSSProperties & {
  "--workspace-tree-depth"?: number;
};

export type CollapsedWorkspaceDirs = Record<string, boolean>;
export type WorkspaceDirectoryListings = Record<string, readonly WorkspaceEntry[]>;

export function flattenWorkspaceDirectoryListings(listings: WorkspaceDirectoryListings): WorkspaceEntry[] {
  const output: WorkspaceEntry[] = [];
  const appendDirectory = (directoryPath: string) => {
    for (const entry of listings[directoryPath] ?? []) {
      output.push(entry);
      if (entry.type === "dir" && Object.hasOwn(listings, entry.path)) {
        appendDirectory(entry.path);
      }
    }
  };
  appendDirectory("");
  return output;
}

export function workspaceAncestorDirs(path: unknown): string[] {
  const normalized = typeof path === "string" ? path.trim() : "";
  if (!normalized) {
    return [];
  }
  const segments = normalized.split("/").filter(Boolean);
  if (segments.length <= 1) {
    return [];
  }
  const ancestors = [];
  for (let index = 1; index < segments.length; index += 1) {
    ancestors.push(segments.slice(0, index).join("/"));
  }
  return ancestors;
}

export function buildVisibleWorkspaceEntries(
  entries: readonly WorkspaceEntry[] | null | undefined,
  collapsedDirs: CollapsedWorkspaceDirs,
): WorkspaceEntry[] {
  const hiddenParents: string[] = [];
  return (entries ?? []).filter((entry) => {
    while (hiddenParents.length && !entry.path.startsWith(`${hiddenParents[hiddenParents.length - 1]}/`)) {
      hiddenParents.pop();
    }
    const visible = hiddenParents.length === 0;
    if (entry.type === "dir" && collapsedDirs[entry.path]) {
      hiddenParents.push(entry.path);
    }
    return visible;
  });
}

export function buildInitialCollapsedWorkspaceDirs(
  entries: readonly WorkspaceEntry[] | null | undefined,
): CollapsedWorkspaceDirs {
  return (entries || []).reduce<CollapsedWorkspaceDirs>((acc, entry) => {
    if (entry?.type === "dir" && entry.path) {
      acc[entry.path] = true;
    }
    return acc;
  }, {});
}

export function firstWorkspaceFilePath(entries: readonly WorkspaceEntry[] | null | undefined): string {
  const file = (entries || []).find((entry) => entry?.type === "file" && typeof entry.path === "string" && entry.path);
  return file?.path || "";
}

export function hasWorkspaceFilePath(
  entries: readonly WorkspaceEntry[] | null | undefined,
  path: string | null | undefined,
): boolean {
  const value = String(path || "").trim();
  if (!value) {
    return false;
  }
  return (entries || []).some((entry) => entry?.type === "file" && entry.path === value);
}
