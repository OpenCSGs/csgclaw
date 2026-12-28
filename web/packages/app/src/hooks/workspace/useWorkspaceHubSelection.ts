import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { errorMessage } from "@/api/client";
import { localizeAPIError } from "@/shared/i18n";
import { fetchHubWorkspace, fetchHubWorkspaceFile, updateHubWorkspaceFile } from "@/api/hub";
import { hasSkillName, isOfficialSkill, isPersonalSkill } from "@/models/skillhub";
import { hasCompleteHubTemplateDetail, mergeHubTemplateDetail, type HubWorkspaceFile } from "@/models/hubWorkspace";
import { resolveHubListSelection } from "@/models/hubSelection";
import { WorkspacePaneTypes } from "@/models/routing";
import { flattenWorkspaceDirectoryListings } from "@/models/workspace";
import type { WorkspaceDirectoryListings } from "@/models/workspace";
import { useWorkspaceUiStore } from "./workspaceUiStore";
import type { HubResourceType } from "./workspaceUiStore";
import { useWorkspaceMCPSelection } from "./useWorkspaceMCPSelection";
import { useWorkspaceKnowledgeBaseSelection } from "./useWorkspaceKnowledgeBaseSelection";
import {
  HUB_WORKSPACE_STALE_MS,
  workspaceQueryKeys,
  useWorkspaceHubTemplateQuery,
  useWorkspaceHubWorkspaceQuery,
  useWorkspaceHubWorkspaceFileQuery,
  useWorkspaceOfficialSkillsQuery,
  useWorkspaceSkillFileQuery,
  useWorkspaceSkillsQuery,
  useWorkspaceSkillTreeQuery,
} from "./workspaceQueries";
import type { HubTemplate } from "@/models/hubWorkspace";
import type { WorkspacePane } from "@/models/routing";
import type { UseWorkspaceHubSelectionArgs } from "./types";

type TemplateWorkspaceFilesState = {
  files: Record<string, HubWorkspaceFile>;
  templateID: string;
  version?: string;
};

export type HubSelectionState = {
  selectedHubResourceType: HubResourceType;
  selectedHubSkillName: string;
  selectedHubTemplateId: string;
  selectedKnowledgeBaseID: string;
  selectedMCPServerName: string;
};

const RFC3339_FRACTION_RE = /\.(\d+)/;
const NANOS_PER_MILLI = 1_000_000n;
const PRELOAD_RETRY_COUNT = 2;
const PRELOAD_RETRY_DELAY_MS = 100;

function templateUpdatedAt(template: HubTemplate | null | undefined): bigint {
  const value = String(template?.updated_at ?? "").trim();
  const fractionMatch = RFC3339_FRACTION_RE.exec(value);
  const fraction = fractionMatch ? fractionMatch[1].slice(0, 9).padEnd(9, "0") : "";
  const parsed = Date.parse(fractionMatch ? value.replace(RFC3339_FRACTION_RE, "") : value);
  if (!Number.isFinite(parsed)) return 0n;
  // Date.parse only keeps milliseconds. Compare the RFC3339Nano fraction at
  // nanosecond precision so a rollback within the same millisecond still wins.
  return BigInt(parsed) * NANOS_PER_MILLI + BigInt(fraction || "0");
}

function isMissingWorkspaceFileError(error: unknown): boolean {
  return Boolean(error && typeof error === "object" && Number((error as { status?: unknown }).status) === 404);
}

function templateIsAtLeastAsFresh(
  candidate: HubTemplate | null | undefined,
  current: HubTemplate | null | undefined,
): boolean {
  if (!candidate) return false;
  if (!current) return true;
  // updated_at moves forward on every write, including a rollback to a lower
  // revision. Comparing revision first would keep a pre-rollback detail cached
  // by another window ahead of the refreshed list forever.
  const candidateUpdatedAt = templateUpdatedAt(candidate);
  const currentUpdatedAt = templateUpdatedAt(current);
  if (candidateUpdatedAt !== currentUpdatedAt) return candidateUpdatedAt > currentUpdatedAt;
  const candidateRevision = typeof candidate.revision === "number" ? candidate.revision : 0;
  const currentRevision = typeof current.revision === "number" ? current.revision : 0;
  return candidateRevision >= currentRevision;
}

export function isAuthoritativeHubTemplateDetail(
  detail: HubTemplate | null | undefined,
  selected: HubTemplate | null | undefined,
  canUseSelected: boolean,
  detailIsFresh = false,
): boolean {
  if (!detail?.id) return false;
  if (!selected) return true;
  if (detail.id !== selected.id) return false;
  const selectedTeamRevision =
    selected.template_type === "team" && !canUseSelected && (selected.revision ?? 0) > 0
      ? selected.revision
      : undefined;
  if (typeof selectedTeamRevision === "number") {
    if (selected.uid && detail.uid && selected.uid !== detail.uid) return false;
    if (detail.revision === selectedTeamRevision) return true;
    // Local restores select an exact revision. A remote author can republish
    // an earlier revision with a newer manifest timestamp for the same UID.
    if (selected.source?.kind !== "remote" || !detailIsFresh || !detail.revision || detail.revision < 1) return false;
    if (!selected.uid || !detail.uid) return detail.revision > selectedTeamRevision;
    return templateIsAtLeastAsFresh(detail, selected);
  }
  return templateIsAtLeastAsFresh(detail, selected) || !canUseSelected;
}

