import { describe, expect, it } from "vitest";
import {
  appendMessageToData,
  indexVideoMessagesByTurn,
  type IMData,
  mergeRoomMetadataUpdateInData,
  roomType,
  type IMMessage,
  type IMConversation,
} from "./conversations";

describe("indexVideoMessagesByTurn", () => {
  it("associates a persisted video task with its turn for timing", () => {
    const messages: IMMessage[] = [
      {
        id: "video-1",
        content: "prompt",
        metadata: { video_generation: { state: "generating" }, codex: { turn_message_id: "turn-1" } },
      },
      { id: "turn-1", content: "视频正在生成", metadata: { codex: { delivery_kind: "final" } } },
    ];
    expect(indexVideoMessagesByTurn(messages).get("turn-1")).toEqual([messages[0]]);
  });

  it("indexes the video before the associated turn message arrives", () => {
    const message: IMMessage = {
      id: "video-1",
      content: "prompt",
      metadata: { video_generation: { state: "generating" }, codex: { turn_message_id: "turn-1" } },
    };
    expect(indexVideoMessagesByTurn([message]).get("turn-1")).toEqual([message]);
  });
});

describe("autonomous room metadata", () => {
  it("preserves the mode and updates the round status without replacing messages", () => {
    const messages = [{ id: "m", content: "Keep history" }];
    const room: IMConversation = { id: "r", type: "autonomous", members: [], messages };
    const state = { source_id: "m", receipts: ["m:dev"], paused: true };
    const next = mergeRoomMetadataUpdateInData(
      { rooms: [room], users: [] },
      { ...room, messages: [], autonomous_state: state },
    );
    expect(roomType(next.rooms[0])).toBe("autonomous");
    expect(next.rooms[0].messages).toBe(messages);
    expect(next.rooms[0].autonomous_state).toEqual(state);
    expect(roomType({})).toBe("free");
  });
});

it("applies Scion leader changes and restored instructions to an open room", () => {
  const room: IMConversation = {
    id: "scion",
    type: "scion",
    members: [],
    messages: [{ id: "old", content: "Previous turn" }],
    coordinator_id: "dev",
    coordinator_instructions: "Custom",
    coordinator_default_instructions: "Default",
  };
  const updated = mergeRoomMetadataUpdateInData(
    { rooms: [room], users: [] },
    {
      ...room,
      messages: [],
      coordinator_id: "qa",
      coordinator_instructions: undefined,
      collaboration_guide: "New guide",
      flow: { kind: "linear", stages: [{ id: "draft", title: "Draft", owner: "qa", status: "review" }] },
    },
  );
  expect(updated.rooms[0]).toMatchObject({
    coordinator_id: "qa",
    coordinator_default_instructions: "Default",
    collaboration_guide: "New guide",
  });
  expect(updated.rooms[0].flow?.stages[0].status).toBe("review");
  expect(updated.rooms[0].coordinator_instructions).toBeUndefined();
  expect(updated.rooms[0].messages).toBe(room.messages);
});

it("bounds inactive-room live traffic while preserving an older pending-question badge", () => {
  let data: IMData = { users: [], rooms: [{ id: "r", members: [], messages: [], historyLoaded: false }] };
  const update = (message: IMMessage) => {
    data = appendMessageToData(data, "r", message);
  };
  const question = (status: string): IMMessage => ({
    id: "question",
    created_at: "2026-01-01T00:00:00Z",
    content: "Question",
    metadata: {
      csgclaw: {
        agent_activity: {
          type: "com.opencsg.csgclaw.agent.activity",
          content: { msgtype: "com.opencsg.csgclaw.agent.question", question: { status } },
        },
      },
    },
  });
  update(question("pending"));
  for (let i = 0; i < 150; i++) {
    update({
      id: String(i),
      created_at: new Date(Date.UTC(2026, 1, 1, 0, 0, i)).toISOString(),
      content: "x".repeat(4096),
    });
  }
  expect(data.rooms[0].messages.map((m) => m.id)).toEqual(["149"]);
  expect(data.rooms[0].messages[0].content).toHaveLength(200);
  expect(data.rooms[0].sidebar_messages?.map((m) => m.id)).toEqual(["question"]);
  update(question("answered"));
  expect(data.rooms[0].sidebar_messages).toEqual([]);
  expect(data.rooms[0].messages[0].id).toBe("149");
});
