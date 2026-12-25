import relayStyles from "./RelayIdentity.module.css";
import { relayIdentity } from "./relayAuthor";
import { RelayAvatar, RelaySource } from "./RelayIdentity";
import { scionSummaryText } from "@/models/scionProgress";
import type { MessageOutlineEntry } from "@/models/conversations";
import { ArrowDown } from "lucide-react";
import { buildConversationRows, ConversationEvents } from "./ConversationEvents";
import { ContextCompactionCard } from "@/components/business/ContextCompactionCard";
import { Button } from "@/components/ui";
import { useConversationMemory, conversationMemoryAgent } from "./useConversationMemory";
import memoryStyles from "./ConversationMemory.module.css";
import { PanelEmptyState } from "@/components/business/PanelEmptyState";
import avatarLayoutStyles from "@/components/business/AgentAvatar/AvatarLayout.module.css";
import messageLayoutStyles from "@/components/business/ConversationPane/MessageLayout.module.css";
import conversationMessageListStyles from "./ConversationMessageList.module.css";
import conversationThreadsStyles from "./ConversationThreads.module.css";
import { messageResources } from "@/models/conversationResources";
import { useEventCallback } from "@/hooks/useEventCallback";
import { emptyCompletedProgress } from "@/models/turnProgress";
import { InlineAgentQuestion } from "./InlineAgentQuestion";
import { useQuestionTranscriptVisibility } from "./useQuestionTranscriptVisibility";
import { isAutonomousCoordinationNotice } from "@/models/agentActivity";
import { DiagnosticMessageAction } from "@/components/business/TurnDiagnostics";
import { isImageAttachment } from "@/models/attachments";
import { ImageGenerationStatus } from "./ImageGenerationStatus";
import { Fragment, memo, useMemo, useRef, useState } from "react";
import type { ReactNode, RefObject } from "react";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { MessageContent, MessagePreviewText } from "@/components/business/MessageContent";
import type { DocumentPreviewRequest } from "@/components/business/DocumentPreviewPanel";
import type {
  ProgressControlSlots,
  CitationSelectHandler,
  MessageAction,
  MessageActionFeedback,
  MessageLike,
} from "@/components/business/MessageContent/types";
import { IconImage } from "@/components/business/Icons";
import { isAgentAvailable, resolveAgentAvatarFallback, type AgentLike } from "@/models/agents";
import {
  formatMessageTimestampParts,
  formatThreadReplyCount,
  indexVideoMessagesByTurn,
  isOnDemandConversation,
  localIdentitiesMatch,
  resolveUserByLocalIdentity,
  RoomTypes,
  threadHasReplies,
  userDisplayName,
  type IMConversation,
  type IMMessage,
  type IMUser,
  type LocaleCode,
  type TranslateFn,
  type UsersById,
} from "@/models/conversations";
import { avatarFallbackText } from "@/shared/avatar";
import type { ThemeMode } from "@/shared/theme/theme";
import { MessageTimestamp, MessageTimeDivider } from "./MessageTime";
import { MessageAttachments } from "./ConversationAttachments";
import { ConversationMessageActions } from "./ConversationMessageActions";
import { MessageSelectionMenu, useMessageSelectionMenu } from "./MessageSelectionMenu";
import type { MessageSelection } from "./MessageSelectionMenu";
import { shouldShowMessageDateDivider } from "./messageTimeUtils";
import type { VoidOrPromise } from "./types";
import { VideoGenerationCard } from "./VideoGenerationCard";
import {
  MessageTimeline,
  buildMessageTimelineItems,
  mergeTimelineOutline,
  projectTimelineOutline,
  resolveMessageAgent,
} from "./MessageTimeline";
import timelineStyles from "./MessageTimeline/MessageTimeline.module.css";
import { collaborationTranscript, usesCollaborationTranscript } from "@/models/collaborationTranscript";

