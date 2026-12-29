import {
  agentProfileConfig,
  agentModelID,
  formatProviderLabel,
  hasConnectedAgentChannel,
  isAgentIncomplete,
  isAgentAvailable,
  isAgentRestartNeeded,
  isAgentUpgradeNeeded,
  notificationBotMetaLabel,
} from "@/models/agents";
import { providerNameForProviderID } from "@/models/modelProviders";
import {
  formatConversationPreview,
  formatMessagePreviewText,
  formatThreadReplyCount,
  formatSidebarTime,
  hasConnectedHumanChannel,
  isDirectConversation,
  isOnDemandConversation,
  resolveAgentForUser,
  resolveConversationUser,
  roomType,
  RoomTypes,
  usesUnreadNotifications,
} from "@/models/conversations";
import { MessagePreviewText } from "@/components/business/MessageContent";
import { ChevronIcon, ComputerIcon, RoomPlusIcon, RoomsIcon } from "@/components/business/Icons";
import { IconButton, Tooltip } from "@/components/ui";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { avatarFallbackText } from "@/shared/avatar";
import { localizeRole } from "@/shared/i18n";
import { RoomAvatar, resolveRoomAvatarMembers } from "@/components/business/RoomAvatar";
import { classNames } from "@/shared/lib/classNames";
import { skillReadErrorMessage } from "@/models/skillLibrary";
import { useAgentSkillHealth } from "@/hooks/workspace/useAgentSkillHealth";
import {
  conversationPendingQuestionCount,
  isAutonomousCoordinationNotice,
  threadPendingQuestionCount,
} from "@/models/agentActivity";
import styles from "./WorkspaceRows.module.css";
import type { DragEvent, ReactNode } from "react";
import type { AgentLike } from "@/models/agents";
import type {
  IMConversation,
  IMMessage,
  IMUser,
  LocaleCode,
  ThreadView,
  TranslateFn,
  UsersById,
} from "@/models/conversations";

export type WorkspaceGroupProps = {
  addIcon?: ReactNode;
  addLabel?: string;
  children: ReactNode;
  collapsed: boolean;
  count: number;
  dragOver?: boolean;
  dragging?: boolean;
  id: string;
  onAdd?: () => void;
  onDragEnd?: (event: DragEvent<HTMLElement>) => void;
  onDragLeave?: (event: DragEvent<HTMLElement>) => void;
  onDragOver?: (event: DragEvent<HTMLElement>) => void;
  onDragStart?: (event: DragEvent<HTMLElement>) => void;
  onDrop?: (event: DragEvent<HTMLElement>) => void;
  onToggle: () => void;
  presentation?: "group" | "flat";
  title: string;
};

function WorkspaceAddAction({ icon, label, onAdd }: { icon: ReactNode; label: string; onAdd: () => void }) {
  return (
    <IconButton
      icon={icon}
      iconSize={15}
      markClassName="icon-button-mark"
      variant="ghost"
      size="sm"
      className={styles.addButton}
      draggable={false}
      label={label}
      onDragStart={(event) => event.stopPropagation()}
      onClick={(event) => {
        event.preventDefault();
        event.stopPropagation();
        onAdd();
      }}
    />
  );
}

export function WorkspaceGroup({
  id,
  title,
  count,
  collapsed,
  dragging = false,
  dragOver = false,
  onToggle,
  onAdd,
  addIcon,
  addLabel,
  onDragEnd,
  onDragLeave,
  onDragOver,
  onDragStart,
  onDrop,
  presentation = "group",
  children,
}: WorkspaceGroupProps) {
  const itemsID = `workspace-group-items-${id || String(title).toLowerCase().replace(/\s+/g, "-")}`;
  const draggable = Boolean(onDragStart);
  const flat = presentation === "flat";
  const itemsCollapsed = flat ? false : collapsed;
  return (
    <section
      className={classNames(
        styles.group,
        flat && styles.flat,
        itemsCollapsed && styles.collapsed,
        draggable && !flat && styles.sortable,
        dragging && styles.dragging,
        dragOver && styles.dragOver,
      )}
      data-workspace-section={id}
      onDragLeave={onDragLeave}
      onDragOver={onDragOver}
      onDrop={onDrop}
    >
      {flat ? null : (
        <div className={styles.groupHead} draggable={draggable} onDragEnd={onDragEnd} onDragStart={onDragStart}>
          <button
            className={styles.groupToggle}
            type="button"
            aria-expanded={!itemsCollapsed}
            aria-controls={itemsID}
            onClick={onToggle}
          >
            <span className={styles.groupArrow} aria-hidden="true">
              <ChevronIcon />
            </span>
            <span className={styles.groupTitle}>
              <span>{title}</span>
              <small className={styles.countBadge}>{count}</small>
            </span>
          </button>
          <div className={styles.groupActions} data-tooltip={onAdd ? addLabel || title : undefined}>
            {onAdd ? (
              <WorkspaceAddAction icon={addIcon || <RoomPlusIcon />} label={addLabel || title} onAdd={onAdd} />
            ) : null}
          </div>
        </div>
      )}
      {itemsCollapsed ? null : (
        <div id={itemsID} className={styles.groupItems}>
          {children}
        </div>
      )}
    </section>
  );
}

