import type { MessageOutlineEntry } from "@/models/conversations";
import type { CloudSendConfirmation } from "@/components/business/CloudPrivacyDialog";
import type { ResourceSnapshot } from "@/models/conversationResources";
import type { TaskConfiguration } from "@/models/taskConfiguration";
import type { SkillContinuation } from "@/models/slashCommands";
import type { ContextUsage } from "@/models/modelMetadata";
import type { Dispatch, KeyboardEvent as ReactKeyboardEvent, RefObject, SetStateAction } from "react";
import type { CLIProxyAuthStatusMap } from "@/hooks/workspace/useCLIProxyAuthStatuses";
import type { AgentDetailSidePanelProps } from "@/hooks/workspace/types";
import type { DocumentPreviewRequest } from "@/components/business/DocumentPreviewPanel";
import type { RoomMembersPanelProps } from "@/components/business/RoomMembersPanel";
import type { AgentLike, AgentProfileLike } from "@/models/agents";
import type { AttachmentDraft, ComposerAttachmentDraft } from "@/models/attachments";
import type { ComposerMentionUser, ComposerSegment } from "@/models/composer";
import type { QuoteChip, QuoteSource } from "@/models/composerQuotes";
import type { ComposerFileReference } from "@/models/fileReferences";
import type {
  IMConversation,
  IMMessage,
  IMUser,
  LocaleCode,
  ParticipantWorkStage,
  ThreadView,
  TranslateFn,
  UsersById,
} from "@/models/conversations";
import type { SlashPickerCandidate } from "@/models/slashCommands";
import type { ThemeMode } from "@/shared/theme/theme";
import type { MessageAction, MessageActionFeedback, MessageLike } from "@/components/business/MessageContent/types";
import type { ParticipantQueueItem } from "@/api/participantQueue";

export type BooleanStateSetter = Dispatch<SetStateAction<boolean>>;
export type MentionPickerUser = ComposerMentionUser &
  Pick<IMUser, "avatar" | "role"> & { fileReference?: ComposerFileReference };
export type VoidOrPromise = void | Promise<void>;

export const ConversationWorkingActions = {
  editing: "editing",
  generatingReply: "generating_reply",
  preparingReply: "preparing_reply",
  reading: "reading",
  replying: "replying",
  running: "running",
  searching: "searching",
  thinking: "thinking",
  usingTool: "using_tool",
  waiting: "waiting",
} as const;

export type ComposerSendStatus = "failed" | "idle" | "sending";

export type ConversationWorkingAction = (typeof ConversationWorkingActions)[keyof typeof ConversationWorkingActions];

export type ConversationWorkingParticipant = {
  outputTokensPerSecond?: number;
  outputRateExpiresAt?: number;
  contextUsage?: ContextUsage;
  contextUsageEpoch?: number;
  showContextUsage?: boolean;
  activity?: {
    action: ConversationWorkingAction;
    entryID?: string;
    summary?: string;
    toolName?: string;
    updatedAt?: string;
  };
  activityAfter?: string;
  canStop?: boolean;
  id: string;
  leaseID?: string;
  name: string;
  participantID?: string;
  requestID?: string;
  threadRootID?: string;
  roomID?: string;
  stopError?: string;
  stopSending?: boolean;
  stopping?: boolean;
  thinkingText?: string;
  thinkingTruncated?: boolean;
  workStage?: ParticipantWorkStage;
};

