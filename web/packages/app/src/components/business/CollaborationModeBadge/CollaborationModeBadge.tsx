import { BookMarked, ListTodo, MessagesSquare } from "lucide-react";
import { StatusBadge } from "@/components/ui";
import {
  RoomTypes,
  isDirectConversation,
  roomType,
  type IMConversation,
  type TranslateFn,
} from "@/models/conversations";
import styles from "./CollaborationModeBadge.module.css";

const modes = {
  scion: { label: "scionMode", shortLabel: "scionModeTag", icon: BookMarked },
  [RoomTypes.autonomous]: {
    label: "autonomousCollaboration",
    shortLabel: "autonomousCollaborationTag",
    icon: MessagesSquare,
  },
  [RoomTypes.onDemand]: {
    label: "onDemandCollaboration",
    shortLabel: "onDemandCollaborationTag",
    icon: ListTodo,
  },
} as const;

export function CollaborationModeBadge({
  conversation,
  compact = false,
  t,
}: {
  conversation: IMConversation;
  compact?: boolean;
  t: TranslateFn;
}) {
  const type = conversation.scion_repository ? "scion" : roomType(conversation);
  if (conversation.cloud_agent || type === RoomTypes.free || (type !== "scion" && isDirectConversation(conversation)))
    return null;

  const { label, shortLabel, icon: Icon } = modes[type];
  const flowLabel = conversation.flow ? t(conversation.flow.kind === "pyramid" ? "flowPyramid" : "flowLinear") : "";
  const flowShort = conversation.flow
    ? t(conversation.flow.kind === "pyramid" ? "flowPyramidShort" : "flowLinearShort")
    : "";
  const tooltip = flowLabel ? `${t(label)} · ${flowLabel}` : t(label);
  const remoteCount = conversation.scion_remote_members?.length ?? 0;
  return (
    <>
      <span className={styles.badge} data-mode={type} data-compact={compact || undefined} title={tooltip}>
        {!compact ? <Icon size={12} aria-hidden="true" /> : null}
        <span>{!compact && flowShort ? `Scion · ${flowShort}` : t(compact ? shortLabel : label)}</span>
        {!compact && type === RoomTypes.autonomous ? (
          <>
            {" "}
            <StatusBadge kind="compact">{t("collaborationExperimental")}</StatusBadge>
          </>
        ) : null}
      </span>
      {!compact && remoteCount > 0 && (
        <span className={styles.badge} data-remote-members>
          {t("scionRemoteGroup", { count: remoteCount })}
        </span>
      )}
    </>
  );
}
