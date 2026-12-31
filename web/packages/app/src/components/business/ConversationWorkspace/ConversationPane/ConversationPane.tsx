import {
  insertComposerSegmentsAtSelection,
  parseComposerSegments,
  placeCaretAtEnd,
  renderComposerSegments,
} from "@/models/composer";
import type { ScionIssue } from "@/api/scionRooms";
import { ScionProgress } from "../ScionProgress";
import { parseTurnProgress } from "@/models/turnProgress";
import { conversationCompacting } from "@/models/contextCompaction";
import { conversationMemoryAgent } from "@/components/business/ConversationPane/useConversationMemory";
import { CloudPrivacyDialog } from "@/components/business/CloudPrivacyDialog";
import { CollaborationStatus } from "@/components/business/ConversationPane/CollaborationStatus";
import { usesCollaborationTranscript } from "@/models/collaborationTranscript";
import { localIdentitiesMatch } from "@/models/conversations";
import { resolveSteerTarget } from "@/models/steerTarget";
import { OutputTokenRate } from "@/components/business/ConversationPane/OutputTokenRate";
import { PendingTurnReplies } from "./PendingTurnReplies";
import { PendingMessageQueue } from "./PendingMessageQueue/PendingMessageQueue";
import { TaskConversationControls } from "../TaskConversationControls/TaskConversationControls";
import { WorkingTurnControls } from "@/components/business/ConversationPane/WorkingTurnControls";
import { turnParticipantBinding } from "@/models/turnWorkingParticipant";
import { useRoomCollaboration } from "./useRoomCollaboration";
import { ScionContext } from "@/components/business/ScionContext";
import { useContext, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { errorMessage } from "@/api/client";
import { useOptionalWorkspaceControllerContext } from "@/hooks/workspace";
import { stopRoomTask } from "@/api/tasks";
import {
  Conversation,
  type ConversationWorkingParticipant,
  type ConversationPaneProps,
  useConversationDraftEditorSync,
} from "@/components/business/ConversationPane";
import type { DocumentPreviewRequest } from "@/components/business/DocumentPreviewPanel";
import { ChatSidePanel, useChatTools } from "@/components/business/ChatSidePanel";
import { type CitationSelection } from "@/components/business/MessageContent";
import { AgentDetailSidePanel } from "@/components/business/AgentDetails";
import { normalizeAuthProviderName } from "@/models/agents";
import { hasPendingCloudTask } from "@/models/cloudTasks";
import {
  getConversationDescription,
  isDirectConversation,
  isScionGroup,
  isOnDemandConversation,
  roomType,
  RoomTypes,
  usesUnreadNotifications,
  userDisplayName,
} from "@/models/conversations";
import { RoomTaskDialog, RoomTaskReference } from "../RoomTaskDialog";
import { RoomTaskPanel } from "../RoomTaskPanel";
import { Settings } from "lucide-react";
import { IconButton, Tooltip } from "@/components/ui";
import { RoomMembersPanel } from "@/components/business/RoomMembersPanel";
import type { ReactNode } from "react";
import { useSearchParams } from "react-router-dom";
import { type IMMessage } from "@/models/conversations";
import { roomTaskParent, roomTaskMessageAnchors } from "@/models/roomTasks";
import { localizeAPIError } from "@/shared/i18n";
import { useRoomTasks } from "../useRoomTasks";
import {
  conversationActivityAgents,
  conversationActivityEntries,
  conversationWorkingParticipantsWithActivity,
} from "@/components/business/ConversationActivityPanel/conversationActivity";

type RoomTaskSlots = { taskPanel?: ReactNode; taskDialog?: ReactNode; taskFooter?: (message: IMMessage) => ReactNode };
function referenceIssue(props: ConversationPaneProps, issue: Pick<ScionIssue, "number" | "title">) {
  const editor = props.editorRef.current;
  const repository = props.conversation.scion_repository;
  if (!editor || editor.getAttribute("contenteditable") !== "true" || !repository) return;
  editor.focus();
  placeCaretAtEnd(editor);
  insertComposerSegmentsAtSelection([
    {
      type: "scion-reference",
      repository,
      objectType: "issue",
      objectID: String(issue.number),
      label: props.t("scionReferenceIssueLabel", { number: issue.number, title: issue.title }),
      url: `https://scion.opencsg.com/${repository.replace(/^user\//, "")}/issues/${issue.number}`,
    },
    { type: "text", text: " " },
  ]);
  editor.dispatchEvent(new Event("input", { bubbles: true }));
}
export function ConversationPane(props: ConversationPaneProps) {
  if (!props.conversation.is_direct && isOnDemandConversation(props.conversation)) {
    return <RoomTaskConversation key={props.conversation.id} {...props} />;
  }
  if (props.conversation.scion_repository)
    return (
      <ConversationPaneContent
        {...props}
        taskPanel={
          <RoomTaskPanel
            key={props.conversation.id}
            roomID={props.conversation.id}
            scionRoom={props.conversation}
            usersById={props.usersById}
            currentUserID={props.currentUserID}
            tasks={[]}
            loading={false}
            error=""
            t={props.t}
            onRefresh={() => {}}
            onSelectTask={() => {}}
            onReferenceIssue={(issue) => referenceIssue(props, issue)}
          />
        }
      />
    );
  return <ConversationPaneContent {...props} />;
}
function RoomTaskConversation(props: ConversationPaneProps) {
  const { conversation, t } = props;
  const query = useRoomTasks(conversation);
  const [params, setParams] = useSearchParams();
  const selected = params.get("task") ?? "";
  const trigger = useRef<HTMLElement | null>(null);
  const tasks = query.data ?? [];
  const anchors = roomTaskMessageAnchors(conversation.messages ?? [], conversation.manager_id ?? "");
  const open = (id: string, anchor?: HTMLElement) => {
    if (anchor) trigger.current = anchor;
    void query.refetch();
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.set("task", id);
      return next;
    });
  };
  const close = () =>
    setParams(
      (current) => {
        const next = new URLSearchParams(current);
        next.delete("task");
        return next;
      },
      { replace: true },
    );
  const footer = (message: IMMessage) => {
    const id = anchors.get(message.id ?? "");
    if (!id) return null;
    const parent = roomTaskParent(tasks, id);
    return (
      <RoomTaskReference
        compact
        taskID={parent?.id ?? id}
        task={parent}
        tasks={tasks}
        t={t}
        onOpen={(anchor) => open(parent?.id ?? id, anchor)}
      />
    );
  };
  return (
    <ConversationPaneContent
      {...props}
      taskFooter={footer}
      taskPanel={
        <RoomTaskPanel
          scionRoom={conversation.scion_repository ? conversation : undefined}
          roomID={conversation.id}
          currentUserID={props.currentUserID}
          tasks={tasks}
          loading={query.isLoading}
          refreshing={query.isFetching}
          error={query.isError ? localizeAPIError(query.error, t, t("tasksLoadFailed")) : ""}
          onRefresh={() => {
            void query.refetch();
          }}
          onSelectTask={open}
          onReferenceIssue={(issue) => referenceIssue(props, issue)}
          agents={props.agents ?? []}
          usersById={props.usersById}
          locale={props.locale}
          t={t}
        />
      }
      taskDialog={
        <RoomTaskDialog
          scionRoom={conversation.scion_repository ? conversation : undefined}
          roomID={conversation.id}
          roomTitle={conversation.title ?? conversation.id}
          messages={conversation.messages}
          onStop={async (parentID) => {
            try {
              await stopRoomTask(conversation.id, parentID);
            } finally {
              await query.refetch();
            }
          }}
          taskID={selected}
          tasks={tasks}
          loading={query.isLoading}
          error={query.isError ? localizeAPIError(query.error, t, t("tasksLoadFailed")) : ""}
          onClose={close}
          onRestoreFocus={() => trigger.current?.focus({ preventScroll: true })}
          t={t}
        />
      }
    />
  );
}
function ConversationPaneContent({
  conversation,
  activityActive = true,
  visibleMessages,
  currentUserID = "",
  usersById,
  agents = [],
  locale,
  t,
  theme,
  workingParticipants = [],
  selectedMessageCount,
  conversationMembers,
  showChannelTools,
  onToggleChannelTools,
  showToolCalls,
  onToggleToolCalls,
  channelToolsRef,
  messageListRef,
  hasNewMessages,
  isAwayFromBottom,
  onFollowLatest,
  onLoadOlder,
  messageOutline,
  onLocateMessage,
  onRetryHistory,
  historyError,
  editorRef,
  onPreviewUser,
  onDeleteRoom,
  onClearRoomMessages = (_id) => {},
  inviteActionLabel,
  onInviteAction,
  onNewTask,
  scionReferencePicker,
  mentionCandidates,
  mentionIndex,
  onApplyMention,
  slashCandidates = [],
  slashIndex = 0,
  slashContinuation,
  slashPickerLoading = false,
  slashPickerOpen = false,
  onApplySlashCandidate = (_name) => {},
  threadSlashCandidates = [],
  threadSlashIndex = 0,
  threadSlashContinuation,
  threadSlashPickerLoading = false,
  threadSlashPickerOpen = false,
  onApplyThreadSlashCandidate = (_name) => {},
  onDismissThreadSlashPicker = () => {},
  onSetThreadSlashIndex = (_index) => {},
  managerProfile,
  composerDisabledReason = "",
  threadComposerDisabledReason = "",
  authStatuses,
  authBusyProvider,
  onProviderLogin,
  resourceAgentID,
  onPickResources,
  onPickThreadResources,
  draftSegments,
  draftText,
  attachmentDrafts,
  quoteChips,
  onAddQuote,
  onRemoveQuote,
  removedAttachmentCount,
  removedAttachmentName,
  sendError,
  sendProgress,
  sendStatus,
  mentionableUsersByName,
  onSyncComposer,
  onComposerKeyDown,
  onComposerCompositionStart,
  onComposerCompositionEnd,
  onSendMessage,
  onSteerMessage,
  steerNotice,
  cloudSendConfirmation,
  onRetrySend,
  onStopSend,
  onUndoRemoveAttachment,
  onAddAttachments,
  onRemoveAttachment,
  onClearDraft,
  composerError,
  managerDirect,
  queueParticipantIDs = [],
  onRestoreQueuedMessage,
  onBeforeRestoreQueuedMessage,
  onRetrySaveDraft,
  onDismissDraftSaveError,
  messageActionBusy,
  messageActionFeedback,
  onMessageAction,
  onPreserveMessageAnchor = () => {},
  onOpenAgentDetail,
  activeThreadSelection,
  activeThreadView,
  threadLoading,
  threadError,
  threadDraftSegments,
  threadAttachmentDrafts,
  onOpenThread,
  onRestoreThread,
  onCloseThread,
  onThreadDraftChange,
  onThreadSlashQueryChange,
  onSendThreadReply,
  onStopWorkingTurn,
  onAddThreadAttachments,
  onRemoveThreadAttachment,
  agentDetailPanelProps,
  memberPanelProps,
  taskPanel,
  taskDialog,
  taskFooter,
}: ConversationPaneProps & RoomTaskSlots) {
  const taskEntry = useOptionalWorkspaceControllerContext()?.taskEntry;
  const description = getConversationDescription(conversation, currentUserID, usersById, locale, t);
  const managerProvider = normalizeAuthProviderName(managerProfile?.provider);
  const tools = useChatTools({
    conversation,
    currentUserID,
    agents,
    usersById,
    editorRef,
    t,
    hasRoomTasks: Boolean(taskPanel),
    onOpenTool: memberPanelProps?.onClose,
    suspended: Boolean(memberPanelProps),
  });
  const { openPreview, openActivity, openSources } = tools;
  const { closeTab } = tools.controller;
  const activeThreadRootID = activeThreadSelection?.rootID;
  const [clearMessagesDialogOpen, setClearMessagesDialogOpen] = useState(false);
  const [deleteRoomDialogOpen, setDeleteRoomDialogOpen] = useState(false);
  const [deleteRoomBusy, setDeleteRoomBusy] = useState(false);
  const [deleteRoomError, setDeleteRoomError] = useState("");
  const [compactionSubmission, setCompactionSubmission] = useState("");
  const compacting = conversationCompacting(conversation) || compactionSubmission === conversation.id;
  const composerDisabled = Boolean(composerDisabledReason) || compacting;
  const collaboration = usesCollaborationTranscript(conversation);
  const autonomous = collaboration && usesUnreadNotifications(conversation);
  const inherited = useContext(ScionContext);
  const collaborationActions = useRoomCollaboration({
    conversation,
    currentUserID,
    usersById,
    t,
    tools,
    draftSegments,
    disabled: composerDisabled || sendStatus === "sending" || !!conversation.archived,
    closeSettings: memberPanelProps?.onClose,
  });
  const scionActions = inherited ?? collaborationActions;
  const compactSettings = isScionGroup(conversation);
  const hasRoomSettings = collaboration && (autonomous || isOnDemandConversation(conversation));
  const mainMessages = useMemo(
    () => conversation.messages.filter((message) => !message.relates_to),
    [conversation.messages],
  );
  const activityAgents = useMemo(() => conversationActivityAgents(conversation, agents), [agents, conversation]);
  const showWorkingActivity = activityActive && workingParticipants.length > 0;
  const activityEntries = useMemo(() => {
    if (!showWorkingActivity) return [];
    return conversationActivityEntries(
      conversation.messages,
      activityAgents,
      conversation.members,
      usersById,
      autonomous,
    );
  }, [showWorkingActivity, activityAgents, autonomous, conversation.members, conversation.messages, usersById]);
  const workingParticipantsWithActivity = useMemo(
    () => conversationWorkingParticipantsWithActivity(workingParticipants, activityAgents, activityEntries, t),
    [activityAgents, activityEntries, workingParticipants, t],
  );
  const cloudAgentUserID = conversation.cloud_agent?.user_id;
  const pendingCloudReply =
    cloudAgentUserID && hasPendingCloudTask(conversation)
      ? {
          id: cloudAgentUserID,
          name: userDisplayName(cloudAgentUserID, usersById),
        }
      : null;

  const messageControls = useMemo(() => {
    const byMessage = new Map<string, ConversationWorkingParticipant>();
    const moved = new Set<ConversationWorkingParticipant>();
    const threadVisible =
      activeThreadRootID &&
      !agentDetailPanelProps &&
      !memberPanelProps &&
      tools.controller.state.open &&
      tools.controller.state.activeID === "thread";
    const threadMessages =
      threadVisible && activeThreadView?.root ? [activeThreadView.root, ...(activeThreadView.replies ?? [])] : [];
    for (const messages of [visibleMessages, threadMessages]) {
      if (!workingParticipantsWithActivity.length) break;
      for (const message of messages) {
        const binding = turnParticipantBinding(message, conversation.id, workingParticipantsWithActivity);
        if (!binding) continue;
        moved.add(binding.participant);
        const participant = binding.control;
        if (!message.id || !participant) continue;
        if (
          participant.outputTokensPerSecond ||
          participant.showContextUsage ||
          participant.contextUsage ||
          (participant.canStop && onStopWorkingTurn)
        ) {
          byMessage.set(message.id, participant);
        }
      }
    }
    return {
      byMessage,
      pendingReplies: workingParticipantsWithActivity.filter(
        (participant) => !moved.has(participant) && !participant.threadRootID,
      ),
      composerParticipants: workingParticipantsWithActivity.filter(
        (participant) => !moved.has(participant) && participant.threadRootID,
      ),
    };
  }, [
    activeThreadRootID,
    activeThreadView,
    agentDetailPanelProps,
    memberPanelProps,
    tools.controller.state.open,
    tools.controller.state.activeID,
    conversation.id,
    onStopWorkingTurn,
    visibleMessages,
    workingParticipantsWithActivity,
  ]);
  const roomTurns = workingParticipantsWithActivity.filter((participant) => !participant.threadRootID);
  // Steering targets the room manager's active turn. models/steerTarget owns
  // the rule so the composer, this pane and the controller cannot drift: in a
  // multi-agent room a worker turn is never silently steered.
  const steerTarget =
    conversation.cloud_agent || collaboration
      ? undefined
      : resolveSteerTarget(workingParticipantsWithActivity, conversation.manager_id, conversation.id);
  const stoppableParticipant =
    !conversation.cloud_agent &&
    onStopWorkingTurn &&
    !collaboration &&
    (isDirectConversation(conversation) || activityAgents.length === 1) &&
    roomTurns.length === 1 &&
    roomTurns[0].canStop &&
    (messageControls.pendingReplies.includes(roomTurns[0]) ||
      [...messageControls.byMessage.values()].includes(roomTurns[0]))
      ? roomTurns[0]
      : undefined;

  const renderTurnControls = useCallback(
    (message: IMMessage) => {
      const participant = messageControls.byMessage.get(message.id || "");
      return participant
        ? {
            messageMeta: (
              <OutputTokenRate
                key={participant.leaseID}
                rate={parseTurnProgress(message)?.status === "running" ? participant.outputTokensPerSecond : undefined}
                expiresAt={participant.outputRateExpiresAt}
                t={t}
              />
            ),
            header: (
              <>
                <WorkingTurnControls
                  participant={participant}
                  t={t}
                  onStop={participant === stoppableParticipant ? undefined : onStopWorkingTurn}
                  placement="message"
                />
              </>
            ),
          }
        : null;
    },
    [messageControls.byMessage, onStopWorkingTurn, stoppableParticipant, t],
  );

  useConversationDraftEditorSync(editorRef, draftSegments, t("remove"));

  useEffect(() => {
    setClearMessagesDialogOpen(false);
    setDeleteRoomDialogOpen(false);
    setDeleteRoomBusy(false);
    setDeleteRoomError("");
  }, [conversation.id]);

  const handleOpenActivityPanel = useCallback(
    (participant?: ConversationWorkingParticipant) => {
      onToggleChannelTools(false);
      memberPanelProps?.onClose();
      openActivity(participant?.activity?.entryID);
    },
    [onToggleChannelTools, openActivity, memberPanelProps],
  );

  const openCollaborationActivity = useCallback(
    (senderID?: string, turnID?: string, requestID?: string, messageID?: string) => {
      onToggleChannelTools(false);
      memberPanelProps?.onClose();
      const actor = senderID
        ? activityAgents.find((agent) => agent.identities.some((identity) => localIdentitiesMatch(identity, senderID)))
        : undefined;
      openActivity(undefined, actor?.id, turnID, requestID, messageID);
    },
    [activityAgents, memberPanelProps, onToggleChannelTools, openActivity],
  );

  const handlePreviewAttachment = useCallback(
    async (request: DocumentPreviewRequest, originTabID?: "files") => {
      if (agentDetailPanelProps && (await agentDetailPanelProps.onClose(false)) === false) return;
      onPreserveMessageAnchor(request.anchor);
      onToggleChannelTools(false);
      memberPanelProps?.onClose();
      openPreview(request, originTabID);
    },
    [agentDetailPanelProps, onPreserveMessageAnchor, onToggleChannelTools, openPreview, memberPanelProps],
  );

  const handleCloseThread = useCallback(() => {
    closeTab("thread");
    onCloseThread();
  }, [closeTab, onCloseThread]);

  const handleOpenCitation = useCallback(
    async (selection: CitationSelection) => {
      if (agentDetailPanelProps && (await agentDetailPanelProps.onClose(false)) === false) return;
      onPreserveMessageAnchor(selection.anchor);
      onToggleChannelTools(false);
      memberPanelProps?.onClose();
      openSources(selection);
    },
    [agentDetailPanelProps, onPreserveMessageAnchor, onToggleChannelTools, openSources, memberPanelProps],
  );

  const handleOpenClearMessagesDialog = useCallback(() => {
    onToggleChannelTools(false);
    setClearMessagesDialogOpen(true);
  }, [onToggleChannelTools]);

  const handleOpenDeleteRoomDialog = useCallback(() => {
    onToggleChannelTools(false);
    setDeleteRoomError("");
    setDeleteRoomDialogOpen(true);
  }, [onToggleChannelTools]);

  const handleConfirmDeleteRoom = useCallback(async () => {
    setDeleteRoomBusy(true);
    setDeleteRoomError("");
    try {
      await onDeleteRoom(conversation.id);
      setDeleteRoomDialogOpen(false);
    } catch (err) {
      setDeleteRoomError(localizeAPIError(err, t, errorMessage(err, t("deleteRoomFailed"))));
    } finally {
      setDeleteRoomBusy(false);
    }
  }, [conversation.id, onDeleteRoom, t]);

  const threadPanel =
    !conversation.cloud_agent && activeThreadRootID ? (
      <Conversation.ThreadPanel
        scionRoom={conversation}
        collaboration={collaboration}
        workingParticipants={workingParticipantsWithActivity.filter(
          (participant) => participant.threadRootID === activeThreadRootID,
        )}
        onOpenCollaborationActivity={openCollaborationActivity}
        onStopWorkingTurn={onStopWorkingTurn}
        memoryAgentID={conversationMemoryAgent(conversation, agents, currentUserID, usersById)}
        currentUserID={currentUserID}
        resourceAgentID={resourceAgentID}
        onPickResources={onPickThreadResources}
        renderTurnControls={renderTurnControls}
        agents={agents}
        thread={activeThreadView}
        loading={threadLoading}
        error={threadError}
        fileScope={tools.fileScope}
        draftSegments={threadDraftSegments}
        attachmentDrafts={threadAttachmentDrafts}
        disabled={Boolean(threadComposerDisabledReason)}
        usersById={usersById}
        locale={locale}
        theme={theme}
        showToolCalls={showToolCalls}
        t={t}
        onClose={handleCloseThread}
        onDraftChange={onThreadDraftChange}
        onSlashQueryChange={onThreadSlashQueryChange}
        onAddAttachments={onAddThreadAttachments}
        onRemoveAttachment={onRemoveThreadAttachment}
        onOpenAgentDetail={onOpenAgentDetail}
        threadSlashCandidates={threadSlashCandidates}
        threadSlashIndex={threadSlashIndex}
        threadSlashContinuation={threadSlashContinuation}
        threadSlashPickerLoading={threadSlashPickerLoading}
        threadSlashPickerOpen={threadSlashPickerOpen}
        onApplyThreadSlashCandidate={onApplyThreadSlashCandidate}
        onDismissThreadSlashPicker={onDismissThreadSlashPicker}
        onSetThreadSlashIndex={onSetThreadSlashIndex}
        mentionableUsers={conversationMembers}
        onPreviewUser={onPreviewUser}
        onPreviewAttachment={handlePreviewAttachment}
        onCitationSelect={handleOpenCitation}
        onSend={onSendThreadReply}
        pendingQueue={queueParticipantIDs.map((participantID) => (
          <PendingMessageQueue
            key={`thread-${participantID}`}
            participantID={participantID}
            roomID={conversation.id}
            threadRootID={activeThreadRootID}
            inThread
            t={t}
            onRestore={onRestoreQueuedMessage}
            onBeforeRestore={onBeforeRestoreQueuedMessage}
          />
        ))}
      />
    ) : null;
  const collaborationStatus = collaboration ? (
    <CollaborationStatus
      roomID={conversation.id}
      messages={mainMessages}
      scionRoom={conversation.scion_remote_members?.length ? conversation : undefined}
      participants={[...roomTurns, ...messageControls.composerParticipants]}
      agents={agents}
      usersById={usersById}
      t={t}
      onOpenActivity={openCollaborationActivity}
      onStop={onStopWorkingTurn}
    />
  ) : undefined;
  const agentDetailPanel = agentDetailPanelProps ? <AgentDetailSidePanel {...agentDetailPanelProps} /> : null;

  return (
    <ScionContext.Provider value={scionActions}>
      {taskDialog}
      {scionActions?.detail}
      {conversation.cloud_agent && conversation.cloud_agent.provider !== "scion" && cloudSendConfirmation ? (
        <CloudPrivacyDialog
          agentName={usersById.get(conversation.cloud_agent.user_id)?.name || t("agentPlazaCloud")}
          confirmation={cloudSendConfirmation}
          t={t}
        />
      ) : null}
      <Conversation.Header
        channelToolsRef={channelToolsRef}
        conversation={conversation}
        conversationMembers={conversationMembers}
        currentUserID={currentUserID}
        usersById={usersById}
        description={description}
        roomSettings={
          hasRoomSettings ? (
            <Tooltip content={t("collaborationRoomSettings")} contentProps={{ side: "bottom" }}>
              <IconButton
                icon={<Settings />}
                iconSize={compactSettings ? 16 : 18}
                markClassName="icon-button-mark"
                className={compactSettings ? "room-settings-trigger" : "icon-button"}
                size={compactSettings ? "sm" : "lg"}
                variant={compactSettings ? "tertiaryGray" : "secondaryGray"}
                active={Boolean(memberPanelProps)}
                aria-expanded={Boolean(memberPanelProps)}
                label={t("collaborationRoomSettings")}
                onClick={memberPanelProps?.onClose ?? onInviteAction}
              />
            </Tooltip>
          ) : undefined
        }
        headerAccessory={conversation.cloud_agent ? undefined : tools.toolbar}
        inviteActionLabel={inviteActionLabel}
        selectedMessageCount={selectedMessageCount}
        selectedVisibleMessageCount={visibleMessages.length}
        showChannelTools={!conversation.cloud_agent && showChannelTools}
        showInviteAction={!hasRoomSettings && !isDirectConversation(conversation)}
        showChannelToolsAction={false}
        memberManagementOpen={Boolean(memberPanelProps)}
        showMemberListAction={false}
        showToolCalls={showToolCalls}
        t={t}
        onClearMessages={handleOpenClearMessagesDialog}
        onDeleteRoom={handleOpenDeleteRoomDialog}
        onInviteAction={memberPanelProps?.onClose ?? onInviteAction}
        onPreviewUser={onPreviewUser}
        onToggleChannelTools={onToggleChannelTools}
        onToggleToolCalls={onToggleToolCalls}
      />

      <Conversation.MessageList
        progressSlot={
          roomType(conversation) === RoomTypes.scion &&
          conversation.scion_repository &&
          !conversation.is_direct &&
          !conversation.flow && (
            <ScionProgress
              key={`scion-progress-${conversation.id}`}
              room={conversation}
              users={usersById}
              currentUserID={currentUserID}
              t={t}
              activity={openCollaborationActivity}
              prepareRetry={
                conversation.archived || composerDisabled || draftSegments.length || !usersById
                  ? undefined
                  : (sender) => {
                      const editor = editorRef.current;
                      const user = usersById.get(sender);
                      if (
                        !editor ||
                        !user ||
                        !conversation.members.includes(sender) ||
                        parseComposerSegments(editor).length
                      )
                        return;
                      renderComposerSegments(editor, [
                        { type: "mention", userId: sender, userName: user.name || sender },
                        { type: "text", text: " " + t("scionResumeStep") },
                      ]);
                      placeCaretAtEnd(editor);
                      onSyncComposer();
                    }
              }
            />
          )
        }
        footerSlot={
          !collaboration && (pendingCloudReply || messageControls.pendingReplies.length) ? (
            <PendingTurnReplies
              participants={pendingCloudReply ? [pendingCloudReply] : messageControls.pendingReplies}
              stoppableInComposer={stoppableParticipant}
              agents={agents}
              usersById={usersById}
              t={t}
              onAction={conversation.cloud_agent ? undefined : handleOpenActivityPanel}
              onStop={onStopWorkingTurn}
            />
          ) : undefined
        }
        renderTurnControls={renderTurnControls}
        renderMessageFooter={taskFooter}
        agents={agents}
        conversation={conversation}
        currentUserID={currentUserID}
        emptyStateSlot={false}
        locale={locale}
        messageActionBusy={messageActionBusy}
        messageActionFeedback={messageActionFeedback}
        messageListRef={messageListRef}
        hasNewMessages={hasNewMessages}
        isAwayFromBottom={isAwayFromBottom}
        onFollowLatest={onFollowLatest}
        onLoadOlder={onLoadOlder}
        messageOutline={messageOutline}
        onLocateMessage={onLocateMessage}
        onRetryHistory={onRetryHistory}
        historyError={historyError}
        t={t}
        theme={theme}
        usersById={usersById}
        visibleMessages={visibleMessages}
        onMessageAction={onMessageAction}
        onOpenAgentDetail={onOpenAgentDetail}
        onOpenThread={(message) => {
          memberPanelProps?.onClose();
          return onOpenThread(message);
        }}
        onPreviewUser={onPreviewUser}
        onPreviewAttachment={handlePreviewAttachment}
        onCitationSelect={handleOpenCitation}
        // No composer to send with means no quote action; the menu keeps copy
        // rather than showing a button whose result can never leave the page.
        onQuoteSelection={composerDisabled ? undefined : onAddQuote}
      />

      {queueParticipantIDs.map((participantID) => (
        <PendingMessageQueue
          key={participantID}
          participantID={participantID}
          roomID={conversation.id}
          threadRootID=""
          t={t}
          onRestore={onRestoreQueuedMessage}
          onBeforeRestore={onBeforeRestoreQueuedMessage}
        />
      ))}

      <Conversation.Composer
        speechRoomID={conversation.id}
        statusSlot={collaborationStatus}
        textOnly={Boolean(conversation.cloud_agent)}
        resourceAgentID={resourceAgentID}
        onPickResources={onPickResources}
        fileScope={conversation.cloud_agent ? undefined : tools.fileScope}
        authBusyProvider={authBusyProvider}
        authStatuses={authStatuses}
        composerDisabled={composerDisabled}
        composerDisabledReason={compacting ? t("contextCompacting") : composerDisabledReason}
        composerError={composerError}
        managerDirect={managerDirect}
        onRetrySaveDraft={onRetrySaveDraft}
        onDismissDraftSaveError={onDismissDraftSaveError}
        draftSegments={draftSegments}
        draftText={draftText}
        attachmentDrafts={attachmentDrafts}
        quoteChips={quoteChips}
        onRemoveQuote={onRemoveQuote}
        removedAttachmentCount={removedAttachmentCount}
        removedAttachmentName={removedAttachmentName}
        sendError={sendError}
        sendProgress={sendProgress}
        sendStatus={sendStatus}
        editorRef={editorRef}
        managerProfile={managerProfile}
        managerProvider={managerProvider}
        {...scionReferencePicker}
        mentionCandidates={mentionCandidates}
        mentionIndex={mentionIndex}
        mentionableUsersByName={mentionableUsersByName}
        slashCandidates={slashCandidates}
        slashIndex={slashIndex}
        slashContinuation={slashContinuation}
        slashPickerLoading={slashPickerLoading}
        slashPickerOpen={slashPickerOpen}
        t={t}
        toolbar={
          <TaskConversationControls
            conversation={conversation}
            participants={workingParticipantsWithActivity}
            agents={agents}
            t={t}
            onNewTask={onNewTask}
            cloudSendDisabled={composerDisabled}
            onCompactingChange={(busy) => setCompactionSubmission(busy ? conversation.id : "")}
            onCompactionAccepted={onFollowLatest}
          />
        }
        hideWorkingContextUsage
        stoppableParticipant={stoppableParticipant}
        workingParticipants={conversation.cloud_agent || collaboration ? [] : messageControls.composerParticipants}
        steerTarget={steerTarget}
        onApplyMention={onApplyMention}
        onApplySlashCandidate={onApplySlashCandidate}
        onAddAttachments={conversation.cloud_agent?.provider === "scion" ? undefined : onAddAttachments}
        onComposerCompositionEnd={onComposerCompositionEnd}
        onComposerCompositionStart={onComposerCompositionStart}
        onComposerKeyDown={onComposerKeyDown}
        onProviderLogin={onProviderLogin}
        onPreviewAttachment={handlePreviewAttachment}
        onRetrySend={onRetrySend}
        onSendMessage={onSendMessage}
        onSteerMessage={onSteerMessage}
        steerNotice={steerNotice}
        onStopSend={onStopSend}
        onUndoRemoveAttachment={onUndoRemoveAttachment}
        onStopWorkingTurn={onStopWorkingTurn}
        onRemoveAttachment={onRemoveAttachment}
        onClearDraft={onClearDraft}
        onSyncComposer={onSyncComposer}
        onWorkingAction={handleOpenActivityPanel}
      />
      {agentDetailPanel}
      {memberPanelProps ? (
        <RoomMembersPanel
          key={`members:${conversation.id}`}
          {...memberPanelProps}
          collaborationGuide={
            hasRoomSettings
              ? {
                  value: conversation.collaboration_guide ?? "",
                  onSave:
                    taskEntry && !conversation.archived
                      ? (guide) => taskEntry.patch(conversation.id, { collaboration_guide: guide })
                      : undefined,
                }
              : undefined
          }
          coordinator={
            roomType(conversation) === RoomTypes.scion
              ? {
                  id: conversation.coordinator_id ?? conversation.flow?.stages[0]?.owner ?? "",
                  repository: conversation.scion_repository ?? "",
                  onChange:
                    taskEntry && !conversation.archived
                      ? (id) => taskEntry.patch(conversation.id, { coordinator_id: id })
                      : undefined,
                  instructions: conversation.coordinator_default_instructions
                    ? {
                        value: conversation.coordinator_instructions ?? "",
                        defaultValue: conversation.coordinator_default_instructions,
                        onSave:
                          taskEntry && !conversation.archived
                            ? (value) => taskEntry.patch(conversation.id, { coordinator_instructions: value })
                            : undefined,
                      }
                    : undefined,
                }
              : undefined
          }
        />
      ) : null}
      <ChatSidePanel
        key={conversation.id}
        controller={tools.controller}
        fileScope={tools.fileScope}
        conversation={conversation}
        agents={agents}
        usersById={usersById}
        locale={locale}
        t={t}
        onReference={tools.onReference}
        onScionFileReference={tools.onScionFileReference}
        onPreview={(item) => handlePreviewAttachment({ items: [item], index: 0 }, "files")}
        onSources={handleOpenCitation}
        onCollapse={tools.collapse}
        activeThreadSelection={activeThreadSelection}
        threadPanel={threadPanel}
        roomTasksPanel={taskPanel}
        activityActive={activityActive}
        suspended={Boolean(memberPanelProps)}
        onThreadSelect={(rootID) => {
          if (onRestoreThread) {
            void onRestoreThread(rootID);
            return;
          }
          const message = conversation.messages.find((item) => item.id === rootID);
          if (message) void onOpenThread(message);
        }}
        onThreadClose={onCloseThread}
      />

      <Conversation.RoomDangerConfirmDialog
        cancelLabel={t("cancel")}
        closeLabel={t("close")}
        confirmLabel={t("clearRoomMessagesConfirm")}
        description={t("clearRoomMessagesAgentScopeHint")}
        open={clearMessagesDialogOpen}
        title={t("clearRoomMessages")}
        onConfirm={() => {
          setClearMessagesDialogOpen(false);
          onClearRoomMessages(conversation.id);
        }}
        onOpenChange={setClearMessagesDialogOpen}
      />
      {!isDirectConversation(conversation) ? (
        <Conversation.RoomDangerConfirmDialog
          busy={deleteRoomBusy}
          cancelLabel={t("cancel")}
          closeLabel={t("close")}
          confirmLabel={t("deleteRoomConfirm")}
          description={t("deleteRoomConfirmBody")}
          error={deleteRoomError}
          open={deleteRoomDialogOpen}
          title={t("deleteRoom")}
          onConfirm={handleConfirmDeleteRoom}
          onOpenChange={(open) => {
            setDeleteRoomDialogOpen(open);
            if (!open) {
              setDeleteRoomError("");
            }
          }}
        />
      ) : null}
    </ScionContext.Provider>
  );
}
