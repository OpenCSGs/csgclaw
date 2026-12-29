import relayStyles from "./RelayIdentity.module.css";
import { relayIdentity } from "./relayAuthor";
import { RelayAvatar, RelaySource } from "./RelayIdentity";
import composerTokenStyles from "./ComposerTokens.module.css";
import avatarLayoutStyles from "@/components/business/AgentAvatar/AvatarLayout.module.css";
import messageLayoutStyles from "@/components/business/ConversationPane/MessageLayout.module.css";
import conversationSendButtonStyles from "./ConversationSendButton.module.css";
import conversationThreadsStyles from "./ConversationThreads.module.css";
import "@/components/business/ResourceTag";
import { messageResources, resourceMessageText } from "@/models/conversationResources";
import {
  ConversationResourcePicker,
  useComposerResourcePicker,
  type ComposerResourceProps,
} from "@/components/business/ConversationResourcePicker";
import { ComposerAddMenu } from "./ComposerAddMenu";
import { canSendComposer, selectedResources } from "@/models/conversationResources";
import type { ChatFileScope } from "@/components/business/ChatSidePanel/types";
import { useFileMentions } from "./FileMentionPicker";
import type { SkillContinuation } from "@/models/slashCommands";
import { scionFailure } from "@/models/scionProgress";
import { scionAgentIDForUser } from "@/models/scion";
import { emptyCompletedProgress } from "@/models/turnProgress";
import { collaborationTranscript, usesCollaborationTranscript } from "@/models/collaborationTranscript";
import { CollaborationStatus } from "./CollaborationStatus";
import type { ConversationWorkingParticipant } from "./types";
import { messageListScrollKey, useMessageListAutoScroll } from "@/hooks/workspace/useMessageListAutoScroll";
import { DiagnosticMessageAction } from "@/components/business/TurnDiagnostics";
import { isImageAttachment } from "@/models/attachments";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowUp, X } from "lucide-react";
import { avatarFallbackText } from "@/shared/avatar";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { ImageGenerationStatus } from "./ImageGenerationStatus";
import { MessageContent, MessagePreviewText } from "@/components/business/MessageContent";
import { isAgentAuthoredMessage, resolveMessageAgent } from "./MessageTimeline";
import type { CitationSelectHandler, ProgressControlSlots } from "@/components/business/MessageContent/types";
import type { DocumentPreviewRequest } from "@/components/business/DocumentPreviewPanel";
import { IconButton, InlineError, Button, Tooltip } from "@/components/ui";
import { resolveAgentAvatarFallback, type AgentLike } from "@/models/agents";
import type { AttachmentDraft } from "@/models/attachments";
import {
  areComposerSegmentsEqual,
  getCollapsedSelectionTextOffset,
  getComposerMentionState,
  getComposerSlashQueryAtSelection,
  getMentionCandidates,
  insertComposerLineBreak,
  insertComposerSegmentsAtSelection,
  insertPlainTextAtSelection,
  isComposerKeyboardEventComposing,
  normalizeComposerSegmentsForDisplay,
  indexComposerMentionNames,
  normalizeTextMentions,
  parseComposerSegments,
  placeCaretAtEnd,
  removeAdjacentMentionToken,
  removeComposerResourceToken,
  renderComposerSegments,
  updateComposerResourceLabels,
  replaceMentionQueryWithToken,
  segmentsToPlainText,
  type ComposerSegment,
} from "@/models/composer";
import {
  formatMessageTimestampParts,
  indexVideoMessagesByTurn,
  isToolCallMessage,
  localIdentitiesMatch,
  resolveUserByLocalIdentity,
  type IMConversation,
  type IMMessage,
  type IMUser,
  type LocaleCode,
  type ThreadView,
  type TranslateFn,
  type UsersById,
} from "@/models/conversations";
import type { SlashPickerCandidate } from "@/models/slashCommands";
import type { ThemeMode } from "@/shared/theme/theme";
import { AttachmentDraftStrip, MessageAttachments } from "./ConversationAttachments";
import { useConversationMemory } from "./useConversationMemory";
import { ConversationMessageActions } from "./ConversationMessageActions";
import { dataTransferHasFiles, filesFromDataTransfer } from "./attachmentFiles";
import { MentionPicker } from "./MentionPicker";
import { MessageTimestamp } from "./MessageTime";
import { SlashPicker } from "./SlashPicker";
import { handleSlashPickerNavigation } from "./slashPickerNavigation";
import type { MentionPickerUser, VoidOrPromise } from "./types";
import { InlineAgentQuestion } from "./InlineAgentQuestion";
import { useQuestionTranscriptVisibility } from "./useQuestionTranscriptVisibility";
import { VideoGenerationCard } from "./VideoGenerationCard";
import { buildConversationRows, ConversationEvents } from "./ConversationEvents";
import { ContextCompactionCard } from "@/components/business/ContextCompactionCard";
import { MessageSelectionMenu, useMessageSelectionMenu } from "./MessageSelectionMenu";

