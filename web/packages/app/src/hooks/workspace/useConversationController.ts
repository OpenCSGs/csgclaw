import { matchAgentSkillShorthand } from "@/api/agentResources";
import type { QueuedRestoreDraft, QueuedRestorePlan } from "@/components/business/ConversationPane/types";
import { scionRecipientIDs } from "@/models/scion";
import { createUUID } from "@/shared/lib/uuid";
import { CANONICAL_MANAGER_AGENT_ID } from "@/shared/constants/agents";
import { usePersistedComposerDraft } from "@/hooks/usePersistedComposerDraft";
import {
  composerDraftKey,
  isStoredComposerSegment,
  getComposerDraft,
  subscribeToComposerDraft,
} from "@/shared/storage/composerDrafts";
import { cloudResourceScope } from "@/models/cloudResourceScope";
import { usesCollaborationTranscript } from "@/models/collaborationTranscript";
import { resolveSteerTarget } from "@/models/steerTarget";
import { useCloudSendConsent } from "./useCloudSendConsent";
import { isCSGClawPublishedAgent, withCloudAgentAvatars } from "@/models/cloudAgents";
import { useConversationMessageSync } from "./useConversationMessageSync";
import { useQueryClient } from "@tanstack/react-query";
import { workspaceQueryKeys } from "./workspaceQueries";
import {
  isManagementSlashCommand,
  normalizeSlashShorthandForPayload,
  slashShorthandCandidate,
} from "@/models/slashCommands";
export { normalizeSlashShorthandForPayload, slashSkillCommandText } from "@/models/slashCommands";
import {
  resourcesMatchAgent,
  addResources,
  canSendComposer,
  canSendResources,
  resourceMessageInput,
  resourceSegment,
  type ResourceReference,
  type ResourceSnapshot,
} from "@/models/conversationResources";
import { effectiveConversationProfile } from "@/models/taskConfiguration";
import { isResourceSnapshot } from "@/models/agentResources";
import { composerFileReferences } from "@/models/composer";
import { useSlashSelection } from "./useSlashSelection";
import { useSearchMessageNavigation } from "./useSearchMessageNavigation";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent } from "react";
import { apiErrorCode, errorMessage } from "@/api/client";
import {
  clearRoomMessagesRequest,
  deleteRoomRequest,
  fetchThreadRequest,
  inviteRoomUsersRequest,
  removeRoomUserRequest,
  sendMessageRequest,
  steerMessageRequest,
} from "@/api/im";
import { type ParticipantQueueItem } from "@/api/participantQueue";
import { announcePendingQueueItem } from "@/shared/pendingQueueEvents";
import { useInfiniteAgentSkills } from "./useInfiniteAgentSkills";
import {
  agentMatchesUser,
  appendMessageToData,
  appendReplyToThreadView,
  removeAttachmentFromThreadView,
  buildUsersById,
  applyThreadToData,
  conversationThreadViews,
  isDirectConversation,
  RoomTypes,
  isThreadReply,
  isToolCallMessage,
  localIdentitiesMatch,
  roomExternalMessageCandidates,
  roomInviteCandidates,
  participantIDForLocalIdentity,
  removeConversationFromData,
  resolveConversationUser,
  resolveUserByLocalIdentity,
  THREAD_RELATION_TYPE,
  threadKey,
  threadMessageKey,
  threadHasReplies,
  threadViewKey,
  upsertConversationInData,
} from "@/models/conversations";
import {
  areComposerSegmentsEqual,
  type ComposerSegment,
  getMentionCandidates,
  getComposerMentionState,
  getComposerScionReferenceState,
  getComposerSlashQueryAtSelection,
  composerSegmentsFromMessageContent,
  insertComposerLineBreak,
  indexComposerMentionNames,
  isComposerKeyboardEventComposing,
  parseComposerSegments,
  placeCaretAtEnd,
  normalizeComposerSegmentsForDisplay,
  normalizeComposerSegments,
  removeAdjacentMentionToken,
  renderComposerSegments,
  updateComposerResourceLabels,
  replaceComposerSlashWithSegments,
  replaceScionReferenceQueryWithToken,
  replaceMentionQueryWithToken,
  segmentsToPlainText,
  serializeComposerSegments,
  updateDrafts,
} from "@/models/composer";
import {
  appendQuoteChip,
  canQuoteMore,
  createQuoteChip,
  quoteContextText,
  removeQuoteChip,
  withQuoteContext,
  type QuoteChip,
  type QuoteSource,
} from "@/models/composerQuotes";
import { WorkspacePaneTypes } from "@/models/routing";
import {
  agentOfflineReasonLabel,
  agentRecoveryMessage,
  isAgentRestartNeeded,
  agentSandboxEnabled,
  isAgentProfileDraftComplete,
  agentToDraft,
  agentProfileConfig,
  agentRuntimeState,
  isAgentLifecycleRunning,
  agentRuntimeKind,
  normalizeAuthProviderName,
  providerNeedsAuth,
  type AgentLike,
  type AgentProfileLike,
} from "@/models/agents";
import {
  attachmentSelectionError,
  createAttachmentDrafts,
  selectAttachmentFiles,
  selectComposerAttachmentFiles,
  hasAttachmentFile,
  mergeComposerAttachments,
  type ComposerAttachmentDraft,
  type AttachmentDraft,
} from "@/models/attachments";
import { fetchWorkspaceDirectory } from "@/api/chatFiles";
import { scionRepositories, searchScionReferences, type ScionReference } from "@/api/scionRooms";
import {
  roomFileResolver,
  isLocalDocument,
  directMentionSegments,
  markDirectFiles,
  prepareDirectFiles,
} from "@/models/directFiles";
import {
  builtinSlashCommandNames,
  suggestedSlashCommandNames,
  slashCommandLabel,
  parseSlashCommand,
  startsWithSlashCommand,
  type SlashSkillOption,
} from "@/models/slashCommands";
import { localizeAPIError } from "@/shared/i18n";
import type {
  IMConversation,
  IMMessage,
  IMServerEvent,
  IMUser,
  ThreadSelection,
  ThreadView,
} from "@/models/conversations";
import type { SlashPickerCandidate } from "@/models/slashCommands";
import { useAttachmentWarning } from "./useAttachmentWarning";
import type { UseConversationControllerArgs } from "./types";
import { messageListScrollKey, useMessageListAutoScroll } from "./useMessageListAutoScroll";
import { handleSlashPickerNavigation } from "@/components/business/ConversationPane";
import { useChatSidePanel } from "@/components/business/ChatSidePanel";
import { modelProviderConfigUsesOpenCSG } from "@/models/modelProviders";
import { isOpenCSGRuntimeAuthenticationError } from "./useOpenCSGAuthGuard";

type ComposerMentionState = {
  endOffset: number;
  query: string;
  startOffset: number;
  textNode: Node;
};

function readConversationDraft(stored: Record<string, unknown>): ComposerSegment[] {
  return Array.isArray(stored.segments) ? stored.segments.filter(isStoredComposerSegment) : [];
}

function serializeConversationDraft(segments: ComposerSegment[]) {
  const normalized = normalizeComposerSegments(segments);
  return normalized.length ? { segments: normalized } : null;
}
type DraftsByThreadKey = Record<string, ComposerSegment[]>;
type AttachmentDraftsByKey = Record<string, AttachmentDraft[]>;
type QuoteChipsByConversationId = Record<string, QuoteChip[]>;

/** Stable empty list so a conversation without quotes keeps the same identity. */
const emptyQuoteChips: QuoteChip[] = [];
type ComposerErrorsByKey = Record<string, string>;
type ComposerSendState = {
  error: string;
  progress: number;
  status: "failed" | "idle" | "sending";
};
type ComposerSendStatesByKey = Record<string, ComposerSendState>;
type PendingClientMessage = {
  fingerprint: string;
  id: string;
};
type RemovedAttachment = {
  draft: ComposerAttachmentDraft;
  index: number;
};
type RemovedAttachmentBatch = {
  attachments: RemovedAttachment[];
  removedAt: number;
};
type RemovedAttachmentsByKey = Record<string, RemovedAttachmentBatch>;

const idleComposerSendState: ComposerSendState = {
  error: "",
  progress: 0,
  status: "idle",
};

function messageFingerprint(
  content: string,
  attachments: readonly AttachmentDraft[],
  refs: readonly ResourceReference[] = [],
): string {
  return JSON.stringify([
    content,
    refs,
    attachments.map(({ file }) => [file.name, file.size, file.lastModified, file.type]),
  ]);
}

function clearQuotesForConversation(
  current: QuoteChipsByConversationId,
  conversationID: string,
): QuoteChipsByConversationId {
  if (!current[conversationID]) return current;
  const { [conversationID]: _quotes, ...rest } = current;
  return rest;
}

/**
 * Remove only the chips whose ids left with one message. Chips added while the
 * request was in flight are kept; an unchanged list falls back to the original
 * state so React skips the re-render.
 */
function removeQuoteChipIDs(
  current: QuoteChipsByConversationId,
  conversationID: string,
  ids: readonly string[],
): QuoteChipsByConversationId {
  const chips = current[conversationID];
  if (!chips || ids.length === 0) return current;
  const spent = new Set(ids);
  const next = chips.filter((chip) => !spent.has(chip.id));
  if (next.length === chips.length) return current;
  return { ...current, [conversationID]: next };
}

function clearThreadDraftsForConversation(current: DraftsByThreadKey, conversationID: string): DraftsByThreadKey {
  const prefix = `${conversationID}:`;
  let changed = false;
  const next: DraftsByThreadKey = {};
  for (const [key, value] of Object.entries(current)) {
    if (key.startsWith(prefix)) {
      changed = true;
      continue;
    }
    next[key] = value;
  }
  return changed ? next : current;
}

function clearAttachmentDraftsForConversation(
  current: AttachmentDraftsByKey,
  conversationID: string,
): AttachmentDraftsByKey {
  const prefix = `${conversationID}:`;
  let changed = false;
  const next: AttachmentDraftsByKey = {};
  for (const [key, value] of Object.entries(current)) {
    if (key === conversationID || key.startsWith(prefix)) {
      changed = true;
      continue;
    }
    next[key] = value;
  }
  return changed ? next : current;
}

// mergeRestoredDraft decides between replacing the composer draft and keeping
// both. `captured` is the draft the withdraw was confirmed against. The live
// draft is re-parsed from storage on its way here, so the two arrays never share
// an identity even when nothing was touched: compare what they hold instead.
// Equal content means the user has not touched the draft, and the withdrawn
// payload replaces it. Anything else means they kept typing while the attachment
// download and the withdraw request were in flight, so their text has to survive
// above the restored one instead of being overwritten.
function sameDraftContent(live: readonly ComposerSegment[], captured: readonly unknown[] | undefined): boolean {
  if (!captured) {
    return false;
  }
  return areComposerSegmentsEqual(
    normalizeComposerSegments(live),
    normalizeComposerSegments(captured as readonly ComposerSegment[]),
  );
}

export function mergeRestoredDraft(
  live: ComposerSegment[],
  captured: readonly unknown[] | undefined,
  restored: ComposerSegment[],
): ComposerSegment[] {
  if (live.length === 0 || sameDraftContent(live, captured)) {
    return restored;
  }
  return [...live, { type: "text", text: "\n\n" }, ...restored];
}

function attachmentDraftID(value: unknown): string | undefined {
  if (!value || typeof value !== "object") {
    return undefined;
  }
  const id = (value as { id?: unknown }).id;
  return typeof id === "string" ? id : undefined;
}

// Attachments follow the same rule as the text. They are also re-read from
// storage, so compare the ids the user is holding rather than array identity.
function sameDraftAttachments(live: readonly unknown[], captured: readonly unknown[] | undefined): boolean {
  if (!captured || live.length !== captured.length) {
    return false;
  }
  return live.every((item, index) => attachmentDraftID(item) === attachmentDraftID(captured[index]));
}

export function mergeRestoredList<T>(live: T[], captured: readonly unknown[] | undefined, restored: T[]): T[] {
  if (live.length === 0 || sameDraftAttachments(live, captured)) {
    return restored;
  }
  return [...live, ...restored];
}

function updateAttachmentDrafts(
  current: AttachmentDraftsByKey,
  key: string,
  drafts: AttachmentDraft[],
): AttachmentDraftsByKey {
  if (!key) {
    return current;
  }
  if (drafts.length === 0) {
    if (!current[key]) {
      return current;
    }
    const { [key]: _removed, ...rest } = current;
    return rest;
  }
  return { ...current, [key]: drafts };
}

function conversationMemberParticipantIDs(conversation: IMConversation | null | undefined): Set<string> {
  return new Set((conversation?.members || []).map((id) => participantIDForLocalIdentity(id)).filter(Boolean));
}

function conversationAgentForMember(
  memberID: string,
  agents: readonly AgentLike[],
  usersById: Map<string, IMUser>,
): AgentLike | null {
  const user = resolveUserByLocalIdentity(memberID, usersById);
  return (
    agents.find(
      (agent) =>
        agent.id === memberID ||
        localIdentitiesMatch(agent.id, memberID) ||
        localIdentitiesMatch(agent.user_id, memberID) ||
        (user && agentMatchesUser(agent, user)),
    ) ?? null
  );
}

function uniqueAgents(items: readonly (AgentLike | null | undefined)[]): AgentLike[] {
  const seen = new Set<string>();
  return items.filter((item): item is AgentLike => {
    const id = String(item?.id ?? "").trim();
    if (!id || seen.has(id)) {
      return false;
    }
    seen.add(id);
    return true;
  });
}

function conversationAgentPeers(
  conversation: IMConversation | null | undefined,
  currentUserID: string | null | undefined,
  agents: readonly AgentLike[],
  usersById: Map<string, IMUser>,
): AgentLike[] {
  return uniqueAgents(
    (conversation?.members || [])
      .filter((memberID) => !localIdentitiesMatch(memberID, currentUserID))
      .map((memberID) => conversationAgentForMember(memberID, agents, usersById)),
  );
}

function mentionedConversationAgents(
  segments: readonly ComposerSegment[],
  peers: readonly AgentLike[],
  agents: readonly AgentLike[],
  usersById: Map<string, IMUser>,
): AgentLike[] {
  const peerIDs = new Set(peers.map((agent) => String(agent.id ?? "").trim()).filter(Boolean));
  return uniqueAgents(
    segments
      .flatMap((segment) =>
        segment.type === "mention" && segment.userId
          ? [conversationAgentForMember(segment.userId, agents, usersById)]
          : [],
      )
      .filter((agent) => peerIDs.has(String(agent?.id ?? "").trim())),
  );
}

