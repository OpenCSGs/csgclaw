import { desktopApproval } from "@/models/agentActivity";
import { createUUID } from "@/shared/lib/uuid";
import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useRelayPublication } from "./useRelayPublication";
import { invalidateAgentSkillHealth } from "./useAgentSkillHealth";
import { useAgentResourceLists } from "./useAgentResourceLists";
import { useAgentResourceEnablement } from "./useAgentResourceEnablement";
import { useBlocker } from "react-router-dom";
import { confirmWithFocusRecovery } from "@/shared/platform/confirm";
import { apiErrorBillingURL, apiErrorCode, errorMessage as apiErrorMessage } from "@/api/client";
import { loginCLIProxyProviderRequest } from "@/api/cliproxy";
import {
  batchAddAgentMCPServersRequest,
  batchDeleteAgentMCPServersRequest,
  batchAddAgentSkillsRequest,
  createBotRequest,
  createManagerAgentRequest,
  createNotificationBotRequest,
  deleteAgentLikeRequest,
  archiveAgent,
  deleteAgentSkillRequest,
  deleteBotRequest,
  deleteFeishuParticipantRequest,
  fetchAgent,
  generateAgentDescriptionRequest,
  fetchAgentProfile,
  fetchAgentProfileDefaults,
  fetchAgentMCPServers,
  fetchAgentSkillSummaries,
  finalizeFeishuRegistrationRequest,
  patchNotificationBotRequest,
  permanentlyDeleteAgent,
  runAgentActionRequest,
  setAgentResourceEnabled,
  startFeishuRegistrationRequest,
  updateAgentRequest,
} from "@/api/agents";
import { fetchAgentMCPServerSourceStatus, syncAgentMCPServerSource } from "@/api/mcp";
import { installAgentRuntime, type AgentRuntimeInstallation } from "@/api/agentRuntimes";
import type {
  AgentSkillInstallOptions,
  AgentUpdatePayload,
  FeishuRegistration,
  FeishuRegistrationFinalizeResult,
  FetchAgentsOptions,
} from "@/api/agents";
import { patchCsgclawUserRequest } from "@/api/participants";
import {
  publishAgentTemplateRequest,
  publishHubTemplateToCommunityRequest,
  saveTeamTemplateRequest,
  type AgentTemplatePublishTarget,
} from "@/api/hub";
import type { HubTemplate } from "@/models/hubWorkspace";
import { createUserRequest, joinAgentToRoomRequest } from "@/api/im";
import { applyAgentCreationResources, reconcileCreatedAgentRuntime } from "@/api/agentCreation";
import type { AgentCreationResources } from "@/models/agentCreation";
import { createTeamRequest, deleteTeamRequest, fetchTeams, updateTeamRequest } from "@/api/tasks";
import type { CreateTeamPayload } from "@/api/tasks";
import {
  BOT_CREATE_KIND_NOTIFICATION,
  BOT_CREATE_KIND_WORKER,
  BOT_TYPE_NORMAL,
  BOT_TYPE_NOTIFICATION,
  DEFAULT_RUNTIME_KIND,
  CANONICAL_MANAGER_AGENT_ID,
  MANAGER_AGENT_ID,
  MANAGER_AGENT_ROLE,
  WORKER_AGENT_ROLE,
} from "@/shared/constants/agents";
import {
  ACTION_CONFIRM_COMPUTER_USE,
  ACTION_DENY_COMPUTER_USE,
  ACTION_REBUILD_MANAGER,
} from "@/shared/constants/messages";
import { desktopCommand } from "@/api/computerUse";
import { selectUnusedAgentAvatar } from "@/shared/avatarOptions";
import { AGENT_CREATION_WARNINGS_STORAGE_KEY, FEISHU_REGISTRATIONS_STORAGE_KEY } from "@/shared/storage/keys";
import { localizeAPIError, localizeAPIErrorWithDiagnostics } from "@/shared/i18n";
import { agentDraftWithAvailableModels } from "@/models/agentCreationModels";
import {
  applyTemplateToDraft,
  advanceAgentProgress,
  agentOfflineReasonLabel,
  agentRecoveryMessage,
  agentProfileConfig,
  agentRuntimeKind,
  agentRuntimeState,
  agentDraftMissingRequiredEnv,
  agentDraftWithRuntimeFieldsFromAgent,
  agentPageLLMProfileChanged,
  agentRuntimePollSettled,
  agentToDraft,
  isAgentProfileDraftComplete,
  isAgentProfileMarkedComplete,
  canPublishCommunityTemplateRuntime,
  defaultWorkerImageForRuntime,
  draftMCPServersForSave,
  draftRuntimeOptionsForSave,
  draftToProfileComparePayload,
  draftToProfile,
  ensureNotifierPullSubscriptionDraft,
  feishuAgentParticipant,
  isAgentRuntimeUnavailable,
  isAgentRunning,
  isManagerAgent,
  isNotificationBotAgent,
  isNotificationBotDraftContext,
  isNotifierRuntimeDraft,
  isNotifierRuntimeDraftOnAgentPage,
  notifierFormIsComplete,
  mergeAgentIntoList,
  normalizeAuthProviderName,
  normalizeTemplateSelection,
  partitionWorkspaceAgentItems,
  resolveAgentAvatarSource,
  resolveAgentAvatarUserID,
  normalizeRuntimeKind,
  profileSelectorFromDraft,
  providerNeedsAuth,
  resolvedNotifierWebhookOrigin,
  resolveRuntimeSelection,
  resolveAgentChannelUserID,
  shouldWaitForManagerRuntimeAfterProfileSave,
  modelRequestKey,
  startAgentCreateProgress,
} from "@/models/agents";
import type {
  AgentCreateProgressState,
  AgentDraft,
  AgentLike,
  AgentProfileLike,
  AgentTemplateLike,
  RuntimeBootstrapConfig,
} from "@/models/agents";
import { isDirectConversation, localIdentitiesMatch, upsertUserInData } from "@/models/conversations";
import type { MCPServer, MCPServerSourceStatus } from "@/models/mcp";
import { displayTeam, teamMemberIDs } from "@/models/tasks";
import type { WorkspaceTeam } from "@/models/tasks";
import {
  modelProviderCatalogForAgentAvailability,
  modelProviderCatalogWithModels,
  modelProviderConfigUsesOpenCSG,
  modelProviderOptionsFromCatalog,
  type ModelProviderCatalog,
} from "@/models/modelProviders";
import { agentTemplatesSearch, WorkspacePaneTypes } from "@/models/routing";
import { useCLIProxyAuthStatuses } from "./useCLIProxyAuthStatuses";
import { workspaceQueryKeys } from "./workspaceQueries";
import type { MessageAction, MessageActionFeedback, MessageLike } from "@/components/business/MessageContent/types";
import type { IMConversation, IMUser } from "@/models/conversations";
import type { UseAgentControllerArgs } from "./types";
import { useProfileModelOptions } from "./useProfileModelOptions";
import { useGlobalNotice } from "@/components/ui";
import {
  agentCreationDraft,
  applyAgentCreationDraft,
  creationDraftKey,
  discardCreationDraft,
  emptyAgentCreationResources,
  parseAgentCreationDraft,
  parseTeamCreationDraft,
  readCreationDraft,
  saveCreationDraft,
  teamCreationDraft,
  type CreationDraftSaveResult,
  type CreationDraftSession,
} from "./creationDrafts";

const SANDBOX_RUNTIME_REFRESH_INTERVAL_MS = 3000;

type AgentModalMode = "create" | "edit";
type AgentAction = "delete" | "recreate" | "start" | "stop" | "upgrade";

type FeishuPendingRegistration = FeishuRegistration & {
  agent_id: string;
  registration_id: string;
};

function runtimeChoicesFromBootstrapConfig(config: RuntimeBootstrapConfig | null | undefined) {
  return Array.isArray(config?.worker_runtime_choices) ? config.worker_runtime_choices : [];
}

function hasUnavailableSandboxRuntimeChoice(config: RuntimeBootstrapConfig | null | undefined): boolean {
  return runtimeChoicesFromBootstrapConfig(config).some((item) => item?.sandbox_enabled && item?.installed === false);
}

type AgentCreateMode = "template" | "custom";

type AgentWithProfile = {
  agent: AgentLike;
  profile?: AgentProfileLike | null;
};

type AgentPageDraftData = {
  agent: AgentLike;
  draft: AgentDraft;
};

type AgentPageNoticeTone = "info" | "warning" | "success";
type AgentPageNoticeState = {
  message: string;
  tone: AgentPageNoticeTone;
};

function loadPersistentAgentCreationWarnings(): Record<string, AgentPageNoticeState> {
  if (typeof window === "undefined") return {};
  try {
    const parsed = JSON.parse(window.localStorage.getItem(AGENT_CREATION_WARNINGS_STORAGE_KEY) || "{}");
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    return Object.fromEntries(
      Object.entries(parsed).filter(
        ([agentID, notice]) =>
          Boolean(agentID) &&
          Boolean(notice) &&
          typeof notice === "object" &&
          typeof (notice as AgentPageNoticeState).message === "string" &&
          (notice as AgentPageNoticeState).tone === "warning",
      ),
    ) as Record<string, AgentPageNoticeState>;
  } catch {
    return {};
  }
}

function savePersistentAgentCreationWarnings(notices: Record<string, AgentPageNoticeState>): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(AGENT_CREATION_WARNINGS_STORAGE_KEY, JSON.stringify(notices));
  } catch {
    // Storage may be unavailable in a hardened browser; the in-memory notice still works.
  }
}
type AgentActionBusyEntry = {
  busyKey: string;
  visible: boolean;
};
type AgentActionBusyState = Record<string, AgentActionBusyEntry>;
type FeishuActionKind = "connect" | "disconnect" | "finalize";

export function feishuRegistrationFinalizeNotice(result: FeishuRegistrationFinalizeResult | null | undefined): {
  kind: "success" | "warnings";
  warnings: string[];
} {
  const warnings = (result?.warnings || []).map((warning) => String(warning || "").trim()).filter(Boolean);
  return { kind: warnings.length > 0 ? "warnings" : "success", warnings };
}

const AGENT_RUNTIME_SYNC_INTERVAL_MS = 2_000;
const AGENT_RUNTIME_SYNC_TIMEOUT_MS = 120_000;
const GLOBAL_AGENT_PAGE_NOTICE_KEY = "__global__";

function cloneMCPServersForDraft(servers: AgentDraft["mcpServers"]): AgentDraft["mcpServers"] {
  return servers && typeof servers === "object" ? { ...servers } : servers;
}
const FEISHU_CHANNEL_ACTION = "feishu";
const FEISHU_REGISTRATION_DEFAULT_POLL_SECONDS = 3;
const FEISHU_REGISTRATION_MIN_POLL_SECONDS = 1;
const FEISHU_REGISTRATION_MAX_POLL_SECONDS = 30;
const AGENT_CREATE_NAME_RETRY_LIMIT = 20;
const noopRefreshWorkspaceModelProviders = async (): Promise<null> => null;
const noopSelectModelProvider = (): void => undefined;

function feishuActionKey(agentID: string, action: FeishuActionKind): string {
  return `${agentID}:${FEISHU_CHANNEL_ACTION}:${action}`;
}

function feishuRegistrationExpired(registration: FeishuRegistration | null | undefined, now = Date.now()): boolean {
  const expiresAt = Date.parse(String(registration?.expires_at || ""));
  return Number.isFinite(expiresAt) && expiresAt <= now;
}

function feishuRegistrationFinalizeClearsPending(error: unknown): boolean {
  if (!error || typeof error !== "object") {
    return false;
  }
  const status = Number((error as { status?: unknown }).status);
  return status === 404 || status === 410;
}

function normalizeFeishuPendingRegistration(
  registration: FeishuRegistration | null | undefined,
  fallbackAgentID: string,
): FeishuPendingRegistration | null {
  const registrationID = String(registration?.registration_id || "").trim();
  const agentID = String(registration?.agent_id || fallbackAgentID || "").trim();
  if (!registrationID || !agentID || feishuRegistrationExpired(registration)) {
    return null;
  }
  return {
    ...registration,
    agent_id: agentID,
    registration_id: registrationID,
  };
}

function feishuRegistrationPollDelayMs(registration: FeishuRegistration | null | undefined): number {
  const rawSeconds = Number(registration?.next_poll_seconds);
  const seconds = Number.isFinite(rawSeconds) && rawSeconds > 0 ? rawSeconds : FEISHU_REGISTRATION_DEFAULT_POLL_SECONDS;
  return Math.min(FEISHU_REGISTRATION_MAX_POLL_SECONDS, Math.max(FEISHU_REGISTRATION_MIN_POLL_SECONDS, seconds)) * 1000;
}

function isAgentNameConflictError(error: unknown): boolean {
  if (!error || typeof error !== "object") {
    return false;
  }
  const code = apiErrorCode(error);
  if (code) return code === "agent_name_conflict";
  // Older servers return plain text for this conflict.
  return /^(?:agent )?name ".+" already exists$/i.test(apiErrorMessage(error, "").trim());
}

function splitAgentNameSuffix(name: string): { baseName: string; nextIndex: number } {
  const trimmed = String(name || "").trim();
  const match = trimmed.match(/^(.*?)-(\d+)$/);
  if (!match) {
    return { baseName: trimmed, nextIndex: 2 };
  }
  return {
    baseName: match[1] || trimmed,
    nextIndex: Number.parseInt(match[2] || "1", 10) + 1,
  };
}

function nextAvailableAgentName(name: string, existingNames: Iterable<string>): string {
  const normalizedExisting = new Set(
    Array.from(existingNames, (item) =>
      String(item || "")
        .trim()
        .toLowerCase(),
    ).filter(Boolean),
  );
  const trimmed = String(name || "").trim();
  if (!trimmed) {
    return "";
  }
  if (!normalizedExisting.has(trimmed.toLowerCase())) {
    return trimmed;
  }
  const { baseName, nextIndex } = splitAgentNameSuffix(trimmed);
  const safeBaseName = baseName.trim() || trimmed;
  for (let index = nextIndex; index < nextIndex + AGENT_CREATE_NAME_RETRY_LIMIT; index += 1) {
    const candidate = `${safeBaseName}-${index}`;
    if (!normalizedExisting.has(candidate.toLowerCase())) {
      return candidate;
    }
  }
  return `${safeBaseName}-${createUUID().replace(/-/g, "").slice(0, 12)}`;
}

function pruneFeishuPendingRegistrations(
  registrations: Record<string, FeishuPendingRegistration>,
): Record<string, FeishuPendingRegistration> {
  const next: Record<string, FeishuPendingRegistration> = {};
  Object.entries(registrations).forEach(([agentID, registration]) => {
    const normalized = normalizeFeishuPendingRegistration(registration, agentID);
    if (normalized) {
      next[normalized.agent_id] = normalized;
    }
  });
  return next;
}

function loadFeishuPendingRegistrations(): Record<string, FeishuPendingRegistration> {
  if (typeof window === "undefined") {
    return {};
  }
  try {
    const raw = window.localStorage.getItem(FEISHU_REGISTRATIONS_STORAGE_KEY);
    if (!raw) {
      return {};
    }
    const decoded = JSON.parse(raw);
    if (!decoded || typeof decoded !== "object" || Array.isArray(decoded)) {
      saveFeishuPendingRegistrations({});
      return {};
    }
    const pruned = pruneFeishuPendingRegistrations(decoded as Record<string, FeishuPendingRegistration>);
    saveFeishuPendingRegistrations(pruned);
    return pruned;
  } catch {
    saveFeishuPendingRegistrations({});
    return {};
  }
}

function saveFeishuPendingRegistrations(registrations: Record<string, FeishuPendingRegistration>): void {
  if (typeof window === "undefined") {
    return;
  }
  const pruned = pruneFeishuPendingRegistrations(registrations);
  try {
    if (Object.keys(pruned).length === 0) {
      window.localStorage.removeItem(FEISHU_REGISTRATIONS_STORAGE_KEY);
      return;
    }
    window.localStorage.setItem(FEISHU_REGISTRATIONS_STORAGE_KEY, JSON.stringify(pruned));
  } catch {
    // Persistence is best-effort; the in-memory state still drives the current tab.
  }
}

export function shouldReturnToAgentOverviewAfterAgentMissing(
  activePane: { type?: string; id?: string | undefined } | null | undefined,
) {
  return activePane?.type === WorkspacePaneTypes.agent && Boolean(activePane.id?.trim());
}

export function agentSelectionAfterDelete(
  items: AgentLike[],
  deletedAgentID: string,
  managerAgentID = MANAGER_AGENT_ID,
): AgentLike | null {
  const deletedIndex = items.findIndex((item) => item.id === deletedAgentID);
  const ordinaryAgents = items.filter(
    (item) => item.id !== managerAgentID && !isManagerAgent(item) && !isNotificationBotAgent(item),
  );
  const nextOrdinaryAgent =
    items.slice(Math.max(0, deletedIndex + 1)).find((item) => ordinaryAgents.some((agent) => agent.id === item.id)) ??
    items
      .slice(0, Math.max(0, deletedIndex))
      .reverse()
      .find((item) => ordinaryAgents.some((agent) => agent.id === item.id));

  return nextOrdinaryAgent ?? items.find((item) => item.id === managerAgentID || isManagerAgent(item)) ?? null;
}

