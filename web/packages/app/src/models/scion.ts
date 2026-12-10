import type { ScionCloseReason } from "@/api/scionRooms";
import type { IMUser, TranslateFn } from "@/models/conversations";

// Mirrors Scion's web routes. The MCP path for a personal repository omits "user/".
const reserved = new Set([
  "src",
  "login",
  "search",
  "settings",
  "profile",
  "users",
  "orgs",
  "admin",
  "assets",
  "hub",
  "ci",
  "mcp",
  "oauth",
  ".well-known",
]);
export function scionURL(repository: string) {
  const parts = repository.split("/");
  if (parts[0] === "user" && parts.length >= 3) parts.shift();
  const prefix = reserved.has(parts[0]) ? "/src/" : "/";
  return "https://scion.opencsg.com" + prefix + parts.map(encodeURIComponent).join("/");
}

export function isActiveScionAgent(user: IMUser) {
  const role = user.role?.toLowerCase();
  return Boolean(
    role &&
    !["admin", "human", "user", "cloud", "notifier"].includes(role) &&
    !user.agent_state &&
    !user.deleted_at &&
    !user.legacy_notifier &&
    !user.participants?.some((participant) => participant.type === "notification"),
  );
}

export function scionActorName(names: Record<string, string> | undefined, id?: string, label?: string): string {
  const resolve = (value?: string) => (value && names && Object.hasOwn(names, value) ? names[value] : undefined);
  return resolve(id) || resolve(label) || label || id || "";
}

export function scionCloseReasonLabel(reason: ScionCloseReason, t: TranslateFn) {
  return t(reason === "not_planned" ? "scionIssueNotPlanned" : "scionIssueCompleted");
}
