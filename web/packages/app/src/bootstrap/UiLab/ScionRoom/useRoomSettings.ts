import { useMemo, useRef, useState } from "react";
import type { IMUser, IMConversation, TranslateFn } from "@/models/conversations";
import type { RoomMembersPanelProps } from "@/components/business/RoomMembersPanel";
import { room, users, params } from "./data";

const readOnly = params.get("case") === "readonly";
const directory: IMUser[] = [
  ...users,
  { id: "budget", name: "预算分析师", role: "agent", avatar: "avatar/3D-1.png" },
  { id: "receipts", name: "票据核验助手", role: "agent", avatar: "avatar/3D-3.png" },
  { id: "audit", name: "审计助手", role: "agent", avatar: "avatar/3D-5.png" },
  { id: "ledger", name: "往来账核对助手", role: "agent", avatar: "avatar/3D-7.png" },
  { id: "report", name: "报表助手", role: "agent", avatar: "avatar/3D-8.png" },
  { id: "scion-finance", name: "Scion", role: "notifier", participants: [{ id: "finance", type: "notification" }] },
  { id: "gitlab-finance", name: "GitLab", role: "notifier", participants: [{ id: "gitlab", type: "notification" }] },
];
const pause = () => new Promise((resolve) => setTimeout(resolve, 350));

// UI Lab only. The preview never sends invitations or persists room changes.
export function useRoomSettings(t: TranslateFn, close: () => void) {
  const [settings, setSettings] = useState<IMConversation>(() =>
    readOnly
      ? room
      : {
          ...room,
          members: [...room.members, "scion-finance"],
          collaboration_guide:
            "按部门核对预算与实际支出，金额统一以万元为单位。\n发现差异时，在对应议题中附上凭证编号和复核结论。",
          coordinator_default_instructions: "先核对任务范围，再分配给对应的成员。交接前在议题中记录进展和待确认事项。",
        },
  );
  const [selection, setSelection] = useState<string[]>([]);
  const [pending, setPending] = useState(false);
  const [busyID, setBusyID] = useState("");
  const failOnce = useRef(params.get("case") === "guide-error");
  const members = useMemo(() => directory.filter((user) => settings.members.includes(user.id)), [settings.members]);
  const usersById = useMemo(() => new Map(members.map((user) => [user.id, user])), [members]);
  function update(patch: Partial<IMConversation>) {
    setSettings((prev) => ({ ...prev, ...patch }));
  }
  const taskEntry = readOnly
    ? undefined
    : {
        isWorking: () => false,
        patch: async (_id: string, patch: Partial<IMConversation>) => {
          await pause();
          if (failOnce.current && "collaboration_guide" in patch) {
            failOnce.current = false;
            throw new Error("Simulated guide save failure");
          }
          update(patch);
        },
      };
  async function changeMember(id: string, add: boolean) {
    setBusyID(id);
    await pause();
    update({ members: add ? [...settings.members, id] : settings.members.filter((member) => member !== id) });
    setBusyID("");
  }
  const panel: RoomMembersPanelProps = {
    currentUserID: "sean",
    t,
    members,
    candidates: readOnly ? [] : directory.filter((user) => !usersById.has(user.id)),
    inviteUserIDs: selection,
    inviteBusy: pending,
    memberActionBusyID: busyID,
    onInviteUserIDsChange: setSelection,
    onInvite: async () => {
      setPending(true);
      await pause();
      update({ members: [...settings.members, ...selection] });
      setPending(false);
      setSelection([]);
      close();
    },
    onRemoveMember: readOnly ? undefined : (id) => changeMember(id, false),
    onExternalMembershipChange: changeMember,
    onClose: close,
  };
  return { panel, settings, usersById, taskEntry };
}