function conversationManagerAgent(
  conversation: IMConversation,
  peers: readonly AgentLike[],
  agents: readonly AgentLike[],
  usersById: Map<string, IMUser>,
): AgentLike | null {
  const managerID = String(conversation.manager_id ?? "").trim();
  if (managerID) {
    const manager = conversationAgentForMember(managerID, agents, usersById);
    if (manager && peers.some((peer) => peer.id === manager.id)) {
      return manager;
    }
  }
  return (
    peers.find((agent) => {
      if (
        String(agent.role ?? "")
          .trim()
          .toLowerCase() === "manager"
      ) {
        return true;
      }
      const user = resolveUserByLocalIdentity(String(agent.user_id || agent.id || ""), usersById);
      return (
        String(user?.role ?? "")
          .trim()
          .toLowerCase() === "manager"
      );
    }) ?? null
  );
}

function isNewConversationMessage(segments: readonly ComposerSegment[]): boolean {
  const content = normalizeSlashShorthandForPayload(serializeComposerSegments(segments));
  const command = parseSlashCommand(content);
  return command?.name === "new" && (command.arg === "" || command.arg === "conversation");
}

// Keep this in sync with the participant routing in participant_bridge.go and
// the special /new targeting in conversation_command.go. Authentication and
// availability checks must cover only agents that will receive this message.
function outgoingMessageRecipientAgents({
  agents,
  conversation,
  currentUserID,
  segments,
  usersById,
}: {
  agents: readonly AgentLike[];
  conversation: IMConversation | null | undefined;
  currentUserID: string | null | undefined;
  segments: readonly ComposerSegment[];
  usersById: Map<string, IMUser>;
}): AgentLike[] {
  if (!conversation || !currentUserID) {
    return [];
  }
  const peers = conversationAgentPeers(conversation, currentUserID, agents, usersById);
  if (isDirectConversation(conversation)) {
    return peers;
  }

  if (conversation.type === RoomTypes.autonomous) return peers;

  const mentionedAgents = mentionedConversationAgents(segments, peers, agents, usersById);
  const senderAgent = conversationAgentForMember(currentUserID, agents, usersById);
  if (isNewConversationMessage(segments)) {
    return conversation.notify_all_agents && !senderAgent ? peers : mentionedAgents;
  }

  if (conversation.type === RoomTypes.scion) {
    const members = conversation.members.map((id) => resolveUserByLocalIdentity(id, usersById) ?? { id });
    const coordinator =
      conversation.coordinator_id ||
      conversation.flow?.stages[0]?.owner ||
      conversation.manager_id ||
      conversationAgentForMember(CANONICAL_MANAGER_AGENT_ID, peers, usersById)?.id;
    const addressed = scionRecipientIDs(
      serializeComposerSegments(segments),
      members,
      senderAgent ? undefined : coordinator,
    );
    return uniqueAgents(addressed.map((id) => conversationAgentForMember(id, peers, usersById)));
  }

  if (conversation.type === RoomTypes.onDemand) {
    const manager = conversationManagerAgent(conversation, peers, agents, usersById);
    if (!manager) {
      return [];
    }
    const sender = resolveUserByLocalIdentity(currentUserID, usersById);
    const senderRole = String(sender?.role || senderAgent?.role || "")
      .trim()
      .toLowerCase();
    if (["admin", "human", "user"].includes(senderRole)) {
      return [manager];
    }
    const senderIsManager = localIdentitiesMatch(senderAgent?.id, manager.id);
    return !senderIsManager && segments.some((segment) => segment.type === "mention") ? [manager] : [];
  }

  return conversation.notify_all_agents && !senderAgent ? peers : mentionedAgents;
}

function runtimeAuthenticationErrorUsesOpenCSG(
  room: IMConversation,
  message: IMMessage,
  agents: readonly AgentLike[],
  usersById: Map<string, IMUser>,
  managerProfile: AgentProfileLike | null | undefined,
): boolean | null {
  const senderAgent = conversationAgentForMember(String(message.sender_id ?? ""), agents, usersById);
  if (!senderAgent) {
    return null;
  }
  const senderUser = resolveUserByLocalIdentity(String(message.sender_id ?? ""), usersById);
  const senderIsManager =
    localIdentitiesMatch(message.sender_id, room.manager_id) ||
    String(senderAgent.role || senderUser?.role || "")
      .trim()
      .toLowerCase() === "manager";
  const profile = effectiveConversationProfile(
    senderAgent,
    room.is_direct ? room.configuration : undefined,
    undefined,
    senderIsManager && managerProfile ? managerProfile : agentProfileConfig(senderAgent),
  );
  if (!String(profile?.model_provider_id ?? "").trim()) {
    return null;
  }
  return modelProviderConfigUsesOpenCSG(profile);
}

function pendingQueueItemFromMessage(
  message: IMMessage,
  roomID: string,
  fallbackThreadRootID = "",
): ParticipantQueueItem | null {
  const id = String(message.id ?? "").trim();
  if (!id) return null;
  return {
    id,
    room_id: roomID,
    thread_root_id: String(message.relates_to?.event_id ?? fallbackThreadRootID).trim(),
    sender_id: String(message.sender_id ?? "").trim() || undefined,
    text: message.content,
    state: "queued",
    attachments: message.attachments ?? undefined,
    mentions: (message.mentions ?? []).flatMap((mention) => {
      const id = typeof mention === "string" ? mention : mention.id;
      return id ? [id] : [];
    }),
    created_at: message.created_at ?? new Date().toISOString(),
  };
}

