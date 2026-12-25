import type { ScionReviewFile } from "@/api/scionRooms";
import { flattenWorkspaceDirectoryListings, workspaceAncestorDirs, type WorkspaceEntry } from "./workspace";

export function reviewFileEntries(files: ScionReviewFile[]) {
  const listings: Record<string, WorkspaceEntry[]> = Object.create(null);
  const seen = new Set<string>();
  for (const file of files) {
    const folders = workspaceAncestorDirs(file.path);
    const paths = [...folders, file.path];
    paths.forEach((path, depth) => {
      if (seen.has(path)) return;
      seen.add(path);
      const parent = paths[depth - 1] ?? "";
      (listings[parent] ??= []).push({
        path,
        name: path.slice(parent ? parent.length + 1 : 0),
        depth,
        type: depth === folders.length ? "file" : "dir",
      });
    });
  }
  for (const entries of Object.values(listings)) {
    entries.sort((a, b) => a.type.localeCompare(b.type) || a.path.localeCompare(b.path));
  }
  return flattenWorkspaceDirectoryListings(listings);
}

export type DiffLine = { number: number; text: string; sign: " " | "-" | "+" };
export type DiffRow = { header: string } | { before?: DiffLine; after?: DiffLine };

export function parseReviewPatch(patch: string) {
  const rows: DiffRow[] = [];
  let before = 0;
  let after = 0;
  let additions = 0;
  let deletions = 0;
  let removed: DiffLine[] = [];
  let added: DiffLine[] = [];
  let inHunk = false;

  function flushChanges() {
    for (let i = 0; i < Math.max(removed.length, added.length); i++) {
      rows.push({ before: removed[i], after: added[i] });
    }
    removed = [];
    added = [];
  }

  for (const line of patch.replace(/\r\n/g, "\n").replace(/\n$/, "").split("\n")) {
    const range = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
    if (range) {
      flushChanges();
      before = Number(range[1]);
      after = Number(range[2]);
      inHunk = true;
      rows.push({ header: line });
    } else if (inHunk && line.startsWith("-")) {
      removed.push({ number: before++, text: line.slice(1), sign: "-" });
      deletions++;
    } else if (inHunk && line.startsWith("+")) {
      added.push({ number: after++, text: line.slice(1), sign: "+" });
      additions++;
    } else if (inHunk && line.startsWith(" ")) {
      flushChanges();
      const text = line.slice(1);
      rows.push({ before: { number: before++, text, sign: " " }, after: { number: after++, text, sign: " " } });
    } else if (inHunk && line.startsWith("\\")) {
      flushChanges();
      rows.push({ header: line });
    } else if (!line.startsWith("--- ") && !line.startsWith("+++ ")) {
      // Preserve an unfamiliar or partial patch in the raw text view.
      return null;
    }
  }
  flushChanges();
  return inHunk ? { rows, additions, deletions } : null;
}

export function unifiedRows(rows: DiffRow[]) {
  const result: DiffRow[] = [];
  const additions: DiffRow[] = [];
  for (const row of rows) {
    if ("header" in row || row.before?.sign === " ") {
      result.push(...additions, row);
      additions.length = 0;
    } else {
      if (row.before) result.push({ before: row.before });
      if (row.after) additions.push({ after: row.after });
    }
  }
  return [...result, ...additions];
}
