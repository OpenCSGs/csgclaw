import { useEffect } from "react";
import { useDriveVisibility } from "@/hooks/workspace/useDriveVisibility";

export function useDrivePageVisibility(accountKey: string) {
  const { showHidden, setShowHidden } = useDriveVisibility(accountKey);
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
