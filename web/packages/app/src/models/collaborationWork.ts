import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane/types";
import { localizeAPIError } from "@/shared/i18n";
import {
  isEventMessage,
  isToolCallMessage,
  userIDForLocalIdentity,
  type IMMessage,
  type TranslateFn,
} from "./conversations";
import { isAutonomousCoordinationNotice, isAutonomousCoordinationTool } from "./agentActivity";
import { batchQuerySummary, parseTurnProgress, progressActive, terminalTool, type TurnProgress } from "./turnProgress";
import { turnParticipantBinding } from "./turnWorkingParticipant";

export type CollaborationWork = {
  id: string;
  senderID: string;
  message?: IMMessage;
  note?: string;
  progress?: TurnProgress;
  participant?: ConversationWorkingParticipant;
  remote?: { name: string; label: string };
};

// Live leases own controls. Persisted progress owns presentation, including the
// interval before a lease arrives and after a completed lease is released.
export function collaborationWork(
  roomID: string,
  messages: readonly IMMessage[],
  participants: readonly ConversationWorkingParticipant[],
): CollaborationWork[] {
  const represented = new Set<ConversationWorkingParticipant>();
  const active: CollaborationWork[] = [];
  for (const message of messages) {
    const progress = parseTurnProgress(message);
    if (!progress) continue;
    const participant = turnParticipantBinding(message, roomID, participants, progress)?.participant;
    if (participant) represented.add(participant);
    if (progressActive(progress))
      active.push({ id: progress.id, senderID: message.sender_id || "", message, progress, participant });
  }
  for (const participant of participants) {
    if (!represented.has(participant)) {
      active.push({ id: participant.leaseID || participant.id, senderID: participant.id, participant });
    }
  }
  if (!active.length) return active;
  // Different turns from one sender can have different start times. Walk the
  // transcript backwards only until every active turn has a usable note.
  const pending = active.map((work) => ({
    work,
    sender: userIDForLocalIdentity(work.senderID),
    since: Date.parse(work.progress?.started_at || work.participant?.activityAfter || ""),
  }));
  for (let i = messages.length - 1; i >= 0 && pending.length; i--) {
    const note = messages[i];
    if (
      !note.content?.trim() ||
      parseTurnProgress(note) ||
      isToolCallMessage(note) ||
      isEventMessage(note) ||
      isAutonomousCoordinationNotice(note)
    )
      continue;
    const sender = userIDForLocalIdentity(note.sender_id);
    if (!sender) continue;
    const timestamp = Date.parse(note.created_at || "");
    for (let j = pending.length - 1; j >= 0; j--) {
      const entry = pending[j];
      if (sender === entry.sender && timestamp >= entry.since) {
        entry.work.note = note.content;
        pending.splice(j, 1);
      }
    }
  }
  return active;
}

export function collaborationWorkSummary(work: CollaborationWork, t?: TranslateFn): { label: string; detail: string } {
  if (work.remote) return { label: work.remote.label, detail: "" };
  const { progress, participant } = work;
  if (participant?.stopError) {
    return {
      label: "collaborationWorkStopFailed",
      detail: t ? localizeAPIError(participant.stopError, t, "turn_stop_request_failed") : participant.stopError,
    };
  }
  if (participant?.stopping || participant?.stopSending) return { label: "conversationWorkingStopping", detail: "" };
  if (participant?.contextUsage?.compacting) return { label: "contextCompacting", detail: "" };
  if (progress && !progressActive(progress))
    return { label: `progressStatus_${progress.status}`, detail: progress.error || "" };
  if (progress?.model_request?.state === "queued") return { label: "modelRequestQueued", detail: "" };
  if (progress?.model_request?.state === "retrying") return { label: "modelRequestWorkWaiting", detail: "" };
  if (progress?.status === "waiting") return { label: "progressStatus_waiting", detail: "" };

  const items = progress?.items ?? [];
  const commentary =
    [...items].reverse().find((item) => item.kind === "commentary" && item.text?.trim())?.text || work.note || "";
  const tool = [...items].reverse().find((item) => item.tool && !terminalTool(item.tool.status))?.tool;
  if (tool) {
    if (isAutonomousCoordinationTool(tool.name)) return { label: "conversationWorkingPreparingReply", detail: "" };
    if (/messages_(read|ack)/.test(tool.name) || /message read\s+.*--unread/.test(tool.command || ""))
      return { label: "collaborationWorkCheckingMessages", detail: commentary };
    const action = tool.actions.find((value) => ["search", "web", "read", "list", "edit", "execute"].includes(value));
    const labels: Record<string, string> = {
      search: "conversationWorkingSearching",
      web: "conversationWorkingSearching",
      read: "conversationWorkingReading",
      list: "conversationWorkingReading",
      edit: "conversationWorkingEditing",
      execute: "conversationWorkingRunning",
    };
    return {
      label: labels[action || ""] || "conversationWorkingUsingTool",
      detail: toolSubject(tool.input, t) || commentary || tool.name,
    };
  }
  if (progress?.private_output && !items.length && !commentary)
    return { label: "collaborationWorkCheckingMessages", detail: "" };
  const stage = participant?.workStage;
  if (stage === "generating_reply") return { label: "conversationWorkingGeneratingReply", detail: commentary };
  if (stage === "thinking" || items.at(-1)?.kind === "reasoning")
    return { label: "conversationWorkingThinking", detail: commentary };
  if (stage === "running_tool")
    return { label: "conversationWorkingUsingTool", detail: commentary || participant?.activity?.toolName || "" };
  return {
    label: items.some((item) => item.kind === "tool")
      ? "collaborationWorkReviewing"
      : "conversationWorkingPreparingReply",
    detail: commentary,
  };
}

// Only display structured subjects. Never dump shell scripts, tool output or
// private reasoning into the compact status surface.
function toolSubject(input?: string, t?: TranslateFn): string {
  if (!input) return "";
  try {
    const value: unknown = JSON.parse(input);
    if (!value || typeof value !== "object" || Array.isArray(value)) return "";
    const fields = value as Record<string, unknown>;
    const batch = batchQuerySummary(fields, t);
    if (batch) return batch;
    for (const key of ["query", "pattern", "url", "file_path", "path"]) {
      const subject = fields[key];
      if (typeof subject === "string" && subject.trim()) return subject.replace(/\s+/g, " ").trim().slice(0, 180);
    }
  } catch {
    /* Truncated runtime inputs are common. Use the commentary instead. */
  }
  return "";
}
