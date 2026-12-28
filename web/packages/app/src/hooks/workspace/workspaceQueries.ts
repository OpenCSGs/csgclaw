import { useCallback, useEffect, useMemo, useRef } from "react";
import { queryOptions, useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import type { QueryClient, UseQueryResult } from "@tanstack/react-query";
import { fetchAgentProfileModels, fetchAgentWorkspace, fetchAgentWorkspaceFile, fetchAgents } from "@/api/agents";
import type { AgentProfileModelRequest } from "@/api/agents";
import { fetchBootstrap, fetchBootstrapConfig, fetchRuntimeImages, fetchVersion } from "@/api/app";
import type { FetchVersionOptions } from "@/api/app";
import { fetchMCPServers, fetchRemoteMCPServersPage } from "@/api/mcp";
import type { RemoteMCPServersPage } from "@/api/mcp";
import { fetchRemoteKnowledgeBases } from "@/api/knowledgeBases";
import type { RemoteKnowledgeBasePage } from "@/models/knowledgeBases";
import { fetchHubTemplate, fetchHubTemplates, fetchHubWorkspace, fetchHubWorkspaceFile } from "@/api/hub";
import { fetchModelProviders } from "@/api/modelProviders";
import { fetchRemoteSkillsPage, fetchSkillFile, fetchSkills, fetchSkillTree } from "@/api/skills";
import type { RemoteSkillsPage } from "@/api/skills";
import { fetchManagerProfile } from "@/api/agents";
import {
  agentRuntimeAvailabilityExpiresAt,
  agentRuntimeAvailabilityState,
  isAgentRuntimeStartupPending,
  isAgentRunning,
  isManagerAgent,
  modelRequestKey,
  normalizeRuntimeImageMap,
  normalizeRuntimeKind,
  normalizeRuntimeOptionSchemaMap,
  parseJSONMap,
} from "@/models/agents";
import type {
  AgentLike,
  AgentProfileLike,
  AgentProfileModelsResponse,
  JSONRecord,
  RuntimeBootstrapConfig,
} from "@/models/agents";
import { normalizeIMData } from "@/models/conversations";
import type { IMData } from "@/models/conversations";
import type { HubTemplate, HubWorkspaceFile, HubWorkspaceListing } from "@/models/hubWorkspace";
import type { ModelProviderCatalog } from "@/models/modelProviders";
import type { SkillFile, SkillSummary, SkillTree } from "@/models/skillhub";
import type { WorkspaceFile, WorkspaceListing } from "@/models/workspace";
import type { UpgradeStatus } from "@/models/upgradeStatus";
import { fetchPlatformUpgradeStatus } from "@/shared/platform/updatePort";

const WORKSPACE_QUERY_SCOPE = "workspace";
export const WORKSPACE_AGENTS_STARTUP_POLL_INTERVAL_MS = 1_500;
// The manager can become ready before configured workers finish restoring.
// Keep refreshing the complete roster at a lower rate during the startup window.
export const WORKSPACE_AGENTS_SETTLE_POLL_INTERVAL_MS = 5_000;
export const WORKSPACE_AGENTS_STARTUP_POLL_WINDOW_MS = 120_000;
export const WORKSPACE_MCP_PROBE_REFETCH_INTERVAL_MS = 500;
const WORKSPACE_AGENTS_AVAILABILITY_MIN_REFETCH_MS = 1_000;
const WORKSPACE_AGENTS_UNKNOWN_REFETCH_MS = 1_000;

export function workspaceAgentsStartupRefetchInterval(
  items: AgentLike[] | undefined,
  elapsedMs: number,
): number | false {
  if (elapsedMs >= WORKSPACE_AGENTS_STARTUP_POLL_WINDOW_MS) {
    return false;
  }
  const manager = items?.find(isManagerAgent);
  const restorePending = (items ?? []).some(isAgentRuntimeStartupPending);
  if (!manager || !isAgentRunning(manager) || restorePending) {
    return WORKSPACE_AGENTS_STARTUP_POLL_INTERVAL_MS;
  }
  return WORKSPACE_AGENTS_SETTLE_POLL_INTERVAL_MS;
}

export function workspaceAgentsAvailabilityRefetchInterval(
  items: AgentLike[] | undefined,
  nowMs = Date.now(),
): number | false {
  let earliestExpiry: number | null = null;
  for (const item of items ?? []) {
    const availabilityState = agentRuntimeAvailabilityState(item);
    if (!availabilityState || availabilityState === "not_applicable") {
      continue;
    }
    const expiresAt = agentRuntimeAvailabilityExpiresAt(item);
    if (availabilityState === "unknown" && expiresAt == null) {
      return WORKSPACE_AGENTS_UNKNOWN_REFETCH_MS;
    }
    if (expiresAt == null || (earliestExpiry != null && expiresAt >= earliestExpiry)) {
      continue;
    }
    earliestExpiry = expiresAt;
  }
  if (earliestExpiry == null) {
    return false;
  }
  return Math.max(WORKSPACE_AGENTS_AVAILABILITY_MIN_REFETCH_MS, earliestExpiry - nowMs);
}

export function workspaceAgentsRefetchInterval(
  items: AgentLike[] | undefined,
  startupElapsedMs: number,
  nowMs = Date.now(),
): number | false {
  const startupDelay = workspaceAgentsStartupRefetchInterval(items, startupElapsedMs);
  const availabilityDelay = workspaceAgentsAvailabilityRefetchInterval(items, nowMs);
  if (startupDelay === false) {
    return availabilityDelay;
  }
  if (availabilityDelay === false) {
    return startupDelay;
  }
  return Math.min(startupDelay, availabilityDelay);
}

export const workspaceQueryKeys = {
  bootstrap: () => [WORKSPACE_QUERY_SCOPE, "bootstrap"] as const,
  bootstrapConfig: () => [WORKSPACE_QUERY_SCOPE, "bootstrap-config"] as const,
  agentRuntimes: () => [WORKSPACE_QUERY_SCOPE, "agent-runtimes"] as const,
  managerProfile: () => [WORKSPACE_QUERY_SCOPE, "manager-profile"] as const,
  agents: () => [WORKSPACE_QUERY_SCOPE, "agents"] as const,
  teams: () => [WORKSPACE_QUERY_SCOPE, "teams"] as const,
  scheduledTasks: () => [WORKSPACE_QUERY_SCOPE, "scheduled-tasks"] as const,
  modelProviders: () => [WORKSPACE_QUERY_SCOPE, "model-providers"] as const,
  runtimeImages: () => [WORKSPACE_QUERY_SCOPE, "runtime-images"] as const,
  hubTemplates: () => [WORKSPACE_QUERY_SCOPE, "hub-templates"] as const,
  hubTemplatesLocal: () => [WORKSPACE_QUERY_SCOPE, "hub-templates", "local"] as const,
  hubTemplatesRemote: (officialAndOwned = false) =>
    officialAndOwned
      ? ([WORKSPACE_QUERY_SCOPE, "hub-templates", "remote", "official-and-owned"] as const)
      : ([WORKSPACE_QUERY_SCOPE, "hub-templates", "remote"] as const),
  mcpServers: () => [WORKSPACE_QUERY_SCOPE, "mcp-servers"] as const,
  remoteMCPServers: (search: string | null | undefined = "") =>
    [WORKSPACE_QUERY_SCOPE, "remote-mcp-servers", String(search || "").trim()] as const,
  knowledgeBasesScope: () => [WORKSPACE_QUERY_SCOPE, "knowledge-bases"] as const,
  knowledgeBases: (search: string | null | undefined = "") =>
    [...workspaceQueryKeys.knowledgeBasesScope(), String(search || "").trim()] as const,
  hubTemplate: (templateID: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "hub-template", templateID || ""] as const,
  hubWorkspaceScope: (templateID: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "hub-workspace", templateID || ""] as const,
  hubWorkspace: (templateID: string | null | undefined, workspacePath: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "hub-workspace", templateID || "", workspacePath || ""] as const,
  hubWorkspaceFileScope: (templateID: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "hub-workspace-file", templateID || ""] as const,
  hubWorkspaceFile: (templateID: string | null | undefined, workspacePath: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "hub-workspace-file", templateID || "", workspacePath || ""] as const,
  officialSkills: (search: string | null | undefined = "") =>
    [WORKSPACE_QUERY_SCOPE, "official-skills", String(search || "").trim()] as const,
  skills: () => [WORKSPACE_QUERY_SCOPE, "skills"] as const,
  skillTreeScope: () => [WORKSPACE_QUERY_SCOPE, "skill-tree"] as const,
  skillTree: (path: string | null | undefined) => [...workspaceQueryKeys.skillTreeScope(), path || ""] as const,
  skillFileScope: () => [WORKSPACE_QUERY_SCOPE, "skill-file"] as const,
  skillFile: (path: string | null | undefined) => [...workspaceQueryKeys.skillFileScope(), path || ""] as const,
  agentWorkspaceScope: (agentID: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-workspace", agentID || ""] as const,
  agentWorkspace: (agentID: string | null | undefined, workspacePath: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-workspace", agentID || "", workspacePath || ""] as const,
  agentWorkspaceFileScope: (agentID: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-workspace-file", agentID || ""] as const,
  agentWorkspaceFile: (agentID: string | null | undefined, workspacePath: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-workspace-file", agentID || "", workspacePath || ""] as const,
  agentSkills: (agentID: string | null | undefined) => [WORKSPACE_QUERY_SCOPE, "agent-skills", agentID || ""] as const,
  agentSkillHealth: () => [WORKSPACE_QUERY_SCOPE, "agent-skill-health"] as const,
  agentMCPServers: (agentID: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-mcp-servers", agentID || ""] as const,
  agentMCPServerSource: (agentID: string | null | undefined, name: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-mcp-server-source", agentID || "", name || ""] as const,
  agentProfileModels: (requestKey: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "agent-profile-models", requestKey || ""] as const,
  cliProxyAuthStatus: (provider: string | null | undefined) =>
    [WORKSPACE_QUERY_SCOPE, "cliproxy-auth-status", provider || ""] as const,
  authStatus: () => [WORKSPACE_QUERY_SCOPE, "auth-status"] as const,
  appVersion: () => [WORKSPACE_QUERY_SCOPE, "app-version"] as const,
  upgradeStatus: () => [WORKSPACE_QUERY_SCOPE, "upgrade-status"] as const,
};

// Single write contract for the split Hub caches. Every list mutation rebuilds the
// merged view from the two source caches, applies the updater, then writes each
// source back to its own array key. Keeping this in one place prevents writers from
// targeting a merged key that no longer holds data, and keeps every entry under the
// shared hub-templates prefix an array so prefix-matched updates stay type-safe.
type HubTemplatesCacheWriteOptions = {
  // A mutation that only changes one row must not make the whole list look freshly
  // fetched. Full refreshes opt out and get a new timestamp.
  preserveUpdatedAt?: boolean;
  // A partial result (for example "the template I just published") must never seed
  // a list that has not loaded yet, otherwise the first load is skipped as fresh.
  createMissing?: boolean;
};

function writeHubTemplateList(
  queryClient: QueryClient,
  key: readonly unknown[],
  items: HubTemplate[],
  options: HubTemplatesCacheWriteOptions,
): void {
  const state = queryClient.getQueryState<HubTemplate[]>(key);
  if (state?.data === undefined && options.createMissing !== true) return;
  const updatedAt = options.preserveUpdatedAt !== false && state?.data !== undefined ? state.dataUpdatedAt : undefined;
  queryClient.setQueryData<HubTemplate[]>(key, items, updatedAt ? { updatedAt } : undefined);
}

// Use for an optimistic row update/removal on any already-loaded list cache. It
// deliberately does nothing when the cache is absent: the subsequent mount must do
// its normal full fetch instead of trusting a partial result.
export function updateLoadedHubTemplateList(
  queryClient: QueryClient,
  key: readonly unknown[],
  updater: (current: HubTemplate[]) => HubTemplate[],
): void {
  const state = queryClient.getQueryState<HubTemplate[]>(key);
  if (state?.data === undefined) return;
  const updatedAt = state.dataUpdatedAt;
  queryClient.setQueryData<HubTemplate[]>(
    key,
    (current) => updater(current ?? []),
    updatedAt ? { updatedAt } : undefined,
  );
}

export function updateHubTemplatesCache(
  queryClient: QueryClient,
  updater: (current: HubTemplate[] | undefined) => HubTemplate[] | undefined,
  options: HubTemplatesCacheWriteOptions = {},
): void {
  const localKey = workspaceQueryKeys.hubTemplatesLocal();
  const remoteDefaultKey = workspaceQueryKeys.hubTemplatesRemote(false);
  const local = queryClient.getQueryData<HubTemplate[]>(localKey);
  const remote = queryClient.getQueryData<HubTemplate[]>(remoteDefaultKey);
  const current = local !== undefined || remote !== undefined ? [...(local ?? []), ...(remote ?? [])] : undefined;
  const next = updater(current);
  if (next === undefined) return;
  writeHubTemplateList(
    queryClient,
    localKey,
    next.filter((item) => item.source?.kind !== "remote"),
    options,
  );
  writeHubTemplateList(
    queryClient,
    remoteDefaultKey,
    next.filter((item) => item.source?.kind === "remote"),
    options,
  );
  void queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.hubTemplatesRemote(true) });
}

export async function fetchWorkspaceBootstrapData(): Promise<IMData> {
  const data = normalizeIMData(await fetchBootstrap()) as IMData;
  return { ...data, rooms: data.rooms.map((room) => ({ ...room, historyLoaded: false })) };
}

export async function fetchWorkspaceBootstrapConfig(): Promise<RuntimeBootstrapConfig> {
  const payload = await fetchBootstrapConfig();
  return {
    ...payload,
    manager_runtime:
      payload.manager_runtime && typeof payload.manager_runtime === "object"
        ? {
            ...payload.manager_runtime,
            name: normalizeRuntimeKind(payload.manager_runtime.name),
            sandbox_enabled: false,
            installed: payload.manager_runtime.installed !== false,
          }
        : null,
    runtime_kind: normalizeRuntimeKind(payload.runtime_kind),
    supported_runtime_kinds: Array.isArray(payload.supported_runtime_kinds)
      ? payload.supported_runtime_kinds
          .map((item) => normalizeRuntimeKind(item))
          .filter((item, index, array) => item && array.indexOf(item) === index)
      : [],
    runtime_default_images: normalizeRuntimeImageMap(payload.runtime_default_images),
    runtime_option_schemas: normalizeRuntimeOptionSchemaMap(payload.runtime_option_schemas),
  };
}

export async function fetchWorkspaceRuntimeImages(): Promise<string[]> {
  const payload = await fetchRuntimeImages();
  if (!Array.isArray(payload)) {
    return [];
  }
  const seen = new Set<string>();
  const images: string[] = [];
  for (const item of payload) {
    const image = String(item ?? "").trim();
    if (!image || seen.has(image)) {
      continue;
    }
    seen.add(image);
    images.push(image);
  }
  return images;
}

export async function fetchWorkspaceAppVersion(options: FetchVersionOptions = {}): Promise<string> {
  const payload = await fetchVersion(options);
  const version = typeof payload?.version === "string" ? payload.version.trim() : "";
  return version || "dev";
}

export async function fetchWorkspaceUpgradeStatus(): Promise<UpgradeStatus | null> {
  return fetchPlatformUpgradeStatus();
}

export async function fetchWorkspaceAgentProfileModels(
  draft: (AgentProfileModelRequest & { headersText?: string }) | null | undefined,
): Promise<AgentProfileModelsResponse> {
  if (!draft?.provider) {
    return { models: [] };
  }
  return fetchAgentProfileModels({
    ...draft,
    headers: parseJSONMap(draft.headersText),
  });
}

export function workspaceBootstrapQueryOptions() {
  return queryOptions({
    queryKey: workspaceQueryKeys.bootstrap(),
    queryFn: async ({ client }) => {
      const next = await fetchWorkspaceBootstrapData();
      const cached = client.getQueryData<IMData>(workspaceQueryKeys.bootstrap());
      if (!cached || cached.current_user_id !== next.current_user_id) return next;
      const rooms = new Map(cached.rooms.map((room) => [room.id, room]));
      return {
        ...next,
        rooms: next.rooms.map((room) => {
          const old = rooms.get(room.id);
          return old?.historyLoaded ? { ...room, historyLoaded: true, messages: old.messages } : room;
        }),
      };
    },
  });
}

export function useWorkspaceBootstrapQuery(): UseQueryResult<IMData> {
  return useQuery(workspaceBootstrapQueryOptions());
}

export function useWorkspaceBootstrapConfigQuery(): UseQueryResult<RuntimeBootstrapConfig> {
  return useQuery<RuntimeBootstrapConfig>({
    queryKey: workspaceQueryKeys.bootstrapConfig(),
    queryFn: fetchWorkspaceBootstrapConfig,
  });
}

export function useWorkspaceManagerProfileQuery(): UseQueryResult<AgentProfileLike> {
  return useQuery<AgentProfileLike>({
    queryKey: workspaceQueryKeys.managerProfile(),
    queryFn: fetchManagerProfile,
    retry: 0,
  });
}

export function useWorkspaceAgentsQuery(): UseQueryResult<AgentLike[]> {
  const startupPollStartedAtRef = useRef(Date.now());
  return useQuery<AgentLike[]>({
    queryKey: workspaceQueryKeys.agents(),
    queryFn: () => fetchAgents(),
    refetchInterval: (query) =>
      workspaceAgentsRefetchInterval(query.state.data, Date.now() - startupPollStartedAtRef.current),
  });
}

export function useWorkspaceModelProvidersQuery(): UseQueryResult<ModelProviderCatalog> {
  return useQuery<ModelProviderCatalog>({
    queryKey: workspaceQueryKeys.modelProviders(),
    queryFn: ({ signal }) => fetchModelProviders(signal),
    // The catalog returns immediately while the server refreshes account usage.
    refetchInterval: 10_000,
  });
}

export function useWorkspaceRuntimeImagesQuery(): UseQueryResult<string[]> {
  return useQuery<string[]>({
    queryKey: workspaceQueryKeys.runtimeImages(),
    queryFn: fetchWorkspaceRuntimeImages,
    retry: 0,
  });
}

// The template list is a slowly-changing catalog. Keep it fresh for five
// minutes so re-entering the tab renders from cache without a visible refresh;
// stale lists still refresh on window focus / visibility, or via the manual button.
const HUB_TEMPLATES_STALE_MS = 300_000;

export function useWorkspaceHubTemplatesQuery(
  options: { enabled?: boolean; refreshWhenVisible?: boolean; officialAndOwned?: boolean } = {},
): UseQueryResult<HubTemplate[]> {
  const queryClient = useQueryClient();
  const enabled = options.enabled !== false;
  const refreshWhenVisible = enabled && options.refreshWhenVisible === true;
  const officialAndOwned = options.officialAndOwned === true;
  const refreshInFlightRef = useRef(false);
  // Local and community templates are separate queries so each source keeps its
  // own native freshness (dataUpdatedAt). The merged list is derived at render
  // time, never cached, so no out-of-band timestamp can collide with the
  // prefix-matched array writes in the hub controller or the env-reset predicate.
  const localKey = useMemo(() => workspaceQueryKeys.hubTemplatesLocal(), []);
  const remoteKey = useMemo(() => workspaceQueryKeys.hubTemplatesRemote(officialAndOwned), [officialAndOwned]);
  const localQuery = useQuery<HubTemplate[]>({
    queryKey: localKey,
    queryFn: async () => {
      const payload = await fetchHubTemplates("local");
      return Array.isArray(payload) ? payload : [];
    },
    staleTime: HUB_TEMPLATES_STALE_MS,
    refetchOnWindowFocus: false,
    retry: false,
    enabled,
  });
  const remoteQuery = useQuery<HubTemplate[]>({
    queryKey: remoteKey,
    queryFn: async () => {
      const payload = await fetchHubTemplates("remote", officialAndOwned);
      return Array.isArray(payload) ? payload : [];
    },
    staleTime: HUB_TEMPLATES_STALE_MS,
    refetchOnWindowFocus: false,
    retry: false,
    enabled,
  });
  const localData = localQuery.data;
  const remoteData = remoteQuery.data;
  const data = useMemo(() => {
    if (localData === undefined && remoteData === undefined) return undefined;
    const seen = new Set<string>();
    return [...(localData ?? []), ...(remoteData ?? [])].filter((item) => {
      const id = item.id ?? "";
      if (seen.has(id)) return false;
      seen.add(id);
      return true;
    });
  }, [localData, remoteData]);
  const isFetching = localQuery.isFetching || remoteQuery.isFetching;
  const isError = localQuery.isError || remoteQuery.isError;
  const isPending = data === undefined;
  const isSuccess = !isError && !isPending;
  const localRefetch = localQuery.refetch;
  const remoteRefetch = remoteQuery.refetch;
  const refetch = useCallback(async () => {
    await Promise.all([localRefetch({ cancelRefetch: false }), remoteRefetch({ cancelRefetch: false })]);
  }, [localRefetch, remoteRefetch]);
  useEffect(() => {
    if (!refreshWhenVisible) return;
    const staleSource = (key: readonly unknown[]) => {
      const state = queryClient.getQueryState(key);
      if (!state || state.fetchStatus === "fetching") return false;
      // The initial mount fetch is still warming up; do not duplicate it.
      if (state.status === "pending" && state.dataUpdatedAt === 0) return false;
      return (
        state.isInvalidated || state.dataUpdatedAt === 0 || Date.now() - state.dataUpdatedAt >= HUB_TEMPLATES_STALE_MS
      );
    };
    const refreshWhenStale = () => {
      if (document.visibilityState === "hidden") return;
      if (refreshInFlightRef.current) return;
      const localStale = staleSource(localKey);
      const remoteStale = staleSource(remoteKey);
      if (!localStale && !remoteStale) return;
      refreshInFlightRef.current = true;
      void Promise.all([
        localStale ? localRefetch({ cancelRefetch: false }).catch(() => undefined) : Promise.resolve(),
        remoteStale ? remoteRefetch({ cancelRefetch: false }).catch(() => undefined) : Promise.resolve(),
      ]).finally(() => {
        refreshInFlightRef.current = false;
      });
    };
    // React Query's own focus manager only listens to visibilitychange; Electron
    // can regain focus without it, so keep one stale-only window focus path.
    // The mount call is also stale-only: a fresh list renders without a request.
    window.addEventListener("focus", refreshWhenStale);
    document.addEventListener("visibilitychange", refreshWhenStale);
    refreshWhenStale();
    return () => {
      window.removeEventListener("focus", refreshWhenStale);
      document.removeEventListener("visibilitychange", refreshWhenStale);
    };
  }, [queryClient, localRefetch, remoteRefetch, refreshWhenVisible, localKey, remoteKey]);
  return {
    data,
    dataUpdatedAt: Math.max(localQuery.dataUpdatedAt, remoteQuery.dataUpdatedAt),
    error: localQuery.error ?? remoteQuery.error,
    errorUpdatedAt: Math.max(localQuery.errorUpdatedAt, remoteQuery.errorUpdatedAt),
    failureCount: localQuery.failureCount + remoteQuery.failureCount,
    failureReason: localQuery.failureReason ?? remoteQuery.failureReason,
    fetchStatus: isFetching ? "fetching" : "idle",
    isError,
    isFetched: localQuery.isFetched || remoteQuery.isFetched,
    isFetchedAfterMount: localQuery.isFetchedAfterMount || remoteQuery.isFetchedAfterMount,
    isFetching,
    isLoading: isPending && isFetching,
    isLoadingError: isError && isPending,
    isPending,
    isPlaceholderData: false,
    isRefetchError: isError && !isPending,
    isRefetching: isFetching && !isPending,
    isSuccess,
    isStale: localQuery.isStale || remoteQuery.isStale,
    status: isError ? "error" : isPending ? "pending" : "success",
    refetch,
  } as unknown as UseQueryResult<HubTemplate[]>;
}

export function useWorkspaceMCPServersQuery(options: { enabled?: boolean } = {}): UseQueryResult<JSONRecord> {
  return useQuery<JSONRecord>({
    queryKey: workspaceQueryKeys.mcpServers(),
    queryFn: fetchMCPServers,
    enabled: options.enabled !== false,
    refetchInterval: (query) => workspaceMCPServersRefetchInterval(query.state.data),
  });
}

export function workspaceMCPServersRefetchInterval(payload: JSONRecord | undefined): number | false {
  return payload?.probes_pending === true ? WORKSPACE_MCP_PROBE_REFETCH_INTERVAL_MS : false;
}

export function useWorkspaceKnowledgeBasesQuery(search = "", options: { enabled?: boolean } = {}) {
  const normalizedSearch = String(search || "").trim();
  return useInfiniteQuery<RemoteKnowledgeBasePage>({
    queryKey: workspaceQueryKeys.knowledgeBases(normalizedSearch),
    queryFn: ({ pageParam }) =>
      fetchRemoteKnowledgeBases(normalizedSearch, typeof pageParam === "number" ? pageParam : Number(pageParam) || 1),
    initialPageParam: 1,
    getNextPageParam: (lastPage) => lastPage.nextPage,
    enabled: Boolean(options.enabled),
    retry: 0,
  });
}

export function useWorkspaceRemoteMCPServersQuery(search = "", options: { enabled?: boolean } = {}) {
  const normalizedSearch = String(search || "").trim();
  return useInfiniteQuery<RemoteMCPServersPage>({
    queryKey: workspaceQueryKeys.remoteMCPServers(normalizedSearch),
    queryFn: ({ pageParam }) =>
      fetchRemoteMCPServersPage(typeof pageParam === "number" ? pageParam : Number(pageParam) || 1, normalizedSearch),
    initialPageParam: 1,
    getNextPageParam: (lastPage) => lastPage.nextPage ?? undefined,
    enabled: Boolean(options.enabled),
    retry: 0,
  });
}

export function useWorkspaceHubTemplateQuery(
  templateID: string,
  options: { enabled?: boolean; staleTime?: number } = {},
): UseQueryResult<HubTemplate> {
  return useQuery<HubTemplate>({
    ...options,
    queryKey: workspaceQueryKeys.hubTemplate(templateID),
    queryFn: () => fetchHubTemplate(templateID),
    enabled: Boolean(templateID) && options.enabled !== false,
  });
}

export const HUB_WORKSPACE_STALE_MS = 30_000;

export function useWorkspaceHubWorkspaceQuery(
  templateID: string,
  workspacePath = "",
  version = "",
): UseQueryResult<HubWorkspaceListing> {
  return useQuery<HubWorkspaceListing>({
    queryKey: version
      ? [...workspaceQueryKeys.hubWorkspace(templateID, workspacePath), version]
      : workspaceQueryKeys.hubWorkspace(templateID, workspacePath),
    queryFn: () => fetchHubWorkspace(templateID, workspacePath),
    staleTime: HUB_WORKSPACE_STALE_MS,
    enabled: Boolean(templateID),
  });
}

export function useWorkspaceHubWorkspaceFileQuery(
  templateID: string,
  workspacePath: string,
  version = "",
): UseQueryResult<HubWorkspaceFile> {
  return useQuery<HubWorkspaceFile>({
    queryKey: version
      ? [...workspaceQueryKeys.hubWorkspaceFile(templateID, workspacePath), version]
      : workspaceQueryKeys.hubWorkspaceFile(templateID, workspacePath),
    queryFn: () => fetchHubWorkspaceFile(templateID, workspacePath),
    staleTime: HUB_WORKSPACE_STALE_MS,
    enabled: Boolean(templateID && workspacePath),
  });
}

export function useWorkspaceSkillsQuery(
  options: { enabled?: boolean; refetchInterval?: number } = {},
): UseQueryResult<SkillSummary[]> {
  return useQuery<SkillSummary[]>({
    queryKey: workspaceQueryKeys.skills(),
    queryFn: async () => {
      const payload = await fetchSkills();
      return Array.isArray(payload) ? payload : [];
    },
    enabled: options.enabled !== false,
    refetchInterval: options.refetchInterval,
  });
}

export function useWorkspaceOfficialSkillsQuery(search = "", options: { enabled?: boolean } = {}) {
  const normalizedSearch = String(search || "").trim();
  return useInfiniteQuery<RemoteSkillsPage>({
    queryKey: workspaceQueryKeys.officialSkills(normalizedSearch),
    queryFn: ({ pageParam }) =>
      fetchRemoteSkillsPage(typeof pageParam === "number" ? pageParam : Number(pageParam) || 1, normalizedSearch),
    initialPageParam: 1,
    getNextPageParam: (lastPage) => lastPage.nextPage ?? undefined,
    enabled: Boolean(options.enabled),
    retry: 0,
  });
}

export function useWorkspaceSkillTreeQuery(path: string | null | undefined): UseQueryResult<SkillTree> {
  return useQuery<SkillTree>({
    queryKey: workspaceQueryKeys.skillTree(path),
    queryFn: () => fetchSkillTree(String(path || "")),
    enabled: Boolean(path),
  });
}

export function useWorkspaceSkillFileQuery(path: string | null | undefined): UseQueryResult<SkillFile> {
  return useQuery<SkillFile>({
    queryKey: workspaceQueryKeys.skillFile(path),
    queryFn: () => fetchSkillFile(String(path || "")),
    enabled: Boolean(path),
  });
}

export function useWorkspaceAgentWorkspaceQuery(
  agentID: string | null | undefined,
  workspacePath = "",
): UseQueryResult<WorkspaceListing> {
  return useQuery<WorkspaceListing>({
    queryKey: workspaceQueryKeys.agentWorkspace(agentID, workspacePath),
    queryFn: () => fetchAgentWorkspace(String(agentID || ""), workspacePath),
    enabled: Boolean(agentID),
  });
}

export function useWorkspaceAgentWorkspaceFileQuery(
  agentID: string | null | undefined,
  workspacePath: string | null | undefined,
): UseQueryResult<WorkspaceFile> {
  return useQuery<WorkspaceFile>({
    queryKey: workspaceQueryKeys.agentWorkspaceFile(agentID, workspacePath),
    queryFn: () => fetchAgentWorkspaceFile(String(agentID || ""), String(workspacePath || "")),
    enabled: Boolean(agentID && workspacePath),
  });
}

export function useWorkspaceAgentProfileModelsQuery(
  draft: (AgentProfileModelRequest & { headersText?: string }) | null | undefined,
  options: { enabled?: boolean } = {},
): UseQueryResult<AgentProfileModelsResponse> {
  const requestKey = modelRequestKey(draft);
  return useQuery<AgentProfileModelsResponse>({
    queryKey: workspaceQueryKeys.agentProfileModels(requestKey),
    queryFn: () => fetchWorkspaceAgentProfileModels(draft),
    enabled: Boolean(options.enabled && requestKey),
    retry: 0,
  });
}

export function useWorkspaceAppVersionQuery(): UseQueryResult<string> {
  return useQuery<string>({
    queryKey: workspaceQueryKeys.appVersion(),
    queryFn: () => fetchWorkspaceAppVersion(),
  });
}

export function useWorkspaceUpgradeStatusQuery(): UseQueryResult<UpgradeStatus | null> {
  return useQuery<UpgradeStatus | null>({
    queryKey: workspaceQueryKeys.upgradeStatus(),
    queryFn: fetchWorkspaceUpgradeStatus,
  });
}
