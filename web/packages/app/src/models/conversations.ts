import { replaceEqualDeep } from "@tanstack/react-query";
import { newerCompactionMessage } from "./contextCompaction";
import {
  isNotificationBotAgent,
  partitionWorkspaceAgentItems,
  resolveAgentChannelUserID,
  type AgentLike,
} from "@/models/agents";
import { resourceMessageText } from "./conversationResources";
import type { TaskConfiguration } from "@/models/taskConfiguration";
import type { CollaborationFlow } from "@/models/scionFlow";
import { scionAgentIDForUser } from "./scion";
import { newerProgressMessage } from "@/models/turnProgress";
import { normalizeContextUsage, latestContextUsage, type ContextUsage } from "@/models/modelMetadata";
import { flattenMentionText } from "@/components/business/MessageContent/mentions";
import {
  isToolDeliveryMessage,
  isAutonomousCoordinationNotice,
  activityDeliveryKind,
  parseAgentActivity,
  parseLegacyToolActivityCommand,
  parseMessageActivityCommand,
  parsePlainAgentCommand,
} from "@/models/agentActivity";
import { renderSlashCommandPreviewText } from "@/models/slashCommands";
import type { WorkspaceTeam } from "@/models/tasks";
import type { MessageAttachment } from "@/models/attachments";
import { AgentActivityMsgTypes, CSGCLAW_AGENT_ACTIVITY_TYPE } from "@/shared/constants/messages";
import { createTranslator } from "@/shared/i18n";
import { CANONICAL_MANAGER_AGENT_ID } from "@/shared/constants/agents";

export type LocaleCode = "zh" | "en" | string;
export type TranslateFn = (key: string, params?: Record<string, string | number>) => string;

export type IMParticipantLike = {
  agent_id?: string | null;
  channel?: string | null;
  channel_app_ref?: string | null;
  channel_user_kind?: string | null;
  channel_user_ref?: string | null;
  id?: string | null;
  lifecycle_status?: string | null;
  mentionable?: boolean | null;
  metadata?: Record<string, unknown> | null;
  name?: string | null;
  type?: string | null;
  user_id?: string | null;
  user_name?: string | null;
};

export type IMUser = {
  scion?: { agentID: string; creator: string; owned: boolean; status?: string; busy?: boolean; access?: string };
  display_name?: string;
  agent_id?: string | null;
  agent_state?: "archived" | "deleted" | "";
  deleted_at?: string | null;
  legacy_notifier?: boolean | null;
  accent_hex?: string | null;
  avatar?: string | null;
  description?: string | null;
  id: string;
  is_online?: boolean | null;
  locale?: string | null;
  name?: string | null;
  participants?: IMParticipantLike[] | null;
  role?: string | null;
  user_id?: string | null;
};

export type HumanChannelID = "feishu";

export type HumanConnectedChannel = {
  channelUserName?: string;
  channelUserRef?: string;
  id: HumanChannelID;
  name: string;
  participantID: string;
};

export const HUMAN_CHANNELS: Record<HumanChannelID, { id: HumanChannelID; name: string }> = {
  feishu: {
    id: "feishu",
    name: "Feishu",
  },
};

export type MessageMention = string | { id?: string | null; name?: string | null };
export const THREAD_RELATION_TYPE = "m.thread";

export type IMMessageEvent = {
  actor_id?: string | null;
  key?: string | null;
  target_ids?: string[] | null;
  title?: string | null;
};

export type MessageRelation = {
  event_id?: string | null;
  rel_type?: string | null;
};

export type ThreadContextSummary = {
  after_count?: number;
  before_count?: number;
  message_count?: number;
  root_excerpt?: string;
};

export type ThreadSummary = {
  context_summary?: ThreadContextSummary;
  current_user_participated?: boolean;
  latest_reply?: IMMessage | null;
  participants?: { id?: string | null; name?: string | null }[] | null;
  reply_count?: number;
  root_id?: string;
};

export type ThreadState = {
  context?: IMMessage[] | null;
  created_at?: string;
  root_message_id?: string;
  summary?: ThreadContextSummary;
};

export type IMMessage = {
  attachments?: MessageAttachment[] | null;
  client_message_id?: string;
  id?: string;
  content: string;
  created_at?: string;
  event?: IMMessageEvent | null;
  kind?: string | null;
  metadata?: Record<string, unknown> | null;
  mentions?: MessageMention[] | null;
  pending?: boolean;
  relates_to?: MessageRelation | null;
  sender_id?: string | null;
  thread?: ThreadSummary | null;
};

// A video task keeps its own position in the transcript. Associate it with
// the agent turn only to report video timing in the turn progress header.
export function indexVideoMessagesByTurn(messages: readonly IMMessage[]): Map<string, IMMessage[]> {
  const videosByTurn = new Map<string, IMMessage[]>();
  for (const message of messages) {
    if (!message.metadata?.video_generation) continue;
    const turnMessageID = videoGenerationParentMessageID(message);
    if (!turnMessageID || turnMessageID === message.id) continue;
    const videos = videosByTurn.get(turnMessageID) ?? [];
    videos.push(message);
    videosByTurn.set(turnMessageID, videos);
  }
  return videosByTurn;
}

function videoGenerationParentMessageID(message: IMMessage): string {
  for (const key of ["codex"]) {
    const metadata = message.metadata?.[key];
    if (!metadata || typeof metadata !== "object" || Array.isArray(metadata)) continue;
    const parentID = String((metadata as Record<string, unknown>).turn_message_id || "").trim();
    if (parentID) return parentID;
  }
  return "";
}

export type MessageOutlineEntry = {
  id: string;
  sender_id: string;
  created_at: string;
  label: string;
  attachment?: string;
  preview?: string;
};

export type IMConversation = {
  context_usage_epoch?: number;
  context_usage?: Record<string, ContextUsage>;
  created_by?: string;
  cloud_agent?: { agent_id: string; connection_id: string; user_id: string; provider?: "scion"; repository?: string };
  configuration?: TaskConfiguration;
  scion_remote_members?: import("@/api/scionRegistry").ScionRemoteMember[];
  scion_remote_tasks?: Record<number, import("@/api/scionRegistry").ScionRemoteTask>;
  scion_repository?: string;
  scion_branch?: string;
  flow?: CollaborationFlow;
  source_team_id?: string;
  collaboration_guide?: string;
  coordinator_id?: string;
  coordinator_instructions?: string;
  coordinator_default_instructions?: string;
  archived?: boolean;
  pinned?: boolean;
  custom_title?: boolean;
  task_session?: boolean;
  created_at?: string;
  client_request_id?: string;

  type?: RoomType | null;
  manager_id?: string;
  description?: string | null;
  id: string;
  is_direct?: boolean | null;
  locale?: string | null;
  members: string[];
  messages: IMMessage[];
  sidebar_messages?: IMMessage[];
  historyLoaded?: boolean;
  search_match?: IMMessage | null;
  notify_all_agents?: boolean | null;
  autonomous_state?: { source_id: string; receipts?: string[]; paused?: boolean } | null;
  threads?: ThreadState[] | null;
  title?: string | null;
};

export const RoomTypes = {
  free: "free",
  onDemand: "on_demand",
  autonomous: "autonomous",
  scion: "scion",
} as const;

export type RoomType = (typeof RoomTypes)[keyof typeof RoomTypes];

export type IMData = {
  current_user_id?: string;
  rooms: IMConversation[];
  users: IMUser[];
};

export type ParticipantWorkStage = "preparing_reply" | "thinking" | "running_tool" | "generating_reply";

