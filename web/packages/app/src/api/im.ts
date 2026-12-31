import type { CollaborationFlow } from "@/models/scionFlow";
import type { TaskConfiguration } from "@/models/taskConfiguration";
import type { FileReference } from "@/models/fileReferences";
import { trackDiagnosticSubmission } from "@/shared/diagnostics/renderTiming";
import { apiErrorFromText, del, get, post, resolveRequestPath, type ApiError } from "@/api/client";
import type {
  IMConversation,
  MessageOutlineEntry,
  IMMessage,
  IMUser,
  MessageRelation,
  ParticipantWorkUpdate,
  RoomType,
  ThreadView,
} from "@/models/conversations";

import type { ResourceReference } from "@/models/conversationResources";

export type SendMessagePayload = {
  metadata?: { local_file_paths: true };
  resource_refs?: ResourceReference[];
  file_references?: FileReference[];
  attachments?: File[];
  client_message_id?: string;
  content: string;
  locale?: string;
  relates_to?: MessageRelation | null;
  room_id: string;
  sender_id: string;
};

export type SendMessageRequestOptions = {
  onUploadProgress?: (progress: number) => void;
  signal?: AbortSignal;
};

export type FetchMessagesOptions = {
  includeThreadReplies?: boolean;
};

export type StartThreadPayload = {
  root_message_id: string;
};

export type CreateRoomPayload = {
  cloud_agent?: { agent_id: string; connection_id: string; provider?: "scion"; repository?: string };
  scion_remote_members?: { agent_id: string }[];
  coordinator_id?: string;
  scion_repository?: string;
  scion_branch?: string;
  flow?: CollaborationFlow;
  source_team_id?: string;
  configuration?: TaskConfiguration;
  is_direct?: boolean;
  task_session?: boolean;
  auto_title?: boolean;
  client_request_id?: string;

  type: RoomType;
  manager_id?: string;
  creator_id: string;
  description?: string;
  locale?: string;
  member_ids: string[];
  title: string;
};

export type InviteRoomUsersPayload = {
  scion_remote_members?: { agent_id: string }[];
  inviter_id: string;
  locale?: string;
  room_id: string;
  user_ids: string[];
};

export type RemoveRoomUserPayload = {
  inviter_id: string;
  locale?: string;
  member_id: string;
  room_id: string;
};

export type JoinAgentToRoomPayload = {
  agent_id: string;
  inviter_id: string;
  locale?: string;
  room_id: string;
};

export type StopParticipantWorkPayload = {
  lease_id: string;
  request_id: string;
  room_id: string;
};

export type StopParticipantWorkResponse = {
  accepted: true;
  lease_id: string;
  participant_id: string;
  registry_epoch: string;
  request_id: string;
  requested_at: string;
  room_id: string;
  state: "stop_requested";
};

export type CreateUserPayload = Partial<IMUser> & {
  id: string;
  name: string;
};

function sendMessage(payload: SendMessagePayload, options: SendMessageRequestOptions = {}): Promise<IMMessage> {
  if (payload.attachments?.length) {
    const formData = new FormData();
    const { attachments, ...messagePayload } = payload;
    formData.set("payload", JSON.stringify(messagePayload));
    attachments.forEach((file) => {
      formData.append("files", file, file.name);
    });
    if (options.onUploadProgress) {
      return postMessageFormDataWithProgress(formData, options);
    }
    return post("api/v1/messages", undefined, { body: formData, signal: options.signal });
  }
  return post("api/v1/messages", payload, { signal: options.signal });
}

