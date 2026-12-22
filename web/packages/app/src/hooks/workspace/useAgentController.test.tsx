import { fetchAgentSkillBatch, fetchAgentMCPBatch } from "@/api/agentResources";
import type { AgentMCPServersView } from "@/api/agents";
import { mcpServersFromMap, mcpManagedKnowledgeBaseSource } from "@/models/mcp";
vi.mock("@/api/agentResources", () => ({ fetchAgentSkillBatch: vi.fn(), fetchAgentMCPBatch: vi.fn() }));
vi.mock("@/api/computerUse", () => ({ desktopCommand: vi.fn() }));
function setMCPView(view: AgentMCPServersView) {
  vi.mocked(fetchAgentMCPServers).mockResolvedValue(view);
  const items = mcpServersFromMap(view.servers);
  vi.mocked(fetchAgentMCPBatch).mockImplementation(async (_id, _cursor, _signal, kind) => {
    const filtered = items.filter(
      (item) => !kind || Boolean(mcpManagedKnowledgeBaseSource(item.config)) === (kind === "knowledge"),
    );
    return { items: filtered, total: filtered.length, has_more: false, list_revision: "test" };
  });
}
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQueryClient } from "@tanstack/react-query";
import type { UseQueryResult } from "@tanstack/react-query";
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
  fetchAgent,
  generateAgentDescriptionRequest,
  fetchAgentMCPServers,
  fetchAgentProfile,
  fetchAgentProfileDefaults,
  fetchAgentProfileModels,
  fetchAgentSkillSummaries,
  fetchAgentSkillsFile,
  patchNotificationBotRequest,
  fetchAgentWorkspace,
  deleteFeishuParticipantRequest,
  finalizeFeishuRegistrationRequest,
  runAgentActionRequest,
  setAgentResourceEnabled,
  startFeishuRegistrationRequest,
  updateAgentRequest,
} from "@/api/agents";
import { createUserRequest } from "@/api/im";
import { fetchAuthStatus } from "@/api/auth";
import { publishAgentTemplateRequest, publishHubTemplateToCommunityRequest } from "@/api/hub";
import { fetchAgentMCPServerSourceStatus } from "@/api/mcp";
import { patchCsgclawUserRequest } from "@/api/participants";
import { fetchSkills } from "@/api/skills";
import { openCSGAuthGuardStub } from "../../../tests/helpers/openCSGAuthGuard";
import { useOpenCSGAuthGuard, type OpenCSGAuthGuard } from "@/hooks/workspace/useOpenCSGAuthGuard";
import { emptyAuthStatus } from "@/models/auth";
import { createTeamRequest, deleteTeamRequest, fetchTeams, updateTeamRequest } from "@/api/tasks";
import { useAgentController } from "./useAgentController";
import { creationDraftKey } from "./creationDrafts";
import type { UseAgentControllerArgs } from "@/hooks/workspace/types";
import { WorkspacePaneTypes } from "@/models/routing";
import type { WorkspacePane } from "@/models/routing";
import type { AgentLike, AgentProfileLike, AgentTemplateLike, RuntimeBootstrapConfig } from "@/models/agents";
import type { IMConversation, IMData, TranslateFn } from "@/models/conversations";
import { normalizeModelProviderCatalog } from "@/models/modelProviders";
import type { ModelProviderCatalog } from "@/models/modelProviders";
import type { WorkspaceTeam } from "@/models/tasks";
import type { ApiError } from "@/api/client";
import { AGENT_AVATAR_OPTIONS } from "@/shared/avatarOptions";
import {
  ACTION_CONFIRM_COMPUTER_USE,
  ACTION_DENY_COMPUTER_USE,
  ACTION_REBUILD_MANAGER,
} from "@/shared/constants/messages";
import { desktopCommand } from "@/api/computerUse";
import { createTranslator } from "@/shared/i18n";

const navigationBlockerMock = vi.hoisted(() => ({
  current: {
    proceed: vi.fn(),
    reset: vi.fn(),
    state: "unblocked",
  },
}));

vi.mock("react-router-dom", async () => {
  const actual = await vi.importActual<typeof import("react-router-dom")>("react-router-dom");
  return {
    ...actual,
    useBlocker: () => ({ ...navigationBlockerMock.current }),
  };
});

vi.mock("@/api/auth", () => ({ fetchAuthStatus: vi.fn() }));

vi.mock("@/api/tasks", async () => {
  const actual = await vi.importActual<typeof import("@/api/tasks")>("@/api/tasks");
  return {
    ...actual,
    createTeamRequest: vi.fn(),
    deleteTeamRequest: vi.fn(),
    fetchTeams: vi.fn(async () => []),
    updateTeamRequest: vi.fn(),
  };
});

vi.mock("@/api/agents", async () => {
  const actual = await vi.importActual<typeof import("@/api/agents")>("@/api/agents");
  return {
    ...actual,
    batchAddAgentMCPServersRequest: vi.fn(),
    batchDeleteAgentMCPServersRequest: vi.fn(),
    batchAddAgentSkillsRequest: vi.fn(),
    createBotRequest: vi.fn(),
    createManagerAgentRequest: vi.fn(),
    createNotificationBotRequest: vi.fn(),
    deleteAgentLikeRequest: vi.fn(),
    archiveAgent: vi.fn(),
    deleteAgentSkillRequest: vi.fn(),
    deleteBotRequest: vi.fn(),
    fetchAgent: vi.fn(),
    generateAgentDescriptionRequest: vi.fn(),
    fetchAgentMCPServers: vi.fn(),
    fetchAgentProfile: vi.fn(),
    fetchAgentProfileDefaults: vi.fn(),
    fetchAgentProfileModels: vi.fn(),
    fetchAgentSkillSummaries: vi.fn(),
    fetchAgentSkillsFile: vi.fn(),
    patchNotificationBotRequest: vi.fn(),
    fetchAgentWorkspace: vi.fn(),
    deleteFeishuParticipantRequest: vi.fn(),
    finalizeFeishuRegistrationRequest: vi.fn(),
    runAgentActionRequest: vi.fn(),
    setAgentResourceEnabled: vi.fn(),
    startFeishuRegistrationRequest: vi.fn(),
    updateAgentRequest: vi.fn(),
  };
});

vi.mock("@/api/participants", async () => {
  const actual = await vi.importActual<typeof import("@/api/participants")>("@/api/participants");
  return {
    ...actual,
    patchCsgclawUserRequest: vi.fn(),
  };
});

vi.mock("@/api/skills", async () => {
  const actual = await vi.importActual<typeof import("@/api/skills")>("@/api/skills");
  return {
    ...actual,
    fetchSkills: vi.fn(),
  };
});

vi.mock("@/api/im", async () => {
  const actual = await vi.importActual<typeof import("@/api/im")>("@/api/im");
  return {
    ...actual,
    createUserRequest: vi.fn(),
  };
});

vi.mock("@/api/hub", async () => {
  const actual = await vi.importActual<typeof import("@/api/hub")>("@/api/hub");
  return {
    ...actual,
    publishAgentTemplateRequest: vi.fn(),
    publishHubTemplateToCommunityRequest: vi.fn(),
  };
});

vi.mock("@/api/mcp", async () => {
  const actual = await vi.importActual<typeof import("@/api/mcp")>("@/api/mcp");
  return {
    ...actual,
    fetchAgentMCPServerSourceStatus: vi.fn(),
  };
});

const oldImage = "registry.example/opencsghq/codex:2026.5.27";
const actionImage = "registry.example/opencsghq/codex:2026.6.1";
const latestImage = "registry.example/opencsghq/codex:2026.6.8";

const oldAgent: AgentLike = {
  agent_profile: {
    image_upgrade_required: true,
    model_id: "gpt-test",
    profile_complete: true,
    provider: "codex",
  },
  id: "u-manager",
  image: oldImage,
  instructions: "reply briefly",
  model_id: "gpt-test",
  name: "manager",
  profile_complete: true,
  provider: "codex",
  role: "manager",
  runtime_kind: "codex",
  status: "running",
};

const latestAgent: AgentLike = {
  ...oldAgent,
  agent_profile: {
    ...oldAgent.agent_profile,
    image_upgrade_required: false,
  },
  image: latestImage,
};

const profile: AgentProfileLike = {
  image_upgrade_required: false,
  model_id: "gpt-test",
  profile_complete: true,
  provider: "codex",
};

const incompleteProfile: AgentProfileLike = {
  image_upgrade_required: false,
  model_id: "",
  profile_complete: false,
  provider: "csghub_lite",
};

const feishuRegistrationStorageKey = "csgclaw.im.feishuRegistrations";

const t: TranslateFn = (key) => key;

function sameAgentList(left: AgentLike[], right: AgentLike[]): boolean {
  return left.length === right.length && left.every((agent, index) => agent === right[index]);
}

function createWrapper() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
  };
}

function useAgentControllerHarness(
  options: {
    activePane?: WorkspacePane;
    agents?: AgentLike[];
    data?: IMData | null;
    hubTemplates?: AgentTemplateLike[];
    managerProfile?: AgentProfileLike | null;
    modelProviders?: ModelProviderCatalog | null;
    modelProvidersLoaded?: boolean;
    onAgentDeleted?: (item: AgentLike) => void;
    onBrowseTemplates?: () => void;
    openCSGAuthenticated?: boolean;
    openCSGAuthGuard?: OpenCSGAuthGuard;
    bootstrapConfig?: RuntimeBootstrapConfig | null;
    refreshedBootstrapConfig?: RuntimeBootstrapConfig | null;
    refreshWorkspaceBootstrapConfig?: () => Promise<RuntimeBootstrapConfig | null>;
    refreshWorkspaceModelProviders?: () => Promise<ModelProviderCatalog | null>;
    t?: TranslateFn;
    workingParticipantsForRoom?: UseAgentControllerArgs["workingParticipantsForRoom"];
  } = {},
) {
  const [agents, setAgents] = useState<AgentLike[]>(options.agents ?? [oldAgent]);
  const [managerProfile, setManagerProfile] = useState<AgentProfileLike | null>(options.managerProfile ?? null);
  const agentsPropRef = useRef<AgentLike[] | null>(options.agents ?? null);
  const refreshWorkspaceAgentsRef = useRef(vi.fn(async () => options.agents ?? [oldAgent]));
  const refreshWorkspaceBootstrapRef = useRef(vi.fn(async () => null));
  const refreshWorkspaceBootstrapConfigRef = useRef(
    options.refreshWorkspaceBootstrapConfig ?? vi.fn(async () => options.refreshedBootstrapConfig ?? null),
  );
  const refreshWorkspaceManagerProfileRef = useRef(vi.fn(async () => null));
  const refreshWorkspaceModelProvidersRef = useRef(
    options.refreshWorkspaceModelProviders ?? (async () => options.modelProviders ?? null),
  );
  const refreshWorkspaceAgents = refreshWorkspaceAgentsRef.current;
  const refreshWorkspaceBootstrap = refreshWorkspaceBootstrapRef.current;
  const refreshWorkspaceBootstrapConfig = refreshWorkspaceBootstrapConfigRef.current;
  const refreshWorkspaceManagerProfile = refreshWorkspaceManagerProfileRef.current;
  const selectAgentRef = useRef(vi.fn());
  const selectAgent = selectAgentRef.current;
  const selectConversationRef = useRef(vi.fn());
  const selectConversation = selectConversationRef.current;
  const refreshHubTemplatesRef = useRef(vi.fn(async () => undefined));
  const navigatePaneRef = useRef(vi.fn());
  const setSelectedHubTemplateIdRef = useRef(vi.fn());
  const [data, setData] = useState<IMData | null>(() => options.data ?? null);
  const openCSGAuthGuard = useMemo(
    () => openCSGAuthGuardStub(options.openCSGAuthenticated ?? false),
    [options.openCSGAuthenticated],
  );

  useEffect(() => {
    if (options.agents) {
      if (agentsPropRef.current && sameAgentList(agentsPropRef.current, options.agents)) {
        return;
      }
      agentsPropRef.current = options.agents;
      setAgents(options.agents);
    }
  }, [options.agents]);

  const setAgentsData = useCallback((value: AgentLike[] | ((current: AgentLike[]) => AgentLike[])) => {
    setAgents((current) => (typeof value === "function" ? value(current) : value));
  }, []);

  const controller = useAgentController({
    activeConversationId: "",
    activePathname: "/agents",
    activePane: options.activePane ?? { type: WorkspacePaneTypes.agent, id: "u-manager" },
    agents,
    agentsLoaded: true,
    agentsQuery: {
      data: agents,
      error: null,
      isError: false,
      isFetched: true,
    } as UseQueryResult<AgentLike[]>,
    bootstrapConfig: options.bootstrapConfig ?? null,
    data,
    hubTemplates: options.hubTemplates ?? [],
    locale: "en",
    managerProfile,
    modelProviders: options.modelProviders ?? null,
    modelProvidersLoaded: options.modelProvidersLoaded ?? false,
    onAgentDeleted: options.onAgentDeleted,
    onBrowseTemplates: options.onBrowseTemplates,
    openCSGAuthGuard: options.openCSGAuthGuard ?? openCSGAuthGuard,
    refreshHubTemplates: refreshHubTemplatesRef.current,
    refreshWorkspaceAgents,
    refreshWorkspaceBootstrap,
    refreshWorkspaceBootstrapConfig,
    refreshWorkspaceManagerProfile,
    refreshWorkspaceModelProviders: refreshWorkspaceModelProvidersRef.current,
    rooms: data?.rooms ?? [],
    navigatePane: navigatePaneRef.current,
    selectAgent,
    selectComputer: vi.fn(),
    selectConversation,
    selectHub: vi.fn(),
    setAgentsData,
    setBootstrapData: (value) => {
      setData((current) => (typeof value === "function" ? value(current) : value));
    },
    setManagerProfileData: (value) => {
      setManagerProfile((current) => (typeof value === "function" ? value(current) : value));
    },
    setSelectedHubTemplateId: setSelectedHubTemplateIdRef.current,
    t: options.t ?? t,
    workingParticipantsForRoom: options.workingParticipantsForRoom,
  });

  return {
    controller,
    managerProfile,
    refreshWorkspaceAgents,
    refreshWorkspaceBootstrap,
    refreshWorkspaceBootstrapConfig,
    refreshWorkspaceManagerProfile,
    refreshHubTemplates: refreshHubTemplatesRef.current,
    navigatePane: navigatePaneRef.current,
    setSelectedHubTemplateId: setSelectedHubTemplateIdRef.current,
    selectAgent,
    selectConversation,
  };
}