export type WorkspaceComputerRowProps = {
  active: boolean;
  onSelect: () => void;
  subtitle: string;
  title: string;
};

export function WorkspaceComputerRow({ title, active, subtitle, onSelect }: WorkspaceComputerRowProps) {
  return (
    <button className={classNames(styles.row, styles.computerRow, active && styles.active)} onClick={onSelect}>
      <span className={styles.icon}>
        <ComputerIcon />
      </span>
      <span className={styles.main}>
        <span className={classNames(styles.title, "truncate")}>{title}</span>
        <span className={classNames(styles.meta, "truncate")}>{subtitle}</span>
      </span>
      <span className={classNames(styles.statusDot, styles.online)} aria-hidden="true"></span>
    </button>
  );
}

export type WorkspaceHumanRowProps = {
  active: boolean;
  onPreview?: (user: IMUser, anchor: HTMLElement) => void;
  onSelect: (user: IMUser) => void;
  t: TranslateFn;
  user: IMUser;
};

export function WorkspaceHumanRow({ user, active, t, onPreview, onSelect }: WorkspaceHumanRowProps) {
  const displayName = user.name || user.id;
  const role = localizeRole(user.role || "admin", t);
  const feishuConnected = hasConnectedHumanChannel(user, "feishu");

  return (
    <button className={classNames(styles.row, styles.humanRow, active && styles.active)} onClick={() => onSelect(user)}>
      <span
        className={classNames(styles.icon, styles.avatarIcon, styles.clickableIcon)}
        role="button"
        tabIndex={0}
        aria-label={`${t("profilePreview")} ${displayName}`}
        onClick={(event) => {
          event.stopPropagation();
          onPreview?.(user, event.currentTarget);
        }}
        onKeyDown={(event) => {
          if (event.key === "Enter" || event.key === " ") {
            event.preventDefault();
            event.stopPropagation();
            onPreview?.(user, event.currentTarget);
          }
        }}
      >
        <AgentAvatarContent avatar={user.avatar} fallback={avatarFallbackText(user.avatar, displayName, user.id)} />
      </span>
      <span className={styles.main}>
        <span className={classNames(styles.title, "truncate")}>{displayName}</span>
        <span className={classNames(styles.meta, "truncate")}>
          {user.id} · {role}
        </span>
      </span>
      <span className={styles.badges}>
        {feishuConnected ? (
          <Tooltip content={t("feishuConnected")}>
            <span
              className={classNames(styles.channelBadge, styles.feishuChannelBadge)}
              aria-label={t("feishuConnected")}
            >
              <img src="icons/feishu.png" alt="" />
            </span>
          </Tooltip>
        ) : null}
      </span>
    </button>
  );
}

export type WorkspaceAgentRowProps = {
  active: boolean;
  item: AgentLike;
  notification?: boolean;
  onSelect: (item: AgentLike) => void;
  t: TranslateFn;
};