function postMessageFormDataWithProgress(formData: FormData, options: SendMessageRequestOptions): Promise<IMMessage> {
  return new Promise((resolve, reject) => {
    if (options.signal?.aborted) {
      reject(new DOMException("The request was aborted.", "AbortError"));
      return;
    }

    const request = new XMLHttpRequest();
    const abortRequest = () => request.abort();
    request.open("POST", resolveRequestPath("api/v1/messages"));
    request.setRequestHeader("Accept", "application/json");
    request.upload.addEventListener("progress", (event) => {
      if (!event.lengthComputable || event.total <= 0) {
        return;
      }
      options.onUploadProgress?.(Math.min(100, Math.round((event.loaded / event.total) * 100)));
    });
    request.addEventListener("load", () => {
      options.signal?.removeEventListener("abort", abortRequest);
      if (request.status < 200 || request.status >= 300) {
        reject(apiErrorFromText(request.status, request.responseText.trim() || request.statusText));
        return;
      }
      try {
        resolve(JSON.parse(request.responseText) as IMMessage);
      } catch {
        reject({ status: request.status, message: "Invalid message response." } satisfies ApiError);
      }
    });
    request.addEventListener("error", () => {
      options.signal?.removeEventListener("abort", abortRequest);
      reject({ status: request.status, message: request.statusText || "Network request failed." } satisfies ApiError);
    });
    request.addEventListener("abort", () => {
      options.signal?.removeEventListener("abort", abortRequest);
      reject(new DOMException("The request was aborted.", "AbortError"));
    });
    options.signal?.addEventListener("abort", abortRequest, { once: true });
    options.onUploadProgress?.(0);
    request.send(formData);
  });
}

export function fetchMessagesRequest(roomID: string, options: FetchMessagesOptions = {}): Promise<IMMessage[]> {
  const params = new URLSearchParams({ room_id: roomID });
  if (options.includeThreadReplies) {
    params.set("include_thread_replies", "true");
  }
  return get(`api/v1/messages?${params.toString()}`);
}

// Existence check for deep links while workspace metadata is being refreshed.
export function probeConversation(roomID: string): Promise<MessagePage> {
  const params = new URLSearchParams({ room_id: roomID, limit: "1" });
  return get(`api/v1/messages?${params}`);
}

type MessagePage = {
  messages: IMMessage[];
  refreshed?: IMMessage[];
  sources?: IMMessage[];
  has_more: boolean;
  cursor_missing?: boolean;
};

export function fetchMessageOutline(roomID: string, signal: AbortSignal, before = ""): Promise<MessageOutlineEntry[]> {
  const params = new URLSearchParams({ room_id: roomID, view: "outline", outline_limit: before ? "1000" : "200" });
  if (before) params.set("before", before);
  return get(`api/v1/messages?${params}`, { signal });
}

export async function fetchTranscriptPage(roomID: string, before: string, etag: string, signal: AbortSignal) {
  const params = new URLSearchParams({ room_id: roomID, limit: "50", validate: "true" });
  if (before) params.set("before", before);
  const response = await fetch(resolveRequestPath(`api/v1/messages?${params}`), {
    signal,
    headers: etag ? { "If-None-Match": etag } : {},
  });
  if (response.status === 304) return null;
  if (!response.ok) throw apiErrorFromText(response.status, await response.text());
  return { ...((await response.json()) as MessagePage), etag: response.headers.get("ETag") || "" };
}

export function fetchMessagePageRequest(
  roomID: string,
  { limit, before, refreshIDs, signal }: { limit: number; before?: string; refreshIDs?: string[]; signal: AbortSignal },
): Promise<MessagePage> {
  const params = new URLSearchParams({
    room_id: roomID,
    limit: String(limit),
    include_thread_replies: "true",
    include_sources: "true",
  });
  if (before) params.set("before", before);
  for (const id of refreshIDs ?? []) params.append("refresh_id", id);
  return get(`api/v1/messages?${params.toString()}`, { signal });
}

export function startThreadRequest(roomID: string, payload: StartThreadPayload): Promise<ThreadView> {
  return post(`api/v1/rooms/${encodeURIComponent(roomID)}/threads`, payload);
}

export function fetchThreadRequest(roomID: string, rootMessageID: string): Promise<ThreadView> {
  return get(`api/v1/rooms/${encodeURIComponent(roomID)}/threads/${encodeURIComponent(rootMessageID)}`);
}