export function useConversationController({
  activeConversationId: storedConversationId,
  activePane,
  agents,
  autoSelectFallbackConversation = true,
  authBusyProvider,
  authStatuses,
  cloudCatalog,
  cloudAvatarMetadata,
  addedCloudAgentIDs,
  data,
  locale,
  managerProfile,
  modelProviders,
  managerProfileIncomplete,
  managerRuntimeUnavailable = false,
  managerRuntimeWarning = "",
  navigatePane,
  onMessageAction,
  onProviderLogin,
  openCSGAuthGuard,
  preferredFallbackConversationId = "",
  rooms,
  selectComputer,
  selectConversation,
  setActiveConversationId,
  setBootstrapData,
  showToolCalls,
  setShowToolCalls,
  t,
  theme,
  messageActionBusy,
  messageActionFeedback,
  sharedHistory,
  messageListActive = true,
  workspaceDialogOpen = false,
  stopWorkingTurn,
  workingParticipantsForRoom,
}: UseConversationControllerArgs) {
  // Keep displayed messages and outgoing drafts bound to the routed conversation.
  const activeConversationId =
    activePane.type === WorkspacePaneTypes.conversation && activePane.id ? activePane.id : storedConversationId;
  const {
    handleAuthenticationError: handleOpenCSGAuthenticationError,
    handleRuntimeAuthenticationError: handleOpenCSGRuntimeAuthenticationError,
    requireAuthentication: requireOpenCSGAuthentication,
  } = openCSGAuthGuard;
  const queryClient = useQueryClient();
  const userID = data?.current_user_id ?? "";
  const roomDraftKey = activeConversationId ? composerDraftKey(userID, activeConversationId) : "";
  const {
    draft: roomDraft,
    update: updateRoomDraft,
    snapshot: roomDraftSnapshot,
    retrySave: retrySaveRoomDraft,
    dismissSaveError: dismissRoomDraftSaveError,
  } = usePersistedComposerDraft(
    roomDraftKey,
    readConversationDraft,
    serializeConversationDraft,
    messageListActive && activePane.type === WorkspacePaneTypes.conversation && Boolean(activePane.id),
  );
  const [threadDraftsByKey, setThreadDraftsByKey] = useState<DraftsByThreadKey>({});
  const [threadAttachmentDraftsByKey, setThreadAttachmentDraftsByKey] = useState<AttachmentDraftsByKey>({});
  // Quote chips are composer state, not draft state: they stay in memory and are
  // never folded into the persisted draft bag owned by #1064.
  const [quoteChipsByConversationId, setQuoteChipsByConversationId] = useState<QuoteChipsByConversationId>({});
  const [composerSendStatesByConversationId, setComposerSendStatesByConversationId] = useState<ComposerSendStatesByKey>(
    {},
  );
  const [removedAttachmentsByConversationId, setRemovedAttachmentsByConversationId] = useState<RemovedAttachmentsByKey>(
    {},
  );
  const [activeThreadSelection, setActiveThreadSelection] = useState<ThreadSelection | null>(null);
  const activeThreadRootID = activeThreadSelection?.rootID ?? "";
  const [activeThreadView, setActiveThreadView] = useState<ThreadView | null>(null);
  const [threadLoading, setThreadLoading] = useState(false);
  const [threadError, setThreadError] = useState("");
  const [composerMentionState, setComposerMentionState] = useState<ComposerMentionState | null>(null);
  const [composerScionReferenceState, setComposerScionReferenceState] = useState<ComposerMentionState | null>(null);
  const [scionReferences, setScionReferences] = useState<ScionReference[]>([]);
  const [scionReferenceRepositories, setScionReferenceRepositories] = useState<string[]>([]);
  const [scionReferenceRepositoriesLoaded, setScionReferenceRepositoriesLoaded] = useState(false);
  const [composerScionRepository, setComposerScionRepository] = useState("");
  const [scionReferenceLoading, setScionReferenceLoading] = useState(false);
  const [scionReferenceError, setScionReferenceError] = useState("");
  const [scionReferenceIndex, setScionReferenceIndex] = useState(0);
  const [composerSlashQuery, setComposerSlashQuery] = useState<string | null>(null);
  const [mentionIndex, setMentionIndex] = useState(0);
  const [slashIndex, setSlashIndex] = useState(0);
  const [slashPickerDismissed, setSlashPickerDismissed] = useState(false);
  const [threadSlashPickerDismissed, setThreadSlashPickerDismissed] = useState(false);
  const [threadSlashIndex, setThreadSlashIndex] = useState(0);
  const [threadSlashQuery, setThreadSlashQuery] = useState<string | null>(null);
  const { state: sidePanelState, patch: patchSidePanel } = useChatSidePanel(
    data?.current_user_id ?? "",
    activeConversationId,
  );
  const [showMemberList, setShowMemberList] = useState(false);
  const [showChannelTools, setShowChannelTools] = useState(false);
  const [inviteUserIDs, setInviteUserIDs] = useState<string[]>([]);
  const [inviteBusy, setInviteBusy] = useState(false);
  const memberMutationRef = useRef(false);
  const activePaneTypeRef = useRef(activePane.type);
  activePaneTypeRef.current = activePane.type;
  const activeRoomIDRef = useRef(activeConversationId);
  activeRoomIDRef.current = activeConversationId;
  const [submitError, setSubmitError] = useState("");
  const [memberActionBusyID, setMemberActionBusyID] = useState("");
  const [memberActionError, setMemberActionError] = useState("");
  const [composerErrorsByConversationId, setComposerErrorsByConversationId] = useState<ComposerErrorsByKey>({});
  const [steerNoticesByConversationId, setSteerNoticesByConversationId] = useState<Record<string, string>>({});
  const steerNoticeTimersRef = useRef<Record<string, number>>({});
  const steerLocksRef = useRef<Record<string, boolean>>({});
  const [attachmentWarning, setAttachmentWarning] = useAttachmentWarning(activeConversationId);
  const editorRef = useRef<HTMLDivElement | null>(null);
  const sendAbortControllersRef = useRef<Record<string, AbortController>>({});
  const sendLocksRef = useRef<Record<string, boolean>>({});
  const pendingClientMessagesRef = useRef<Record<string, PendingClientMessage>>({});
  const observedRuntimeAuthMessageIDsRef = useRef<Set<string> | null>(null);
  const composerIsComposingRef = useRef(false);

  const composerJustEndedCompositionRef = useRef(false);
  const messageListRef = useRef<HTMLElement | null>(null);
  const preserveHistoryAnchor = useRef<() => void>(() => {});
  const memberMenuRef = useRef<HTMLDivElement | null>(null);
  const channelToolsRef = useRef<HTMLDivElement | null>(null);
  const activeThreadSelectionRef = useRef<ThreadSelection | null>(null);
  const managerProfileIncompleteRef = useRef(managerProfileIncomplete);

  const resetThread = useCallback(() => {
    activeThreadSelectionRef.current = null;
    setActiveThreadSelection(null);
    setActiveThreadView(null);
    setThreadLoading(false);
    setThreadError("");
  }, []);

  const setComposerError = useCallback(
    (error: string, conversationID = activeConversationId) => {
      if (!conversationID) {
        return;
      }
      setComposerErrorsByConversationId((current) => {
        if (current[conversationID] === error) {
          return current;
        }
        if (!error) {
          const { [conversationID]: _cleared, ...rest } = current;
          return rest;
        }
        return { ...current, [conversationID]: error };
      });
    },
    [activeConversationId],
  );
  const composerError = composerErrorsByConversationId[activeConversationId] ?? attachmentWarning;
  useEffect(() => {
    const timers = steerNoticeTimersRef.current;
    return () => {
      for (const timer of Object.values(timers)) {
        window.clearTimeout(timer);
      }
    };
  }, []);

  const managerDisplayName = agents.find((agent) => agent.id === CANONICAL_MANAGER_AGENT_ID)?.display_name;
  const displayUsers = useMemo(() => {
    const users = withCloudAgentAvatars(data?.users, rooms, cloudAvatarMetadata ?? cloudCatalog);
    return managerDisplayName
      ? users.map((user) =>
          localIdentitiesMatch(user.id, CANONICAL_MANAGER_AGENT_ID)
            ? { ...user, display_name: managerDisplayName }
            : user,
        )
      : users;
  }, [data?.users, rooms, cloudAvatarMetadata, cloudCatalog, managerDisplayName]);
  const usersById = useMemo(() => buildUsersById(displayUsers), [displayUsers]);

  useEffect(() => {
    const observed = observedRuntimeAuthMessageIDsRef.current ?? new Set<string>();
    observedRuntimeAuthMessageIDsRef.current = observed;
    rooms.forEach((room) => {
      room.messages.forEach((message, index) => {
        if (!isOpenCSGRuntimeAuthenticationError(message)) {
          return;
        }
        const key = JSON.stringify([
          room.id,
          message.id || message.client_message_id || [message.sender_id, message.created_at, index],
        ]);
        if (observed.has(key)) {
          return;
        }
        const usesOpenCSG = runtimeAuthenticationErrorUsesOpenCSG(room, message, agents, usersById, managerProfile);
        if (usesOpenCSG === null) {
          return;
        }
        observed.add(key);
        if (usesOpenCSG) {
          handleOpenCSGRuntimeAuthenticationError(message);
        }
      });
    });
  }, [agents, handleOpenCSGRuntimeAuthenticationError, managerProfile, rooms, usersById]);
  const activeConversation = useMemo(
    () => data?.rooms.find((item) => item.id === activeConversationId) ?? null,
    [data, activeConversationId],
  );
  const cloudTask = activeConversation?.cloud_agent;
  const cloudAgentOnline =
    cloudTask && cloudCatalog
      ? cloudCatalog.some(
          (agent) =>
            agent.id === cloudTask.agent_id &&
            agent.connectionID === cloudTask.connection_id &&
            agent.status === "online",
        )
      : null;
  const cloudDisabledReason = cloudTask
    ? cloudAgentOnline === null
      ? t("cloudChatStatusUnavailable")
      : cloudAgentOnline
        ? addedCloudAgentIDs?.includes(cloudTask.agent_id)
          ? ""
          : t("cloudChatRemoved")
        : t("cloudChatOffline")
    : "";
  const cloudConsent = useCloudSendConsent(cloudDisabledReason ? "" : activeConversationId);
  const visibleMessages = useMemo(() => {
    if (!activeConversation) {
      return [];
    }
    return activeConversation.messages.filter((message) => {
      if (isThreadReply(message)) {
        return false;
      }
      return showToolCalls || !isToolCallMessage(message);
    });
  }, [activeConversation, showToolCalls]);
  const visibleMessageScrollKey = useMemo(() => messageListScrollKey(visibleMessages), [visibleMessages]);
  const channels = useMemo(() => rooms.filter((room) => !isDirectConversation(room)), [rooms]);
  const directMessages = useMemo(() => rooms.filter((room) => isDirectConversation(room)), [rooms]);
  const threadGroups = useMemo(
    () =>
      rooms
        .map((room) => ({ conversation: room, threads: conversationThreadViews(room) }))
        .filter((group) => group.threads.length > 0),
    [rooms],
  );
  const threadCount = useMemo(
    () => threadGroups.reduce((count, group) => count + group.threads.length, 0),
    [threadGroups],
  );
  const roomCount = rooms.length;
  const selectedConversation = activePane.type === WorkspacePaneTypes.conversation ? activeConversation : null;
  const showInvite = Boolean(
    selectedConversation && !isDirectConversation(selectedConversation) && sidePanelState.activePanel === "members",
  );
  const activeChannel =
    selectedConversation && !isDirectConversation(selectedConversation) ? selectedConversation : null;
  const selectedConversationID = selectedConversation?.id ?? "";
  const ownedHistory = useConversationMessageSync(
    !sharedHistory && messageListActive && !workspaceDialogOpen ? selectedConversationID : "",
    setBootstrapData,
    selectedConversation,
    () => preserveHistoryAnchor.current(),
  );
  const { invalidate: invalidateOwnedHistory, refresh: refreshOwnedHistory, recordDelivery } = ownedHistory;
  const history = sharedHistory ?? ownedHistory;
  const {
    invalidate: invalidateMessageSync,
    retry: retryHistory,
    loadOlder,
    hasOlder,
    failed: historyError,
    locate,
  } = history;
  const selectedMessageCount = selectedConversation?.messages?.length ?? 0;
  const authoritativeWorkingParticipants = useMemo(
    () => workingParticipantsForRoom(selectedConversationID),
    [selectedConversationID, workingParticipantsForRoom],
  );
  const workingParticipants = authoritativeWorkingParticipants;
  // Pending rows are keyed by participant, not by the room. Include the room's
  // known agent participants so a just-queued row can paint before the active
  // work snapshot catches up; empty queues render nothing.
  const queueParticipantIDs = useMemo(() => {
    const ids = new Set(
      workingParticipants.map((participant) => String(participant.participantID || "").trim()).filter(Boolean),
    );
    const allowed = new Set(
      (selectedConversation?.members || []).map((member) => participantIDForLocalIdentity(member)).filter(Boolean),
    );
    for (const user of data?.users || []) {
      const localID = participantIDForLocalIdentity(user.id);
      if (user.agent_id && allowed.has(localID)) ids.add(localID);
      for (const participant of user.participants || []) {
        const participantID = participantIDForLocalIdentity(participant.id);
        if (!participantID || !allowed.has(participantID)) continue;
        if (participant.agent_id || participant.type === "agent") ids.add(participantID);
      }
    }
    return Array.from(ids);
  }, [data?.users, selectedConversation, workingParticipants]);
  const logAgent = useMemo(() => {
    if (!selectedConversation || !data?.current_user_id) {
      return null;
    }

    const directUser = resolveConversationUser(selectedConversation, data.current_user_id, usersById);
    const otherMembers = selectedConversation.members.filter(
      (id) => id && !localIdentitiesMatch(id, data.current_user_id),
    );
    if (otherMembers.length !== 1) {
      return null;
    }
    const agentID = directUser?.id || otherMembers[0];
    const agent = agents.find((item) => item.id === agentID || agentMatchesUser(item, directUser));
    return agent ?? null;
  }, [agents, data?.current_user_id, selectedConversation, usersById]);
  const activeConversationAgentMembers = useMemo(() => {
    if (!selectedConversation) {
      return [];
    }

    return selectedConversation.members
      .filter((memberId) => !localIdentitiesMatch(memberId, data?.current_user_id))
      .map((memberId) => ({
        memberId: memberId,
        user: resolveUserByLocalIdentity(memberId, usersById),
      }))
      .filter((entry) =>
        agents.some((agent) => agent.id === entry.memberId || (entry.user && agentMatchesUser(agent, entry.user))),
      )
      .map((entry) => entry.memberId);
  }, [agents, data?.current_user_id, selectedConversation, usersById]);
  const activeConversationAgents = useMemo(() => {
    return conversationAgentPeers(selectedConversation, data?.current_user_id, agents, usersById);
  }, [agents, data?.current_user_id, selectedConversation, usersById]);
  const activeConversationManagerAgent = useMemo(
    () =>
      selectedConversation
        ? conversationManagerAgent(selectedConversation, activeConversationAgents, agents, usersById)
        : null,
    [activeConversationAgents, agents, selectedConversation, usersById],
  );
  const managerDirect =
    !cloudTask &&
    isDirectConversation(activeConversation) &&
    activeConversationAgents.length === 1 &&
    activeConversationAgents[0].role === "manager";
  const recipientAgentsForSegments = useCallback(
    (segments: readonly ComposerSegment[]) =>
      outgoingMessageRecipientAgents({
        agents,
        conversation: selectedConversation,
        currentUserID: data?.current_user_id,
        segments,
        usersById,
      }),
    [agents, data?.current_user_id, selectedConversation, usersById],
  );
  function recipientIsManager(agent: AgentLike) {
    return (
      agent.role === "manager" ||
      Boolean(activeConversationManagerAgent && localIdentitiesMatch(activeConversationManagerAgent.id, agent.id))
    );
  }
  function recipientProfile(agent: AgentLike) {
    return effectiveConversationProfile(
      agent,
      selectedConversation?.is_direct ? selectedConversation.configuration : undefined,
      modelProviders,
      recipientIsManager(agent) && managerProfile ? managerProfile : agentProfileConfig(agent),
    );
  }
  function outgoingSegmentsUseOpenCSG(segments: readonly ComposerSegment[]) {
    return recipientAgentsForSegments(segments).some((agent) =>
      modelProviderConfigUsesOpenCSG(recipientProfile(agent)),
    );
  }
  function recipientConfigurationError(segments: readonly ComposerSegment[]): string {
    for (const agent of recipientAgentsForSegments(segments)) {
      const isManager = recipientIsManager(agent);
      const recovery = agentRecoveryMessage(agent, t);
      if (recovery) return recovery;
      if (isManager && managerRuntimeUnavailable) return managerRuntimeWarning || t("managerCodexMissingWarning");
      const profile = recipientProfile(agent);
      const hasOverride =
        selectedConversation?.is_direct && Boolean(selectedConversation.configuration?.model_provider_id);
      if (
        profile?.profile_complete === false ||
        (!hasOverride && (agent.profile_complete === false || (isManager && managerProfileIncomplete)))
      ) {
        return t("profileIncomplete");
      }
    }
    return "";
  }
  function composerConfigurationError(segments: readonly ComposerSegment[]): string {
    // Free-room recipients can be changed by editing mentions.
    return selectedConversation &&
      (isDirectConversation(selectedConversation) || selectedConversation.type === RoomTypes.onDemand)
      ? recipientConfigurationError(segments)
      : "";
  }
  function recipientAuthenticationError(segments: readonly ComposerSegment[]): string {
    for (const agent of recipientAgentsForSegments(segments)) {
      const provider = normalizeAuthProviderName(recipientProfile(agent)?.provider);
      if (providerNeedsAuth(provider) && authStatuses[provider]?.authenticated === false) return t("authRequired");
    }
    return "";
  }
  function activeConversationAgentOfflineMessage(segments: readonly ComposerSegment[]): string {
    const recipients = recipientAgentsForSegments(segments);
    // Let the backend reconcile pending Codex configuration under its lifecycle
    // gate. It still owns explicit-stop intent and connector readiness checks.
    const canRecover = recipients.some(
      (agent) =>
        agentRuntimeKind(agent) === "codex" &&
        !agentSandboxEnabled(agent) &&
        isAgentRestartNeeded(agent) &&
        isAgentProfileDraftComplete(agentToDraft(agent)) &&
        ["failed", "stopped", "exited", "unknown", "profile_incomplete"].includes(agentRuntimeState(agent)),
    );
    if (recipients.length === 0 || recipients.some(isAgentLifecycleRunning) || canRecover) return "";
    const agent = recipients[0];
    const name = String(agent.name || agent.id || "").trim();
    const reason = agentOfflineReasonLabel(agentRuntimeState(agent), t);
    return t("conversationAgentOffline", { name, reason });
  }
  const hasActiveConversationAgent = useMemo(() => {
    return activeConversationAgentMembers.length > 0;
  }, [activeConversationAgentMembers]);
  const activeConversationAgentId = useMemo(() => {
    if (logAgent?.id) {
      return logAgent.id;
    }
    if (activeConversationAgentMembers.length === 1) {
      return activeConversationAgentMembers[0];
    }
    return "";
  }, [activeConversationAgentMembers, logAgent?.id]);

  const activeConversationMembers = activeConversation
    ? activeConversation.members
        .map((id) => resolveUserByLocalIdentity(id, usersById))
        .filter((user): user is IMUser => Boolean(user))
    : [];
  const inviteCandidates = roomInviteCandidates(activeConversation, displayUsers, agents);
  const inviteActionLabel = t("memberManagement");

  const mentionCandidates = useMemo(() => {
    if (!data || !composerMentionState || activeConversation?.cloud_agent) {
      return [];
    }
    const allowed = conversationMemberParticipantIDs(activeConversation);
    return getMentionCandidates(
      data.users
        .filter((user) => !user.agent_state && allowed.has(participantIDForLocalIdentity(user.id)))
        .map((user) => resolveUserByLocalIdentity(user.id, usersById) ?? user),
      composerMentionState.query,
    ).map((user) => ({
      ...user,
      avatar:
        resolveUserByLocalIdentity(user.id, usersById)?.avatar ||
        conversationAgentForMember(user.id, agents, usersById)?.avatar,
    }));
  }, [data, activeConversation, composerMentionState, agents, usersById]);
  const mentionableUsersByName = useMemo(() => {
    if (!data || activeConversation?.cloud_agent) return new Map();
    const allowed = conversationMemberParticipantIDs(activeConversation);
    return indexComposerMentionNames(
      data.users
        .filter((user) => !user.agent_state && allowed.has(participantIDForLocalIdentity(user.id)))
        .map((user) => resolveUserByLocalIdentity(user.id, usersById) ?? user),
    );
  }, [data, activeConversation, usersById]);

  useEffect(() => {
    if (!composerScionReferenceState) {
      setScionReferences([]);
      setScionReferenceLoading(false);
      setScionReferenceError("");
      setScionReferenceIndex(0);
      return;
    }
    const repository = activeConversation?.scion_repository || composerScionRepository;
    if (!repository) {
      if (scionReferenceRepositoriesLoaded) {
        setScionReferences([]);
        setScionReferenceLoading(false);
        setScionReferenceRepositories(scionReferenceRepositories);
        if (scionReferenceRepositories.length === 0 && !scionReferenceError) {
          setScionReferenceError(t("scionReferenceNoRepositories"));
        }
        return;
      }
      const controller = new AbortController();
      setScionReferences([]);
      setScionReferenceLoading(true);
      setScionReferenceError("");
      setScionReferenceIndex(0);
      void scionRepositories(controller.signal)
        .then((response) => {
          if (controller.signal.aborted) return;
          const repos = response.repos ?? [];
          setScionReferenceRepositoriesLoaded(true);
          if (repos.length === 1) {
            setComposerScionRepository(repos[0]);
            return;
          }
          setScionReferenceRepositories(repos);
          if (repos.length === 0) setScionReferenceError(t("scionReferenceNoRepositories"));
        })
        .catch((error: unknown) => {
          if (!controller.signal.aborted) {
            setScionReferenceRepositoriesLoaded(true);
            setScionReferenceError(localizeAPIError(error, t, t("scionReferenceUnavailable")));
          }
        })
        .finally(() => {
          if (!controller.signal.aborted) setScionReferenceLoading(false);
        });
      return () => controller.abort();
    }
    const controller = new AbortController();
    // Do not leave results from the previous query selectable while the new
    // search is debouncing or in flight.
    setScionReferences([]);
    setScionReferenceIndex(0);
    const timer = window.setTimeout(() => {
      setScionReferenceLoading(true);
      setScionReferenceError("");
      void searchScionReferences(repository, composerScionReferenceState.query, controller.signal)
        .then((response) => {
          if (controller.signal.aborted) return;
          setScionReferences(response.references ?? []);
          setScionReferenceIndex(0);
        })
        .catch((error: unknown) => {
          if (controller.signal.aborted) return;
          setScionReferences([]);
          setScionReferenceError(localizeAPIError(error, t, t("scionReferenceUnavailable")));
        })
        .finally(() => {
          if (!controller.signal.aborted) setScionReferenceLoading(false);
        });
    }, 140);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    activeConversation?.scion_repository,
    composerScionReferenceState?.query,
    composerScionRepository,
    scionReferenceRepositoriesLoaded,
    scionReferenceRepositories,
    t,
  ]);

  const draftSegments = useMemo(() => normalizeComposerSegmentsForDisplay(roomDraft.content), [roomDraft.content]);
  const draftText = useMemo(() => segmentsToPlainText(draftSegments), [draftSegments]);
  const attachmentDrafts = roomDraft.attachments;
  const resolvePath = roomFileResolver(
    window.csgclawDesktop?.getFilePath,
    activeConversation,
    data?.current_user_id,
    agents,
    usersById,
  );
  const directFiles = Boolean(resolvePath);
  const quoteChips = quoteChipsByConversationId[activeConversationId] ?? emptyQuoteChips;
  const composerSendState = composerSendStatesByConversationId[activeConversationId] ?? idleComposerSendState;
  const removedAttachment = removedAttachmentsByConversationId[activeConversationId];
  const cloudResourceAgent =
    cloudTask &&
    cloudCatalog?.find(
      (agent) =>
        agent.id === cloudTask.agent_id &&
        agent.connectionID === cloudTask.connection_id &&
        (isCSGClawPublishedAgent(agent)
          ? agent.relayResourceQuery === true
          : agent.cloudReadAvailable === true && ["csgclaw", "csgclaw-workspace"].includes(agent.type ?? "")),
    );
  const resourceAgentID =
    cloudTask && cloudResourceAgent
      ? cloudResourceScope(cloudTask.agent_id, cloudTask.connection_id)
      : !cloudTask && isDirectConversation(activeConversation) && ["codex", "dsh"].includes(agentRuntimeKind(logAgent))
        ? activeConversationAgentId
        : "";
  const slashPickerEnabled = Boolean(activeConversationId && !slashPickerDismissed);
  const mainSkills = useInfiniteAgentSkills(
    activeConversationAgentId,
    composerSlashQuery,
    slashPickerEnabled && !cloudTask,
    Boolean(resourceAgentID),
  );
  const skillOptions = mainSkills.items;
  const slashPickerLoading = mainSkills.loading;
  const slashPickerState = useMemo(
    () =>
      buildSlashPickerState({
        draftText,
        enabled: slashPickerEnabled,
        canManage: managerDirect,
        query: composerSlashQuery,
        skillOptions,
        t,
      }),
    [composerSlashQuery, draftText, managerDirect, slashPickerEnabled, skillOptions, t],
  );
  const slashPickerQuery = slashPickerState.query;
  const slashPickerActive = slashPickerState.active;
  const slashCandidates = slashPickerState.candidates;
  useSlashSelection(
    slashCandidates,
    slashIndex,
    setSlashIndex,
    JSON.stringify([activeConversationAgentId, slashPickerQuery]),
  );
  const activeThreadDraftKey = activeThreadRootID ? threadKey(activeConversationId, activeThreadRootID) : "";
  const [threadAttachmentWarning, setThreadAttachmentWarning] = useAttachmentWarning(activeThreadDraftKey);
  const activeThreadDraftSegments = useMemo(() => {
    if (!activeThreadDraftKey) {
      return [];
    }
    return activeThreadDraftKey ? (threadDraftsByKey[activeThreadDraftKey] ?? []) : [];
  }, [activeThreadDraftKey, threadDraftsByKey]);
  const activeThreadDraft = useMemo(() => segmentsToPlainText(activeThreadDraftSegments), [activeThreadDraftSegments]);
  const activeThreadAttachmentDrafts = useMemo(() => {
    if (!activeThreadDraftKey) {
      return [];
    }
    return threadAttachmentDraftsByKey[activeThreadDraftKey] ?? [];
  }, [activeThreadDraftKey, threadAttachmentDraftsByKey]);
  const threadSlashPickerEnabled = Boolean((logAgent?.id || hasActiveConversationAgent) && activeThreadDraftKey);
  const threadSkills = useInfiniteAgentSkills(
    activeConversationAgentId,
    threadSlashQuery,
    threadSlashPickerEnabled && !threadSlashPickerDismissed,
    Boolean(resourceAgentID),
  );
  const threadSlashPickerState = useMemo(
    () =>
      buildSlashPickerState({
        draftText: activeThreadDraft,
        enabled: threadSlashPickerEnabled,
        canManage: false,
        query: threadSlashQuery,
        skillOptions: threadSkills.items,
        disabled: threadSlashPickerDismissed,
        t,
      }),
    [activeThreadDraft, threadSlashPickerEnabled, threadSlashPickerDismissed, threadSlashQuery, threadSkills.items, t],
  );
  const threadSlashPickerQuery = threadSlashPickerState.query;
  const threadSlashPickerActive = threadSlashPickerState.active;
  const threadSlashCandidates = threadSlashPickerState.candidates;
  useSlashSelection(
    threadSlashCandidates,
    threadSlashIndex,
    setThreadSlashIndex,
    JSON.stringify([activeConversationAgentId, threadSlashPickerQuery]),
  );

  useEffect(() => {
    if (!activeConversationId || !removedAttachment) {
      return;
    }
    const remaining = Math.max(0, 5000 - (Date.now() - removedAttachment.removedAt));
    const timeout = window.setTimeout(() => {
      setRemovedAttachmentsByConversationId((current) => {
        if (current[activeConversationId] !== removedAttachment) {
          return current;
        }
        const { [activeConversationId]: _removed, ...rest } = current;
        return rest;
      });
    }, remaining);
    return () => window.clearTimeout(timeout);
  }, [activeConversationId, removedAttachment]);

  useEffect(() => {
    const selection = activeThreadSelectionRef.current;
    if (selection && selection.roomID !== activeConversationId) {
      resetThread();
    }
  }, [activeConversationId, resetThread]);

  const handleRealtimeEvent = useCallback(
    (payload: IMServerEvent) => {
      if (payload.type === "message.created" && payload.room_id && payload.message)
        recordDelivery(payload.room_id, payload.message, payload.message_operation === "move");
      if (payload.type === "connection.open") void refreshOwnedHistory();
      if (payload.type === "user.deleted") invalidateOwnedHistory();
      if (
        payload.type === "room.messages_cleared" ||
        payload.type === "message.deleted" ||
        payload.type === "room.attachment_deleted" ||
        payload.type === "thread.created" ||
        payload.type === "thread.updated"
      ) {
        const roomID = payload.room_id || payload.room?.id || payload.thread?.room_id;
        if (roomID) invalidateOwnedHistory(roomID, payload.type === "room.messages_cleared");
      }
      const selection = activeThreadSelectionRef.current;
      if (!selection) {
        return;
      }
      if (payload.type === "room.attachment_deleted" && payload.room_id === selection.roomID && payload.attachment_id) {
        const attachmentID = payload.attachment_id;
        setActiveThreadView((current) => removeAttachmentFromThreadView(current, attachmentID));
      }
      if (
        payload.type === "connection.open" ||
        (payload.type === "message.deleted" && payload.room_id === selection.roomID)
      ) {
        const deletedMessageID = payload.type === "message.deleted" ? payload.message?.id : "";
        if (
          deletedMessageID &&
          deletedMessageID === selection.rootID &&
          activeThreadSelectionRef.current?.rootID === selection.rootID &&
          activeThreadSelectionRef.current?.roomID === selection.roomID
        ) {
          resetThread();
          return;
        }
        void fetchThreadRequest(selection.roomID, selection.rootID)
          .then((view) => {
            if (
              activeThreadSelectionRef.current?.rootID === selection.rootID &&
              activeThreadSelectionRef.current?.roomID === selection.roomID
            )
              setActiveThreadView((current) => {
                if (payload.type === "message.deleted") return view;
                let merged = view;
                for (const message of current?.replies || [])
                  merged = appendReplyToThreadView(merged, message) || merged;
                return merged;
              });
          })
          .catch(() => undefined);
      }
      const selectedKey = threadKey(selection.roomID, selection.rootID);
      if ((payload?.type === "thread.created" || payload?.type === "thread.updated") && payload.thread) {
        if (threadViewKey(payload.thread) === selectedKey) {
          setActiveThreadView(payload.thread);
        }
      }
      if (payload?.type === "message.created" && payload.message) {
        if (threadMessageKey(payload.room_id, payload.message) === selectedKey) {
          setActiveThreadView((current) => appendReplyToThreadView(current, payload.message) ?? null);
        }
      }
    },
    [invalidateOwnedHistory, refreshOwnedHistory, recordDelivery, resetThread],
  );

  useEffect(() => {
    setMentionIndex(0);
  }, [activeConversationId, composerMentionState?.query, draftText]);

  useEffect(() => {
    setSlashPickerDismissed(false);
  }, [draftText]);

  useEffect(() => {
    setSlashIndex(0);
    setSlashPickerDismissed(false);
    setComposerSlashQuery(null);
  }, [activeConversationId]);

  useEffect(() => {
    setThreadSlashIndex(0);
    setThreadSlashPickerDismissed(false);
    setThreadSlashQuery(null);
  }, [activeThreadDraftKey]);

  useEffect(() => {
    setSlashIndex(0);
  }, [slashPickerQuery, activeConversationAgentId]);

  useEffect(() => {
    setThreadSlashIndex(0);
  }, [threadSlashPickerQuery, activeConversationAgentId]);

  useEffect(() => {
    const wasIncomplete = managerProfileIncompleteRef.current;
    managerProfileIncompleteRef.current = managerProfileIncomplete;
    if (wasIncomplete && !managerProfileIncomplete) {
      setComposerError("");
    }
  }, [managerProfileIncomplete, setComposerError]);

  useEffect(() => {
    if (!showInvite) {
      setInviteUserIDs([]);
      setSubmitError("");
    }
  }, [showInvite]);

  useEffect(() => {
    setShowMemberList(false);
    setShowChannelTools(false);
    setInviteUserIDs([]);
    setSubmitError("");
    setMemberActionError("");
  }, [activeConversationId, activePane.type, data?.current_user_id]);

  useEffect(() => {
    if (!showMemberList) {
      return undefined;
    }

    function handlePointerDown(event: MouseEvent) {
      const menu = memberMenuRef.current;
      if (!menu || !(event.target instanceof Node) || menu.contains(event.target)) {
        return;
      }
      setShowMemberList(false);
    }

    document.addEventListener("mousedown", handlePointerDown);
    return () => document.removeEventListener("mousedown", handlePointerDown);
  }, [showMemberList]);

  useEffect(() => {
    if (!showChannelTools) {
      return undefined;
    }

    function handlePointerDown(event: MouseEvent) {
      const menu = channelToolsRef.current;
      if (!menu || !(event.target instanceof Node) || menu.contains(event.target)) {
        return;
      }
      setShowChannelTools(false);
    }

    document.addEventListener("mousedown", handlePointerDown);
    return () => document.removeEventListener("mousedown", handlePointerDown);
  }, [showChannelTools]);

  useEffect(() => {
    if (!data) {
      return;
    }
    // An explicit route is reconciled by the workspace after a confirmed 404.
    if (!autoSelectFallbackConversation || (activePane.type === WorkspacePaneTypes.conversation && activePane.id)) {
      return;
    }
    const preferredFallbackID = String(preferredFallbackConversationId || "").trim();
    const fallbackConversationId = data.rooms.some((room) => room.id === preferredFallbackID)
      ? preferredFallbackID
      : (data.rooms[0]?.id ?? "");
    if (!activeConversationId) {
      if (fallbackConversationId) {
        setActiveConversationId(fallbackConversationId);
        if (activePane.type === WorkspacePaneTypes.conversation && !activePane.id) {
          navigatePane({ type: WorkspacePaneTypes.conversation, id: fallbackConversationId }, data.rooms, {
            replace: true,
          });
        }
      } else if (activePane.type === WorkspacePaneTypes.conversation && !activePane.id) {
        selectComputer({ replace: true });
      }
      return;
    }
    if (!data.rooms.some((room) => room.id === activeConversationId)) {
      const nextID = fallbackConversationId;
      if (nextID) {
        if (activePane.type === WorkspacePaneTypes.conversation) {
          selectConversation(nextID, { replace: true });
        } else {
          setActiveConversationId(nextID);
        }
      } else if (activePane.type === WorkspacePaneTypes.conversation) {
        setActiveConversationId("");
        selectComputer({ replace: true });
      } else {
        setActiveConversationId("");
      }
    }
  }, [
    data,
    activeConversationId,
    activePane.id,
    activePane.type,
    navigatePane,
    selectComputer,
    selectConversation,
    setActiveConversationId,
    autoSelectFallbackConversation,
    preferredFallbackConversationId,
  ]);

  const messageListAutoScroll = useMessageListAutoScroll({
    active: messageListActive && activePane.type === WorkspacePaneTypes.conversation && Boolean(selectedConversationID),
    conversationId: activeConversationId,
    deferNewMessageNotice: true,
    latestMessageIsReply:
      visibleMessages.length > 0 && visibleMessages[visibleMessages.length - 1].sender_id !== data?.current_user_id,
    messageListRef,
    waitingForReply: workingParticipants.length > 0,
    visibleMessagesKey: visibleMessageScrollKey,
  });

  preserveHistoryAnchor.current = () => {
    const list = messageListRef.current;
    if (!list) return;
    const top = list.getBoundingClientRect().top;
    const anchor = Array.from(list.querySelectorAll<HTMLElement>("[data-message-id]")).find(
      (row) => row.getBoundingClientRect().bottom > top,
    );
    messageListAutoScroll.preserveAnchor(anchor);
  };

  useEffect(() => {
    const editor = editorRef.current;
    if (!editor) {
      return;
    }
    updateComposerResourceLabels(editor, t("remove"));
    if (!areComposerSegmentsEqual(parseComposerSegments(editor), draftSegments)) {
      renderComposerSegments(editor, draftSegments, t("remove"));
    }
  }, [activeConversationId, draftSegments, t]);

  useEffect(() => {
    setComposerMentionState(null);
    setComposerScionReferenceState(null);
    setComposerScionRepository("");
    setScionReferenceRepositories([]);
    setScionReferenceRepositoriesLoaded(false);
  }, [activeConversationId]);

  useEffect(() => {
    if (!activeConversationId || showInvite) {
      return;
    }
    const editor = editorRef.current;
    if (!editor) {
      return;
    }
    requestAnimationFrame(() => {
      if (editorRef.current !== editor) {
        return;
      }
      editor.focus();
      placeCaretAtEnd(editor);
    });
  }, [activeConversationId, showInvite]);

  async function resolveMessageSkill(
    content: string,
    sendKey: string,
    segments: readonly ComposerSegment[],
  ): Promise<string | null> {
    const recipients = recipientAgentsForSegments(segments);
    if (recipients.length !== 1) return "";
    const agentID = recipients[0].id;
    if (!agentID) return "";
    if (sendLocksRef.current[sendKey]) return null;
    sendLocksRef.current[sendKey] = true;
    try {
      return await matchAgentSkillShorthand(content, agentID, Boolean(resourceAgentID));
    } catch {
      return "";
    } finally {
      delete sendLocksRef.current[sendKey];
    }
  }

  async function groupFileSegments(segments: ComposerSegment[], room: IMConversation, sendKey: string) {
    if (sendLocksRef.current[sendKey]) return;
    sendLocksRef.current[sendKey] = true;
    try {
      const sources = new Set(segments.filter(isLocalDocument).map((segment) => segment.reference.agent_id));
      let result = segments;
      for (const id of sources) {
        if (!activeConversationAgents.some((agent) => agent.id === id)) return null;
        let root = ".";
        if (!room.configuration?.workspace_dir) {
          // Resolve just the directory, never read or stage the selected document.
          const listing = await fetchWorkspaceDirectory(id, "", undefined, room.id).catch(() => null);
          if (!listing?.absolute_path) return null;
          root = listing.absolute_path;
        }
        result = directMentionSegments(result, id, root);
      }
      return result;
    } finally {
      delete sendLocksRef.current[sendKey];
    }
  }

  async function validateScionReferencesForSend(segments: readonly ComposerSegment[], roomID: string): Promise<boolean> {
    const references = segments.filter(
      (segment): segment is Extract<ComposerSegment, { type: "scion-reference" }> =>
        segment.type === "scion-reference",
    );
    const checks = new Map<string, Promise<ScionReference[]>>();
    for (const reference of references) {
      const key = `${reference.repository}:${reference.objectType}:${reference.objectID}`;
      let request = checks.get(key);
      if (!request) {
        request = searchScionReferences(reference.repository, reference.objectID, new AbortController().signal).then(
          (response) => response.references ?? [],
        );
        checks.set(key, request);
      }
      try {
        const current = await request;
        const sameObject = current.filter(
          (item) => item.object_type === reference.objectType && item.object_id === reference.objectID,
        );
        const selectedVersionExists = sameObject.some((item) => (item.revision || "") === (reference.revision || ""));
        if (!selectedVersionExists) {
          setComposerError(
            reference.objectType === "review" && sameObject.length > 0
              ? t("scionReferenceRevisionChanged")
              : t("scionReferenceNoLongerAvailable"),
            roomID,
          );
          return false;
        }
      } catch (error) {
        setComposerError(localizeAPIError(error, t, t("scionReferenceValidationFailed")), roomID);
        return false;
      }
    }
    return true;
  }

  async function sendMessage(confirmed = false): Promise<void> {
    if (!managerDirect && isManagementSlashCommand(draftText)) {
      setComposerError(t("slashManagerOnly"));
      return;
    }
    if (cloudDisabledReason) return;
    const eligibilityError = cloudTask
      ? ""
      : recipientConfigurationError(draftSegments) || recipientAuthenticationError(draftSegments);
    if (eligibilityError) {
      setComposerError(eligibilityError);
      return;
    }
    if (!data?.current_user_id || !activeConversation || !canSendComposer(draftSegments, attachmentDrafts.length)) {
      return;
    }
    if (!resourcesMatchAgent(draftSegments, resourceAgentID)) {
      setComposerError(t("resourceAgentChanged"));
      return;
    }
    if (composerSendState.status === "sending") {
      return;
    }
    const messageUsesOpenCSG = !cloudTask && outgoingSegmentsUseOpenCSG(draftSegments);
    if (messageUsesOpenCSG && !requireOpenCSGAuthentication()) {
      return;
    }
    const agentOfflineMessage = !cloudTask && activeConversationAgentOfflineMessage(draftSegments);
    if (agentOfflineMessage) {
      setComposerError(agentOfflineMessage);
      return;
    }

    const roomID = activeConversation.id;
    const senderID = data.current_user_id;
    const selectedAttachments = attachmentDrafts.filter(hasAttachmentFile);
    if (selectedAttachments.length !== attachmentDrafts.length) return;
    const files = prepareDirectFiles(
      selectedAttachments.map((draft) => draft.file),
      resolvePath,
    );
    if (!files) {
      setComposerError(t("attachmentReselect"), roomID);
      return;
    }
    const { attachments, metadata } = files;
    const outgoingSegments =
      directFiles && !activeConversation.is_direct && draftSegments.some(isLocalDocument)
        ? await groupFileSegments(draftSegments, activeConversation, roomID)
        : directMentionSegments(draftSegments, directFiles ? activeConversationAgentId : undefined);
    if (outgoingSegments === undefined) return;
    if (!outgoingSegments) {
      setComposerError(t("chatWorkspacePathGone"), roomID);
      return;
    }
    const serializedDraft = serializeComposerSegments(outgoingSegments);
    const matchedSkill =
      !cloudTask && slashShorthandCandidate(serializedDraft)?.name === "use-skill"
        ? await resolveMessageSkill(serializedDraft, roomID, draftSegments)
        : "";
    if (matchedSkill === null) return;
    const { content, resource_refs } =
      cloudTask && !draftSegments.some((segment) => segment.type === "resource")
        ? { content: draftText.trim(), resource_refs: [] }
        : resourceAgentID || draftSegments.some((segment) => segment.type === "resource")
          ? resourceMessageInput(draftSegments, serializedDraft, matchedSkill)
          : { content: normalizeSlashShorthandForPayload(serializedDraft, matchedSkill), resource_refs: [] };
    if (matchedSkill && !canSendResources(content, resource_refs, attachments.length)) {
      setComposerError(t("composerResourceMessageInvalid"), roomID);
      return;
    }
    if (cloudTask) {
      if (!content && !attachments.length && !canSendResources(content, resource_refs, attachments.length)) return;
      if (!confirmed && cloudConsent.request(() => void sendMessage(true), attachments.length > 0)) return;
    }
    // A slash command is parsed from the first character, so prepending quotes
    // would turn `/new` into prose. Refuse loudly instead of losing the command.
    if ((quoteChipsByConversationId[roomID]?.length ?? 0) > 0 && startsWithSlashCommand(content)) {
      setComposerError(t("quoteSlashCommandConflict"), roomID);
      return;
    }
    const fileReferences = cloudTask ? [] : composerFileReferences(outgoingSegments);
    if (!(await validateScionReferencesForSend(outgoingSegments, roomID))) return;
    // Quotes ride along with the message text: see quoteContextText for why the
    // excerpts are still serialized rather than sent as their own payload field.
    const outgoingContent = files.content(withQuoteContext(content, quoteContextText(quoteChips)));
    const outgoingChipIDs = quoteChips.map((chip) => chip.id);
    const fingerprint = messageFingerprint(
      outgoingContent + JSON.stringify(fileReferences),
      selectedAttachments,
      resource_refs,
    );
    if (sendLocksRef.current[roomID]) {
      return;
    }
    sendLocksRef.current[roomID] = true;
    const pending = pendingClientMessagesRef.current[roomID];
    const clientMessage = pending?.fingerprint === fingerprint ? pending : { fingerprint, id: createUUID() };
    pendingClientMessagesRef.current[roomID] = clientMessage;
    setComposerError("", roomID);
    const abortController = new AbortController();
    sendAbortControllersRef.current[roomID]?.abort();
    sendAbortControllersRef.current[roomID] = abortController;
    setComposerSendStatesByConversationId((current) => ({
      ...current,
      [roomID]: { error: "", progress: attachments.length > 0 ? 0 : 100, status: "sending" },
    }));
    const releaseDraft = subscribeToComposerDraft(roomDraftKey, () => {});
    try {
      const created = await sendMessageRequest(
        {
          room_id: roomID,
          sender_id: senderID,
          content: outgoingContent,
          metadata,
          resource_refs,
          file_references: fileReferences,
          client_message_id: clientMessage.id,
          locale,
          attachments,
        },
        {
          signal: abortController.signal,
          onUploadProgress:
            attachments.length > 0
              ? (progress) => {
                  setComposerSendStatesByConversationId((current) => ({
                    ...current,
                    [roomID]: { error: "", progress, status: "sending" },
                  }));
                }
              : undefined,
        },
      );
      if (created.pending) {
        // The backend persisted this as an outbox row, not a delivered room
        // message. Paint the queue row now; the transcript gets the message
        // only when a worker starts its turn.
        const queueParticipantID = queueParticipantIDs.find(Boolean);
        // A main-timeline send is never a thread reply, even while a thread panel
        // is open; tagging it with that thread would paint it in the wrong queue.
        const queuedItem = pendingQueueItemFromMessage(created, roomID, "");
        if (queueParticipantID && queuedItem) announcePendingQueueItem(queueParticipantID, queuedItem);
      } else {
        setBootstrapData((current) => appendMessageToData(current, roomID, created));
      }
      // Only the chips that left with this message are spent; quotes added
      // while the request was in flight stay on the composer. The draft text
      // stays conditional, since the user may have typed on top of it.
      setQuoteChipsByConversationId((current) => removeQuoteChipIDs(current, roomID, outgoingChipIDs));
      if (getComposerDraft(roomDraftKey) === roomDraftSnapshot) clearComposer(roomID, false);
      delete pendingClientMessagesRef.current[roomID];
      setComposerSendStatesByConversationId((current) => ({
        ...current,
        [roomID]: idleComposerSendState,
      }));
    } catch (err) {
      const { signal } = abortController;
      if (messageUsesOpenCSG && (await handleOpenCSGAuthenticationError(err, { signal }))) {
        setComposerError("", roomID);
        setComposerSendStatesByConversationId((current) => ({
          ...current,
          [roomID]: idleComposerSendState,
        }));
        return;
      }
      const message = signal.aborted || isAbortError(err) ? t("sendStopped") : messageSendFailure(err);
      setComposerError(message, roomID);
      setComposerSendStatesByConversationId((current) => ({
        ...current,
        [roomID]: { error: message, progress: current[roomID]?.progress ?? 0, status: "failed" },
      }));
    } finally {
      releaseDraft();
      delete sendLocksRef.current[roomID];
      if (sendAbortControllersRef.current[roomID] === abortController) {
        delete sendAbortControllersRef.current[roomID];
      }
    }
  }

  async function steerMessage(): Promise<void> {
    const roomID = activeConversationId;
    if (
      !roomID ||
      !activeConversation ||
      cloudTask ||
      usesCollaborationTranscript(activeConversation) ||
      draftSegments.length === 0
    ) {
      return;
    }
    // Guidance is plain text. A file chip carries a `FileReference` that the
    // normal send path resolves into message attachments, and steering has no
    // attachment channel, so the chip would arrive as bare display text and
    // then be cleared from the composer.
    if (
      attachmentDrafts.length > 0 ||
      draftSegments.some((segment) => segment.type === "resource" || segment.type === "file")
    ) {
      setComposerError(t("steerTextOnly"), roomID);
      return;
    }
    const content = draftText.trim();
    if (!content) {
      return;
    }
    // A room can have several working turns. The shared selector steers the
    // manager's turn and never falls back to a worker once a manager identity
    // is configured; see models/steerTarget.
    const target = resolveSteerTarget(workingParticipants, activeConversation.manager_id, roomID);
    // A working row without a lease cannot name its turn, and the server now
    // refuses guidance that does not name one.
    if (!target?.participantID || !target.leaseID) {
      setComposerError(t("steerNoActiveTurn"), roomID);
      return;
    }
    if (steerLocksRef.current[roomID]) {
      return;
    }
    steerLocksRef.current[roomID] = true;
    setComposerError("", roomID);
    try {
      await steerMessageRequest({
        room_id: roomID,
        participant_id: target.participantID,
        content,
        lease_id: target.leaseID,
      });
      // Only the text was sent as guidance. Quote chips stay for the next
      // message, and the side effects below only run for the draft that was
      // actually steered.
      clearComposer(roomID, false, content);
      const previous = steerNoticeTimersRef.current[roomID];
      if (previous) window.clearTimeout(previous);
      setSteerNoticesByConversationId((current) => ({ ...current, [roomID]: t("steerSent") }));
      steerNoticeTimersRef.current[roomID] = window.setTimeout(() => {
        delete steerNoticeTimersRef.current[roomID];
        setSteerNoticesByConversationId((current) => {
          if (current[roomID] !== t("steerSent")) return current;
          const { [roomID]: _cleared, ...rest } = current;
          return rest;
        });
      }, 4000);
    } catch (err) {
      const code = apiErrorCode(err);
      setComposerError(
        code === "no_active_turn"
          ? t("steerNoActiveTurn")
          : code === "steer_stale_turn"
            ? t("steerStaleTurn")
            : code === "turn_not_steerable"
              ? t("steerNotSteerable")
              : code === "steer_unsupported"
                ? t("steerUnsupported")
                : code === "steer_timeout"
                  ? t("steerTimeout")
                  : errorMessage(err, t("steerFailed")),
        roomID,
      );
    } finally {
      delete steerLocksRef.current[roomID];
    }
  }

  function stopSending(): void {
    if (!activeConversationId) {
      return;
    }
    sendAbortControllersRef.current[activeConversationId]?.abort();
  }

  function preserveMessagePosition(messageID: string) {
    const messageList = messageListRef.current;
    if (!messageList || !messageID) {
      return;
    }
    const anchor = Array.from(messageList.querySelectorAll<HTMLElement>(".message-row[data-message-id]")).find(
      (element) => element.dataset.messageId === messageID,
    );
    messageListAutoScroll.preserveAnchor(anchor ?? null);
  }

  async function openThreadInConversation(conversationID: string, message: IMMessage | null | undefined) {
    if (!conversationID || !message?.id) {
      return;
    }
    const rootID = isThreadReply(message) ? message.relates_to?.event_id : message.id;
    if (!rootID) {
      return;
    }

    if (conversationID !== activeConversationId) {
      selectConversation(conversationID);
    }

    const conversation = data?.rooms.find((item) => item.id === conversationID);
    const root = isThreadReply(message)
      ? (conversation?.messages.find((item) => item.id === rootID) ??
        conversation?.sidebar_messages?.find((item) => item.id === rootID) ??
        null)
      : message;
    if (!root?.id) {
      return;
    }

    if (conversationID === activeConversationId) {
      preserveMessagePosition(rootID);
    }
    const shouldLoadPersistedThread = isThreadReply(message) || threadHasReplies(root.thread);
    const selection = { roomID: conversationID, rootID };
    activeThreadSelectionRef.current = selection;
    setThreadError("");
    setActiveThreadSelection(selection);
    setActiveThreadView({
      room_id: conversationID,
      root,
      replies: [],
      summary: shouldLoadPersistedThread ? root.thread : null,
    });
    setThreadLoading(shouldLoadPersistedThread);
    if (!shouldLoadPersistedThread) {
      return;
    }

    try {
      await refreshThreadView(selection);
    } catch (err) {
      if (activeThreadSelectionRef.current === selection) {
        setThreadError(errorMessage(err, t("threadLoadFailed")));
      }
    } finally {
      if (activeThreadSelectionRef.current === selection) {
        setThreadLoading(false);
      }
    }
  }

  async function openThread(message: IMMessage | null | undefined) {
    if (!activeConversation) {
      return;
    }
    await openThreadInConversation(activeConversation.id, message);
  }

  // A withdraw runs after an attachment download and a withdraw request, and the
  // user keeps typing during both, so the restore cannot decide on its own that
  // the draft is still the one the confirmation was about. The snapshot travels
  // with that one withdrawal instead of sitting in a shared slot: a second
  // confirmation — or the panel remounting — must not change what the first one
  // compares against.
  function queuedRestoreHasDraft(item: ParticipantQueueItem): boolean {
    if (item.thread_root_id) {
      const key = threadKey(item.room_id, item.thread_root_id);
      return (threadDraftsByKey[key]?.length ?? 0) > 0 || (threadAttachmentDraftsByKey[key]?.length ?? 0) > 0;
    }
    if (item.room_id !== activeConversationId) return false;
    return roomDraft.content.length > 0 || roomDraft.attachments.length > 0;
  }

  function planQueuedRestore(item: ParticipantQueueItem): QueuedRestorePlan {
    // Returning needsConfirmation asks the queue panel to show its inline replace
    // confirmation. The panel only calls the withdraw API after the user
    // explicitly accepts, so a cancel leaves the queued row untouched.
    let capturedDraft: QueuedRestoreDraft | null = null;
    if (item.thread_root_id) {
      const key = threadKey(item.room_id, item.thread_root_id);
      capturedDraft = {
        content: threadDraftsByKey[key] ?? [],
        attachments: threadAttachmentDraftsByKey[key] ?? [],
      };
    } else if (item.room_id === activeConversationId) {
      capturedDraft = {
        content: roomDraft.content,
        attachments: roomDraft.attachments,
      };
    }
    return { needsConfirmation: queuedRestoreHasDraft(item), capturedDraft };
  }

  async function restoreQueuedMessage(
    item: ParticipantQueueItem,
    restoredFiles: File[] | undefined,
    capturedDraft: QueuedRestoreDraft | null,
  ) {
    if (!item.room_id) {
      setComposerError(t("pendingMessageRestoreFailed"));
      return;
    }
    const attachmentCount = item.attachments?.length ?? 0;
    // The queue panel downloads the files before it withdraws the row: the row's
    // attachment reference is what keeps the blob reachable, so a download that
    // runs after the delete answers 404 and the draft comes back empty.
    const restoredDrafts = createAttachmentDrafts(restoredFiles ?? []);
    const selection = item.resource_selection;
    const restoredResources =
      selection?.version === 1 && Array.isArray(selection.refs)
        ? selection.refs.filter(isResourceSnapshot).map((resource) => resourceSegment(resource, selection.agent_id))
        : [];
    const restoredContent = [
      ...restoredResources,
      ...composerSegmentsFromMessageContent(item.text, mentionableUsersByName),
    ];
    // The caller confirmed that an existing draft may be replaced, but that
    // confirmation happened before the attachment download and the withdraw
    // request. If the user kept writing in the meantime, replacing would delete
    // what they typed, so the captured snapshot decides: unchanged, replace;
    // changed, keep both.
    if (item.thread_root_id) {
      const key = threadKey(item.room_id, item.thread_root_id);
      setThreadDraftsByKey((current) =>
        updateDrafts(current, key, mergeRestoredDraft(current[key] ?? [], capturedDraft?.content, restoredContent)),
      );
      setThreadAttachmentDraftsByKey((current) =>
        updateAttachmentDrafts(
          current,
          key,
          mergeRestoredList(current[key] ?? [], capturedDraft?.attachments, restoredDrafts),
        ),
      );
    } else {
      updateRoomDraft(composerDraftKey(userID, item.room_id), (current) => ({
        ...current,
        content: mergeRestoredDraft(current.content, capturedDraft?.content, restoredContent),
        attachments: mergeRestoredList(current.attachments, capturedDraft?.attachments, restoredDrafts),
      }));
    }
    if (restoredDrafts.length < attachmentCount) {
      setComposerError(t("pendingMessageAttachmentsNotRestored", { count: attachmentCount - restoredDrafts.length }));
    }
  }

  async function restoreThread(rootID: string) {
    if (!activeConversation || !rootID) return;
    const root = activeConversation.messages.find((message) => message.id === rootID);
    if (root) {
      await openThread(root);
      return;
    }
    const selection = { roomID: activeConversation.id, rootID };
    activeThreadSelectionRef.current = selection;
    setActiveThreadSelection(selection);
    setActiveThreadView(null);
    setThreadError("");
    setThreadLoading(true);
    try {
      await refreshThreadView(selection);
    } catch (error) {
      if (activeThreadSelectionRef.current === selection) setThreadError(errorMessage(error, t("threadLoadFailed")));
    } finally {
      if (activeThreadSelectionRef.current === selection) setThreadLoading(false);
    }
  }

  const navigateToSearchMatch = useSearchMessageNavigation({
    active: messageListActive && activePane.type === WorkspacePaneTypes.conversation && Boolean(activeConversation),
    roomID: activeConversationId,
    locate,
    messageListRef,
    openThread: restoreThread,
  });

  async function refreshThreadView(selection: ThreadSelection) {
    const view = await fetchThreadRequest(selection.roomID, selection.rootID);
    if (activeThreadSelectionRef.current !== selection) {
      return;
    }
    setActiveThreadView(view);
    setBootstrapData((current) => applyThreadToData(current, selection.roomID, view));
  }

  function messageSendFailure(error: unknown): string {
    const rawMessage = errorMessage(error, "");
    if (/\b(failed to fetch|networkerror|network request failed|load failed|fetch failed)\b/i.test(rawMessage)) {
      return t("sendNetworkError");
    }
    const code = apiErrorCode(error);
    if (code === "manager_direct_required") return t("slashManagerOnly");
    if (cloudTask && (code === "cloud_resources_unavailable" || code === "resource_service_unavailable")) {
      return t("cloudResourceSendFailed");
    }
    if (code.startsWith("resource_") || code === "invalid_resource_reference") {
      void queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentSkills(resourceAgentID) });
      void queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentMCPServers(resourceAgentID) });
      return localizeAPIError(error, t, errorMessage(error, t("sendFailed")));
    }
    return cloudTask
      ? localizeAPIError(error, t, errorMessage(error, t("sendFailed")))
      : errorMessage(error, t("sendFailed"));
  }

  async function sendThreadReply(): Promise<void> {
    if (isManagementSlashCommand(activeThreadDraft)) {
      setThreadError(t("slashManagerOnly"));
      return;
    }
    const eligibilityError =
      recipientConfigurationError(activeThreadDraftSegments) || recipientAuthenticationError(activeThreadDraftSegments);
    if (eligibilityError) {
      setThreadError(eligibilityError);
      return;
    }
    if (!canSendComposer(activeThreadDraftSegments, activeThreadAttachmentDrafts.length)) {
      return;
    }
    if (!resourcesMatchAgent(activeThreadDraftSegments, resourceAgentID)) {
      setThreadError(t("resourceAgentChanged"));
      return;
    }
    const threadSendKey = `thread:${activeThreadDraftKey}`;
    const outgoingSegments =
      directFiles &&
      activeConversation &&
      !activeConversation.is_direct &&
      activeThreadDraftSegments.some(isLocalDocument)
        ? await groupFileSegments(activeThreadDraftSegments, activeConversation, threadSendKey)
        : directMentionSegments(activeThreadDraftSegments, directFiles ? activeConversationAgentId : undefined);
    if (outgoingSegments === undefined) return;
    if (!outgoingSegments) {
      setThreadError(t("chatWorkspacePathGone"));
      return;
    }
    const serializedDraft = serializeComposerSegments(outgoingSegments);
    const matchedSkill =
      !cloudTask && slashShorthandCandidate(serializedDraft)?.name === "use-skill"
        ? await resolveMessageSkill(serializedDraft, threadSendKey, activeThreadDraftSegments)
        : "";
    if (matchedSkill === null) return;
    const input =
      resourceAgentID || activeThreadDraftSegments.some((segment) => segment.type === "resource")
        ? resourceMessageInput(activeThreadDraftSegments, serializedDraft, matchedSkill)
        : { content: normalizeSlashShorthandForPayload(serializedDraft, matchedSkill), resource_refs: [] };
    const files = prepareDirectFiles(
      activeThreadAttachmentDrafts.map((draft) => draft.file),
      resolvePath,
    );
    if (!files) {
      setThreadError(t("attachmentReselect"));
      return;
    }
    const text = files.content(input.content);
    const selection = activeThreadSelectionRef.current;
    if (
      !data?.current_user_id ||
      !activeConversation ||
      !activeThreadRootID ||
      !selection ||
      selection.roomID !== activeConversation.id ||
      selection.rootID !== activeThreadRootID
    ) {
      return;
    }
    if (!canSendResources(text, input.resource_refs, activeThreadAttachmentDrafts.length)) {
      setThreadError(t("composerResourceMessageInvalid"));
      return;
    }
    const messageUsesOpenCSG = outgoingSegmentsUseOpenCSG(activeThreadDraftSegments);
    if (messageUsesOpenCSG && !requireOpenCSGAuthentication()) {
      return;
    }
    const agentOfflineMessage = activeConversationAgentOfflineMessage(activeThreadDraftSegments);
    if (agentOfflineMessage) {
      setThreadError(agentOfflineMessage);
      return;
    }

    if (sendLocksRef.current[threadSendKey]) {
      return;
    }
    sendLocksRef.current[threadSendKey] = true;
    const fingerprint = messageFingerprint(
      text + JSON.stringify(composerFileReferences(outgoingSegments)),
      activeThreadAttachmentDrafts,
      input.resource_refs,
    );
    const pending = pendingClientMessagesRef.current[threadSendKey];
    const clientMessage = pending?.fingerprint === fingerprint ? pending : { fingerprint, id: createUUID() };
    pendingClientMessagesRef.current[threadSendKey] = clientMessage;
    setThreadError("");
    try {
      const created = await sendMessageRequest({
        room_id: activeConversation.id,
        sender_id: data.current_user_id,
        content: text,
        resource_refs: input.resource_refs,
        file_references: composerFileReferences(outgoingSegments),
        client_message_id: clientMessage.id,
        locale,
        attachments: files.attachments,
        metadata: files.metadata,
        relates_to: {
          rel_type: THREAD_RELATION_TYPE,
          event_id: activeThreadRootID,
        },
      });
      setThreadDraftsByKey((current) => updateDrafts(current, activeThreadDraftKey, []));
      setThreadAttachmentDraftsByKey((current) => updateAttachmentDrafts(current, activeThreadDraftKey, []));
      delete pendingClientMessagesRef.current[threadSendKey];
      if (created.pending) {
        const queueParticipantID = queueParticipantIDs.find(Boolean);
        const queuedItem = pendingQueueItemFromMessage(created, activeConversation.id, activeThreadRootID);
        if (queueParticipantID && queuedItem) announcePendingQueueItem(queueParticipantID, queuedItem);
      } else {
        if (activeThreadSelectionRef.current === selection) {
          setActiveThreadView((current) => appendReplyToThreadView(current, created) ?? null);
        }
        setBootstrapData((current) => appendMessageToData(current, activeConversation.id, created));
        await refreshThreadView(selection);
      }
    } catch (err) {
      if (messageUsesOpenCSG && (await handleOpenCSGAuthenticationError(err))) {
        if (activeThreadSelectionRef.current === selection) {
          setThreadError("");
        }
        return;
      }
      if (activeThreadSelectionRef.current === selection) {
        setThreadError(messageSendFailure(err));
      }
    } finally {
      delete sendLocksRef.current[threadSendKey];
    }
  }

  function closeThread() {
    if (activeThreadRootID) {
      preserveMessagePosition(activeThreadRootID);
    }
    resetThread();
  }

  function selectConversationAndCloseThread(id: string) {
    resetThread();
    selectConversation(id);
  }

  function setShowInvite(open: boolean) {
    patchSidePanel({ activePanel: open ? "members" : "tools" });
  }

  function handleInviteAction() {
    if (!activeConversation || isDirectConversation(activeConversation)) return;
    setSubmitError("");
    setMemberActionError("");
    setInviteUserIDs([]);
    setShowInvite(!showInvite);
  }

  async function inviteUsers(): Promise<void> {
    const selected = new Set(inviteUserIDs);
    await addRoomMembers(
      inviteCandidates.filter((candidate) => selected.has(candidate.id)).map((candidate) => candidate.id),
      { closePanel: true },
    );
  }

  async function addRoomMembers(
    userIDs: string[],
    options: { closePanel: boolean; busyMemberID?: string },
  ): Promise<void> {
    if (!data?.current_user_id || !activeConversation || userIDs.length === 0 || memberMutationRef.current) return;
    const roomID = activeConversation.id;
    memberMutationRef.current = true;
    setInviteBusy(options.closePanel);
    setMemberActionBusyID(options.busyMemberID ?? "");
    setSubmitError("");
    setMemberActionError("");
    try {
      const updated = await inviteRoomUsersRequest({
        room_id: roomID,
        inviter_id: data.current_user_id,
        user_ids: userIDs,
        locale,
      });
      setBootstrapData((current) => upsertConversationInData(current, updated));
      if (activeRoomIDRef.current === roomID) {
        setComposerError("");
        if (options.closePanel) setShowInvite(false);
      }
    } catch (err) {
      if (activeRoomIDRef.current === roomID) {
        const localized = localizeAPIError(err, t, errorMessage(err, ""));
        if (options.busyMemberID) setMemberActionError(localized);
        else setSubmitError(localized);
      }
    } finally {
      memberMutationRef.current = false;
      setInviteBusy(false);
      setMemberActionBusyID("");
    }
  }

  async function removeRoomMember(memberID: string): Promise<void> {
    if (!data?.current_user_id || !activeConversation || !memberID || memberMutationRef.current) {
      return;
    }
    const roomID = activeConversation.id;
    memberMutationRef.current = true;
    setMemberActionBusyID(memberID);
    setMemberActionError("");
    try {
      const updated = await removeRoomUserRequest({
        room_id: activeConversation.id,
        inviter_id: data.current_user_id,
        member_id: memberID,
        locale,
      });
      setBootstrapData((current) => upsertConversationInData(current, updated));
      if (activeRoomIDRef.current === roomID) setComposerError("");
    } catch (err) {
      const localized = localizeAPIError(err, t, errorMessage(err, ""));
      if (activeRoomIDRef.current === roomID) setMemberActionError(localized);
    } finally {
      memberMutationRef.current = false;
      setMemberActionBusyID("");
    }
  }

  async function changeExternalMembership(memberID: string, connected: boolean): Promise<void> {
    if (connected) await addRoomMembers([memberID], { closePanel: false, busyMemberID: memberID });
    else await removeRoomMember(memberID);
  }

  async function deleteRoom(roomID: string): Promise<void> {
    if (!data || !roomID) {
      return;
    }

    await deleteRoomRequest(roomID);

    const remainingRooms = rooms.filter((item) => item.id !== roomID);
    setBootstrapData((current) => removeConversationFromData(current, roomID));
    clearComposer(roomID);
    setThreadAttachmentDraftsByKey((current) => clearAttachmentDraftsForConversation(current, roomID));
    setComposerError("", roomID);
    setSubmitError("");
    if (activePaneTypeRef.current === activePane.type && activeRoomIDRef.current === roomID) {
      const nextID = remainingRooms[0]?.id ?? "";
      if (nextID) {
        selectConversation(nextID, { replace: true });
      } else {
        setActiveConversationId("");
        selectComputer({ replace: true });
      }
    }
  }

  async function clearRoomMessages(roomID: string): Promise<void> {
    if (!data || !roomID) {
      return;
    }

    let clearedRoom;
    try {
      clearedRoom = await clearRoomMessagesRequest(roomID);
    } catch (err) {
      setComposerError(localizeAPIError(err, t, errorMessage(err, "")), roomID);
      return;
    }

    invalidateMessageSync(roomID, true);
    setBootstrapData((current) => upsertConversationInData(current, clearedRoom));
    setThreadDraftsByKey((current) => clearThreadDraftsForConversation(current, roomID));
    setThreadAttachmentDraftsByKey((current) => clearAttachmentDraftsForConversation(current, roomID));
    setQuoteChipsByConversationId((current) => clearQuotesForConversation(current, roomID));
    setComposerError("", roomID);
    setSubmitError("");
    if (activeConversationId === roomID) {
      resetThread();
    }
  }

  function applyMention(user: IMUser | null | undefined) {
    const editor = editorRef.current;
    const state = getComposerMentionState(editor);
    if (!state) {
      return;
    }
    if (!replaceMentionQueryWithToken(editor, state, user)) {
      return;
    }
    syncComposerFromEditor();
  }

  function applyScionReference(reference: ScionReference | null | undefined) {
    const editor = editorRef.current;
    const repository = activeConversation?.scion_repository || composerScionRepository;
    if (!editor || !repository || !reference) return;
    if (reference.repository !== repository) return;
    const state = getComposerScionReferenceState(editor);
    if (!replaceScionReferenceQueryWithToken(editor, state, {
      type: "scion-reference",
      repository: reference.repository,
      objectType: reference.object_type,
      objectID: reference.object_id,
      ...(reference.revision ? { revision: reference.revision } : {}),
      label: reference.label,
      url: reference.url,
    })) return;
    setComposerScionReferenceState(null);
    syncComposerFromEditor();
  }

  function selectScionReferenceRepository(repository: string) {
    setScionReferenceRepositories([]);
    setScionReferenceIndex(0);
    setComposerScionRepository(repository);
  }

  function switchScionReferenceRepository() {
    setComposerScionRepository("");
    setScionReferenceRepositories([]);
    setScionReferenceRepositoriesLoaded(false);
    setScionReferenceError("");
  }

  function applySlashCandidate(name: string | null | undefined, editor?: HTMLElement | null) {
    const skillName = String(name || "").trim();
    if (!skillName || !activeConversationId || (!managerDirect && suggestedSlashCommandNames.includes(skillName))) {
      return;
    }
    const managementCommand = suggestedSlashCommandNames.includes(skillName);
    const commandSegments = slashCommandInputSegments(slashCommandLabel(skillName, t));
    const fromNaturalLanguage =
      managementCommand && Boolean(draftText.trim()) && !draftText.trimStart().startsWith("/");
    const nextSegments: ComposerSegment[] = fromNaturalLanguage
      ? [commandSegments[0], { type: "text", text: "\n" }, ...draftSegments]
      : resourceAgentID && !builtinSlashCommandNames.includes(skillName) && !managementCommand
        ? [
            resourceSegment({ source: "skill", id: skillName, name: skillName, type: "skill" }, resourceAgentID),
            { type: "text", text: " " },
          ]
        : commandSegments;
    applySlashSuggestionToComposer(editor ?? editorRef.current, nextSegments, (committedSegments) =>
      updateRoomDraft(roomDraftKey, (current) => ({ ...current, content: committedSegments })),
    );
    setComposerSlashQuery(null);
    setSlashIndex(0);
  }

  function applyThreadSlashCandidate(name: string | null | undefined, editor?: HTMLElement | null) {
    const skillName = String(name || "").trim();
    if (!skillName || !activeThreadDraftKey || suggestedSlashCommandNames.includes(skillName)) {
      return;
    }
    const nextSegments: ComposerSegment[] =
      resourceAgentID && ![...builtinSlashCommandNames, ...suggestedSlashCommandNames].includes(skillName)
        ? [
            resourceSegment({ source: "skill", id: skillName, name: skillName, type: "skill" }, resourceAgentID),
            { type: "text", text: " " },
          ]
        : slashCommandInputSegments(slashCommandLabel(skillName, t));
    applySlashSuggestionToComposer(editor, nextSegments, (committedSegments) => {
      setThreadDraftsByKey((current) => updateDrafts(current, activeThreadDraftKey, committedSegments));
    });
    setThreadSlashQuery(null);
    setThreadSlashIndex(0);
  }

  function applySlashSuggestionToComposer(
    editor: HTMLElement | null | undefined,
    segments: ComposerSegment[],
    onCommit: (segments: ComposerSegment[]) => void,
  ) {
    if (!editor) {
      onCommit(segments);
      return;
    }
    if (!replaceComposerSlashWithSegments(editor, segments, t("remove"))) {
      renderComposerSegments(editor, segments, t("remove"));
      placeCaretAtEnd(editor);
    }
    editor.focus();
    onCommit(parseComposerSegments(editor));
  }

  function onComposerKeyDown(event: ReactKeyboardEvent<HTMLElement>, blockSend = false) {
    if (
      isComposerKeyboardEventComposing(event) ||
      composerIsComposingRef.current ||
      (event.key === "Enter" && composerJustEndedCompositionRef.current)
    ) {
      return;
    }

    if (slashPickerActive) {
      if (
        handleSlashPickerNavigation({
          event,
          candidates: slashCandidates,
          activeIndex: slashIndex,
          pickerOpen: slashPickerActive,
          continuation: mainSkills.continuation,
          onIndexChange: setSlashIndex,
          onApply: (name) => applySlashCandidate(name, editorRef.current),
          onDismiss: () => {
            setSlashPickerDismissed(true);
            setSlashIndex(0);
          },
        })
      ) {
        return;
      }
    }

    if (composerScionReferenceState) {
      const optionCount = scionReferences.length || scionReferenceRepositories.length;
      if (event.key === "Escape") {
        event.preventDefault();
        setComposerScionReferenceState(null);
        return;
      }
      if (optionCount > 0 && event.key === "ArrowDown") {
        event.preventDefault();
        setScionReferenceIndex((value) => (value + 1) % optionCount);
        return;
      }
      if (optionCount > 0 && event.key === "ArrowUp") {
        event.preventDefault();
        setScionReferenceIndex((value) => (value - 1 + optionCount) % optionCount);
        return;
      }
      if (optionCount > 0 && event.key === "Enter" && !event.shiftKey) {
        event.preventDefault();
        if (scionReferences.length > 0) applyScionReference(scionReferences[scionReferenceIndex]);
        else selectScionReferenceRepository(scionReferenceRepositories[scionReferenceIndex]);
        return;
      }
    }

    if (mentionCandidates.length > 0) {
      if (event.key === "ArrowDown") {
        event.preventDefault();
        setMentionIndex((value) => (value + 1) % mentionCandidates.length);
        return;
      }
      if (event.key === "ArrowUp") {
        event.preventDefault();
        setMentionIndex((value) => (value - 1 + mentionCandidates.length) % mentionCandidates.length);
        return;
      }
      if (event.key === "Enter" && !event.shiftKey) {
        event.preventDefault();
        applyMention(mentionCandidates[mentionIndex]);
        return;
      }
    }

    if (event.key === "Backspace" && removeAdjacentMentionToken(editorRef.current, "backward")) {
      event.preventDefault();
      syncComposerFromEditor();
      return;
    }

    if (event.key === "Delete" && removeAdjacentMentionToken(editorRef.current, "forward")) {
      event.preventDefault();
      syncComposerFromEditor();
      return;
    }

    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      if (!blockSend) sendMessage();
      return;
    }

    if (event.key === "Enter" && event.shiftKey) {
      event.preventDefault();
      insertComposerLineBreak(editorRef.current);
      syncComposerFromEditor();
    }
  }

  function onComposerCompositionStart() {
    composerIsComposingRef.current = true;
    composerJustEndedCompositionRef.current = false;
  }

  function onComposerCompositionEnd() {
    composerIsComposingRef.current = false;
    composerJustEndedCompositionRef.current = true;
    requestAnimationFrame(() => {
      composerJustEndedCompositionRef.current = false;
      syncComposerFromEditor();
    });
  }

  function syncComposerFromEditor() {
    const editor = editorRef.current;
    if (!editor || !activeConversationId) {
      return;
    }
    const segments = parseComposerSegments(editor) as ComposerSegment[];
    updateRoomDraft(roomDraftKey, (current) =>
      areComposerSegmentsEqual(current.content, segments) ? current : { ...current, content: segments },
    );
    setComposerMentionState(getComposerMentionState(editor) as ComposerMentionState | null);
    const scionReferenceState = getComposerScionReferenceState(editor) as ComposerMentionState | null;
    setComposerScionReferenceState(scionReferenceState);
    setComposerSlashQuery(getComposerSlashQueryAtSelection(editor));
  }

  function clearComposer(conversationID = activeConversationId, clearQuotes = true, expectedContent?: string) {
    const editor = editorRef.current;
    const draftKey = conversationID ? composerDraftKey(userID, conversationID) : "";
    const draft = draftKey ? getComposerDraft(draftKey) : null;
    const expectedDraftMatches =
      expectedContent === undefined ||
      (draft !== null &&
        draft.attachments.length === 0 &&
        segmentsToPlainText(readConversationDraft(draft.content)).trim() === expectedContent);
    const editorMatches =
      expectedContent === undefined || (expectedDraftMatches && (editor?.textContent ?? "").trim() === expectedContent);
    if (editor && conversationID === activeRoomIDRef.current && editorMatches) {
      editor.innerHTML = "";
      editor.focus();
    }
    if (conversationID) {
      updateRoomDraft(draftKey, (current) => {
        // A steer response can land after the user started typing the next
        // message or attached a file. Only clear the exact text-only draft
        // that was actually steered; never discard work done while the
        // request was in flight.
        if (
          expectedContent !== undefined &&
          (current.attachments.length > 0 || segmentsToPlainText(current.content).trim() !== expectedContent)
        ) {
          return current;
        }
        return { content: [], attachments: [] };
      });
      // Removed-attachment bookkeeping belongs to the draft being cleared.
      // A draft the user changed while the request was in flight keeps its own.
      if (expectedDraftMatches) {
        setRemovedAttachmentsByConversationId((current) => {
          if (!current[conversationID]) {
            return current;
          }
          const { [conversationID]: _removed, ...rest } = current;
          return rest;
        });
      }
    }
    // An open mention or slash picker belongs to what the user is typing now,
    // not to the text that was just sent.
    if (conversationID === activeRoomIDRef.current && expectedDraftMatches) {
      setComposerMentionState(null);
      setComposerScionReferenceState(null);
      setComposerSlashQuery(null);
    }
    if (conversationID && clearQuotes) {
      clearComposerQuotes(conversationID);
    }
  }

  /**
   * Drop every quote attached to one composer, leaving the draft alone. This is
   * the whole-composer clear (room left, explicit clear draft); a send instead
   * removes only the chips that left with that message, so quotes added while the
   * request was in flight are not wiped.
   */
  function clearComposerQuotes(conversationID: string) {
    setQuoteChipsByConversationId((current) => clearQuotesForConversation(current, conversationID));
  }

  /**
   * Attach a quoted excerpt to the composer. The snapshot is taken here: the
   * source message may keep streaming afterwards, and the chip must not follow.
   */
  function addComposerQuote(source: QuoteSource): void {
    const conversationID = activeConversationId;
    const chip = createQuoteChip(source);
    if (!conversationID || !chip) return;
    // Over the caps the append is a no-op, which reads as a dead button; say
    // why instead of dropping the quote on the floor.
    const chips = quoteChipsByConversationId[conversationID] ?? emptyQuoteChips;
    if (!canQuoteMore(chips, chip.text)) {
      setComposerError(t("quoteLimitReached"), conversationID);
      return;
    }
    setQuoteChipsByConversationId((current) => ({
      ...current,
      [conversationID]: appendQuoteChip(current[conversationID] ?? emptyQuoteChips, chip),
    }));
  }

  function removeComposerQuote(id: string): void {
    const conversationID = activeConversationId;
    if (!conversationID) return;
    setQuoteChipsByConversationId((current) => {
      const chips = current[conversationID];
      if (!chips) return current;
      const next = removeQuoteChip(chips, id);
      if (next.length === chips.length) return current;
      return { ...current, [conversationID]: next };
    });
  }

  function addComposerAttachments(files: File[]): void {
    if (!activeConversationId || files.length === 0) {
      return;
    }
    const selection = selectComposerAttachmentFiles(files, attachmentDrafts);
    setAttachmentWarning(attachmentSelectionError(selection, t));
    if (selection.files.length === 0) {
      return;
    }
    const nextDrafts = createAttachmentDrafts(selection.files);
    updateRoomDraft(roomDraftKey, (current) => ({
      ...current,
      attachments: mergeComposerAttachments(current.attachments, nextDrafts),
    }));
    setComposerSendStatesByConversationId((current) => ({
      ...current,
      [activeConversationId]: idleComposerSendState,
    }));
  }

  function removeComposerAttachment(id: string): void {
    if (!activeConversationId) {
      return;
    }
    const index = attachmentDrafts.findIndex((draft) => draft.id === id);
    if (index < 0) {
      return;
    }
    setAttachmentWarning("");
    setRemovedAttachmentsByConversationId((current) => {
      const existing = current[activeConversationId]?.attachments ?? [];
      return {
        ...current,
        [activeConversationId]: {
          attachments: [...existing, { draft: attachmentDrafts[index], index }],
          removedAt: Date.now(),
        },
      };
    });
    updateRoomDraft(roomDraftKey, (current) => ({
      ...current,
      attachments: current.attachments.filter((draft) => draft.id !== id),
    }));
    setComposerSendStatesByConversationId((current) => ({
      ...current,
      [activeConversationId]: idleComposerSendState,
    }));
  }

  function undoRemoveComposerAttachment(): void {
    if (!activeConversationId) {
      return;
    }
    const removed = removedAttachmentsByConversationId[activeConversationId];
    if (!removed || removed.attachments.length === 0) {
      return;
    }
    updateRoomDraft(roomDraftKey, (current) => {
      const restored = [...current.attachments];
      for (const attachment of [...removed.attachments].reverse()) {
        restored.splice(attachment.index, 0, attachment.draft);
      }
      return { ...current, attachments: restored };
    });
    setRemovedAttachmentsByConversationId((current) => {
      const { [activeConversationId]: _removed, ...rest } = current;
      return rest;
    });
  }

  function addThreadAttachments(files: File[]): void {
    if (!activeThreadDraftKey || files.length === 0) {
      return;
    }
    const selection = selectAttachmentFiles(files, activeThreadAttachmentDrafts);
    setThreadAttachmentWarning(attachmentSelectionError(selection, t));
    if (selection.files.length === 0) {
      return;
    }
    const nextDrafts = createAttachmentDrafts(selection.files);
    setThreadAttachmentDraftsByKey((current) => {
      const existing = current[activeThreadDraftKey] ?? [];
      return updateAttachmentDrafts(current, activeThreadDraftKey, [...existing, ...nextDrafts]);
    });
  }

  function removeThreadAttachment(id: string): void {
    if (!activeThreadDraftKey) {
      return;
    }
    setThreadAttachmentWarning("");
    setThreadAttachmentDraftsByKey((current) =>
      updateAttachmentDrafts(
        current,
        activeThreadDraftKey,
        (current[activeThreadDraftKey] ?? []).filter((draft) => draft.id !== id),
      ),
    );
  }

  function clearComposerError() {
    setComposerError("");
    setAttachmentWarning("");
  }

  function clearMemberActionError() {
    setMemberActionError("");
  }

  function closeConversationTools() {
    setShowMemberList(false);
    setShowChannelTools(false);
  }

  return {
    activeChannel,
    activeConversation,
    activeConversationMembers,
    activeThreadRootID,
    channels,
    closeConversationTools,
    directMessages,
    handleRealtimeEvent,
    history,
    openThreadInConversation,
    navigateToSearchMatch: (roomID: string, message: IMMessage) => {
      if (isToolCallMessage(message)) setShowToolCalls(true);
      navigateToSearchMatch(roomID, message);
    },
    roomCount,
    selectedConversation,
    selectedMessageCount,
    selectConversationAndCloseThread,
    threadCount,
    threadGroups,
    usersById,
    cloudAgentOnline,
    visibleMessages,
    clearComposerError,
    conversationViewProps: {
      memberPanelProps:
        showInvite && data && !isDirectConversation(activeConversation)
          ? {
              t,
              agents,
              candidates: [
                ...new Set([
                  ...inviteCandidates,
                  ...roomExternalMessageCandidates(activeConversation, displayUsers, agents),
                ]),
              ],
              members: activeConversationMembers,
              currentUserID: data.current_user_id || "",
              inviteUserIDs,
              inviteBusy,
              memberActionBusyID,
              memberActionError,
              onRemoveMember: removeRoomMember,
              onExternalMembershipChange: changeExternalMembership,
              onInviteUserIDsChange: setInviteUserIDs,
              submitError,
              onClose: () => setShowInvite(false),
              onInvite: inviteUsers,
            }
          : null,
      conversation: selectedConversation,
      activityActive: messageListActive && !workspaceDialogOpen,
      visibleMessages,
      currentUserID: data?.current_user_id,
      usersById,
      locale,
      t,
      theme,
      workingParticipants,
      onStopWorkingTurn: stopWorkingTurn,
      selectedMessageCount,
      logAgent,
      conversationMembers: activeConversationMembers,
      showMemberList,
      onToggleMemberList: setShowMemberList,
      showChannelTools,
      onToggleChannelTools: setShowChannelTools,
      showToolCalls,
      onToggleToolCalls: setShowToolCalls,
      memberMenuRef,
      channelToolsRef,
      messageListRef,
      hasNewMessages: messageListAutoScroll.hasNewMessages,
      isAwayFromBottom: messageListAutoScroll.isAwayFromBottom,
      onFollowLatest: () => messageListAutoScroll.follow(),
      historyError,
      onRetryHistory: retryHistory,
      messageOutline: history.outline,
      onLocateMessage: locate,
      onLoadOlder: hasOlder ? () => loadOlder(sharedHistory ? preserveHistoryAnchor.current : undefined) : undefined,
      editorRef,
      onDeleteRoom: deleteRoom,
      onClearRoomMessages: clearRoomMessages,
      inviteActionLabel,
      onInviteAction: handleInviteAction,
      mentionCandidates,
      mentionIndex,
      scionReferencePicker: {
        scionReferences,
        scionReferenceRepositories: activeConversation?.scion_repository ? [] : scionReferenceRepositories,
        scionReferenceRepository: activeConversation?.scion_repository ? "" : composerScionRepository,
        onSelectScionReferenceRepository: selectScionReferenceRepository,
        onSwitchScionReferenceRepository: switchScionReferenceRepository,
        scionReferenceOpen: Boolean(composerScionReferenceState),
        scionReferenceIndex,
        scionReferenceLoading,
        scionReferenceError,
        onApplyScionReference: applyScionReference,
      },
      onApplyMention: applyMention,
      slashCandidates,
      slashIndex,
      slashPickerLoading,
      slashContinuation: mainSkills.continuation,
      slashPickerOpen: slashPickerActive,
      onApplySlashCandidate: applySlashCandidate,
      managerProfile:
        recipientAgentsForSegments(draftSegments)
          .map(recipientProfile)
          .find(
            (profile) =>
              providerNeedsAuth(profile?.provider) &&
              authStatuses[normalizeAuthProviderName(profile?.provider)]?.authenticated === false,
          ) ??
        recipientAgentsForSegments(draftSegments).map(recipientProfile)[0] ??
        null,
      composerDisabledReason: cloudTask ? cloudDisabledReason : composerConfigurationError(draftSegments),
      threadComposerDisabledReason: composerConfigurationError(activeThreadDraftSegments),
      authStatuses,
      authBusyProvider,
      onProviderLogin,
      resourceAgentID,
      onPickResources: (resources: ResourceSnapshot[]) =>
        updateRoomDraft(roomDraftKey, (current) => ({
          ...current,
          content: addResources(current.content, resources, resourceAgentID),
        })),
      onPickThreadResources: (resources: ResourceSnapshot[]) =>
        setThreadDraftsByKey((current) =>
          updateDrafts(
            current,
            activeThreadDraftKey,
            addResources(current[activeThreadDraftKey] ?? [], resources, resourceAgentID),
          ),
        ),
      draftSegments,
      draftText,
      attachmentDrafts: markDirectFiles(attachmentDrafts, directFiles),
      quoteChips,
      onRemoveQuote: removeComposerQuote,
      onAddQuote: addComposerQuote,
      removedAttachmentCount: removedAttachment?.attachments.length ?? 0,
      removedAttachmentName:
        removedAttachment?.attachments.length === 1 ? (removedAttachment.attachments[0]?.draft.name ?? "") : "",
      sendError: composerSendState.error,
      sendProgress: composerSendState.progress,
      sendStatus: composerSendState.status,
      onAddAttachments: addComposerAttachments,
      onRemoveAttachment: removeComposerAttachment,
      onClearDraft: () => {
        if (sendLocksRef.current[activeConversationId]) return;
        clearComposer();
        setComposerError("");
        setComposerSendStatesByConversationId((current) => ({
          ...current,
          [activeConversationId]: idleComposerSendState,
        }));
      },
      onUndoRemoveAttachment: undoRemoveComposerAttachment,
      mentionableUsersByName,
      onSyncComposer: syncComposerFromEditor,
      onComposerKeyDown,
      onComposerCompositionStart,
      onComposerCompositionEnd,
      cloudSendConfirmation: cloudConsent.dialog,
      onSendMessage: () => sendMessage(),
      onSteerMessage: () => steerMessage(),
      steerNotice: steerNoticesByConversationId[activeConversationId] ?? "",
      onRetrySend: () => sendMessage(),
      onStopSend: stopSending,
      composerError: (draftSegments.length ? cloudDisabledReason : "") || composerError,
      managerDirect,
      queueParticipantIDs,
      onRestoreQueuedMessage: restoreQueuedMessage,
      onBeforeRestoreQueuedMessage: planQueuedRestore,
      onRetrySaveDraft: retrySaveRoomDraft,
      onDismissDraftSaveError: dismissRoomDraftSaveError,
      messageActionBusy,
      messageActionFeedback,
      onMessageAction,
      onPreserveMessageAnchor: messageListAutoScroll.preserveAnchor,
      activeThreadSelection: activeThreadSelection?.roomID === activeConversationId ? activeThreadSelection : null,
      activeThreadView,
      threadLoading,
      threadError: threadError || threadAttachmentWarning,
      threadDraftSegments: activeThreadDraftSegments,
      threadAttachmentDrafts: markDirectFiles(activeThreadAttachmentDrafts, directFiles),
      onOpenThread: openThread,
      onRestoreThread: restoreThread,
      onCloseThread: closeThread,
      onThreadDraftChange: (segments: ComposerSegment[]) => {
        if (!activeThreadDraftKey) {
          return;
        }
        setThreadDraftsByKey((current) => updateDrafts(current, activeThreadDraftKey, segments));
        setThreadSlashPickerDismissed(false);
        if (segmentsToPlainText(segments) !== activeThreadDraft) {
          setThreadSlashIndex(0);
        }
      },
      onThreadSlashQueryChange: setThreadSlashQuery,
      onSendThreadReply: sendThreadReply,
      onAddThreadAttachments: addThreadAttachments,
      onRemoveThreadAttachment: removeThreadAttachment,
      onRemoveMember: removeRoomMember,
      memberActionBusyID,
      memberActionError,
      onClearMemberActionError: clearMemberActionError,
      threadSlashCandidates,
      threadSlashIndex,
      threadSlashPickerLoading: threadSkills.loading,
      threadSlashContinuation: threadSkills.continuation,
      threadSlashPickerOpen: threadSlashPickerActive,
      onApplyThreadSlashCandidate: applyThreadSlashCandidate,
      onDismissThreadSlashPicker: () => {
        setThreadSlashPickerDismissed(true);
        setThreadSlashIndex(0);
      },
      onSetThreadSlashIndex: setThreadSlashIndex,
    },
  };
}

