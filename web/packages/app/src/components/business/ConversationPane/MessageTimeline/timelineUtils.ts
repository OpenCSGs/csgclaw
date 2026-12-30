import type { AgentLike } from "@/models/agents";
import { emptyCompletedProgress, parseTurnProgress } from "@/models/turnProgress";
import { parseAgentActivity } from "@/models/agentActivity";
import { scionAgentIDForUser } from "@/models/scion";
import {
  timelineExcerpt,
  isEventMessage,
  resolveAgentForUser,
  resolveUserByLocalIdentity,
  type IMMessage,
  type MessageOutlineEntry,
  type IMUser,
  type UsersById,
} from "@/models/conversations";

export type MessageTimelineItem = {
  id: string;
  label: string;
  author: string;
  createdAt?: string;
  preview: string;
};

export function resolveMessageAgent(agents: readonly AgentLike[], user: IMUser, senderID: string | null | undefined) {
  const senderIdentity = String(senderID || "").trim();
  const alternateUser =
    senderIdentity && senderIdentity !== user.id ? { ...user, id: senderIdentity, user_id: user.id } : null;
  return resolveAgentForUser(agents, user, alternateUser ? [alternateUser] : []);
}

export function isAgentAuthoredMessage(agent: AgentLike | null | undefined, user: IMUser | null | undefined) {
  return Boolean(
    agent ||
    (user && scionAgentIDForUser(user)) ||
    ["agent", "manager", "worker"].includes(user?.role || "") ||
    user?.participants?.some((participant) => participant.type === "agent" || participant.agent_id),
  );
}

export function isHumanAuthoredMessage(agent: AgentLike | null | undefined, user: IMUser | null | undefined) {
  return Boolean(
    user &&
    (!user.role || ["admin", "human", "user"].includes(user.role)) &&
    !user.agent_id &&
    !isAgentAuthoredMessage(agent, user),
  );
}

function isTimelineAgent(agents: readonly AgentLike[], user: IMUser, senderID: string | null | undefined) {
  return isAgentAuthoredMessage(resolveMessageAgent(agents, user, senderID), user);
}

export function buildMessageTimelineItems(
  messages: readonly IMMessage[],
  agents: readonly AgentLike[],
  usersById: UsersById,
  attachmentLabel: string,
): MessageTimelineItem[] {
  const items: MessageTimelineItem[] = [];
  let current: MessageTimelineItem | null = null;
  for (const message of messages) {
    if (isEventMessage(message) || emptyCompletedProgress(message)) continue;
    const user = resolveUserByLocalIdentity(message.sender_id, usersById);
    if (!user) continue;
    if (isTimelineAgent(agents, user, message.sender_id)) {
      if (current && !current.preview && !parseTurnProgress(message) && !parseAgentActivity(message)) {
        current.preview = timelineExcerpt(message.content).slice(0, 320);
      }
      continue;
    }
    current = message.id
      ? {
          id: message.id,
          label: timelineExcerpt(message.content).slice(0, 160) || message.attachments?.[0]?.name || attachmentLabel,
          author: user.name || user.id,
          createdAt: message.created_at,
          preview: "",
        }
      : null;
    if (current) items.push(current);
  }
  return items;
}

// Mounted rows retain their exact formatting and visibility. Older turns only need the
// directory excerpt until navigation requests their transcript page.
export function projectTimelineOutline(
  outline: readonly MessageOutlineEntry[] | undefined,
  agents: readonly AgentLike[],
  usersById: UsersById,
  attachmentLabel: string,
): MessageTimelineItem[] {
  if (!outline?.length) return [];
  const senders = new Map<string, string | null>();
  const history: MessageTimelineItem[] = [];
  for (const entry of outline) {
    let author = senders.get(entry.sender_id);
    if (author === undefined) {
      const user = resolveUserByLocalIdentity(entry.sender_id, usersById);
      author = user && !isTimelineAgent(agents, user, entry.sender_id) ? user.name || user.id : null;
      senders.set(entry.sender_id, author);
    }
    if (author === null) continue;
    history.push({
      id: entry.id,
      label: entry.label || entry.attachment || attachmentLabel,
      author,
      createdAt: entry.created_at,
      preview: entry.preview ?? "",
    });
  }
  return history;
}

export function mergeTimelineOutline(
  local: MessageTimelineItem[],
  history: readonly MessageTimelineItem[],
  mounted: readonly IMMessage[],
) {
  if (!history.length) return local;
  const mountedIDs = new Set(mounted.map((m) => m.id));
  return [...history.filter((entry) => !mountedIDs.has(entry.id)), ...local];
}

export function nearestMessageIndex(positions: readonly number[], position: number): number {
  let low = 0;
  let high = positions.length;
  while (low < high) {
    const middle = (low + high) >>> 1;
    if (positions[middle] < position) low = middle + 1;
    else high = middle;
  }
  if (low === 0) return 0;
  if (low === positions.length) return Math.max(0, low - 1);
  return position - positions[low - 1] <= positions[low] - position ? low - 1 : low;
}

export function messageTimelineMarks(count: number, limit = 25): number[] {
  const size = Math.min(count, limit);
  if (size < 2) return size ? [0] : [];
  const marks = Array.from({ length: size }, (_, index) => Math.round((index * (count - 1)) / (size - 1)));
  return marks;
}

export function timelineMarkPresentation(position: number, pointer: number | null, density: number) {
  if (pointer === null) return { width: 6 };
  const distance = (position - pointer) * Math.max(1, density - 1);
  const influence = Math.exp(-(distance * distance) / (2 * 1.6 * 1.6));
  return {
    width: 6 + 20 * influence,
  };
}
