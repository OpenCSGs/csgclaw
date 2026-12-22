import { describe, expect, it } from "vitest";
import { turnParticipantBinding } from "./turnWorkingParticipant";
import type { IMMessage } from "./conversations";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane/types";
const message: IMMessage = {
  id: "turn-final",
  sender_id: "user-manager",
  content: "Working",
  metadata: {
    codex: { request_id: "request" },
    csgclaw: {
      turn_progress: { id: "turn", status: "running", revision: 1, started_at: "2026-09-28T00:00:00Z", items: [] },
    },
  },
};
const participant: ConversationWorkingParticipant = {
  id: "user-manager",
  name: "manager",
  participantID: "pt-manager",
  roomID: "room",
  requestID: "request",
  leaseID: "lease",
  canStop: true,
  showContextUsage: true,
};
describe("turn control binding", () => {
  it("binds only the matching request, sender, room and thread", () => {
    const others = [
      { ...participant, requestID: "other" },
      { ...participant, id: "user-worker" },
      { ...participant, roomID: "other" },
      { ...participant, threadRootID: "thread" },
    ];
    expect(turnParticipantBinding(message, "room", others)).toBeUndefined();
    expect(turnParticipantBinding(message, "room", [...others, participant])?.control).toBe(participant);
  });
  it("never attaches a new turn's stop control to a completed message", () => {
    const ended = {
      ...message,
      metadata: {
        ...message.metadata,
        csgclaw: {
          turn_progress: {
            id: "turn",
            status: "succeeded",
            revision: 2,
            started_at: "2026-09-28T00:00:00Z",
            items: [],
          },
        },
      },
    };
    const binding = turnParticipantBinding(ended, "room", [participant]);
    expect(binding?.participant).toBe(participant);
    expect(binding?.control).toBeUndefined();
  });
  it("matches thread replies and declines ambiguous or unidentified requests", () => {
    const reply = { ...message, relates_to: { rel_type: "m.thread", event_id: "thread" } };
    const threadParticipant = { ...participant, threadRootID: "thread" };
    expect(turnParticipantBinding(reply, "room", [participant, threadParticipant])?.control).toBe(threadParticipant);
    expect(
      turnParticipantBinding(message, "room", [participant, { ...participant, leaseID: "second" }]),
    ).toBeUndefined();
    expect(
      turnParticipantBinding({ ...message, metadata: { csgclaw: message.metadata?.csgclaw } }, "room", [participant]),
    ).toBeUndefined();
  });
});