export function WorkspaceAgentRow({ item, active, t, onSelect, notification = false }: WorkspaceAgentRowProps) {
  // Rows are the only place the batch skill-health snapshot is shown, so the
  // request starts when a badge can appear. The hook's module cache keeps one
  // in-flight request no matter how many rows mount together.
  const skillErrors = useAgentSkillHealth().get(item.id || "") ?? [];
  const incomplete = isAgentIncomplete(item);
  const restartNeeded = isAgentRestartNeeded(item);
  const upgradeNeeded = isAgentUpgradeNeeded(item);
  const running = isAgentAvailable(item);
  const feishuConnected = hasConnectedAgentChannel(item, "feishu");
  const profile = agentProfileConfig(item);
  const provider = item.provider || profile?.provider || providerNameForProviderID(profile?.model_provider_id || "");
  const meta = notification
    ? notificationBotMetaLabel(item, t)
    : `${formatProviderLabel(provider)} · ${agentModelID(item)}`;
  return (
    <button
      className={classNames(styles.row, styles.agentRow, active && styles.active, incomplete && styles.warn)}
      onClick={() => onSelect(item)}
    >
      <span className={styles.icon} aria-hidden="true">
        <AgentAvatarContent avatar={item.avatar} fallback={avatarFallbackText(item.avatar, item.name, item.id)} />
      </span>
      <span className={styles.main}>
        <span className={styles.titleLine}>
          <span className={classNames(styles.title, "truncate")}>{item.name}</span>
          <span className={classNames(styles.statusDot, running && styles.online)} aria-hidden="true"></span>
        </span>
        <span className={classNames(styles.meta, "truncate")}>{meta}</span>
      </span>
      <span className={styles.badges}>
        {feishuConnected ? (
          <Tooltip content={t("feishuConnected")}>
            <span
              className={classNames(styles.channelBadge, styles.feishuChannelBadge)}
              aria-label={t("feishuConnected")}
            >
              <img src="icons/feishu.png" alt="" />
            </span>
          </Tooltip>
        ) : null}
        {incomplete ? (
          <span className={classNames(styles.miniBadge, styles.miniBadgeWarn)}>{t("profileIncompleteBadge")}</span>
        ) : null}
        {upgradeNeeded ? (
          <span className={classNames(styles.miniBadge, styles.miniBadgeWarn)}>{t("profileUpgradeRequired")}</span>
        ) : null}
        {restartNeeded ? (
          <span className={classNames(styles.miniBadge, styles.miniBadgeWarn)}>{t("profileRestartRequired")}</span>
        ) : null}
        {skillErrors.length ? (
          <Tooltip
            content={skillErrors.map((skill) => `${skill.name} · ${skillReadErrorMessage(skill.error, t)}`).join("\n")}
          >
            <span className={classNames(styles.miniBadge, styles.miniBadgeWarn)}>
              {t("agentSkillErrorsBadge")} {skillErrors.length}
            </span>
          </Tooltip>
        ) : null}
      </span>
    </button>
  );
}

