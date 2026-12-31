import { describe, expect, it } from "vitest";
import { turnParticipantBinding, turnRequestID, turnStopFallbacks } from "./turnWorkingParticipant";
import type { IMMessage } from "./conversations";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane/types";
const message: IMMessage = {
  id: "turn-final",
  sender_id: "user-manager",
  content: "Working",
  metadata: {
    codex: { request_id: "request" },
    csgclaw: {
      turn_progress: {
        id: "turn",
        status: "running",
        revision: 1,
        started_at: "2026-09-28T00:00:00Z",
        capabilities: ["turn_stop_v1"],
        items: [],
      },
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
  it("binds a Scion topic reply to a unique empty-thread lease alias", () => {
    const reply = {
      ...message,
      metadata: {
        csgclaw: {
          request_id: "request",
          turn_progress: (message.metadata?.csgclaw as { turn_progress: unknown }).turn_progress,
        },
      },
      relates_to: { rel_type: "m.thread", event_id: "scion-topic-1" },
    };
    expect(turnParticipantBinding(reply, "room", [participant])?.participant).toBe(participant);
    expect(turnParticipantBinding(reply, "room", [participant, { ...participant, leaseID: "second" }])).toBeUndefined();
    const exactThread = { ...participant, leaseID: "threaded", threadRootID: "scion-topic-1" };
    expect(turnParticipantBinding(reply, "room", [participant, exactThread])?.participant).toBe(exactThread);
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

describe("turn stop fallback", () => {
  it("finds the running room turn from persisted progress", () => {
    expect(turnRequestID(message)).toBe("request");
    expect(turnStopFallbacks("room", [message])).toEqual([
      {
        canStop: true,
        id: "user-manager",
        messageID: "turn-final",
        requestID: "request",
      },
    ]);
    expect(turnRequestID({ ...message, metadata: { csgclaw: { source_message_id: "request-source" } } })).toBe(
      "request-source",
    );
    expect(
      turnRequestID({
        ...message,
        metadata: {
          csgclaw: { source_message_id: "request-source", request_id: "request-other" },
          codex: { source_message_id: "codex-source" },
        },
      }),
    ).toBe("request-source");
    expect(
      turnRequestID({
        ...message,
        metadata: {
          codex: { request_id: "request-other", source_message_id: "codex-source" },
        },
      }),
    ).toBe("codex-source");
    expect(
      turnRequestID({
        ...message,
        metadata: {
          csgclaw: { turn_progress: { id: "turn" } },
          diagnostics: { source_id: "request-diagnostics" },
        },
      }),
    ).toBe("request-diagnostics");
  });
  it("ignores finished and unrelated messages and keeps thread targets explicit", () => {
    const finished = {
      ...message,
      id: "turn-finished",
      metadata: {
        codex: { request_id: "request" },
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
    const reply = { ...message, id: "turn-reply", relates_to: { rel_type: "m.thread", event_id: "thread" } };
    const userMessage: IMMessage = { id: "user-msg", sender_id: "user-me", content: "hi" };
    expect(turnStopFallbacks("room", [finished, userMessage])).toEqual([]);
    expect(turnStopFallbacks("room", [finished, reply, userMessage])).toEqual([
      { canStop: true, id: "user-manager", messageID: "turn-reply", requestID: "request", threadRootID: "thread" },
    ]);
    expect(turnStopFallbacks("", [message])).toEqual([]);
  });
  it("keeps every running request addressable and deduplicates copies of one request", () => {
    const second = {
      ...message,
      id: "turn-second",
      metadata: { codex: { request_id: "request-2" }, csgclaw: message.metadata?.csgclaw },
    };
    expect(turnStopFallbacks("room", [message, second])).toEqual([
      { canStop: true, id: "user-manager", messageID: "turn-final", requestID: "request" },
      { canStop: true, id: "user-manager", messageID: "turn-second", requestID: "request-2" },
    ]);
    expect(turnStopFallbacks("room", [message, { ...message, id: "turn-copy" }])).toEqual([
      {
        canStop: true,
        id: "user-manager",
        messageID: "turn-copy",
        requestID: "request",
      },
    ]);
  });
  it("does not expose stop when the persisted snapshot never advertised it", () => {
    const legacy = {
      ...message,
      metadata: {
        codex: { request_id: "request" },
        csgclaw: {
          turn_progress: {
            id: "turn",
            status: "running",
            revision: 1,
            started_at: "2026-09-28T00:00:00Z",
            items: [],
          },
        },
      },
    };
    expect(turnStopFallbacks("room", [legacy])).toEqual([
      { canStop: false, id: "user-manager", messageID: "turn-final", requestID: "request" },
    ]);
  });
});
