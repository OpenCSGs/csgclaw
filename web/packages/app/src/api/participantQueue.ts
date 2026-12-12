import { del, get, post, resolveRequestPath } from "@/api/client";
import type { MessageAttachment } from "@/models/attachments";
import type { ResourceSnapshot } from "@/models/agentResources";

export type ParticipantQueueResourceSelection = {
  version: number;
  agent_id?: string;
  refs?: ResourceSnapshot[];
};

export type ParticipantQueueItem = {
  id: string;
  room_id: string;
  thread_root_id?: string;
  sender_id?: string;
  locale?: string;
  text: string;
  state: "queued" | "withdrawing" | "promoting";
  read_only?: boolean;
  attachments?: MessageAttachment[];
  mentions?: string[];
  resource_selection?: ParticipantQueueResourceSelection;
  created_at: string;
  started_at?: string;
};

export type ParticipantQueueSnapshot = {
  participant_id: string;
  items: ParticipantQueueItem[];
};

function queuePath(participantID: string): string {
  return `/api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}/queue`;
}

export function getParticipantQueue(
  participantID: string,
  roomID: string,
  threadRootID = "",
  signal?: AbortSignal,
): Promise<ParticipantQueueSnapshot> {
  const thread = `&thread_root_id=${encodeURIComponent(threadRootID)}`;
  return get<ParticipantQueueSnapshot>(`${queuePath(participantID)}?room_id=${encodeURIComponent(roomID)}${thread}`, {
    signal,
  });
}

export function withdrawParticipantQueueItem(
  participantID: string,
  roomID: string,
  threadRootID: string,
  messageID: string,
): Promise<{ item: ParticipantQueueItem }> {
  return post<{ item: ParticipantQueueItem }>(
    `${queuePath(participantID)}/${encodeURIComponent(messageID)}/withdraw?room_id=${encodeURIComponent(roomID)}&thread_root_id=${encodeURIComponent(threadRootID)}`,
  );
}

export function deleteParticipantQueueItem(
  participantID: string,
  roomID: string,
  threadRootID: string,
  messageID: string,
): Promise<void> {
  return del<void>(
    `${queuePath(participantID)}/${encodeURIComponent(messageID)}?room_id=${encodeURIComponent(roomID)}&thread_root_id=${encodeURIComponent(threadRootID)}`,
  );
}

export function sendParticipantQueueItemNow(
  participantID: string,
  roomID: string,
  threadRootID: string,
  messageID: string,
): Promise<{ item: ParticipantQueueItem }> {
  return post<{ item: ParticipantQueueItem }>(
    `${queuePath(participantID)}/${encodeURIComponent(messageID)}/send?room_id=${encodeURIComponent(roomID)}&thread_root_id=${encodeURIComponent(threadRootID)}`,
  );
}

// A queued source event carries attachment metadata, not File objects. Restore
// them from the same authenticated download URL so withdrawing a message puts
// the original draft back instead of silently dropping its files.
export async function downloadQueueItemAttachments(item: ParticipantQueueItem): Promise<File[]> {
  const files: File[] = [];
  for (const attachment of item.attachments ?? []) {
    if (!attachment.download_url) continue;
    try {
      const response = await fetch(resolveRequestPath(attachment.download_url));
      if (!response.ok) continue;
      const blob = await response.blob();
      if (!blob.size) continue;
      files.push(
        new File([blob], attachment.name || "attachment", {
          type: attachment.media_type || blob.type || "application/octet-stream",
        }),
      );
    } catch {
      // Keep the attachments that did download; the caller reports the count
      // mismatch instead of discarding every restored file.
    }
  }
  return files;
}
