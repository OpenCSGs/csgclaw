import { useState } from "react";
import { type ScionIssue } from "@/api/scionRooms";
import { type useChatTools } from "@/components/business/ChatSidePanel";
import type { ConversationPaneProps } from "@/components/business/ConversationPane";
import type { IssueNavigation, ScionActions, Target } from "@/components/business/ScionContext";
import { isImageAttachment } from "@/models/attachments";
import { roomType, RoomTypes } from "@/models/conversations";
import { scionMentionableAgents, scionURL } from "@/models/scion";
import { roomReference, parseRoomLink } from "@/models/scionRoomReference";
import { ScionIssueDetail } from "../RoomTaskPanel";
import { RoomAttachments } from "./RoomAttachments";

type Props = Pick<ConversationPaneProps, "conversation" | "currentUserID" | "usersById" | "t" | "draftSegments"> & {
  tools: ReturnType<typeof useChatTools>;
  disabled: boolean;
  closeSettings?: () => void;
};
type Selection = {
  room: string;
  issue: Pick<ScionIssue, "title" | "number">;
  trigger: HTMLElement;
  fromList?: boolean;
};
export function useRoomCollaboration({
  conversation: room,
  currentUserID,
  usersById,
  t,
  tools,
  draftSegments,
  disabled,
  closeSettings,
}: Props): ScionActions | null {
  const [selection, setSelection] = useState<Selection>();
  const [navigation, setIssueNavigation] = useState<IssueNavigation>();
  const [file, setFile] = useState<{ room: string; path: string; revision: string }>();
  const repository = room.scion_repository;
  if (!repository || room.is_direct || roomType(room) !== RoomTypes.scion) return null;
  const key = room.id + "\n" + repository;
  const active = selection?.room === key ? selection : undefined;
  const { openTab } = tools.controller;
  function openIssue(issue: Selection["issue"], trigger: HTMLElement, fromList = false) {
    closeSettings?.();
    setSelection({ room: key, issue, trigger, fromList });
  }
  function showFiles(target?: { path: string; revision: string }) {
    closeSettings?.();
    setFile({ room: key, path: "", revision: "", ...target });
    openTab({ id: "files", kind: "files" });
  }
  const selected = (target: Target) => {
    const ref = roomReference(repository, target);
    return draftSegments.some(
      (d) =>
        d.type === "scion-reference" &&
        d.repository === repository &&
        d.objectType === ref.objectType &&
        d.objectID === ref.objectID &&
        d.revision === ref.revision,
    );
  };
  return {
    disabled,
    selected,
    openIssue,
    listIssueNumber: active?.fromList ? active.issue.number : undefined,
    setIssueNavigation,
    cite(target) {
      if (!disabled && !selected(target)) tools.insertReference([roomReference(repository, target)], true);
    },
    fileLink: file?.room === key ? file : undefined,
    followLink(event) {
      if (
        event.defaultPrevented ||
        event.button !== 0 ||
        event.ctrlKey ||
        event.metaKey ||
        event.shiftKey ||
        event.altKey
      )
        return;
      const link =
        event.target instanceof Element ? event.target.closest<HTMLAnchorElement>("a.message-scion-reference") : null;
      if (!link) return;
      const target = parseRoomLink(repository, link.href);
      if (!target) return;
      event.preventDefault();
      event.stopPropagation();
      if (target.number !== undefined) openIssue({ number: target.number, title: link.innerText }, link);
      else showFiles(target);
    },
    detail: active && (
      <ScionIssueDetail
        key={active.issue.number}
        room={room.id}
        repository={repository}
        issue={active.issue}
        navigation={active.fromList && navigation?.number === active.issue.number ? navigation : undefined}
        onNavigate={active.fromList ? (issue) => setSelection({ ...active, issue }) : undefined}
        trigger={active.trigger}
        remoteMembers={room.scion_remote_members}
        flow={room.flow}
        agents={scionMentionableAgents(room, usersById, currentUserID)}
        canComment={!room.archived}
        url={scionURL(repository)}
        t={t}
        onClose={() => setSelection(undefined)}
      />
    ),
    receipt(message) {
      const files = message.attachments;
      if (!message.id || !files?.length || room.archived) return null;
      const images = files.filter(isImageAttachment);
      const own = message.sender_id === currentUserID;
      if (!own && !images.length) return null;
      return (
        <RoomAttachments
          key={message.id}
          room={room.id}
          repository={repository}
          message={message.id}
          images={images}
          canSubmit={own}
          branch={room.scion_branch}
          disabled={disabled}
          draft={draftSegments}
          t={t}
          onShowFiles={() => showFiles()}
          onCite={(a) =>
            tools.insertReference(
              [
                {
                  type: "file",
                  text: "@" + a.name,
                  reference: { source: "attachment", attachment_id: a.id, label: a.name, name: a.name },
                },
              ],
              true,
            )
          }
        />
      );
    },
  };
}