export type ParticipantWorkUpdate = {
  server_time_ms?: number;
  capabilities?: Array<"thinking_status_v1" | "turn_stop_v1" | "work_stage_v1" | "turn_steer_v1"> | null;
  expires_at: string;
  kind: "agent_turn";
  lease_id: string;
  participant_id: string;
  reason:
    | "started"
    | "renewed"
    | "status_updated"
    | "stop_requested"
    | "stop_failed"
    | "stop_timed_out"
    | "released"
    | "stopped"
    | "expired";
  registry_epoch: string;
  request_id: string;
  revision: number;
  room_id: string;
  state: "working" | "idle";
  status?: {
    phase: "working" | "thinking";
    context_usage?: ContextUsage;
    context_usage_epoch?: number;
    output_tokens_per_second?: number;
    output_rate_sampled_at?: number;
    sequence: number;
    stage?: ParticipantWorkStage | null;
    thinking?: {
      format: "plain_text";
      text: string;
      truncated: boolean;
    } | null;
  } | null;
  stop_error?: string | null;
  stop_requested_at?: string | null;
  stop_state?: "stop_requested" | "stop_failed" | "stop_timed_out" | "stopped" | null;
  thread_root_id?: string | null;
  user_id: string;
};

export type IMServerEvent = {
  message_operation?: "append" | "update" | "move";
  sender?: IMUser | null;
  attachment_id?: string;
  message?: IMMessage | null;
  participant?: IMParticipantLike | null;
  room?: Partial<IMConversation> | null;
  room_id?: string | null;
  team?: WorkspaceTeam | null;
  team_id?: string | null;
  thread?: ThreadView | null;
  type?: string | null;
  upgrade?: unknown;
  user?: IMUser | null;
  work?: ParticipantWorkUpdate | null;
  active_work?: Array<Omit<ParticipantWorkUpdate, "reason"> & { reason: ParticipantWorkUpdate["reason"] | "" }>;
};

// Each explicit open gets a new selection, even when it targets the same root.
export type ThreadSelection = { roomID: string; rootID: string };

export type ThreadView = {
  context?: IMMessage[] | null;
  replies?: IMMessage[] | null;
  room_id?: string;
  root?: IMMessage | null;
  summary?: ThreadSummary | null;
};

export type UsersById = Map<string, IMUser>;

export function withAgentDisplayNames(users: IMUser[], agents: readonly AgentLike[]): IMUser[] {
  const managerName = agents.find((agent) => agent.id === CANONICAL_MANAGER_AGENT_ID)?.display_name;
  const names = new Map<string, string>();
  for (const agent of agents) {
    if (agent.archived_at) continue;
    // A local agent can be bound directly, without a channel participant.
    const bindings = new Map<string, string>();
    const agentName = agent.display_name?.trim() || agent.name?.trim();
    if (agent.user_id && agentName) bindings.set(agent.user_id, agentName);
    for (const participant of agent.participants ?? []) {
      if (
        participant.channel !== "csgclaw" ||
        participant.type !== "agent" ||
        participant.lifecycle_status === "deleted"
      )
        continue;
      const userID = participant.user_id || participant.channel_user_ref;
      const name = participant.name?.trim() || agentName;
      if (!userID || !name) continue;
      bindings.set(userID, name);
    }
    for (const [userID, name] of bindings) {
      // A shared chat identity cannot safely inherit either worker's name.
      names.set(userID, names.has(userID) ? "" : name);
    }
  }
  return users.map((user) => {
    if (managerName && localIdentitiesMatch(user.id, CANONICAL_MANAGER_AGENT_ID)) {
      return { ...user, display_name: managerName };
    }
    if (user.role !== "worker" || user.agent_state || user.display_name) return user;
    const fallback = user.id.replace(/^user-/, "");
    if (user.name && user.name !== fallback && user.name !== user.id) return user;
    const name = names.get(user.id);
    return name && name !== user.name ? { ...user, display_name: name } : user;
  });
}

export function buildUsersById(users: readonly IMUser[] | null | undefined): UsersById {
  const result: UsersById = new Map();
  (users || []).forEach((user) => {
    addUserIdentityAliases(result, user);
  });
  return result;
}

export function resolveUserByLocalIdentity(id: string | null | undefined, usersById: UsersById): IMUser | undefined {
  const aliases = localIdentityAliases(id);
  for (const alias of aliases) {
    const user = usersById.get(alias);
    if (user) {
      return user;
    }
  }
  return undefined;
}

export function localIdentitiesMatch(a: string | null | undefined, b: string | null | undefined): boolean {
  const aUserID = userIDForLocalIdentity(a);
  const bUserID = userIDForLocalIdentity(b);
  return Boolean(aUserID && bUserID && aUserID === bUserID);
}

export function userIDForLocalIdentity(id: string | null | undefined): string {
  const raw = String(id || "").trim();
  if (!raw) {
    return "";
  }
  const base = localIdentityBase(raw);
  if (!base) {
    return "";
  }
  return `user-${base}`;
}

export function participantIDForLocalIdentity(id: string | null | undefined): string {
  const raw = String(id || "").trim();
  if (!raw) {
    return "";
  }
  const base = localIdentityBase(raw);
  if (!base) {
    return "";
  }
  return `pt-${base}`;
}

function addUserIdentityAliases(usersById: UsersById, user: IMUser): void {
  if (user.agent_id) {
    for (const alias of localIdentityAliases(user.agent_id)) {
      addUserAlias(usersById, alias, user);
    }
  }
  for (const alias of localIdentityAliases(user.id)) {
    addUserAlias(usersById, alias, user);
  }
  (user.participants || []).forEach((participant) => {
    for (const alias of localIdentityAliases(participant.id)) {
      addUserAlias(usersById, alias, user);
    }
    for (const alias of localIdentityAliases(participant.channel_user_ref)) {
      addUserAlias(usersById, alias, user);
    }
  });
}

function addUserAlias(usersById: UsersById, alias: string, user: IMUser): void {
  if (!alias || usersById.has(alias)) {
    return;
  }
  usersById.set(alias, user);
}

function localIdentityAliases(id: string | null | undefined): string[] {
  const raw = String(id || "").trim();
  if (!raw) {
    return [];
  }
  const userID = userIDForLocalIdentity(raw);
  const participantID = participantIDForLocalIdentity(raw);
  const base = localIdentityBase(raw);
  return uniqueStrings([
    raw,
    userID,
    participantID,
    base,
    base ? `agent-${base}` : "",
    base ? `u-${base}` : "",
    base ? `user-agent-${base}` : "",
    base ? `pt-agent-${base}` : "",
  ]);
}

function localIdentityBase(id: string): string {
  let value = String(id || "").trim();
  if (!value) {
    return "";
  }
  for (;;) {
    const stripped = stripLocalIdentityPrefixes(value);
    const hashTrimmed = trimStableHashSuffix(stripped);
    const next = stripLocalIdentityPrefixes(hashTrimmed);
    if (next === value) {
      return next;
    }
    value = next;
  }
}

function stripLocalIdentityPrefixes(id: string): string {
  let value = String(id || "").trim();
  for (;;) {
    const next = ["user-", "agent-", "pt-", "u-"].find((prefix) => value.startsWith(prefix));
    if (!next) {
      return value;
    }
    value = value.slice(next.length);
  }
}

function trimStableHashSuffix(id: string): string {
  const idx = id.lastIndexOf("-");
  if (idx <= 0 || id.length - idx - 1 !== 8) {
    return id;
  }
  return /^[0-9a-f]{8}$/.test(id.slice(idx + 1)) ? id.slice(0, idx) : id;
}

function uniqueStrings(values: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  values.forEach((value) => {
    const trimmed = String(value || "").trim();
    if (!trimmed || seen.has(trimmed)) {
      return;
    }
    seen.add(trimmed);
    out.push(trimmed);
  });
  return out;
}

export function isToolCallMessage(messageOrContent: IMMessage | unknown): boolean {
  if (isMessageLike(messageOrContent)) {
    const activity = parseAgentActivity(messageOrContent);
    if (activity) {
      return activity.content.msgtype === AgentActivityMsgTypes.tool;
    }
    if (isToolDeliveryMessage(messageOrContent)) {
      return true;
    }
    if (activityDeliveryKind(messageOrContent)) {
      return false;
    }
    return Boolean(parseMessageActivityCommand(messageOrContent));
  }
  return isNonMessageActivityContent(messageOrContent);
}

function isNonMessageActivityContent(content: unknown): boolean {
  const activity = parseAgentActivity(content);
  return Boolean(
    (activity && activity.content.msgtype === AgentActivityMsgTypes.tool) || isLegacyToolCallContent(content),
  );
}

