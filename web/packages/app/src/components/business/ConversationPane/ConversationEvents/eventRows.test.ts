import { describe, expect, it } from "vitest";
import type { IMMessage } from "@/models/conversations";
import { AgentActivityMsgTypes, CSGCLAW_AGENT_ACTIVITY_TYPE } from "@/shared/constants/messages";
import { buildConversationRows, countEventSources } from "./eventRows";

function event(key: string, title?: string): IMMessage {
  return { kind: "event", event: { key, title }, content: key, created_at: "2026-10-12T12:00:00" };
}

describe("conversation event rows", () => {
  it("keeps message order and separates days, chat messages and standalone notices", () => {
    const first = event("room_created");
    const member = event("room_members_added");
    const chat = { content: "Hello", created_at: first.created_at };
    const task = event("task_assigned");
    const tomorrow = { ...task, created_at: "2026-10-13T00:01:00" };
    const rows = buildConversationRows([first, member, chat, task, tomorrow, { ...tomorrow }]);
    expect(rows.map((row) => row.index)).toEqual([0, 2, 3, 4]);
    expect(rows.map((row) => row.events)).toEqual([[first, member], undefined, [task], [tomorrow, tomorrow]]);
    expect(rows[1].message).toBe(chat);
  });

  it("keeps compactions, interactive activities and thread placeholders outside groups", () => {
    const task = event("task_feedback");
    const operation = { id: "op", running: true, targets: [] };
    const compaction = { ...event("context_compaction"), metadata: { context_compaction: operation } };
    const question = {
      ...event("agent_activity"),
      content: JSON.stringify({
        type: CSGCLAW_AGENT_ACTIVITY_TYPE,
        content: { msgtype: AgentActivityMsgTypes.question },
      }),
    };
    const placeholder = event("placeholder");
    const rows = buildConversationRows(
      [task, compaction, task, question, task, placeholder, task],
      new Set([placeholder]),
    );
    expect(rows.map((row) => row.events?.length)).toEqual([1, undefined, 1, undefined, 1, undefined, 1]);
    expect(rows[1].compaction).toBe(operation);
  });

  it("groups legacy notices without timestamps alongside unfamiliar system events", () => {
    const legacy = { content: "Manager invited Dev to join the room." };
    const messages = [legacy, { kind: "event", content: "Updated", event: { key: "future_event" } }];
    expect(buildConversationRows(messages)[0].events).toEqual(messages);
  });

  it("groups consecutive updates and comment links in their original order", () => {
    const update = event("scion_issue_changed", "#2");
    const comment = { ...event("scion_issue_commented", "#2"), metadata: { scion_comment_id: "8" } };
    const reply = { ...event("scion_review_commented", "#2"), metadata: { scion_comment_id: "9" } };
    const mention = { ...event("scion_issue_mentioned", "#7"), id: "scion-comment-7-12-user-dev" };
    const messages = [update, comment, reply, mention, event("scion_review_mentioned", "#2")];
    expect(buildConversationRows(messages)).toEqual([{ message: update, index: 0, events: messages }]);
  });

  it("groups different issues, actors and event keys without consulting their contents", () => {
    const mixed = [
      event("scion_issue_changed", "#1"),
      { ...event("scion_issue_mentioned", "#2"), sender_id: "manager" },
      event("task_assigned"),
      event("agent_restored"),
      event("room_members_removed"),
      event("new_event"),
    ];
    expect(buildConversationRows(mixed)).toMatchObject([{ events: mixed }]);
  });

  it("counts by source in first-seen order, including unknown and unstructured notices", () => {
    const counts = countEventSources([
      event("scion_issue_changed", "#1"),
      event("task_assigned"),
      event("scion_review_created", "#2"),
      event("new_event"),
      event("task_feedback"),
      { kind: "event", content: "Scion" },
      event("room_members_added"),
      event("agent_archived"),
    ]);
    expect(counts).toEqual([
      ["scion", 2],
      ["task", 2],
      ["other", 2],
      ["room", 1],
      ["agent", 1],
    ]);
  });
});