export function resolveRouteDrivenHubSelection(
  activePane: WorkspacePane,
  selection: HubSelectionState,
): HubSelectionState {
  if (activePane.type !== WorkspacePaneTypes.hub || !activePane.resourceType) {
    return selection;
  }

  const id = String(activePane.id ?? "");
  const resolved = { ...selection, selectedHubResourceType: activePane.resourceType };
  switch (activePane.resourceType) {
    case "template":
      return { ...resolved, selectedHubTemplateId: id };
    case "skill":
      return { ...resolved, selectedHubSkillName: id };
    case "mcp":
      return { ...resolved, selectedMCPServerName: id };
    case "knowledge":
      return { ...resolved, selectedKnowledgeBaseID: id };
  }
}

export function templateWorkspaceFilesStateNeedsReset(state: TemplateWorkspaceFilesState): boolean {
  return Boolean(state.templateID || Object.keys(state.files).length);
}

export function resolveHubTemplateSelection(
  templates: readonly HubTemplate[],
  current: string,
  preserveMissing = false,
): string {
  if (templates.some((item) => item.id === current) || (current && preserveMissing)) {
    return current;
  }
  return "";
}

export function useWorkspaceHubSelection({
  activePane,
  templates,
  templatesQuery,
  loaded,
  manualError = "",
  openCSGAuthGuard,
  refreshTemplates,
  t,
}: UseWorkspaceHubSelectionArgs) {
  const {
    authenticated: openCSGAuthenticated,
    handleAuthenticationError: handleOpenCSGAuthenticationError,
    requireAuthentication: requireOpenCSGAuthentication,
  } = openCSGAuthGuard;
  const queryClient = useQueryClient();
  const resourcesTemplates = useMemo(() => templates ?? [], [templates]);
  const storedSelectedHubTemplateId = useWorkspaceUiStore((state) => state.selectedHubTemplateId);
  const setSelectedHubTemplateId = useWorkspaceUiStore((state) => state.setSelectedHubTemplateId);
  const selectedHubWorkspacePath = useWorkspaceUiStore((state) => state.selectedHubWorkspacePath);
  const setSelectedHubWorkspacePath = useWorkspaceUiStore((state) => state.setSelectedHubWorkspacePath);
  const storedSelectedHubSkillName = useWorkspaceUiStore((state) => state.selectedHubSkillName);
  const setSelectedHubSkillName = useWorkspaceUiStore((state) => state.setSelectedHubSkillName);
  const selectedHubSkillPath = useWorkspaceUiStore((state) => state.selectedHubSkillPath);
  const setSelectedHubSkillPath = useWorkspaceUiStore((state) => state.setSelectedHubSkillPath);
  const storedSelectedMCPServerName = useWorkspaceUiStore((state) => state.selectedMCPServerName);
  const setSelectedMCPServerName = useWorkspaceUiStore((state) => state.setSelectedMCPServerName);
  const storedSelectedHubResourceType = useWorkspaceUiStore((state) => state.selectedHubResourceType);
  const setSelectedHubResourceType = useWorkspaceUiStore((state) => state.setSelectedHubResourceType);
  const storedSelectedKnowledgeBaseID = useWorkspaceUiStore((state) => state.selectedKnowledgeBaseID);
  const setSelectedKnowledgeBaseID = useWorkspaceUiStore((state) => state.setSelectedKnowledgeBaseID);
  const {
    selectedHubResourceType,
    selectedHubSkillName,
    selectedHubTemplateId,
    selectedKnowledgeBaseID,
    selectedMCPServerName,
  } = resolveRouteDrivenHubSelection(activePane, {
    selectedHubResourceType: storedSelectedHubResourceType,
    selectedHubSkillName: storedSelectedHubSkillName,
    selectedHubTemplateId: storedSelectedHubTemplateId,
    selectedKnowledgeBaseID: storedSelectedKnowledgeBaseID,
    selectedMCPServerName: storedSelectedMCPServerName,
  });
  const [remoteSkillsEnabled, setRemoteSkillsEnabled] = useState(false);
  const [knowledgeBasesVisible, setKnowledgeBasesVisible] = useState(false);
  const [remoteSkillsSearch, setRemoteSkillsSearch] = useState("");
  const [remoteSkillsSearchQuery, setRemoteSkillsSearchQuery] = useState("");
  const skillsQuery = useWorkspaceSkillsQuery({ enabled: selectedHubResourceType === "skill" });
  const officialSkillsQuery = useWorkspaceOfficialSkillsQuery(remoteSkillsSearchQuery, {
    enabled: remoteSkillsEnabled && openCSGAuthenticated,
  });
  const skills = useMemo(
    () => (skillsQuery.data ?? []).filter((item) => !isOfficialSkill(item) && !isPersonalSkill(item)),
    [skillsQuery.data],
  );
  const remoteSkills = useMemo(() => {
    const pages = officialSkillsQuery.data?.pages ?? [];
    const seen = new Set<string>();
    return pages.flatMap((page) =>
      page.items.filter((item) => {
        const key = item.remotePath || item.name;
        if (!key || seen.has(key)) {
          return false;
        }
        seen.add(key);
        return true;
      }),
    );
  }, [officialSkillsQuery.data]);
  const selectedHubTemplate = useMemo(
    () =>
      selectedHubTemplateId ? (resourcesTemplates.find((item) => item.id === selectedHubTemplateId) ?? null) : null,
    [resourcesTemplates, selectedHubTemplateId],
  );
  // A catalog summary is enough for the profile only when it carries the
  // revision metadata that keys the workspace. Partial entries still fetch detail.
  const canUseSelectedHubTemplate = hasCompleteHubTemplateDetail(selectedHubTemplate);
  const selectedHubSkill = useMemo(
    () => resolveHubListSelection(skills, selectedHubSkillName, (item) => item.name),
    [selectedHubSkillName, skills],
  );
  const [workspaceListingsState, setWorkspaceListingsState] = useState<{
    templateID: string;
    listings: WorkspaceDirectoryListings;
    version?: string;
  }>({ templateID: "", listings: {} });
  const [loadingWorkspaceDirs, setLoadingWorkspaceDirs] = useState<ReadonlySet<string>>(new Set());
  const [workspaceDirectoryError, setWorkspaceDirectoryError] = useState("");
  const [templateWorkspaceFilesState, setTemplateWorkspaceFilesState] = useState<TemplateWorkspaceFilesState>({
    files: {},
    templateID: "",
  });
  const routeOpenedTemplate =
    activePane.type === WorkspacePaneTypes.hub &&
    activePane.resourceType === "template" &&
    String(activePane.id ?? "") === selectedHubTemplateId;
  const hubTemplateDetailQuery = useWorkspaceHubTemplateQuery(selectedHubTemplateId, {
    // Re-selecting a team must revalidate its manifest even within the app's
    // default cache window. A cached list can lag behind a publication.
    ...(selectedHubTemplate?.template_type === "team" ? { staleTime: 0 } : {}),
    // Team summaries need detail to supply the member profiles.
    // A direct route may fetch in parallel with the list instead of waiting for it.
    enabled:
      Boolean(selectedHubTemplateId) &&
      !canUseSelectedHubTemplate &&
      ((!templatesQuery?.isLoading && !templatesQuery?.isFetching) || routeOpenedTemplate),
  });
  // Prefer the newest template content, not the newest cache write. The list is
  // merged from local and remote queries, so its dataUpdatedAt is the later of
  // two sources and can be newer than a selected row from the other source.
  const detailIsAuthoritative = isAuthoritativeHubTemplateDetail(
    hubTemplateDetailQuery.data,
    selectedHubTemplate,
    canUseSelectedHubTemplate,
    hubTemplateDetailQuery.isFetchedAfterMount && !hubTemplateDetailQuery.isFetching && !hubTemplateDetailQuery.isError,
  );
  const activeTemplate = detailIsAuthoritative ? hubTemplateDetailQuery.data : selectedHubTemplate;
  const workspaceVersion = JSON.stringify([
    selectedHubTemplateId,
    activeTemplate?.uid,
    activeTemplate?.revision,
    activeTemplate?.updated_at,
  ]);
  const workspaceGeneration = useRef(workspaceVersion);
  useEffect(() => {
    workspaceGeneration.current = workspaceVersion;
  }, [workspaceVersion]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setRemoteSkillsSearchQuery(remoteSkillsSearch.trim());
    }, 250);
    return () => window.clearTimeout(timer);
  }, [remoteSkillsSearch]);

  useEffect(() => {
    if (!resourcesTemplates.length) {
      setSelectedHubWorkspacePath("");
    }
    setSelectedHubTemplateId((current) =>
      resolveHubTemplateSelection(
        resourcesTemplates,
        current,
        !loaded ||
          Boolean(templatesQuery?.isFetching) ||
          (current === selectedHubTemplateId &&
            (hubTemplateDetailQuery.isFetching || hubTemplateDetailQuery.data?.id === current)),
      ),
    );
  }, [
    hubTemplateDetailQuery.data?.id,
    hubTemplateDetailQuery.isFetching,
    loaded,
    resourcesTemplates,
    selectedHubTemplateId,
    setSelectedHubTemplateId,
    setSelectedHubWorkspacePath,
    templatesQuery?.isFetching,
  ]);

  useEffect(() => {
    setSelectedHubWorkspacePath("");
    setTemplateWorkspaceFilesState({ files: {}, templateID: selectedHubTemplateId, version: workspaceVersion });
  }, [selectedHubTemplateId, setSelectedHubWorkspacePath, workspaceVersion]);

  useEffect(() => {
    if (!skills.length) {
      setSelectedHubSkillName("");
      setSelectedHubSkillPath("");
      return;
    }
    setSelectedHubSkillName((current) => (hasSkillName(skills, current) ? current : ""));
  }, [setSelectedHubSkillName, setSelectedHubSkillPath, skills]);

  useEffect(() => {
    if (selectedHubSkillName) {
      setSelectedHubSkillPath(`${selectedHubSkillName}/SKILL.md`);
    } else {
      setSelectedHubSkillPath("");
    }
  }, [selectedHubSkillName, setSelectedHubSkillPath]);

  const hubWorkspaceQuery = useWorkspaceHubWorkspaceQuery(selectedHubTemplateId, "", workspaceVersion);
  const hubWorkspaceFileQuery = useWorkspaceHubWorkspaceFileQuery(
    selectedHubTemplateId,
    selectedHubWorkspacePath,
    workspaceVersion,
  );
  const skillTreeQuery = useWorkspaceSkillTreeQuery(selectedHubSkillName);
  const skillFileQuery = useWorkspaceSkillFileQuery(selectedHubSkillPath);
  const refetchHubTemplateDetail = hubTemplateDetailQuery.refetch;
  const refetchHubWorkspace = hubWorkspaceQuery.refetch;
  const refetchSkills = skillsQuery.refetch;
  const refetchRemoteSkills = officialSkillsQuery.refetch;
  const refetchSkillTree = skillTreeQuery.refetch;
  const loadMoreRemoteSkills = useCallback(async () => {
    if (
      !remoteSkillsEnabled ||
      !requireOpenCSGAuthentication() ||
      !officialSkillsQuery.hasNextPage ||
      officialSkillsQuery.isFetchingNextPage
    ) {
      return;
    }
    await officialSkillsQuery.fetchNextPage();
  }, [officialSkillsQuery, remoteSkillsEnabled, requireOpenCSGAuthentication]);

  const changeRemoteSkillsEnabled = useCallback(
    (enabled: boolean) => {
      if (enabled && !requireOpenCSGAuthentication()) {
        return;
      }
      setRemoteSkillsEnabled(enabled);
    },
    [requireOpenCSGAuthentication],
  );

  const refreshRemoteSkills = useCallback(async () => {
    if (!requireOpenCSGAuthentication()) {
      return;
    }
    const result = await refetchRemoteSkills();
    if (result.error) {
      void handleOpenCSGAuthenticationError(result.error);
    }
    return result;
  }, [handleOpenCSGAuthenticationError, refetchRemoteSkills, requireOpenCSGAuthentication]);

  useEffect(() => {
    if (officialSkillsQuery.error) {
      void handleOpenCSGAuthenticationError(officialSkillsQuery.error);
    }
  }, [handleOpenCSGAuthenticationError, officialSkillsQuery.error]);

  const selectedHubTemplateView = mergeHubTemplateDetail(
    detailIsAuthoritative ? hubTemplateDetailQuery.data : null,
    selectedHubTemplate,
  );
  const workspaceListings = useMemo(
    () =>
      workspaceListingsState.templateID === selectedHubTemplateId && workspaceListingsState.version === workspaceVersion
        ? workspaceListingsState.listings
        : {},
    [selectedHubTemplateId, workspaceListingsState, workspaceVersion],
  );
  const workspaceEntries = useMemo(() => flattenWorkspaceDirectoryListings(workspaceListings), [workspaceListings]);

  // Preloading is best-effort. Track only confirmed-missing paths per workspace
  // version so a template without instructions/AGENTS.md (or any other optional
  // file) cannot retry the same 404 on every render. Transient failures remain
  // retryable, with a bounded number of attempts per request.
  const preloadAttemptKey = `${selectedHubTemplateId}\u0000${workspaceVersion}`;
  const preloadMissingRef = useRef<{ key: string; paths: Set<string> }>({ key: "", paths: new Set() });

  useEffect(() => {
    if (!selectedHubTemplateId) {
      if (templateWorkspaceFilesStateNeedsReset(templateWorkspaceFilesState)) {
        setTemplateWorkspaceFilesState({ files: {}, templateID: "" });
      }
      return;
    }
    if (preloadMissingRef.current.key !== preloadAttemptKey) {
      preloadMissingRef.current = { key: preloadAttemptKey, paths: new Set() };
    }
    const confirmedMissingPaths = preloadMissingRef.current.paths;
    const desiredPaths = [
      "instructions/AGENTS.md",
      ...workspaceEntries
        .filter(
          (entry) =>
            entry.type === "file" &&
            (entry.path === "mcps/mcp.json" || (entry.path.startsWith("skills/") && entry.path.endsWith("/SKILL.md"))),
        )
        .map((entry) => entry.path),
    ];
    if (!desiredPaths.length) {
      return;
    }
    const state =
      templateWorkspaceFilesState.templateID === selectedHubTemplateId &&
      templateWorkspaceFilesState.version === workspaceVersion
        ? templateWorkspaceFilesState
        : null;
    const missingPaths = desiredPaths.filter((path) => !state?.files[path] && !confirmedMissingPaths.has(path));
    if (!missingPaths.length) {
      return;
    }
    let canceled = false;
    void Promise.all(
      missingPaths.map(async (path) => {
        try {
          // Share the query cache with useWorkspaceHubWorkspaceFileQuery. The
          // selected file is often also preloaded here; fetching through the
          // same key keeps that to one request and leaves it warm for the tab.
          const file = await queryClient.fetchQuery({
            queryKey: [...workspaceQueryKeys.hubWorkspaceFile(selectedHubTemplateId, path), workspaceVersion],
            queryFn: () => fetchHubWorkspaceFile(selectedHubTemplateId, path),
            staleTime: HUB_WORKSPACE_STALE_MS,
            // Retry only transient failures. A 404 is a confirmed miss and
            // must not be repeated on every render.
            retry: (failureCount, error) => !isMissingWorkspaceFileError(error) && failureCount < PRELOAD_RETRY_COUNT,
            retryDelay: PRELOAD_RETRY_DELAY_MS,
          });
          return { path, file, missing: false };
        } catch (error) {
          return { path, file: null, missing: isMissingWorkspaceFileError(error) };
        }
      }),
    ).then((items) => {
      if (canceled) {
        return;
      }
      // Cache only confirmed 404s. A canceled effect must leave every path
      // retryable for the new version; transient failures must stay retryable too.
      items.forEach((item) => {
        if (item.missing) {
          confirmedMissingPaths.add(item.path);
        }
      });
      const loaded = items.filter(
        (item): item is { path: string; file: HubWorkspaceFile; missing: boolean } => item.file !== null,
      );
      if (!loaded.length) {
        return;
      }
      setTemplateWorkspaceFilesState((current) => {
        const files =
          current.templateID === selectedHubTemplateId && current.version === workspaceVersion ? current.files : {};
        const nextFiles = { ...files };
        loaded.forEach((item) => {
          nextFiles[item.path] = item.file;
        });
        return { files: nextFiles, templateID: selectedHubTemplateId, version: workspaceVersion };
      });
    });
    return () => {
      canceled = true;
    };
  }, [
    queryClient,
    selectedHubTemplateId,
    templateWorkspaceFilesState,
    workspaceEntries,
    workspaceVersion,
    preloadAttemptKey,
  ]);

  useEffect(() => {
    setWorkspaceListingsState({ templateID: selectedHubTemplateId, listings: {}, version: workspaceVersion });
    setLoadingWorkspaceDirs(new Set());
    setWorkspaceDirectoryError("");
  }, [selectedHubTemplateId, workspaceVersion]);

  useEffect(() => {
    if (!selectedHubTemplateId || !hubWorkspaceQuery.data) {
      return;
    }
    setWorkspaceListingsState({
      templateID: selectedHubTemplateId,
      listings: { "": hubWorkspaceQuery.data.entries ?? [] },
      version: workspaceVersion,
    });
  }, [hubWorkspaceQuery.data, selectedHubTemplateId, workspaceVersion]);

  const loadWorkspaceDirectory = useCallback(
    async (workspacePath: string) => {
      if (!selectedHubTemplateId || Object.hasOwn(workspaceListings, workspacePath)) {
        return;
      }
      setLoadingWorkspaceDirs((current) => new Set(current).add(workspacePath));
      setWorkspaceDirectoryError("");
      try {
        const listing = await queryClient.fetchQuery({
          queryKey: [...workspaceQueryKeys.hubWorkspace(selectedHubTemplateId, workspacePath), workspaceVersion],
          queryFn: () => fetchHubWorkspace(selectedHubTemplateId, workspacePath),
          staleTime: HUB_WORKSPACE_STALE_MS,
        });
        setWorkspaceListingsState((current) => {
          if (current.templateID !== selectedHubTemplateId || current.version !== workspaceVersion) {
            return current;
          }
          return {
            ...current,
            listings: {
              ...current.listings,
              [workspacePath]: listing.entries ?? [],
            },
          };
        });
      } catch (error) {
        if (workspaceGeneration.current !== workspaceVersion) return;
        setWorkspaceDirectoryError(errorMessage(error, t("resourcesWorkspaceLoadFailed")));
      } finally {
        if (workspaceGeneration.current === workspaceVersion) {
          setLoadingWorkspaceDirs((current) => {
            const next = new Set(current);
            next.delete(workspacePath);
            return next;
          });
        }
      }
    },
    [queryClient, selectedHubTemplateId, t, workspaceListings, workspaceVersion],
  );

  const selectWorkspaceFile = useCallback(
    (workspacePath: string) => {
      setSelectedHubWorkspacePath(workspacePath);
    },
    [setSelectedHubWorkspacePath],
  );

  const saveTemplateInstructions = useCallback(
    async (content: string) => {
      if (!selectedHubTemplateId) return false;
      try {
        const file = await updateHubWorkspaceFile(selectedHubTemplateId, "instructions/AGENTS.md", content);
        setTemplateWorkspaceFilesState((current) => ({
          files: {
            ...(current.templateID === selectedHubTemplateId && current.version === workspaceVersion
              ? current.files
              : {}),
            [file.path]: file,
          },
          templateID: selectedHubTemplateId,
          version: workspaceVersion,
        }));
        queryClient.setQueryData(
          [...workspaceQueryKeys.hubWorkspaceFile(selectedHubTemplateId, file.path), workspaceVersion],
          file,
        );
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.hubTemplate(selectedHubTemplateId) }),
          queryClient.invalidateQueries({ queryKey: workspaceQueryKeys.hubTemplates() }),
        ]);
        return true;
      } catch {
        return false;
      }
    },
    [queryClient, selectedHubTemplateId, workspaceVersion],
  );
  const selectSkillFile = useCallback(
    (skillPath: string) => {
      setSelectedHubSkillPath(skillPath);
    },
    [setSelectedHubSkillPath],
  );

  const listError = manualError || (templatesQuery?.isError ? t("resourcesLoadFailed") : "");
  const detailError =
    !canUseSelectedHubTemplate && hubTemplateDetailQuery.error
      ? selectedHubTemplate?.template_type === "team"
        ? localizeAPIError(hubTemplateDetailQuery.error, t, t("errors.team_template_detail_failed"))
        : errorMessage(hubTemplateDetailQuery.error, t("resourcesWorkspaceLoadFailed"))
      : "";
  const workspaceTreeError = hubWorkspaceQuery.error
    ? errorMessage(hubWorkspaceQuery.error, t("resourcesWorkspaceLoadFailed"))
    : workspaceDirectoryError;
  const workspaceFileError = hubWorkspaceFileQuery.error
    ? errorMessage(hubWorkspaceFileQuery.error, t("resourcesWorkspaceFileLoadFailed"))
    : "";
  const skillsError = skillsQuery.error ? errorMessage(skillsQuery.error, t("resourcesSkillsLoadFailed")) : "";
  const remoteSkillsError =
    remoteSkillsEnabled && openCSGAuthenticated && officialSkillsQuery.error
      ? errorMessage(officialSkillsQuery.error, t("resourcesSkillRemoteSkillsLoadFailed"))
      : "";
  const skillTreeError = skillTreeQuery.error
    ? errorMessage(skillTreeQuery.error, t("resourcesSkillFilesLoadFailed"))
    : "";
  const skillFileError = skillFileQuery.error
    ? errorMessage(skillFileQuery.error, t("resourcesSkillFileLoadFailed"))
    : "";
  const {
    clearMCPProbe,
    checkSelectedMCPServerSource,
    createMCPServer,
    deleteMCPServer,
    installRemoteMCPServer,
    loadMoreRemoteMCPServers,
    mcpServers,
    mcpServersFetching,
    mcpServersLoaded,
    mcpCreateSource,
    knowledgeBaseAdded,

    mcpAdded,
    mcpCreateError,
    mcpCreateDialogOpen,
    mcpCreateInitialDocument,
    mcpMutationBusy,
    mcpMutationError,
    mcpProbeBusy,
    mcpProbeError,
    mcpProbeResult,
    mcpSourceBusy,
    mcpSourceError,
    mcpSourceStatus,
    mcpSourceSyncBusy,
    mcpStateError,
    openCreateMCPDialog,
    refetchRemoteMCPServers,
    refetchMCPServers,
    remoteMCPInstallBusy,
    remoteMCPInstallFailure,
    remoteMCPServers,
    remoteMCPServersError,
    remoteMCPServersHasMore,
    remoteMCPServersLoading,
    remoteMCPServersLoadingMore,
    remoteMCPServersSearch,
    setRemoteMCPServersEnabled,
    setRemoteMCPServersSearch,
    selectedMCPServer,
    setMCPCreateDialogOpen,
    syncSelectedMCPServerSource,
    probeMCPServer,
    updateMCPServer,
  } = useWorkspaceMCPSelection({
    selectedMCPServerName,
    selectedHubResourceType,
    setSelectedMCPServerName,
    setSelectedHubResourceType,
    skillCount: skills.length,
    skillsLoaded: skillsQuery.isFetched,
    t,
    templateCount: resourcesTemplates.length,
    templatesLoaded: templatesQuery?.isFetched ?? false,
    enabled:
      selectedHubResourceType === "mcp" ||
      selectedHubResourceType === "knowledge" ||
      knowledgeBasesVisible ||
      activePane.type === WorkspacePaneTypes.agent ||
      activePane.type === WorkspacePaneTypes.apps,
    openCSGAuthGuard,
  });

  const knowledgeBases = useWorkspaceKnowledgeBaseSelection({
    openCSGAuthGuard,
    enabled: selectedHubResourceType === "knowledge" || knowledgeBasesVisible,
    openCreateMCPDialog,
    selectedKnowledgeBaseID,
    setSelectedKnowledgeBaseID,
    t,
  });

  const retryTemplate = useCallback(async () => {
    if (refreshTemplates) {
      await refreshTemplates();
    }
    if (selectedHubTemplateId) {
      await refetchHubTemplateDetail();
    }
  }, [refetchHubTemplateDetail, refreshTemplates, selectedHubTemplateId]);

  const retry = useCallback(async () => {
    await retryTemplate();
    if (selectedHubTemplateId) {
      await refetchHubWorkspace();
    }
    await refetchSkills();
    if (selectedHubSkillName) {
      await refetchSkillTree();
    }
    await refetchMCPServers();
  }, [
    refetchHubWorkspace,
    refetchMCPServers,
    refetchSkillTree,
    refetchSkills,
    retryTemplate,
    selectedHubSkillName,
    selectedHubTemplateId,
  ]);

  return {
    setKnowledgeBasesVisible,
    templates: resourcesTemplates,
    skills,
    remoteSkills,
    remoteSkillsTotal: officialSkillsQuery.data?.pages[0]?.total ?? null,
    remoteSkillsHasMore: Boolean(officialSkillsQuery.hasNextPage),
    remoteSkillsLoading:
      remoteSkillsEnabled && officialSkillsQuery.isFetching && !officialSkillsQuery.isFetchingNextPage,
    remoteSkillsLoadingMore: officialSkillsQuery.isFetchingNextPage,
    remoteSkillsEnabled,
    remoteSkillsSearch,
    remoteSkillsError,
    loadMoreRemoteSkills,
    refetchRemoteSkills: refreshRemoteSkills,
    setRemoteSkillsEnabled: changeRemoteSkillsEnabled,
    setRemoteSkillsSearch,
    loaded,
    listError,
    skillsError,
    mcpServers,
    mcpStateError,
    mcpMutationBusy,
    mcpMutationError,
    mcpProbeBusy,
    mcpProbeError,
    mcpProbeResult,
    mcpSourceBusy,
    mcpSourceError,
    mcpSourceStatus,
    mcpSourceSyncBusy,
    mcpCreateSource,
    knowledgeBaseAdded,

    mcpAdded,
    mcpCreateError,
    mcpCreateDialogOpen,
    mcpCreateInitialDocument,
    openCreateMCPDialog,
    setMCPCreateDialogOpen,
    knowledgeBases,
    selectedKnowledgeBaseID,
    setSelectedKnowledgeBaseID,
    error:
      listError ||
      detailError ||
      workspaceTreeError ||
      skillsError ||
      skillTreeError ||
      (selectedHubResourceType === "mcp" ? mcpStateError : ""),
    selectedHubTemplateId,
    setSelectedHubTemplateId,
    selectedHubTemplate,
    selectedHubTemplateView,
    selectedHubSkillName,
    setSelectedHubSkillName,
    selectedHubSkill,
    selectedHubSkillView: selectedHubSkill,
    selectedHubSkillPath,
    setSelectedHubSkillPath,
    selectedMCPServerName,
    setSelectedMCPServerName,
    selectedMCPServer,
    selectedHubResourceType,
    setSelectedHubResourceType,
    hubTemplateDetail: hubTemplateDetailQuery.data ?? null,
    hubTemplateDetailLoading: hubTemplateDetailQuery.isFetching,
    hubTemplateDetailError: detailError,
    refetchHubTemplateDetail,
    selectedHubWorkspacePath,
    workspaceEntries,
    workspaceTreeLoading: hubWorkspaceQuery.isFetching,
    workspaceTreeError,
    loadingWorkspaceDirs,
    loadWorkspaceDirectory,
    setSelectedHubWorkspacePath,
    selectWorkspaceFile,
    hubWorkspaceFile: hubWorkspaceFileQuery.data ?? null,
    hubWorkspaceFileLoading: hubWorkspaceFileQuery.isFetching,
    hubWorkspaceFileError: workspaceFileError,
    refetchHubWorkspaceFile: hubWorkspaceFileQuery.refetch,
    mcpServersLoading: mcpServersFetching,
    mcpServersError: mcpStateError,
    refetchMCPServers,
    remoteMCPServers,
    remoteMCPServersError,
    remoteMCPServersHasMore,
    remoteMCPServersLoading,
    remoteMCPServersLoadingMore,
    remoteMCPServersSearch,
    remoteMCPInstallBusy,
    remoteMCPInstallFailure,
    loadMoreRemoteMCPServers,
    refetchRemoteMCPServers,
    setRemoteMCPServersEnabled,
    setRemoteMCPServersSearch,
    skillTree: skillTreeQuery.data ?? null,
    skillTreeLoading: skillTreeQuery.isFetching,
    skillTreeError,
    refetchSkillTree,
    skillFile: skillFileQuery.data ?? null,
    skillFileLoading: skillFileQuery.isFetching,
    skillFileError,
    refetchSkillFile: skillFileQuery.refetch,
    selectSkillFile,
    retry,
    detailPaneProps: {
      templates: resourcesTemplates,
      skills,
      mcpServers,
      selectedTemplate: selectedHubTemplateView,
      selectedTemplateId: selectedHubTemplateId,
      detailLoading: hubTemplateDetailQuery.isFetching,
      detailError,
      selectedSkill: selectedHubSkill,
      selectedSkillName: selectedHubSkillName,
      selectedSkillPath: selectedHubSkillPath,
      selectedMCPServer,
      selectedMCPServerName,
      mcpMutationBusy,
      mcpMutationError,
      mcpProbeBusy,
      mcpProbeError,
      mcpProbeResult,
      mcpSourceBusy,
      mcpSourceError,
      mcpSourceStatus,
      mcpSourceSyncBusy,
      mcpCreateSource,
      knowledgeBaseAdded,

      mcpAdded,
      mcpCreateError,
      mcpCreateDialogOpen,
      mcpCreateInitialDocument,
      knowledgeBases,
      remoteMCPServers,
      remoteMCPServersError,
      remoteMCPServersHasMore,
      remoteMCPServersLoading,
      remoteMCPServersLoadingMore,
      remoteMCPServersSearch,
      remoteMCPInstallBusy,
      onMCPCreateDialogOpenChange: setMCPCreateDialogOpen,
      onCheckMCPSource: checkSelectedMCPServerSource,
      onClearMCPProbe: clearMCPProbe,
      onInstallRemoteMCP: installRemoteMCPServer,
      onLoadMoreRemoteMCPServers: loadMoreRemoteMCPServers,
      onRefreshRemoteMCPServers: refetchRemoteMCPServers,
      onRemoteMCPServersSearchChange: setRemoteMCPServersSearch,
      onRemoteMCPVisibleChange: setRemoteMCPServersEnabled,
      selectedResourceType: selectedHubResourceType,
      loaded:
        selectedHubResourceType === "skill"
          ? skillsQuery.isFetched
          : selectedHubResourceType === "mcp"
            ? mcpServersLoaded
            : selectedHubResourceType === "knowledge"
              ? !knowledgeBases.loading
              : loaded,
      mcpStateError,
      mcpStateLoading: mcpServersFetching,
      error:
        listError ||
        detailError ||
        workspaceTreeError ||
        skillsError ||
        skillTreeError ||
        (selectedHubResourceType === "mcp" ? mcpStateError : ""),
      workspaceEntries,
      workspaceTreeLoading: hubWorkspaceQuery.isFetching,
      loadingWorkspaceDirs,
      selectedWorkspacePath: selectedHubWorkspacePath,
      workspaceFile: hubWorkspaceFileQuery.data ?? null,
      workspaceFiles:
        templateWorkspaceFilesState.templateID === selectedHubTemplateId &&
        templateWorkspaceFilesState.version === workspaceVersion
          ? templateWorkspaceFilesState.files
          : {},
      workspaceFileLoading: hubWorkspaceFileQuery.isFetching,
      workspaceFileError,
      skillTree: skillTreeQuery.data ?? null,
      skillTreeLoading: skillTreeQuery.isFetching,
      skillTreeError,
      skillFile: skillFileQuery.data ?? null,
      skillFileLoading: skillFileQuery.isFetching,
      skillFileError,
      onRetry: selectedHubTemplate?.template_type === "team" ? retryTemplate : retry,
      onSelectTemplate: (item: HubTemplate | null | undefined) => {
        if (item?.id) {
          setSelectedHubResourceType("template");
          setSelectedHubTemplateId(item.id);
        }
      },
      onSelectSkill: (name: string | null | undefined) => {
        const value = String(name || "").trim();
        if (value) {
          setSelectedHubResourceType("skill");
          setSelectedHubSkillName(value);
        }
      },
      onSelectMCP: (name: string | null | undefined) => {
        const value = String(name || "").trim();
        if (value) {
          setSelectedHubResourceType("mcp");
          setSelectedMCPServerName(value);
        }
      },
      onCreateMCP: createMCPServer,
      onProbeMCP: probeMCPServer,
      onSyncMCPSource: syncSelectedMCPServerSource,
      onUpdateMCP: updateMCPServer,
      onDeleteMCP: deleteMCPServer,
      onSelectWorkspaceFile: selectWorkspaceFile,
      onUpdateTemplateInstructions: saveTemplateInstructions,
      onToggleWorkspaceDir: loadWorkspaceDirectory,
      onSelectSkillFile: selectSkillFile,
    },
  };
}
