import { describe, expect, it } from "vitest";
import { hasPendingCloudTask, scionRoomWork } from "@/models/cloudTasks";
import type { IMConversation } from "@/models/conversations";
const room: IMConversation = {
  id: "task",
  created_by: "user-admin",
  members: ["user-admin", "user-cloud"],
  cloud_agent: { agent_id: "agt", connection_id: "conn", user_id: "user-cloud" },
  messages: [
    { id: "event", kind: "event", sender_id: "user-admin", content: "created" },
    { id: "job", sender_id: "user-admin", content: "work" },
  ],
};
describe("cloud task working state", () => {
  it("retains pending state across reload without a runtime work lease", () =>
    expect(hasPendingCloudTask(room)).toBe(true));
  it("releases only messages with matching cloud replies", () => {
    const reply = { id: "reply", sender_id: "user-cloud", content: "done", client_message_id: "relay-reply:job" };
    expect(hasPendingCloudTask({ ...room, messages: [...room.messages, reply] })).toBe(false);
    expect(
      hasPendingCloudTask({
        ...room,
        messages: [...room.messages, reply, { id: "next", sender_id: "user-admin", content: "more" }],
      }),
    ).toBe(true);
  });
  it("tracks only current Scion members and matches each request to its own reply", () => {
    const member = { id: "scion_remote:dev", agent_id: "dev", name: "Dev", created_by: "bob" };
    const group: IMConversation = {
      ...room,
      cloud_agent: undefined,
      scion_remote_members: [member],
      messages: [
        { id: "first", content: "one", metadata: { scion_chat_target: "dev" } },
        { id: "second", content: "two", metadata: { scion_chat_target: "dev" } },
        { id: "reply", sender_id: "user-scion-dev", client_message_id: "relay-reply:first", content: "done" },
        { id: "other", sender_id: "user-scion-qa", client_message_id: "relay-reply:second", content: "other" },
      ],
    };
    expect(scionRoomWork(group).get(member)).toBe("scionRemoteReplying");
    expect(hasPendingCloudTask(group)).toBe(true);
    expect(hasPendingCloudTask({ ...group, scion_remote_members: [] })).toBe(false);
    const task = { member_id: member.id, revision: "rev", state: "delivering" };
    expect(scionRoomWork({ ...group, scion_remote_tasks: { 1: task } }).get(member)).toBe("scionRemoteDelivering");
    expect(
      hasPendingCloudTask({ ...group, messages: [], scion_remote_tasks: { 1: { ...task, state: "review" } } }),
    ).toBe(false);
  });
  it("ignores local rooms and cloud room creation events", () => {
    expect(hasPendingCloudTask({ ...room, cloud_agent: undefined })).toBe(false);
    expect(hasPendingCloudTask({ ...room, messages: room.messages.slice(0, 1) })).toBe(false);
  });
});