type ThreadMentionState = {
  endOffset: number;
  end: number;
  query: string;
  startOffset: number;
  start: number;
  textNode?: Node;
};

export type ConversationThreadPanelProps = ComposerResourceProps & {
  collaboration?: boolean;
  scionRoom?: IMConversation;
  workingParticipants?: ConversationWorkingParticipant[];
  onOpenCollaborationActivity?: (senderID?: string, turnID?: string, requestID?: string, messageID?: string) => void;
  onStopWorkingTurn?: (participant: ConversationWorkingParticipant) => VoidOrPromise;
  currentUserID?: string;
  memoryAgentID?: string;
  fileScope?: ChatFileScope;
  renderTurnControls?: (message: IMMessage) => ProgressControlSlots | null;
  renderMessageFooter?: (message: IMMessage) => React.ReactNode;
  agents?: AgentLike[];
  disabled: boolean;
  draftSegments: ComposerSegment[];
  attachmentDrafts?: AttachmentDraft[];
  error: string;
  loading: boolean;
  locale: LocaleCode;
  mentionableUsers?: MentionPickerUser[];
  onApplyThreadSlashCandidate?: (name: string) => void;
  onClose: () => void;
  onDismissThreadSlashPicker?: () => void;
  onDraftChange: (segments: ComposerSegment[]) => void;
  onSlashQueryChange?: (query: string | null) => void;
  onAddAttachments?: (files: File[]) => void;
  onOpenAgentDetail?: (agent: AgentLike, anchor: HTMLElement) => VoidOrPromise;
  onPreviewUser: (user: IMUser, anchor: HTMLElement) => void;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
  onCitationSelect?: CitationSelectHandler;
  onRemoveAttachment?: (id: string) => void;
  onSend: () => VoidOrPromise;
  pendingQueue?: React.ReactNode;
  onSetThreadSlashIndex?: (index: number) => void;
  showToolCalls: boolean;
  t: TranslateFn;
  theme: ThemeMode;
  thread?: ThreadView | null;
  threadSlashCandidates?: SlashPickerCandidate[];
  threadSlashIndex?: number;
  threadSlashContinuation?: SkillContinuation;
  threadSlashPickerLoading?: boolean;
  threadSlashPickerOpen?: boolean;
  usersById: UsersById;
};