export function useAgentController({
  activeConversationId,
  activePane,
  activePathname,
  agents,
  agentsLoaded,
  agentsQuery,
  bootstrapConfig,
  data,
  hubTemplates,
  locale,
  managerProfile,
  modelProviders = null,
  modelProvidersLoaded = false,
  openCSGAuthGuard,
  onOpenCSGLogout,
  onAgentDeleted,
  onBrowseTemplates,
  onTemplatePublished,
  profileDetailAgentID = "",
  redirectToIncompleteManagerProfile = true,
  refreshHubTemplates,
  refreshWorkspaceAgents,
  refreshWorkspaceBootstrap,
  refreshWorkspaceBootstrapConfig,
  refreshWorkspaceManagerProfile,
  refreshWorkspaceModelProviders = noopRefreshWorkspaceModelProviders,
  rooms,
  navigatePane,
  selectAgent,
  selectComputer,
  selectConversation,
  selectHub,
  selectModelProvider = noopSelectModelProvider,
  setAgentsData,
  setBootstrapData,
  setManagerProfileData,
  setSelectedHubTemplateId,
  t,
}: UseAgentControllerArgs) {
  const { showNotice } = useGlobalNotice();
  const {
    authenticated: openCSGAuthenticated,
    handleAuthenticationError: handleOpenCSGAuthenticationError,
    requireAuthentication: requireOpenCSGAuthentication,
  } = openCSGAuthGuard;
  const errorMessage = useCallback(
    (error: unknown, fallback = "") => localizeAPIError(error, t, apiErrorMessage(error, fallback) || fallback),
    [t],
  );
  const queryClient = useQueryClient();
  const [cliproxyAuthBusy, setCLIProxyAuthBusy] = useState("");
  const [agentsError, setAgentsError] = useState("");
  const [showAgentModal, setShowAgentModal] = useState(false);
  const [agentInitializing, setAgentInitializing] = useState(false);
  const agentModalRequestRef = useRef(0);
  useEffect(
    () => () => {
      agentModalRequestRef.current += 1;
    },
    [],
  );
  const [agentModalMode, setAgentModalMode] = useState<AgentModalMode>("create");
  const [agentCreateBotKind, setAgentCreateBotKind] = useState(BOT_CREATE_KIND_WORKER);
  const [agentCreateMode, setAgentCreateMode] = useState<AgentCreateMode>("custom");
  const [editingAgent, setEditingAgent] = useState<AgentLike | null>(null);
  const [agentDraft, setAgentDraft] = useState<AgentDraft | null>(null);
  const agentCreationRef = useRef<(CreationDraftSession & { baseline: AgentDraft }) | null>(null);
  const [creationResources, setCreationResources] = useState(emptyAgentCreationResources);
  const [agentModalBootstrapConfig, setAgentModalBootstrapConfig] = useState<RuntimeBootstrapConfig | null>(null);
  const [agentBusy, setAgentBusy] = useState(false);
  const [agentError, setAgentError] = useState("");
  const [runtimeInstallBusy, setRuntimeInstallBusy] = useState(false);
  const [runtimeInstallError, setRuntimeInstallError] = useState("");
  const [runtimeInstallation, setRuntimeInstallation] = useState<AgentRuntimeInstallation | null>(null);
  const [agentBillingURL, setAgentBillingURL] = useState("");
  const [agentProgress, setAgentProgress] = useState<AgentCreateProgressState | null>(null);
  const [agentActionBusyByAgent, setAgentActionBusyByAgent] = useState<AgentActionBusyState>({});
  const agentActionBusyByAgentRef = useRef<AgentActionBusyState>({});
  const [messageActionBusy, setMessageActionBusy] = useState("");
  const [messageActionFeedback, setMessageActionFeedback] = useState<MessageActionFeedback>({
    key: "",
    message: "",
  });
  const [agentPageDraft, setAgentPageDraft] = useState<AgentDraft | null>(null);
  const [agentPageSavedDraft, setAgentPageSavedDraft] = useState<AgentDraft | null>(null);
  const [agentPageBusy, setAgentPageBusy] = useState(false);
  const [agentPagePublishBusy, setAgentPagePublishBusy] = useState(false);
  const pendingTemplatePublications = useRef(new Map<string, string>());
  const [agentPagePublishError, setAgentPagePublishError] = useState("");
  const [agentPageError, setAgentPageError] = useState("");
  const [modelSaveFailure, setModelSaveFailure] = useState<{
    agentID: string;
    requestKey: string;
    modelID: string;
    message: string;
  } | null>(null);
  const [agentPageBillingURL, setAgentPageBillingURL] = useState("");
  function setAgentPageSaveError(message: string, billingURL = ""): void {
    setAgentPageError(message);
    setModelSaveFailure(null);
    setAgentPageBillingURL(billingURL);
  }
  const [agentSkillAddBusy, setAgentSkillAddBusy] = useState(false);
  const [agentSkillAddError, setAgentSkillAddError] = useState("");
  const [agentSkillDeleteBusy, setAgentSkillDeleteBusy] = useState(false);
  const [agentSkillDeleteError, setAgentSkillDeleteError] = useState("");
  const [agentMCPAddBusy, setAgentMCPAddBusy] = useState(false);
  const [agentMCPAddError, setAgentMCPAddError] = useState("");
  const [agentMCPDeleteBusy, setAgentMCPDeleteBusy] = useState(false);
  const [agentMCPDeleteError, setAgentMCPDeleteError] = useState("");
  const [agentPageNotices, setAgentPageNotices] = useState<Record<string, AgentPageNoticeState>>(
    loadPersistentAgentCreationWarnings,
  );
  const agentPageNoticeTimersRef = useRef<Record<string, number>>({});
  const agentPageDraftLoadSeqRef = useRef(0);
  const agentPageDraftRequestRef = useRef(0);
  const handledBlockedNavigationRef = useRef(false);
  const [agentEditExitOpen, setAgentEditExitOpen] = useState(false);
  const agentEditExitDecision = useRef<((discard: boolean) => void) | null>(null);
  const agentEditExitFocus = useRef<HTMLElement | null>(null);
  const requestAgentEditExit = useCallback(() => {
    if (agentEditExitDecision.current) return Promise.resolve(false);

    agentEditExitFocus.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setAgentEditExitOpen(true);
    return new Promise<boolean>((resolve) => {
      agentEditExitDecision.current = resolve;
    });
  }, []);

  function finishAgentEditExit(discard: boolean) {
    const resolve = agentEditExitDecision.current;
    agentEditExitDecision.current = null;
    if (discard) agentEditExitFocus.current = null;
    setAgentEditExitOpen(false);
    resolve?.(discard);
  }

  function restoreAgentEditExitFocus(event: Event) {
    event.preventDefault();
    const target = agentEditExitFocus.current;
    agentEditExitFocus.current = null;
    if (target?.isConnected) target.focus({ preventScroll: true });
  }

  const [feishuPendingRegistrations, setFeishuPendingRegistrations] = useState<
    Record<string, FeishuPendingRegistration>
  >(() => loadFeishuPendingRegistrations());
  const feishuAutoFinalizeActiveRef = useRef<Set<string>>(new Set());
  const refreshAgentStateRef = useRef<(agentID: string) => Promise<AgentLike | null>>(async () => null);
  const teamAttempt = useRef<{ input: string; id: string; pending: boolean } | null>(null);
  const [teamActionBusy, setTeamActionBusy] = useState(false);
  const [teamActionError, setTeamActionError] = useState("");
  const [showCreateTeamModal, setShowCreateTeamModal] = useState(false);
  const [editingTeam, setEditingTeam] = useState<WorkspaceTeam | null>(null);
  const [createTeamTitle, setCreateTeamTitle] = useState("");
  const [createTeamDescription, setCreateTeamDescription] = useState("");
  const [createTeamMemberIDs, setCreateTeamMemberIDs] = useState<string[]>([]);
  const teamCreationRef = useRef<(CreationDraftSession & { defaultMemberID: string }) | null>(null);
  const claimAgentAction = useCallback((agentID: string, busyKey: string, visible = true): boolean => {
    const normalizedAgentID = String(agentID || "").trim();
    const normalizedBusyKey = String(busyKey || "").trim();
    if (!normalizedAgentID || !normalizedBusyKey || agentActionBusyByAgentRef.current[normalizedAgentID]) {
      return false;
    }
    const next = {
      ...agentActionBusyByAgentRef.current,
      [normalizedAgentID]: { busyKey: normalizedBusyKey, visible },
    };
    agentActionBusyByAgentRef.current = next;
    setAgentActionBusyByAgent(next);
    return true;
  }, []);
  const releaseAgentAction = useCallback((agentID: string, busyKey: string): void => {
    const normalizedAgentID = String(agentID || "").trim();
    if (!normalizedAgentID || agentActionBusyByAgentRef.current[normalizedAgentID]?.busyKey !== busyKey) {
      return;
    }
    const next = { ...agentActionBusyByAgentRef.current };
    delete next[normalizedAgentID];
    agentActionBusyByAgentRef.current = next;
    setAgentActionBusyByAgent(next);
  }, []);
  const isAgentActionBusy = useCallback(
    (agentID: string | null | undefined): boolean =>
      Boolean(agentActionBusyByAgentRef.current[String(agentID || "").trim()]),
    [],
  );
  const agentActionBusyKeys = useMemo(
    () =>
      Object.values(agentActionBusyByAgent)
        .filter((entry) => entry.visible)
        .map((entry) => entry.busyKey),
    [agentActionBusyByAgent],
  );
  const [dirtyDescriptionAgentID, setDirtyDescriptionAgentID] = useState("");
  const onDescriptionDirtyChange = useCallback((agentID: string, dirty: boolean) => {
    setDirtyDescriptionAgentID((current) => (dirty ? agentID : current === agentID ? "" : current));
  }, []);
  const agentPageHasUnsavedChanges = Boolean(
    agentPageDraft && agentPageSavedDraft && JSON.stringify(agentPageDraft) !== JSON.stringify(agentPageSavedDraft),
  );
  const workspaceNavigationBlocker = useBlocker(({ currentLocation, nextLocation }) => {
    const pathnameChanged = currentLocation.pathname !== nextLocation.pathname;
    if (pathnameChanged && (agentPageHasUnsavedChanges || dirtyDescriptionAgentID)) return true;
    if (!agentCreationRef.current && !teamCreationRef.current) return false;
    if (pathnameChanged) return true;
    const currentSearch = new URLSearchParams(currentLocation.search);
    const nextSearch = new URLSearchParams(nextLocation.search);
    return ["tab", "template"].some((key) => currentSearch.get(key) !== nextSearch.get(key));
  });
  const managerCodexRuntimeUnavailable = bootstrapConfig?.manager_runtime?.installed === false;
  const managerAgentRuntimeUnavailable = isAgentRuntimeUnavailable(managerProfile);
  const managerRuntimeUnavailable = managerCodexRuntimeUnavailable || managerAgentRuntimeUnavailable;
  const managerRuntimeMessageCode = String(bootstrapConfig?.manager_runtime?.message_code || "").trim();
  const localizedManagerRuntimeMessage = managerRuntimeMessageCode ? t(`errors.${managerRuntimeMessageCode}`) : "";
  const managerRuntimeMessage = String(bootstrapConfig?.manager_runtime?.message || "").trim();
  const translatedLegacyManagerRuntimeMessage =
    managerRuntimeMessage === "Bundled Codex CLI is unavailable" ? t("errors.bundled_codex_unavailable") : "";
  const managerRuntimeWarning = managerRuntimeUnavailable
    ? managerCodexRuntimeUnavailable
      ? String(
          (managerRuntimeMessageCode && localizedManagerRuntimeMessage !== `errors.${managerRuntimeMessageCode}`
            ? localizedManagerRuntimeMessage
            : "") ||
            translatedLegacyManagerRuntimeMessage ||
            managerRuntimeMessage ||
            bootstrapConfig?.manager_runtime?.install_guidance ||
            t("managerCodexMissingWarning"),
        )
      : agentRecoveryMessage(managerProfile, t) ||
        t("runtimeSandboxUnavailable", {
          reason: agentOfflineReasonLabel(agentRuntimeState(managerProfile), t),
        })
    : "";
  const managerProfileIncomplete = managerProfile && managerProfile.profile_complete === false;
  const usersById = useMemo(() => {
    const result = new Map<string, IMUser>();
    data?.users.forEach((user) => result.set(user.id, user));
    return result;
  }, [data?.users]);
  const agentItems = useMemo(
    () =>
      agents.map((item) => ({
        ...item,
        avatar: resolveAgentAvatarSource(item, usersById),
      })),
    [agents, usersById],
  );

  async function saveLinkedAgentUserAvatar(
    item: AgentLike | null | undefined,
    avatar: string | null | undefined,
  ): Promise<void> {
    const userID = resolveAgentAvatarUserID(item, usersById);
    const nextAvatar = String(avatar || "").trim();
    if (!userID || !nextAvatar) {
      return;
    }
    const existing = usersById.get(userID);
    if (String(existing?.avatar || "").trim() === nextAvatar) {
      return;
    }
    const updated = await patchCsgclawUserRequest(userID, { avatar: nextAvatar });
    setBootstrapData((current) => {
      const currentUser = current?.users.find((candidate) => candidate.id === updated.id) ?? existing ?? null;
      return upsertUserInData(current, {
        ...(currentUser ?? { id: updated.id || userID, name: updated.name || item?.name || userID }),
        ...updated,
        avatar: String(updated.avatar || nextAvatar).trim() || nextAvatar,
        participants: updated.participants ?? currentUser?.participants,
      });
    });
  }

  const managerAgent = agentItems.find((item) => item.role === MANAGER_AGENT_ROLE || item.id === MANAGER_AGENT_ID);
  const syncManagerProfileFromAgent = useCallback(
    (item: AgentLike | null | undefined) => {
      if (!isManagerAgent(item)) {
        return;
      }
      const profile = agentProfileConfig(item);
      if (!profile) {
        return;
      }
      setManagerProfileData((current) => ({
        ...(current ?? {}),
        ...profile,
      }));
    },
    [setManagerProfileData],
  );
  const { workerAgentItems, notificationAgentItems } = partitionWorkspaceAgentItems(agentItems, MANAGER_AGENT_ID);
  const createTeamCandidates = useMemo(
    () => [...workerAgentItems, ...notificationAgentItems].filter((item) => Boolean(item?.id)),
    [notificationAgentItems, workerAgentItems],
  );
  const createTeamCandidateIDs = useMemo(
    () => createTeamCandidates.map((item) => String(item.id)),
    [createTeamCandidates],
  );
  const managerTeamMemberID = matchingTeamCandidateID(managerAgent?.id || MANAGER_AGENT_ID, createTeamCandidateIDs);
  const lockedTeamMemberID = matchingTeamCandidateID(
    editingTeam?.lead_agent_id || managerTeamMemberID,
    createTeamCandidateIDs,
  );
  const runningAgentCount = agentItems.filter(isAgentRunning).length;
  const notifierWebhookPublicOrigin = useMemo(() => resolvedNotifierWebhookOrigin(bootstrapConfig), [bootstrapConfig]);
  const createParticipantAvatarSources = useMemo(
    () => [...agentItems, ...(data?.users ?? [])],
    [agentItems, data?.users],
  );
  const selectedAgentForPage = useMemo(() => {
    const selectedAgentID =
      activePane.type === WorkspacePaneTypes.agent ? String(activePane.id || "").trim() : profileDetailAgentID.trim();
    if (!selectedAgentID) {
      return null;
    }
    return agentItems.find((item) => item.id === selectedAgentID) ?? null;
  }, [agentItems, activePane.id, activePane.type, profileDetailAgentID]);
  const relayPublication = useRelayPublication(String(selectedAgentForPage?.id || ""), onOpenCSGLogout);
  const selectedAgentForPageDraftSignature = useMemo(() => {
    if (!selectedAgentForPage) {
      return "";
    }
    const profile = agentProfileConfig(selectedAgentForPage);
    const modelProviderID = selectedAgentForPage.model_provider_id || profile?.model_provider_id || "";
    const modelID = selectedAgentForPage.model_id || profile?.model_id || "";
    return JSON.stringify({
      id: selectedAgentForPage.id || "",
      name: selectedAgentForPage.name || "",
      description: selectedAgentForPage.description || "",
      instructions: selectedAgentForPage.instructions || "",
      profile: modelProviderID
        ? profileSelectorFromDraft({ model_provider_id: modelProviderID, model_id: modelID })
        : "",
      profile_complete: selectedAgentForPage.profile_complete ?? profile?.profile_complete ?? null,
      provider: selectedAgentForPage.provider || profile?.provider || "",
      model_provider_id: modelProviderID,
      model_id: modelID,
      auto_profile: profile?.auto_profile || "",
      reasoning_effort: selectedAgentForPage.reasoning_effort || profile?.reasoning_effort || "",
      enable_fast_mode: selectedAgentForPage.enable_fast_mode ?? profile?.enable_fast_mode ?? false,
    });
  }, [selectedAgentForPage]);
  const selectedAgentForPageRef = useRef(selectedAgentForPage);
  selectedAgentForPageRef.current = selectedAgentForPage;
  const selectedFeishuPendingRegistration = useMemo(() => {
    const agentID = String(selectedAgentForPage?.id || "").trim();
    if (!agentID) {
      return null;
    }
    return normalizeFeishuPendingRegistration(feishuPendingRegistrations[agentID], agentID);
  }, [feishuPendingRegistrations, selectedAgentForPage?.id]);
  const agentDetailAgentID = selectedAgentForPage?.id || "";
  const resourceEnablement = useAgentResourceEnablement(agentDetailAgentID, t, async (id) => {
    if (!(await refreshAgentStateRef.current(id))) throw new Error(t("agentResourceRefreshFailed"));
    const view = await fetchAgentMCPServers(id);
    if (selectedAgentForPageRef.current?.id !== id) return;
    setAgentPageDraft((current) =>
      current ? { ...current, mcpServers: cloneMCPServersForDraft(view.servers) } : current,
    );
    setAgentPageSavedDraft((current) =>
      current ? { ...current, mcpServers: cloneMCPServersForDraft(view.servers) } : current,
    );
  });
  const resourceLists = useAgentResourceLists(agentDetailAgentID);
  const agentSkillsError = resourceLists.skills.query.error
    ? errorMessage(resourceLists.skills.query.error, t("agentSkillsLoadFailed"))
    : "";
  const [agentMCPSourceStatuses, setAgentMCPSourceStatuses] = useState<Record<string, MCPServerSourceStatus>>({});
  const [agentMCPSourceBusyNames, setAgentMCPSourceBusyNames] = useState<ReadonlySet<string>>(new Set());
  const [agentMCPSourceSyncBusyName, setAgentMCPSourceSyncBusyName] = useState("");
  const managedAgentMCPServerNames = useMemo(
    () => resourceLists.knowledge.items.map((server) => server.name),
    [resourceLists.knowledge.items],
  );

  useEffect(() => {
    let cancelled = false;
    const names = managedAgentMCPServerNames;
    setAgentMCPSourceStatuses((current) =>
      Object.fromEntries(Object.entries(current).filter(([name]) => names.includes(name))),
    );
    if (!agentDetailAgentID || !names.length || !openCSGAuthenticated) {
      setAgentMCPSourceBusyNames(new Set());
      return () => {
        cancelled = true;
      };
    }
    setAgentMCPSourceBusyNames(new Set(names));
    void Promise.all(
      names.map(async (name) => {
        try {
          const status = await fetchAgentMCPServerSourceStatus(agentDetailAgentID, name);
          return { name, status };
        } catch (error) {
          void handleOpenCSGAuthenticationError(error, { openDialog: false });
          return null;
        }
      }),
    ).then((results) => {
      if (cancelled) {
        return;
      }
      setAgentMCPSourceStatuses(
        Object.fromEntries(results.filter((result) => result !== null).map((result) => [result.name, result.status])),
      );
      setAgentMCPSourceBusyNames(new Set());
    });
    return () => {
      cancelled = true;
    };
  }, [agentDetailAgentID, handleOpenCSGAuthenticationError, managedAgentMCPServerNames, openCSGAuthenticated]);

  const updateAgentMCPServerSource = useCallback(
    async (server: MCPServer | string) => {
      const name = typeof server === "string" ? server.trim() : String(server?.name || "").trim();
      if (!agentDetailAgentID || !name || !requireOpenCSGAuthentication()) {
        return false;
      }
      setAgentMCPSourceSyncBusyName(name);
      setAgentMCPAddError("");
      try {
        const result = await syncAgentMCPServerSource(agentDetailAgentID, name);
        queryClient.setQueryData(workspaceQueryKeys.agentMCPServers(agentDetailAgentID), result.agent);
        await queryClient.invalidateQueries({
          queryKey: [...workspaceQueryKeys.agentMCPServers(agentDetailAgentID), "page"],
        });
        setAgentMCPSourceStatuses((current) => ({ ...current, [name]: result.source }));
        return true;
      } catch (error) {
        if (!(await handleOpenCSGAuthenticationError(error))) {
          setAgentMCPAddError(errorMessage(error, t("resourcesMCPSourceSyncFailed")));
        }
        return false;
      } finally {
        setAgentMCPSourceSyncBusyName("");
      }
    },
    [agentDetailAgentID, errorMessage, handleOpenCSGAuthenticationError, queryClient, requireOpenCSGAuthentication, t],
  );

  const activeConversation = useMemo(
    () => data?.rooms.find((item) => item.id === activeConversationId) ?? null,
    [data, activeConversationId],
  );

  const agentsDisplayError =
    agentsError || (agentsQuery.isError ? errorMessage(agentsQuery.error, t("agentActionFailed")) : "");
  const teamsQuery = useQuery({
    queryKey: workspaceQueryKeys.teams(),
    queryFn: fetchTeams,
  });

  const codexModelProviderAvailable = bootstrapConfig?.manager_runtime?.installed !== false;
  const agentModelProviders = useMemo(
    () =>
      modelProviderCatalogForAgentAvailability(modelProviders, {
        codexAvailable: codexModelProviderAvailable,
      }),
    [codexModelProviderAvailable, modelProviders],
  );
  const agentModelOptions = useMemo(() => modelProviderOptionsFromCatalog(agentModelProviders), [agentModelProviders]);
  const {
    models: agentPageDiscoveredModels,
    modelsLoaded: agentPageModelsLoaded,
    providerConfirmedConnected: agentPageProviderConfirmedConnected,
    modelBusy: agentPageModelProbeBusy,
    modelError: agentPageModelError,
    retryModels: retryAgentPageModels,
  } = useProfileModelOptions({
    catalog: agentModelProviders,
    draft: agentPageDraft,
    enabled: Boolean(selectedAgentForPage),
    onDraftChange: setAgentPageDraft,
  });
  const agentPageProviderID = agentPageDraft?.model_provider_id || "";
  const agentPageModelDirectory = agentPageModelsLoaded ? agentPageDiscoveredModels : undefined;
  const agentPageModelProviders = useMemo(
    () =>
      modelProviderCatalogWithModels(agentModelProviders, agentPageProviderID, agentPageModelDirectory, {
        confirmedConnected: agentPageProviderConfirmedConnected,
      }),
    [agentModelProviders, agentPageProviderID, agentPageModelDirectory, agentPageProviderConfirmedConnected],
  );
  useEffect(() => {
    if (!agentPageProviderID || agentPageModelDirectory === undefined || agentPageModelProbeBusy) return;
    queryClient.setQueryData<ModelProviderCatalog>(workspaceQueryKeys.modelProviders(), (catalog) =>
      catalog
        ? (modelProviderCatalogWithModels(catalog, agentPageProviderID, agentPageModelDirectory, {
            confirmedConnected: agentPageProviderConfirmedConnected,
          }) ?? catalog)
        : catalog,
    );
  }, [
    agentPageProviderID,
    agentPageModelDirectory,
    agentPageModelProbeBusy,
    agentPageProviderConfirmedConnected,
    queryClient,
  ]);
  const agentPageModelOptions = useMemo(
    () => modelProviderOptionsFromCatalog(agentPageModelProviders),
    [agentPageModelProviders],
  );
  useEffect(() => {
    if (agentPageModelError && modelProviderConfigUsesOpenCSG(agentPageDraft)) {
      void handleOpenCSGAuthenticationError(agentPageModelError, { openDialog: false });
    }
  }, [agentPageDraft, agentPageModelError, handleOpenCSGAuthenticationError]);
  const agentModelBusy = Boolean(showAgentModal && (agentInitializing || !modelProvidersLoaded));
  const agentPageModelBusy = Boolean(selectedAgentForPage && (!modelProvidersLoaded || agentPageModelProbeBusy));
  const resetAgentModels = useCallback(() => {
    void refreshWorkspaceModelProviders();
  }, [refreshWorkspaceModelProviders]);
  const resetAgentPageModels = useCallback(() => {
    void refreshWorkspaceModelProviders();
  }, [refreshWorkspaceModelProviders]);
  const fetchAgentWithProfile = useCallback(async (item: AgentLike | null | undefined): Promise<AgentWithProfile> => {
    const id = String(item?.id ?? "").trim();
    if (!id) {
      return { agent: item || {}, profile: item?.agent_profile };
    }
    let agent: AgentLike = item || {};
    const [fetchedAgent, fetchedProfile] = await Promise.all([
      Promise.resolve(fetchAgent(id)).catch(() => null),
      Promise.resolve(fetchAgentProfile(id)).catch(() => null),
    ]);
    if (fetchedAgent && String(fetchedAgent.id ?? "").trim() === id) {
      agent = { ...agent, ...fetchedAgent };
    }
    const profile = fetchedProfile ?? agent?.agent_profile;
    return { agent, profile };
  }, []);
  const agentDraftFromItem = useCallback(
    async (item: AgentLike): Promise<AgentPageDraftData> => {
      if (isNotificationBotAgent(item)) {
        return { agent: item, draft: ensureNotifierPullSubscriptionDraft(agentToDraft(item)) };
      }
      const [{ agent, profile }, mcpServersView] = await Promise.all([
        fetchAgentWithProfile(item),
        fetchAgentMCPServers(String(item.id || "").trim()),
      ]);
      const base = agentToDraft({ ...agent, agent_profile: profile });
      const runtimeKind = normalizeRuntimeKind(agent?.runtime_kind || item?.runtime_kind || base.runtime_kind);
      return {
        agent,
        draft: ensureNotifierPullSubscriptionDraft({
          ...base,
          mcpServers: cloneMCPServersForDraft(mcpServersView.servers),
          runtime_kind: runtimeKind || base.runtime_kind,
          bot_type: BOT_TYPE_NORMAL,
        }),
      };
    },
    [fetchAgentWithProfile],
  );
  const loadAgentPageDraft = useCallback(
    async (item: AgentLike | null | undefined, loadSeq: number): Promise<void> => {
      if (!item?.id) {
        return;
      }
      const requestID = agentPageDraftRequestRef.current + 1;
      agentPageDraftRequestRef.current = requestID;
      setAgentPageSaveError("");
      resetAgentPageModels();
      const fallbackDraft = ensureNotifierPullSubscriptionDraft(agentToDraft(item));
      setAgentPageDraft(fallbackDraft);
      setAgentPageSavedDraft(fallbackDraft);
      try {
        const { agent, draft } = await agentDraftFromItem(item);
        if (agentPageDraftLoadSeqRef.current !== loadSeq || agentPageDraftRequestRef.current !== requestID) {
          return;
        }
        // The detail endpoint performs the bounded readiness probe. Publish
        // that result to the shared roster cache as well, so the page and
        // agent list render the same transient runtime observation.
        setAgentsData((current) => mergeAgentIntoList(current, agent));
        setAgentPageDraft(draft);
        setAgentPageSavedDraft(draft);
      } catch (err) {
        if (agentPageDraftLoadSeqRef.current !== loadSeq || agentPageDraftRequestRef.current !== requestID) {
          return;
        }
        setAgentPageSaveError(errorMessage(err, t("agentActionFailed")));
      }
    },
    [agentDraftFromItem, errorMessage, resetAgentPageModels, setAgentsData, t],
  );
  const { cliproxyAuthStatuses, setCLIProxyAuthStatus } = useCLIProxyAuthStatuses(
    [
      managerProfile?.provider,
      isNotifierRuntimeDraft(agentDraft) ? "" : agentDraft?.provider,
      isNotifierRuntimeDraft(agentPageDraft) ? "" : agentPageDraft?.provider,
    ],
    t,
  );

  const progressBusy = agentBusy;

  const clearAgentPageNotice = useCallback((ownerAgentID?: string | null) => {
    const noticeKey =
      ownerAgentID === null
        ? GLOBAL_AGENT_PAGE_NOTICE_KEY
        : String(ownerAgentID || selectedAgentForPageRef.current?.id || GLOBAL_AGENT_PAGE_NOTICE_KEY).trim();
    const timer = agentPageNoticeTimersRef.current[noticeKey];
    if (timer !== undefined) {
      window.clearTimeout(timer);
      delete agentPageNoticeTimersRef.current[noticeKey];
    }
    setAgentPageNotices((current) => {
      if (!(noticeKey in current)) {
        return current;
      }
      const next = { ...current };
      delete next[noticeKey];
      const persisted = loadPersistentAgentCreationWarnings();
      if (noticeKey in persisted) {
        delete persisted[noticeKey];
        savePersistentAgentCreationWarnings(persisted);
      }
      return next;
    });
  }, []);

  const showAgentPageNotice = useCallback(
    (
      message: string,
      tone: AgentPageNoticeTone = "warning",
      durationMs = 5000,
      ownerAgentID?: string | null,
      persist = false,
    ) => {
      const noticeKey =
        ownerAgentID === null
          ? GLOBAL_AGENT_PAGE_NOTICE_KEY
          : String(ownerAgentID || selectedAgentForPageRef.current?.id || GLOBAL_AGENT_PAGE_NOTICE_KEY).trim();
      const timer = agentPageNoticeTimersRef.current[noticeKey];
      if (timer !== undefined) {
        window.clearTimeout(timer);
        delete agentPageNoticeTimersRef.current[noticeKey];
      }
      setAgentPageNotices((current) => ({ ...current, [noticeKey]: { message, tone } }));
      if (persist) {
        const persisted = loadPersistentAgentCreationWarnings();
        persisted[noticeKey] = { message, tone };
        savePersistentAgentCreationWarnings(persisted);
      }
      if (durationMs <= 0) {
        return;
      }
      agentPageNoticeTimersRef.current[noticeKey] = window.setTimeout(() => {
        setAgentPageNotices((current) => {
          if (!(noticeKey in current)) {
            return current;
          }
          const next = { ...current };
          delete next[noticeKey];
          return next;
        });
        delete agentPageNoticeTimersRef.current[noticeKey];
      }, durationMs);
    },
    [],
  );

  useEffect(
    () => () => {
      Object.values(agentPageNoticeTimersRef.current).forEach((timer) => window.clearTimeout(timer));
      agentPageNoticeTimersRef.current = {};
    },
    [],
  );

  function agentOperationUsesPageError(item: AgentLike | null | undefined): boolean {
    return Boolean(item?.id && selectedAgentForPageRef.current?.id === item.id);
  }

  function clearAgentOperationError(item: AgentLike | null | undefined): void {
    if (agentOperationUsesPageError(item)) {
      setAgentPageSaveError("");
      return;
    }
    setAgentsError("");
  }

  function setAgentOperationError(item: AgentLike | null | undefined, message: string, billingURL = ""): void {
    if (agentOperationUsesPageError(item)) {
      setAgentPageSaveError(message, billingURL);
      return;
    }
    setAgentsError(message);
  }

  useEffect(() => {
    if (!progressBusy || !agentProgress?.steps?.length) {
      return undefined;
    }
    const timer = window.setInterval(() => {
      setAgentProgress((current) => advanceAgentProgress(current));
    }, 1200);
    return () => window.clearInterval(timer);
  }, [progressBusy, agentProgress?.startedAt, agentProgress?.steps?.length]);

  useEffect(() => {
    if (
      !showAgentModal ||
      agentInitializing ||
      agentModalMode !== "create" ||
      agentCreateBotKind !== BOT_CREATE_KIND_WORKER ||
      !hasUnavailableSandboxRuntimeChoice(agentModalBootstrapConfig || bootstrapConfig)
    ) {
      return undefined;
    }
    const timer = window.setInterval(() => {
      void refreshWorkspaceBootstrapConfig().then((config) => {
        if (config) {
          setAgentModalBootstrapConfig(config);
        }
      });
    }, SANDBOX_RUNTIME_REFRESH_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [
    agentCreateBotKind,
    agentInitializing,
    agentModalMode,
    agentModalBootstrapConfig,
    bootstrapConfig,
    refreshWorkspaceBootstrapConfig,
    showAgentModal,
  ]);

  useEffect(() => {
    if (!managerProfileIncomplete) {
      clearAgentPageNotice(null);
      return;
    }
  }, [clearAgentPageNotice, managerProfileIncomplete]);

  useEffect(() => {
    if (!redirectToIncompleteManagerProfile || !managerProfileIncomplete) {
      return;
    }
    if (activePane.type === WorkspacePaneTypes.agent && activePane.id === MANAGER_AGENT_ID) {
      return;
    }
    showAgentPageNotice(t("profileIncompleteRedirectNotice"), "warning", 5000, null);
    selectAgent({ id: MANAGER_AGENT_ID }, { replace: true });
  }, [
    activePane.id,
    activePane.type,
    managerProfileIncomplete,
    redirectToIncompleteManagerProfile,
    selectAgent,
    showAgentPageNotice,
    t,
  ]);

  useEffect(() => {
    if (!activePane || activePane.type !== WorkspacePaneTypes.agent) {
      return;
    }
    if (!agentsLoaded) {
      return;
    }
    if (shouldReturnToAgentOverviewAfterAgentMissing(activePane) && !agents.some((item) => item.id === activePane.id)) {
      selectComputer({ replace: true });
    }
  }, [agents, agentsLoaded, activePane, selectComputer]);

  function leaveCreationForNavigation() {
    if ((agentCreationRef.current && agentBusy) || (teamCreationRef.current && teamActionBusy)) return false;
    const agentSave = saveAgentCreationDraft();
    const saved = agentSave === true ? saveTeamCreationDraft() : agentSave;
    if (saved !== true) {
      const message = t(saved);
      if (agentCreationRef.current) setAgentError(message);
      if (teamCreationRef.current) setTeamActionError(message);
      return false;
    }
    if (agentCreationRef.current) closeAgentModal();
    if (teamCreationRef.current) closeCreateTeamModal();
    return true;
  }

  const completeBlockedNavigation = useEffectEvent((confirmed: boolean, leavingAgentPage: boolean) => {
    const blocker = workspaceNavigationBlocker;
    if (blocker.state !== "blocked") return;
    if (!confirmed || !leaveCreationForNavigation()) {
      blocker.reset();
      return;
    }
    if (leavingAgentPage) {
      setAgentPageDraft(agentPageSavedDraft);
      setDirtyDescriptionAgentID("");
      setAgentPageSaveError("");
    }
    blocker.proceed();
  });

  const handleBlockedNavigation = useEffectEvent(async () => {
    if (workspaceNavigationBlocker.state !== "blocked") return;
    const leavingAgentPage =
      (agentPageHasUnsavedChanges || Boolean(dirtyDescriptionAgentID)) &&
      workspaceNavigationBlocker.location?.pathname !== activePathname;
    const confirmed = !leavingAgentPage || (await requestAgentEditExit());
    completeBlockedNavigation(confirmed, leavingAgentPage);
  });

  useEffect(() => {
    if (workspaceNavigationBlocker.state !== "blocked") {
      handledBlockedNavigationRef.current = false;
      return;
    }
    if (handledBlockedNavigationRef.current) return;

    handledBlockedNavigationRef.current = true;
    void handleBlockedNavigation();
  }, [workspaceNavigationBlocker]);

  const saveCreationOnPageHide = useEffectEvent(() => {
    if (!agentBusy) saveAgentCreationDraft();
    if (!teamActionBusy) saveTeamCreationDraft();
  });

  useEffect(() => {
    const onPageHide = () => saveCreationOnPageHide();
    window.addEventListener("pagehide", onPageHide);
    return () => window.removeEventListener("pagehide", onPageHide);
  }, []);

  const saveCreationDraftsBeforeUnload = useEffectEvent(() => {
    const agentSave = agentBusy ? true : saveAgentCreationDraft();
    const teamSave = teamActionBusy ? true : saveTeamCreationDraft();
    if (agentSave !== true) setAgentError(t(agentSave));
    if (teamSave !== true) setTeamActionError(t(teamSave));
    return agentSave === true && teamSave === true;
  });

  const creationFormOpen = (showAgentModal && agentModalMode === "create") || (showCreateTeamModal && !editingTeam);
  const agentPageNeedsUnloadWarning = agentPageHasUnsavedChanges || Boolean(dirtyDescriptionAgentID);

  useEffect(() => {
    if (!creationFormOpen && !agentPageNeedsUnloadWarning) return;
    function handleBeforeUnload(event: BeforeUnloadEvent) {
      const creationDraftsSaved = !creationFormOpen || saveCreationDraftsBeforeUnload();
      if (creationDraftsSaved && !agentPageNeedsUnloadWarning) return;
      event.preventDefault();
      event.returnValue = "";
    }
    window.addEventListener("beforeunload", handleBeforeUnload);
    return () => window.removeEventListener("beforeunload", handleBeforeUnload);
  }, [creationFormOpen, agentPageNeedsUnloadWarning]);

  useEffect(() => {
    setAgentSkillAddError("");
    setAgentSkillDeleteError("");
    setAgentMCPAddError("");
    setAgentMCPDeleteError("");
  }, [agentDetailAgentID]);

  useEffect(() => {
    const selectedAgent = selectedAgentForPageRef.current;
    if (!selectedAgent) {
      agentPageDraftLoadSeqRef.current += 1;
      setAgentPageDraft(null);
      setAgentPageSavedDraft(null);
      setAgentPageSaveError("");
      setAgentPagePublishBusy(false);
      return;
    }
    if (agentPageHasUnsavedChanges) {
      setAgentPageSaveError("");
      return;
    }
    const loadSeq = agentPageDraftLoadSeqRef.current + 1;
    agentPageDraftLoadSeqRef.current = loadSeq;
    const draft = ensureNotifierPullSubscriptionDraft(agentToDraft(selectedAgent));
    setAgentPageDraft(draft);
    setAgentPageSavedDraft(draft);
    void loadAgentPageDraft(selectedAgent, loadSeq);
  }, [agentPageHasUnsavedChanges, loadAgentPageDraft, selectedAgentForPage?.id, selectedAgentForPageDraftSignature]);

  async function refreshManagerProfile(): Promise<void> {
    await refreshWorkspaceManagerProfile();
  }

  async function loginCLIProxyProvider(provider: string | null | undefined): Promise<void> {
    const normalized = normalizeAuthProviderName(provider);
    if (!providerNeedsAuth(normalized) || cliproxyAuthBusy) {
      return;
    }
    setCLIProxyAuthBusy(normalized);
    setCLIProxyAuthStatus(normalized, {
      ...(cliproxyAuthStatuses[normalized] || {}),
      provider: normalized,
      message: t("authConnecting"),
    });
    try {
      const status = await loginCLIProxyProviderRequest(normalized);
      setCLIProxyAuthStatus(normalized, status);
    } catch (err) {
      setCLIProxyAuthStatus(normalized, {
        provider: normalized,
        authenticated: false,
        login_required: true,
        message: errorMessage(err, t("authMissing")),
      });
    } finally {
      setCLIProxyAuthBusy("");
    }
  }

  async function requestManagerRebuild(): Promise<void> {
    if (managerRuntimeUnavailable) {
      throw new Error(managerRuntimeWarning || t("managerCodexMissingWarning"));
    }
    const rebuiltAgent = await createManagerAgentRequest();
    await refreshAgentsWithUpdatedAgent(rebuiltAgent);
    const runningAgent = await syncAgentStateUntilRunning(MANAGER_AGENT_ID);
    if (!isAgentRunning(runningAgent)) {
      throw new Error(t("managerRecreateNotRunning"));
    }
    await refreshManagerProfile();
    await refreshWorkspaceBootstrapConfig();
  }

  async function rebuildManagerFromBrowser(): Promise<{
    authenticationRequired?: boolean;
    billingURL: string;
    message: string;
  } | null> {
    try {
      await requestManagerRebuild();
      return null;
    } catch (err) {
      if (modelProviderConfigUsesOpenCSG(managerProfile) && (await handleOpenCSGAuthenticationError(err))) {
        return { authenticationRequired: true, billingURL: "", message: "" };
      }
      return {
        billingURL: apiErrorBillingURL(err),
        message: errorMessage(err, t("agentActionFailed")),
      };
    }
  }

  async function handleMessageAction(action: MessageAction | null | undefined, message?: MessageLike | null) {
    if (!action) {
      return;
    }
    if (action.id === ACTION_CONFIRM_COMPUTER_USE || action.id === ACTION_DENY_COMPUTER_USE) {
      await respondToComputerUseCard(action.id, message);
      return;
    }
    if (action.id !== ACTION_REBUILD_MANAGER) {
      return;
    }
    if (modelProviderConfigUsesOpenCSG(managerProfile) && !requireOpenCSGAuthentication()) {
      return;
    }
    const managerActionAgentID = String(managerAgent?.id || MANAGER_AGENT_ID).trim();
    const busyKey = `${managerActionAgentID}:recreate`;
    if (messageActionBusy || isAgentActionBusy(managerActionAgentID)) {
      return;
    }
    if (!claimAgentAction(managerActionAgentID, busyKey)) {
      return;
    }
    const key = `${message?.id || "message"}:${action.id}`;
    setMessageActionBusy(key);
    setMessageActionFeedback({ key, message: t("managerRecreateInProgress"), tone: "info" });
    try {
      const rebuildError = await rebuildManagerFromBrowser();
      if (rebuildError?.authenticationRequired) {
        setMessageActionFeedback({});
      } else if (rebuildError) {
        setMessageActionFeedback({ key, message: rebuildError.message, tone: "error" });
      } else {
        setMessageActionFeedback({ key, message: t("managerRecreateSucceeded"), tone: "success" });
      }
    } finally {
      releaseAgentAction(managerActionAgentID, busyKey);
      setMessageActionBusy("");
    }
  }

  async function respondToComputerUseCard(actionID: string, message?: MessageLike | null) {
    const declining = actionID === ACTION_DENY_COMPUTER_USE;
    const key = `${message?.id || "message"}:${actionID}`;
    const { requestID, roomID } = desktopApproval(message?.metadata);
    if (!roomID) {
      setMessageActionFeedback({ key, message: t("computerUse.shareCardMissingRoom"), tone: "error" });
      return;
    }
    if (!requestID) {
      setMessageActionFeedback({ key, message: t("computerUse.shareCardMissingRequest"), tone: "error" });
      return;
    }
    if (messageActionBusy) {
      return;
    }
    setMessageActionBusy(key);
    setMessageActionFeedback({
      key,
      message: t(declining ? "computerUse.shareCardDeclining" : "computerUse.shareCardInProgress"),
      tone: "info",
    });
    try {
      await desktopCommand(roomID, {
        action: declining ? "deny" : "share",
        approval_id: requestID,
      });
      if (!declining) void queryClient.invalidateQueries({ queryKey: ["computer-use-available", roomID] });
      setMessageActionFeedback({
        key,
        message: t(declining ? "computerUse.shareCardDeclined" : "computerUse.shareCardApproved"),
        tone: "success",
      });
    } catch (err) {
      const code = apiErrorCode(err);
      const message = [
        "desktop_screen_permission",
        "desktop_input_permission",
        "desktop_display_unavailable",
        "desktop_dependency_missing",
      ].includes(code)
        ? t(`computerUse.${code}`)
        : errorMessage(err, t("computerUse.shareCardFailed"));
      setMessageActionFeedback({
        key,
        message,
        tone: "error",
        desktopPermission:
          code === "desktop_screen_permission" || code === "desktop_input_permission"
            ? { room: roomID, code }
            : undefined,
      });
    } finally {
      setMessageActionBusy("");
    }
  }

  async function refreshAgents(options: FetchAgentsOptions = {}) {
    try {
      await refreshWorkspaceAgents(options);
      setAgentsError("");
    } catch (err) {
      if (!options.silent) {
        setAgentsError(errorMessage(err, t("agentActionFailed")));
      }
    }
  }

  async function fetchLatestActionAgent(updatedAgent: AgentLike | null | undefined): Promise<AgentLike | null> {
    const id = String(updatedAgent?.id ?? "").trim();
    if (!id) {
      return updatedAgent ?? null;
    }
    try {
      const fetched = await fetchAgent(id, { cacheBust: true });
      return mergeAgentIntoList(updatedAgent ? [updatedAgent] : [], fetched)[0] ?? fetched;
    } catch (_) {
      return updatedAgent ?? null;
    }
  }

  function applyAgentListUpdate(agent: AgentLike | null | undefined) {
    const agentID = String(agent?.id ?? "").trim();
    if (!agentID || !agent) {
      return;
    }
    setAgentsData((current) => mergeAgentIntoList(current, agent));
    if (selectedAgentForPage?.id === agentID) {
      setAgentPageDraft((current) => agentDraftWithRuntimeFieldsFromAgent(current ?? agentToDraft(agent), agent));
      setAgentPageSavedDraft((current) => agentDraftWithRuntimeFieldsFromAgent(current ?? agentToDraft(agent), agent));
    }
  }

  async function refreshAgentState(agentID: string): Promise<AgentLike | null> {
    try {
      const latest = await fetchAgent(agentID, { cacheBust: true });
      applyAgentListUpdate(latest);
      return latest;
    } catch {
      try {
        await refreshWorkspaceAgents({ silent: true });
        const latest = await fetchAgent(agentID);
        applyAgentListUpdate(latest);
        return latest;
      } catch {
        return null;
      }
    }
  }

  useEffect(() => {
    refreshAgentStateRef.current = refreshAgentState;
  });

  async function syncAgentStateUntilRunning(
    agentID: string,
    options: { timeoutMs?: number; intervalMs?: number; acceptStopped?: boolean } = {},
  ): Promise<AgentLike | null> {
    const timeoutMs = options.timeoutMs ?? AGENT_RUNTIME_SYNC_TIMEOUT_MS;
    const intervalMs = options.intervalMs ?? AGENT_RUNTIME_SYNC_INTERVAL_MS;
    const acceptStopped = options.acceptStopped ?? false;
    const deadline = Date.now() + timeoutMs;
    let latest: AgentLike | null = null;
    while (Date.now() < deadline) {
      try {
        latest = await fetchAgent(agentID);
        applyAgentListUpdate(latest);
        if (isAgentRunning(latest)) {
          return latest;
        }
        if (acceptStopped && agentRuntimePollSettled(latest)) {
          return latest;
        }
      } catch {
        // Manager sandbox provisioning can lag behind profile save.
      }
      await new Promise((resolve) => window.setTimeout(resolve, intervalMs));
    }
    try {
      await refreshWorkspaceAgents({ silent: true });
      latest = (await fetchAgent(agentID)) ?? latest;
      applyAgentListUpdate(latest);
    } catch {
      // Best-effort final refresh.
    }
    return latest;
  }

  async function syncManagerRuntimeAfterProfileSave(
    agentBeforeSave: AgentLike | null | undefined,
    profileIncompleteBeforeSave = false,
  ): Promise<void> {
    if (
      shouldWaitForManagerRuntimeAfterProfileSave(agentBeforeSave, {
        profileIncompleteBeforeSave,
      })
    ) {
      await syncAgentStateUntilRunning(MANAGER_AGENT_ID, { acceptStopped: true });
      return;
    }
    await refreshAgentState(MANAGER_AGENT_ID);
  }

  async function refreshAgentsWithUpdatedAgent(updatedAgent: AgentLike | null | undefined): Promise<void> {
    const latestAgent = await fetchLatestActionAgent(updatedAgent);
    await refreshAgents();
    if (latestAgent?.id) {
      applyAgentListUpdate(latestAgent);
      await refreshAgentSkills(latestAgent.id);
    }
  }

  async function refreshAgentSkills(agentID: string | null | undefined): Promise<void> {
    const id = String(agentID ?? "").trim();
    if (!id) {
      return;
    }
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentSkills(id) }),
      invalidateAgentSkillHealth(),
    ]);
  }

  function agentCreationDraftContent() {
    const session = agentCreationRef.current;
    if (!session || !agentDraft) return { draft: null, needsCredentials: false };
    const { baseline } = session;
    const draft = agentCreationDraft(agentDraft, baseline, creationResources);
    const baselineEnv = new Map(baseline.envRows.map(({ key, value }) => [key, value]));
    const needsCredentials =
      Boolean(agentDraft.api_key && agentDraft.api_key !== baseline.api_key) ||
      Boolean(
        agentDraft.notifier_remote_token && agentDraft.notifier_remote_token !== baseline.notifier_remote_token,
      ) ||
      Boolean(
        agentDraft.notifier_webhook_token && agentDraft.notifier_webhook_token !== baseline.notifier_webhook_token,
      ) ||
      (agentDraft.notifier_remote_url !== baseline.notifier_remote_url &&
        /[@?#]/.test(agentDraft.notifier_remote_url ?? "")) ||
      agentDraft.envRows.some(({ key, value }) => Boolean(value && value !== baselineEnv.get(key)));
    return { draft, needsCredentials };
  }

  function saveAgentCreationDraft(): CreationDraftSaveResult {
    const session = agentCreationRef.current;
    if (!session || !agentDraft) return true;
    return saveCreationDraft(session, agentCreationDraft(agentDraft, session.baseline, creationResources));
  }

  function startAgentCreation(key: string, baseline: AgentDraft) {
    const stored = readCreationDraft(key);
    const { fields, resources } = parseAgentCreationDraft(stored);
    setCreationResources(resources);
    const draft = applyAgentCreationDraft(baseline, fields);
    agentCreationRef.current = { key, baseline, stored, savedContent: agentCreationDraft(draft, baseline, resources) };
    setAgentDraft(draft);
    return { draft, fields, resources };
  }

  function discardAgentCreationDraft(): boolean {
    const session = agentCreationRef.current;
    return !session || discardCreationDraft(session);
  }

  function clearAgentCreationDraft(): void {
    discardAgentCreationDraft();
    agentCreationRef.current = null;
  }

  function closeAgentModal(): void {
    agentCreationRef.current = null;
    agentModalRequestRef.current += 1;
    setAgentInitializing(false);
    setShowAgentModal(false);
  }

  async function openCreateNotificationParticipantModal(): Promise<void> {
    agentModalRequestRef.current += 1;
    setAgentInitializing(false);
    setAgentModalMode("create");
    setAgentCreateBotKind(BOT_CREATE_KIND_NOTIFICATION);
    setAgentCreateMode("custom");
    setEditingAgent(null);
    setAgentModalBootstrapConfig(null);
    setAgentError("");
    setAgentBillingURL("");
    setAgentProgress(null);
    resetAgentModels();
    const draft = ensureNotifierPullSubscriptionDraft(
      agentToDraft({
        name: "",
        description: "",
        avatar: selectUnusedAgentAvatar(createParticipantAvatarSources),
        bot_type: BOT_TYPE_NOTIFICATION,
      }),
    );
    startAgentCreation(creationDraftKey(data?.current_user_id, "notification"), draft);
    setShowAgentModal(true);
  }

  async function openCreateAgentModal(template: AgentTemplateLike | null | undefined = undefined): Promise<void> {
    const requestID = ++agentModalRequestRef.current;
    const selectedTemplate = template ? normalizeTemplateSelection(template) : null;
    setAgentModalMode("create");
    setAgentCreateBotKind(BOT_CREATE_KIND_WORKER);
    setAgentCreateMode(selectedTemplate ? "template" : "custom");
    setEditingAgent(null);
    setAgentError("");
    setRuntimeInstallError("");
    setRuntimeInstallation(null);
    setAgentBillingURL("");
    setAgentProgress(null);
    const preferredRuntimeKind = "codex";
    const initialRuntime = resolveRuntimeSelection({
      runtime_kind: selectedTemplate?.runtime_kind || preferredRuntimeKind,
    });
    const initialDraft = applyTemplateToDraft(
      agentToDraft({
        avatar: selectUnusedAgentAvatar(createParticipantAvatarSources),
        image: defaultWorkerImageForRuntime(
          hubTemplates,
          initialRuntime.runtime_kind,
          bootstrapConfig,
          managerAgent?.image || "",
        ),
        ...initialRuntime,
        bot_type: BOT_TYPE_NORMAL,
        agent_profile: {},
      }),
      selectedTemplate,
      bootstrapConfig,
      managerAgent?.image || "",
    );
    setAgentModalBootstrapConfig(bootstrapConfig);
    const {
      draft: restoredInitialDraft,
      fields: restoredFields,
      resources: restoredResources,
    } = startAgentCreation(creationDraftKey(data?.current_user_id, "agent", selectedTemplate?.id || ""), initialDraft);
    setAgentInitializing(true);
    // Template forms depend on refreshed runtime and model configuration. Open
    // them only after hydration so the provisional layout never becomes visible.
    setShowAgentModal(!selectedTemplate);
    try {
      const [config, providers, defaults] = await Promise.allSettled([
        refreshWorkspaceBootstrapConfig(),
        refreshWorkspaceModelProviders(),
        fetchAgentProfileDefaults(),
        // The template selector reads this list, which is otherwise only
        // fetched after visiting the Hub templates page.
        refreshHubTemplates(),
      ]);
      if (agentModalRequestRef.current !== requestID) return;
      const effectiveBootstrapConfig = (config.status === "fulfilled" && config.value) || bootstrapConfig;
      const createModelCatalog = modelProviderCatalogForAgentAvailability(
        providers.status === "fulfilled" ? providers.value : null,
        { codexAvailable: effectiveBootstrapConfig?.manager_runtime?.installed !== false },
      );
      setAgentModalBootstrapConfig(effectiveBootstrapConfig);
      const draft = agentToDraft({
        avatar: initialDraft.avatar,
        image: defaultWorkerImageForRuntime(
          hubTemplates,
          initialRuntime.runtime_kind,
          effectiveBootstrapConfig,
          managerAgent?.image || "",
        ),
        runtime_name: initialRuntime.runtime_name,
        sandbox_enabled: initialRuntime.sandbox_enabled,
        runtime_kind: initialRuntime.runtime_kind,
        bot_type: BOT_TYPE_NORMAL,
        agent_profile: defaults.status === "fulfilled" ? defaults.value : {},
      });
      const readyDraft = applyTemplateToDraft(
        agentDraftWithAvailableModels(draft, createModelCatalog, openCSGAuthenticated, false),
        selectedTemplate,
        effectiveBootstrapConfig,
        managerAgent?.image || "",
      );
      const restoredReadyDraft = applyAgentCreationDraft(readyDraft, restoredFields);
      const session = agentCreationRef.current;
      if (session) {
        session.baseline = readyDraft;
        session.savedContent = agentCreationDraft(restoredReadyDraft, readyDraft, restoredResources);
      }
      setAgentDraft((current) => {
        if (!current || agentModalRequestRef.current !== requestID) return current;
        const next = { ...current };
        // Hydrate only untouched fields while the user fills the already-open form.
        for (const key of Object.keys(restoredReadyDraft) as (keyof AgentDraft)[]) {
          if (Object.is(current[key], restoredInitialDraft[key])) {
            Object.assign(next, { [key]: restoredReadyDraft[key] });
          }
        }
        return next;
      });
    } finally {
      if (agentModalRequestRef.current === requestID) {
        setAgentInitializing(false);
        if (selectedTemplate) setShowAgentModal(true);
      }
    }
  }

  async function installRuntimeFromAgentModal(name: string): Promise<void> {
    const runtimeName = String(name || "").trim();
    if (!runtimeName || runtimeInstallBusy) {
      return;
    }
    setRuntimeInstallBusy(true);
    setRuntimeInstallError("");
    setRuntimeInstallation(null);
    try {
      await installAgentRuntime(runtimeName, setRuntimeInstallation);
      await queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentRuntimes() });
      const refreshedBootstrapConfig = await refreshWorkspaceBootstrapConfig();
      if (refreshedBootstrapConfig) {
        setAgentModalBootstrapConfig(refreshedBootstrapConfig);
      }
    } catch (error) {
      const message = errorMessage(error, t("runtimeInstallFailed"));
      setRuntimeInstallError(message);
      const code = apiErrorCode(error);
      if (code === "dsh_node_required" || code === "dsh_npm_required") {
        showNotice({ title: t("dshNodeRequiredTitle"), message, closeLabel: t("close"), tone: "warning" });
      } else if (code === "dsh_node_version_unsupported") {
        showNotice({ title: t("dshNodeUnsupportedTitle"), message, closeLabel: t("close"), tone: "warning" });
      }
    } finally {
      setRuntimeInstallBusy(false);
    }
  }

  function openCreateTeamModal(): void {
    const key = creationDraftKey(data?.current_user_id, "team");
    const stored = readCreationDraft(key);
    const draft = parseTeamCreationDraft(stored);
    const title = draft?.title ?? "";
    const description = draft?.description ?? "";
    const availableMembers = (draft?.memberIDs ?? [])
      .map((id) => matchingTeamCandidateID(id, createTeamCandidateIDs))
      .filter((id) => !agentsLoaded || createTeamCandidateIDs.includes(id));
    const memberIDs = [...new Set([managerTeamMemberID, ...availableMembers].filter(Boolean))];
    teamCreationRef.current = {
      key,
      stored,
      defaultMemberID: managerTeamMemberID,
      savedContent: teamCreationDraft(title, description, memberIDs, managerTeamMemberID),
    };
    setEditingTeam(null);
    setCreateTeamTitle(title);
    setCreateTeamDescription(description);
    setCreateTeamMemberIDs(memberIDs);
    setTeamActionError("");
    setShowCreateTeamModal(true);
  }

  function teamCreationDraftContent() {
    const session = teamCreationRef.current;
    if (!session) return null;
    return teamCreationDraft(createTeamTitle, createTeamDescription, createTeamMemberIDs, session.defaultMemberID);
  }

  function saveTeamCreationDraft(): CreationDraftSaveResult {
    const session = teamCreationRef.current;
    return session ? saveCreationDraft(session, teamCreationDraftContent()) : true;
  }

  function discardTeamCreationDraft(): boolean {
    teamAttempt.current = null;
    const session = teamCreationRef.current;
    return !session || discardCreationDraft(session);
  }

  function closeCreateTeamModal(): void {
    teamCreationRef.current = null;
    setShowCreateTeamModal(false);
    setEditingTeam(null);
    setTeamActionError("");
  }

  function openManageTeamMembers(item: WorkspaceTeam | null | undefined): void {
    if (!item?.id) {
      return;
    }
    teamCreationRef.current = null;
    setEditingTeam(item);
    setCreateTeamTitle(displayTeam(item));
    setCreateTeamDescription(item.description || "");
    setCreateTeamMemberIDs(teamSelectionMemberIDs(item, createTeamCandidateIDs));
    setTeamActionError("");
    setShowCreateTeamModal(true);
  }

  async function openEditAgentModal(item: AgentLike): Promise<void> {
    agentCreationRef.current = null;
    agentModalRequestRef.current += 1;
    setAgentInitializing(false);
    setAgentModalMode("edit");
    setAgentCreateBotKind(isNotificationBotAgent(item) ? BOT_CREATE_KIND_NOTIFICATION : BOT_CREATE_KIND_WORKER);
    setAgentCreateMode("custom");
    setEditingAgent(null);
    setAgentModalBootstrapConfig(bootstrapConfig);
    setAgentError("");
    setAgentBillingURL("");
    setAgentProgress(null);
    resetAgentModels();
    try {
      const { draft } = await agentDraftFromItem(item);
      setEditingAgent({ ...item, mcpServers: draft.mcpServers });
      setAgentDraft(draft);
      setShowAgentModal(true);
    } catch (err) {
      setAgentError(errorMessage(err, t("agentActionFailed")));
    }
  }

  function normalizeDraftForCompare(draft: AgentDraft | null | undefined): AgentDraft | null {
    if (!draft) {
      return null;
    }
    return ensureNotifierPullSubscriptionDraft(draft);
  }

  function profilePayloadForCompare(draft: AgentDraft | null | undefined): string {
    const normalized = normalizeDraftForCompare(draft);
    if (!normalized) {
      return "";
    }
    return JSON.stringify(
      draftToProfileComparePayload(normalized, {
        name: normalized.name,
        description: normalized.description,
      }),
    );
  }

  function runtimeOptionsPayloadForCompare(draft: AgentDraft | null | undefined): string {
    const normalized = normalizeDraftForCompare(draft);
    if (!normalized) {
      return "";
    }
    const runtimeOptions = draftRuntimeOptionsForSave(normalized, {
      mergeNotifier: false,
    });
    return JSON.stringify(runtimeOptions || {});
  }

  function mcpServersPayloadForCompare(draft: AgentDraft | null | undefined): string {
    const normalized = normalizeDraftForCompare(draft);
    if (!normalized) {
      return "";
    }
    return JSON.stringify({ mcpServers: draftMCPServersForSave(normalized) });
  }

  function hasObjectValues(value: unknown): value is Record<string, unknown> {
    return Boolean(value && typeof value === "object" && !Array.isArray(value) && Object.keys(value).length > 0);
  }

  function debugAgentPageSavePayload(mode: "meta-only" | "full", payload: AgentUpdatePayload): void {
    if (!import.meta.env.DEV) {
      return;
    }
    // Dev-only trace to verify whether avatar-only saves include profile/runtime payloads.
    console.info("[agent-page-save]", {
      agent_id: selectedAgentForPage?.id || "",
      mode,
      payload,
    });
  }

  function agentPageBaseUpdatePayload(draftToSave: AgentDraft): AgentUpdatePayload {
    const payload: AgentUpdatePayload = {
      description: draftToSave.description,
      instructions: draftToSave.instructions,
    };
    const managerDraft =
      isManagerAgent(selectedAgentForPage) ||
      draftToSave.agent_id === MANAGER_AGENT_ID ||
      draftToSave.role === MANAGER_AGENT_ROLE;
    if (!managerDraft) {
      payload.name = draftToSave.name;
    }
    return payload;
  }

  function canApplyAgentPageProfileSaveImmediately(
    saved: AgentLike | null | undefined,
    profileChanged: boolean,
    runtimeOptionsChanged: boolean,
    mcpServersChanged: boolean,
  ): boolean {
    return Boolean(
      saved?.id && saved.id !== MANAGER_AGENT_ID && profileChanged && !runtimeOptionsChanged && !mcpServersChanged,
    );
  }

  async function saveAgentPageMetadata(
    patch: Pick<Partial<AgentDraft>, "description" | "name" | "display_name">,
  ): Promise<boolean> {
    const agentID = String(selectedAgentForPage?.id ?? "").trim();
    if (!agentID || !agentPageDraft || agentPageBusy) {
      return false;
    }
    if (patch.name !== undefined && modelProviderConfigUsesOpenCSG(agentPageDraft) && !requireOpenCSGAuthentication()) {
      return false;
    }
    const payload: AgentUpdatePayload = {};
    const isManagerDraft =
      isManagerAgent(selectedAgentForPage) ||
      agentPageDraft.agent_id === MANAGER_AGENT_ID ||
      agentPageDraft.role === MANAGER_AGENT_ROLE;
    if (patch.name !== undefined && !isManagerDraft) {
      const name = String(patch.name ?? "");
      if (!name.trim()) {
        setAgentPageSaveError(t("profileSaveIncompleteError"));
        return false;
      }
      if (name !== String(agentPageSavedDraft?.name ?? "")) {
        payload.name = name;
      }
    }
    if (patch.display_name !== undefined && agentID === CANONICAL_MANAGER_AGENT_ID) {
      const displayName = patch.display_name.trim();
      if (displayName !== String(agentPageSavedDraft?.display_name ?? "")) {
        payload.display_name = displayName;
      } else if (agentPageDraft.display_name !== displayName) {
        setAgentPageDraft((current) =>
          current?.agent_id === agentID ? { ...current, display_name: displayName } : current,
        );
      }
    }
    if (patch.description !== undefined) {
      const description = String(patch.description ?? "");
      if (description !== String(agentPageSavedDraft?.description ?? "")) {
        payload.description = description;
      }
    }
    if (!Object.keys(payload).length) {
      return true;
    }
    setAgentPageBusy(true);
    setAgentPageSaveError("");
    try {
      const saved = await updateAgentRequest(agentID, payload);
      setAgentsData((current) =>
        mergeAgentIntoList(
          current,
          payload.display_name === undefined ? saved : { ...saved, display_name: saved.display_name ?? "" },
        ),
      );
      setAgentPageDraft((current) => {
        if (!current || String(current.agent_id ?? "").trim() !== agentID) {
          return current;
        }
        return {
          ...current,
          ...(payload.name !== undefined ? { name: saved.name || "" } : {}),
          ...(payload.display_name !== undefined ? { display_name: saved.display_name || "" } : {}),
          ...(payload.description !== undefined ? { description: saved.description || "" } : {}),
        };
      });
      setAgentPageSavedDraft((current) => {
        if (!current || String(current.agent_id ?? "").trim() !== agentID) {
          return current;
        }
        return {
          ...current,
          ...(payload.name !== undefined ? { name: saved.name || "" } : {}),
          ...(payload.display_name !== undefined ? { display_name: saved.display_name || "" } : {}),
          ...(payload.description !== undefined ? { description: saved.description || "" } : {}),
        };
      });
      return true;
    } catch (err) {
      if (
        !(
          payload.name !== undefined &&
          modelProviderConfigUsesOpenCSG(agentPageDraft) &&
          (await handleOpenCSGAuthenticationError(err))
        )
      ) {
        setAgentPageSaveError(errorMessage(err, t("agentActionFailed")), apiErrorBillingURL(err));
      }
      return false;
    } finally {
      setAgentPageBusy(false);
    }
  }

  async function generateAgentPageDescription(): Promise<string | undefined> {
    const agentID = selectedAgentForPage?.id;
    if (!agentID) return;
    const result = await generateAgentDescriptionRequest(agentID, locale);
    if (selectedAgentForPageRef.current?.id === agentID) return result.description;
  }

  const agentPageModelChanged =
    agentPageDraft?.model_id !== agentPageSavedDraft?.model_id ||
    agentPageDraft?.model_provider_id !== agentPageSavedDraft?.model_provider_id;
  const agentPageProbesModelOnSave =
    agentRuntimeKind(selectedAgentForPage) === "codex" &&
    !["codex", "claude_code", "claude-code"].includes(String(agentPageDraft?.provider ?? ""));
  const agentPageModelSaveBlocked = Boolean(
    agentPageDraft?.model_id &&
    agentPageSavedDraft &&
    agentPageModelsLoaded &&
    !agentPageDiscoveredModels.includes(agentPageDraft.model_id) &&
    (agentPageModelChanged ||
      (agentPageProbesModelOnSave &&
        (profilePayloadForCompare(agentPageDraft) !== profilePayloadForCompare(agentPageSavedDraft) ||
          runtimeOptionsPayloadForCompare(agentPageDraft) !== runtimeOptionsPayloadForCompare(agentPageSavedDraft)))),
  );

  async function saveAgentPage(): Promise<void> {
    const draftToSave = agentPageDraft;
    if (!draftToSave || !selectedAgentForPage?.id || agentPageModelSaveBlocked) {
      return;
    }
    if (modelProviderConfigUsesOpenCSG(draftToSave) && !requireOpenCSGAuthentication()) {
      return;
    }
    setAgentPageBusy(true);
    setAgentPageSaveError("");
    try {
      const draft = ensureNotifierPullSubscriptionDraft(draftToSave);
      if (isNotifierRuntimeDraftOnAgentPage(draftToSave, selectedAgentForPage)) {
        if (!notifierFormIsComplete(draftToSave, selectedAgentForPage)) {
          setAgentPageSaveError(t("profileSaveIncompleteError"));
          return;
        }
        const runtimeOptions = draftRuntimeOptionsForSave(draft, { mergeNotifier: true });
        const payload: AgentUpdatePayload = {
          name: draftToSave.name,
          description: draftToSave.description,
          instructions: draftToSave.instructions,
        };
        if (runtimeOptions) {
          payload.runtime_options = runtimeOptions;
        }
        const saved = await patchNotificationBotRequest(selectedAgentForPage.id, payload);
        await saveLinkedAgentUserAvatar(selectedAgentForPage, draft.avatar);
        await refreshAgents();
        await refreshWorkspaceBootstrap();
        await refreshAgentSkills(saved.id || selectedAgentForPage.id);
        const savedDraft = agentToDraft({ ...saved, avatar: draft.avatar });
        setAgentPageDraft(savedDraft);
        setAgentPageSavedDraft(savedDraft);
        return;
      }
      const profile = draftToProfile(draft, {
        name: draftToSave.name,
        description: draftToSave.description,
      });
      const runtimeOptions = draftRuntimeOptionsForSave(draft, {
        mergeNotifier: false,
      });
      const mcpServers = draftMCPServersForSave(draft);
      const profileChanged = profilePayloadForCompare(draftToSave) !== profilePayloadForCompare(agentPageSavedDraft);
      const runtimeOptionsChanged =
        runtimeOptionsPayloadForCompare(draftToSave) !== runtimeOptionsPayloadForCompare(agentPageSavedDraft);
      const mcpServersChanged =
        mcpServersPayloadForCompare(draftToSave) !== mcpServersPayloadForCompare(agentPageSavedDraft);
      const hasProfileOrRuntimeChange =
        profileChanged || (runtimeOptionsChanged && hasObjectValues(runtimeOptions)) || mcpServersChanged;

      const payload = agentPageBaseUpdatePayload(draftToSave);
      if (profileChanged) {
        payload.agent_profile = profile;
        payload.profile = profileSelectorFromDraft(draft);
      }
      if (runtimeOptionsChanged) {
        payload.runtime_options = runtimeOptions || {};
      }
      if (mcpServersChanged && mcpServers !== undefined) {
        payload.mcpServers = mcpServers;
      }
      if (!hasProfileOrRuntimeChange) {
        debugAgentPageSavePayload("meta-only", payload);
        const savedMetaOnly = await updateAgentRequest(selectedAgentForPage.id, payload);
        await saveLinkedAgentUserAvatar(selectedAgentForPage, draft.avatar);
        await refreshAgents();
        await refreshWorkspaceBootstrap();
        if (isManagerAgent(savedMetaOnly)) {
          await refreshManagerProfile();
        }
        await refreshAgentSkills(savedMetaOnly.id || selectedAgentForPage.id);
        const { draft: nextDraft } = await agentDraftFromItem({ ...savedMetaOnly, avatar: draft.avatar });
        setAgentPageDraft(nextDraft);
        setAgentPageSavedDraft(nextDraft);
        return;
      }
      const llmProfileChanged = agentPageLLMProfileChanged(draftToSave, agentPageSavedDraft);
      if (llmProfileChanged && !isAgentProfileDraftComplete(draftToSave)) {
        setAgentPageSaveError(t("profileSaveIncompleteError"));
        return;
      }
      debugAgentPageSavePayload("full", payload);
      const managerBeforeSave = selectedAgentForPage;
      const profileIncompleteBeforeSave = !isAgentProfileMarkedComplete(agentPageSavedDraft);
      const saved = await updateAgentRequest(selectedAgentForPage.id, payload);
      syncManagerProfileFromAgent(saved);
      await saveLinkedAgentUserAvatar(selectedAgentForPage, draft.avatar);
      if (mcpServersChanged) {
        await queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentMCPServers(selectedAgentForPage.id) });
      }
      if (canApplyAgentPageProfileSaveImmediately(saved, profileChanged, runtimeOptionsChanged, mcpServersChanged)) {
        const savedWithAvatar = { ...saved, avatar: draft.avatar };
        applyAgentListUpdate(savedWithAvatar);
        const savedDraft = agentToDraft(savedWithAvatar);
        setAgentPageDraft(savedDraft);
        setAgentPageSavedDraft(savedDraft);
        return;
      }
      await refreshAgentsWithUpdatedAgent(saved);
      if (saved.id === MANAGER_AGENT_ID && profileChanged) {
        void syncManagerRuntimeAfterProfileSave(managerBeforeSave, profileIncompleteBeforeSave);
      }
      await refreshWorkspaceBootstrap();
      await refreshAgentSkills(saved.id || selectedAgentForPage.id);
      const { draft: savedDraft } = await agentDraftFromItem({ ...saved, avatar: draft.avatar });
      setAgentPageDraft(savedDraft);
      setAgentPageSavedDraft(savedDraft);
      if (
        profileChanged &&
        saved.id === MANAGER_AGENT_ID &&
        !isAgentProfileMarkedComplete(saved) &&
        !isAgentProfileMarkedComplete(savedDraft)
      ) {
        setAgentPageSaveError(t("profileSaveIncompleteError"));
        showAgentPageNotice(t("profileSetupIncompleteAfterSave"), "warning", 5000, saved.id);
      }
    } catch (err) {
      const code = apiErrorCode(err);
      if (
        [
          "model_not_found",
          "cluster_not_found",
          "model_unavailable",
          "model_not_running",
          "required_upstream_unavailable",
          "response_route_unavailable",
        ].includes(code)
      ) {
        const requestKey = modelRequestKey(draftToSave);
        setModelSaveFailure({
          agentID: selectedAgentForPage.id,
          requestKey,
          modelID: draftToSave.model_id,
          message: errorMessage(err, t("agentActionFailed")),
        });
        // A failed gateway probe does not mean the selected model was removed.
        const notFound = typeof err === "object" && err !== null && "status" in err && err.status === 404;
        if (notFound || code === "model_not_found" || code === "cluster_not_found") {
          void queryClient.invalidateQueries({
            queryKey: workspaceQueryKeys.agentProfileModels(requestKey),
            exact: true,
          });
        }
      } else if (!(modelProviderConfigUsesOpenCSG(draftToSave) && (await handleOpenCSGAuthenticationError(err)))) {
        setAgentPageSaveError(errorMessage(err, t("agentActionFailed")), apiErrorBillingURL(err));
      }
    } finally {
      setAgentPageBusy(false);
    }
  }

  async function publishAgentPage(
    target: AgentTemplatePublishTarget,
    name: string,
    description: string,
    includeMemory: boolean,
    displayName: string,
    commitMessage = "",
  ): Promise<boolean> {
    if (!selectedAgentForPage?.id || agentPagePublishBusy) {
      return false;
    }
    setAgentPagePublishError("");
    setAgentPageSaveError("");
    if (target !== "local" && !requireOpenCSGAuthentication()) {
      return false;
    }
    if (target !== "local" && !canPublishCommunityTemplateRuntime(agentRuntimeKind(selectedAgentForPage))) {
      return false;
    }
    const publicationKey = JSON.stringify([selectedAgentForPage.id, name]);
    const pendingPublication =
      target === "official" ? pendingTemplatePublications.current.get(publicationKey) : undefined;
    let localTemplateID = pendingPublication;
    setAgentPagePublishBusy(true);
    try {
      let published: HubTemplate;
      if (target === "local") {
        published = await publishAgentTemplateRequest(
          selectedAgentForPage.id,
          "local",
          name,
          description,
          includeMemory,
          displayName,
          resolveAgentAvatarSource(selectedAgentForPage, usersById) ||
            String(agents.find((item) => item.id === selectedAgentForPage.id)?.avatar || ""),
          "",
          commitMessage,
        );
      } else {
        // Always refresh the snapshot: workspace files can change independently of the form.
        const local = await publishAgentTemplateRequest(
          selectedAgentForPage.id,
          "local",
          name,
          description,
          includeMemory,
          displayName,
          resolveAgentAvatarSource(selectedAgentForPage, usersById) ||
            String(agents.find((item) => item.id === selectedAgentForPage.id)?.avatar || ""),
          localTemplateID || "",
          commitMessage,
        );
        localTemplateID = String(local.id || "").trim();
        if (!localTemplateID) throw new Error("Local template response is missing its ID");
        pendingTemplatePublications.current.set(publicationKey, localTemplateID);
        published = await publishHubTemplateToCommunityRequest(localTemplateID, includeMemory);
        onTemplatePublished?.(published);
        pendingTemplatePublications.current.delete(publicationKey);
        localTemplateID = undefined;
      }
      await refreshHubTemplates(published);
      if (published?.id) {
        setSelectedHubTemplateId(published.id);
        navigatePane({ type: WorkspacePaneTypes.agent, id: "" }, rooms, {
          search: agentTemplatesSearch(published.id, target === "local" ? "local" : "mine"),
        });
      } else {
        selectHub();
      }
      return true;
    } catch (err) {
      if (localTemplateID) {
        await refreshHubTemplates().catch(() => undefined);
      }
      if (target !== "local" && (await handleOpenCSGAuthenticationError(err)) && !localTemplateID) {
        return false;
      }
      const reason =
        target === "local"
          ? errorMessage(err, t("agentActionFailed"))
          : localizeAPIErrorWithDiagnostics(err, t, t("agentActionFailed"));
      const message = localTemplateID
        ? t(
            apiErrorCode(err) === "template_publish_file_too_large" ||
              apiErrorCode(err) === "template_publish_total_too_large"
              ? "agentTemplateSavedPublishFileTooLarge"
              : "agentTemplateSavedPublishFailed",
            { reason },
          )
        : reason;
      setAgentPagePublishError(message);
      setAgentPageSaveError(message);
      if (localTemplateID) {
        setSelectedHubTemplateId(localTemplateID);
        navigatePane({ type: WorkspacePaneTypes.agent, id: "" }, rooms, {
          search: agentTemplatesSearch(localTemplateID, "local"),
        });
        showNotice({ message, closeLabel: t("close"), tone: "warning" });
      }
      return false;
    } finally {
      setAgentPagePublishBusy(false);
    }
  }

  async function saveAgent(resources?: AgentCreationResources): Promise<void> {
    if (!agentDraft || agentInitializing) {
      return;
    }
    const remoteTemplate = hubTemplates.some(
      (template) =>
        template.id === agentDraft.from_template &&
        String(template.source?.kind || "")
          .trim()
          .toLowerCase() === "remote",
    );
    const requiresOpenCSGAuthentication = modelProviderConfigUsesOpenCSG(agentDraft) || remoteTemplate;
    if (requiresOpenCSGAuthentication && !requireOpenCSGAuthentication()) {
      return;
    }
    setAgentBusy(true);
    setAgentError("");
    setAgentBillingURL("");
    const isCreate = agentModalMode === "create";
    const editingAgentID = String(editingAgent?.id ?? "").trim();
    if (!isCreate && !editingAgentID) {
      setAgentError(t("agentActionFailed"));
      setAgentBusy(false);
      return;
    }
    const isNotification = isNotificationBotDraftContext(
      agentDraft,
      editingAgent,
      isCreate ? agentCreateBotKind : undefined,
    );
    const runtimeSelection = resolveRuntimeSelection({
      runtime_kind: agentDraft.runtime_kind,
      runtime_name: agentDraft.runtime_name,
      sandbox_enabled: agentDraft.sandbox_enabled,
    });
    const runtimeKind = normalizeRuntimeKind(runtimeSelection.runtime_kind) || DEFAULT_RUNTIME_KIND;
    setAgentProgress(isCreate ? startAgentCreateProgress(isNotification ? BOT_TYPE_NOTIFICATION : runtimeKind) : null);
    try {
      const draft = ensureNotifierPullSubscriptionDraft(agentDraft);
      if (isCreate && !isNotification && agentDraftMissingRequiredEnv(draft)) {
        setAgentError(t("profileEnvRequiredError"));
        setAgentProgress(null);
        return;
      }
      if (isNotification) {
        const runtimeOptions = draftRuntimeOptionsForSave(draft, { mergeNotifier: true });
        const payload: AgentUpdatePayload = {
          name: agentDraft.name,
          description: agentDraft.description,
          instructions: agentDraft.instructions,
        };
        if (runtimeOptions) {
          payload.runtime_options = runtimeOptions;
        }
        const saved = await (isCreate
          ? createNotificationBotRequest(payload)
          : patchNotificationBotRequest(editingAgentID, payload));
        if (isCreate) clearAgentCreationDraft();
        const avatarOwner = saved?.user_id || saved?.participants?.length ? saved : editingAgent || saved;
        await saveLinkedAgentUserAvatar(avatarOwner, agentDraft.avatar);
        await refreshAgents();
        await refreshWorkspaceBootstrap();
        if (!isCreate) {
          await refreshAgentSkills(editingAgentID);
        }
        if (isCreate) {
          setAgentProgress((current) =>
            current
              ? { ...current, percent: 100, status: "done", index: Math.max(0, (current.steps?.length || 1) - 1) }
              : current,
          );
          selectAgent(saved, { replace: true });
        }
        setShowAgentModal(false);
        setAgentDraft(null);
        setAgentProgress(null);
        return;
      }
      const profile = draftToProfile(draft, {
        name: agentDraft.name,
        description: agentDraft.description,
      });
      const runtimeOptions = draftRuntimeOptionsForSave(draft, {
        mergeNotifier: false,
      });
      const mcpServers = draftMCPServersForSave(draft);
      const payload: AgentUpdatePayload = {
        name: agentDraft.name,
        role: WORKER_AGENT_ROLE,
        description: agentDraft.description,
        instructions: agentDraft.instructions,
        image: runtimeSelection.sandbox_enabled ? agentDraft.image : "",
        runtime_name: runtimeSelection.runtime_name,
        sandbox_enabled: runtimeSelection.sandbox_enabled,
        runtime_kind: runtimeKind,
        from_template: agentDraft.from_template || "",
        agent_profile: profile,
        profile: profileSelectorFromDraft(draft),
        ...(isCreate && resources ? { skills: resources.skills } : {}),
      };
      const editingDraftBaseline = editingAgent ? agentToDraft(editingAgent) : null;
      const runtimeOptionsChanged = !isCreate
        ? runtimeOptionsPayloadForCompare(agentDraft) !== runtimeOptionsPayloadForCompare(editingDraftBaseline)
        : Boolean(runtimeOptions);
      const mcpServersChanged = !isCreate
        ? mcpServersPayloadForCompare(agentDraft) !== mcpServersPayloadForCompare(editingDraftBaseline)
        : Boolean(mcpServers);
      if (isCreate) {
        if (runtimeOptions) {
          payload.runtime_options = runtimeOptions;
        }
        if (mcpServers !== undefined && mcpServers !== null) {
          payload.mcpServers = mcpServers;
        }
      } else if (runtimeOptionsChanged) {
        payload.runtime_options = runtimeOptions || {};
      }
      if (!isCreate && mcpServersChanged && mcpServers !== undefined) {
        payload.mcpServers = mcpServers;
      }
      const saved = isCreate
        ? await (async () => {
            const existingNames = agentItems.map((item) => String(item.name || "").trim()).filter(Boolean);
            let createPayload: AgentUpdatePayload = { ...payload };
            for (let attempt = 0; attempt <= AGENT_CREATE_NAME_RETRY_LIMIT; attempt += 1) {
              try {
                return await createBotRequest(createPayload);
              } catch (error) {
                if (!createPayload.from_template || !isAgentNameConflictError(error)) {
                  throw error;
                }
                const nextName = nextAvailableAgentName(String(createPayload.name || ""), existingNames);
                if (!nextName || nextName === createPayload.name) {
                  throw error;
                }
                existingNames.push(nextName);
                createPayload = { ...createPayload, name: nextName };
              }
            }
            return createBotRequest(createPayload);
          })()
        : await updateAgentRequest(editingAgentID, {
            name: payload.name,
            description: payload.description,
            instructions: payload.instructions,
            agent_profile: payload.agent_profile,
            profile: payload.profile,
            ...(payload.runtime_options !== undefined ? { runtime_options: payload.runtime_options } : {}),
            ...(payload.mcpServers !== undefined ? { mcpServers: payload.mcpServers } : {}),
          });
      if (isCreate) clearAgentCreationDraft();
      let finalSaved = saved;
      const creationWarnings: string[] = [];
      if (isCreate && resources && saved.id) {
        const failedResources = await applyAgentCreationResources(saved.id, resources);
        if (failedResources.length)
          creationWarnings.push(t("agentWizardResourcesFailed", { names: failedResources.join(", ") }));
      }
      if (isCreate && saved.id) {
        try {
          const reconciled = await reconcileCreatedAgentRuntime(saved.id);
          if (reconciled?.id === saved.id) {
            finalSaved = {
              ...saved,
              ...reconciled,
              participants: reconciled.participants ?? saved.participants,
              skipped_resources: saved.skipped_resources,
            };
          }
        } catch {
          creationWarnings.push(t("agentCreateRuntimeRecoveryFailed"));
        }
      }
      syncManagerProfileFromAgent(finalSaved);
      await saveLinkedAgentUserAvatar(
        finalSaved?.participants?.length ? finalSaved : editingAgent || finalSaved,
        agentDraft.avatar,
      );
      if (!isCreate && mcpServersChanged) {
        await queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentMCPServers(editingAgentID) });
      }
      if (isCreate) {
        const skippedResources = Array.isArray(saved.skipped_resources) ? saved.skipped_resources : [];
        if (saved.id && skippedResources.length > 0) {
          const resourceLines = skippedResources.map((resource) =>
            resource.type === "knowledge_base"
              ? t("agentTemplateSkippedKnowledgeBase", { name: String(resource.name || "") })
              : t("agentTemplateSkippedMCP", { name: String(resource.name || "") }),
          );
          creationWarnings.push([t("agentTemplateCreatedWithSkippedResources"), ...resourceLines].join("\n"));
        }
        if (saved.id && creationWarnings.length > 0) {
          showAgentPageNotice(creationWarnings.join("\n"), "warning", 0, saved.id, true);
        }
      }
      await refreshAgents();
      await refreshWorkspaceBootstrap();
      await refreshAgentSkills(finalSaved.id || editingAgentID);
      if (isCreate) {
        setAgentProgress((current) =>
          current
            ? { ...current, percent: 100, status: "done", index: Math.max(0, (current.steps?.length || 1) - 1) }
            : current,
        );
        selectAgent(finalSaved, { replace: true });
      }
      setShowAgentModal(false);
      setAgentDraft(null);
      setAgentProgress(null);
    } catch (err) {
      setAgentProgress((current) => (current ? { ...current, status: "failed" } : current));
      if (!(requiresOpenCSGAuthentication && (await handleOpenCSGAuthenticationError(err)))) {
        setAgentError(
          isCreate && !isNotification && isAgentNameConflictError(err)
            ? t("agentCreateNameConflict", { name: String(agentDraft.name || "").trim() })
            : errorMessage(err, t("agentActionFailed")),
        );
        setAgentBillingURL(apiErrorBillingURL(err));
      }
    } finally {
      setAgentBusy(false);
    }
  }

  async function checkAgentDelete(): Promise<{ message: string; onResolve?: () => void } | null> {
    return null;
  }

  function finishAgentRemoval(item: AgentLike, archived: boolean) {
    if (!item.id) return;
    onAgentDeleted?.(item);
    if (activePane.type !== WorkspacePaneTypes.agent || activePane.id !== item.id) return;
    const fallbackAgent = agentSelectionAfterDelete(agentItems, item.id);
    if (!fallbackAgent) return;
    selectAgent(fallbackAgent, { replace: true });
    showAgentPageNotice(
      t(archived ? "agentArchivedAndSwitched" : "agentDeletedAndSwitched", {
        deleted: String(item.name || item.id),
        selected: String(fallbackAgent.name || fallbackAgent.id),
      }),
      "success",
      5000,
      fallbackAgent.id,
    );
  }

  async function confirmPermanentDeletion(item: AgentLike, name: string): Promise<void> {
    const id = item.id;
    if (!id) throw new Error(t("agentActionFailed"));
    const busyKey = `${id}:delete`;
    if (!claimAgentAction(id, busyKey)) throw new Error(t("agentActionFailed"));
    try {
      await permanentlyDeleteAgent(id, name);
      finishAgentRemoval(item, false);
      await Promise.allSettled([
        refreshAgents(),
        refreshWorkspaceBootstrap(),
        queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.teams() }),
        queryClient.invalidateQueries({ queryKey: ["archived-agents"] }),
      ]);
    } finally {
      releaseAgentAction(id, busyKey);
    }
  }

  async function runAgentAction(item: AgentLike | null | undefined, action: AgentAction): Promise<void> {
    if (!item?.id || isAgentActionBusy(item.id)) {
      return;
    }
    const actionUsesOpenCSG =
      action === "recreate" &&
      modelProviderConfigUsesOpenCSG(
        isManagerAgent(item) ? (managerProfile ?? agentToDraft(item)) : agentToDraft(item),
      );
    if (actionUsesOpenCSG && !requireOpenCSGAuthentication()) {
      return;
    }
    if (
      isNotificationBotAgent(item) &&
      (action === "recreate" || action === "start" || action === "stop" || action === "upgrade")
    ) {
      return;
    }
    if (action === "recreate" && isManagerAgent(item)) {
      const busyKey = `${item.id}:${action}`;
      if (!claimAgentAction(item.id, busyKey)) {
        return;
      }
      clearAgentOperationError(item);
      showAgentPageNotice(t("managerRecreateInProgress"), "info", 0, item.id);
      try {
        const rebuildError = await rebuildManagerFromBrowser();
        if (rebuildError?.authenticationRequired) {
          clearAgentPageNotice(item.id);
        } else if (rebuildError) {
          clearAgentPageNotice(item.id);
          setAgentOperationError(item, rebuildError.message, rebuildError.billingURL);
        } else {
          showAgentPageNotice(t("managerRecreateSucceeded"), "success", 5000, item.id);
        }
      } finally {
        releaseAgentAction(item.id, busyKey);
      }
      return;
    }
    const busyKey = `${item.id}:${action}`;
    if (!claimAgentAction(item.id, busyKey)) {
      return;
    }
    clearAgentOperationError(item);
    const showRecreateNotice = action === "recreate" && agentOperationUsesPageError(item);
    const recreationNoticeName = String(item.name || item.id).trim();
    if (showRecreateNotice) {
      showAgentPageNotice(t("agentRecreateInProgress", { name: recreationNoticeName }), "info", 0, item.id);
    }
    try {
      let updatedAgent: AgentLike | null = null;
      const deletingNotificationBot = action === "delete" && isNotificationBotAgent(item);
      if (action === "delete") {
        const blocked = await checkAgentDelete();
        if (blocked) {
          setAgentOperationError(item, blocked.message);
          return;
        }
        if (isNotificationBotAgent(item)) await deleteAgentLikeRequest(item);
        else await archiveAgent(item.id);
        finishAgentRemoval(item, !deletingNotificationBot);
      } else {
        updatedAgent = await runAgentActionRequest(item.id, action);
      }
      await refreshAgentsWithUpdatedAgent(updatedAgent);
      if (action === "delete") await refreshWorkspaceBootstrap();
      if (action === "delete" && !deletingNotificationBot) {
        await refreshAgentSkills(item.id);
      }
      if (item.id === MANAGER_AGENT_ID) {
        await refreshManagerProfile();
        if (action === "recreate" || action === "start") {
          await syncAgentStateUntilRunning(MANAGER_AGENT_ID);
        }
      }
      if (showRecreateNotice) {
        showAgentPageNotice(t("agentRecreateSucceeded", { name: recreationNoticeName }), "success", 5000, item.id);
      }
    } catch (err) {
      if (showRecreateNotice) {
        clearAgentPageNotice(item.id);
      }
      if (!(actionUsesOpenCSG && (await handleOpenCSGAuthenticationError(err)))) {
        setAgentOperationError(
          item,
          localizeAPIErrorWithDiagnostics(err, t, t("agentActionFailed")),
          apiErrorBillingURL(err),
        );
      }
    } finally {
      releaseAgentAction(item.id, busyKey);
    }
  }

  const updateFeishuPendingRegistrations = useCallback(
    (updater: (current: Record<string, FeishuPendingRegistration>) => Record<string, FeishuPendingRegistration>) => {
      setFeishuPendingRegistrations((current) => {
        const next = pruneFeishuPendingRegistrations(updater(current));
        saveFeishuPendingRegistrations(next);
        return next;
      });
    },
    [],
  );

  const completeFeishuPendingRegistration = useCallback(
    async (
      pending: FeishuPendingRegistration,
      options: { background?: boolean; showPendingNotice?: boolean } = {},
    ): Promise<void> => {
      const agentID = String(pending.agent_id || "").trim();
      const registrationID = String(pending.registration_id || "").trim();
      if (
        !agentID ||
        !registrationID ||
        isAgentActionBusy(agentID) ||
        feishuAutoFinalizeActiveRef.current.has(registrationID)
      ) {
        return;
      }
      const background = Boolean(options.background);
      const busyKey = feishuActionKey(agentID, "finalize");
      if (!claimAgentAction(agentID, busyKey, !background)) {
        return;
      }
      feishuAutoFinalizeActiveRef.current.add(registrationID);
      if (!background) {
        setAgentPageSaveError("");
      }
      try {
        const result = await finalizeFeishuRegistrationRequest(registrationID);
        if (String(result?.status || "").trim() === "pending") {
          const nextPending = normalizeFeishuPendingRegistration({ ...pending, ...result }, agentID) ?? pending;
          updateFeishuPendingRegistrations((current) => ({
            ...current,
            [agentID]: nextPending,
          }));
          // Registration progress can lag behind a binding completed in another window.
          // Keep the channel view synchronized without discarding an active reconnect.
          await refreshAgentStateRef.current(agentID);
          if (options.showPendingNotice) {
            showAgentPageNotice(t("feishuConnectPending"), "warning", 5000, agentID);
          }
          return;
        }
        updateFeishuPendingRegistrations((current) => {
          const next = { ...current };
          delete next[agentID];
          return next;
        });
        await refreshAgentStateRef.current(agentID);
        const finalizeNotice = feishuRegistrationFinalizeNotice(result);
        if (finalizeNotice.kind === "warnings") {
          showAgentPageNotice(
            t("feishuConnectConfiguredWithWarnings", { warnings: finalizeNotice.warnings.join("; ") }),
            "warning",
            8000,
            agentID,
          );
        } else {
          showAgentPageNotice(t("feishuConnectConfigured"), "success", 5000, agentID);
        }
      } catch (err) {
        if (feishuRegistrationFinalizeClearsPending(err)) {
          updateFeishuPendingRegistrations((current) => {
            const next = { ...current };
            delete next[agentID];
            return next;
          });
        }
        // The server may have saved the binding before the response was lost,
        // or another client may already have consumed the registration.
        await refreshAgentStateRef.current(agentID);
        if (!background) {
          setAgentPageSaveError(errorMessage(err, t("feishuConnectFailed")));
        }
      } finally {
        feishuAutoFinalizeActiveRef.current.delete(registrationID);
        releaseAgentAction(agentID, busyKey);
      }
    },
    [
      claimAgentAction,
      errorMessage,
      isAgentActionBusy,
      releaseAgentAction,
      showAgentPageNotice,
      t,
      updateFeishuPendingRegistrations,
    ],
  );

  useEffect(() => {
    const timers: number[] = [];
    Object.entries(feishuPendingRegistrations).forEach(([agentID, registration]) => {
      const pending = normalizeFeishuPendingRegistration(registration, agentID);
      if (!pending || isAgentActionBusy(agentID) || feishuAutoFinalizeActiveRef.current.has(pending.registration_id)) {
        return;
      }
      const timer = window.setTimeout(() => {
        void completeFeishuPendingRegistration(pending, { background: true });
      }, feishuRegistrationPollDelayMs(pending));
      timers.push(timer);
    });
    return () => {
      timers.forEach((timer) => window.clearTimeout(timer));
    };
  }, [agentActionBusyByAgent, completeFeishuPendingRegistration, feishuPendingRegistrations, isAgentActionBusy]);

  const finalizeVisibleFeishuPendingRegistrations = useCallback(() => {
    Object.entries(feishuPendingRegistrations).forEach(([agentID, registration]) => {
      const pending = normalizeFeishuPendingRegistration(registration, agentID);
      if (!pending || isAgentActionBusy(agentID) || feishuAutoFinalizeActiveRef.current.has(pending.registration_id)) {
        return;
      }
      void completeFeishuPendingRegistration(pending, { background: true });
    });
  }, [completeFeishuPendingRegistration, feishuPendingRegistrations, isAgentActionBusy]);

  useEffect(() => {
    window.addEventListener("focus", finalizeVisibleFeishuPendingRegistrations);
    return () => {
      window.removeEventListener("focus", finalizeVisibleFeishuPendingRegistrations);
    };
  }, [finalizeVisibleFeishuPendingRegistrations]);

  async function startFeishuConnect(item: AgentLike | null | undefined): Promise<void> {
    const agentID = String(item?.id || "").trim();
    if (!agentID || isAgentActionBusy(agentID)) {
      return;
    }
    const busyKey = feishuActionKey(agentID, "connect");
    if (!claimAgentAction(agentID, busyKey)) {
      return;
    }
    setAgentPageSaveError("");
    try {
      const registration = await startFeishuRegistrationRequest(agentID);
      const pending = normalizeFeishuPendingRegistration(registration, agentID);
      if (!pending) {
        throw new Error(t("feishuConnectFailed"));
      }
      updateFeishuPendingRegistrations((current) => ({
        ...current,
        [pending.agent_id]: pending,
      }));
      const connectURL = String(pending.connect_url || "").trim();
      if (connectURL) {
        window.open(connectURL, "_blank", "noopener,noreferrer");
      }
      showAgentPageNotice(t("feishuConnectStarted"), "info", 5000, agentID);
    } catch (err) {
      setAgentPageSaveError(errorMessage(err, t("feishuConnectFailed")));
    } finally {
      releaseAgentAction(agentID, busyKey);
    }
  }

  async function finalizeFeishuConnect(item: AgentLike | null | undefined): Promise<void> {
    const agentID = String(item?.id || "").trim();
    const pending = normalizeFeishuPendingRegistration(feishuPendingRegistrations[agentID], agentID);
    if (!agentID || !pending || isAgentActionBusy(agentID)) {
      return;
    }
    await completeFeishuPendingRegistration(pending, { showPendingNotice: true });
  }

  async function disconnectFeishu(item: AgentLike | null | undefined): Promise<void> {
    const agentID = String(item?.id || "").trim();
    const participantID = String(feishuAgentParticipant(item)?.id || "").trim();
    if (!agentID || !participantID || isAgentActionBusy(agentID)) {
      return;
    }
    const busyKey = feishuActionKey(agentID, "disconnect");
    if (!claimAgentAction(agentID, busyKey)) {
      return;
    }
    setAgentPageSaveError("");
    try {
      await deleteFeishuParticipantRequest(participantID);
      updateFeishuPendingRegistrations((current) => {
        const next = { ...current };
        delete next[agentID];
        return next;
      });
      await refreshAgentStateRef.current(agentID);
      showAgentPageNotice(t("feishuDisconnectConfigured"), "success", 5000, agentID);
    } catch (err) {
      setAgentPageSaveError(errorMessage(err, t("feishuDisconnectFailed")));
      await refreshAgentStateRef.current(agentID);
    } finally {
      releaseAgentAction(agentID, busyKey);
    }
  }

  async function deletePreviewBot(item: AgentLike | null | undefined) {
    if (!item?.id || isAgentActionBusy(item.id)) {
      return false;
    }
    if (!confirmWithFocusRecovery(`${t("agentDelete")} ${item.name}?`)) {
      return false;
    }
    const busyKey = `${item.id}:delete-bot`;
    if (!claimAgentAction(item.id, busyKey)) {
      return false;
    }
    clearAgentOperationError(item);
    try {
      await deleteBotRequest(csgclawParticipantIDForAgent(item));
      await refreshAgents();
      await refreshWorkspaceBootstrap();
      if (item.id === MANAGER_AGENT_ID) {
        await refreshManagerProfile();
      }
      return true;
    } catch (err) {
      setAgentOperationError(item, errorMessage(err, t("agentActionFailed")));
      return false;
    } finally {
      releaseAgentAction(item.id, busyKey);
    }
  }

  async function inviteAgentToRoom(item: AgentLike | null | undefined, options: { silent?: boolean } = {}) {
    if (!activeConversation || isDirectConversation(activeConversation) || !data?.current_user_id || !item?.id) {
      return;
    }
    if (!options.silent) {
      clearAgentOperationError(item);
    }
    try {
      await joinAgentToRoomRequest({
        agent_id: item.id,
        room_id: activeConversation.id,
        inviter_id: data.current_user_id,
        locale,
      });
      await refreshWorkspaceBootstrap();
    } catch (err) {
      if (!options.silent) {
        setAgentOperationError(item, errorMessage(err, t("agentActionFailed")));
      }
    }
  }

  async function createAgentTeam(payload: CreateTeamPayload): Promise<WorkspaceTeam | undefined> {
    if (teamActionBusy || teamAttempt.current?.pending) return;
    const input = JSON.stringify(payload);
    const id = teamAttempt.current?.input === input ? teamAttempt.current.id : createUUID();
    const attempt = { input, id, pending: true };
    teamAttempt.current = attempt;
    setTeamActionBusy(true);
    setTeamActionError("");
    try {
      const created = await createTeamRequest({ ...payload, request_id: id });
      await Promise.allSettled([
        teamsQuery.refetch(),
        refreshWorkspaceBootstrap(),
        ...(payload.template_id ? [refreshAgents()] : []),
      ]);
      const skippedByMember = created.skipped_resources_by_member ?? [];
      if (skippedByMember.length > 0) {
        const resourceLines = skippedByMember.flatMap((member) =>
          member.resources.map((resource) => {
            const label =
              resource.type === "knowledge_base"
                ? t("agentTemplateSkippedKnowledgeBase", { name: resource.name })
                : t("agentTemplateSkippedMCP", { name: resource.name });
            return `${member.member_name}: ${label}`;
          }),
        );
        showNotice({
          message: [t("teamTemplateCreatedWithSkippedResources"), ...resourceLines].join("\n"),
          closeLabel: t("close"),
          tone: "warning",
        });
      }
      teamAttempt.current = null;
      return created;
    } catch (err) {
      const message = localizeAPIError(err, t, t("teamActionFailed"));
      setTeamActionError(message);
      if (payload.template_id) {
        if (apiErrorCode(err) === "team_template_changed") {
          void queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.hubTemplates() });
          void queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.hubTemplate(payload.template_id) });
        }
        showNotice({ message, closeLabel: t("close"), tone: "warning" });
      }
      throw err;
    } finally {
      attempt.pending = false;
      setTeamActionBusy(false);
    }
  }

  async function saveTeamAsTemplate(item: WorkspaceTeam): Promise<boolean> {
    if (!item?.id || teamActionBusy) return false;
    setTeamActionBusy(true);
    setTeamActionError("");
    try {
      const suffix = String(item.id).replace(/[^A-Za-z0-9_-]/g, "-");
      const name = `team-${suffix.slice(0, 19)}`;
      const saved = await saveTeamTemplateRequest(item.id, name, item.title, item.description ?? "");
      await refreshHubTemplates(saved);
      showNotice({ message: t("teamTemplateSaved"), closeLabel: t("close"), tone: "info" });
      return true;
    } catch (err) {
      setTeamActionError(errorMessage(err, t("teamActionFailed")));
      return false;
    } finally {
      setTeamActionBusy(false);
    }
  }

  async function createTeam(): Promise<void> {
    const created = await createAgentTeam({
      title: createTeamTitle.trim() || t("teamNewFallbackTitle"),
      description: createTeamDescription.trim(),
      lead_agent_id: MANAGER_AGENT_ID,
      member_agent_ids: createTeamMemberIDs,
    }).catch(() => undefined);
    if (created) {
      discardTeamCreationDraft();
      closeCreateTeamModal();
      navigatePane({ type: WorkspacePaneTypes.team, id: created.id }, rooms);
    }
  }

  async function saveTeamMembers(): Promise<void> {
    if (!editingTeam?.id || teamActionBusy) {
      return;
    }
    setTeamActionBusy(true);
    setTeamActionError("");
    try {
      await updateTeamRequest(editingTeam.id, {
        title: createTeamTitle.trim() || editingTeam.title,
        description: createTeamDescription.trim(),
        member_agent_ids: createTeamMemberIDs.filter(
          (memberID) => !localIdentitiesMatch(memberID, editingTeam.lead_agent_id),
        ),
      });
      await teamsQuery.refetch();
      await refreshWorkspaceBootstrap();
      closeCreateTeamModal();
    } catch (err) {
      setTeamActionError(errorMessage(err, t("teamActionFailed")));
      throw err;
    } finally {
      setTeamActionBusy(false);
    }
  }

  async function updateTeamDescription(item: WorkspaceTeam, description: string): Promise<boolean> {
    if (teamActionBusy) return false;
    setTeamActionBusy(true);
    setTeamActionError("");
    try {
      await updateTeamRequest(item.id, { description });
      await teamsQuery.refetch();
      return true;
    } catch (err) {
      setTeamActionError(errorMessage(err, t("teamActionFailed")));
      return false;
    } finally {
      setTeamActionBusy(false);
    }
  }

  async function updateTeamGuide(item: WorkspaceTeam, guide: string): Promise<boolean> {
    if (teamActionBusy) return false;
    setTeamActionBusy(true);
    setTeamActionError("");
    try {
      await updateTeamRequest(item.id, { collaboration_guide: guide });
      await teamsQuery.refetch();
      return true;
    } catch (err) {
      setTeamActionError(errorMessage(err, t("teamActionFailed")));
      return false;
    } finally {
      setTeamActionBusy(false);
    }
  }

  async function deleteTeam(item: WorkspaceTeam | null | undefined): Promise<boolean> {
    const teamID = String(item?.id || "").trim();
    if (!teamID || teamActionBusy) {
      return false;
    }
    setTeamActionBusy(true);
    setTeamActionError("");
    try {
      await deleteTeamRequest(teamID);
      await teamsQuery.refetch();
      await refreshWorkspaceBootstrap();
      if (activePane.type === WorkspacePaneTypes.team && activePane.id === teamID) {
        navigatePane({ type: WorkspacePaneTypes.team, id: "" }, rooms, { replace: true });
      }
      return true;
    } catch (err) {
      setTeamActionError(errorMessage(err, t("teamActionFailed")));
      return false;
    } finally {
      setTeamActionBusy(false);
    }
  }

  const batchAddAgentSkills = useCallback(
    async (skillNames: string[], options: AgentSkillInstallOptions = {}) => {
      if (!agentDetailAgentID || agentSkillAddBusy) {
        return false;
      }
      const names = [...new Set(skillNames.map((name) => String(name || "").trim()).filter(Boolean))];
      if (!names.length) {
        return false;
      }
      setAgentSkillAddBusy(true);
      setAgentSkillAddError("");
      try {
        if (options.replace) {
          await batchAddAgentSkillsRequest(agentDetailAgentID, names, options);
          return true;
        }
        const current = new Map(
          (await fetchAgentSkillSummaries(agentDetailAgentID)).map((skill) => [skill.id ?? skill.name, skill]),
        );
        const missing = names.filter((name) => !current.has(name));
        if (missing.length) await batchAddAgentSkillsRequest(agentDetailAgentID, missing);
        for (const name of names) {
          if (current.get(name)?.enabled === false) {
            await setAgentResourceEnabled(agentDetailAgentID, "skill", name, true);
          }
        }
        return true;
      } catch (err) {
        setAgentSkillAddError(errorMessage(err, t("agentSkillAddFailed")));
        return false;
      } finally {
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentSkills(agentDetailAgentID) }),
          invalidateAgentSkillHealth(),
          ...(options.replace
            ? [
                queryClient.invalidateQueries({ queryKey: ["agent-skill-tree", agentDetailAgentID] }),
                queryClient.invalidateQueries({ queryKey: ["agent-skill-file", agentDetailAgentID] }),
              ]
            : []),
        ]);
        setAgentSkillAddBusy(false);
      }
    },
    [agentSkillAddBusy, errorMessage, queryClient, agentDetailAgentID, t],
  );

  const deleteAgentSkill = useCallback(
    async (skill: { id?: string; name?: string | null } | string | null | undefined) => {
      if (!agentDetailAgentID || agentSkillDeleteBusy) {
        return false;
      }
      const rawName = typeof skill === "string" ? skill : String(skill?.id ?? skill?.name ?? "");
      const name = rawName.trim();
      if (!name) {
        return false;
      }
      setAgentSkillDeleteBusy(true);
      setAgentSkillDeleteError("");
      try {
        await deleteAgentSkillRequest(agentDetailAgentID, name);
        await queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentSkills(agentDetailAgentID) });
        invalidateAgentSkillHealth();
        return true;
      } catch (err) {
        setAgentSkillDeleteError(errorMessage(err, t("agentSkillDeleteFailed")));
        return false;
      } finally {
        setAgentSkillDeleteBusy(false);
      }
    },
    [agentSkillDeleteBusy, errorMessage, queryClient, agentDetailAgentID, t],
  );

  const installAgentMCPServers = useCallback(
    async (serverNames: string[]) => {
      if (!agentDetailAgentID || agentMCPAddBusy) {
        return false;
      }
      const names = serverNames.map((name) => String(name || "").trim()).filter(Boolean);
      if (!names.length) {
        return false;
      }
      setAgentMCPAddBusy(true);
      setAgentMCPAddError("");
      setAgentMCPDeleteError("");
      try {
        const view = await batchAddAgentMCPServersRequest(agentDetailAgentID, names, true);
        const mcpServers = cloneMCPServersForDraft(view.servers);
        if (selectedAgentForPageRef.current?.id === agentDetailAgentID) {
          setAgentPageDraft((current) => (current ? { ...current, mcpServers } : current));
          setAgentPageSavedDraft((current) => (current ? { ...current, mcpServers } : current));
        }
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentMCPServers(agentDetailAgentID) }),
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agents() }),
        ]);
        return true;
      } catch (err) {
        setAgentMCPAddError(errorMessage(err, t("agentActionFailed")));
        return false;
      } finally {
        setAgentMCPAddBusy(false);
      }
    },
    [agentMCPAddBusy, errorMessage, queryClient, agentDetailAgentID, t],
  );

  const deleteAgentMCPServer = useCallback(
    async (server: { name?: string | null } | string | null | undefined) => {
      if (!agentDetailAgentID || agentMCPDeleteBusy) {
        return false;
      }
      const rawName = typeof server === "string" ? server : String(server?.name || "");
      const name = rawName.trim();
      if (!name) {
        return false;
      }
      setAgentMCPDeleteBusy(true);
      setAgentMCPAddError("");
      setAgentMCPDeleteError("");
      try {
        const view = await batchDeleteAgentMCPServersRequest(agentDetailAgentID, [name]);
        const mcpServers = cloneMCPServersForDraft(view.servers);
        setAgentPageDraft((current) => (current ? { ...current, mcpServers } : current));
        setAgentPageSavedDraft((current) => (current ? { ...current, mcpServers } : current));
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agentMCPServers(agentDetailAgentID) }),
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.agents() }),
        ]);
        return true;
      } catch (err) {
        setAgentMCPDeleteError(errorMessage(err, t("agentActionFailed")));
        return false;
      } finally {
        setAgentMCPDeleteBusy(false);
      }
    },
    [agentMCPDeleteBusy, errorMessage, queryClient, agentDetailAgentID, t],
  );

  function directConversationForUser(
    userID: string | null | undefined,
    roomList: IMConversation[] = rooms,
    currentUserID: string | null | undefined = data?.current_user_id,
  ): IMConversation | null {
    if (!userID || !currentUserID) {
      return null;
    }
    return (
      roomList.find(
        (room) =>
          isDirectConversation(room) &&
          room.members.some((memberID) => localIdentitiesMatch(memberID, currentUserID)) &&
          room.members.some((memberID) => localIdentitiesMatch(memberID, userID)),
      ) ?? null
    );
  }

  async function openAgentDirectMessage(item: AgentLike | null | undefined): Promise<void> {
    const channelUserID = resolveAgentChannelUserID(item);
    if (!channelUserID || !data?.current_user_id) {
      return;
    }

    clearAgentOperationError(item);
    try {
      let nextData = null;
      let direct = directConversationForUser(channelUserID);
      if (!direct) {
        await createUserRequest({
          id: channelUserID,
          name: String(item?.name || channelUserID),
          role: item?.role || WORKER_AGENT_ROLE,
        });
        nextData = await refreshWorkspaceBootstrap();
        direct = directConversationForUser(
          channelUserID,
          nextData?.rooms ?? rooms,
          nextData?.current_user_id ?? data.current_user_id,
        );
      }

      if (!direct) {
        setAgentOperationError(item, t("agentActionFailed"));
        return;
      }
      const nextRooms = nextData?.rooms ?? rooms;
      selectConversation(direct.id, { rooms: nextRooms });
    } catch (err) {
      setAgentOperationError(item, errorMessage(err, t("agentActionFailed")));
    }
  }

  const selectedAgentAction = selectedAgentForPage?.id ? agentActionBusyByAgent[selectedAgentForPage.id] : undefined;
  const selectedAgentActionBusy = selectedAgentAction?.visible ? selectedAgentAction.busyKey : "";
  const selectedAgentOwnedNotice = selectedAgentForPage?.id ? agentPageNotices[selectedAgentForPage.id] : undefined;
  const selectedAgentPageNotice = selectedAgentOwnedNotice || agentPageNotices[GLOBAL_AGENT_PAGE_NOTICE_KEY];

  return {
    agentActionBusy: selectedAgentActionBusy,
    agentActionBusyKeys,
    agentItems,
    agentsDisplayError,
    cliproxyAuthBusy,
    cliproxyAuthStatuses,
    deletePreviewBot,
    handleMessageAction,
    loginCLIProxyProvider,
    managerAgent,
    managerProfileIncomplete,
    managerRuntimeUnavailable,
    managerRuntimeWarning,
    messageActionBusy,
    messageActionFeedback,
    openAgentDirectMessage,
    notificationAgentItems,
    openCreateAgentModal,
    openCreateCustomAgentModal: () => openCreateAgentModal(null),
    openCreateTeamModal,
    openManageTeamMembers,
    openCreateNotificationParticipantModal,
    openEditAgentModal,
    runningAgentCount,
    runAgentAction,
    refreshAgentState,
    selectModelProvider,
    selectedAgentForPage,
    teams: teamsQuery.data ?? [],
    teamsLoading: teamsQuery.isLoading,
    deleteTeam,
    updateTeamDescription,
    updateTeamGuide,
    workerAgentItems,
    notifierWebhookPublicOrigin,
    agentViewProps: {
      linkedTemplate: hubTemplates.find(
        (template) => template.source?.kind === "local" && template.source_agent_id === selectedAgentForPage?.id,
      ),
      relayPublication,
      item: selectedAgentForPage,
      t,
      locale,
      busyKey: selectedAgentActionBusy,
      error: "",
      draft: agentPageDraft,
      savedDraft: agentPageSavedDraft,
      hasUnsavedChanges: agentPageHasUnsavedChanges,
      hasUnsavedDescription: Boolean(dirtyDescriptionAgentID && dirtyDescriptionAgentID === selectedAgentForPage?.id),
      onDescriptionDirtyChange,
      models: agentPageModelOptions.map((option) => option.modelID),
      modelOptions: agentPageModelOptions,
      modelProviders: agentPageModelProviders,
      modelBusy: agentPageModelBusy,
      modelError: agentPageModelError,
      modelDirectory: agentPageModelDirectory ?? null,
      modelSaveBlocked: agentPageModelSaveBlocked,
      modelSaveError:
        modelSaveFailure &&
        modelSaveFailure.agentID === selectedAgentForPage?.id &&
        modelSaveFailure.requestKey === modelRequestKey(agentPageDraft) &&
        modelSaveFailure.modelID === agentPageDraft?.model_id
          ? modelSaveFailure.message
          : undefined,
      onRetryModels: () => {
        if (modelProviderConfigUsesOpenCSG(agentPageDraft) && !requireOpenCSGAuthentication()) {
          return;
        }
        retryAgentPageModels();
      },
      saving: agentPageBusy,
      publishBusy: agentPagePublishBusy,
      publishDisabled: !openCSGAuthenticated,
      publishError: agentPagePublishError,
      saveError: agentPageError,
      saveBillingURL: agentPageBillingURL,
      notice: selectedAgentPageNotice?.message || "",
      noticeTone: selectedAgentPageNotice?.tone || "warning",
      onDismissNotice: () => clearAgentPageNotice(selectedAgentOwnedNotice ? selectedAgentForPage?.id : null),
      feishuConnectBusy: selectedAgentActionBusy.includes(`:${FEISHU_CHANNEL_ACTION}:`) ? selectedAgentActionBusy : "",
      feishuPendingRegistration: selectedFeishuPendingRegistration,
      authStatuses: cliproxyAuthStatuses,
      authBusyProvider: cliproxyAuthBusy,
      notifierWebhookPublicOrigin,
      onRefreshSkills: resourceLists.skills.query.refetch,
      skillContinuation: resourceLists.skills.continuation,
      mcpContinuation: resourceLists.mcp.continuation,
      knowledgeContinuation: resourceLists.knowledge.continuation,
      knowledgeListError: resourceLists.knowledge.query.error
        ? errorMessage(resourceLists.knowledge.query.error, t("resourcesMCPLoadFailed"))
        : "",
      mcpListError: resourceLists.mcp.query.error
        ? errorMessage(resourceLists.mcp.query.error, t("resourcesMCPLoadFailed"))
        : "",
      skillAddBusy: agentSkillAddBusy,
      skillAddError: agentSkillAddError,
      skillDeleteBusy: agentSkillDeleteBusy,
      skillDeleteError: agentSkillDeleteError,
      mcpServers: resourceLists.mcp.items,
      knowledgeServers: resourceLists.knowledge.items,
      resourceAuthenticated: openCSGAuthenticated,
      mcpSourceBusyNames: agentMCPSourceBusyNames,
      mcpSourceUnavailableNames: new Set(
        Object.entries(agentMCPSourceStatuses)
          .filter(([, status]) => !status.sourceAvailable)
          .map(([name]) => name),
      ),
      mcpSourceSyncBusyName: agentMCPSourceSyncBusyName,
      mcpUpdateAvailableNames: new Set(
        Object.entries(agentMCPSourceStatuses)
          .filter(([, status]) => status.agentUpdateAvailable || status.updateAvailable)
          .map(([name]) => name),
      ),
      mcpAddBusy: agentMCPAddBusy,
      mcpAddError: agentMCPAddError,
      mcpDeleteBusy: agentMCPDeleteBusy,
      mcpDeleteError: agentMCPDeleteError,
      resourceBusy: resourceEnablement.busy,
      resourceError: resourceEnablement.error,
      onRetryResource: resourceEnablement.retry,
      onSetResourceEnabled: resourceEnablement.setEnabled,
      skills: resourceLists.skills.items,
      skillsLoading: resourceLists.skills.query.isLoading,
      skillsError: agentSkillsError,
      workspaceSupported: Boolean(selectedAgentForPage),
      directoryPickerAvailable: bootstrapConfig?.directory_picker_available !== false,
      onDraftChange: setAgentPageDraft,
      onSave: saveAgentPage,
      onMetadataSave: saveAgentPageMetadata,
      onGenerateDescription: generateAgentPageDescription,
      onMemoryChange: async () => {
        const agentID = String(selectedAgentForPage?.id ?? "").trim();
        if (agentID) {
          await refreshAgentState(agentID);
        }
      },
      onPublish: publishAgentPage,
      onPublishLogin: () => {
        requireOpenCSGAuthentication();
      },
      onProviderLogin: loginCLIProxyProvider,
      onRequireOpenCSGAuth: requireOpenCSGAuthentication,
      onStart: (item: AgentLike | null | undefined) => runAgentAction(item, "start"),
      onStop: (item: AgentLike | null | undefined) => runAgentAction(item, "stop"),
      onRecreate: (item: AgentLike | null | undefined) => runAgentAction(item, "recreate"),
      onUpgrade: (item: AgentLike | null | undefined) => runAgentAction(item, "upgrade"),
      onDelete: (item: AgentLike | null | undefined) => runAgentAction(item, "delete"),
      onCheckDelete: checkAgentDelete,
      onPermanentDelete: confirmPermanentDeletion,
      onInvite: inviteAgentToRoom,
      onOpenDM: openAgentDirectMessage,
      onStartFeishuConnect: startFeishuConnect,
      onFinalizeFeishuConnect: finalizeFeishuConnect,
      onDisconnectFeishu: disconnectFeishu,
      onAddSkills: batchAddAgentSkills,
      onDeleteSkill: deleteAgentSkill,
      onInstallMCPServers: installAgentMCPServers,
      onDeleteMCPServer: deleteAgentMCPServer,
      onUpdateMCPServer: updateAgentMCPServerSource,
      teamActionBusy,
      teamActionError,
      onCreateTeam: createAgentTeam,
    },
    computerViewProps: {
      t,
      agents: agentItems,
      activeAgentID: activePane.type === WorkspacePaneTypes.agent ? activePane.id : "",
      busyKeys: agentActionBusyKeys,
      onCreateAgent: openCreateAgentModal,
      onStartAgent: (item: AgentLike | null | undefined) => runAgentAction(item, "start"),
    },
    requestAgentEditExit,
    agentEditExitDialogProps: {
      open: agentEditExitOpen,
      onContinue: () => finishAgentEditExit(false),
      onDiscard: () => finishAgentEditExit(true),
      onCloseAutoFocus: restoreAgentEditExitFocus,
      t,
    },
    agentProfileModalProps:
      showAgentModal && agentDraft
        ? {
            t,
            locale,
            agentModalMode,
            agentCreateBotKind,
            agentCreateMode,
            agentInitializing,
            creationWizard: true,
            creationResources,
            onCreationResourcesChange: setCreationResources,
            draftExit:
              agentModalMode === "create"
                ? {
                    content: () => {
                      const { draft, needsCredentials } = agentCreationDraftContent();
                      return { filled: Boolean(draft) || needsCredentials, needsCredentials };
                    },
                    save: saveAgentCreationDraft,
                    discard: discardAgentCreationDraft,
                  }
                : undefined,
            openCSGAuthenticated,
            onAgentCreateBotKindChange: setAgentCreateBotKind,
            editingAgent,
            agentDraft,
            onAgentDraftChange: setAgentDraft,
            onAgentModelsReset: resetAgentModels,
            hubTemplates: hubTemplates.filter((template) => template.template_type !== "team"),
            bootstrapConfig: agentModalBootstrapConfig || bootstrapConfig,
            managerAgent,
            agentModels: agentModelOptions.map((option) => option.modelID),
            agentModelOptions,
            modelProviders: agentModelProviders,
            agentModelBusy,
            authStatuses: cliproxyAuthStatuses,
            authBusyProvider: cliproxyAuthBusy,
            notifierWebhookPublicOrigin,
            onProviderLogin: loginCLIProxyProvider,
            onRequireOpenCSGAuth: requireOpenCSGAuthentication,
            agentError,
            agentBillingURL,
            agentProgress,
            agentBusy,
            runtimeInstallBusy,
            runtimeInstallError,
            runtimeInstallation,
            onClose: closeAgentModal,
            onBrowseTemplates: onBrowseTemplates
              ? () => {
                  closeAgentModal();
                  onBrowseTemplates();
                }
              : undefined,
            onInstallRuntime: installRuntimeFromAgentModal,
            onSave: saveAgent,
          }
        : null,
    createTeamModalProps: showCreateTeamModal
      ? {
          t,
          mode: editingTeam ? ("edit" as const) : ("create" as const),
          candidates: createTeamCandidates,
          lockedTeamMemberIDs: lockedTeamMemberID ? [lockedTeamMemberID] : [],
          teamTitle: createTeamTitle,
          onTeamTitleChange: setCreateTeamTitle,
          teamDescription: createTeamDescription,
          onTeamDescriptionChange: setCreateTeamDescription,
          teamMemberIDs: createTeamMemberIDs,
          onTeamMemberIDsChange: setCreateTeamMemberIDs,
          submitError: teamActionError,
          teamActionBusy,
          onClose: closeCreateTeamModal,
          draftExit: editingTeam
            ? undefined
            : {
                content: () => ({ filled: Boolean(teamCreationDraftContent()) }),
                save: saveTeamCreationDraft,
                discard: discardTeamCreationDraft,
              },
          onCreate: editingTeam ? saveTeamMembers : createTeam,
        }
      : null,
    createAgentTeam,
    saveTeamAsTemplate,
  };
}

function matchingTeamCandidateID(identity: string | null | undefined, candidateIDs: readonly string[]): string {
  const normalizedIdentity = String(identity || "").trim();
  if (!normalizedIdentity) {
    return "";
  }
  return (
    candidateIDs.find((candidateID) => localIdentitiesMatch(candidateID, normalizedIdentity)) || normalizedIdentity
  );
}

function teamSelectionMemberIDs(team: WorkspaceTeam, candidateIDs: readonly string[]): string[] {
  return Array.from(
    new Set(
      teamMemberIDs(team)
        .map((memberID) => matchingTeamCandidateID(memberID, candidateIDs))
        .filter(Boolean),
    ),
  );
}

function csgclawParticipantIDForAgent(item: AgentLike): string {
  const participant = item.participants?.find(
    (candidate) => String(candidate?.channel || "").trim() === "csgclaw" && String(candidate?.id || "").trim(),
  );
  return String(participant?.id || item.id || "").trim();
}
