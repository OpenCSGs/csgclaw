import { parseAgentActivity } from "@/models/agentActivity";
import { messageCompaction, type CompactionOperation } from "@/models/contextCompaction";
import { isEventMessage, type IMMessage } from "@/models/conversations";
import { shouldShowMessageDateDivider } from "../messageTimeUtils";

type ConversationRow = {
  message: IMMessage;
  index: number;
  events?: IMMessage[];
  compaction?: CompactionOperation;
};

// Group only the visible transcript. Keep the original indices for date dividers and message state.
export function buildConversationRows(messages: readonly IMMessage[], placeholders?: ReadonlySet<IMMessage>) {
  const rows: ConversationRow[] = [];
  messages.forEach((message, index) => {
    const compaction = messageCompaction(message);
    if (compaction || placeholders?.has(message) || !isEventMessage(message) || parseAgentActivity(message)) {
      rows.push({ message, index, compaction });
      return;
    }

    const previous = rows.at(-1);
    if (
      previous?.events &&
      ((!previous.message.created_at && !message.created_at) ||
        !shouldShowMessageDateDivider(previous.message, message))
    ) {
      previous.events.push(message);
    } else {
      rows.push({ message, index, events: [message] });
    }
  });
  return rows;
}

const eventSources = new Set(["scion", "task", "room", "agent"]);

// Sources describe an existing group. They never decide where to split the transcript.
export function countEventSources(events: readonly IMMessage[]) {
  const counts = new Map<string, number>();
  for (const message of events) {
    const prefix = message.event?.key?.split("_", 1)[0] ?? "";
    const source = eventSources.has(prefix) ? prefix : "other";
    counts.set(source, (counts.get(source) ?? 0) + 1);
  }
  return Array.from(counts);
}
