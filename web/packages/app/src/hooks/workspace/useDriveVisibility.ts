import { useCallback, useSyncExternalStore } from "react";
import { DRIVE_SHOW_HIDDEN_PREFIX } from "@/shared/storage/keys";

const listeners = new Set<() => void>();
const temporary = new Map<string, boolean>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  window.addEventListener("storage", listener);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", listener);
  };
}

export function useDriveVisibility(accountKey?: string) {
  const key = accountKey && DRIVE_SHOW_HIDDEN_PREFIX + accountKey;
  const showHidden = useSyncExternalStore(subscribe, () => {
    if (!key) return false;
    if (temporary.has(key)) return temporary.get(key)!;
    try {
      return localStorage.getItem(key) === "true";
    } catch {
      return false;
    }
  });
  const setShowHidden = useCallback(
    (visible: boolean) => {
      if (!key) return;
      try {
        localStorage.setItem(key, String(visible));
        temporary.delete(key);
      } catch {
        temporary.set(key, visible);
      }
      // Storage events are delivered only to other windows.
      for (const notify of listeners) notify();
    },
    [key],
  );
  return { showHidden, setShowHidden };
}
