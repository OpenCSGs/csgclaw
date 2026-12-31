import { localIdentitiesMatch, threadRootID, type IMMessage } from "./conversations";
import { parseTurnProgress, progressActive, progressStoppable } from "./turnProgress";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane/types";

// The request that owns a message's turn, from the turn metadata the server
// writes on the activity message.
export function turnRequestID(message: IMMessage): string {
  const csgclaw = message.metadata?.csgclaw as Record<string, unknown> | undefined;
  const codex = message.metadata?.codex as Record<string, unknown> | undefined;
  // Match internal/im.activitySourceID: CSGClaw fields (source_message_id
  // before request_id), then Codex fields (source_message_id, request_id,
  // requestId). Disagreeing legacy records must resolve to the same key on
  // both sides of the fallback stop request.
  for (const candidate of [
    csgclaw?.source_message_id,
    csgclaw?.request_id,
    codex?.source_message_id,
    codex?.request_id,
    codex?.requestId,
  ]) {
    if (typeof candidate === "string" && candidate.trim()) return candidate.trim();
  }
  // Legacy activity records carry the source message in diagnostics and a
  // turn id in one of the other namespaces. Match the server's resolver.
  const diagnostics = message.metadata?.diagnostics;
  if (diagnostics && typeof diagnostics === "object") {
    const source = (diagnostics as Record<string, unknown>).source_id;
    const progress = csgclaw?.turn_progress as Record<string, unknown> | undefined;
    const hasTurnID = Boolean(
      progress?.id || csgclaw?.turn_id || codex?.turn_id || (diagnostics as Record<string, unknown>).turn_id,
    );
    if (typeof source === "string" && source && hasTurnID) return source;
  }
  return "";
}

// A terminal message also replaces its pending row while the work lease is
// being released, but must never acquire a stop control for a later request.
export function turnParticipantBinding(
  message: IMMessage,
  roomID: string,
  participants: readonly ConversationWorkingParticipant[],
  progress = parseTurnProgress(message),
) {
  if (!participants.length || !progress) return undefined;
  const requestID = turnRequestID(message);
  if (!requestID) return undefined;
  const thread = threadRootID(message);
  const sameTurn = (participant: ConversationWorkingParticipant) =>
    participant.roomID === roomID &&
    participant.requestID === requestID &&
    localIdentitiesMatch(participant.id, message.sender_id);
  let matches = participants.filter(
    (participant) => sameTurn(participant) && (participant.threadRootID || "") === thread,
  );
  if (matches.length === 0 && thread) {
    // An autonomous Scion lease keeps an empty thread root while its progress
    // message carries the derived reply topic. Bind only when exactly one
    // empty-thread participant can stand for that topic; ambiguity stays
    // unbound rather than guessing between two turns.
    const aliases = participants.filter((participant) => sameTurn(participant) && !(participant.threadRootID || ""));
    if (aliases.length === 1) matches = aliases;
  }
  if (matches.length !== 1) return undefined;
  const participant = matches[0];
  return { participant, control: progressActive(progress) ? participant : undefined };
}

export type TurnStopFallback = {
  canStop: boolean;
  id: string;
  messageID: string;
  requestID: string;
  threadRootID?: string;
};

// The browser can lose its copy of a work lease while the turn keeps running
// (reconnect, tab switch, a snapshot it never received). The persisted running
// progress on the message still proves a turn is active, so keep a stop target
// for every distinct running request; the server resolves the live lease from
// room + request + thread. Distinct turns never suppress each other: a stale
// persisted row and a newer lease must both stay addressable, and the caller
// drops fallbacks already covered by a live lease.
export function turnStopFallbacks(roomID: string, messages: readonly IMMessage[]): TurnStopFallback[] {
  if (!roomID) return [];
  const matches = new Map<string, TurnStopFallback>();
  for (const message of messages) {
    if (!message?.id) continue;
    const progress = parseTurnProgress(message);
    if (!progress || !progressActive(progress)) continue;
    const requestID = turnRequestID(message);
    const senderID = String(message.sender_id || "").trim();
    if (!requestID || !senderID) continue;
    const thread = threadRootID(message);
    const key = `${senderID}\u0000${requestID}\u0000${thread}`;
    matches.set(key, {
      canStop: progressStoppable(progress),
      id: senderID,
      messageID: message.id,
      requestID,
      ...(thread ? { threadRootID: thread } : {}),
    });
  }
  return [...matches.values()];
}