export type ConversationMessageListProps = {
  agents?: AgentLike[];
  conversation: IMConversation;
  currentUserID?: string;
  emptyStateSlot?: ReactNode;
  progressSlot?: ReactNode;
  headerSlot?: ReactNode;
  footerSlot?: ReactNode;
  hasNewMessages?: boolean;
  isAwayFromBottom?: boolean;
  renderTurnControls?: (message: IMMessage) => ProgressControlSlots | null;
  renderMessageFooter?: (message: IMMessage) => ReactNode;
  locale: LocaleCode;
  messageActionBusy: string;
  messageActionFeedback: MessageActionFeedback;
  messageListRef: RefObject<HTMLElement | null>;
  onOpenAgentDetail?: (agent: AgentLike, anchor: HTMLElement) => VoidOrPromise;
  onMessageAction: (action: MessageAction, message?: MessageLike | null) => VoidOrPromise;
  onOpenThread: (message: IMMessage) => VoidOrPromise;
  onFollowLatest?: () => void;
  onLoadOlder?: () => void;
  messageOutline?: MessageOutlineEntry[];
  onLocateMessage?: (id: string, signal: AbortSignal) => Promise<void>;
  onRetryHistory?: () => void;
  historyError?: boolean;
  onPreviewUser: (user: IMUser, anchor: HTMLElement) => void;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
  onCitationSelect?: CitationSelectHandler;
  onQuoteSelection?: (selection: MessageSelection) => void;
  t: TranslateFn;
  theme: ThemeMode;
  usersById: UsersById;
  visibleMessages: IMMessage[];
};

export function ConversationMessageList(props: ConversationMessageListProps) {
  const onMessageAction = useEventCallback(props.onMessageAction);
  const onOpenThread = useEventCallback(props.onOpenThread);
  const onPreviewUser = useEventCallback(props.onPreviewUser);
  const onOpenAgentDetail = useEventCallback(props.onOpenAgentDetail);
  const onPreviewAttachment = useEventCallback(props.onPreviewAttachment);
  const onCitationSelect = useEventCallback(props.onCitationSelect);
  const onQuoteSelection = useEventCallback(props.onQuoteSelection);
  return (
    <MessageListContent
      {...props}
      onMessageAction={onMessageAction}
      onOpenThread={onOpenThread}
      onPreviewUser={onPreviewUser}
      onOpenAgentDetail={props.onOpenAgentDetail ? onOpenAgentDetail : undefined}
      onPreviewAttachment={props.onPreviewAttachment ? onPreviewAttachment : undefined}
      onCitationSelect={props.onCitationSelect ? onCitationSelect : undefined}
      onQuoteSelection={props.onQuoteSelection ? onQuoteSelection : undefined}
    />
  );
}