function isLegacyToolCallContent(content: unknown): boolean {
  return Boolean(parseLegacyToolActivityCommand(content) || parsePlainAgentCommand(content));
}

function isMessageLike(value: unknown): value is IMMessage {
  return Boolean(value && typeof value === "object" && "content" in value);
}

export function isThreadReply(message: IMMessage | null | undefined): boolean {
  return Boolean(threadRootID(message));
}

export function threadRootID(message: IMMessage | null | undefined): string {
  if (message?.relates_to?.rel_type !== THREAD_RELATION_TYPE) {
    return "";
  }
  return String(message.relates_to.event_id || "").trim();
}

export function isEventMessage(message: IMMessage | null | undefined): boolean {
  if (message?.kind === "event") {
    return true;
  }
  return isLegacySystemEventContent(message?.content);
}

export function formatConversationPreview(
  message: IMMessage | null | undefined,
  conversation: IMConversation | null | undefined,
  currentUserID: string,
  usersById: UsersById,
  locale: LocaleCode,
  t: TranslateFn,
): string {
  if (message) {
    if (isEventMessage(message)) {
      return formatEventMessage(message, usersById, locale);
    }
    return formatMessagePreviewText(resourceMessageText(message.content, message.metadata));
  }
  return conversation ? getConversationSubtitle(conversation, currentUserID, usersById, locale, t) : "";
}

export function timelineExcerpt(content: string): string {
  return formatMessagePreviewText(
    content
      .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
      .replace(/(^|\n)\s{0,3}(?:#{1,6}\s+|>\s?|[-*+]\s+)/g, "$1")
      .replace(/\*\*|__|`/g, ""),
  );
}

// Normalize each cursor page once. Roster, locale and streaming updates may
// change the projection, but never require re-parsing historical Markdown.
export function prepareTimelinePage(entries: readonly MessageOutlineEntry[]): MessageOutlineEntry[] {
  return entries.map((entry) => ({
    ...entry,
    label: timelineExcerpt(entry.label).slice(0, 160),
    ...(entry.preview ? { preview: timelineExcerpt(entry.preview).slice(0, 320) } : {}),
  }));
}

export function formatMessagePreviewText(content: unknown, options: { preserveLineBreaks?: boolean } = {}): string {
  const activity = parseAgentActivity(content);
  const preview =
    activity?.content.action?.title ||
    activity?.content.tool?.title ||
    activity?.content.question?.questions[0]?.question ||
    activity?.content.body ||
    content;
  const withScionReferences = String(preview ?? "").replace(/<scion_ref>([^<]*)<\/scion_ref>/g, (_, encoded) => {
    try {
      const reference = JSON.parse(String(encoded)) as Record<string, unknown>;
      return `#${String(reference.label || reference.id || "Scion reference")}`;
    } catch {
      return "#Scion reference";
    }
  });
  const text = stripPreviewCodeFence(flattenMentionText(renderSlashCommandPreviewText(withScionReferences)));
  return options.preserveLineBreaks ? text.trim() : collapsePreviewWhitespace(text);
}

export type MessagePreviewTextToken = {
  text: string;
  type: "text" | "mention" | "slash";
};

const previewTokenPattern = /(^|[\s])\/[A-Za-z0-9._-]+(?=$|[\s.,!?;:)\]])|@[\w.-]+/g;

export function splitMessagePreviewText(content: unknown): MessagePreviewTextToken[] {
  const text = formatMessagePreviewText(content);
  if (!text) {
    return [];
  }
  const tokens: MessagePreviewTextToken[] = [];
  let last = 0;
  for (const match of text.matchAll(previewTokenPattern)) {
    const fullMatch = match[0] || "";
    if (!fullMatch) {
      continue;
    }
    const matchText = fullMatch.trimStart();
    const start = (match.index || 0) + (fullMatch.length - matchText.length);
    if (start > last) {
      tokens.push({ text: text.slice(last, start), type: "text" });
    }
    const type: MessagePreviewTextToken["type"] = matchText.startsWith("/") ? "slash" : "mention";
    tokens.push({ text: matchText, type });
    last = Math.max(last, start + matchText.length);
  }
  if (last < text.length) {
    tokens.push({ text: text.slice(last), type: "text" });
  }
  return tokens.length > 0 ? tokens : [{ text, type: "text" }];
}