export type ConversationPaneProps = {
  activityActive?: boolean;
  cloudSendConfirmation?: CloudSendConfirmation | null;
  memberPanelProps?: RoomMembersPanelProps | null;
  activeThreadRootID?: string;
  activeThreadView?: ThreadView | null;
  agents?: AgentLike[];
  authBusyProvider: string;
  authStatuses: CLIProxyAuthStatusMap;
  channelToolsRef: RefObject<HTMLDivElement | null>;
  composerError: string;
  managerDirect?: boolean;
  queueParticipantIDs?: string[];
  onRestoreQueuedMessage?: (item: ParticipantQueueItem) => void;
  onBeforeRestoreQueuedMessage?: (item: ParticipantQueueItem) => boolean;
  conversation: IMConversation;
  conversationMembers: IMUser[];
  currentUserID?: string;
  resourceAgentID?: string;
  onPickResources?: (resources: ResourceSnapshot[]) => void;
  onPickThreadResources?: (resources: ResourceSnapshot[]) => void;
  draftSegments: ComposerSegment[];
  draftText: string;
  attachmentDrafts?: ComposerAttachmentDraft[];
  quoteChips?: readonly QuoteChip[];
  /** Attach an excerpt quoted from the transcript to the composer. */
  onAddQuote?: (source: QuoteSource) => void;
  onRemoveQuote?: (id: string) => void;
  removedAttachmentCount?: number;
  removedAttachmentName?: string;
  sendError?: string;
  sendProgress?: number;
  sendStatus?: ComposerSendStatus;
  editorRef: RefObject<HTMLDivElement | null>;
  inviteActionLabel: string;
  locale: LocaleCode;
  logAgent?: AgentLike | null;
  managerProfile?: AgentProfileLike | null;
  composerDisabledReason?: string;
  threadComposerDisabledReason?: string;
  memberMenuRef: RefObject<HTMLDivElement | null>;
  mentionCandidates: MentionPickerUser[];
  mentionIndex: number;
  mentionableUsersByName: Map<string, ComposerMentionUser>;
  messageActionBusy: string;
  messageActionFeedback: MessageActionFeedback;
  messageListRef: RefObject<HTMLElement | null>;
  hasNewMessages?: boolean;
  isAwayFromBottom?: boolean;
  memberActionBusyID?: string;
  memberActionError?: string;
  onApplyMention: (user: MentionPickerUser) => void;
  onApplySlashCandidate?: (name: string) => void;
  onApplyThreadSlashCandidate?: (name: string) => void;
  onAddAttachments?: (files: File[]) => void;
  onAddThreadAttachments?: (files: File[]) => void;
  onClearRoomMessages?: (id: string) => VoidOrPromise;
  onClearMemberActionError?: () => void;
  onCloseThread: () => void;
  onComposerCompositionEnd: () => void;
  onComposerCompositionStart: () => void;
  onComposerKeyDown: (event: ReactKeyboardEvent<HTMLElement>) => void;
  onDeleteRoom: (id: string) => VoidOrPromise;
  onDismissThreadSlashPicker?: () => void;
  onInviteAction: () => void;
  onNewTask?: (agentID?: string, configuration?: TaskConfiguration) => void;
  onMessageAction: (action: MessageAction, message?: MessageLike | null) => VoidOrPromise;
  onPreserveMessageAnchor?: (anchor?: HTMLElement | null) => void;
  onFollowLatest?: () => void;
  onLoadOlder?: () => void;
  messageOutline?: MessageOutlineEntry[];
  onLocateMessage?: (id: string, signal: AbortSignal) => Promise<void>;
  onRetryHistory?: () => void;
  historyError?: boolean;
  onOpenAgentDetail?: (agent: AgentLike, anchor: HTMLElement) => VoidOrPromise;
  onRestoreThread?: (rootID: string) => VoidOrPromise;
  onOpenThread: (message: IMMessage) => VoidOrPromise;
  onRemoveMember?: (memberID: string) => VoidOrPromise;
  onRemoveAttachment?: (id: string) => void;
  onClearDraft?: () => void;
  onRemoveThreadAttachment?: (id: string) => void;
  onPreviewUser: (user: IMUser, anchor: HTMLElement) => void;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
  onProviderLogin: (provider: string) => VoidOrPromise;
  onRetrySend?: () => VoidOrPromise;
  onRetrySaveDraft?: () => void;
  onDismissDraftSaveError?: () => void;
  onSendMessage: () => VoidOrPromise;
  onStopSend?: () => void;
  onUndoRemoveAttachment?: () => void;
  onStopWorkingTurn?: (participant: ConversationWorkingParticipant) => VoidOrPromise;
  onSendThreadReply: () => VoidOrPromise;
  onSetThreadSlashIndex?: (index: number) => void;
  onSyncComposer: () => void;
  onThreadDraftChange: (segments: ComposerSegment[]) => void;
  onThreadSlashQueryChange?: (query: string | null) => void;
  onToggleChannelTools: BooleanStateSetter;
  onToggleMemberList: BooleanStateSetter;
  onToggleToolCalls: BooleanStateSetter;
  selectedMessageCount: number;
  showChannelTools: boolean;
  showMemberList: boolean;
  showToolCalls: boolean;
  slashCandidates?: SlashPickerCandidate[];
  slashIndex?: number;
  slashContinuation?: SkillContinuation;
  slashPickerLoading?: boolean;
  slashPickerOpen?: boolean;
  t: TranslateFn;
  theme: ThemeMode;
  threadDraftSegments: ComposerSegment[];
  threadAttachmentDrafts?: AttachmentDraft[];
  threadError: string;
  threadLoading: boolean;
  threadSlashCandidates?: SlashPickerCandidate[];
  threadSlashIndex?: number;
  threadSlashContinuation?: SkillContinuation;
  threadSlashPickerLoading?: boolean;
  threadSlashPickerOpen?: boolean;
  usersById: UsersById;
  visibleMessages: IMMessage[];
  workingParticipants?: ConversationWorkingParticipant[];
  agentDetailPanelProps?: AgentDetailSidePanelProps | null;
};
