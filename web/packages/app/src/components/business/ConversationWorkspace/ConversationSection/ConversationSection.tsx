import avatarLayoutStyles from "@/components/business/AgentAvatar/AvatarLayout.module.css";
import messageLayoutStyles from "@/components/business/ConversationPane/MessageLayout.module.css";
import {
  formatConversationPreview,
  formatSidebarTime,
  isDirectConversation,
  resolveConversationUser,
} from "@/models/conversations";
import { MessagePreviewText } from "@/components/business/MessageContent";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { avatarFallbackText } from "@/shared/avatar";
import { RoomAvatar, resolveRoomAvatarMembers } from "@/components/business/RoomAvatar";
import { IconButton, Tooltip } from "@/components/ui";
import { TrashIcon } from "@/components/business/Icons";
import type { IMConversation, LocaleCode, TranslateFn, UsersById } from "@/models/conversations";
import { conversationPendingQuestionCount } from "@/models/agentActivity";
import { classNames } from "@/shared/lib/classNames";
import styles from "./ConversationSection.module.css";

export function ConversationSection({
  title,
  items,
  activeConversationId,
  currentUserID,
  usersById,
  locale,
  t,
  onSelect,
  onDelete,
}: {
  activeConversationId: string;
  currentUserID: string;
  items: IMConversation[];
  locale: LocaleCode;
  onDelete: (id: string) => void | Promise<void>;
  onSelect: (id: string) => void;
  t: TranslateFn;
  title: string;
  usersById: UsersById;
}) {
  if (!items.length) {
    return null;
  }

  return (
    <section className="conversation-section" aria-label={title}>
      {items.map((conversation) => {
        const lastMessage = conversation.messages[conversation.messages.length - 1];
        const displayUser = isDirectConversation(conversation)
          ? resolveConversationUser(conversation, currentUserID, usersById)
          : null;
        const roomAvatarMembers = resolveRoomAvatarMembers(conversation, usersById, currentUserID);
        const questionCount = conversationPendingQuestionCount(conversation);
        return (
          <div
            key={conversation.id}
            className={classNames(
              `conversation-item ${styles["conversation-item"]}`,
              styles.item,
              conversation.id === activeConversationId && "active",
            )}
          >
            <button
              className={`conversation-item-main ${styles["conversation-item-main"]}`}
              onClick={() => onSelect(conversation.id)}
            >
              {displayUser ? (
                <div className={`avatar ${avatarLayoutStyles["avatar"]}`} aria-hidden="true">
                  <AgentAvatarContent
                    avatar={displayUser.avatar}
                    fallback={avatarFallbackText(displayUser.avatar, displayUser.name, displayUser.id)}
                  />
                </div>
              ) : (
                <RoomAvatar
                  members={roomAvatarMembers}
                  count={conversation.members.length + (conversation.scion_remote_members?.length ?? 0)}
                  size={48}
                />
              )}
              <div className={`conversation-main ${styles["conversation-main"]}`}>
                <div className={`conversation-head ${styles["conversation-head"]}`}>
                  <div className={`conversation-name ${styles["conversation-name"]} truncate`}>
                    {displayUser?.display_name || conversation.title}
                  </div>
                  {questionCount > 0 ? (
                    <span
                      className={`pending-question-badge ${styles["pending-question-badge"]}`}
                      aria-label={t("questionPendingCount", { count: questionCount })}
                    >
                      ? {questionCount}
                    </span>
                  ) : null}
                  <div className="section-label text-[11px] uppercase text-[var(--muted)]">
                    {formatSidebarTime(lastMessage?.created_at, locale, t)}
                  </div>
                </div>
                <div className={`conversation-preview ${messageLayoutStyles["conversation-preview"]} truncate`}>
                  <MessagePreviewText
                    content={formatConversationPreview(lastMessage, conversation, currentUserID, usersById, locale, t)}
                  />
                </div>
              </div>
            </button>
            <Tooltip content={`${t("deleteRoom")} ${conversation.title}`}>
              <IconButton
                variant="outlineDanger"
                size="sm"
                className={classNames(
                  styles.deleteButton,
                  `conversation-delete-button ${styles["conversation-delete-button"]}`,
                )}
                label={`${t("deleteRoom")} ${conversation.title}`}
                icon={<TrashIcon />}
                markClassName={`conversation-delete-icon ${styles["conversation-delete-icon"]}`}
                onClick={(event) => {
                  event.stopPropagation();
                  onDelete(conversation.id);
                }}
              />
            </Tooltip>
          </div>
        );
      })}
    </section>
  );
}