type SlashPickerStateInput = {
  draftText: string;
  disabled?: boolean;
  enabled: boolean;
  canManage?: boolean;
  query?: string | null;
  skillOptions: SlashSkillOption[];
  t?: (key: string) => string;
};

type SlashPickerState = {
  query: string | null;
  active: boolean;
  candidates: SlashPickerCandidate[];
};

export function buildSlashPickerState(input: SlashPickerStateInput): SlashPickerState {
  const query = input.query === undefined ? slashPickerQueryForDraft(input.draftText) : input.query;
  const active = Boolean(input.enabled && query !== null && !input.disabled);
  if (!active) {
    return {
      query,
      active: false,
      candidates: [],
    };
  }

  return {
    query,
    active: true,
    candidates: [
      ...builtinSlashCommandNames
        // Keep /new parsing and execution available without suggesting the legacy entry point.
        .filter((name) => name !== "new" && fuzzySkillMatch(name, query ?? ""))
        .map((name) => ({ description: slashCommandDescription(name), name, type: "command" as const })),
      ...suggestedSlashCommandNames
        .filter(
          (name) =>
            fuzzySkillMatch(name, query ?? "") ||
            (input.t && fuzzySkillMatch(slashCommandLabel(name, input.t), query ?? "")),
        )
        .map((name) => ({
          description: slashCommandDescription(name),
          ...(input.canManage === false ? { disabled: true } : {}),
          name,
          type: "command" as const,
        })),
      ...input.skillOptions
        .map((skill) => ({ ...skill, name: skill.id ?? skill.name }))
        .filter(
          (skill) =>
            !builtinSlashCommandNames.includes(skill.name) &&
            !suggestedSlashCommandNames.includes(skill.name) &&
            fuzzySkillMatch(skill.name, query ?? ""),
        )
        .map((skill) => ({ description: skill.description, name: skill.name, type: "skill" as const })),
    ],
  };
}

