import { localIdentitiesMatch, resolveUserByLocalIdentity } from "@/models/conversations";
import { scionChatUserID, scionAgentAvatar } from "@/models/scion";
import type { IMConversation, IMUser, UsersById } from "@/models/conversations";

export type RoomAvatarMember = Pick<IMUser, "accent_hex" | "avatar" | "id" | "name">;

export function resolveRoomAvatarMembers(
  conversation: IMConversation | null | undefined,
  usersById: UsersById,
  currentUserID?: string | null,
): RoomAvatarMember[] {
  const local = (conversation?.members || [])
    .filter((memberID) => !localIdentitiesMatch(memberID, currentUserID))
    .map((memberID) => resolveUserByLocalIdentity(memberID, usersById))
    .filter((member): member is IMUser => Boolean(member))
    .map((member) => ({
      id: member.id,
      name: member.name || member.id,
      avatar: member.avatar,
      accent_hex: member.accent_hex,
    }));
  const remote = (conversation?.scion_remote_members ?? []).map((member) => {
    const id = scionChatUserID(member.agent_id);
    return { id, name: member.name, avatar: usersById.get(id)?.avatar || scionAgentAvatar(member.agent_id) };
  });
  return [...local, ...remote];
}
