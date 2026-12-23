import { ACTIVE_BROWSER_KEY } from "./keys";

// Remember only a preference. The room inventory is authoritative.
export function activeBrowser(panelKey: string, id?: string) {
  try {
    const key = ACTIVE_BROWSER_KEY + "." + panelKey;
    if (id) sessionStorage.setItem(key, id);
    return sessionStorage.getItem(key);
  } catch {
    return null;
  }
}