const MessageListContent = memo(function MessageListContent({
  agents = [],
  conversation,
  currentUserID = "",
  emptyStateSlot,
  progressSlot,
  headerSlot,
  footerSlot,
  hasNewMessages,
  isAwayFromBottom,
  renderMessageFooter,
  renderTurnControls,
  locale,
  messageActionBusy,
  messageActionFeedback,
  messageListRef,
  t,
  theme,
  usersById,
  visibleMessages,
  onOpenAgentDetail,
  onMessageAction,
  onOpenThread,
  onFollowLatest,
  onLoadOlder,
  messageOutline,
  onLocateMessage,
  onRetryHistory,
  historyError,
  onPreviewUser,
  onPreviewAttachment,
  onCitationSelect,
  onQuoteSelection,
}: ConversationMessageListProps) {
  const lastScrollTop = useRef(0);
  const selectionMenuRef = useRef<HTMLDivElement | null>(null);
  const selectionMenu = useMessageSelectionMenu(messageListRef, selectionMenuRef);
  const memory = useConversationMemory(
    conversationMemoryAgent(conversation, agents, currentUserID, usersById),
    conversation.id,
  );
  const [memoryEnableState, setMemoryEnableState] = useState<"idle" | "busy" | "error">("idle");
  const [expandedLongMessages, setExpandedLongMessages] = useState<Record<string, boolean>>({});
  const collaboration = usesCollaborationTranscript(conversation);
  const roundtable = conversation.type === RoomTypes.autonomous && !conversation.scion_repository;
  const reportLayout = collaboration && (isOnDemandConversation(conversation) || roundtable);
  const transcript = useMemo(
    () => (collaboration ? collaborationTranscript(visibleMessages) : { messages: visibleMessages, activities: [] }),
    [collaboration, visibleMessages],
  );
  const { hideQuestionTranscript, onQuestionSettled } = useQuestionTranscriptVisibility();
  const hiddenTranscripts = useMemo(
    () => new Set(transcript.messages.filter(hideQuestionTranscript)),
    [transcript.messages, hideQuestionTranscript],
  );
  const displayMessages = useMemo(
    () =>
      transcript.messages.filter(
        (message) =>
          !emptyCompletedProgress(message) &&
          (!hiddenTranscripts.has(message) || (!conversation.cloud_agent && threadHasReplies(message.thread))),
      ),
    [transcript.messages, hiddenTranscripts, conversation.cloud_agent],
  );
  const rows = useMemo(
    () => buildConversationRows(displayMessages, hiddenTranscripts),
    [displayMessages, hiddenTranscripts],
  );
  const videosByTurn = useMemo(() => indexVideoMessagesByTurn(displayMessages), [displayMessages]);

  const historyItems = useMemo(
    () => projectTimelineOutline(messageOutline, agents, usersById, t("attachment")),
    [messageOutline, agents, usersById, t],
  );
  const timelineItems = useMemo(() => {
    const attachment = t("attachment");
    const local = buildMessageTimelineItems(
      displayMessages.filter((m) => !hiddenTranscripts.has(m)),
      agents,
      usersById,
      attachment,
    );
    return mergeTimelineOutline(local, historyItems, conversation.messages);
  }, [displayMessages, hiddenTranscripts, agents, usersById, historyItems, conversation.messages, t]);

  return (
    <div
      className={`conversation-message-area ${timelineStyles.area}`}
      style={progressSlot ? { gridTemplateRows: "auto minmax(0, 1fr)" } : undefined}
    >
      {progressSlot}
      <section
        ref={messageListRef}
        className={`messages ${messageLayoutStyles["messages"]}`}
        onScroll={(event) => {
          const top = event.currentTarget.scrollTop;
          if (top < lastScrollTop.current && top <= 48 && !historyError) onLoadOlder?.();
          lastScrollTop.current = top;
        }}
      >
        {headerSlot}
        {historyError ? (
          <Button variant="secondaryGray" size="sm" onClick={onRetryHistory}>
            {t("retry")}
          </Button>
        ) : null}
        {onLoadOlder ? (
          <Button variant="secondaryGray" size="sm" onClick={onLoadOlder}>
            {t("loadOlderMessages")}
          </Button>
        ) : null}
        {memory.available && !memory.enabled ? (
          <div className={memoryStyles.enable}>
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={memoryEnableState === "busy"}
              onClick={async () => {
                setMemoryEnableState("busy");
                try {
                  await memory.enable();
                  setMemoryEnableState("idle");
                } catch {
                  setMemoryEnableState("error");
                }
              }}
            >
              {t("agentMemoryEnabled")}
            </Button>
            {memoryEnableState === "error" ? <span role="alert">{t("agentMemoryUpdateFailed")}</span> : null}
          </div>
        ) : null}
        {conversation.messages.length === 0 ? (
          (emptyStateSlot ?? (
            <PanelEmptyState
              title={t("noMessages")}
              mark={">"}
              className={conversationMessageListStyles["emptyCard"]}
            />
          ))
        ) : displayMessages.length === 0 && transcript.activities.length === 0 ? (
          <PanelEmptyState
            title={t("noVisibleMessages")}
            mark="#"
            className={conversationMessageListStyles["emptyCard"]}
          />
        ) : null}
        {rows.map(({ message, index, events, compaction }) => {
          const timestampParts = formatMessageTimestampParts(message.created_at, locale, t);
          const previousMessage = displayMessages[index - 1];
          const showDivider = shouldShowMessageDateDivider(previousMessage, message);

          if (hiddenTranscripts.has(message)) {
            return (
              <Fragment key={message.id}>
                {showDivider ? <MessageTimeDivider parts={timestampParts} /> : null}
                <div className="message-row" data-message-id={message.id || undefined}>
                  <div className="message-thread-actions has-thread-summary">
                    <ThreadReplyCountButton message={message} onOpenThread={onOpenThread} t={t} />
                  </div>
                </div>
              </Fragment>
            );
          }

          if (compaction) return <ContextCompactionCard key={message.id} operation={compaction} t={t} />;
          if (events) {
            return (
              <Fragment key={`${conversation.id}:event:${message.id || index}`}>
                {showDivider ? <MessageTimeDivider parts={timestampParts} /> : null}
                <ConversationEvents
                  events={events}
                  locale={locale}
                  usersById={usersById}
                  t={t}
                  scionRoom={conversation}
                  currentUserID={currentUserID}
                />
              </Fragment>
            );
          }
          const user = resolveUserByLocalIdentity(message.sender_id, usersById);
          if (!user) {
            return null;
          }
          const relay = relayIdentity(message, t);
          const authorName =
            relay?.name ||
            user.display_name ||
            (user.role === "cloud" ? userDisplayName(message.sender_id, usersById) : user.name);
          const own = localIdentitiesMatch(message.sender_id, currentUserID);
          const collapsible = own || collaboration;
          const isAdmin = !relay && user?.role === "admin";
          const messageAgent = relay ? undefined : resolveMessageAgent(agents, user, message.sender_id);
          const agentReport =
            reportLayout &&
            !own &&
            !relay &&
            Boolean(
              messageAgent ||
              ["agent", "manager", "worker"].includes(user.role || "") ||
              user.participants?.some((participant) => participant.type === "agent" || participant.agent_id),
            );
          const messageContent =
            conversation.scion_repository && messageAgent ? scionSummaryText(message.content) : message.content;
          const copyContent = agentReport && message.content ? message.content : undefined;
          const messageAgentRunning = isAgentAvailable(messageAgent);
          const messageAvatar = user.avatar || messageAgent?.avatar;
          const messageAvatarFallback = messageAgent
            ? resolveAgentAvatarFallback(messageAgent, usersById)
            : avatarFallbackText(user.avatar, user.name, user.id);
          const threadSummary = threadHasReplies(message.thread) ? message.thread : null;
          const latestReply = threadSummary?.latest_reply;
          const latestThreadReply = latestReply && !hideQuestionTranscript(latestReply) ? latestReply : null;
          const messageStateKey = longMessageStateKey(conversation, message, index);
          const turnVideos = message.id ? videosByTurn.get(message.id) || [] : [];
          const isVideoGeneration = Boolean(message.metadata?.video_generation);
          const memorySource = memory.sourceFor(message);
          const progressControls = renderTurnControls?.(message);
          return (
            <Fragment key={message.id || `message-${index}`}>
              {showDivider ? <MessageTimeDivider parts={timestampParts} /> : null}
              <div
                className={`message-row ${own ? "own" : ""} ${isAdmin ? "admin" : ""}`.trim()}
                data-message-id={message.id || undefined}
                data-file-agent-id={messageAgent?.id || undefined}
                // Read by the selection menu so a quote chip can say who said it,
                // and when, exactly as the row shows it.
                data-message-author={authorName}
                data-message-time={timestampParts.shortLabel || undefined}
              >
                {relay ? (
                  <RelayAvatar
                    identity={relay}
                    t={t}
                    className={`avatar ${avatarLayoutStyles["avatar"]} avatar-button ${avatarLayoutStyles["avatar-button"]}`}
                  />
                ) : (
                  <button
                    type="button"
                    className={`avatar ${avatarLayoutStyles["avatar"]} avatar-button ${avatarLayoutStyles["avatar-button"]}`}
                    aria-label={`${t(messageAgent ? "agentDetailPanel" : "profilePreview")} ${authorName}`}
                    onClick={(event) => {
                      if (messageAgent && onOpenAgentDetail) {
                        onOpenAgentDetail(messageAgent, event.currentTarget);
                        return;
                      }
                      onPreviewUser(user, event.currentTarget);
                    }}
                  >
                    <AgentAvatarContent avatar={messageAvatar} fallback={messageAvatarFallback} />
                    {messageAgent ? (
                      <span
                        className={`message-avatar-status ${messageAgentRunning ? "online" : ""}`}
                        aria-hidden="true"
                      />
                    ) : null}
                  </button>
                )}
                <div className={`message-card ${messageLayoutStyles["message-card"]}`}>
                  <div className={`message-meta ${messageLayoutStyles["message-meta"]}`}>
                    <span
                      className={`message-author ${messageLayoutStyles["message-author"]} ${relay ? relayStyles.author : ""}`}
                    >
                      {relay ? (
                        <>
                          <bdi>{authorName}</bdi>
                          <RelaySource identity={relay} t={t} />
                        </>
                      ) : (
                        authorName
                      )}
                      {!relay && user.agent_state && (
                        <small>
                          {" "}
                          · {t(user.agent_state === "archived" ? "agentStateArchived" : "agentStateDeleted")}
                        </small>
                      )}
                    </span>
                    {progressControls?.messageMeta}
                    <MessageTimestamp parts={timestampParts} />
                  </div>
                  {(message.content || messageResources(message.metadata).length > 0) &&
                  !message.metadata?.image_generation &&
                  !isVideoGeneration ? (
                    <InlineAgentQuestion
                      message={message}
                      t={t}
                      enabled={!conversation.cloud_agent}
                      onSettled={onQuestionSettled}
                    >
                      <div className={`message-bubble ${messageLayoutStyles["message-bubble"]}`}>
                        <MessageContent
                          key={`${message.id}:${theme}`}
                          content={messageContent}
                          message={message}
                          allowLegacyToolFormat={Boolean(messageAgent)}
                          agentReport={agentReport}
                          copyContent={copyContent}
                          showTurnProgress={!collaboration}
                          progressControls={progressControls}
                          videoMessages={turnVideos}
                          actionBusy={messageActionBusy}
                          actionFeedback={messageActionFeedback}
                          enableLongMessageCollapse={collapsible}
                          longMessageExpanded={collapsible ? expandedLongMessages[messageStateKey] === true : undefined}
                          onAction={onMessageAction}
                          onLongMessageExpandedChange={
                            collapsible
                              ? (expanded) =>
                                  setExpandedLongMessages((current) => ({
                                    ...current,
                                    [messageStateKey]: expanded,
                                  }))
                              : undefined
                          }
                          onCitationSelect={onCitationSelect}
                          t={t}
                        />
                      </div>
                    </InlineAgentQuestion>
                  ) : null}
                  <DiagnosticMessageAction metadata={message.metadata} t={t} />
                  {isVideoGeneration && message.metadata?.image_generation ? (
                    <ImageGenerationStatus message={message} roomID={conversation.id} t={t} />
                  ) : null}
                  {isVideoGeneration ? (
                    <VideoGenerationCard message={message} t={t} onPreviewAttachment={onPreviewAttachment} />
                  ) : (
                    <ImageGenerationStatus
                      message={message}
                      roomID={conversation.id}
                      t={t}
                      result={
                        message.attachments?.length ? (
                          <MessageAttachments
                            generation={Boolean(message.metadata?.image_generation)}
                            attachments={message.attachments}
                            t={t}
                            onPreviewAttachment={onPreviewAttachment}
                          />
                        ) : null
                      }
                    />
                  )}
                  {!conversation.cloud_agent && threadSummary ? (
                    <div className="message-thread-actions has-thread-summary">
                      <ThreadReplyCountButton message={message} onOpenThread={onOpenThread} t={t} />
                      {latestThreadReply && !isAutonomousCoordinationNotice(latestThreadReply) ? (
                        <button
                          type="button"
                          className={conversationThreadsStyles["thread-latest-reply"]}
                          onClick={() => onOpenThread(message)}
                        >
                          <span>{t("latestThreadReply")}</span>
                          <strong className="truncate">
                            <MessagePreviewText
                              content={
                                latestThreadReply.content || latestThreadReply.attachments?.[0]?.name || t("attachment")
                              }
                            />
                          </strong>
                        </button>
                      ) : (
                        <button
                          type="button"
                          className={conversationThreadsStyles["thread-latest-reply"]}
                          onClick={() => onOpenThread(message)}
                        >
                          <span>{t("threadStarted")}</span>
                          <strong>{formatThreadReplyCount(threadSummary.reply_count, t)}</strong>
                        </button>
                      )}
                    </div>
                  ) : null}
                  <ConversationMessageActions
                    roomID={conversation.id}
                    attachments={isVideoGeneration ? undefined : message.attachments}
                    copyContent={copyContent}
                    showTokenUsage={!collaboration}
                    metadata={message.metadata}
                    className="message-hover-actions"
                    leading={renderMessageFooter?.(message)}
                    content={message.metadata?.image_generation ? null : message.content}
                    image={
                      message.metadata?.image_generation ? message.attachments?.find(isImageAttachment) : undefined
                    }
                    onForgetMemory={memorySource ? () => memory.forget(memorySource) : undefined}
                    onOpenThread={conversation.cloud_agent ? undefined : () => onOpenThread(message)}
                    t={t}
                  />
                </div>
              </div>
            </Fragment>
          );
        })}
        {footerSlot}
        <MessageSelectionMenu
          menu={selectionMenu.menu}
          menuRef={selectionMenuRef}
          onQuote={onQuoteSelection}
          onDismiss={selectionMenu.close}
          t={t}
        />
      </section>
      {onFollowLatest && (hasNewMessages || isAwayFromBottom) ? (
        <button
          type="button"
          className={conversationMessageListStyles["message-list-new-messages"]}
          onClick={onFollowLatest}
        >
          <ArrowDown size={16} aria-hidden="true" />
          {hasNewMessages ? `${t("newMessages")} · ${t("progressLatest")}` : t("backToBottom")}
        </button>
      ) : null}
      <MessageTimeline
        key={conversation.id}
        items={timelineItems}
        onLocateMessage={onLocateMessage}
        scrollRef={messageListRef}
        t={t}
      />
    </div>
  );
});

function ThreadReplyCountButton({
  message,
  onOpenThread,
  t,
}: {
  message: IMMessage;
  onOpenThread: ConversationMessageListProps["onOpenThread"];
  t: TranslateFn;
}) {
  return (
    <button
      type="button"
      className={conversationThreadsStyles["thread-action-button"]}
      onClick={() => onOpenThread(message)}
    >
      <span aria-hidden="true">{IconImage("rooms")}</span>
      <span>{formatThreadReplyCount(message.thread?.reply_count, t)}</span>
    </button>
  );
}

function longMessageStateKey(conversation: IMConversation, message: IMMessage, index: number): string {
  const conversationKey = String(conversation.id || "conversation");
  const messageKey = String(message.id || `${message.created_at || "message"}:${index}`);
  return `${conversationKey}:${messageKey}`;
}