export function ConversationThreadPanel({
  collaboration = false,
  scionRoom,
  workingParticipants,
  onOpenCollaborationActivity,
  onStopWorkingTurn,
  resourceAgentID,
  memoryAgentID = "",
  onPickResources,
  fileScope,
  renderTurnControls,
  renderMessageFooter,
  thread,
  currentUserID,
  agents = [],
  loading,
  error,
  draftSegments,
  attachmentDrafts = [],
  disabled,
  usersById,
  locale,
  theme,
  showToolCalls,
  t,
  onClose,
  onDraftChange,
  onSlashQueryChange = (_query) => {},
  onAddAttachments = () => {},
  threadSlashCandidates = [],
  threadSlashIndex = 0,
  threadSlashContinuation,
  threadSlashPickerLoading = false,
  threadSlashPickerOpen = false,
  onApplyThreadSlashCandidate = (_name) => {},
  onDismissThreadSlashPicker = () => {},
  onSetThreadSlashIndex = (_index) => {},
  onOpenAgentDetail,
  onPreviewUser,
  onPreviewAttachment,
  onCitationSelect,
  onRemoveAttachment = () => {},
  mentionableUsers = [],
  onSend,
  pendingQueue,
}: ConversationThreadPanelProps) {
  const threadBodyRef = useRef<HTMLDivElement | null>(null);
  const selectionMenuRef = useRef<HTMLDivElement | null>(null);
  const selectionMenu = useMessageSelectionMenu(threadBodyRef, selectionMenuRef);
  const threadEditorRef = useRef<HTMLDivElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const resourcePicker = useComposerResourcePicker({
    resourceAgentID,
    onPickResources,
    editorRef: threadEditorRef,
    selected: selectedResources(draftSegments),
    disabled,
  });
  const [mentionState, setMentionState] = useState<ThreadMentionState | null>(null);
  const [mentionIndex, setMentionIndex] = useState(0);
  const root = thread?.root ?? null;
  const groupChat = scionRoom ? usesCollaborationTranscript(scionRoom) : collaboration;
  const memory = useConversationMemory(memoryAgentID, thread?.room_id || "");
  const replies = useMemo(() => thread?.replies ?? [], [thread?.replies]);
  const transcript = useMemo(
    () => (collaboration ? collaborationTranscript(root ? [root, ...replies] : replies) : null),
    [collaboration, root, replies],
  );
  const publicRoot = transcript ? (transcript.messages.find((message) => message.id === root?.id) ?? null) : root;
  const videosByTurn = useMemo(
    () => indexVideoMessagesByTurn(transcript?.messages ?? (root ? [root, ...replies] : replies)),
    [transcript, root, replies],
  );
  const { hideQuestionTranscript, onQuestionSettled } = useQuestionTranscriptVisibility();
  const rootTranscriptHidden = Boolean(root && hideQuestionTranscript(root));
  const visibleRoot =
    !rootTranscriptHidden && !emptyCompletedProgress(publicRoot) && (showToolCalls || !isToolCallMessage(publicRoot))
      ? publicRoot
      : null;
  const visibleReplies = useMemo(
    () =>
      (transcript ? transcript.messages.filter((message) => message.id !== root?.id) : replies).filter(
        (message) =>
          !emptyCompletedProgress(message) &&
          (showToolCalls || !isToolCallMessage(message)) &&
          !hideQuestionTranscript(message),
      ),
    [transcript, root?.id, replies, showToolCalls, hideQuestionTranscript],
  );
  const failure = scionRoom?.scion_repository ? scionFailure(visibleReplies) : undefined;
  const rateLimit = failure?.key === "scionRatePause" ? failure : undefined;
  const retryUser = rateLimit && resolveUserByLocalIdentity(rateLimit.sender, usersById);
  const canDraftRetry =
    retryUser &&
    !disabled &&
    !scionRoom?.archived &&
    !draftSegments.length &&
    !attachmentDrafts.length &&
    !retryUser.agent_state &&
    scionRoom?.members.some((id) => localIdentitiesMatch(id, retryUser.id));

  function draftRetry() {
    const editor = threadEditorRef.current;
    if (!editor || !canDraftRetry || !retryUser || parseComposerSegments(editor).length) return;
    renderComposerSegments(editor, [
      { type: "mention", userId: retryUser.id, userName: retryUser.name || retryUser.id },
      { type: "text", text: " " + t("scionResumeStep") },
    ]);
    editor.focus();
    placeCaretAtEnd(editor);
    syncThreadDraft(editor);
  }

  const replyRows = useMemo(() => buildConversationRows(visibleReplies), [visibleReplies]);
  const mentionableUsersByName = useMemo(() => indexComposerMentionNames(mentionableUsers), [mentionableUsers]);
  const displayDraftSegments = useMemo(() => normalizeComposerSegmentsForDisplay(draftSegments || []), [draftSegments]);
  const threadMentionCandidates = useMemo(() => {
    if (!mentionState) {
      return [];
    }
    return getMentionCandidates(mentionableUsers, mentionState.query) as MentionPickerUser[];
  }, [mentionState, mentionableUsers]);

  const fileMentions = useFileMentions({
    scope: fileScope,
    editorRef: threadEditorRef,
    onSync: () => syncThreadDraft(),
    people: threadMentionCandidates,
    personIndex: mentionIndex,
    onPerson: insertThreadMention,
    t,
  });
  const threadScrollKey = useMemo(
    () => messageListScrollKey([...(visibleRoot ? [visibleRoot] : []), ...visibleReplies]),
    [visibleRoot, visibleReplies],
  );
  useMessageListAutoScroll({
    active: Boolean(root) && !loading,
    conversationId: root?.id || "",
    messageListRef: threadBodyRef,
    visibleMessagesKey: threadScrollKey,
  });

  useLayoutEffect(() => {
    const editor = threadEditorRef.current;
    if (!editor) {
      return;
    }
    updateComposerResourceLabels(editor, t("remove"));
    const currentSegments = parseComposerSegments(editor);
    if (!areComposerSegmentsEqual(currentSegments, displayDraftSegments)) {
      const currentText = segmentsToPlainText(currentSegments);
      const nextText = segmentsToPlainText(displayDraftSegments);
      const selectionOffset = getCollapsedSelectionTextOffset(editor);
      renderComposerSegments(editor, displayDraftSegments, t("remove"));
      if (currentText === nextText && selectionOffset === currentText.length) {
        placeCaretAtEnd(editor);
      }
    }
  }, [displayDraftSegments, t]);

  function syncThreadDraft(target = threadEditorRef.current) {
    if (!target) {
      return;
    }
    const segments = normalizeComposerSegmentsForDisplay(parseComposerSegments(target) as ComposerSegment[]);
    onDraftChange(segments);
    syncThreadMentionState(target);
    syncThreadSlashQuery(target);
    fileMentions.sync();
  }

  function syncThreadSlashQuery(target = threadEditorRef.current) {
    onSlashQueryChange(getComposerSlashQueryAtSelection(target));
  }

  function syncThreadQueryState(target = threadEditorRef.current) {
    syncThreadMentionState(target);
    syncThreadSlashQuery(target);
    fileMentions.sync();
  }

  function syncThreadMentionState(target = threadEditorRef.current) {
    if (!target) {
      setMentionState(null);
      return;
    }
    const nextMentionState = getComposerMentionState(target);
    if (!nextMentionState) {
      setMentionState(null);
      setMentionIndex(0);
      return;
    }
    const normalized: ThreadMentionState = {
      end: nextMentionState.endOffset,
      endOffset: nextMentionState.endOffset,
      query: nextMentionState.query,
      start: nextMentionState.startOffset,
      startOffset: nextMentionState.startOffset,
      textNode: nextMentionState.textNode,
    };
    const mentionChanged =
      !mentionState ||
      mentionState.start !== normalized.start ||
      mentionState.end !== normalized.end ||
      mentionState.query !== normalized.query;
    setMentionState(normalized);
    if (mentionChanged) {
      setMentionIndex(0);
    }
  }

  function insertThreadMention(user: MentionPickerUser | null | undefined) {
    const target = threadEditorRef.current;
    if (!target || !mentionState || !user) {
      return;
    }
    if (!replaceMentionQueryWithToken(target, mentionState, user)) {
      return;
    }
    syncThreadDraft(target);
    setMentionState(null);
    setMentionIndex(0);
    requestAnimationFrame(() => {
      if (threadEditorRef.current !== target) {
        return;
      }
      target.focus();
    });
  }

  function handleFiles(files: File[]) {
    if (disabled || files.length === 0) {
      return;
    }
    onAddAttachments(files);
  }

  const status = collaboration ? (
    <CollaborationStatus
      roomID={thread?.room_id || ""}
      messages={root ? [root, ...replies] : replies}
      participants={workingParticipants}
      agents={agents}
      usersById={usersById}
      t={t}
      onOpenActivity={onOpenCollaborationActivity}
      onStop={onStopWorkingTurn}
    />
  ) : undefined;

  return (
    <aside className="thread-panel" aria-label={t("threadPanelTitle")}>
      <div className={conversationThreadsStyles["thread-panel-header"]}>
        <div>
          {!rootTranscriptHidden ? (
            <div className={conversationThreadsStyles["thread-panel-kicker"]}>{t("threadPanelTitle")}</div>
          ) : null}
          <div className={`${conversationThreadsStyles["thread-panel-title"]} truncate`}>
            {visibleRoot ? (
              <MessagePreviewText
                content={
                  thread?.summary?.context_summary?.root_excerpt ||
                  resourceMessageText(visibleRoot.content, visibleRoot.metadata) ||
                  visibleRoot.attachments?.[0]?.name ||
                  t("attachment")
                }
              />
            ) : (
              t(rootTranscriptHidden ? "threadPanelTitle" : "noVisibleMessages")
            )}
          </div>
        </div>
        <Tooltip content={t("close")}>
          <IconButton
            icon={<X size={18} strokeWidth={2} />}
            iconSize={16}
            markClassName="icon-button-mark"
            size="sm"
            label={t("close")}
            onClick={onClose}
          />
        </Tooltip>
      </div>
      <div ref={threadBodyRef} className="thread-panel-body" data-chat-kind={groupChat ? "group" : "direct"}>
        {loading && !root ? <div className={conversationThreadsStyles["thread-empty"]}>{t("loading")}</div> : null}
        {error ? <InlineError>{error}</InlineError> : null}
        {visibleRoot ? (
          <div className={conversationThreadsStyles["thread-root"]}>
            <ThreadMessage
              roomID={thread?.room_id || fileScope?.roomID}
              message={visibleRoot}
              onQuestionSettled={onQuestionSettled}
              showTurnProgress={!collaboration}
              onForgetMemory={
                memory.sourceFor(visibleRoot) ? () => memory.forget(memory.sourceFor(visibleRoot)) : undefined
              }
              currentUserID={currentUserID}
              progressControls={renderTurnControls?.(visibleRoot)}
              footer={renderMessageFooter?.(visibleRoot)}
              agents={agents}
              usersById={usersById}
              locale={locale}
              theme={theme}
              t={t}
              onOpenAgentDetail={onOpenAgentDetail}
              onPreviewUser={onPreviewUser}
              onPreviewAttachment={onPreviewAttachment}
              onCitationSelect={onCitationSelect}
              turnVideos={visibleRoot.id ? videosByTurn.get(visibleRoot.id) : undefined}
            />
          </div>
        ) : null}
        <div className={conversationThreadsStyles["thread-replies"]}>
          {replyRows.length > 0 ? (
            replyRows.map(({ message, index, events, compaction }) => {
              if (compaction) return <ContextCompactionCard key={message.id} operation={compaction} t={t} />;
              if (events) {
                return (
                  <ConversationEvents
                    key={`${root?.id}:event:${message.id || index}`}
                    events={events}
                    locale={locale}
                    usersById={usersById}
                    t={t}
                    scionRoom={scionRoom}
                    currentUserID={currentUserID}
                    inThread
                  />
                );
              }
              return (
                <ThreadMessage
                  roomID={thread?.room_id || fileScope?.roomID}
                  key={message.id}
                  rateLimited={Boolean(rateLimit?.id && message.id === rateLimit.id)}
                  onDraftRetry={canDraftRetry ? draftRetry : undefined}
                  message={message}
                  onQuestionSettled={onQuestionSettled}
                  showTurnProgress={!collaboration}
                  onForgetMemory={
                    memory.sourceFor(message) ? () => memory.forget(memory.sourceFor(message)) : undefined
                  }
                  currentUserID={currentUserID}
                  progressControls={renderTurnControls?.(message)}
                  footer={renderMessageFooter?.(message)}
                  agents={agents}
                  usersById={usersById}
                  locale={locale}
                  theme={theme}
                  t={t}
                  onOpenAgentDetail={onOpenAgentDetail}
                  onPreviewUser={onPreviewUser}
                  onPreviewAttachment={onPreviewAttachment}
                  onCitationSelect={onCitationSelect}
                  turnVideos={message.id ? videosByTurn.get(message.id) : undefined}
                />
              );
            })
          ) : !transcript?.activities.length ? (
            <div className={conversationThreadsStyles["thread-empty"]}>{t("threadNoReplies")}</div>
          ) : null}
        </div>
        <MessageSelectionMenu
          menu={selectionMenu.menu}
          menuRef={selectionMenuRef}
          onDismiss={selectionMenu.close}
          t={t}
        />
      </div>
      <div
        className={conversationThreadsStyles["thread-composer"]}
        onDragOver={(event) => {
          if (disabled || !dataTransferHasFiles(event.dataTransfer)) {
            return;
          }
          event.preventDefault();
          event.dataTransfer.dropEffect = "copy";
        }}
        onDrop={(event) => {
          const files = filesFromDataTransfer(event.dataTransfer);
          if (files.length === 0) {
            return;
          }
          event.preventDefault();
          handleFiles(files);
        }}
      >
        {!resourcePicker.active && threadSlashPickerOpen ? (
          <SlashPicker
            candidates={threadSlashCandidates}
            activeIndex={threadSlashIndex}
            continuation={threadSlashContinuation}
            loading={threadSlashPickerLoading}
            className={conversationThreadsStyles["thread-slash-picker"]}
            t={t}
            onSelect={(name) => onApplyThreadSlashCandidate(name)}
          />
        ) : null}
        {resourcePicker.active ? null : fileScope ? (
          fileMentions.picker
        ) : threadMentionCandidates.length > 0 ? (
          <MentionPicker
            users={threadMentionCandidates}
            activeIndex={mentionIndex}
            className={conversationThreadsStyles["thread-mention-picker"]}
            showRole={false}
            t={t}
            onSelect={insertThreadMention}
          />
        ) : null}
        {pendingQueue}
        {status}
        <div className={conversationThreadsStyles["thread-composer-box"]}>
          <AttachmentDraftStrip
            drafts={attachmentDrafts}
            t={t}
            onPreviewAttachment={onPreviewAttachment}
            onRemove={onRemoveAttachment}
          />
          <div
            ref={threadEditorRef}
            hidden={resourcePicker.active}
            contentEditable={!disabled}
            suppressContentEditableWarning={true}
            role="textbox"
            aria-placeholder={disabled ? t("profileIncomplete") : t("threadComposerPlaceholder")}
            aria-label={t("threadComposerPlaceholder")}
            className={`${composerTokenStyles.editor} thread-composer-editor ${disabled ? "disabled" : ""}`}
            data-placeholder={disabled ? t("profileIncomplete") : t("threadComposerPlaceholder")}
            onInput={(event) => syncThreadDraft(event.currentTarget)}
            onClick={(event) => {
              if (!disabled && removeComposerResourceToken(event.currentTarget, event.target)) {
                syncThreadDraft(event.currentTarget);
              } else {
                syncThreadQueryState(event.currentTarget);
              }
            }}
            onKeyDown={(event) => {
              if (
                disabled ||
                isComposerKeyboardEventComposing(event) ||
                (event.target instanceof Element && event.target.closest("[data-composer-resource-remove]")) ||
                fileMentions.handleKeyDown(event)
              ) {
                return;
              }
              if (event.key === "Backspace" && removeAdjacentMentionToken(threadEditorRef.current, "backward")) {
                event.preventDefault();
                syncThreadDraft(event.currentTarget);
                return;
              }
              if (event.key === "Delete" && removeAdjacentMentionToken(threadEditorRef.current, "forward")) {
                event.preventDefault();
                syncThreadDraft(event.currentTarget);
                return;
              }
              if (
                handleSlashPickerNavigation({
                  event,
                  candidates: threadSlashCandidates,
                  activeIndex: threadSlashIndex,
                  pickerOpen: threadSlashPickerOpen,
                  continuation: threadSlashContinuation,
                  onIndexChange: (value) => onSetThreadSlashIndex(value),
                  onApply: (value) => onApplyThreadSlashCandidate(value),
                  onDismiss: () => {
                    onDismissThreadSlashPicker();
                    setMentionState(null);
                    setMentionIndex(0);
                  },
                  onPrepareNavigation: () => {
                    setMentionState(null);
                    setMentionIndex(0);
                  },
                })
              ) {
                return;
              }
              if (threadMentionCandidates.length > 0) {
                if (event.key === "ArrowDown") {
                  event.preventDefault();
                  setMentionIndex((value) => (value + 1) % threadMentionCandidates.length);
                  return;
                }
                if (event.key === "ArrowUp") {
                  event.preventDefault();
                  setMentionIndex(
                    (value) => (value - 1 + threadMentionCandidates.length) % threadMentionCandidates.length,
                  );
                  return;
                }
                if (event.key === "Enter" && !event.shiftKey) {
                  event.preventDefault();
                  insertThreadMention(threadMentionCandidates[mentionIndex]);
                  return;
                }
                if (event.key === "Escape") {
                  event.preventDefault();
                  setMentionState(null);
                  setMentionIndex(0);
                  return;
                }
              }
              if (event.key === "Enter" && event.shiftKey) {
                event.preventDefault();
                insertComposerLineBreak(threadEditorRef.current);
                syncThreadDraft(threadEditorRef.current);
                return;
              }
              if (event.key === "Enter" && !event.shiftKey) {
                event.preventDefault();
                onSend();
              }
            }}
            onKeyUp={(event) => syncThreadQueryState(event.currentTarget)}
            onPaste={(event) => {
              const files = filesFromDataTransfer(event.clipboardData);
              const pasted = event.clipboardData?.getData("text/plain") ?? "";
              if (files.length > 0) {
                event.preventDefault();
                handleFiles(files);
                if (!pasted) {
                  return;
                }
              } else {
                event.preventDefault();
              }
              const segments = normalizeTextMentions([{ type: "text", text: pasted }], mentionableUsersByName);
              if (segments.some((segment) => segment.type === "mention")) {
                insertComposerSegmentsAtSelection(segments);
              } else {
                insertPlainTextAtSelection(pasted);
              }
              syncThreadDraft(threadEditorRef.current);
            }}
            onCompositionEnd={() => {
              syncThreadDraft(threadEditorRef.current);
            }}
          />
          {resourcePicker.pickerProps ? (
            <ConversationResourcePicker
              key={`${resourceAgentID}:${resourcePicker.pickerProps.kind}`}
              {...resourcePicker.pickerProps}
              t={t}
            />
          ) : null}
          <input
            ref={fileInputRef}
            className="sr-only"
            type="file"
            multiple
            aria-label={t("addAttachment")}
            onChange={(event) => {
              handleFiles(Array.from(event.currentTarget.files || []));
              event.currentTarget.value = "";
            }}
          />
          <div className={conversationThreadsStyles["thread-composer-toolbar"]}>
            <ComposerAddMenu
              onOpenResourcePicker={resourcePicker.open}
              disabled={disabled}
              t={t}
              onAddFiles={() => fileInputRef.current?.click()}
            />
            <Button
              variant="primary"
              className={`composer-send-button ${conversationSendButtonStyles["composer-send-button"]}`}
              iconOnly
              size="sm"
              aria-label={t("send")}
              disabled={disabled || resourcePicker.active || !canSendComposer(draftSegments, attachmentDrafts.length)}
              onClick={onSend}
            >
              <ArrowUp aria-hidden="true" size={17} strokeWidth={1.5} />
            </Button>
          </div>
        </div>
      </div>
    </aside>
  );
}