export function createRoomRequest(payload: CreateRoomPayload): Promise<IMConversation> {
  return post("api/v1/rooms", payload);
}

export function inviteRoomUsersRequest(payload: InviteRoomUsersPayload): Promise<IMConversation> {
  return post("api/v1/rooms/invite", payload);
}

export function removeRoomUserRequest(payload: RemoveRoomUserPayload): Promise<IMConversation> {
  return del(`api/v1/rooms/${encodeURIComponent(payload.room_id)}/members/${encodeURIComponent(payload.member_id)}`, {
    json: { inviter_id: payload.inviter_id, locale: payload.locale },
  });
}

export function deleteRoomRequest(roomID: string): Promise<void> {
  return del(`api/v1/rooms/${encodeURIComponent(roomID)}`);
}

export function clearRoomMessagesRequest(roomID: string): Promise<IMConversation> {
  return post(`api/v1/rooms/${encodeURIComponent(roomID)}:clearMessages`, {});
}

export function joinAgentToRoomRequest(payload: JoinAgentToRoomPayload): Promise<IMConversation> {
  return inviteRoomUsersRequest({
    room_id: payload.room_id,
    inviter_id: payload.inviter_id,
    user_ids: [payload.agent_id],
    locale: payload.locale,
  });
}

export function createUserRequest(payload: CreateUserPayload): Promise<IMUser> {
  return post("api/v1/channels/csgclaw/users", payload);
}

export type StopParticipantWorkByRequestPayload = {
  request_id: string;
  room_id: string;
  sender_id?: string;
  thread_root_id?: string;
};

export function stopParticipantWorkRequest(
  participantID: ParticipantWorkUpdate["participant_id"],
  payload: StopParticipantWorkPayload,
  scope?: "all",
): Promise<StopParticipantWorkResponse> {
  const query = scope === "all" ? "?stop_all=true" : "";
  return post(`api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}/work:stop${query}`, payload);
}

// Fallback for a browser that no longer holds the lease it was rendering: the
// server resolves the one live lease for this room turn from the message that
// started it. When the lease is already gone, the server reconciles the
// persisted running snapshot and answers 204 (no body).
export function stopParticipantWorkByRequestRequest(
  payload: StopParticipantWorkByRequestPayload,
): Promise<StopParticipantWorkResponse | undefined> {
  return post("api/v1/channels/csgclaw/work:stop", payload);
}

export function retryImageGenerationRequest(
  messageID: string,
  roomID: string,
): Promise<{ status: string; error?: { code?: string; message?: string } }> {
  return post(`api/v1/messages/${encodeURIComponent(messageID)}/image-generation/retry`, { room_id: roomID });
}

export type SteerMessagePayload = {
  room_id: string;
  participant_id: string;
  content: string;
  thread_root_id?: string;
  // The work lease the composer was rendering. The server refuses to steer any
  // other turn, so guidance cannot land in a turn the user never saw.
  lease_id: string;
};

export type SteerMessageResponse = {
  room_id: string;
  participant_id: string;
  thread_root_id?: string;
};

export function steerMessageRequest(payload: SteerMessagePayload): Promise<SteerMessageResponse> {
  return post("api/v1/messages/steer", payload);
}

export async function sendMessageRequest(
  payload: SendMessagePayload,
  options: SendMessageRequestOptions = {},
): Promise<IMMessage> {
  const started = performance.now();
  const message = await sendMessage(payload, options);
  if (message.id) trackDiagnosticSubmission(payload.room_id, message.id, started);
  return message;
}

export async function fetchParticipantWorkServerClock(signal: AbortSignal) {
  const startedAt = performance.now();
  const response = await fetch(resolveRequestPath("healthz"), { cache: "no-store", signal });
  const receivedAt = performance.now();
  const serverTime = Number(response.headers.get("X-CSGClaw-Server-Time-Ms"));
  if (!response.ok || !Number.isSafeInteger(serverTime) || serverTime <= 0) return undefined;
  return { serverTime, measuredAt: (startedAt + receivedAt) / 2 };
}
