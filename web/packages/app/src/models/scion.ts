import type { ScionRegistryAgent } from "@/api/scionRegistry";

import type { CloudAgent } from "./cloudAgents";
import { AGENT_AVATAR_OPTIONS, normalizeAgentAvatarPath } from "@/shared/avatarOptions";

// A remote Agent may be visible before it has a local chat identity.
// Use the same built-in portraits for all views and keep its choice stable.
export function scionAgentAvatar(agentID: string, avatar?: string | null) {
  const local = normalizeAgentAvatarPath(avatar);
  if (local) return local;
  let index = 0;
  for (const character of agentID) {
    index = (index * 31 + character.charCodeAt(0)) % AGENT_AVATAR_OPTIONS.length;
  }
  return AGENT_AVATAR_OPTIONS[index].value;
}

export function scionCloudAgent(agent: ScionRegistryAgent): CloudAgent {
  return {
    id: "scion_remote:" + agent.agent_id,
    connectionID: "scion",
    relayURL: "",
    name: scionAgentName(agent),
    description: agent.description,
    owner: agent.created_by,
    publisher: "scion",
    sourceAgentID: "",
    visibility: "private",
    lastSeenAt: null,
    status: agent.capacity.online_workers && agent.intake.state === "accepting" ? "online" : "offline",
    avatar: scionAgentAvatar(agent.agent_id, agent.avatar),
    type: "scion",
    scion: agent,
  };
}

const scionChatPrefix = "user-scion-";
export function scionChatUserID(agentID: string) {
  return scionChatPrefix + agentID;
}

export function scionChatAgentID(userID: string) {
  return userID.startsWith(scionChatPrefix) ? userID.slice(scionChatPrefix.length) : "";
}

export function scionAgentIDForUser(user: { id?: string | null; role?: string | null; scion?: IMUser["scion"] }) {
  return user.scion?.agentID || (user.role === "cloud" ? scionChatAgentID(user.id ?? "") : "");
}

export function scionAgentStatus(agent: ScionRegistryAgent) {
  if (agent.intake.state === "paused") return "scionPaused";
  if (!agent.capacity.online_workers) return "scionOffline";
  if (agent.intake.state !== "accepting" || !agent.capacity.schedulable_slots) return "scionBusy";
  return "scionAvailable";
}

export function scionChatDisabledReason(agent: ScionRegistryAgent) {
  switch (scionAgentStatus(agent)) {
    case "scionBusy":
      return "scionChatBusy";
    case "scionPaused":
      return "scionChatPaused";
    case "scionOffline":
      return "cloudChatOffline";
    default:
      return "";
  }
}

export function scionAgentName(agent: ScionRegistryAgent) {
  return agent.display_name || agent.canonical_name;
}

export function scionMemberAccess(
  id: string,
  agent: ScionRegistryAgent | undefined,
  repository: string | undefined,
  eligible: ScionRegistryAgent[] | undefined,
) {
  if (agent?.repo_scope_policy.mode === "no_repo") return "scionNoRepositoryAccess";
  if (!repository) return "scionNoRepositoryBound";
  if (eligible && !eligible.some((item) => item.agent_id === id)) return "scionNoRepositoryAccess";
  return undefined;
}

export function matchesScionAgent(agent: ScionRegistryAgent, query: string) {
  const terms = [
    scionAgentName(agent),
    agent.canonical_name,
    agent.created_by,
    agent.description,
    ...(agent.version_detail.skills ?? []).map((skill) => skill.name || skill.id),
  ];
  return terms.some((term) => term.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()));
}

import { mentionMarkupPattern } from "@/components/business/MessageContent/mentions";
import type { ScionCloseReason, ScionReviewSummary } from "@/api/scionRooms";
import type { IMConversation, IMUser, TranslateFn, UsersById } from "@/models/conversations";

const repositoryCollator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });
export const scionOrigin = "https://scion.opencsg.com";

