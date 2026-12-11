import { del, get, patch, post } from "@/api/client";
import type { MessageAttachment } from "@/models/attachments";
import type { IMUser } from "@/models/conversations";

export type ParticipantResponse = {
  channel_user_ref?: string | null;
  id?: string | null;
  name?: string | null;
  type?: string | null;
};

// Queue states come from the ingress worker. Only queued and dispatching are
// reported for messages that are still owned by the queue; drained and failed
// are terminal and the message list owns them.
export type ParticipantQueueState = "queued" | "dispatching" | "held" | "drained" | "failed";

export type ParticipantQueueItem = {
  message_id: string;
  room_id: string;
  thread_root_id?: string;
  text?: string;
  state: ParticipantQueueState;
  position: number;
  queued_at: string;
};

export type ParticipantQueueSnapshot = {
  binding_id?: string;
  participant_id: string;
  agent_id?: string;
  running: ParticipantQueueItem[];
  items: ParticipantQueueItem[];
};

export type ParticipantQueueDispatchResult = {
  message_id: string;
  room_id: string;
  promoted: boolean;
  stop_requested: boolean;
  stop_confirmed: boolean;
  stop_error?: string;
  lease_id?: string;
};

export function getParticipantQueueRequest(participantID: string): Promise<ParticipantQueueSnapshot> {
  return get<ParticipantQueueSnapshot>(
    `api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}/queue`,
  );
}

// Removing a waiting message takes it out of the queue and out of the room, so
// "撤回" and "删除" are one server call. The text comes back for the client that
// wants to put it into the composer; attachments stay out of reach (an upload
// needs a File, the server only has a download URL).
export type ParticipantQueueDeleteResult = {
  state: "deleted";
  message_id: string;
  text: string;
  attachments: MessageAttachment[];
};

export function deleteParticipantQueueMessageRequest(
  participantID: string,
  messageID: string,
): Promise<ParticipantQueueDeleteResult> {
  return del<ParticipantQueueDeleteResult>(
    `api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}/queue/${encodeURIComponent(messageID)}`,
  );
}

export function dispatchParticipantQueueMessageRequest(
  participantID: string,
  messageID: string,
): Promise<ParticipantQueueDispatchResult> {
  return post<ParticipantQueueDispatchResult>(
    `api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}/queue/${encodeURIComponent(messageID)}/dispatch`,
  );
}

export function patchCsgclawUserRequest(
  userID: string,
  payload: { avatar?: string; description?: string; locale?: string },
): Promise<IMUser> {
  return patch<IMUser>(`api/v1/channels/csgclaw/users/${encodeURIComponent(userID)}`, payload);
}