export function WorkspaceConversationRow({
  agents = [],
  conversation,
  active,
  currentUserID,
  usersById,
  locale,
  t,
  onSelect,
}: {
  active: boolean;
  agents?: AgentLike[];
  conversation: IMConversation;
  currentUserID: string;
  locale: LocaleCode;
  onSelect: (id: string) => void;
  t: TranslateFn;
  usersById: UsersById;
}) {
  const isDirect = isDirectConversation(conversation);
  const onDemand = !isDirect && isOnDemandConversation(conversation);
  const messages = usesUnreadNotifications(conversation)
    ? conversation.messages.filter((message) => !isAutonomousCoordinationNotice(message))
    : conversation.messages;
  const lastMessage = messages.at(-1);
  const displayUser = isDirect ? resolveConversationUser(conversation, currentUserID, usersById) : null;
  const directAgent = isDirect && displayUser ? resolveAgentForUser(agents, displayUser) : null;
  const directAgentRunning = isAgentAvailable(directAgent);
  const directAvatar = displayUser?.avatar || directAgent?.avatar || "";
  const directAvatarFallback = directAgent
    ? avatarFallbackText(displayUser?.avatar || directAgent.avatar, directAgent.name, directAgent.id)
    : avatarFallbackText(displayUser?.avatar, displayUser?.name, displayUser?.id);
  const title = isDirect && displayUser ? displayUser.display_name || displayUser.name : conversation.title;
  const roomAvatarMembers = resolveRoomAvatarMembers(conversation, usersById, currentUserID);
  const questionCount = conversationPendingQuestionCount(conversation);
  const preview = isDirect
    ? ""
    : formatConversationPreview(lastMessage, conversation, currentUserID, usersById, locale, t);
  return (
    <button
      className={classNames(
        styles.row,
        styles.conversationRow,
        isDirect && styles.directConversationRow,
        active && styles.active,
      )}
      onClick={() => onSelect(conversation.id)}
    >
      <span className={classNames(styles.icon, isDirect && styles.avatarIcon)} aria-hidden="true">
        {isDirect && displayUser ? (
          <AgentAvatarContent avatar={directAvatar} fallback={directAvatarFallback} />
        ) : (
          <RoomAvatar
            members={roomAvatarMembers}
            count={conversation.members.length + (conversation.scion_remote_members?.length ?? 0)}
          />
        )}
      </span>
      <span className={styles.main}>
        <span className={styles.titleLine}>
          <span className={classNames(styles.title, "truncate")}>{title}</span>
          {questionCount > 0 ? (
            <span
              className={styles.pendingQuestionBadge}
              aria-label={t("questionPendingCount", { count: questionCount })}
            >
              ? {questionCount}
            </span>
          ) : null}
          {directAgent ? (
            <span
              className={classNames(styles.statusDot, directAgentRunning && styles.online)}
              aria-hidden="true"
            ></span>
          ) : null}
        </span>
        {isDirect ? null : (
          <span className={classNames(styles.meta, "truncate")}>
            <MessagePreviewText content={preview} />
          </span>
        )}
      </span>
      <span className={styles.conversationTail}>
        {isDirect && !conversation.scion_repository ? null : (
          <span className={classNames(styles.roomModeBadge, onDemand && styles.roomModeBadgeOnDemand)}>
            {t(
              conversation.scion_repository || roomType(conversation) === RoomTypes.scion
                ? "scionMode"
                : roomType(conversation) === RoomTypes.autonomous
                  ? "autonomousCollaboration"
                  : onDemand
                    ? "onDemandCollaborationTag"
                    : "freeCollaborationTag",
            )}
          </span>
        )}
        <span className={styles.time}>{formatSidebarTime(lastMessage?.created_at, locale, t)}</span>
      </span>
    </button>
  );
}

export type WorkspaceThreadRowProps = {
  active: boolean;
  conversation: IMConversation;
  locale: LocaleCode;
  onSelect: (conversationID: string, message: IMMessage) => void | Promise<void>;
  t: TranslateFn;
  thread: ThreadView;
};

export function WorkspaceThreadRow({ conversation, thread, active, locale, t, onSelect }: WorkspaceThreadRowProps) {
  const root = thread?.root;
  const rootID = thread?.summary?.root_id || root?.id;
  if (!root || !rootID) {
    return null;
  }
  const latestReply = thread?.summary?.latest_reply;
  const title = formatMessagePreviewText(thread?.summary?.context_summary?.root_excerpt || root.content);
  const latestReplyText = latestReply ? formatMessagePreviewText(latestReply.content) : "";
  const meta = latestReply ? null : formatThreadReplyCount(thread?.summary?.reply_count, t);
  const updatedAt = latestReply?.created_at || root.created_at;
  const questionCount = threadPendingQuestionCount(thread);

  return (
    <Tooltip content={title}>
      <button
        className={classNames(styles.row, styles.threadRow, active && styles.active)}
        onClick={() => onSelect(conversation.id, root)}
      >
        <span className={styles.icon}>
          <RoomsIcon />
        </span>
        <span className={styles.main}>
          <Tooltip content={title}>
            <span className={classNames(styles.title, "truncate")}>
              <MessagePreviewText content={title} />
            </span>
          </Tooltip>
          {questionCount > 0 ? (
            <span
              className={styles.pendingQuestionBadge}
              aria-label={t("questionPendingCount", { count: questionCount })}
            >
              ? {questionCount}
            </span>
          ) : null}
          <span className={classNames(styles.meta, "truncate")}>
            {latestReply ? (
              <>
                <span>{`${t("latestThreadReply")}: `}</span>
                <MessagePreviewText content={latestReplyText} />
              </>
            ) : (
              meta
            )}
          </span>
        </span>
        <span className={styles.time}>{formatSidebarTime(updatedAt, locale, t)}</span>
      </button>
    </Tooltip>
  );
}
