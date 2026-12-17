import {
  SCION_PAGE_SIZE_STORAGE_KEY,
  SIDEBAR_COLLAPSED_STORAGE_KEY,
  WORKSPACE_GROUPS_COLLAPSED_STORAGE_KEY,
} from "./keys";
import type { CollapsedWorkspaceGroups } from "@/models/routing";

const DEFAULT_COLLAPSED_WORKSPACE_GROUPS: CollapsedWorkspaceGroups = {
  "direct-messages": false,
  rooms: true,
  threads: true,
};

export function readCollapsedWorkspaceGroups(): CollapsedWorkspaceGroups {
  try {
    const parsed = JSON.parse(window.localStorage.getItem(WORKSPACE_GROUPS_COLLAPSED_STORAGE_KEY) || "{}");
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return { ...DEFAULT_COLLAPSED_WORKSPACE_GROUPS };
    }
    return { ...DEFAULT_COLLAPSED_WORKSPACE_GROUPS, ...(parsed as CollapsedWorkspaceGroups) };
  } catch (_) {
    return { ...DEFAULT_COLLAPSED_WORKSPACE_GROUPS };
  }
}

export function readSidebarCollapsed(): boolean {
  const defaultCollapsed = typeof window !== "undefined" && window.innerWidth <= 720;
  try {
    const saved = window.localStorage.getItem(SIDEBAR_COLLAPSED_STORAGE_KEY);
    return saved === null ? defaultCollapsed : saved === "true";
  } catch {
    return defaultCollapsed;
  }
}

export function writeWorkspacePreference(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // Preferences still apply in memory when browser storage is unavailable.
  }
}

export const scionPageSizes = [10, 30, 50, 100];

export function readScionPageSize(): number {
  try {
    const saved = Number(window.localStorage.getItem(SCION_PAGE_SIZE_STORAGE_KEY));
    if (scionPageSizes.includes(saved)) return saved;
  } catch {
    // Storage can be disabled in an embedded browser.
  }
  return 30;
}
