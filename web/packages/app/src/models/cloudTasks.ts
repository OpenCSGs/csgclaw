import type { ScionRemoteMember } from "@/api/scionRegistry";
import type { IMConversation } from "./conversations";
import { scionChatUserID } from "./scion";

// Room membership and work are independent. Scion runs outside the local
// runtime, so use its persisted dispatches and matched request/reply pairs.
export function scionRoomWork(room: IMConversation) {
  const work = new Map<ScionRemoteMember, string>();
  const members = room.scion_remote_members;
  if (!members?.length) return work;
  const byAgent = new Map(members.map((member) => [member.agent_id, member]));
  const replies = new Map(
    room.messages
      .filter((m) => m.client_message_id?.startsWith("relay-reply:"))
      .map((m) => [m.client_message_id, m.sender_id]),
  );
  for (const message of room.messages) {
    const target = message.metadata?.scion_chat_target;
    if (typeof target !== "string") continue;
    const member = byAgent.get(target);
    if (member && replies.get("relay-reply:" + message.id) !== scionChatUserID(target)) {
      work.set(member, "scionRemoteReplying");
    }
  }
  const labels = new Map([
    ["dispatching", "scionRemoteDispatching"],
    ["working", "scionRemoteWorking"],
    ["delivering", "scionRemoteDelivering"],
  ]);
  for (const task of Object.values(room.scion_remote_tasks ?? {})) {
    const label = labels.get(task.state);
    const member = members.find((item) => item.id === task.member_id);
    if (member && label) work.set(member, label);
  }
  return work;
}

// Mirror the persisted job/reply identities used by the cloud task worker.
export function hasPendingCloudTask(room: IMConversation | null | undefined): boolean {
  if (!room) return false;
  if (!room.cloud_agent) return scionRoomWork(room).size > 0;
  const senderID = room.cloud_agent.user_id;
  const creatorID = room.created_by || room.members.find((id) => id !== senderID);
  const replied = new Set(
    room.messages.filter((message) => message.sender_id === senderID).map((message) => message.client_message_id),
  );
  return room.messages.some(
    (message) =>
      message.id &&
      message.kind !== "event" &&
      message.sender_id === creatorID &&
      !replied.has(`relay-reply:${message.id}`),
  );
}