describe("useAgentController", () => {
  beforeEach(() => {
    vi.mocked(fetchAgentSkillBatch).mockImplementation(async (id, cursor, _options, signal) => {
      const items = await fetchAgentSkillSummaries(id, signal);
      return {
        items: items.slice(Number(cursor || 0), Number(cursor || 0) + 20),
        total: items.length,
        has_more: Number(cursor || 0) + 20 < items.length,
        next_cursor: Number(cursor || 0) + 20 < items.length ? String(Number(cursor || 0) + 20) : undefined,
        list_revision: "test",
      };
    });
    vi.mocked(fetchAgentMCPBatch).mockResolvedValue({
      items: [],
      total: 0,
      has_more: false,
      list_revision: "test",
    });

    vi.mocked(desktopCommand).mockReset();
    vi.mocked(batchAddAgentMCPServersRequest).mockReset();
    vi.mocked(batchDeleteAgentMCPServersRequest).mockReset();
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgentProfile).mockReset();
    vi.mocked(fetchAgentProfileDefaults).mockReset();
    vi.mocked(fetchAuthStatus).mockReset();
    vi.mocked(fetchAgentProfileModels).mockReset();
    vi.mocked(batchAddAgentSkillsRequest).mockReset();
    vi.mocked(createBotRequest).mockReset();
    vi.mocked(createManagerAgentRequest).mockReset();
    vi.mocked(createNotificationBotRequest).mockReset();
    vi.mocked(deleteAgentLikeRequest).mockReset();
    vi.mocked(deleteAgentSkillRequest).mockReset();
    vi.mocked(deleteBotRequest).mockReset();
    vi.mocked(fetchAgentMCPServers).mockReset();
    vi.mocked(fetchAgentMCPServerSourceStatus).mockReset();
    vi.mocked(fetchAgentWorkspace).mockReset();
    vi.mocked(createUserRequest).mockReset();
    vi.mocked(fetchAgentSkillSummaries).mockReset();
    vi.mocked(fetchAgentSkillsFile).mockReset();
    vi.mocked(patchNotificationBotRequest).mockReset();
    vi.mocked(fetchSkills).mockReset();
    vi.mocked(deleteFeishuParticipantRequest).mockReset();
    vi.mocked(finalizeFeishuRegistrationRequest).mockReset();
    vi.mocked(createTeamRequest).mockReset();
    vi.mocked(deleteTeamRequest).mockReset();
    vi.mocked(fetchTeams).mockReset();
    vi.mocked(updateTeamRequest).mockReset();
    vi.mocked(runAgentActionRequest).mockReset();
    vi.mocked(setAgentResourceEnabled).mockReset();
    vi.mocked(startFeishuRegistrationRequest).mockReset();
    vi.mocked(updateAgentRequest).mockReset();
    vi.mocked(patchCsgclawUserRequest).mockReset();
    vi.mocked(publishAgentTemplateRequest).mockReset();
    vi.mocked(publishHubTemplateToCommunityRequest).mockReset();
    navigationBlockerMock.current = {
      proceed: vi.fn(),
      reset: vi.fn(),
      state: "unblocked",
    };
    window.localStorage.removeItem(feishuRegistrationStorageKey);
    vi.mocked(fetchAgent).mockResolvedValueOnce(oldAgent).mockResolvedValueOnce(latestAgent);
    vi.mocked(fetchAgentProfile).mockResolvedValue(profile);
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValue(profile);
    vi.mocked(fetchAgentProfileModels).mockResolvedValue({ models: [] });
    vi.mocked(batchAddAgentSkillsRequest).mockResolvedValue(undefined);
    vi.mocked(createBotRequest).mockResolvedValue({
      ...oldAgent,
      id: "u-worker",
      name: "worker",
      participants: [
        {
          agent_id: "u-worker",
          channel: "csgclaw",
          channel_user_ref: "user-worker",
          id: "pt-worker",
          type: "agent",
        },
      ],
      role: "worker",
    });
    vi.mocked(createManagerAgentRequest).mockResolvedValue({
      ...oldAgent,
      image: "",
      runtime_kind: "codex",
    });
    vi.mocked(createNotificationBotRequest).mockResolvedValue({
      bot_type: "notification",
      id: "pt-notifier",
      name: "notifier",
      type: "notification",
      user_id: "user-notifier",
    });
    vi.mocked(deleteAgentLikeRequest).mockResolvedValue(undefined);
    vi.mocked(archiveAgent).mockReset().mockResolvedValue({});
    vi.mocked(deleteAgentSkillRequest).mockResolvedValue(undefined);
    vi.mocked(deleteBotRequest).mockResolvedValue(undefined);
    vi.mocked(fetchAgentMCPServers).mockResolvedValue({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: null,
    });
    vi.mocked(fetchAgentWorkspace).mockResolvedValue({ entries: [] });
    vi.mocked(createUserRequest).mockResolvedValue({ id: "u-worker", name: "worker" });
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([]);
    vi.mocked(fetchAgentSkillsFile).mockResolvedValue({ content: "", path: "SKILL.md", size: 0 });
    vi.mocked(patchNotificationBotRequest).mockImplementation(async (_agentID, payload) => ({
      bot_type: "notification",
      id: "pt-notifier",
      name: String(payload.name || "notifier"),
      type: "notification",
      user_id: "user-notifier",
    }));
    vi.mocked(fetchSkills).mockResolvedValue([
      { name: "alpha", description: "Alpha skill" },
      { name: "beta", description: "Beta skill" },
    ]);
    vi.mocked(deleteFeishuParticipantRequest).mockResolvedValue(undefined);
    vi.mocked(createTeamRequest).mockResolvedValue({
      created_at: "2026-06-10T00:00:00Z",
      id: "team-1",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-manager"],
      status: "active",
      title: "Untitled Team",
      updated_at: "2026-06-10T00:00:00Z",
    });
    vi.mocked(deleteTeamRequest).mockResolvedValue(undefined);
    vi.mocked(fetchTeams).mockResolvedValue([]);
    vi.mocked(updateTeamRequest).mockResolvedValue({
      created_at: "2026-06-10T00:00:00Z",
      id: "team-1",
      lead_agent_id: "agent-manager",
      member_agent_ids: ["agent-worker"],
      status: "active",
      title: "Team",
      updated_at: "2026-06-10T00:00:00Z",
    });
    vi.mocked(runAgentActionRequest).mockResolvedValue({
      ...oldAgent,
      image: actionImage,
    });
    vi.mocked(startFeishuRegistrationRequest).mockResolvedValue({
      agent_id: "u-dev",
      connect_url: "https://feishu.example/connect",
      expires_at: "2999-01-01T00:00:00Z",
      next_poll_seconds: 1,
      participant_id: "dev",
      registration_id: "reg-dev",
      status: "started",
    });
    vi.mocked(finalizeFeishuRegistrationRequest).mockResolvedValue({
      agent_id: "u-dev",
      config_saved: true,
      participant_id: "dev",
      status: "configured",
    });
    vi.mocked(batchAddAgentMCPServersRequest).mockImplementation(async (agentID, serverNames) => {
      const servers = Object.fromEntries(serverNames.map((name) => [name, { command: "uvx", args: [`${name}-mcp`] }]));
      return {
        agent_id: agentID,
        runtime_kind: "codex",
        servers,
      };
    });
    vi.mocked(batchDeleteAgentMCPServersRequest).mockResolvedValue({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {},
    });
    vi.mocked(updateAgentRequest).mockResolvedValue(latestAgent);
    vi.mocked(patchCsgclawUserRequest).mockImplementation(async (userID, payload) => ({
      avatar: payload.avatar || "",
      id: userID,
      name: userID,
    }));
  });

  afterEach(() => {
    window.localStorage.removeItem(feishuRegistrationStorageKey);
  });

  it.each([false, true])(
    "distinguishes OpenCSG login from gateway failure on save (authenticated=%s)",
    async (authenticated) => {
      const openProfile = { ...profile, provider: "opencsg", model_provider_id: "opencsg" };
      const agent = { ...oldAgent, provider: "opencsg", model_provider_id: "opencsg", agent_profile: openProfile };
      vi.mocked(fetchAgent).mockReset().mockResolvedValue(agent);
      vi.mocked(fetchAgentProfile).mockResolvedValue(openProfile);
      vi.mocked(fetchAgentProfileModels).mockResolvedValue({ models: ["gpt-5.4-nano"] });
      vi.mocked(updateAgentRequest).mockRejectedValue({
        status: 502,
        code: "model_unavailable",
        message: "Model unavailable",
      } satisfies ApiError);
      const login = vi.fn(async () => {});
      const status = { ...emptyAuthStatus(), authenticated, logged_in_at: authenticated ? "2026-10-14T00:00:00Z" : "" };
      const { result } = renderHook(
        () => {
          const guard = useOpenCSGAuthGuard({ login, status });
          const { controller } = useAgentControllerHarness({ agents: [agent], openCSGAuthGuard: guard });
          return { view: controller.agentViewProps, guard };
        },
        { wrapper: createWrapper() },
      );
      await waitFor(() => expect(result.current.view.draft?.model_provider_id).toBe("opencsg"));
      await waitFor(() => expect(result.current.view.modelDirectory).toContain("gpt-5.4-nano"));
      vi.mocked(fetchAgentProfileModels)
        .mockClear()
        .mockResolvedValue({ models: ["qwen3.8-flash"] });
      act(() => result.current.view.onDraftChange?.({ ...result.current.view.draft!, model_id: "gpt-5.4-nano" }));
      await act(async () => {
        await result.current.view.onSave?.();
      });
      expect(result.current.guard.dialogOpen).toBe(!authenticated);
      expect(result.current.guard.authenticated).toBe(authenticated);
      expect(updateAgentRequest).toHaveBeenCalledTimes(authenticated ? 1 : 0);
      expect(result.current.view.modelSaveError).toBe(authenticated ? "Model unavailable" : undefined);
      expect(result.current.view.draft?.model_id).toBe("gpt-5.4-nano");
      expect(fetchAgentProfileModels).not.toHaveBeenCalled();
      expect(result.current.view.modelSaveBlocked).toBe(false);
    },
  );

  it.each([true, false])(
    "checks the OpenCSG login after a model probe returns 401 (authenticated=%s)",
    async (authenticated) => {
      vi.mocked(fetchAuthStatus).mockResolvedValueOnce({ authenticated });
      const authenticationError = { status: 401, code: "auth_required", message: "Sign in required" };
      const opencsgProfile = { ...profile, provider: "opencsg", model_provider_id: "opencsg" };
      const agent = { ...oldAgent, provider: "opencsg", model_provider_id: "opencsg", agent_profile: opencsgProfile };
      vi.mocked(fetchAgent).mockReset().mockResolvedValue(agent);
      vi.mocked(fetchAgentProfile).mockResolvedValue(opencsgProfile);
      vi.mocked(fetchAgentProfileModels).mockRejectedValue(authenticationError);
      const login = vi.fn(async () => {});
      const status = { ...emptyAuthStatus(), authenticated: true, logged_in_at: "2026-10-14T00:00:00Z" };
      const { result } = renderHook(
        () => {
          const guard = useOpenCSGAuthGuard({ login, status });
          const { controller } = useAgentControllerHarness({ agents: [agent], openCSGAuthGuard: guard });
          return { controller, guard };
        },
        { wrapper: createWrapper() },
      );
      await waitFor(() => expect(result.current.controller.agentViewProps.modelError).toEqual(authenticationError));
      await waitFor(() => expect(fetchAuthStatus).toHaveBeenCalledOnce());
      expect(result.current.guard.authenticated).toBe(authenticated);
      expect(result.current.guard.dialogOpen).toBe(false);
      expect(result.current.controller.agentViewProps.item?.id).toBe(agent.id);
      vi.mocked(fetchAgentProfileModels)
        .mockClear()
        .mockResolvedValue({ models: ["valid-model"] });
      await act(async () => {
        await result.current.controller.agentViewProps.onRetryModels();
      });
      expect(fetchAgentProfileModels).toHaveBeenCalledTimes(authenticated ? 1 : 0);
      expect(result.current.guard.dialogOpen).toBe(!authenticated);
      expect(login).not.toHaveBeenCalled();
    },
  );

  it("prefills the selected agent page draft before full agent/profile requests finish", async () => {
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgentProfile).mockReset();
    let resolveAgent!: (value: AgentLike) => void;
    let resolveProfile!: (value: AgentProfileLike) => void;
    const pendingAgent = new Promise<AgentLike>((resolve) => {
      resolveAgent = resolve;
    });
    const pendingProfile = new Promise<AgentProfileLike>((resolve) => {
      resolveProfile = resolve;
    });
    vi.mocked(fetchAgent).mockReturnValue(pendingAgent);
    vi.mocked(fetchAgentProfile).mockReturnValue(pendingProfile);

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.draft?.image).toBe(oldImage));
    expect(result.current.agentViewProps.savedDraft?.image).toBe(oldImage);
    expect(result.current.agentViewProps.hasUnsavedChanges).toBe(false);
    expect(fetchAgent).toHaveBeenCalledWith("u-manager");
    expect(fetchAgentProfile).toHaveBeenCalledWith("u-manager");

    await act(async () => {
      resolveAgent(oldAgent);
      resolveProfile(profile);
      await Promise.all([pendingAgent, pendingProfile]);
    });
  });

  it("discards unsaved changes before proceeding to another agent profile", async () => {
    const workerAgent: AgentLike = {
      ...oldAgent,
      agent_profile: {
        ...oldAgent.agent_profile,
        model_id: "worker-model",
      },
      id: "u-worker",
      model_id: "worker-model",
      name: "worker",
      role: "worker",
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgentProfile).mockReset();
    vi.mocked(fetchAgent).mockImplementation(async (id) => (id === workerAgent.id ? workerAgent : oldAgent));
    vi.mocked(fetchAgentProfile).mockImplementation(async (id) =>
      id === workerAgent.id ? (workerAgent.agent_profile ?? {}) : (oldAgent.agent_profile ?? {}),
    );
    const proceed = vi.fn();
    const reset = vi.fn();

    const { result, rerender } = renderHook(
      ({ activePane }) =>
        useAgentControllerHarness({
          activePane,
          agents: [oldAgent, workerAgent],
        }).controller,
      {
        initialProps: {
          activePane: { type: WorkspacePaneTypes.agent, id: String(oldAgent.id) } as WorkspacePane,
        },
        wrapper: createWrapper(),
      },
    );

    await waitFor(() => expect(result.current.agentViewProps.draft?.model_id).toBe("gpt-test"));
    act(() => {
      result.current.agentViewProps.onDraftChange?.({
        ...result.current.agentViewProps.draft!,
        model_id: "unsaved-model",
      });
    });
    expect(result.current.agentViewProps.hasUnsavedChanges).toBe(true);

    navigationBlockerMock.current = { proceed, reset, state: "blocked" };
    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: String(oldAgent.id) } });

    await waitFor(() => expect(result.current.agentEditExitDialogProps.open).toBe(true));
    expect(proceed).not.toHaveBeenCalled();

    await act(async () => result.current.agentEditExitDialogProps.onContinue());
    expect(reset).toHaveBeenCalledOnce();
    expect(result.current.agentEditExitDialogProps.open).toBe(false);
    expect(result.current.agentViewProps.draft?.model_id).toBe("unsaved-model");

    navigationBlockerMock.current = { proceed, reset, state: "unblocked" };
    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: String(oldAgent.id) } });
    navigationBlockerMock.current = { proceed, reset, state: "blocked" };
    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: String(oldAgent.id) } });
    await waitFor(() => expect(result.current.agentEditExitDialogProps.open).toBe(true));
    await act(async () => result.current.agentEditExitDialogProps.onDiscard());
    expect(proceed).toHaveBeenCalledOnce();
    await waitFor(() => expect(result.current.agentViewProps.hasUnsavedChanges).toBe(false));
    expect(result.current.agentViewProps.draft?.model_id).toBe("gpt-test");

    navigationBlockerMock.current = {
      proceed: vi.fn(),
      reset: vi.fn(),
      state: "unblocked",
    };
    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: String(workerAgent.id) } });

    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe(workerAgent.id));
    await waitFor(() => expect(result.current.agentViewProps.draft?.model_id).toBe("worker-model"));
    expect(result.current.agentViewProps.savedDraft?.model_id).toBe("worker-model");
    expect(result.current.agentViewProps.hasUnsavedChanges).toBe(false);
  });

  it("keeps failed providers hidden even after live discovery", async () => {
    const csghubLiteAgent: AgentLike = {
      id: "u-manager",
      name: "manager",
      role: "manager",
      runtime_kind: "codex",
      status: "running",
      provider: "csghub_lite",
      model_provider_id: "csghub-lite",
      model_id: "",
      profile_complete: false,
      agent_profile: {
        provider: "csghub_lite",
        model_provider_id: "csghub-lite",
        model_id: "",
        profile_complete: false,
      },
    };
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "csghub-lite",
          kind: "csghub_lite",
          display_name: "CSGHub Lite",
          builtin: true,
          models: [],
          status: "failed",
        },
      ],
    });
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgentProfile).mockReset();
    vi.mocked(fetchAgentProfileModels).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(csghubLiteAgent);
    vi.mocked(fetchAgentProfile).mockResolvedValue(csghubLiteAgent.agent_profile ?? {});
    vi.mocked(fetchAgentProfileModels).mockResolvedValue({ models: ["Qwen/Qwen3-0.6B-GGUF"] });

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [csghubLiteAgent],
          managerProfile: csghubLiteAgent.agent_profile,
          modelProviders: catalog,
          modelProvidersLoaded: true,
        }).controller,
      { wrapper: createWrapper() },
    );

    await waitFor(() =>
      expect(fetchAgentProfileModels).toHaveBeenCalledWith(expect.objectContaining({ provider: "csghub_lite" })),
    );
    await waitFor(() => expect(result.current.agentViewProps.draft?.model_id).toBe("Qwen/Qwen3-0.6B-GGUF"));
    expect(result.current.agentViewProps.modelOptions).toEqual([]);
    expect(result.current.agentViewProps.modelError).toBeNull();
  });

  it("merges the selected agent readiness observation into the shared agent item", async () => {
    const inspectedAgent: AgentLike = {
      ...oldAgent,
      runtime: {
        state: "running",
        availability: {
          state: "degraded",
          reason: "control_plane_unavailable",
          expires_at: "2099-01-01T00:00:00Z",
        },
      },
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(inspectedAgent);

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.item?.runtime?.availability?.state).toBe("degraded"));
    expect(result.current.agentViewProps.item?.runtime?.availability?.reason).toBe("control_plane_unavailable");
  });

  it("refreshes the selected agent detail from a cache-busted agent fetch after upgrade", async () => {
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.draft?.image).toBe(oldImage));
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(1));

    await act(async () => {
      await result.current.agentViewProps.onUpgrade?.(oldAgent);
    });

    await waitFor(() => expect(result.current.agentViewProps.item?.image).toBe(latestImage));
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(2));
    expect(result.current.agentViewProps.draft?.image).toBe(latestImage);
    expect(result.current.agentViewProps.savedDraft?.image).toBe(latestImage);
    expect(runAgentActionRequest).toHaveBeenCalledWith("u-manager", "upgrade");
    expect(fetchAgent).toHaveBeenLastCalledWith("u-manager", { cacheBust: true });
  });

  it("recreates the manager directly from the agent action without opening a modal", async () => {
    const recreatedManager: AgentLike = {
      ...oldAgent,
      image: "",
      runtime_kind: "codex",
      status: "running",
    };
    let resolveRecreate!: (value: AgentLike) => void;
    const pendingRecreate = new Promise<AgentLike>((resolve) => {
      resolveRecreate = resolve;
    });
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(recreatedManager);
    vi.mocked(createManagerAgentRequest).mockReturnValue(pendingRecreate);

    const { result } = renderHook(() => useAgentControllerHarness({ agents: [recreatedManager] }).controller, {
      wrapper: createWrapper(),
    });

    let recreatePromise!: Promise<void>;
    act(() => {
      recreatePromise = result.current.agentViewProps.onRecreate(recreatedManager) as Promise<void>;
    });

    await waitFor(() => expect(result.current.agentViewProps.notice).toBe("managerRecreateInProgress"));
    expect(result.current.agentViewProps.noticeTone).toBe("info");
    expect(result.current.agentViewProps.busyKey).toBe("u-manager:recreate");

    await act(async () => {
      resolveRecreate(recreatedManager);
      await recreatePromise;
    });

    expect(createManagerAgentRequest).toHaveBeenCalledWith();
    expect(runAgentActionRequest).not.toHaveBeenCalled();
    expect(result.current).not.toHaveProperty("managerRebuildModalProps");
    expect(result.current.agentViewProps.notice).toBe("managerRecreateSucceeded");
    expect(result.current.agentViewProps.noticeTone).toBe("success");
  });

  it("keeps manager recreation notices out of another agent profile", async () => {
    const recreatedManager: AgentLike = {
      ...oldAgent,
      id: "agent-manager",
      image: "",
      runtime_kind: "codex",
      status: "running",
    };
    const worker: AgentLike = {
      ...recreatedManager,
      id: "agent-dev",
      name: "dev",
      role: "worker",
    };
    let resolveRecreate!: (value: AgentLike) => void;
    const pendingRecreate = new Promise<AgentLike>((resolve) => {
      resolveRecreate = resolve;
    });
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(recreatedManager);
    vi.mocked(createManagerAgentRequest).mockReturnValue(pendingRecreate);

    const { result, rerender } = renderHook(
      ({ activePane }: { activePane: WorkspacePane }) =>
        useAgentControllerHarness({
          activePane,
          agents: [recreatedManager, worker],
        }).controller,
      {
        initialProps: { activePane: { type: WorkspacePaneTypes.agent, id: "agent-manager" } },
        wrapper: createWrapper(),
      },
    );

    let recreatePromise!: Promise<void>;
    act(() => {
      recreatePromise = result.current.agentViewProps.onRecreate(recreatedManager) as Promise<void>;
    });
    await waitFor(() => expect(result.current.agentViewProps.notice).toBe("managerRecreateInProgress"));

    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: "agent-dev" } });

    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("agent-dev"));
    expect(result.current.agentViewProps.notice).toBe("");

    await act(async () => {
      resolveRecreate(recreatedManager);
      await recreatePromise;
    });

    expect(result.current.agentViewProps.item?.id).toBe("agent-dev");
    expect(result.current.agentViewProps.notice).toBe("");

    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: "agent-manager" } });

    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("agent-manager"));
    expect(result.current.agentViewProps.notice).toBe("managerRecreateSucceeded");
    expect(result.current.agentViewProps.noticeTone).toBe("success");
  });

  it("recreates the manager and a worker concurrently with independent status", async () => {
    const recreatedManager: AgentLike = {
      ...oldAgent,
      id: "agent-manager",
      image: "",
      runtime_kind: "codex",
      status: "running",
    };
    const worker: AgentLike = {
      ...recreatedManager,
      id: "agent-dev",
      name: "dev",
      role: "worker",
    };
    let resolveManagerRecreate!: (value: AgentLike) => void;
    let resolveWorkerRecreate!: (value: AgentLike) => void;
    const pendingManagerRecreate = new Promise<AgentLike>((resolve) => {
      resolveManagerRecreate = resolve;
    });
    const pendingWorkerRecreate = new Promise<AgentLike>((resolve) => {
      resolveWorkerRecreate = resolve;
    });
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockImplementation(async (agentID) =>
      String(agentID).includes("manager") ? recreatedManager : worker,
    );
    vi.mocked(createManagerAgentRequest).mockReturnValue(pendingManagerRecreate);
    vi.mocked(runAgentActionRequest).mockReturnValue(pendingWorkerRecreate);

    const { result, rerender } = renderHook(
      ({ activePane }: { activePane: WorkspacePane }) =>
        useAgentControllerHarness({
          activePane,
          agents: [recreatedManager, worker],
        }).controller,
      {
        initialProps: { activePane: { type: WorkspacePaneTypes.agent, id: "agent-manager" } },
        wrapper: createWrapper(),
      },
    );

    let managerRecreatePromise!: Promise<void>;
    act(() => {
      managerRecreatePromise = result.current.agentViewProps.onRecreate(recreatedManager) as Promise<void>;
    });

    await waitFor(() => expect(result.current.agentViewProps.notice).toBe("managerRecreateInProgress"));
    expect(result.current.agentViewProps.busyKey).toBe("agent-manager:recreate");

    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: "agent-dev" } });
    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("agent-dev"));

    let workerRecreatePromise!: Promise<void>;
    act(() => {
      workerRecreatePromise = result.current.agentViewProps.onRecreate(worker) as Promise<void>;
    });

    await waitFor(() => expect(runAgentActionRequest).toHaveBeenCalledWith("agent-dev", "recreate"));
    expect(result.current.agentViewProps.notice).toBe("agentRecreateInProgress");
    expect(result.current.agentViewProps.busyKey).toBe("agent-dev:recreate");

    act(() => {
      void result.current.agentViewProps.onRecreate(worker);
    });
    expect(runAgentActionRequest).toHaveBeenCalledTimes(1);

    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: "agent-manager" } });
    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("agent-manager"));
    expect(result.current.agentViewProps.notice).toBe("managerRecreateInProgress");
    expect(result.current.agentViewProps.busyKey).toBe("agent-manager:recreate");

    await act(async () => {
      resolveWorkerRecreate(worker);
      await workerRecreatePromise;
    });

    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: "agent-dev" } });
    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("agent-dev"));
    expect(result.current.agentViewProps.notice).toBe("agentRecreateSucceeded");
    expect(result.current.agentViewProps.busyKey).toBe("");

    rerender({ activePane: { type: WorkspacePaneTypes.agent, id: "agent-manager" } });
    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("agent-manager"));
    expect(result.current.agentViewProps.notice).toBe("managerRecreateInProgress");
    expect(result.current.agentViewProps.busyKey).toBe("agent-manager:recreate");

    await act(async () => {
      resolveManagerRecreate(recreatedManager);
      await managerRecreatePromise;
    });

    expect(result.current.agentViewProps.notice).toBe("managerRecreateSucceeded");
    expect(result.current.agentViewProps.busyKey).toBe("");
  });

  it("shows recreation progress and success for the selected worker", async () => {
    const worker: AgentLike = {
      ...oldAgent,
      agent_profile: {
        ...oldAgent.agent_profile,
        image_upgrade_required: false,
      },
      id: "agent-dev",
      image: "",
      name: "dev",
      role: "worker",
      runtime_kind: "codex",
    };
    let resolveRecreate!: (value: AgentLike) => void;
    const pendingRecreate = new Promise<AgentLike>((resolve) => {
      resolveRecreate = resolve;
    });
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(worker);
    vi.mocked(runAgentActionRequest).mockReturnValue(pendingRecreate);
    const namedAgentT: TranslateFn = (key, params = {}) => {
      if (key === "agentRecreateInProgress") {
        return `Recreating ${params.name}...`;
      }
      if (key === "agentRecreateSucceeded") {
        return `${params.name} recreated.`;
      }
      return key;
    };

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "agent-dev" },
          agents: [worker],
          t: namedAgentT,
        }).controller,
      { wrapper: createWrapper() },
    );

    let recreatePromise!: Promise<void>;
    act(() => {
      recreatePromise = result.current.agentViewProps.onRecreate(worker) as Promise<void>;
    });

    await waitFor(() => expect(result.current.agentViewProps.notice).toBe("Recreating dev..."));
    expect(result.current.agentViewProps.noticeTone).toBe("info");
    expect(result.current.agentViewProps.busyKey).toBe("agent-dev:recreate");

    await act(async () => {
      resolveRecreate(worker);
      await recreatePromise;
    });

    expect(runAgentActionRequest).toHaveBeenCalledWith("agent-dev", "recreate");
    expect(result.current.agentViewProps.notice).toBe("dev recreated.");
    expect(result.current.agentViewProps.noticeTone).toBe("success");
  });

  it.each(["zh", "en"] as const)("keeps startup diagnostics on the selected Agent page in %s", async (locale) => {
    const worker: AgentLike = { ...oldAgent, id: "agent-dev", name: "dev", role: "worker", runtime_kind: "codex" };
    const message = "start codex app-server: executable file not found";
    const translate = createTranslator(locale);
    vi.mocked(runAgentActionRequest).mockRejectedValueOnce({ status: 400, message } satisfies ApiError);
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: worker.id },
          agents: [worker],
          t: translate,
        }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.agentViewProps.onStart(worker);
    });
    expect(runAgentActionRequest).toHaveBeenCalledWith(worker.id, "start");
    expect(result.current.agentViewProps.saveError).toContain(message);
    expect(result.current.agentViewProps.saveError).toContain("HTTP 400");
  });

  it("exposes the billing URL when recreating the selected worker fails for insufficient balance", async () => {
    const worker: AgentLike = {
      ...oldAgent,
      id: "agent-dev",
      name: "dev",
      role: "worker",
      runtime_kind: "codex",
    };
    vi.mocked(runAgentActionRequest).mockRejectedValueOnce({
      status: 402,
      code: "insufficient_balance",
      message: "Insufficient balance",
      billingURL: "https://opencsg-stg.com/settings/billing",
    } satisfies ApiError);
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "agent-dev" },
          agents: [worker],
        }).controller,
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.agentViewProps.onRecreate(worker);
    });

    expect(result.current.agentViewProps.saveError).toBe("Insufficient balance\nHTTP 402 · insufficient_balance");
    expect(result.current.agentViewProps.saveBillingURL).toBe("https://opencsg-stg.com/settings/billing");
  });

  it("approves desktop sharing from the chat action card", async () => {
    vi.mocked(desktopCommand).mockResolvedValue({ shared: true, share_id: "active" });
    const { result } = renderHook(() => useAgentControllerHarness({}).controller, { wrapper: createWrapper() });
    const message = {
      id: "message-1",
      metadata: { csgclaw: { computer_use_request: { request_id: "approval-1", room_id: "room-1" } } },
    };

    let approval!: Promise<void>;
    act(() => {
      approval = result.current.handleMessageAction(
        { id: ACTION_CONFIRM_COMPUTER_USE, label: "Share desktop" },
        message,
      );
    });

    await waitFor(() => expect(result.current.messageActionBusy).toBe(`message-1:${ACTION_CONFIRM_COMPUTER_USE}`));
    expect(desktopCommand).toHaveBeenCalledWith("room-1", { action: "share", approval_id: "approval-1" });

    await act(async () => {
      await approval;
    });

    expect(result.current.messageActionBusy).toBe("");
    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_CONFIRM_COMPUTER_USE}`,
      message: "computerUse.shareCardApproved",
      tone: "success",
    });
  });

  it.each([
    [new Error("Desktop unavailable"), "Desktop unavailable"],
    [{ status: 422, code: "desktop_dependency_missing" }, "computerUse.desktop_dependency_missing"],
    [{ status: 422, code: "desktop_screen_permission" }, "computerUse.desktop_screen_permission"],
  ] as const)("reports desktop sharing failures from the chat action card: %s", async (error, message) => {
    vi.mocked(desktopCommand).mockRejectedValue(error);
    const { result } = renderHook(() => useAgentControllerHarness({}).controller, { wrapper: createWrapper() });

    await act(async () => {
      await result.current.handleMessageAction(
        { id: ACTION_CONFIRM_COMPUTER_USE, label: "Share desktop" },
        {
          id: "message-1",
          metadata: { csgclaw: { computer_use_request: { request_id: "approval-1", room_id: "room-1" } } },
        },
      );
    });

    expect(desktopCommand).toHaveBeenCalledWith("room-1", { action: "share", approval_id: "approval-1" });
    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_CONFIRM_COMPUTER_USE}`,
      message,
      desktopPermission:
        message === "computerUse.desktop_screen_permission"
          ? { room: "room-1", code: "desktop_screen_permission" }
          : undefined,
      tone: "error",
    });
  });

  it("declines a desktop request from the chat action card", async () => {
    vi.mocked(desktopCommand).mockResolvedValue({ status: "declined" });
    const { result } = renderHook(() => useAgentControllerHarness({}).controller, { wrapper: createWrapper() });

    await act(async () => {
      await result.current.handleMessageAction(
        { id: ACTION_DENY_COMPUTER_USE, label: "Decline" },
        {
          id: "message-1",
          metadata: { csgclaw: { computer_use_request: { request_id: "approval-1", room_id: "room-1" } } },
        },
      );
    });

    expect(desktopCommand).toHaveBeenCalledWith("room-1", { action: "deny", approval_id: "approval-1" });
    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_DENY_COMPUTER_USE}`,
      message: "computerUse.shareCardDeclined",
      tone: "success",
    });
  });

  it("refuses to answer a desktop card without the server request id", async () => {
    const { result } = renderHook(() => useAgentControllerHarness({}).controller, { wrapper: createWrapper() });

    await act(async () => {
      await result.current.handleMessageAction(
        { id: ACTION_CONFIRM_COMPUTER_USE, label: "Share desktop" },
        { id: "message-1", metadata: { csgclaw: { computer_use_request: { room_id: "room-1" } } } },
      );
    });

    expect(desktopCommand).not.toHaveBeenCalled();
    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_CONFIRM_COMPUTER_USE}`,
      message: "computerUse.shareCardMissingRequest",
      tone: "error",
    });
  });

  it("recreates the manager directly from a chat action card and keeps card busy feedback", async () => {
    const recreatedManager: AgentLike = {
      ...oldAgent,
      image: "",
      runtime_kind: "codex",
      status: "running",
    };
    let resolveRecreate!: (value: AgentLike) => void;
    const pendingRecreate = new Promise<AgentLike>((resolve) => {
      resolveRecreate = resolve;
    });
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(recreatedManager);
    vi.mocked(createManagerAgentRequest).mockReturnValue(pendingRecreate);

    const { result } = renderHook(() => useAgentControllerHarness({ agents: [recreatedManager] }).controller, {
      wrapper: createWrapper(),
    });

    let recreatePromise!: Promise<void>;
    act(() => {
      recreatePromise = result.current.handleMessageAction(
        { id: ACTION_REBUILD_MANAGER, label: "Recreate" },
        { id: "message-1" },
      );
    });

    await waitFor(() => expect(result.current.messageActionBusy).toBe(`message-1:${ACTION_REBUILD_MANAGER}`));
    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_REBUILD_MANAGER}`,
      message: "managerRecreateInProgress",
      tone: "info",
    });

    await act(async () => {
      resolveRecreate(recreatedManager);
      await recreatePromise;
    });

    expect(createManagerAgentRequest).toHaveBeenCalledWith();
    expect(result.current.messageActionBusy).toBe("");
    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_REBUILD_MANAGER}`,
      message: "managerRecreateSucceeded",
      tone: "success",
    });
  });

  it("reports manager recreation failure when the replacement never reaches running", async () => {
    vi.useFakeTimers();
    try {
      const stalledManager: AgentLike = {
        ...oldAgent,
        image: "",
        runtime_kind: "codex",
        status: "starting",
      };
      vi.mocked(fetchAgent).mockReset();
      vi.mocked(fetchAgent).mockResolvedValue(stalledManager);
      vi.mocked(createManagerAgentRequest).mockResolvedValue(stalledManager);

      const { result } = renderHook(() => useAgentControllerHarness({ agents: [stalledManager] }).controller, {
        wrapper: createWrapper(),
      });

      let recreatePromise!: Promise<void>;
      act(() => {
        recreatePromise = result.current.handleMessageAction(
          { id: ACTION_REBUILD_MANAGER, label: "Recreate" },
          { id: "message-1" },
        );
      });

      await act(async () => {
        await vi.advanceTimersByTimeAsync(120_000);
        await recreatePromise;
      });

      expect(result.current.messageActionFeedback).toEqual({
        key: `message-1:${ACTION_REBUILD_MANAGER}`,
        message: "managerRecreateNotRunning",
        tone: "error",
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows manager recreation failures on both direct action surfaces", async () => {
    const manager: AgentLike = {
      ...oldAgent,
      image: "",
      runtime_kind: "codex",
      status: "running",
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(manager);
    vi.mocked(createManagerAgentRequest).mockRejectedValue(new Error("Manager recreate failed"));

    const { result } = renderHook(() => useAgentControllerHarness({ agents: [manager] }).controller, {
      wrapper: createWrapper(),
    });

    await act(async () => {
      await result.current.agentViewProps.onRecreate(manager);
    });

    expect(result.current.agentViewProps.notice).toBe("");
    expect(result.current.agentViewProps.saveError).toBe("Manager recreate failed");

    await act(async () => {
      await result.current.handleMessageAction({ id: ACTION_REBUILD_MANAGER, label: "Recreate" }, { id: "message-1" });
    });

    expect(result.current.messageActionFeedback).toEqual({
      key: `message-1:${ACTION_REBUILD_MANAGER}`,
      message: "Manager recreate failed",
      tone: "error",
    });
  });

  it("archives an agent without calling the permanent delete endpoint", async () => {
    const onAgentDeleted = vi.fn();
    const { result } = renderHook(() => useAgentControllerHarness({ onAgentDeleted }).controller, {
      wrapper: createWrapper(),
    });

    await act(async () => {
      await result.current.agentViewProps.onDelete?.(oldAgent);
    });

    expect(archiveAgent).toHaveBeenCalledWith(oldAgent.id);
    expect(deleteAgentLikeRequest).not.toHaveBeenCalled();
    expect(deleteBotRequest).not.toHaveBeenCalled();
    expect(onAgentDeleted).toHaveBeenCalledWith(oldAgent);
  });

  it.each([
    { role: "lead", count: 1 },
    { role: "member", count: 2 },
  ])("archives a $role while preserving $count team references", async ({ role, count }) => {
    const worker: AgentLike = {
      ...oldAgent,
      id: "agent-worker",
      name: "Worker",
      role: "worker",
      user_id: "user-worker",
    };
    const team: WorkspaceTeam = {
      id: "team-1",
      title: "Team",
      lead_agent_id: role === "lead" ? "u-worker" : "u-manager",
      member_agent_ids: role === "member" ? ["user-worker"] : [],
      status: "active",
      created_at: "",
      updated_at: "",
    };
    const translate = createTranslator("zh");
    const { result } = renderHook(() => useAgentControllerHarness({ agents: [oldAgent, worker], t: translate }), {
      wrapper: createWrapper(),
    });
    await waitFor(() => expect(result.current.controller.teamsLoading).toBe(false));
    // The team was created after this view loaded; cached teams must not allow deletion.
    const otherTeam = {
      ...team,
      id: "team-2",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-worker", "user-worker"],
    };
    const unrelatedTeam = { ...team, id: "unrelated", lead_agent_id: "u-manager", member_agent_ids: [] };
    vi.mocked(fetchTeams).mockResolvedValue(count === 2 ? [team, otherTeam, unrelatedTeam] : [team, unrelatedTeam]);
    await act(async () => {
      const block = await result.current.controller.agentViewProps.onCheckDelete(worker);
      expect(block).toBeNull();
      block?.onResolve?.();
    });
    expect(result.current.navigatePane).not.toHaveBeenCalled();
    expect(result.current.controller.createTeamModalProps).toBeNull();
    await act(async () => {
      await result.current.controller.agentViewProps.onDelete(worker);
    });
    expect(deleteAgentLikeRequest).not.toHaveBeenCalled();
    expect(deleteTeamRequest).not.toHaveBeenCalled();
    expect(updateTeamRequest).not.toHaveBeenCalled();
  });

  it.each([true, false])("checks active work without blocking idle room members (working: %s)", async (working) => {
    const worker: AgentLike = { ...oldAgent, id: "agent-worker", role: "worker", user_id: "user-worker" };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [oldAgent, worker],
          activePane: { type: WorkspacePaneTypes.agent, id: String(worker.id) },
          data: { users: [], rooms: [{ id: "room-1", members: ["user-worker"], messages: [] }] },
          workingParticipantsForRoom: () =>
            working ? [{ id: "user-worker", name: "Worker", participantID: "pt-worker" }] : [],
        }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.agentViewProps.onDelete(worker);
    });
    expect(archiveAgent).toHaveBeenCalledWith(worker.id);
    expect(deleteAgentLikeRequest).not.toHaveBeenCalled();
  });

  it("archive does not depend on fetching teams", async () => {
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.teamsLoading).toBe(false));
    vi.mocked(fetchTeams).mockRejectedValue(new Error("Team service unavailable"));
    await act(async () => {
      await result.current.agentViewProps.onDelete(oldAgent);
    });
    expect(deleteAgentLikeRequest).not.toHaveBeenCalled();
    expect(archiveAgent).toHaveBeenCalledWith(oldAgent.id);
  });

  it("preserves deletion of notification participants when the team service is unavailable", async () => {
    const notifier: AgentLike = { id: "pt-notifier", bot_type: "notification", type: "notification", name: "Alerts" };
    const { result } = renderHook(() => useAgentControllerHarness({ agents: [notifier] }).controller, {
      wrapper: createWrapper(),
    });
    await waitFor(() => expect(result.current.teamsLoading).toBe(false));
    vi.mocked(fetchTeams).mockRejectedValue(new Error("Team service unavailable"));
    await act(async () => {
      await result.current.agentViewProps.onDelete(notifier);
    });
    expect(deleteAgentLikeRequest).toHaveBeenCalledWith(notifier);
  });

  it("keeps the profile detail open when deleting the agent fails", async () => {
    const onAgentDeleted = vi.fn();
    vi.mocked(archiveAgent).mockRejectedValueOnce(new Error("Archive failed"));
    const { result } = renderHook(() => useAgentControllerHarness({ onAgentDeleted }).controller, {
      wrapper: createWrapper(),
    });

    await act(async () => {
      await result.current.agentViewProps.onDelete?.(oldAgent);
    });

    expect(onAgentDeleted).not.toHaveBeenCalled();
  });

  it("keeps the agent module selected and switches to the adjacent agent after deletion", async () => {
    const worker: AgentLike = { ...oldAgent, id: "u-worker", name: "Worker", role: "worker" };
    const adjacent: AgentLike = { ...worker, id: "u-adjacent", name: "Adjacent" };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: String(worker.id) },
          agents: [oldAgent, worker, adjacent],
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.agentViewProps.onDelete?.(worker);
    });

    expect(result.current.selectAgent).toHaveBeenCalledWith(expect.objectContaining({ id: adjacent.id }), {
      replace: true,
    });
  });

  it("refreshes the selected agent workspace after saving manager profile changes without renaming manager", async () => {
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.draft?.image).toBe(oldImage));
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(1));
    act(() => {
      const draft = result.current.agentViewProps.draft;
      result.current.agentViewProps.onDraftChange?.({
        ...draft!,
        description: "updated manager profile",
        name: "管理员",
      });
    });

    await act(async () => {
      await result.current.agentViewProps.onSave?.();
    });

    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(2));
    expect(updateAgentRequest).toHaveBeenCalledWith(
      "u-manager",
      expect.objectContaining({ instructions: "reply briefly" }),
    );
    const payload = vi.mocked(updateAgentRequest).mock.calls[0]?.[1];
    expect(payload).not.toHaveProperty("name");
    expect(payload).not.toHaveProperty("agent_profile");
  });

  it("updates the live manager profile after changing its model provider", async () => {
    const openCSGManager: AgentLike = {
      ...oldAgent,
      agent_profile: {
        ...oldAgent.agent_profile,
        model_id: "qwen3.7-plus",
        model_provider_id: "opencsg",
        provider: "api",
      },
      model_id: "qwen3.7-plus",
      model_provider_id: "opencsg",
      provider: "api",
    };
    const savedManager: AgentLike = {
      ...openCSGManager,
      model_config: {
        ...openCSGManager.agent_profile,
        model_id: "deepseek-v4-pro",
        model_provider_id: "ds",
      },
      model_id: "deepseek-v4-pro",
      model_provider_id: "ds",
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValueOnce(openCSGManager).mockResolvedValue(savedManager);
    vi.mocked(fetchAgentProfile).mockResolvedValue(openCSGManager.agent_profile ?? {});
    vi.mocked(updateAgentRequest).mockResolvedValue(savedManager);

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [openCSGManager],
          managerProfile: openCSGManager.agent_profile,
          openCSGAuthenticated: true,
        }),
      { wrapper: createWrapper() },
    );

    await waitFor(() => expect(result.current.controller.agentViewProps.draft?.model_provider_id).toBe("opencsg"));
    act(() => {
      result.current.controller.agentViewProps.onDraftChange?.({
        ...result.current.controller.agentViewProps.draft!,
        model_id: "deepseek-v4-pro",
        model_provider_id: "ds",
      });
    });

    await act(async () => {
      await result.current.controller.agentViewProps.onSave?.();
    });

    await waitFor(() => expect(result.current.managerProfile?.model_provider_id).toBe("ds"));
    expect(result.current.managerProfile?.model_id).toBe("deepseek-v4-pro");
    expect(result.current.refreshWorkspaceManagerProfile).not.toHaveBeenCalled();
  });

  it.each([
    ["codex", true],
    ["dsh", false],
  ] as const)("checks whether %s needs a model probe before saving runtime settings", async (runtimeKind, blocked) => {
    const agentProfile: AgentProfileLike = { ...profile, provider: "csghub", model_provider_id: "opencsg" };
    const agent: AgentLike = {
      ...oldAgent,
      runtime_kind: runtimeKind,
      provider: "csghub",
      model_provider_id: "opencsg",
      agent_profile: agentProfile,
    };
    vi.mocked(fetchAgent).mockReset().mockResolvedValue(agent);
    vi.mocked(fetchAgentProfile).mockResolvedValue(agentProfile);
    vi.mocked(fetchAgentProfileModels).mockResolvedValue({ models: [] });
    vi.mocked(updateAgentRequest).mockResolvedValue(agent);
    const { result } = renderHook(
      () => useAgentControllerHarness({ agents: [agent], openCSGAuthenticated: true }).controller,
      { wrapper: createWrapper() },
    );
    await waitFor(() => expect(result.current.agentViewProps.modelDirectory).toEqual([]));
    await waitFor(() => expect(result.current.agentViewProps.savedDraft?.model_provider_id).toBe("opencsg"));

    act(() => {
      const draft = result.current.agentViewProps.draft!;
      result.current.agentViewProps.onDraftChange?.({
        ...draft,
        runtime_options: { ...draft.runtime_options, workspace_dir: "/tmp/agent-workspace" },
      });
    });
    expect(result.current.agentViewProps.modelSaveBlocked).toBe(blocked);
    await act(async () => {
      await result.current.agentViewProps.onSave?.();
    });
    if (blocked) {
      expect(updateAgentRequest).not.toHaveBeenCalled();
    } else {
      expect(updateAgentRequest).toHaveBeenCalledWith(
        "u-manager",
        expect.objectContaining({
          runtime_options: expect.objectContaining({ workspace_dir: "/tmp/agent-workspace" }),
        }),
      );
    }

    await act(async () => {
      await result.current.agentViewProps.onMetadataSave?.({ description: "Updated description" });
    });
    expect(updateAgentRequest).toHaveBeenLastCalledWith("u-manager", { description: "Updated description" });
  });

  it("clears the dirty draft when trimming yields the saved Manager display name", async () => {
    const manager: AgentLike = { ...oldAgent, id: "agent-manager", display_name: "Atlas" };
    vi.mocked(fetchAgent).mockResolvedValue(manager);
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [manager],
          activePane: { type: WorkspacePaneTypes.agent, id: "agent-manager" },
        }).controller,
      { wrapper: createWrapper() },
    );
    await waitFor(() => expect(result.current.agentViewProps.savedDraft?.display_name).toBe("Atlas"));
    act(() => {
      const draft = result.current.agentViewProps.draft!;
      result.current.agentViewProps.onDraftChange?.({ ...draft, display_name: " Atlas " });
    });
    expect(result.current.agentViewProps.hasUnsavedChanges).toBe(true);

    await act(async () => {
      expect(await result.current.agentViewProps.onMetadataSave?.({ display_name: " Atlas " })).toBe(true);
    });
    expect(updateAgentRequest).not.toHaveBeenCalled();
    expect(result.current.agentViewProps.draft?.display_name).toBe("Atlas");
    expect(result.current.agentViewProps.hasUnsavedChanges).toBe(false);
  });

  it("requests introduction generation through the Agent without an OpenCSG login precheck", async () => {
    const agentProfile: AgentProfileLike = { ...profile, provider: "csghub", model_provider_id: "opencsg" };
    const agent: AgentLike = { ...oldAgent, runtime_kind: "dsh", agent_profile: agentProfile };
    vi.mocked(fetchAgent).mockResolvedValue(agent);
    vi.mocked(fetchAgentProfile).mockResolvedValue(agentProfile);
    vi.mocked(generateAgentDescriptionRequest)
      .mockResolvedValueOnce({ ...agent, description: "I can review technical documents." })
      .mockRejectedValueOnce({ status: 502, code: "agent_description_failed", message: "Agent request failed" });
    const authGuard = {
      ...openCSGAuthGuardStub(false),
      requireAuthentication: vi.fn(() => false),
      handleAuthenticationError: vi.fn(async () => true),
    };
    const { result } = renderHook(
      () => useAgentControllerHarness({ agents: [agent], openCSGAuthGuard: authGuard }).controller,
      { wrapper: createWrapper() },
    );
    await waitFor(() => expect(result.current.agentViewProps.savedDraft?.model_provider_id).toBe("opencsg"));
    authGuard.handleAuthenticationError.mockClear();

    const previousDescription = result.current.agentViewProps.draft?.description;
    await act(async () => {
      expect(await result.current.agentViewProps.onGenerateDescription()).toBe("I can review technical documents.");
    });
    expect(generateAgentDescriptionRequest).toHaveBeenCalledWith(agent.id, expect.any(String));
    expect(result.current.agentViewProps.draft?.description).toBe(previousDescription);
    expect(updateAgentRequest).not.toHaveBeenCalled();

    await act(async () => {
      await expect(result.current.agentViewProps.onGenerateDescription()).rejects.toMatchObject({
        code: "agent_description_failed",
      });
    });
    expect(authGuard.handleAuthenticationError).not.toHaveBeenCalled();
    expect(result.current.agentViewProps.notice).toBe("");
    expect(authGuard.requireAuthentication).not.toHaveBeenCalled();
  });

  it("protects an unsaved introduction without including it in the profile save", async () => {
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.savedDraft?.agent_id).toBe(oldAgent.id));
    const agentID = String(oldAgent.id);
    act(() => result.current.agentViewProps.onDescriptionDirtyChange(agentID, true));
    expect(result.current.agentViewProps.hasUnsavedDescription).toBe(true);
    expect(result.current.agentViewProps.hasUnsavedChanges).toBe(false);
    const leaving = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(leaving);
    expect(leaving.defaultPrevented).toBe(true);
    act(() => result.current.agentViewProps.onDescriptionDirtyChange(agentID, false));
    const afterDiscard = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(afterDiscard);
    expect(afterDiscard.defaultPrevented).toBe(false);
    expect(updateAgentRequest).not.toHaveBeenCalled();
  });

  it("makes a failed provider selectable after model discovery succeeds", async () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [{ id: "codex", builtin: true, status: "failed", models: ["cached-model"] }],
    });
    vi.mocked(fetchAgentProfileModels)
      .mockRejectedValueOnce(new Error("Model directory unavailable"))
      .mockResolvedValue({ models: ["recovered-model"], providerStatus: "connected" });
    const { result } = renderHook(() => useAgentControllerHarness({ modelProviders: catalog }).controller, {
      wrapper: createWrapper(),
    });

    await waitFor(() => expect(result.current.agentViewProps.modelError).toBeTruthy());
    await act(async () => {
      await result.current.agentViewProps.onRetryModels?.();
    });
    await waitFor(() =>
      expect(
        result.current.agentViewProps.modelProviders?.providers.find((provider) => provider.id === "codex"),
      ).toMatchObject({ status: "connected", models: ["recovered-model"] }),
    );
  });

  it.each(["model_not_found", "cluster_not_found", "model_unavailable", "model_not_running"])(
    "refreshes the model directory and surfaces a field error when saving returns %s",
    async (code) => {
      vi.mocked(fetchAgentProfileModels).mockResolvedValue({ models: ["retired-model", "current-model"] });
      vi.mocked(updateAgentRequest).mockRejectedValueOnce({
        status: 404,
        code,
        message: "Model no longer routable",
      } satisfies ApiError);
      const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

      await waitFor(() => expect(result.current.agentViewProps.modelDirectory).toContain("retired-model"));
      vi.mocked(fetchAgentProfileModels)
        .mockClear()
        .mockResolvedValue({ models: ["current-model"] });
      act(() => {
        result.current.agentViewProps.onDraftChange?.({
          ...result.current.agentViewProps.draft!,
          model_id: "retired-model",
        });
      });

      await act(async () => {
        await result.current.agentViewProps.onSave?.();
      });

      await waitFor(() => expect(result.current.agentViewProps.modelDirectory).toEqual(["current-model"]));
      expect(fetchAgentProfileModels).toHaveBeenCalled();
      expect(result.current.agentViewProps.draft?.model_id).toBe("retired-model");
      expect(result.current.agentViewProps.modelSaveError).toBe("Model no longer routable");
      expect(result.current.agentViewProps.modelSaveBlocked).toBe(true);
      expect(result.current.agentViewProps.saveError).toBe("");

      act(() => {
        result.current.agentViewProps.onDraftChange?.({
          ...result.current.agentViewProps.draft!,
          model_id: "current-model",
        });
      });
      expect(result.current.agentViewProps.modelSaveError).toBeUndefined();
      expect(result.current.agentViewProps.modelSaveBlocked).toBe(false);
    },
  );

  it("exposes the billing URL when saving the Agent page fails for insufficient balance", async () => {
    vi.mocked(updateAgentRequest).mockRejectedValueOnce({
      status: 402,
      code: "insufficient_balance",
      message: "Insufficient balance",
      billingURL: "https://opencsg-stg.com/settings/billing",
    } satisfies ApiError);
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.draft).not.toBeNull());
    act(() => {
      result.current.agentViewProps.onDraftChange?.({
        ...result.current.agentViewProps.draft!,
        description: "updated manager profile",
      });
    });

    await act(async () => {
      await result.current.agentViewProps.onSave?.();
    });

    expect(result.current.agentViewProps.saveError).toBe("Insufficient balance");
    expect(result.current.agentViewProps.saveBillingURL).toBe("https://opencsg-stg.com/settings/billing");

    await act(async () => {
      await result.current.agentViewProps.onPublish?.("official", "manager", "manager template", false, "中文助手");
    });

    expect(result.current.agentViewProps.saveError).toBe("");
    expect(result.current.agentViewProps.saveBillingURL).toBe("");
  });

  it("saves a local snapshot before publishing that template to agentic hub", async () => {
    const worker: AgentLike = {
      ...oldAgent,
      id: "u-worker",
      name: "Reviewer",
      role: "worker",
      avatar: "avatars/custom.png",
      runtime_kind: "codex",
    };
    const local = { id: "local.Reviewer", name: "Reviewer" };
    const remote = { id: "alice/Reviewer", name: "Reviewer" };
    vi.mocked(publishAgentTemplateRequest).mockResolvedValue(local);
    vi.mocked(publishHubTemplateToCommunityRequest).mockImplementation(async () => {
      expect(publishAgentTemplateRequest).toHaveBeenCalledWith(
        "u-worker",
        "local",
        "Reviewer",
        "Reviews changes",
        true,
        "审查助手",
        "avatars/custom.png",
        "",
        "",
      );
      return remote;
    });
    const agents = [worker];
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
          agents,
          openCSGAuthenticated: true,
        }),
      { wrapper: createWrapper() },
    );
    await act(async () => {
      expect(
        await result.current.controller.agentViewProps.onPublish?.(
          "official",
          "Reviewer",
          "Reviews changes",
          true,
          "审查助手",
        ),
      ).toBe(true);
    });
    expect(publishHubTemplateToCommunityRequest).toHaveBeenCalledWith(local.id, true);
    expect(result.current.setSelectedHubTemplateId).toHaveBeenCalledWith(remote.id);
    expect(result.current.navigatePane).toHaveBeenCalledWith({ type: WorkspacePaneTypes.agent, id: "" }, [], {
      search: "?tab=templates&filter=mine&template=alice%2FReviewer",
    });
  });

  it.each([false, true])(
    "refreshes edited workspace files before retrying publication (changed metadata: %s)",
    async (changed) => {
      const publicationTranslator = ((key: string, values?: Record<string, unknown>) =>
        key === "agentTemplateSavedPublishFailed" ? `Saved locally: ${values?.reason}` : key) as TranslateFn;
      const worker: AgentLike = {
        ...oldAgent,
        id: "u-worker",
        name: "Reviewer",
        role: "worker",
        runtime_kind: "codex",
      };
      let workspaceInstructions = "original instructions";
      let snapshotInstructions = "";
      vi.mocked(publishAgentTemplateRequest).mockImplementation(async () => {
        snapshotInstructions = workspaceInstructions;
        return { id: "local.Reviewer", name: "Reviewer" };
      });
      vi.mocked(publishHubTemplateToCommunityRequest)
        .mockRejectedValueOnce(new Error("Hub unavailable"))
        .mockResolvedValueOnce({ id: "alice/Reviewer", name: "Reviewer" });
      const agents = [worker];
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
            agents,
            openCSGAuthenticated: true,
            t: publicationTranslator,
          }),
        { wrapper: createWrapper() },
      );
      await act(async () => {
        expect(
          await result.current.controller.agentViewProps.onPublish?.(
            "official",
            "Reviewer",
            "Reviews",
            false,
            "审查助手",
          ),
        ).toBe(false);
      });
      expect(result.current.controller.agentViewProps.publishError).toBe("Saved locally: Hub unavailable");
      expect(result.current.refreshHubTemplates).toHaveBeenCalledOnce();
      expect(result.current.setSelectedHubTemplateId).toHaveBeenCalledWith("local.Reviewer");
      expect(result.current.navigatePane).toHaveBeenCalledWith({ type: WorkspacePaneTypes.agent, id: "" }, [], {
        search: "?tab=templates&filter=local&template=local.Reviewer",
      });
      workspaceInstructions = "corrected AGENTS.md instructions";
      await act(async () => {
        expect(
          await result.current.controller.agentViewProps.onPublish?.(
            "official",
            "Reviewer",
            changed ? "Updated description" : "Reviews",
            changed,
            changed ? "新展示名" : "审查助手",
          ),
        ).toBe(true);
      });
      expect(publishAgentTemplateRequest).toHaveBeenCalledTimes(2);
      expect(publishAgentTemplateRequest).toHaveBeenLastCalledWith(
        "u-worker",
        "local",
        "Reviewer",
        changed ? "Updated description" : "Reviews",
        changed,
        changed ? "新展示名" : "审查助手",
        "",
        "local.Reviewer",
        "",
      );
      expect(snapshotInstructions).toBe("corrected AGENTS.md instructions");
      expect(publishHubTemplateToCommunityRequest).toHaveBeenCalledTimes(2);
    },
  );

  it("allows local saving without login and blocks save-and-publish before any writes", async () => {
    const worker: AgentLike = { ...oldAgent, id: "u-worker", name: "Reviewer", role: "worker", runtime_kind: "codex" };
    vi.mocked(publishAgentTemplateRequest).mockResolvedValue({ id: "local.Reviewer", name: "Reviewer" });
    const agents = [worker];
    const authGuard = { ...openCSGAuthGuardStub(false), requireAuthentication: vi.fn(() => false) };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
          agents,
          openCSGAuthGuard: authGuard,
        }),
      { wrapper: createWrapper() },
    );
    await act(async () => {
      expect(
        await result.current.controller.agentViewProps.onPublish?.(
          "official",
          "Reviewer",
          "Reviews",
          false,
          "审查助手",
        ),
      ).toBe(false);
    });
    expect(publishAgentTemplateRequest).not.toHaveBeenCalled();
    expect(result.current.navigatePane).not.toHaveBeenCalled();
    act(() => result.current.controller.agentViewProps.onPublishLogin?.());
    expect(authGuard.requireAuthentication).toHaveBeenCalledTimes(2);
    await act(async () => {
      expect(
        await result.current.controller.agentViewProps.onPublish?.("local", "Reviewer", "Reviews", false, "审查助手"),
      ).toBe(true);
    });
    expect(publishAgentTemplateRequest).toHaveBeenCalledOnce();
    expect(publishHubTemplateToCommunityRequest).not.toHaveBeenCalled();
    expect(result.current.setSelectedHubTemplateId).toHaveBeenCalledWith("local.Reviewer");
    expect(result.current.navigatePane).toHaveBeenCalledWith({ type: WorkspacePaneTypes.agent, id: "" }, [], {
      search: "?tab=templates&filter=local&template=local.Reviewer",
    });
  });

  it("stays on the agent form when saving the local template fails", async () => {
    vi.mocked(publishAgentTemplateRequest).mockRejectedValueOnce(new Error("Could not save template"));
    const { result } = renderHook(() => useAgentControllerHarness(), { wrapper: createWrapper() });
    await act(async () => {
      expect(
        await result.current.controller.agentViewProps.onPublish?.("local", "Reviewer", "Reviews", false, "审查助手"),
      ).toBe(false);
    });
    expect(result.current.controller.agentViewProps.publishError).toBe("Could not save template");
    expect(result.current.navigatePane).not.toHaveBeenCalled();
    expect(result.current.setSelectedHubTemplateId).not.toHaveBeenCalled();
  });

  it("does not wait for bootstrap or skill refresh after saving only the selected agent model", async () => {
    const aiGatewayAgent: AgentLike = {
      agent_profile: {
        model_id: "MiniMax-M2.4",
        model_provider_id: "opencsg-aigateway",
        profile_complete: true,
        provider: "api",
      },
      id: "u-worker",
      image: "worker:latest",
      instructions: "reply briefly",
      model_id: "MiniMax-M2.4",
      model_provider_id: "opencsg-aigateway",
      name: "worker",
      profile_complete: true,
      provider: "api",
      role: "worker",
      runtime_kind: "codex",
      status: "running",
    };
    const savedAgent: AgentLike = {
      ...aiGatewayAgent,
      agent_profile: {
        ...aiGatewayAgent.agent_profile,
        model_id: "MiniMax-M2.5",
      },
      model_id: "MiniMax-M2.5",
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValueOnce(aiGatewayAgent).mockResolvedValue(savedAgent);
    vi.mocked(fetchAgentProfile).mockResolvedValue(aiGatewayAgent.agent_profile ?? {});
    vi.mocked(updateAgentRequest).mockResolvedValue(savedAgent);

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
          agents: [aiGatewayAgent],
        }),
      { wrapper: createWrapper() },
    );

    await waitFor(() => expect(result.current.controller.agentViewProps.draft?.model_id).toBe("MiniMax-M2.4"));
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(1));

    act(() => {
      const draft = result.current.controller.agentViewProps.draft;
      result.current.controller.agentViewProps.onDraftChange?.({
        ...draft!,
        model_id: "MiniMax-M2.5",
      });
    });

    await act(async () => {
      await result.current.controller.agentViewProps.onSave?.();
    });

    expect(updateAgentRequest).toHaveBeenCalledWith(
      "u-worker",
      expect.objectContaining({
        agent_profile: expect.objectContaining({
          model_id: "MiniMax-M2.5",
          model_provider_id: "opencsg-aigateway",
        }),
      }),
    );
    expect(result.current.refreshWorkspaceBootstrap).not.toHaveBeenCalled();
    expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(1);
  });

  it("saves an edited UTF-8 agent display name from the profile modal", async () => {
    const workerAgent: AgentLike = {
      id: "u-worker",
      image: oldImage,
      instructions: "reply briefly",
      model_id: "gpt-test",
      name: "worker",
      profile_complete: true,
      provider: "codex",
      role: "worker",
      runtime_kind: "codex",
      status: "running",
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValueOnce(workerAgent);
    vi.mocked(updateAgentRequest).mockResolvedValue({
      ...workerAgent,
      name: "测试工程师",
    });

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
          agents: [workerAgent],
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.openEditAgentModal(workerAgent);
    });

    await waitFor(() => expect(result.current.controller.agentProfileModalProps?.agentDraft.name).toBe("worker"));

    act(() => {
      const draft = result.current.controller.agentProfileModalProps?.agentDraft;
      result.current.controller.agentProfileModalProps?.onAgentDraftChange({
        ...draft!,
        name: "测试工程师",
      });
    });

    await act(async () => {
      await result.current.controller.agentProfileModalProps?.onSave();
    });

    expect(updateAgentRequest).toHaveBeenCalledWith(
      "u-worker",
      expect.objectContaining({
        name: "测试工程师",
      }),
    );
  });

  it("restores agent form fields and selected resources while keeping secrets out of the draft", async () => {
    const userID = "agent-draft-user";
    const key = creationDraftKey(userID, "agent");
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: userID, users: [], rooms: [] } }).controller,
      { wrapper: createWrapper() },
    );
    try {
      await act(async () => result.current.openCreateAgentModal());
      const form = result.current.agentProfileModalProps!;
      act(() => {
        form.onAgentDraftChange({
          ...form.agentDraft,
          name: "Release assistant",
          instructions: "Review each change.",
          image_generation: { provider_id: "media", model_id: "image-model" },
          video_generation: { provider_id: "media", model_id: "video-model" },
          api_key: "test-api-key",
          headersText: '{"Authorization":"test-authorization"}',
          envRows: [{ key: "SERVICE_TOKEN", value: "test-env-token" }],
          runtime_options: { local_workspace_dir: "/example/workspace", token: "test-runtime-token" },
        });
        form.onCreationResourcesChange({ skills: ["release-notes"], connectors: [], apps: [], knowledgeBases: [] });
      });
      act(() => {
        expect(result.current.agentProfileModalProps?.draftExit?.content()).toEqual({
          filled: true,
          needsCredentials: true,
        });
        expect(result.current.agentProfileModalProps?.draftExit?.save()).toBe(true);
        result.current.agentProfileModalProps?.onClose();
      });
      expect(localStorage.getItem(key)).not.toMatch(/test-(api|auth|env|runtime)/);

      await act(async () => result.current.openCreateAgentModal());
      expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
        name: "Release assistant",
        instructions: "Review each change.",
        image_generation: { provider_id: "media", model_id: "image-model" },
        video_generation: { provider_id: "media", model_id: "video-model" },
        envRows: [{ key: "SERVICE_TOKEN", value: "" }],
        runtime_options: { local_workspace_dir: "/example/workspace" },
      });
      expect(result.current.agentProfileModalProps?.creationResources.skills).toEqual(["release-notes"]);

      vi.mocked(createBotRequest).mockRejectedValueOnce(new Error("Creation failed"));
      await act(async () => result.current.agentProfileModalProps?.onSave());
      expect(result.current.agentProfileModalProps?.agentDraft.name).toBe("Release assistant");
      expect(localStorage.getItem(key)).not.toBeNull();

      await act(async () => result.current.agentProfileModalProps?.onSave());
      expect(localStorage.getItem(key)).toBeNull();
      expect(result.current.agentProfileModalProps).toBeNull();
    } finally {
      localStorage.removeItem(key);
    }
  });

  it("clears the restored draft for the form being discarded", async () => {
    const userID = "discard-draft-user";
    const agentKey = creationDraftKey(userID, "agent");
    const teamKey = creationDraftKey(userID, "team");
    localStorage.setItem(agentKey, JSON.stringify({ fields: { name: "Saved agent" } }));
    localStorage.setItem(teamKey, JSON.stringify({ title: "Saved team", description: "", memberIDs: [] }));
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: userID, users: [], rooms: [] } }).controller,
      { wrapper: createWrapper() },
    );

    try {
      await act(async () => result.current.openCreateAgentModal());
      expect(result.current.agentProfileModalProps?.agentDraft.name).toBe("Saved agent");
      act(() => {
        expect(result.current.agentProfileModalProps?.draftExit?.discard()).toBe(true);
        result.current.agentProfileModalProps?.onClose();
      });
      expect(localStorage.getItem(agentKey)).toBeNull();
      expect(localStorage.getItem(teamKey)).not.toBeNull();
      await act(async () => result.current.openCreateAgentModal());
      expect(result.current.agentProfileModalProps?.agentDraft.name).toBe("");

      act(() => result.current.openCreateTeamModal());
      expect(result.current.createTeamModalProps?.teamTitle).toBe("Saved team");
      act(() => {
        expect(result.current.createTeamModalProps?.draftExit?.discard()).toBe(true);
        result.current.createTeamModalProps?.onClose();
      });
      expect(localStorage.getItem(teamKey)).toBeNull();
      act(() => result.current.openCreateTeamModal());
      expect(result.current.createTeamModalProps?.teamTitle).toBe("");
    } finally {
      localStorage.removeItem(agentKey);
      localStorage.removeItem(teamKey);
    }
  });

  it("warns before unloading a conflicting creation draft and keeps the local edits", async () => {
    const userID = "unload-draft-user";
    const key = creationDraftKey(userID, "team");
    const stored = JSON.stringify({ title: "Original", description: "", memberIDs: ["u-manager"] });
    localStorage.setItem(key, stored);
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: userID, users: [], rooms: [] } }).controller,
      { wrapper: createWrapper() },
    );
    const beforeUnload = () => {
      const event = new Event("beforeunload", { cancelable: true });
      act(() => {
        window.dispatchEvent(event);
      });
      return event.defaultPrevented;
    };

    try {
      act(() => result.current.openCreateTeamModal());
      const newer = JSON.stringify({ title: "Newer", description: "", memberIDs: ["u-manager"] });
      localStorage.setItem(key, newer);
      expect(beforeUnload()).toBe(false);

      act(() => result.current.createTeamModalProps?.onTeamTitleChange("Local edits"));
      expect(beforeUnload()).toBe(true);
      expect(result.current.createTeamModalProps?.submitError).toBe("creationDraftConflict");
      expect(result.current.createTeamModalProps?.teamTitle).toBe("Local edits");
      expect(localStorage.getItem(key)).toBe(newer);
    } finally {
      localStorage.removeItem(key);
    }
  });

  it("attempts the draft write before unloading so a quota failure warns while the form is open", () => {
    const userID = "quota-unload-user";
    const key = creationDraftKey(userID, "team");
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: userID, users: [], rooms: [] } }).controller,
      { wrapper: createWrapper() },
    );
    act(() => result.current.openCreateTeamModal());
    act(() => result.current.createTeamModalProps?.onTeamTitleChange("Local edits"));
    const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
      throw new DOMException("Storage quota exhausted", "QuotaExceededError");
    });

    try {
      const attemptUnload = () => {
        const event = new Event("beforeunload", { cancelable: true });
        act(() => {
          window.dispatchEvent(event);
        });
        return event.defaultPrevented;
      };

      expect(attemptUnload()).toBe(true);
      expect(result.current.createTeamModalProps?.submitError).toBe("creationDraftSaveFailed");
      expect(result.current.createTeamModalProps?.teamTitle).toBe("Local edits");
      expect(localStorage.getItem(key)).toBeNull();

      expect(attemptUnload()).toBe(false);
      expect(JSON.parse(localStorage.getItem(key) ?? "null")).toMatchObject({ title: "Local edits" });
      act(() => {
        window.dispatchEvent(new Event("pagehide"));
      });
      expect(setItem.mock.calls.filter(([storedKey]) => storedKey === key)).toHaveLength(2);
    } finally {
      setItem.mockRestore();
      localStorage.removeItem(key);
    }
  });

  it("does not save a draft when opening an agent form only hydrates its defaults", async () => {
    const userID = "agent-defaults-user";
    const key = creationDraftKey(userID, "agent");
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: userID, users: [], rooms: [] } }).controller,
      { wrapper: createWrapper() },
    );
    try {
      await act(async () => result.current.openCreateAgentModal());
      const modal = result.current.agentProfileModalProps!;
      act(() => {
        modal.onAgentDraftChange({
          ...modal.agentDraft,
          name: "  ",
          runtime_options: { local_workspace_dir: "" },
        });
      });
      expect(result.current.agentProfileModalProps?.draftExit?.content()).toEqual({
        filled: false,
        needsCredentials: false,
      });
      expect(result.current.agentProfileModalProps?.draftExit?.save()).toBe(true);
      expect(localStorage.getItem(key)).toBeNull();
    } finally {
      localStorage.removeItem(key);
    }
  });

  it("refreshes bootstrap config in the worker create modal", async () => {
    const staleConfig: RuntimeBootstrapConfig = {
      worker_runtime_choices: [
        { name: "codex", sandbox_enabled: false, installed: true, label: "Codex CLI" },
        {
          name: "codex",
          sandbox_enabled: true,
          installed: false,
          label: "Codex",
          message: "Docker 未启动或无法连接，请先启动 Docker Desktop 后重试。",
        },
      ],
    };
    const refreshedConfig: RuntimeBootstrapConfig = {
      worker_runtime_choices: [
        { name: "codex", sandbox_enabled: false, installed: true, label: "Codex CLI" },
        { name: "codex", sandbox_enabled: true, installed: true, label: "Codex" },
      ],
    };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          bootstrapConfig: staleConfig,
          refreshedBootstrapConfig: refreshedConfig,
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.controller.agentProfileModalProps).not.toBeNull());
    expect(result.current.refreshWorkspaceBootstrapConfig).toHaveBeenCalled();
    expect(result.current.controller.agentProfileModalProps?.bootstrapConfig).toBe(refreshedConfig);
  });

  it("refreshes hub templates when opening the create-agent modal", async () => {
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-manager" },
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.openCreateAgentModal();
    });

    expect(result.current.refreshHubTemplates).toHaveBeenCalledOnce();
  });

  it("opens immediately, loads configuration in parallel, and keeps edits made while requests are pending", async () => {
    let resolveConfig!: (value: RuntimeBootstrapConfig) => void;
    let resolveProviders!: (value: ModelProviderCatalog) => void;
    let resolveDefaults!: (value: AgentProfileLike) => void;
    const config = new Promise<RuntimeBootstrapConfig>((resolve) => {
      resolveConfig = resolve;
    });
    const providers = new Promise<ModelProviderCatalog>((resolve) => {
      resolveProviders = resolve;
    });
    const defaults = new Promise<AgentProfileLike>((resolve) => {
      resolveDefaults = resolve;
    });
    const refreshConfig = vi.fn(() => config);
    const refreshProviders = vi.fn(() => providers);
    vi.mocked(fetchAgentProfileDefaults).mockReturnValueOnce(defaults);
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "" },
          refreshWorkspaceBootstrapConfig: refreshConfig,
          refreshWorkspaceModelProviders: refreshProviders,
        }).controller,
      { wrapper: createWrapper() },
    );
    let opening!: Promise<void>;
    act(() => {
      opening = result.current.openCreateAgentModal();
    });
    expect(result.current.agentProfileModalProps?.agentInitializing).toBe(true);
    expect(refreshConfig).toHaveBeenCalledOnce();
    expect(refreshProviders).toHaveBeenCalledOnce();
    expect(fetchAgentProfileDefaults).toHaveBeenCalledOnce();
    act(() => {
      const draft = result.current.agentProfileModalProps!.agentDraft;
      result.current.agentProfileModalProps!.onAgentDraftChange({
        ...draft,
        name: "My agent",
        description: "My description",
        instructions: "Keep these instructions",
      });
    });
    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });
    expect(createBotRequest).not.toHaveBeenCalled();
    const freshConfig = { manager_runtime: { installed: true } };
    await act(async () => {
      resolveConfig(freshConfig);
      resolveProviders(
        normalizeModelProviderCatalog({
          providers: [{ id: "local-api", status: "connected", models: ["fresh-model"] }],
        }),
      );
      resolveDefaults({ model_provider_id: "local-api", model_id: "fresh-model" });
      await opening;
    });
    expect(result.current.agentProfileModalProps?.agentInitializing).toBe(false);
    expect(result.current.agentProfileModalProps?.bootstrapConfig).toBe(freshConfig);
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      name: "My agent",
      description: "My description",
      instructions: "Keep these instructions",
      model_id: "fresh-model",
      model_provider_id: "local-api",
    });
  });

  it("does not reopen the modal when defaults arrive after it was closed", async () => {
    let resolveDefaults!: (value: AgentProfileLike) => void;
    vi.mocked(fetchAgentProfileDefaults).mockReturnValueOnce(
      new Promise((resolve) => {
        resolveDefaults = resolve;
      }),
    );
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    let opening!: Promise<void>;
    act(() => {
      opening = result.current.openCreateAgentModal();
    });
    act(() => result.current.agentProfileModalProps!.onClose());
    await act(async () => {
      resolveDefaults(profile);
      await opening;
    });
    expect(result.current.agentProfileModalProps).toBeNull();
  });

  it("ignores an earlier initialization while a new template dialog is still loading", async () => {
    let resolveFirst!: (value: AgentProfileLike) => void;
    let resolveSecond!: (value: AgentProfileLike) => void;
    vi.mocked(fetchAgentProfileDefaults)
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveFirst = resolve;
        }),
      )
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveSecond = resolve;
        }),
      );
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    let first!: Promise<void>;
    let second!: Promise<void>;
    act(() => {
      first = result.current.openCreateAgentModal();
    });
    act(() => {
      second = result.current.openCreateAgentModal({ id: "local.reviewer", name: "Reviewer", runtime_kind: "codex" });
    });
    expect(result.current.agentProfileModalProps).toBeNull();
    await act(async () => {
      resolveFirst(profile);
      await first;
    });
    expect(result.current.agentProfileModalProps).toBeNull();
    await act(async () => {
      resolveSecond(profile);
      await second;
    });
    expect(result.current.agentProfileModalProps?.agentInitializing).toBe(false);
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      name: "Reviewer",
      from_template: "local.reviewer",
    });
  });

  it("keeps the form open and usable when configuration refreshes fail", async () => {
    vi.mocked(fetchAgentProfileDefaults).mockRejectedValueOnce(new Error("offline"));
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "" },
          refreshWorkspaceBootstrapConfig: async () => {
            throw new Error("offline");
          },
          refreshWorkspaceModelProviders: async () => {
            throw new Error("offline");
          },
        }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.openCreateAgentModal();
    });
    expect(result.current.agentProfileModalProps?.agentInitializing).toBe(false);
    expect(result.current.agentProfileModalProps?.agentDraft.name).toBe("");
  });

  it.each([false, true])(
    "starts ordinary creation from a blank custom draft (defaults fail: %s)",
    async (defaultsFail) => {
      if (defaultsFail) vi.mocked(fetchAgentProfileDefaults).mockRejectedValueOnce(new Error("unavailable"));
      const onBrowseTemplates = vi.fn();
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            onBrowseTemplates,
            hubTemplates: [
              {
                id: "builtin.codex-worker",
                name: "Preset worker",
                runtime_kind: "codex",
                description: "Preset description",
              },
            ],
          }).controller,
        { wrapper: createWrapper() },
      );
      await act(async () => {
        await result.current.openCreateAgentModal();
      });
      expect(result.current.agentProfileModalProps?.agentCreateMode).toBe("custom");
      expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
        name: "",
        description: "",
        from_template: "",
        template_name: "",
        runtime_kind: "codex",
      });
      act(() => result.current.agentProfileModalProps?.onBrowseTemplates?.());
      expect(onBrowseTemplates).toHaveBeenCalledOnce();
      expect(result.current.agentProfileModalProps).toBeNull();
    },
  );

  it("initializes the profile modal MCP editor from the dedicated desired server map", async () => {
    const workerAgent: AgentLike = {
      id: "u-worker",
      image: oldImage,
      instructions: "reply briefly",
      mcpServers: {
        context7: {
          command: "npx",
          env: { CONTEXT7_API_KEY: "present" },
        },
      },
      model_id: "gpt-test",
      name: "worker",
      profile_complete: true,
      provider: "codex",
      role: "worker",
      runtime_kind: "codex",
      status: "running",
    };
    const desiredMCPServers = {
      context7: {
        command: "npx",
        env: { CONTEXT7_API_KEY: "actual-token" },
      },
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(workerAgent);
    vi.mocked(fetchAgentMCPServers).mockResolvedValue({
      agent_id: "u-worker",
      runtime_kind: "codex",
      servers: desiredMCPServers,
    });
    vi.mocked(updateAgentRequest).mockResolvedValue({ ...workerAgent, name: "renamed worker" });

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
          agents: [workerAgent],
        }).controller,
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.openEditAgentModal(workerAgent);
    });

    await waitFor(() =>
      expect(result.current.agentProfileModalProps?.agentDraft.mcpServers).toEqual(desiredMCPServers),
    );

    act(() => {
      const draft = result.current.agentProfileModalProps?.agentDraft;
      result.current.agentProfileModalProps?.onAgentDraftChange({
        ...draft!,
        name: "renamed worker",
      });
    });

    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });

    const payload = vi.mocked(updateAgentRequest).mock.calls.at(-1)?.[1];
    expect(payload).toBeDefined();
    expect(payload).not.toHaveProperty("mcpServers");
  });

  it("reloads the selected agent draft when the same routed agent gains profile fields and there are no unsaved edits", async () => {
    const partialAgent: AgentLike = {
      id: "u-worker",
      name: "worker",
      role: "worker",
      runtime_kind: "codex",
      status: "running",
      image: "worker:latest",
      instructions: "reply briefly",
      profile_complete: false,
    };
    const fullAgent: AgentLike = {
      ...partialAgent,
      agent_profile: {
        provider: "csghub_lite",
        model_provider_id: "csghub-lite",
        model_id: "MiniMax-M2.5",
        reasoning_effort: "medium",
        enable_fast_mode: false,
        profile_complete: true,
      },
      profile_complete: true,
      provider: "csghub_lite",
      model_provider_id: "csghub-lite",
      model_id: "MiniMax-M2.5",
    };

    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgentProfile).mockReset();
    vi.mocked(fetchAgent)
      .mockRejectedValueOnce(new Error("not ready"))
      .mockResolvedValueOnce(fullAgent)
      .mockResolvedValue(fullAgent);
    vi.mocked(fetchAgentProfile)
      .mockRejectedValueOnce(new Error("not ready"))
      .mockResolvedValue(fullAgent.agent_profile ?? {});

    const { result, rerender } = renderHook(
      ({ agents }) =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-worker" },
          agents,
        }).controller,
      {
        initialProps: {
          agents: [partialAgent],
        },
        wrapper: createWrapper(),
      },
    );

    await waitFor(() => expect(result.current.agentViewProps.draft?.model_id).toBe(""));

    rerender({
      agents: [fullAgent],
    });

    await waitFor(() => expect(result.current.agentViewProps.draft?.model_id).toBe("MiniMax-M2.5"));
    await waitFor(() => expect(result.current.agentViewProps.savedDraft?.model_id).toBe("MiniMax-M2.5"));
  });

  it("refreshes an unedited profile after the manager receives its first model_config", async () => {
    const partial: AgentLike = {
      id: "u-manager",
      name: "manager",
      role: "manager",
      runtime_kind: "codex",
      status: "running",
      model_config: { model_provider_id: "csghub-lite" },
    };
    const configured: AgentLike = {
      ...partial,
      model_config: { model_provider_id: "openai", model_id: "first-model" },
    };
    let current = partial;
    vi.mocked(fetchAgent)
      .mockReset()
      .mockImplementation(async () => current);
    vi.mocked(fetchAgentProfile)
      .mockReset()
      .mockImplementation(async () => current.model_config ?? {});
    const { result, rerender } = renderHook(({ agents }) => useAgentControllerHarness({ agents }).controller, {
      initialProps: { agents: [partial] },
      wrapper: createWrapper(),
    });
    await waitFor(() => expect(fetchAgentProfile).toHaveBeenCalledWith("u-manager"));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(result.current.agentViewProps.draft?.model_provider_id).toBe("csghub-lite");
    current = configured;
    rerender({ agents: [configured] });
    await waitFor(() => expect(result.current.agentViewProps.draft?.model_id).toBe("first-model"));
    expect(result.current.agentViewProps.savedDraft?.model_provider_id).toBe("openai");
  });

  it("loads one page of descriptions and exposes the complete resource count", async () => {
    const skills = Array.from({ length: 300 }, (_, index) => ({
      name: `skill-${index}`,
      description: `Description ${index}`,
    }));
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue(skills);
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.skills).toEqual(skills.slice(0, 20)));
    expect(result.current.agentViewProps.skillContinuation.total).toBe(300);
    expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(1);
    expect(fetchAgentSkillsFile).not.toHaveBeenCalled();
  });

  it("keeps the skill list available during a background refresh", async () => {
    const skills = [{ name: "alpha", description: "Alpha skill", enabled: true }];
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue(skills);
    const { result } = renderHook(
      () => ({ controller: useAgentControllerHarness().controller, queryClient: useQueryClient() }),
      { wrapper: createWrapper() },
    );
    await waitFor(() => expect(result.current.controller.agentViewProps.skills).toEqual(skills));
    let resolve!: (value: typeof skills) => void;
    vi.mocked(fetchAgentSkillSummaries).mockImplementationOnce(
      () =>
        new Promise((done) => {
          resolve = done;
        }),
    );
    let refresh!: Promise<void>;
    act(() => {
      refresh = result.current.queryClient.invalidateQueries();
    });
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(2));
    expect(result.current.controller.agentViewProps.skillsLoading).toBe(false);
    expect(result.current.controller.agentViewProps.skills).toEqual(skills);
    await act(async () => {
      resolve([{ ...skills[0], enabled: false }]);
      await refresh;
    });
    await waitFor(() => expect(result.current.controller.agentViewProps.skills?.[0].enabled).toBe(false));
  });

  it("keeps skills visible without a list error when individual descriptions cannot be read", async () => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", error: "invalid_metadata" }]);
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.skills).toHaveLength(1));
    expect(result.current.agentViewProps.skillsError).toBe("");
    expect(fetchAgentSkillsFile).not.toHaveBeenCalled();
  });

  it("adds selected global skills into the current agent runtime and refreshes skills", async () => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([]);
    vi.mocked(batchAddAgentSkillsRequest).mockImplementationOnce(async () => {
      vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", description: "Alpha skill" }]);
    });
    vi.mocked(fetchAgentSkillsFile).mockResolvedValue({
      content: "---\ndescription: Alpha skill\n---\n# Alpha\n",
      path: "alpha/SKILL.md",
      size: 32,
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(1));

    await act(async () => {
      await result.current.agentViewProps.onAddSkills?.(["alpha"]);
    });

    expect(batchAddAgentSkillsRequest).toHaveBeenCalledWith("u-manager", ["alpha"]);
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(3));
    expect(result.current.agentViewProps.skillAddError).toBe("");
    expect(result.current.agentViewProps.skills.map((item) => item.name)).toEqual(["alpha"]);
  });

  it.each([true, false])("replaces an installed skill with enabled=%s and refreshes its content", async (enabled) => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", description: "Old", enabled }]);
    vi.mocked(batchAddAgentSkillsRequest).mockImplementationOnce(async () => {
      vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", description: "New", enabled: true }]);
    });
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.skills).toHaveLength(1));

    await act(async () => {
      expect(await result.current.agentViewProps.onAddSkills?.([" alpha ", "alpha"], { replace: true })).toBe(true);
    });

    expect(batchAddAgentSkillsRequest).toHaveBeenCalledExactlyOnceWith("u-manager", ["alpha"], { replace: true });
    expect(setAgentResourceEnabled).not.toHaveBeenCalled();
    expect(result.current.agentViewProps.skills[0]).toMatchObject({ description: "New", enabled: true });
  });

  it("refreshes cached skill files and directories after replacement", async () => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", enabled: true }]);
    const { result } = renderHook(
      () => ({ controller: useAgentControllerHarness().controller, queryClient: useQueryClient() }),
      { wrapper: createWrapper() },
    );
    await waitFor(() => expect(result.current.controller.agentViewProps.skills).toHaveLength(1));
    const file = {
      queryKey: ["agent-skill-file", "u-manager", "alpha/SKILL.md"],
      queryFn: vi.fn().mockResolvedValueOnce("old file").mockResolvedValue("new file"),
      staleTime: Infinity,
    };
    const tree = {
      queryKey: ["agent-skill-tree", "u-manager", "alpha"],
      queryFn: vi.fn().mockResolvedValueOnce(["old.txt"]).mockResolvedValue(["new.txt"]),
      staleTime: Infinity,
    };
    await result.current.queryClient.fetchQuery(file);
    await result.current.queryClient.fetchQuery(tree);

    await act(async () => {
      expect(await result.current.controller.agentViewProps.onAddSkills?.(["alpha"], { replace: true })).toBe(true);
    });

    expect(await result.current.queryClient.fetchQuery(file)).toBe("new file");
    expect(await result.current.queryClient.fetchQuery(tree)).toEqual(["new.txt"]);
  });

  it("retains the replacement action after a worker update fails", async () => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", description: "Old", enabled: true }]);
    vi.mocked(batchAddAgentSkillsRequest).mockRejectedValueOnce(new Error("Replacement failed"));
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.skills).toHaveLength(1));

    await act(async () => {
      expect(await result.current.agentViewProps.onAddSkills?.(["alpha"], { replace: true })).toBe(false);
    });
    expect(result.current.agentViewProps.skillAddError).toContain("Replacement failed");
    expect(result.current.agentViewProps.skills[0].description).toBe("Old");

    await act(async () => {
      expect(await result.current.agentViewProps.onAddSkills?.(["alpha"], { replace: true })).toBe(true);
    });
    expect(batchAddAgentSkillsRequest).toHaveBeenNthCalledWith(2, "u-manager", ["alpha"], { replace: true });
    expect(result.current.agentViewProps.skillAddError).toBe("");
  });

  it("enables an existing disabled skill without copying it again", async () => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", enabled: false }]);
    vi.mocked(setAgentResourceEnabled).mockImplementationOnce(async () => {
      vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", enabled: true }]);
      return {
        agent_id: "u-manager",
        name: "alpha",
        enabled: true,
        resource_version: "2",
        runtime_kind: "codex",
        runtime_state: "running",
        restart_required: false,
      };
    });
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.skills).toHaveLength(1));

    await act(async () => {
      expect(await result.current.agentViewProps.onAddSkills?.(["alpha", "alpha"])).toBe(true);
    });

    expect(batchAddAgentSkillsRequest).not.toHaveBeenCalled();
    expect(setAgentResourceEnabled).toHaveBeenCalledExactlyOnceWith("u-manager", "skill", "alpha", true);
    expect(result.current.agentViewProps.skills[0].enabled).toBe(true);
  });

  it("refreshes partial additions and retries enablement without copying successful skills again", async () => {
    vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([{ name: "alpha", enabled: false }]);
    vi.mocked(batchAddAgentSkillsRequest).mockImplementationOnce(async () => {
      vi.mocked(fetchAgentSkillSummaries).mockResolvedValue([
        { name: "alpha", enabled: false },
        { name: "beta", enabled: true },
      ]);
    });
    vi.mocked(setAgentResourceEnabled).mockRejectedValueOnce(new Error("Enablement failed"));
    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.agentViewProps.skills).toHaveLength(1));

    await act(async () => {
      expect(await result.current.agentViewProps.onAddSkills?.(["alpha", "beta"])).toBe(false);
    });

    expect(batchAddAgentSkillsRequest).toHaveBeenCalledExactlyOnceWith("u-manager", ["beta"]);
    expect(result.current.agentViewProps.skillAddError).toContain("Enablement failed");
    expect(result.current.agentViewProps.skills).toHaveLength(2);
    await act(async () => {
      expect(await result.current.agentViewProps.onAddSkills?.(["alpha", "beta"])).toBe(true);
    });
    expect(batchAddAgentSkillsRequest).toHaveBeenCalledTimes(1);
    expect(setAgentResourceEnabled).toHaveBeenCalledTimes(2);
    expect(result.current.agentViewProps.skillAddError).toBe("");
  });

  it("deletes an agent-scoped skill and refreshes the agent skill list", async () => {
    vi.mocked(fetchAgentSkillSummaries)
      .mockResolvedValueOnce([{ name: "alpha", description: "Alpha skill" }])
      .mockResolvedValueOnce([]);
    vi.mocked(fetchAgentSkillsFile).mockResolvedValue({
      content: "---\ndescription: Alpha skill\n---\n# Alpha\n",
      path: "alpha/SKILL.md",
      size: 32,
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.skills.map((item) => item.name)).toEqual(["alpha"]));

    await act(async () => {
      await result.current.agentViewProps.onDeleteSkill?.({ name: "alpha" });
    });

    expect(deleteAgentSkillRequest).toHaveBeenCalledWith("u-manager", "alpha");
    await waitFor(() => expect(fetchAgentSkillSummaries).toHaveBeenCalledTimes(2));
    expect(result.current.agentViewProps.skillDeleteError).toBe("");
    expect(result.current.agentViewProps.skills).toEqual([]);
  });

  it("deletes an MCP server through the backend MCP management endpoint", async () => {
    setMCPView({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        catalog: { command: "npx", args: ["catalog-mcp"] },
        manual: { command: "uvx", args: ["manual-mcp"] },
      },
    });
    vi.mocked(batchDeleteAgentMCPServersRequest).mockResolvedValueOnce({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        catalog: { command: "npx", args: ["catalog-mcp"] },
      },
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(result.current.agentViewProps.mcpServers.map((server) => server.name)).toEqual(["catalog", "manual"]),
    );

    await act(async () => {
      await result.current.agentViewProps.onDeleteMCPServer?.("manual");
    });

    expect(batchDeleteAgentMCPServersRequest).toHaveBeenCalledWith("u-manager", ["manual"]);
    expect(result.current.agentViewProps.mcpDeleteError).toBe("");
  });

  it("lists managed knowledge through the knowledge resource query", async () => {
    setMCPView({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        kb_tourism: {
          _meta: {
            "com.opencsg/mcp": {
              auth_type: "csghub_access_token",
              content_id: "content-tourism",
              resource_id: "143",
              type: "llm_wiki",
            },
          },
          headers: { Authorization: "Bearer trusted-token" },
          type: "http",
          url: "https://runner.example/mcp",
        },
      },
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.agentViewProps.knowledgeServers).toHaveLength(1));
    expect(result.current.agentViewProps.knowledgeServers[0]).toMatchObject({
      name: "kb_tourism",
      config: {
        _meta: {
          "com.opencsg/mcp": {
            resource_id: "143",
            type: "llm_wiki",
          },
        },
      },
    });
    expect(fetchAgentMCPServerSourceStatus).not.toHaveBeenCalled();
  });

  it("keeps paginated MCP display and complete candidate membership consistent", async () => {
    setMCPView({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        catalog: { command: "npx", args: ["catalog-mcp"] },
        manual: { command: "uvx", args: ["manual-mcp"] },
        native: { command: "npx", args: ["native-mcp"] },
      },
    });
    vi.mocked(batchDeleteAgentMCPServersRequest).mockResolvedValueOnce({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        catalog: { command: "npx", args: ["catalog-mcp"] },
        native: { command: "npx", args: ["native-mcp"] },
      },
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(result.current.agentViewProps.mcpServers.map((server) => server.name)).toEqual([
        "catalog",
        "manual",
        "native",
      ]),
    );

    await act(async () => {
      await result.current.agentViewProps.onDeleteMCPServer?.({ name: "manual" });
    });

    expect(batchDeleteAgentMCPServersRequest).toHaveBeenCalledWith("u-manager", ["manual"]);
    expect(result.current.agentViewProps.mcpDeleteError).toBe("");
  });

  it("renders the backend MCP server map when the runtime state is unavailable", async () => {
    setMCPView({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        manual: { command: "uvx" },
      },
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(result.current.agentViewProps.mcpServers.map((server) => server.name)).toEqual(["manual"]),
    );
  });

  it("installs MCP catalog servers through the agent MCP server endpoint", async () => {
    const installedView = {
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        context7: { command: "uvx", args: ["context7-mcp"] },
      },
    };
    vi.mocked(fetchAgentMCPServers)
      .mockResolvedValueOnce({
        agent_id: "u-manager",
        runtime_kind: "codex",
        servers: null,
      })
      .mockResolvedValue(installedView);
    vi.mocked(batchAddAgentMCPServersRequest).mockImplementationOnce(async () => {
      setMCPView(installedView);
      return installedView;
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() => expect(fetchAgentMCPServers).toHaveBeenCalled());

    await act(async () => {
      await result.current.agentViewProps.onInstallMCPServers?.(["context7"]);
    });

    expect(batchAddAgentMCPServersRequest).toHaveBeenCalledWith("u-manager", ["context7"], true);
    expect(batchDeleteAgentMCPServersRequest).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(result.current.agentViewProps.mcpServers.map((server) => server.name)).toEqual(["context7"]),
    );
    expect(result.current.agentViewProps.mcpAddError).toBe("");
  });

  it("asks the backend to delete the last MCP server", async () => {
    setMCPView({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {
        manual: { command: "uvx", args: ["manual-mcp"] },
      },
    });
    vi.mocked(batchDeleteAgentMCPServersRequest).mockResolvedValueOnce({
      agent_id: "u-manager",
      runtime_kind: "codex",
      servers: {},
    });

    const { result } = renderHook(() => useAgentControllerHarness().controller, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(result.current.agentViewProps.mcpServers.map((server) => server.name)).toEqual(["manual"]),
    );

    await act(async () => {
      await result.current.agentViewProps.onDeleteMCPServer?.({ name: "manual" });
    });

    expect(batchDeleteAgentMCPServersRequest).toHaveBeenCalledWith("u-manager", ["manual"]);
    expect(result.current.agentViewProps.mcpDeleteError).toBe("");
  });

  it("routes incomplete manager profile setup to the manager agent page", async () => {
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.conversation, id: "room-1" },
          managerProfile: incompleteProfile,
        }),
      { wrapper: createWrapper() },
    );

    await waitFor(() =>
      expect(result.current.selectAgent).toHaveBeenCalledWith({ id: "u-manager" }, { replace: true }),
    );
    expect(result.current.controller.agentViewProps.notice).toBe("profileIncompleteRedirectNotice");
    expect("managerProfileSetupModalProps" in result.current.controller).toBe(false);
  });

  it("routes manager direct messages to their conversation page", async () => {
    const directConversation: IMConversation = {
      id: "dm-manager",
      is_direct: true,
      members: ["u-admin", "manager"],
      messages: [],
      title: "manager",
    };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [oldAgent],
          data: {
            current_user_id: "u-admin",
            rooms: [directConversation],
            users: [
              { id: "u-admin", name: "admin" },
              { id: "manager", name: "manager" },
            ],
          },
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.agentViewProps.onOpenDM(oldAgent);
    });

    expect(result.current.selectConversation).toHaveBeenCalledWith("dm-manager", { rooms: [directConversation] });
    expect(createUserRequest).not.toHaveBeenCalled();
  });

  it("routes worker direct messages to their conversation page", async () => {
    const workerAgent: AgentLike = {
      id: "agent-worker",
      name: "worker",
      role: "worker",
      runtime_kind: "codex",
      status: "running",
      user_id: "u-worker",
    };
    const directConversation: IMConversation = {
      id: "dm-worker",
      is_direct: true,
      members: ["u-admin", "u-worker"],
      messages: [],
      title: "worker",
    };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [oldAgent, workerAgent],
          data: {
            current_user_id: "u-admin",
            rooms: [directConversation],
            users: [
              { id: "u-admin", name: "admin" },
              { id: "u-worker", name: "worker" },
            ],
          },
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.agentViewProps.onOpenDM(workerAgent);
    });

    expect(result.current.selectConversation).toHaveBeenCalledWith("dm-worker", { rooms: [directConversation] });
    expect(createUserRequest).not.toHaveBeenCalled();
  });

  it("routes migrated worker direct messages by participant id", async () => {
    const workerAgent: AgentLike = {
      id: "agent-dahym7",
      name: "qa",
      participants: [
        {
          agent_id: "agent-dahym7",
          channel: "csgclaw",
          channel_user_ref: "user-dahym7",
          id: "pt-dahym7",
          type: "agent",
        },
      ],
      role: "worker",
      runtime_kind: "codex",
      status: "running",
      user_id: "user-dahym7",
    };
    const directConversation: IMConversation = {
      id: "dm-qa",
      is_direct: true,
      members: ["pt-admin", "pt-dahym7"],
      messages: [],
      title: "qa",
    };
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents: [oldAgent, workerAgent],
          data: {
            current_user_id: "user-admin",
            rooms: [directConversation],
            users: [
              { id: "user-admin", name: "admin" },
              { id: "user-dahym7", name: "qa" },
            ],
          },
        }),
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.controller.agentViewProps.onOpenDM(workerAgent);
    });

    expect(result.current.selectConversation).toHaveBeenCalledWith("dm-qa", { rooms: [directConversation] });
    expect(createUserRequest).not.toHaveBeenCalled();
  });

  it("clears the manager setup redirect notice after a short timeout", async () => {
    vi.useFakeTimers();
    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.conversation, id: "room-1" },
            managerProfile: incompleteProfile,
          }),
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await Promise.resolve();
      });

      expect(result.current.controller.agentViewProps.notice).toBe("profileIncompleteRedirectNotice");

      await act(async () => {
        vi.advanceTimersByTime(5000);
        await Promise.resolve();
      });

      expect(result.current.controller.agentViewProps.notice).toBe("");
    } finally {
      vi.useRealTimers();
    }
  });

  it("reuses the creation key after losing the server response", async () => {
    const { result } = renderHook(() => useAgentControllerHarness(), { wrapper: createWrapper() });
    act(() => result.current.controller.openCreateTeamModal());
    vi.mocked(createTeamRequest).mockRejectedValueOnce(new Error("offline"));
    await act(async () => {
      await result.current.controller.createTeamModalProps?.onCreate();
    });
    await act(async () => {
      await result.current.controller.createTeamModalProps?.onCreate();
    });
    const calls = vi.mocked(createTeamRequest).mock.calls;
    expect(calls).toHaveLength(2);
    expect(calls[0][0].request_id).toBeTruthy();
    expect(calls[1][0].request_id).toBe(calls[0][0].request_id);
  });

  it("creates teams with agent id fields from the agent list", async () => {
    const { result } = renderHook(() => useAgentControllerHarness(), { wrapper: createWrapper() });

    act(() => {
      result.current.controller.openCreateTeamModal();
    });

    await waitFor(() => expect(result.current.controller.createTeamModalProps?.teamMemberIDs).toEqual(["u-manager"]));

    await act(async () => {
      await result.current.controller.createTeamModalProps?.onCreate();
    });

    expect(createTeamRequest).toHaveBeenCalledWith({
      request_id: expect.any(String),
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-manager"],
      title: "teamNewFallbackTitle",
      description: "",
    });
    expect(result.current.navigatePane).toHaveBeenCalledWith(
      { type: WorkspacePaneTypes.team, id: "team-1" },
      expect.anything(),
    );
  });

  it("locks the team lead and restores existing members across compatible agent ids", async () => {
    const manager = { ...oldAgent, id: "agent-manager" };
    const worker: AgentLike = {
      ...oldAgent,
      id: "agent-worker",
      name: "worker",
      role: "worker",
    };
    const team: WorkspaceTeam = {
      id: "team-1",
      title: "Team",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-worker"],
      status: "active",
      created_at: "2026-08-01T00:00:00Z",
      updated_at: "2026-08-01T00:00:00Z",
    };
    const { result } = renderHook(() => useAgentControllerHarness({ agents: [manager, worker] }), {
      wrapper: createWrapper(),
    });

    act(() => {
      result.current.controller.openManageTeamMembers(team);
    });

    await waitFor(() => {
      expect(result.current.controller.createTeamModalProps?.teamMemberIDs).toEqual(["agent-worker", "agent-manager"]);
      expect(result.current.controller.createTeamModalProps?.lockedTeamMemberIDs).toEqual(["agent-manager"]);
    });

    act(() => {
      result.current.controller.createTeamModalProps?.onTeamTitleChange("Renamed team");
      result.current.controller.createTeamModalProps?.onTeamDescriptionChange("  Release verification  ");
    });
    await act(async () => {
      await result.current.controller.createTeamModalProps?.onCreate();
    });

    expect(updateTeamRequest).toHaveBeenCalledWith("team-1", {
      member_agent_ids: ["agent-worker"],
      title: "Renamed team",
      description: "Release verification",
    });
  });

  it("returns to the team list after deleting the open team", async () => {
    const team: WorkspaceTeam = {
      id: "team-1",
      title: "Windows team",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-manager"],
      status: "active",
      created_at: "2026-08-01T00:00:00Z",
      updated_at: "2026-08-01T00:00:00Z",
    };
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);

    try {
      const { result } = renderHook(
        () => useAgentControllerHarness({ activePane: { type: WorkspacePaneTypes.team, id: team.id } }),
        { wrapper: createWrapper() },
      );
      let deleted = false;

      await act(async () => {
        deleted = await result.current.controller.deleteTeam(team);
      });

      expect(deleted).toBe(true);
      expect(deleteTeamRequest).toHaveBeenCalledWith("team-1");
      expect(result.current.navigatePane).toHaveBeenCalledWith({ type: WorkspacePaneTypes.team, id: "" }, [], {
        replace: true,
      });
      expect(confirmSpy).not.toHaveBeenCalled();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("starts Feishu connection by storing the pending registration and opening Feishu", async () => {
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
    };
    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [workerAgent],
          }).controller,
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await result.current.agentViewProps.onStartFeishuConnect?.(workerAgent);
      });

      expect(startFeishuRegistrationRequest).toHaveBeenCalledWith("u-dev");
      expect(openSpy).toHaveBeenCalledWith("https://feishu.example/connect", "_blank", "noopener,noreferrer");
      expect(result.current.agentViewProps.notice).toBe("feishuConnectStarted");
      expect(result.current.agentViewProps.noticeTone).toBe("info");
      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");
      expect(JSON.parse(window.localStorage.getItem(feishuRegistrationStorageKey) || "{}")).toMatchObject({
        "u-dev": {
          agent_id: "u-dev",
          registration_id: "reg-dev",
        },
      });
    } finally {
      openSpy.mockRestore();
    }
  });

  it("keeps connected Feishu pending registration until background finalize completes", async () => {
    vi.useFakeTimers();
    const connectedWorker: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
      participants: [
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };
    window.localStorage.setItem(
      feishuRegistrationStorageKey,
      JSON.stringify({
        "u-dev": {
          agent_id: "u-dev",
          connect_url: "https://feishu.example/connect",
          expires_at: "2999-01-01T00:00:00Z",
          next_poll_seconds: 1,
          participant_id: "dev",
          registration_id: "reg-dev",
        },
      }),
    );
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(connectedWorker);

    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [connectedWorker],
          }).controller,
        { wrapper: createWrapper() },
      );

      expect(result.current.agentViewProps.item?.participants?.[0]?.channel).toBe("feishu");
      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");
      expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toContain("reg-dev");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });
      vi.useRealTimers();

      expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
      expect(result.current.agentViewProps.notice).toBe("feishuConnectConfigured");
      expect(result.current.agentViewProps.noticeTone).toBe("success");
      expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("clears expired Feishu pending registration from localStorage on load", async () => {
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
    };
    window.localStorage.setItem(
      feishuRegistrationStorageKey,
      JSON.stringify({
        "u-dev": {
          agent_id: "u-dev",
          connect_url: "https://feishu.example/connect",
          expires_at: "2000-01-01T00:00:00Z",
          participant_id: "dev",
          registration_id: "reg-dev",
        },
      }),
    );

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
          agents: [workerAgent],
        }).controller,
      { wrapper: createWrapper() },
    );

    await waitFor(() => expect(result.current.agentViewProps.item?.id).toBe("u-dev"));
    expect(result.current.agentViewProps.feishuPendingRegistration).toBeNull();
    expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toBeNull();
  });

  it("finalizes Feishu connection and refreshes the selected agent participants", async () => {
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
    };
    const connectedWorker: AgentLike = {
      ...workerAgent,
      participants: [
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(connectedWorker);
    window.localStorage.setItem(
      feishuRegistrationStorageKey,
      JSON.stringify({
        "u-dev": {
          agent_id: "u-dev",
          connect_url: "https://feishu.example/connect",
          expires_at: "2999-01-01T00:00:00Z",
          participant_id: "dev",
          registration_id: "reg-dev",
        },
      }),
    );

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
          agents: [workerAgent],
        }).controller,
      { wrapper: createWrapper() },
    );

    await waitFor(() =>
      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev"),
    );

    await act(async () => {
      await result.current.agentViewProps.onFinalizeFeishuConnect?.(workerAgent);
    });

    expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
    await waitFor(() => expect(result.current.agentViewProps.item?.participants?.[0]?.channel).toBe("feishu"));
    expect(result.current.agentViewProps.notice).toBe("feishuConnectConfigured");
    expect(result.current.agentViewProps.noticeTone).toBe("success");
    expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toBeNull();
  });

  it("disconnects Feishu by deleting the connected participant and refreshing the agent", async () => {
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
      participants: [
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };
    const disconnectedWorker: AgentLike = {
      ...workerAgent,
      participants: [],
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(disconnectedWorker);

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
          agents: [workerAgent],
        }).controller,
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.agentViewProps.onDisconnectFeishu?.(workerAgent);
    });

    expect(deleteFeishuParticipantRequest).toHaveBeenCalledWith("dev");
    await waitFor(() => expect(result.current.agentViewProps.item?.participants).toEqual([]));
    expect(result.current.agentViewProps.notice).toBe("feishuDisconnectConfigured");
    expect(result.current.agentViewProps.noticeTone).toBe("success");
  });

  it("automatically finalizes a pending Feishu connection after the user authorizes in Feishu", async () => {
    vi.useFakeTimers();
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
    };
    const connectedWorker: AgentLike = {
      ...workerAgent,
      participants: [
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(connectedWorker);

    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [workerAgent],
          }).controller,
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await result.current.agentViewProps.onStartFeishuConnect?.(workerAgent);
      });

      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });
      vi.useRealTimers();

      expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
      await waitFor(() => expect(result.current.agentViewProps.item?.participants?.[0]?.channel).toBe("feishu"));
      expect(result.current.agentViewProps.notice).toBe("feishuConnectConfigured");
      expect(result.current.agentViewProps.noticeTone).toBe("success");
      expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toBeNull();
    } finally {
      openSpy.mockRestore();
      vi.useRealTimers();
    }
  });

  it.each(["pending", "missing", "network"])(
    "refreshes actual Feishu bindings when registration is %s",
    async (outcome) => {
      vi.useFakeTimers();
      const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
      const workerAgent: AgentLike = { ...oldAgent, id: "u-dev", name: "dev", role: "worker" };
      const connectedWorker: AgentLike = {
        ...workerAgent,
        participants: [{ agent_id: "u-dev", channel: "feishu", channel_user_kind: "app_id", id: "dev", type: "agent" }],
      };
      if (outcome === "pending") {
        vi.mocked(finalizeFeishuRegistrationRequest).mockResolvedValue({ status: "pending", agent_id: "u-dev" });
      } else {
        vi.mocked(finalizeFeishuRegistrationRequest).mockRejectedValue({ status: outcome === "missing" ? 404 : 502 });
      }
      try {
        const { result } = renderHook(
          () =>
            useAgentControllerHarness({
              activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
              agents: [workerAgent],
            }).controller,
          { wrapper: createWrapper() },
        );
        await act(async () => {
          await result.current.agentViewProps.onStartFeishuConnect?.(workerAgent);
        });
        // Simulate completion elsewhere after the page loaded its disconnected agent.
        vi.mocked(fetchAgent).mockReset();
        vi.mocked(fetchAgent).mockResolvedValue(connectedWorker);
        await act(async () => {
          await vi.advanceTimersByTimeAsync(1_000);
        });
        expect(result.current.agentViewProps.item?.participants?.[0]?.channel).toBe("feishu");
        expect(Boolean(result.current.agentViewProps.feishuPendingRegistration)).toBe(outcome !== "missing");
        // A still-pending reconnect must continue polling after synchronization.
        if (outcome === "pending") {
          const calls = vi.mocked(finalizeFeishuRegistrationRequest).mock.calls.length;
          await act(async () => {
            await vi.advanceTimersByTimeAsync(1_000);
          });
          expect(vi.mocked(finalizeFeishuRegistrationRequest).mock.calls.length).toBeGreaterThan(calls);
        }
      } finally {
        openSpy.mockRestore();
        vi.useRealTimers();
      }
    },
  );

  it("automatically finalizes a Feishu reconnect for an already connected agent", async () => {
    vi.useFakeTimers();
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const connectedWorker: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
      participants: [
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(connectedWorker);

    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [connectedWorker],
          }).controller,
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await result.current.agentViewProps.onStartFeishuConnect?.(connectedWorker);
      });

      expect(startFeishuRegistrationRequest).toHaveBeenCalledWith("u-dev");
      expect(openSpy).toHaveBeenCalledWith("https://feishu.example/connect", "_blank", "noopener,noreferrer");
      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });
      vi.useRealTimers();

      expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
      expect(result.current.agentViewProps.notice).toBe("feishuConnectConfigured");
      expect(result.current.agentViewProps.noticeTone).toBe("success");
      expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toBeNull();
    } finally {
      openSpy.mockRestore();
      vi.useRealTimers();
    }
  });

  it("finalizes a pending Feishu reconnect immediately when the page regains focus", async () => {
    vi.useFakeTimers();
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const connectedWorker: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
      participants: [
        {
          agent_id: "u-dev",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "dev",
          type: "agent",
        },
      ],
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(connectedWorker);

    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [connectedWorker],
          }).controller,
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await result.current.agentViewProps.onStartFeishuConnect?.(connectedWorker);
      });

      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");
      expect(finalizeFeishuRegistrationRequest).not.toHaveBeenCalled();

      await act(async () => {
        window.dispatchEvent(new Event("focus"));
        await Promise.resolve();
      });
      vi.useRealTimers();

      expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
      expect(result.current.agentViewProps.notice).toBe("feishuConnectConfigured");
      expect(result.current.agentViewProps.noticeTone).toBe("success");
    } finally {
      openSpy.mockRestore();
      vi.useRealTimers();
    }
  });

  it("clears pending Feishu state when automatic finalize finds an expired registration", async () => {
    vi.useFakeTimers();
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
    };
    vi.mocked(finalizeFeishuRegistrationRequest).mockRejectedValueOnce({
      message: "registration expired",
      status: 410,
    });

    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [workerAgent],
          }).controller,
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await result.current.agentViewProps.onStartFeishuConnect?.(workerAgent);
      });

      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });

      expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
      expect(result.current.agentViewProps.feishuPendingRegistration).toBeNull();
      expect(window.localStorage.getItem(feishuRegistrationStorageKey)).toBeNull();
    } finally {
      openSpy.mockRestore();
      vi.useRealTimers();
    }
  });

  it("keeps automatic Feishu polling out of the visible channel busy state", async () => {
    vi.useFakeTimers();
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    const workerAgent: AgentLike = {
      ...oldAgent,
      id: "u-dev",
      name: "dev",
      role: "worker",
    };
    let resolveFinalize: (value: Awaited<ReturnType<typeof finalizeFeishuRegistrationRequest>>) => void = () => {};
    vi.mocked(finalizeFeishuRegistrationRequest).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveFinalize = resolve;
        }),
    );

    try {
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            activePane: { type: WorkspacePaneTypes.agent, id: "u-dev" },
            agents: [workerAgent],
          }).controller,
        { wrapper: createWrapper() },
      );

      await act(async () => {
        await result.current.agentViewProps.onStartFeishuConnect?.(workerAgent);
      });

      expect(result.current.agentViewProps.feishuPendingRegistration?.registration_id).toBe("reg-dev");
      expect(result.current.agentViewProps.feishuConnectBusy).toBe("");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });

      expect(finalizeFeishuRegistrationRequest).toHaveBeenCalledWith("reg-dev");
      expect(result.current.agentViewProps.feishuConnectBusy).toBe("");

      await act(async () => {
        resolveFinalize({
          agent_id: "u-dev",
          participant_id: "dev",
          registration_id: "reg-dev",
          status: "pending",
        });
        await Promise.resolve();
      });
    } finally {
      openSpy.mockRestore();
      vi.useRealTimers();
    }
  });

  it("uses the refreshed environment catalog when opening template creation", async () => {
    const catalog = (model: string) =>
      normalizeModelProviderCatalog({ providers: [{ id: "opencsg", status: "connected", models: [model] }] });
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValueOnce({
      provider: "csghub",
      model_provider_id: "opencsg",
      model_id: "production-model",
    });
    const productionCatalog = catalog("production-model");
    const stagingCatalog = catalog("staging-model");
    const refreshCatalog = async () => stagingCatalog;
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          openCSGAuthenticated: true,
          modelProviders: productionCatalog,
          modelProvidersLoaded: true,
          refreshWorkspaceModelProviders: refreshCatalog,
        }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.computerViewProps.onCreateAgent({
        id: "local.resume-scorer",
        name: "resume-scorer",
        runtime_kind: "codex",
      });
    });
    expect(result.current.agentProfileModalProps?.agentDraft.model_id).toBe("staging-model");
    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });
    expect(createBotRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        from_template: "local.resume-scorer",
        profile: "opencsg.staging-model",
        agent_profile: expect.objectContaining({ model_provider_id: "opencsg", model_id: "staging-model" }),
      }),
    );
  });

  it.each([false, true])("保留目录以外的模板模型并保存用户选择：%s", async (userChangesSelection) => {
    const catalog = normalizeModelProviderCatalog({
      providers: [{ id: "remote", status: "connected", models: ["platform-model"] }],
    });
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValueOnce({
      provider: "api",
      model_provider_id: "remote",
      model_id: "platform-model",
      reasoning_effort: "medium",
    });
    const { result } = renderHook(
      () => useAgentControllerHarness({ modelProviders: catalog, modelProvidersLoaded: true }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.openCreateAgentModal({
        id: "local.reviewer",
        name: "Reviewer",
        runtime_kind: "codex",
        runtime_options: { execution_mode: "read_only" },
        model_config: { model_id: "template-model", reasoning_effort: "high" },
      });
    });
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      from_template: "local.reviewer",
      model_provider_id: "remote",
      model_id: "template-model",
      reasoning_effort: "high",
      runtime_kind: "codex",
      runtime_options: { execution_mode: "read_only" },
    });
    if (userChangesSelection) {
      act(() => {
        const modal = result.current.agentProfileModalProps!;
        modal.onAgentDraftChange({ ...modal.agentDraft, model_id: "platform-model", reasoning_effort: "auto" });
      });
    }
    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });
    expect(createBotRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        from_template: "local.reviewer",
        agent_profile: expect.objectContaining({
          model_provider_id: "remote",
          model_id: userChangesSelection ? "platform-model" : "template-model",
          reasoning_effort: userChangesSelection ? "auto" : "high",
        }),
      }),
    );
  });

  it.each([null, normalizeModelProviderCatalog({ providers: [] })])(
    "clears stale create models when refreshing returns %j",
    async (catalog) => {
      vi.mocked(fetchAgentProfileDefaults).mockResolvedValueOnce({
        model_provider_id: "opencsg",
        model_id: "production-model",
      });
      const productionCatalog = normalizeModelProviderCatalog({
        providers: [{ id: "opencsg", models: ["production-model"] }],
      });
      const refreshCatalog = async () => catalog;
      const { result } = renderHook(
        () =>
          useAgentControllerHarness({
            modelProviders: productionCatalog,
            modelProvidersLoaded: true,
            refreshWorkspaceModelProviders: refreshCatalog,
          }).controller,
        { wrapper: createWrapper() },
      );
      await act(async () => {
        await result.current.computerViewProps.onCreateAgent();
      });
      expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
        model_provider_id: "",
        model_id: "",
      });
    },
  );

  it("initializes create agent drafts with an unused user-owned avatar", async () => {
    const availableAvatar = AGENT_AVATAR_OPTIONS.at(-1)?.value || "";
    const usedAvatarOptions = AGENT_AVATAR_OPTIONS.slice(0, -1);
    const agents = usedAvatarOptions.map((_, index): AgentLike => {
      const manager = index === 0;
      return {
        id: manager ? "u-manager" : `u-worker-${index}`,
        image: oldImage,
        name: manager ? "manager" : `worker-${index}`,
        role: manager ? "manager" : "worker",
        runtime_kind: "codex",
        status: "running",
        user_id: `user-${index}`,
      };
    });
    const users = usedAvatarOptions.map((option, index) => ({
      id: `user-${index}`,
      avatar: option.value,
      name: `user-${index}`,
    }));

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          agents,
          data: {
            current_user_id: "u-admin",
            rooms: [],
            users,
          },
        }).controller,
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps).not.toBeNull());
    expect(result.current.agentProfileModalProps?.agentDraft.avatar).toBe(availableAvatar);
  });

  it("saves a created worker avatar through the linked CSGClaw user", async () => {
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: "u-admin", rooms: [], users: [] } }).controller,
      {
        wrapper: createWrapper(),
      },
    );

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps?.agentDraft.avatar).toBeTruthy());
    const selectedAvatar = result.current.agentProfileModalProps?.agentDraft.avatar || "";

    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });

    const createPayload = vi.mocked(createBotRequest).mock.calls[0]?.[0];
    expect(createPayload).not.toHaveProperty("avatar");
    expect(patchCsgclawUserRequest).toHaveBeenCalledWith("user-worker", { avatar: selectedAvatar });
  });

  it("restarts a created worker left stopped after resource setup", async () => {
    const stoppedWorker: AgentLike = {
      ...oldAgent,
      id: "u-worker",
      name: "worker",
      participants: [
        {
          agent_id: "u-worker",
          channel: "csgclaw",
          channel_user_ref: "user-worker",
          id: "pt-worker",
          type: "agent",
        },
      ],
      role: "worker",
      status: "stopped",
    };
    const runningWorker = { ...stoppedWorker, status: "running" };
    const { result } = renderHook(() => useAgentControllerHarness(), { wrapper: createWrapper() });

    await act(async () => {
      await result.current.controller.computerViewProps.onCreateAgent();
    });
    await waitFor(() => expect(result.current.controller.agentProfileModalProps).not.toBeNull());

    vi.mocked(fetchAgent).mockReset().mockResolvedValue(stoppedWorker);
    vi.mocked(runAgentActionRequest).mockResolvedValue(runningWorker);

    await act(async () => {
      await result.current.controller.agentProfileModalProps?.onSave();
    });

    expect(fetchAgent).toHaveBeenCalledWith("u-worker", { cacheBust: true });
    expect(runAgentActionRequest).toHaveBeenCalledWith("u-worker", "start");
    expect(result.current.selectAgent).toHaveBeenCalledWith(
      expect.objectContaining({ id: "u-worker", status: "running" }),
      { replace: true },
    );
  });

  it("uses another available provider when OpenCSG is signed out", async () => {
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValue({
      model_provider_id: "opencsg",
      model_id: "deepseek-v4",
      profile_complete: true,
      provider: "csghub",
    });
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          modelProviders: normalizeModelProviderCatalog({
            providers: [{ id: "custom", status: "connected", models: ["chat"] }],
          }),
          modelProvidersLoaded: true,
        }).controller,
      {
        wrapper: createWrapper(),
      },
    );

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });
    await waitFor(() => expect(result.current.agentProfileModalProps).not.toBeNull());

    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });

    expect(createBotRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        agent_profile: expect.objectContaining({ model_provider_id: "custom", model_id: "chat" }),
      }),
    );
  });

  it("keeps a migrated worker avatar after saving through its canonical IM user", async () => {
    const originalAvatar = "avatar/3D-3.png";
    const nextAvatar = "avatar/cartoon-2.png";
    const workerAgent: AgentLike = {
      agent_profile: profile,
      id: "agent-zoyz2k",
      image: oldImage,
      name: "dev",
      participants: [
        {
          agent_id: "agent-zoyz2k",
          channel: "feishu",
          channel_user_kind: "app_id",
          id: "pt-zoyz2k-5905c292",
          type: "agent",
        },
      ],
      profile_complete: true,
      role: "worker",
      runtime_kind: "codex",
      status: "running",
    };
    vi.mocked(fetchAgent).mockReset();
    vi.mocked(fetchAgent).mockResolvedValue(workerAgent);
    vi.mocked(updateAgentRequest).mockResolvedValue(workerAgent);
    vi.mocked(patchCsgclawUserRequest).mockResolvedValue({
      avatar: nextAvatar,
      id: "user-zoyz2k",
      name: "dev",
    });

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "agent-zoyz2k" },
          agents: [workerAgent],
          data: {
            current_user_id: "user-admin",
            rooms: [],
            users: [{ avatar: originalAvatar, id: "user-zoyz2k", name: "dev" }],
          },
        }).controller,
      { wrapper: createWrapper() },
    );

    await waitFor(() => expect(result.current.agentViewProps.draft?.avatar).toBe(originalAvatar));

    act(() => {
      result.current.agentViewProps.onDraftChange?.({
        ...result.current.agentViewProps.draft!,
        avatar: nextAvatar,
      });
    });

    await act(async () => {
      await result.current.agentViewProps.onSave?.();
    });

    expect(patchCsgclawUserRequest).toHaveBeenCalledWith("user-zoyz2k", { avatar: nextAvatar });
    expect(result.current.agentViewProps.draft?.avatar).toBe(nextAvatar);
    expect(result.current.agentItems.find((agent) => agent.id === workerAgent.id)?.avatar).toBe(nextAvatar);
  });

  it("explains how to fix an occupied agent name in the creation wizard", async () => {
    const translate = createTranslator("en");
    vi.mocked(createBotRequest).mockRejectedValueOnce({
      status: 409,
      code: "agent_name_conflict",
      message: 'name "Review" already exists',
    });
    const { result } = renderHook(() => useAgentControllerHarness({ agents: [oldAgent], t: translate }).controller, {
      wrapper: createWrapper(),
    });
    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });
    act(() => {
      const modal = result.current.agentProfileModalProps!;
      modal.onAgentDraftChange({
        ...modal.agentDraft,
        from_template: "",
        name: "Review",
        model_provider_id: "codex",
        model_id: "gpt-5.5",
      });
    });
    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });
    expect(result.current.agentProfileModalProps?.agentError).toBe(
      'The agent name "Review" is already in use. Return to the Profile step, change the name, and try again.',
    );
    expect(result.current.agentProfileModalProps?.agentDraft.name).toBe("Review");
  });

  it("retries template worker creation with a suffixed name when the template name already exists", async () => {
    const duplicateError: ApiError = {
      status: 409,
      message: 'agent name "Worker" already exists',
    };
    vi.mocked(createBotRequest)
      .mockRejectedValueOnce(duplicateError)
      .mockResolvedValueOnce({
        ...oldAgent,
        id: "u-worker-2",
        name: "Worker-2",
        participants: [
          {
            agent_id: "u-worker-2",
            channel: "csgclaw",
            channel_user_ref: "user-worker",
            id: "pt-worker-2",
            type: "agent",
          },
        ],
        role: "worker",
      });

    const existingWorker: AgentLike = {
      ...oldAgent,
      id: "u-worker-existing",
      name: "Worker",
      role: "worker",
    };

    const { result } = renderHook(() => useAgentControllerHarness({ agents: [oldAgent, existingWorker] }).controller, {
      wrapper: createWrapper(),
    });

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps).not.toBeNull());

    act(() => {
      const draft = result.current.agentProfileModalProps?.agentDraft;
      result.current.agentProfileModalProps?.onAgentDraftChange({
        ...draft!,
        from_template: "builtin.codex-worker",
        template_name: "Worker",
        name: "Worker",
        model_provider_id: "codex",
        model_id: "gpt-5.5",
      });
    });

    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });

    expect(createBotRequest).toHaveBeenCalledTimes(2);
    expect(vi.mocked(createBotRequest).mock.calls[0]?.[0]).toEqual(expect.objectContaining({ name: "Worker" }));
    expect(vi.mocked(createBotRequest).mock.calls[1]?.[0]).toEqual(expect.objectContaining({ name: "Worker-2" }));
    expect(result.current.agentProfileModalProps).toBeNull();
  });

  it("keeps retrying template worker creation for legacy duplicate-name responses without 409", async () => {
    const duplicateError: ApiError = {
      status: 400,
      message: 'agent name "Worker" already exists',
    };
    vi.mocked(createBotRequest)
      .mockRejectedValueOnce(duplicateError)
      .mockResolvedValueOnce({
        ...oldAgent,
        id: "u-worker-2",
        name: "Worker-2",
        participants: [
          {
            agent_id: "u-worker-2",
            channel: "csgclaw",
            channel_user_ref: "user-worker",
            id: "pt-worker-2",
            type: "agent",
          },
        ],
        role: "worker",
      });

    const existingWorker: AgentLike = {
      ...oldAgent,
      id: "u-worker-existing",
      name: "Worker",
      role: "worker",
    };

    const { result } = renderHook(() => useAgentControllerHarness({ agents: [oldAgent, existingWorker] }).controller, {
      wrapper: createWrapper(),
    });

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps).not.toBeNull());

    act(() => {
      const draft = result.current.agentProfileModalProps?.agentDraft;
      result.current.agentProfileModalProps?.onAgentDraftChange({
        ...draft!,
        from_template: "builtin.codex-worker",
        template_name: "Worker",
        name: "Worker",
        model_provider_id: "codex",
        model_id: "gpt-5.5",
      });
    });

    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });

    expect(createBotRequest).toHaveBeenCalledTimes(2);
    expect(vi.mocked(createBotRequest).mock.calls[1]?.[0]).toEqual(expect.objectContaining({ name: "Worker-2" }));
  });

  it("saves a created notification avatar through the linked CSGClaw user", async () => {
    const { result } = renderHook(
      () => useAgentControllerHarness({ data: { current_user_id: "u-admin", rooms: [], users: [] } }).controller,
      {
        wrapper: createWrapper(),
      },
    );

    await act(async () => {
      await result.current.openCreateNotificationParticipantModal();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps?.agentDraft.avatar).toBeTruthy());
    const selectedAvatar = result.current.agentProfileModalProps?.agentDraft.avatar || "";

    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });

    const createPayload = vi.mocked(createNotificationBotRequest).mock.calls[0]?.[0];
    expect(createPayload).not.toHaveProperty("avatar");
    expect(patchCsgclawUserRequest).toHaveBeenCalledWith("user-notifier", { avatar: selectedAvatar });
  });

  it("saves an existing notification avatar through its linked CSGClaw user", async () => {
    const originalAvatar = "avatar/3D-4.png";
    const nextAvatar = "avatar/cartoon-4.png";
    const notificationAgent: AgentLike = {
      bot_type: "notification",
      id: "pt-notifier",
      name: "notifier",
      role: "worker",
      runtime_kind: "notifier",
      runtime_options: {
        notifier: {
          delivery_mode: "webhook",
          webhook_token: "configured",
        },
      },
      type: "notification",
      user_id: "user-notifier",
    };

    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          activePane: { type: WorkspacePaneTypes.agent, id: "pt-notifier" },
          agents: [notificationAgent],
          data: {
            current_user_id: "user-admin",
            rooms: [],
            users: [{ avatar: originalAvatar, id: "user-notifier", name: "notifier" }],
          },
        }).controller,
      { wrapper: createWrapper() },
    );

    await waitFor(() => expect(result.current.agentViewProps.draft?.avatar).toBe(originalAvatar));

    act(() => {
      result.current.agentViewProps.onDraftChange?.({
        ...result.current.agentViewProps.draft!,
        avatar: nextAvatar,
      });
    });

    await act(async () => {
      await result.current.agentViewProps.onSave?.();
    });

    expect(patchNotificationBotRequest).toHaveBeenCalledWith(
      "pt-notifier",
      expect.objectContaining({ name: "notifier" }),
    );
    expect(patchCsgclawUserRequest).toHaveBeenCalledWith("user-notifier", { avatar: nextAvatar });
    expect(result.current.agentViewProps.draft?.avatar).toBe(nextAvatar);
  });

  it.each(["unspecified", "unavailable"])("requires model selection when defaults are %s", async (state) => {
    if (state === "unavailable") vi.mocked(fetchAgentProfileDefaults).mockRejectedValue(new Error("unavailable"));
    else
      vi.mocked(fetchAgentProfileDefaults).mockResolvedValue({
        model_id: "",
        model_provider_id: "",
        image_generation: null,
        video_generation: null,
      });
    const modelProviders = normalizeModelProviderCatalog({
      providers: [
        {
          id: "codex",
          kind: "codex",
          builtin: true,
          display_name: "Codex",
          status: "connected",
          models: ["gpt-5.5"],
        },
      ],
    });
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          modelProviders,
          modelProvidersLoaded: true,
        }).controller,
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps).not.toBeNull());
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      model_provider_id: "",
      model_id: "",
      image_generation: null,
      video_generation: null,
    });
    act(() =>
      result.current.agentProfileModalProps?.onAgentDraftChange({
        ...result.current.agentProfileModalProps!.agentDraft,
        model_provider_id: "codex",
        model_id: "gpt-5.5",
      }),
    );
    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({ model_provider_id: "", model_id: "" });
  });

  it("does not offer Codex model provider for agent creation when Codex CLI is unavailable", async () => {
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValueOnce({
      provider: "codex",
      model_provider_id: "codex",
      model_id: "gpt-5.5",
      profile_complete: true,
    });
    const modelProviders = normalizeModelProviderCatalog({
      providers: [
        {
          id: "codex",
          kind: "codex",
          builtin: true,
          display_name: "Codex",
          status: "connected",
          models: ["gpt-5.5"],
        },
        {
          id: "opencsg",
          kind: "opencsg",
          builtin: true,
          display_name: "OpenCSG",
          status: "connected",
          models: ["deepseek-v4"],
        },
      ],
    });
    const { result } = renderHook(
      () =>
        useAgentControllerHarness({
          openCSGAuthenticated: true,
          bootstrapConfig: {
            manager_runtime: {
              name: "codex",
              label: "Codex CLI",
              installed: false,
            },
          },
          modelProviders,
          modelProvidersLoaded: true,
        }).controller,
      { wrapper: createWrapper() },
    );

    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });

    await waitFor(() => expect(result.current.agentProfileModalProps).not.toBeNull());
    expect(result.current.agentProfileModalProps?.agentModelOptions.map((option) => option.providerID)).not.toContain(
      "codex",
    );
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      provider: "csghub",
      model_provider_id: "opencsg",
      model_id: "deepseek-v4",
    });
  });
  it("prefills and submits the last successful conversation, image and video choices", async () => {
    const models = normalizeModelProviderCatalog({
      providers: [
        {
          id: "service",
          status: "connected",
          models: ["chat", "another"],
          image_models: ["image-first", "image-last"],
          video_models: ["video-first", "video-last"],
        },
      ],
    });
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValue({
      provider: "api",
      model_provider_id: "service",
      model_id: "another",
      image_generation: { provider_id: "service", model_id: "image-last" },
      video_generation: { provider_id: "service", model_id: "video-last" },
    });
    const { result } = renderHook(
      () => useAgentControllerHarness({ modelProviders: models, modelProvidersLoaded: true }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.computerViewProps.onCreateAgent({
        id: "builtin.codex-worker",
        name: "new-worker",
        runtime_kind: "codex",
      });
    });
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      model_provider_id: "service",
      model_id: "another",
      image_generation: { provider_id: "service", model_id: "image-last" },
      video_generation: { provider_id: "service", model_id: "video-last" },
    });
    await act(async () => {
      await result.current.agentProfileModalProps?.onSave();
    });
    expect(createBotRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        agent_profile: expect.objectContaining({
          model_provider_id: "service",
          model_id: "another",
          image_generation: { provider_id: "service", model_id: "image-last" },
          video_generation: { provider_id: "service", model_id: "video-last" },
        }),
      }),
    );
  });

  it("replaces disconnected defaults while retaining an unassigned video model", async () => {
    const models = normalizeModelProviderCatalog({
      providers: [
        { id: "service", status: "connected", models: ["chat"], image_models: ["image"], video_models: ["video"] },
        {
          id: "failed",
          status: "failed",
          models: ["old"],
          image_models: ["stale-image"],
          video_models: ["stale-video"],
        },
      ],
    });
    vi.mocked(fetchAgentProfileDefaults).mockResolvedValue({
      model_provider_id: "failed",
      model_id: "old",
      image_generation: { provider_id: "failed", model_id: "stale-image" },
    });
    const { result } = renderHook(
      () => useAgentControllerHarness({ modelProviders: models, modelProvidersLoaded: true }).controller,
      { wrapper: createWrapper() },
    );
    await act(async () => {
      await result.current.computerViewProps.onCreateAgent();
    });
    expect(result.current.agentProfileModalProps?.agentDraft).toMatchObject({
      model_provider_id: "service",
      model_id: "chat",
      image_generation: { provider_id: "service", model_id: "image" },
      video_generation: null,
    });
  });
});
