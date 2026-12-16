import type { AgenticHubConnectionSettings } from "@/api/relay";
import { RELAY_LOGIN_DRAFT_KEY } from "./keys";

export type RelayLoginDraft = { agentID: string; settings: AgenticHubConnectionSettings };
export const relayLoginKey = ["relay-login-draft"] as const;

// The browser replaces the current document during OAuth. Keep only the
// unsubmitted choices in this tab, never credentials or an instruction to publish.
export function saveRelayLogin(draft?: RelayLoginDraft | null) {
  try {
    if (draft) sessionStorage.setItem(RELAY_LOGIN_DRAFT_KEY, JSON.stringify({ ...draft, savedAt: Date.now() }));
    else sessionStorage.removeItem(RELAY_LOGIN_DRAFT_KEY);
  } catch {
    // Sign-in still works when the browser disallows session storage.
  }
}

export function takeRelayLogin(): RelayLoginDraft | null {
  try {
    const raw = sessionStorage.getItem(RELAY_LOGIN_DRAFT_KEY);
    sessionStorage.removeItem(RELAY_LOGIN_DRAFT_KEY);
    if (!raw) return null;
    const { agentID, settings, savedAt } = JSON.parse(raw);
    if (
      typeof agentID !== "string" ||
      !agentID ||
      !Number.isFinite(savedAt) ||
      Date.now() - savedAt > 10 * 60_000 ||
      (settings?.execution_mode !== "standard" && settings?.execution_mode !== "read_only") ||
      typeof settings.keep_awake !== "boolean"
    )
      return null;
    return { agentID, settings: { execution_mode: settings.execution_mode, keep_awake: settings.keep_awake } };
  } catch {
    return null;
  }
}
