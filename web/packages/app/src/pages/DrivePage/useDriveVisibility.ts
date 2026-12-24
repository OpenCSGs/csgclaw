import { useCallback, useEffect, useState } from "react";
import { DRIVE_SHOW_HIDDEN_PREFIX } from "@/shared/storage/keys";
import { writeWorkspacePreference } from "@/shared/storage/workspacePreferences";

export function isHiddenPath(path: string) {
  return path.startsWith(".") || path.includes("/.");
}

export function useDriveVisibility(accountKey: string) {
  const key = DRIVE_SHOW_HIDDEN_PREFIX + accountKey;
  const [showHidden, setHidden] = useState(() => {
    try {
      return localStorage.getItem(key) === "true";
    } catch {
      return false;
    }
  });
  const setShowHidden = useCallback(
    (value: boolean) => {
      setHidden(value);
      writeWorkspacePreference(key, String(value));
    },
    [key],
  );
  useEffect(() => {
    function toggle(event: KeyboardEvent) {
      if (
        event.defaultPrevented ||
        event.repeat ||
        event.altKey ||
        event.isComposing ||
        (event.target instanceof HTMLElement &&
          (event.target.isContentEditable || event.target.closest("input,textarea,select,[role=dialog]")))
      )
        return;
      const shortcut = navigator.platform.startsWith("Mac")
        ? event.metaKey && !event.ctrlKey && event.shiftKey && event.code === "Period"
        : event.ctrlKey && !event.metaKey && !event.shiftKey && event.code === "KeyH";
      if (!shortcut) return;
      event.preventDefault();
      setShowHidden(!showHidden);
    }
    window.addEventListener("keydown", toggle);
    return () => window.removeEventListener("keydown", toggle);
  }, [setShowHidden, showHidden]);
  return { showHidden, setShowHidden };
}