function stripPreviewCodeFence(content: string): string {
  let text = content.trim();
  if (!text.startsWith("```")) {
    return text;
  }

  text = text.slice(3).trimStart();
  const lineBreakIndex = text.search(/\r?\n/);
  if (lineBreakIndex >= 0) {
    text = text.slice(lineBreakIndex).trimStart();
  } else {
    text = text.replace(
      /^(?:text|txt|plain|json|jsonc|yaml|yml|toml|go|ts|tsx|js|jsx|bash|sh|zsh|fish|python|py|html|css|sql|md|markdown|diff|xml|dockerfile|makefile|ini|env|csv)\b\s+/i,
      "",
    );
  }
  return text.replace(/\s*```\s*$/, "").trim();
}

function collapsePreviewWhitespace(content: string): string {
  return content.replace(/\s+/g, " ").trim();
}

export function threadKey(roomID: string | null | undefined, rootID: string | null | undefined): string {
  return `${String(roomID || "").trim()}:${String(rootID || "").trim()}`;
}

export function threadMessageKey(roomID: string | null | undefined, message: IMMessage | null | undefined): string {
  return threadKey(roomID, threadRootID(message));
}

export function threadViewKey(thread: ThreadView | null | undefined): string {
  return threadKey(thread?.room_id, thread?.summary?.root_id || thread?.root?.id);
}

export function formatThreadReplyCount(count: number | null | undefined, t: TranslateFn): string {
  const total = Number(count) || 0;
  return t(total === 1 ? "threadSingleReply" : "threadReplies", { count: total });
}

export function threadHasReplies(summary: ThreadSummary | null | undefined): boolean {
  return Number(summary?.reply_count) > 0;
}

export function conversationThreadViews(conversation: IMConversation | null | undefined): ThreadView[] {
  if (!conversation) return [];
  const byID = new Map(conversation.sidebar_messages?.map((m) => [m.id, m]));
  for (const message of conversation.messages) {
    if (message.thread) byID.set(message.id, message);
  }
  return Array.from(byID.values())
    .filter((message) => threadHasReplies(message.thread))
    .map((message) => ({
      room_id: conversation.id,
      root: message,
      summary: message.thread,
    }))
    .sort((a, b) => latestThreadTimestamp(b) - latestThreadTimestamp(a));
}

export function latestThreadTimestamp(thread: ThreadView | null | undefined): number {
  const value = thread?.summary?.latest_reply?.created_at || thread?.root?.created_at;
  const ms = value ? new Date(value).getTime() : 0;
  return Number.isFinite(ms) ? ms : 0;
}

const localizedRoomEventKeys = new Set([
  "room_created",
  "room_members_added",
  "room_members_removed",
  "agent_archived",
  "agent_restored",
  "agent_deleted",
]);

export function scionCommentEvent(message: IMMessage) {
  const key = message.event?.key;
  const review = key === "scion_review_commented" || key === "scion_review_mentioned";
  if (!review && key !== "scion_issue_commented" && key !== "scion_issue_mentioned") return undefined;
  // Older issue mentions only stored the new comment ID in their message ID.
  const legacyIssue = key === "scion_issue_mentioned" ? message.id?.match(/^scion-comment-(\d+)-(\d+)-.+$/) : undefined;
  const legacyID = review
    ? message.metadata?.scion_review_comment_id
    : legacyIssue && message.event?.title === "#" + legacyIssue[1]
      ? legacyIssue[2]
      : undefined;
  const id = message.metadata?.scion_comment_id ?? legacyID;
  const commentID = typeof id === "string" && /^[1-9]\d*$/.test(id) ? Number(id) : undefined;
  return { review, commentID: Number.isSafeInteger(commentID) ? commentID : undefined };
}

export function formatEventMessage(
  message: IMMessage | null | undefined,
  usersById: UsersById,
  locale: LocaleCode,
): string {
  if (!message) {
    return "";
  }
  const event = message.event;
  if (event?.key === "scion_review_changed" || event?.key === "scion_handoff") {
    const t = createTranslator(isChineseLocale(locale) ? "zh" : "en");
    const actor = userDisplayName(event.actor_id || message.sender_id, usersById);
    const data = message.metadata;
    const revision = typeof data?.revision === "string" ? data.revision.slice(0, 8) : "";
    if (event.key === "scion_handoff") {
      const targets = (event.target_ids || [])
        .map((id) => userDisplayName(id, usersById))
        .join(isChineseLocale(locale) ? "、" : ", ");
      const kind = data?.prerequisite
        ? "scionIssues"
        : data?.review_number
          ? "scionReviews"
          : data?.handoff_issue
            ? "scionIssues"
            : undefined;
      const item = [kind && t(kind), event.title, revision].filter(Boolean).join(" ");
      return t("scionHandoffEvent", { actor, item, targets });
    }
    const actions = {
      created: "scionReviewCreatedEvent",
      updated: "scionReviewUpdatedEvent",
      requested: "scionReviewRequestedEvent",
      landed: "scionReviewLandedEvent",
    } as const;
    const action = String(data?.scion_action || "");
    const item = [event.title, revision, typeof data?.review_title === "string" && data.review_title]
      .filter(Boolean)
      .join(" ");
    if (Object.hasOwn(actions, action)) return t(actions[action as keyof typeof actions], { actor, item });
  }
  if (event?.key === "scion_issue_changed") {
    const t = createTranslator(isChineseLocale(locale) ? "zh" : "en");
    const data = message.metadata;
    const actor = userDisplayName(event.actor_id || message.sender_id, usersById);
    const issue = [event.title, typeof data?.issue_title === "string" && data.issue_title].filter(Boolean).join(" ");
    const owner = typeof data?.issue_assignee === "string" ? userDisplayName(data.issue_assignee, usersById) : "";
    const action = String(data?.scion_action || "");
    const actions = {
      creation_unconfirmed: "scionCreationUnconfirmed",
      remote_claimed: "scionRemoteEventClaimed",
      remote_working: "scionRemoteEventWorking",
      remote_delivered: "scionRemoteEventDelivered",
      remote_review: "scionRemoteEventReview",
      remote_cancelled: "scionRemoteEventCancelled",
      remote_failed: "scionRemoteEventFailed",
      remote_needs_attention: "scionRemoteEventAttention",
      created: owner ? "scionEventAssigned" : "scionEventCreated",
      updated: "scionEventUpdated",
      assigned: "scionEventReassigned",
      claimed: "scionEventClaimed",
      released: "scionEventReleased",
      delivered: "scionEventDelivered",
      closed: "scionEventClosed",
      not_planned: "scionEventNotPlanned",
      reopened: "scionEventReopened",
    } as const;
    const stages = {
      ready: "scionReady",
      plan: "scionPlanStage",
      impl: "scionImplStage",
      test: "scionTestStage",
      review: "scionReviewStage",
      done: "flowStatus_done",
      blocked: "scionBlocked",
      auto: "scionEventAuto",
    } as const;
    if (Object.hasOwn(actions, action)) return t(actions[action as keyof typeof actions], { actor, issue, owner });
    if (Object.hasOwn(stages, action))
      return t("scionEventStage", { actor, issue, stage: t(stages[action as keyof typeof stages]) });
    return message.content || "";
  }
  const comment = scionCommentEvent(message);
  if (comment && event) {
    const chinese = isChineseLocale(locale);
    const t = createTranslator(chinese ? "zh" : "en");
    const actor = userDisplayName(event.actor_id || message.sender_id, usersById);
    const issue = event.title || "";
    const targets = (event.target_ids || []).map((id) => userDisplayName(id, usersById)).join(chinese ? "、" : ", ");
    const text = targets
      ? t(comment.review ? "scionReviewMentionEvent" : "scionIssueMentionEvent", { actor, issue, targets })
      : t(comment.review ? "scionReviewCommentEvent" : "scionIssueCommentEvent", { actor, issue });
    const excerpt = message.metadata?.comment_excerpt;
    return typeof excerpt === "string" && excerpt.trim() ? text + " · " + excerpt.trim() : text;
  }
  if (event?.key && localizedRoomEventKeys.has(event.key)) {
    const actor = userDisplayName(event.actor_id || message.sender_id, usersById);
    const targets = (event.target_ids || [])
      .map((id) => userDisplayName(id, usersById))
      .filter(Boolean)
      .join(isChineseLocale(locale) ? "、" : ", ");
    if ((event.key.startsWith("room_") && !actor) || (event.key !== "room_created" && !targets)) {
      return message.content || "";
    }
    // Persisted and SSE content may use the server's language. Render the
    // structured event in the current UI language without changing its history.
    return createTranslator(isChineseLocale(locale) ? "zh" : "en")(`systemEvents.${event.key}`, { actor, targets });
  }
  if (message.event?.key === "task_assigned") {
    return formatTaskAssignedEventMessage(message.event, usersById, locale);
  }
  if (message.event?.key === "task_feedback") {
    // Historical events contained raw mention tags and private CLI instructions.
    // Render the structured identity, never their legacy control payload.
    const id = typeof message.metadata?.task_id === "string" ? message.metadata.task_id : "";
    const actor = userDisplayName(message.sender_id || message.event.actor_id || "", usersById);
    return isChineseLocale(locale)
      ? `${actor} 更新了任务${id ? ` ${id}` : ""}，交由管理智能体处理`
      : `${actor} updated ${id || "a task"} for Manager review`;
  }
  return message.content || "";
}

function formatTaskAssignedEventMessage(event: IMMessageEvent, usersById: UsersById, locale: LocaleCode): string {
  const taskLabel = String(event.title || "").trim() || "task";
  const targets = (event.target_ids || [])
    .map((id) => userDisplayName(id, usersById))
    .filter(Boolean)
    .join(isChineseLocale(locale) ? "、" : ", ");
  if (!targets) {
    return isChineseLocale(locale) ? `${taskLabel} 已指派` : `${taskLabel} assigned`;
  }
  return isChineseLocale(locale) ? `${taskLabel} 指派给 ${targets}` : `${taskLabel} assigned to ${targets}`;
}

function isChineseLocale(locale: LocaleCode): boolean {
  return String(locale || "")
    .toLowerCase()
    .startsWith("zh");
}

export function mentionIDs(mentions: readonly MessageMention[] | null | undefined): string[] {
  return (mentions || [])
    .map((mention) => {
      if (typeof mention === "string") {
        return mention;
      }
      return mention?.id || "";
    })
    .filter(Boolean);
}

export function isLegacySystemEventContent(content: unknown): boolean {
  const text = String(content ?? "").trim();
  if (!text) {
    return false;
  }
  return [
    /^.+ invited .+ to join the room\.?$/,
    /^.+ invited .+ to join the channel\.?$/,
    /^.+ created the room(?: ".+")?\.?$/,
    /^.+ created the channel(?: ".+")?\.?$/,
    /^.+ 邀请 .+ 加入了房间。?$/,
    /^.+ 邀请 .+ 加入了频道。?$/,
    /^.+ 创建了房间(?:“.+”)?。?$/,
    /^.+ 创建了频道(?:“.+”)?。?$/,
  ].some((pattern) => pattern.test(text));
}

export function userDisplayName(userID: string | null | undefined, usersById: UsersById): string {
  if (!userID) {
    return "";
  }
  const user = resolveUserByLocalIdentity(userID, usersById);
  if (!user) {
    return userID;
  }
  const name = user.display_name || user.name || userID;
  return user.role === "cloud" ? name.replace(/-cloud-[0-9a-f]{8}$/, "") : name;
}

export function resolveConversationUser(
  conversation: IMConversation,
  currentUserID: string,
  usersById: UsersById,
): IMUser | undefined {
  const otherID = conversation.members.find((id) => !localIdentitiesMatch(id, currentUserID)) ?? currentUserID;
  return resolveUserByLocalIdentity(otherID, usersById);
}

type AgentMatchUser = Partial<Pick<IMUser, "name" | "participants" | "user_id" | "agent_state" | "role" | "scion">> & {
  id?: string | null;
};

export function agentMatchesUser(
  agent: {
    id?: string | null;
    name?: string | null;
    participants?: IMParticipantLike[] | null;
    user_id?: string | null;
  } | null,
  user: AgentMatchUser | null | undefined,
): boolean {
  if (!agent || !user || user.agent_state === "deleted" || scionAgentIDForUser(user)) {
    return false;
  }
  if (agentIdentityMatchesUser(agent, user)) {
    return true;
  }
  const agentName = normalizeComparable(agent.name);
  const userName = normalizeComparable(user.name);
  if (agentName && userName && agentName === userName) {
    return true;
  }
  return false;
}

export function agentIdentityMatchesUser(
  agent: {
    id?: string | null;
    participants?: IMParticipantLike[] | null;
    user_id?: string | null;
  } | null,
  user: AgentMatchUser | null | undefined,
): boolean {
  if (!agent || !user || user.agent_state === "deleted" || scionAgentIDForUser(user)) {
    return false;
  }
  const agentAliases = localEntityAliasSet([
    agent.id,
    agent.user_id,
    ...(agent.participants || []).flatMap(participantAliases),
  ]);
  const userAliases = localEntityAliasSet([
    user.id,
    user.user_id,
    ...(user.participants || []).flatMap(participantAliases),
  ]);
  return [...agentAliases].some((alias) => userAliases.has(alias));
}

export function resolveAgentForUser<
  T extends {
    id?: string | null;
    name?: string | null;
    participants?: IMParticipantLike[] | null;
    user_id?: string | null;
  },
>(
  agents: readonly T[],
  user: AgentMatchUser | null | undefined,
  alternateUsers: readonly AgentMatchUser[] = [],
): T | null {
  const users = [user, ...alternateUsers].filter((item): item is NonNullable<typeof user> => item != null);
  return (
    agents.find((agent) => users.some((candidate) => agentIdentityMatchesUser(agent, candidate))) ??
    agents.find((agent) => users.some((candidate) => agentMatchesUser(agent, candidate))) ??
    null
  );
}

function localEntityAliasSet(values: Array<string | null | undefined>): Set<string> {
  const aliases = new Set<string>();
  values.forEach((value) => {
    localIdentityAliases(value).forEach((alias) => aliases.add(alias));
  });
  return aliases;
}

function participantAliases(participant: IMParticipantLike | null | undefined): Array<string | null | undefined> {
  return [participant?.id, participant?.user_id, participant?.agent_id, participant?.channel_user_ref];
}

export function feishuHumanParticipant(user: IMUser | null | undefined): IMParticipantLike | null {
  const participant = user?.participants?.find((candidate) => {
    if (String(candidate?.channel || "").trim() !== "feishu") {
      return false;
    }
    if (String(candidate?.type || "").trim() !== "human") {
      return false;
    }
    if (String(candidate?.channel_user_kind || "").trim() !== "open_id") {
      return false;
    }
    return Boolean(String(candidate?.id || "").trim() && String(candidate?.channel_user_ref || "").trim());
  });
  return participant ?? null;
}

export function humanParticipantDisplayName(participant: IMParticipantLike | null | undefined): string {
  const name = String(participant?.name || "").trim();
  if (name) {
    return name;
  }
  return String(participant?.channel_user_ref || "").trim();
}

export function humanConnectedChannels(user: IMUser | null | undefined): HumanConnectedChannel[] {
  const feishuParticipant = feishuHumanParticipant(user);
  if (!feishuParticipant) {
    return [];
  }
  return [
    {
      id: "feishu",
      name: HUMAN_CHANNELS.feishu.name,
      participantID: String(feishuParticipant.id || ""),
      channelUserName: humanParticipantDisplayName(feishuParticipant),
      channelUserRef: String(feishuParticipant.channel_user_ref || ""),
    },
  ];
}

export function hasConnectedHumanChannel(user: IMUser | null | undefined, channelID: HumanChannelID): boolean {
  return humanConnectedChannels(user).some((channel) => channel.id === channelID);
}

export function normalizeComparable(value: unknown): string {
  return String(value || "")
    .trim()
    .toLowerCase();
}

export function isDirectConversation(conversation: { is_direct?: boolean | null } | null | undefined): boolean {
  return Boolean(conversation?.is_direct);
}

type RoomMode = Pick<IMConversation, "type" | "is_direct">;

export function roomType(conversation: RoomMode | null | undefined): RoomType {
  const type = conversation?.type;
  return type === RoomTypes.autonomous || type === RoomTypes.onDemand || type === RoomTypes.scion
    ? type
    : RoomTypes.free;
}

export function usesUnreadNotifications(conversation: RoomMode | null | undefined): boolean {
  const type = roomType(conversation);
  return !conversation?.is_direct && (type === RoomTypes.autonomous || type === RoomTypes.scion);
}

export function isScionGroup(conversation: RoomMode | null | undefined): boolean {
  return !conversation?.is_direct && roomType(conversation) === RoomTypes.scion;
}

export function isOnDemandConversation(conversation: { type?: RoomType | null } | null | undefined): boolean {
  return roomType(conversation) === RoomTypes.onDemand;
}

export function roomInviteCandidates(
  conversation: IMConversation | null | undefined,
  users: readonly IMUser[] | undefined,
  agents: readonly AgentLike[],
): IMUser[] {
  if (!conversation) return [];
  const { workerAgentItems } = partitionWorkspaceAgentItems(agents);
  const agentIDsByUserID = new Map<string, string>();
  for (const agent of workerAgentItems) {
    const agentID = stripLocalIdentityPrefixes(agent.id ?? "");
    const userID = stripLocalIdentityPrefixes(resolveAgentChannelUserID(agent));
    if (agentID && userID && !agent.archived_at) agentIDsByUserID.set(userID, agentID);
  }
  return availableRoomUsers(conversation, users).filter((user) => {
    const agentID = agentIDsByUserID.get(stripLocalIdentityPrefixes(user.id));
    return (
      Boolean(agentID) &&
      (!user.agent_id || stripLocalIdentityPrefixes(user.agent_id) === agentID) &&
      !user.participants?.some((participant) => participant.type === "notification")
    );
  });
}

export function roomExternalMessageCandidates(
  conversation: IMConversation | null | undefined,
  users: readonly IMUser[] | undefined,
  agents: readonly AgentLike[],
): IMUser[] {
  return availableRoomUsers(conversation, users).filter(
    (user) =>
      user.participants?.some((participant) => participant.type === "notification") ||
      isNotificationBotAgent(resolveAgentForUser(agents, user)),
  );
}

function availableRoomUsers(conversation: IMConversation | null | undefined, users: readonly IMUser[] = []): IMUser[] {
  if (!conversation) return [];
  return users.filter(
    (user) =>
      user.role !== "cloud" &&
      !user.agent_state &&
      !user.deleted_at &&
      !user.legacy_notifier &&
      normalizeComparable(user.role) !== "notifier" &&
      !conversation.members.some((memberID) => localIdentitiesMatch(memberID, user.id)),
  );
}

export function resolveRoomInviterID(
  room: Pick<IMConversation, "members"> | null | undefined,
  options: { preferredInviterIDs?: Array<string | null | undefined> } = {},
): string {
  const members = new Set((room?.members ?? []).map((id) => String(id).trim()).filter(Boolean));
  if (!members.size) {
    return "";
  }
  for (const candidate of options.preferredInviterIDs ?? []) {
    const id = String(candidate ?? "").trim();
    if (id && members.has(id)) {
      return id;
    }
  }
  return [...members][0] ?? "";
}

export function getConversationSubtitle(
  conversation: IMConversation,
  currentUserID: string,
  usersById: UsersById,
  locale: LocaleCode,
  t: TranslateFn,
): string {
  void conversation;
  void currentUserID;
  void usersById;
  void locale;
  void t;
  return "";
}

export function getConversationDescription(
  conversation: IMConversation,
  currentUserID: string,
  usersById: UsersById,
  locale: LocaleCode,
  t: TranslateFn,
): string {
  void currentUserID;
  void usersById;
  void locale;
  void t;
  if (isDirectConversation(conversation)) {
    return "";
  }
  return conversation.description || "";
}

export function formatTime(value: string | number | Date | null | undefined, locale: LocaleCode): string {
  if (!value) return "";
  return new Date(value).toLocaleTimeString(locale === "zh" ? "zh-CN" : "en-US", {
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function formatSidebarTime(
  value: string | number | Date | null | undefined,
  locale: LocaleCode,
  t: TranslateFn,
  now: Date = new Date(),
): string {
  const parts = formatMessageTimestampParts(value, locale, t, now);
  if (!parts.label) return "";
  const dayDiff = differenceInCalendarDays(now, value ? new Date(value) : new Date(NaN));
  return dayDiff === 0 ? parts.label : parts.dividerLabel;
}

export type MessageTimestampParts = {
  dateTime: string;
  dividerLabel: string;
  label: string;
  shortLabel: string;
  tooltip: string;
};

export function formatMessageTimestampParts(
  value: string | number | Date | null | undefined,
  locale: LocaleCode,
  t: TranslateFn,
  now: Date = new Date(),
): MessageTimestampParts {
  const date = value ? new Date(value) : null;
  if (!date || Number.isNaN(date.getTime())) {
    return { dateTime: "", dividerLabel: "", label: "", shortLabel: "", tooltip: "" };
  }

  const dayDiff = differenceInCalendarDays(now, date);
  const time = formatClockTime(date);
  const dateTime = date.toISOString();
  const tooltip = formatTimestampTooltip(date);

  if (dayDiff === 0) {
    return { dateTime, dividerLabel: t("timestampToday"), label: time, shortLabel: time, tooltip };
  }
  if (dayDiff === 1) {
    return {
      dateTime,
      dividerLabel: t("timestampYesterday"),
      label: `${t("timestampYesterday")} ${time}`,
      shortLabel: time,
      tooltip,
    };
  }
  if (dayDiff > 1 && dayDiff <= 7) {
    const weekday = formatWeekday(date, locale);
    return { dateTime, dividerLabel: weekday, label: `${weekday} ${time}`, shortLabel: time, tooltip };
  }
  if (date.getFullYear() === now.getFullYear()) {
    const monthDay = formatTimestampMonthDay(date, locale);
    return { dateTime, dividerLabel: monthDay, label: `${monthDay} ${time}`, shortLabel: time, tooltip };
  }
  const yearMonthDay = formatTimestampYearMonthDay(date, locale);
  return { dateTime, dividerLabel: yearMonthDay, label: `${yearMonthDay} ${time}`, shortLabel: time, tooltip };
}

export function latestAt(conversation: { messages?: readonly IMMessage[] | null }): number {
  const messages = conversation.messages ?? [];
  if (!messages.length) return 0;
  return new Date(messages[messages.length - 1].created_at || "").getTime();
}

function removeAttachmentFromMessage(message: IMMessage, attachmentID: string): IMMessage {
  return {
    ...message,
    attachments: message.attachments?.filter((attachment) => attachment.id !== attachmentID),
    thread: message.thread
      ? {
          ...message.thread,
          latest_reply: message.thread.latest_reply
            ? removeAttachmentFromMessage(message.thread.latest_reply, attachmentID)
            : message.thread.latest_reply,
        }
      : message.thread,
  };
}

export function removeAttachmentFromThreadView(view: ThreadView | null, attachmentID: string): ThreadView | null {
  if (!view) return view;
  return {
    ...view,
    root: view.root ? removeAttachmentFromMessage(view.root, attachmentID) : view.root,
    context: view.context?.map((message) => removeAttachmentFromMessage(message, attachmentID)),
    replies: view.replies?.map((message) => removeAttachmentFromMessage(message, attachmentID)),
    summary: view.summary
      ? {
          ...view.summary,
          latest_reply: view.summary.latest_reply
            ? removeAttachmentFromMessage(view.summary.latest_reply, attachmentID)
            : view.summary.latest_reply,
        }
      : view.summary,
  };
}

export function applyIMEvent<T extends IMData | null | undefined>(
  current: T,
  event: IMServerEvent | null | undefined,
): T | IMData {
  if (!current || !event?.type) {
    return current;
  }

  if (event.type === "participant.work.updated" && event.work && !event.work.thread_root_id) {
    const work = event.work;
    const usage = normalizeContextUsage(work.status?.context_usage);
    if (!usage || !work.user_id || work.reason !== "status_updated") return current;
    return {
      ...current,
      rooms: current.rooms.map((room) => {
        if (room.id !== work.room_id || !room.members.some((id) => localIdentitiesMatch(id, work.user_id))) return room;
        const epoch = work.status?.context_usage_epoch ?? 0;
        const currentEpoch = room.context_usage_epoch ?? 0;
        if (epoch < currentEpoch) return room;
        const previous = epoch === currentEpoch ? room.context_usage?.[work.user_id] : undefined;
        if (previous && Date.parse(previous.updated_at) > Date.parse(usage.updated_at)) return room;
        return {
          ...room,
          context_usage_epoch: epoch,
          context_usage: { ...(epoch === currentEpoch ? room.context_usage : {}), [work.user_id]: usage },
        };
      }),
    };
  }

  if (event.type === "room.attachment_deleted" && event.room_id && event.attachment_id) {
    const attachmentID = event.attachment_id;
    return {
      ...current,
      rooms: current.rooms.map((room) =>
        room.id !== event.room_id
          ? room
          : {
              ...room,
              messages: room.messages.map((message) => removeAttachmentFromMessage(message, attachmentID)),
              threads: room.threads?.map((thread) => ({
                ...thread,
                context: thread.context?.map((message) => removeAttachmentFromMessage(message, attachmentID)),
              })),
            },
      ),
    };
  }
  if ((event.type === "user.created" || event.type === "user.updated") && event.user) {
    return upsertUserInData(current, event.user);
  }
  if (event.type === "user.deleted" && event.user) {
    return removeUserFromData(current, event.user.id);
  }
  if (event.type === "message.created" && event.message) {
    return appendMessageToData(
      event.sender ? upsertUserInData(current, event.sender) : current,
      event.room_id,
      event.message,
      event.message_operation,
    );
  }
  if ((event.type === "thread.created" || event.type === "thread.updated") && event.thread) {
    return applyThreadToData(current, event.room_id || event.thread.room_id, event.thread);
  }
  if (event.type === "room.updated" && event.room?.id) {
    return mergeRoomMetadataUpdateInData(current, event.room as IMConversation);
  }
  if (
    (event.type === "conversation.created" ||
      event.type === "conversation.members_added" ||
      event.type === "room.created" ||
      event.type === "room.members_added" ||
      event.type === "room.members_removed" ||
      event.type === "room.messages_cleared") &&
    event.room?.id
  ) {
    return upsertConversationInData(current, event.room as IMConversation);
  }
  if (event.type === "room.deleted") {
    return removeConversationFromData(current, event.room_id || event.room?.id);
  }
  return current;
}

function formatClockTime(date: Date): string {
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

function formatTimestampTooltip(date: Date): string {
  return `${formatTimestampDate(date)} ${formatTimestampSeconds(date)}`;
}

function formatTimestampDate(date: Date): string {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`;
}

function formatTimestampMonthDay(date: Date, locale: LocaleCode): string {
  if (locale === "zh") {
    return `${date.getMonth() + 1}月${date.getDate()}日`;
  }
  return `${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`;
}

function formatTimestampYearMonthDay(date: Date, locale: LocaleCode): string {
  if (locale === "zh") {
    return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日`;
  }
  return formatTimestampDate(date);
}

function formatTimestampSeconds(date: Date): string {
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`;
}

function formatWeekday(date: Date, locale: LocaleCode): string {
  return new Intl.DateTimeFormat(locale === "zh" ? "zh-CN" : "en-US", {
    weekday: "short",
  }).format(date);
}

function differenceInCalendarDays(left: Date, right: Date): number {
  const leftStart = new Date(left.getFullYear(), left.getMonth(), left.getDate());
  const rightStart = new Date(right.getFullYear(), right.getMonth(), right.getDate());
  return Math.floor((leftStart.getTime() - rightStart.getTime()) / 86400000);
}

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

export function isAgentRosterEvent(event: IMServerEvent | null | undefined): boolean {
  if (!event?.type) {
    return false;
  }
  if (event.type === "user.created" || event.type === "user.updated" || event.type === "user.deleted") {
    return true;
  }
  if (
    event.type === "participant.created" ||
    event.type === "participant.updated" ||
    event.type === "participant.deleted"
  ) {
    return true;
  }
  if (event.type === "conversation.created" || event.type === "room.created") {
    return Boolean(event.room?.is_direct);
  }
  return false;
}

// HTTP snapshots carry the server's transcript order. Messages received over SSE
// after the snapshot was taken remain at the end, with newer progress preserved.
export function newerConversationMessage(previous: IMMessage, incoming: IMMessage): IMMessage {
  return newerCompactionMessage(previous, newerProgressMessage(previous, incoming));
}

export function mergeConversationMessageSnapshot(
  current: IMData | null,
  roomID: string,
  snapshot: readonly IMMessage[],
  baseline?: readonly IMMessage[],
): IMData | null {
  if (!current) return current;
  const room = current.rooms.find((item) => item.id === roomID);
  if (!room) return current;
  const existing = new Map(room.messages.map((message) => [message.id, message]));
  const beforeRequest =
    baseline === room.messages ? existing : new Map(baseline?.map((message) => [message.id, message]));
  const seen = new Set<string | undefined>();
  const messages: IMMessage[] = [];
  for (const message of snapshot) {
    if (isThreadReply(message) || (message.id && seen.has(message.id))) continue;
    if (message.id) seen.add(message.id);
    const previous = message.id ? existing.get(message.id) : undefined;
    if (previous === message) {
      messages.push(message);
      continue;
    }
    let merged = previous ? newerConversationMessage(previous, message) : message;
    // Progress revisions do not version thread summaries or attachments. Accept
    // the server values unless that field changed locally while fetching.
    const before = beforeRequest.get(message.id);
    const thread = baseline && previous && previous.thread !== before?.thread ? previous.thread : message.thread;
    const attachments =
      baseline && previous && previous.attachments !== before?.attachments ? previous.attachments : message.attachments;
    if (thread !== merged.thread || attachments !== merged.attachments) merged = { ...merged, thread, attachments };
    messages.push(previous ? replaceEqualDeep(previous, merged) : merged);
  }
  // A missing baseline message was removed on the server. Retain only local
  // additions made during the request (or all unseen messages without a baseline).
  messages.push(
    ...room.messages.filter(
      (message) =>
        (!message.id || !seen.has(message.id)) &&
        (!baseline || (message.id ? !beforeRequest.has(message.id) : !baseline.includes(message))),
    ),
  );
  if (
    messages.length === room.messages.length &&
    messages.every((message, index) => message === room.messages[index])
  ) {
    return current;
  }
  return {
    ...current,
    rooms: sortConversations(current.rooms.map((item) => (item.id === roomID ? { ...item, messages } : item))),
  };
}

function mergeMessageIntoTimeline(
  messages: IMMessage[],
  message: IMMessage,
  operation?: IMServerEvent["message_operation"],
  paged = false,
): IMMessage[] {
  const existingIndex = messages.findIndex((item) => item.id === message.id);
  if (existingIndex < 0) {
    // Older servers omit the operation. An earlier timestamp can rule out a new tail.
    if (
      paged &&
      (operation === "update" ||
        (!operation && Date.parse(message.created_at ?? "") < Date.parse(messages[0]?.created_at ?? "")))
    )
      return messages;
    return [...messages, message];
  }

  const existing = messages[existingIndex];
  const merged = newerConversationMessage(existing, message);
  if (merged === existing && operation !== "move") return messages;
  const previousTime = Date.parse(existing.created_at || "");
  const nextTime = Date.parse(merged.created_at || "");
  if (
    operation === "move" ||
    (!operation && Number.isFinite(previousTime) && Number.isFinite(nextTime) && nextTime > previousTime)
  ) {
    return [...messages.filter((_, index) => index !== existingIndex), merged];
  }
  const updated = messages.slice();
  updated[existingIndex] = merged;
  return updated;
}

// Workspace navigation needs the latest public preview, thread roots and unanswered questions.
function workspacePreview(message: IMMessage): IMMessage {
  const { id, sender_id, created_at, event, kind, client_message_id } = message;
  const preview: IMMessage = {
    id,
    sender_id,
    created_at,
    event,
    kind,
    client_message_id,
    content: message.content.slice(0, 200),
  };
  const delivery_kind = activityDeliveryKind(message);
  const activity = parseAgentActivity(message);
  const question = activity?.content.question;
  const pending = activity?.content.msgtype === AgentActivityMsgTypes.question && question?.status === "pending";
  if (pending || delivery_kind) {
    preview.metadata = {
      csgclaw: {
        delivery_kind,
        ...(pending && {
          agent_activity: {
            type: CSGCLAW_AGENT_ACTIVITY_TYPE,
            content: { msgtype: AgentActivityMsgTypes.question, question: { id: question.id, status: "pending" } },
          },
        }),
      },
    };
  }
  if (message.thread) {
    const latest = message.thread.latest_reply;
    preview.thread = { ...message.thread, latest_reply: latest && workspacePreview(latest) };
  }
  return preview;
}

export function summarizeConversation(room: IMConversation): IMConversation {
  const sidebar = new Map(room.sidebar_messages?.map((m) => [m.id, m]));
  for (const m of room.messages) {
    const root = m.thread ?? sidebar.get(m.id)?.thread;
    if (root || parseAgentActivity(m)?.content.question?.status === "pending") {
      sidebar.set(m.id, workspacePreview({ ...m, thread: root }));
    } else {
      sidebar.delete(m.id);
    }
  }
  // An edit to an old message can arrive after today's preview, with its original timestamp.
  let last: IMMessage | undefined;
  let lastPublic: IMMessage | undefined;
  const newer = (m: IMMessage, old?: IMMessage) =>
    !old?.created_at || !m.created_at || Date.parse(m.created_at) >= Date.parse(old.created_at);
  for (const m of room.messages) {
    if (newer(m, last)) last = m;
    if ((!usesUnreadNotifications(room) || !isAutonomousCoordinationNotice(m)) && newer(m, lastPublic)) lastPublic = m;
  }
  const messages = lastPublic && lastPublic !== last ? [workspacePreview(lastPublic)] : [];
  if (last) messages.push(workspacePreview(last));
  return { ...room, messages, threads: [], sidebar_messages: [...sidebar.values()], historyLoaded: false };
}

export function appendMessageToData<T extends IMData | null | undefined>(
  current: T,
  conversationID: string | null | undefined,
  message: IMMessage | null | undefined,
  operation?: IMServerEvent["message_operation"],
): T | IMData {
  if (!current || !conversationID || !message) {
    return current;
  }
  if (isThreadReply(message)) {
    return current;
  }

  const rooms = current.rooms.map((room) => {
    if (room.id !== conversationID) {
      return room;
    }
    const messages = mergeMessageIntoTimeline(room.messages, message, operation, room.historyLoaded === true);
    if (messages === room.messages) return room;
    const updated = { ...room, messages };
    return room.historyLoaded === false ? summarizeConversation(updated) : updated;
  });
  if (rooms.every((room, i) => room === current.rooms[i])) return current;
  return { ...current, rooms: sortConversations(rooms) };
}

export function applyThreadToData<T extends IMData | null | undefined>(
  current: T,
  conversationID: string | null | undefined,
  thread: ThreadView | null | undefined,
): T | IMData {
  const rootID = thread?.summary?.root_id || thread?.root?.id;
  if (!current || !conversationID || !rootID || !thread?.summary) {
    return current;
  }

  const rooms = current.rooms.map((room) => {
    if (room.id !== conversationID) {
      return room;
    }
    const messages = room.messages.map((message) =>
      message.id === rootID ? { ...message, thread: thread.summary } : message,
    );
    const threads = room.historyLoaded === false ? [] : upsertThreadState(room.threads ?? [], thread);
    if (room.historyLoaded === undefined) return { ...room, messages, threads };
    const root = thread.root ?? room.sidebar_messages?.find((m) => m.id === rootID);
    const sidebar = root && workspacePreview({ ...root, thread: thread.summary });
    const sidebar_messages = sidebar
      ? [...(room.sidebar_messages ?? []).filter((m) => m.id !== rootID), sidebar]
      : room.sidebar_messages;
    const updated = { ...room, messages, threads, sidebar_messages };
    return room.historyLoaded === false ? summarizeConversation(updated) : updated;
  });
  return { ...current, rooms: sortConversations(rooms) };
}

export function upsertThreadState(states: readonly ThreadState[], thread: ThreadView): ThreadState[] {
  const rootID = thread?.summary?.root_id || thread?.root?.id;
  if (!rootID) {
    return [...states];
  }
  const state: ThreadState = {
    root_message_id: rootID,
    created_at: thread?.root?.created_at || new Date().toISOString(),
    context: thread?.context ?? [],
    summary: thread?.summary?.context_summary ?? {},
  };
  const existing = states.some((item) => item.root_message_id === rootID);
  return existing
    ? states.map((item) => (item.root_message_id === rootID ? { ...item, ...state } : item))
    : [...states, state];
}

export function appendReplyToThreadView(
  current: ThreadView | null | undefined,
  message: IMMessage | null | undefined,
): ThreadView | null | undefined {
  if (!current || !message || threadRootID(message) !== (current.summary?.root_id || current.root?.id)) {
    return current;
  }
  const replies = mergeMessageIntoTimeline(current.replies ?? [], message);
  const summary = {
    ...(current.summary ?? {}),
    reply_count: replies.length,
    latest_reply: replies[replies.length - 1],
  };
  return {
    ...current,
    root: current.root ? { ...current.root, thread: summary } : current.root,
    replies,
    summary,
  };
}

export function upsertConversationInData<T extends IMData | null | undefined>(
  current: T,
  conversation: IMConversation | null | undefined,
): T | IMData {
  if (!current || !conversation) {
    return current;
  }

  const previous = current.rooms.find((item) => item.id === conversation.id);
  const existing = Boolean(previous);
  let normalized = normalizeRoom(conversation);
  normalized = normalizeRoom({ ...normalized, ...mergeRoomContextUsage(previous, normalized) });
  if (
    normalized.historyLoaded === undefined &&
    (previous?.historyLoaded !== undefined || current.rooms.some((r) => r.historyLoaded !== undefined))
  ) {
    const summary = summarizeConversation(normalized);
    if (previous?.historyLoaded) {
      const retained = new Set([...previous.messages, ...summary.messages].map((m) => m.id));
      normalized = { ...summary, historyLoaded: true, messages: normalized.messages.filter((m) => retained.has(m.id)) };
    } else {
      normalized = summary;
    }
  }
  const rooms = existing
    ? current.rooms.map((item) => (item.id === conversation.id ? normalized : item))
    : [normalized, ...current.rooms];
  return { ...current, rooms: sortConversations(rooms) };
}

function mergeRoomContextUsage(previous: IMConversation | undefined, incoming: IMConversation) {
  const previousEpoch = previous?.context_usage_epoch ?? 0;
  const incomingEpoch = incoming.context_usage_epoch ?? 0;
  if (incomingEpoch < previousEpoch)
    return { context_usage_epoch: previousEpoch, context_usage: previous?.context_usage };
  if (incomingEpoch > previousEpoch)
    return { context_usage_epoch: incomingEpoch, context_usage: incoming.context_usage };
  const usage = { ...previous?.context_usage };
  for (const [id, snapshot] of Object.entries(incoming.context_usage ?? {}))
    usage[id] = latestContextUsage(usage[id], snapshot)!;
  return { context_usage_epoch: incomingEpoch, context_usage: usage };
}

export function mergeRoomMetadataUpdateInData<T extends IMData | null | undefined>(
  current: T,
  conversation: IMConversation | null | undefined,
): T | IMData {
  if (!current || !conversation) {
    return current;
  }

  const existing = current.rooms.some((item) => item.id === conversation.id);
  if (!existing) {
    return upsertConversationInData(current, conversation);
  }
  const rooms = current.rooms.map((item) =>
    item.id === conversation.id
      ? {
          ...item,
          ...mergeRoomContextUsage(item, conversation),
          title: conversation.title,
          custom_title: Boolean(conversation.custom_title),
          archived: Boolean(conversation.archived),
          pinned: Boolean(conversation.pinned),
          flow: conversation.flow ?? item.flow,
          // Scion dispatches and member changes arrive as room snapshots, independently of local work leases.
          ...(conversation.scion_repository && {
            scion_remote_members: conversation.scion_remote_members,
            scion_remote_tasks: conversation.scion_remote_tasks,
          }),
          coordinator_id: conversation.coordinator_id ?? item.coordinator_id,
          coordinator_instructions: conversation.coordinator_instructions,
          coordinator_default_instructions:
            conversation.coordinator_default_instructions ?? item.coordinator_default_instructions,
          collaboration_guide: conversation.collaboration_guide,
          configuration: conversation.configuration,
          notify_all_agents: conversation.notify_all_agents ?? item.notify_all_agents,
          autonomous_state: conversation.autonomous_state,
        }
      : item,
  );
  return { ...current, rooms };
}

export function upsertUserInData<T extends IMData | null | undefined>(
  current: T,
  user: IMUser | null | undefined,
): T | IMData {
  if (!current || !user) {
    return current;
  }

  const existing = current.users.some((item) => item.id === user.id);
  const users = existing ? current.users.map((item) => (item.id === user.id ? user : item)) : [...current.users, user];
  users.sort((a, b) => String(a.name ?? "").localeCompare(String(b.name ?? "")));
  return { ...current, users };
}

export function removeUserFromData<T extends IMData | null | undefined>(
  current: T,
  userID: string | null | undefined,
): T | IMData {
  if (!current || !userID) {
    return current;
  }

  const users = current.users.filter((item) => item.id !== userID);
  const rooms = current.rooms
    .map((room) => {
      const members = room.members.filter((id) => id !== userID);
      const messages = room.messages.filter((message) => message.sender_id !== userID);
      if (members.length < 2) {
        return null;
      }
      return {
        ...room,
        members,
        ...(room.sidebar_messages && { sidebar_messages: room.sidebar_messages.filter((m) => m.sender_id !== userID) }),
        messages,
      };
    })
    .filter((room): room is IMConversation => Boolean(room));

  return { ...current, users, rooms: sortConversations(rooms) };
}

export function removeConversationFromData<T extends IMData | null | undefined>(
  current: T,
  conversationID: string | null | undefined,
): T | IMData {
  if (!current || !conversationID) {
    return current;
  }

  const rooms = current.rooms.filter((item) => item.id !== conversationID);
  return { ...current, rooms };
}

export function sortConversations(conversations: readonly IMConversation[]): IMConversation[] {
  return [...conversations].sort((a, b) => latestAt(b) - latestAt(a));
}

export function normalizeIMData<T extends Partial<IMData> | null | undefined>(payload: T): T | IMData {
  if (!payload) {
    return payload;
  }
  return { ...payload, rooms: (payload.rooms ?? []).map(normalizeRoom), users: payload.users ?? [] } as T | IMData;
}

export function normalizeRoom(room: IMConversation): IMConversation {
  return {
    ...room,
    messages: room.messages ?? [],
    threads: room.threads ?? [],
    context_usage: Object.fromEntries(
      Object.entries(room.context_usage ?? {}).flatMap(([id, value]) => {
        const usage = normalizeContextUsage(value);
        return usage && room.members.some((member) => localIdentitiesMatch(member, id)) ? [[id, usage]] : [];
      }),
    ),
  };
}