function slashCommandDescription(name: string): string {
  if (name === "new") {
    return "Start a new conversation";
  }
  if (name === "创建智能体") {
    return "建议创建智能体，不会自动执行";
  }
  if (name === "创建智能体团队") {
    return "建议创建智能体团队，不会自动执行";
  }
  if (name === "创建房间") {
    return "建议创建房间，不会自动执行";
  }
  return "";
}

export function slashPickerQueryForDraft(draftText: string): string | null {
  const trimmed = draftText.trimStart();
  if (!trimmed.startsWith("/")) {
    return null;
  }
  const query = trimmed.slice(1);
  return /\s/.test(query) ? null : query.toLowerCase();
}

export function slashCommandInputText(skillName: string): string {
  return `/${String(skillName || "").trim()} `;
}

function slashCommandInputSegments(skillName: string): ComposerSegment[] {
  const text = slashCommandInputText(skillName);
  const command = text.trimEnd();
  return [
    { type: "slash", text: command },
    { type: "text", text: text.slice(command.length) },
  ];
}

function isAbortError(error: unknown): boolean {
  return (
    (error instanceof DOMException && error.name === "AbortError") ||
    (error instanceof Error && error.name === "AbortError") ||
    (error !== null &&
      error !== undefined &&
      typeof error === "object" &&
      "name" in error &&
      String((error as { name?: unknown }).name) === "AbortError")
  );
}

function fuzzySkillMatch(name: string, query: string): boolean {
  if (!query) {
    return true;
  }
  const text = name.toLowerCase();
  let offset = 0;
  for (const char of query.toLowerCase()) {
    offset = text.indexOf(char, offset);
    if (offset < 0) {
      return false;
    }
    offset += 1;
  }
  return true;
}