export function scionRepositoryChoices(
  repos: string[],
  activity: Record<string, number> | undefined,
  recent: string[],
  query: string,
  mode: "all" | "recent" | "recentFirst",
) {
  const needle = query.trim().toLowerCase();
  const choices = repos.map((repo) => {
    const split = repo.lastIndexOf("/");
    const name = repo.slice(split + 1);
    const lower = name.toLowerCase();
    const rank = lower === needle ? 0 : lower.startsWith(needle) ? 1 : lower.includes(needle) ? 2 : 3;
    return {
      repo,
      name,
      namespace: repo.slice(0, split),
      rank,
      activity: new Date(activity?.[repo] ?? 0).getTime() || 0,
    };
  });
  const byName = (a: (typeof choices)[number], b: (typeof choices)[number]) =>
    repositoryCollator.compare(a.name, b.name) ||
    repositoryCollator.compare(a.repo, b.repo) ||
    a.repo.localeCompare(b.repo);
  if (needle || mode === "all") {
    return choices.sort((a, b) => a.rank - b.rank || byName(a, b)).map((item) => ({ ...item, group: undefined }));
  }
  const history = choices
    .filter((item) => recent.includes(item.repo))
    .sort((a, b) => recent.indexOf(a.repo) - recent.indexOf(b.repo));
  const remaining = choices.filter((item) => !recent.includes(item.repo));
  const used = history.map((item) => ({ ...item, group: "scionRecentlyUsed" }));
  if (mode === "recentFirst") {
    const group = used.length ? "scionOtherRepositories" : undefined;
    return [...used, ...remaining.sort(byName).map((item) => ({ ...item, group }))];
  }
  // Older servers only return the activity-ordered paths.
  if (activity) remaining.sort((a, b) => b.activity - a.activity || byName(a, b));
  return [...used, ...remaining.slice(0, 5).map((item) => ({ ...item, group: "scionRecentlyActive" }))];
}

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
  return scionOrigin + prefix + parts.map(encodeURIComponent).join("/");
}

export function isActiveScionAgent(user: IMUser) {
  const role = user.role?.toLowerCase();
  return Boolean(
    role &&
    !["admin", "human", "user", "cloud", "scion_remote", "notifier"].includes(role) &&
    !user.agent_state &&
    !user.deleted_at &&
    !user.legacy_notifier &&
    !user.participants?.some((participant) => participant.type === "notification"),
  );
}

export function scionMentionableAgents(room: IMConversation, usersById?: UsersById, currentUserID?: string) {
  return room.type === "on_demand"
    ? []
    : room.members
        .map((id) => usersById?.get(id))
        .filter((user): user is IMUser => Boolean(user && user.id !== currentUserID && isActiveScionAgent(user)));
}

export function scionActorName(names: Record<string, string> | undefined, id?: string, label?: string): string {
  const resolve = (value?: string) => (value && names && Object.hasOwn(names, value) ? names[value] : undefined);
  return resolve(id) || resolve(label) || label || id || "";
}

export function scionCloseReasonLabel(reason: ScionCloseReason, t: TranslateFn) {
  return t(reason === "not_planned" ? "scionIssueNotPlanned" : "scionIssueCompleted");
}

export function reviewStatus(review: Pick<ScionReviewSummary, "state" | "draft" | "approved">, t: TranslateFn) {
  if (review.state === "closed") return t("scionFilterClosed");
  if (review.state === "landed") return t("scionReviewLanded");
  if (review.draft) return t("scionReviewDraft");
  return t(review.approved ? "scionReviewApproved" : "scionReviewOpen");
}

const handleStartPattern = /(?<![\p{L}\p{M}\p{N}._-])@/gu;
const mentionNameDelimiter = /^[@<>"/\\\p{Cc}]$/u;
const whitespaceCharacter = /^\s$/u;
const nextNameContinuation = /^[\p{L}\p{M}\p{N}._-]/u;
const maxMentionNameRunes = 64;

// Match IM's longest known name, including spaces and punctuation within names.
function longestScionHandle(text: string, start: number, names: ReadonlyMap<string, string>) {
  let end = start;
  let size = 0;
  let match: { id: string; end: number } | undefined;
  for (const rune of text.slice(start)) {
    if (size >= maxMentionNameRunes || mentionNameDelimiter.test(rune)) break;
    size += 1;
    end += rune.length;
    if (whitespaceCharacter.test(rune) || nextNameContinuation.test(text.slice(end, end + 2))) continue;
    const id = names.get(text.slice(start, end).toLowerCase());
    if (id) match = { id, end };
  }
  return match;
}

export function scionRecipientIDs(
  content: string,
  members: readonly { id: string; name?: string | null }[],
  coordinator: string | null | undefined,
): string[] {
  const unquoted = content.replace(/@"(?:[^"\\]|\\.)*"/gu, " ");
  const recipients = new Set(Array.from(unquoted.matchAll(mentionMarkupPattern), (match) => match[1]));
  const text = unquoted.replace(mentionMarkupPattern, " ");
  const names = new Map<string, string>();
  for (const member of members) {
    if (member.name) names.set(member.name.toLowerCase(), member.id);
  }
  let nameEnd = 0;
  for (const start of text.matchAll(handleStartPattern)) {
    if (start.index < nameEnd) continue;
    const match = longestScionHandle(text, start.index + 1, names);
    if (match) {
      nameEnd = match.end;
      recipients.add(match.id);
    }
  }
  return recipients.size || !coordinator ? [...recipients] : [coordinator];
}