type ThreadMessageProps = {
  roomID?: string;
  rateLimited?: boolean;
  onDraftRetry?: () => void;
  footer?: React.ReactNode;
  showTurnProgress?: boolean;
  currentUserID?: string;
  progressControls?: ProgressControlSlots | null;
  onForgetMemory?: () => Promise<void>;
  agents?: AgentLike[];
  compact?: boolean;
  turnVideos?: IMMessage[];
  locale: LocaleCode;
  message: IMMessage;
  onOpenAgentDetail?: (agent: AgentLike, anchor: HTMLElement) => VoidOrPromise;
  onPreviewUser: (user: IMUser, anchor: HTMLElement) => void;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
  onCitationSelect?: CitationSelectHandler;
  onQuestionSettled: (id: string) => void;
  t: TranslateFn;
  theme: ThemeMode;
  usersById: UsersById;
};

function ThreadMessage({
  roomID,
  rateLimited,
  onDraftRetry,
  footer,
  showTurnProgress = true,
  currentUserID,
  progressControls,
  onForgetMemory,
  message,
  agents = [],
  usersById,
  locale,
  theme,
  t,
  onOpenAgentDetail,
  onPreviewUser,
  onPreviewAttachment,
  onCitationSelect,
  onQuestionSettled,
  compact = false,
  turnVideos = [],
}: ThreadMessageProps) {
  const user = resolveUserByLocalIdentity(message.sender_id, usersById);
  const relay = relayIdentity(message, t);
  const messageAgent = user && !relay ? resolveMessageAgent(agents, user, message.sender_id) : null;
  const scionAgent = user && !relay && scionAgentIDForUser(user);
  const fallbackName = message.sender_id || "";
  const fallbackAvatar = fallbackName.slice(0, 1).toUpperCase();
  const avatar = user?.avatar || messageAgent?.avatar || fallbackAvatar;
  const own = Boolean(currentUserID && (user?.id === currentUserID || message.sender_id === currentUserID));
  const agentFormatting = !own && !relay && isAgentAuthoredMessage(messageAgent, user);
  const fallback = messageAgent
    ? resolveAgentAvatarFallback(messageAgent, usersById)
    : avatarFallbackText(avatar, user?.name, user?.id);
  const name = relay?.name || user?.display_name || user?.name || fallbackName;
  const timestampParts = formatMessageTimestampParts(message.created_at, locale, t);
  const isVideoGeneration = Boolean(message.metadata?.video_generation);

  return (
    <div
      className={`thread-message ${own ? "own" : ""} ${compact ? "compact" : ""}`.trim()}
      data-message-id={message.id || undefined}
      data-file-agent-id={messageAgent?.id || undefined}
    >
      {relay ? (
        <RelayAvatar
          identity={relay}
          t={t}
          className={`thread-message-avatar ${avatarLayoutStyles["thread-message-avatar"]}`}
        />
      ) : user ? (
        <button
          type="button"
          className={`thread-message-avatar ${avatarLayoutStyles["thread-message-avatar"]}`}
          aria-label={`${t(scionAgent ? "scionRemoteProfile" : messageAgent ? "agentDetailPanel" : "profilePreview")} ${name}`}
          onClick={(event) => {
            if (messageAgent && onOpenAgentDetail) {
              onOpenAgentDetail(messageAgent, event.currentTarget);
              return;
            }
            onPreviewUser(user, event.currentTarget);
          }}
        >
          <AgentAvatarContent avatar={avatar} fallback={fallback} />
        </button>
      ) : (
        <div className={`thread-message-avatar ${avatarLayoutStyles["thread-message-avatar"]}`} aria-hidden="true">
          <AgentAvatarContent avatar={avatar} fallback={fallback} />
        </div>
      )}
      <div className="thread-message-main">
        <div className={`message-meta ${messageLayoutStyles["message-meta"]}`}>
          <span
            className={`message-author ${messageLayoutStyles["message-author"]} ${relay ? relayStyles.author : ""}`}
          >
            {relay ? (
              <>
                <bdi>{name}</bdi>
                <RelaySource identity={relay} t={t} />
              </>
            ) : (
              name
            )}
          </span>
          {progressControls?.messageMeta}
          <MessageTimestamp parts={timestampParts} />
        </div>
        {(message.content || messageResources(message.metadata).length > 0) &&
        !message.metadata?.image_generation &&
        !isVideoGeneration ? (
          <InlineAgentQuestion message={message} t={t} onSettled={onQuestionSettled}>
            <div className="thread-message-bubble">
              <MessageContent
                key={`${message.id}:${theme}`}
                content={message.content}
                message={message}
                allowLegacyToolFormat={Boolean(messageAgent)}
                agentFormatting={agentFormatting}
                chatTypography
                showTurnProgress={showTurnProgress}
                progressControls={progressControls}
                videoMessages={turnVideos}
                onCitationSelect={onCitationSelect}
                t={t}
              />
            </div>
          </InlineAgentQuestion>
        ) : null}
        {rateLimited && (
          <div className="mt-2 flex flex-wrap items-center gap-1 text-xs text-[var(--muted)]">
            <span>{t("scionThreadRateHelp")}</span>
            {onDraftRetry && (
              <Button size="sm" variant="secondaryGray" onClick={onDraftRetry}>
                {t("scionRetryDraft")}
              </Button>
            )}
            {(scionAgent || (messageAgent && onOpenAgentDetail)) && (
              <Button
                size="sm"
                variant="tertiaryColor"
                onClick={(event) => {
                  if (messageAgent && onOpenAgentDetail) onOpenAgentDetail(messageAgent, event.currentTarget);
                  else if (user) onPreviewUser(user, event.currentTarget);
                }}
              >
                {t(scionAgent ? "scionRemoteProfile" : "agentDetailPanel")}
              </Button>
            )}
          </div>
        )}
        <DiagnosticMessageAction metadata={message.metadata} t={t} />
        {isVideoGeneration && message.metadata?.image_generation ? (
          <ImageGenerationStatus message={message} t={t} />
        ) : null}
        {isVideoGeneration ? (
          <VideoGenerationCard message={message} t={t} onPreviewAttachment={onPreviewAttachment} />
        ) : (
          <ImageGenerationStatus
            message={message}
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
        <ConversationMessageActions
          roomID={roomID}
          attachments={isVideoGeneration ? undefined : message.attachments}
          leading={footer}
          showTokenUsage={showTurnProgress}
          metadata={message.metadata}
          className={conversationThreadsStyles["thread-message-actions"]}
          onForgetMemory={onForgetMemory}
          content={message.metadata?.image_generation ? null : message.content}
          image={message.metadata?.image_generation ? message.attachments?.find(isImageAttachment) : undefined}
          t={t}
        />
      </div>
    </div>
  );
}
