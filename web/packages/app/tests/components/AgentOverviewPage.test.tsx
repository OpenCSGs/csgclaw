import { act, fireEvent, render as renderView, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { MemoryRouter, useLocation, useNavigate } from "react-router-dom";
import type { UseQueryResult } from "@tanstack/react-query";
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import { useWorkspaceHubTemplateQuery, useWorkspaceHubTemplatesQuery } from "@/hooks/workspace/workspaceQueries";
import type { HubTemplate } from "@/models/hubWorkspace";
import type { AgentLike } from "@/models/agents";
import type { WorkspaceTeam } from "@/models/tasks";
import { AgentOverviewPage } from "@/pages/AgentOverviewPage/AgentOverviewPage";
import { createTranslator } from "@/shared/i18n";
import { CLOUD_AGENTS_STORAGE_KEY, PINNED_ENTITIES_STORAGE_KEY } from "@/shared/storage/keys";
import { RELAY_PUBLICATIONS_CHANGED_EVENT } from "@/shared/constants/relay";
import { fetchCloudAgentTemplate, fetchRelayCatalog, fetchCloudProfile } from "@/api/relay";
import { fetchConversationResourceBatch } from "@/api/agentResources";
import { listScionAgents } from "@/api/scionRegistry";
import * as hubAPI from "@/api/hub";
import { cloudAgentFixture } from "../helpers/cloudAgentFixture";
import { paneFromLocation } from "@/models/routing";
import { createQueryWrapper } from "../helpers/queryClient";

vi.mock("@/api/scionRegistry", () => ({ listScionAgents: vi.fn(), setScionFavorite: vi.fn() }));
vi.mock("@/api/cloudFavorites", () => ({
  fetchCloudFavorites: vi.fn().mockResolvedValue([]),
  updateCloudFavorite: vi.fn().mockResolvedValue([]),
}));
vi.mock("@/api/relay", () => ({
  fetchRelayCatalog: vi.fn(),
  fetchCloudAgentTemplate: vi.fn(),
  fetchCloudProfile: vi.fn(),
}));
vi.mock("@/api/agentResources", () => ({ fetchConversationResourceBatch: vi.fn() }));
beforeEach(() => {
  vi.mocked(fetchRelayCatalog).mockResolvedValue([]);
  vi.mocked(listScionAgents).mockResolvedValue({ owner: "alice", agents: [] });
  vi.mocked(fetchCloudAgentTemplate).mockResolvedValue(null);
});

vi.mock("@/hooks/workspace/workspaceQueries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/workspace/workspaceQueries")>()),
  useWorkspaceHubTemplatesQuery: vi.fn(),
  useWorkspaceHubTemplateQuery: vi.fn(),
}));

vi.mock("@/components/business/HubDetailPane", () => ({
  HubDetailPane: ({
    hub,
    inlineTemplateDetail,
    inlineTemplateInstanceModel,
  }: {
    hub: { detailPaneProps: { selectedTemplateId: string } };
    inlineTemplateDetail?: boolean;
    inlineTemplateInstanceModel?: string;
  }) => (
    <section aria-label="Template detail" data-inline={inlineTemplateDetail}>
      {hub.detailPaneProps.selectedTemplateId}
      {inlineTemplateInstanceModel}
    </section>
  ),
}));

function render(element: Parameters<typeof renderView>[0]) {
  return renderView(element, { wrapper: createQueryWrapper().wrapper });
}

const template: HubTemplate = {
  id: "builtin.codex-worker",
  name: "Codex worker",
  role: "worker",
  source: { name: "builtin", kind: "builtin" },
};

function queryState<T = HubTemplate[]>(patch: Partial<UseQueryResult<T>> = {}): UseQueryResult<T> {
  return {
    data: undefined,
    isLoading: false,
    isFetching: false,
    isError: false,
    refetch: vi.fn(),
    ...patch,
  } as UseQueryResult<T>;
}

function NavigationState() {
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <output aria-label="Current URL">
        {location.pathname}
        {location.search}
      </output>
      <button onClick={() => navigate(-1)}>Back</button>
      <button onClick={() => navigate(1)}>Forward</button>
    </>
  );
}

function Page({
  route = "/agents?tab=templates",
  username = "",
  authExpired = false,
  locale = "zh",
  onRequireOpenCSGAuthentication = vi.fn(),
  onLogin = vi.fn(),
  authBusy = false,
  authPending = false,
  agents = [],
  teams = [],
}: {
  route?: string;
  username?: string;
  authExpired?: boolean;
  locale?: "zh" | "en";
  onRequireOpenCSGAuthentication?: () => boolean;
  onLogin?: () => void;
  authBusy?: boolean;
  authPending?: boolean;
  agents?: AgentLike[];
  teams?: WorkspaceTeam[];
}) {
  const [selectedTemplate, setSelectedTemplate] = useState<HubTemplate>();
  const selectedTemplateId = selectedTemplate?.id || "";
  const controller = {
    ready: true,
    activePane: { type: "agents", id: "" },
    sidebarProps: {
      t: createTranslator(locale),
      authExpired,
      onRequireOpenCSGAuthentication,
      onLogin,
      authBusy,
      authPending,
      authStatus: {
        authenticated: Boolean(username),
        user_id: username,
        opencsg_base_url: "https://qa.opencsg.com/account",
      },
      workerAgentItems: agents,
      teams,
    },
    agentViewProps: { item: null },
    hubViewProps: {
      hub: { detailPaneProps: { selectedTemplate, selectedTemplateId, selectedResourceType: "template" } },
      t: createTranslator("zh"),
      onSelectTemplateInPlace: setSelectedTemplate,
    },
  } as unknown as WorkspaceController;
  return (
    <MemoryRouter initialEntries={[route]}>
      <WorkspaceControllerProvider controller={controller}>
        <AgentOverviewPage />
        <NavigationState />
      </WorkspaceControllerProvider>
    </MemoryRouter>
  );
}

function TeamNavigationContents({ remountOnNavigation = false }: { remountOnNavigation?: boolean }) {
  const location = useLocation();
  const navigate = useNavigate();
  const activePane = paneFromLocation(location.pathname);
  const t = createTranslator("zh");
  const agents = [{ id: "agent-worker", name: "测试智能体", role: "worker" }];
  const teams = ["1", "2"].map((id) => ({
    id: `team-${id}`,
    title: `回归团队 ${id}`,
    lead_agent_id: "agent-worker",
    member_agent_ids: ["agent-worker"],
    status: "active",
    created_at: "",
    updated_at: "",
  }));
  const controller = {
    ready: true,
    activePane,
    sidebarProps: {
      t,
      workerAgentItems: agents,
      teams,
      onSelectAgent: (agent: AgentLike) => navigate(`/agents/${agent.id}`),
      onSelectTeam: (team: WorkspaceTeam) => navigate(`/teams/${team.id}`),
    },
    agentViewProps: { item: null },
    teamViewProps: { t, agents, team: teams.find((team) => team.id === activePane.id) },
  } as unknown as WorkspaceController;
  return (
    <WorkspaceControllerProvider controller={controller}>
      <AgentOverviewPage key={remountOnNavigation ? `${location.pathname}${location.search}` : undefined} />
      <button onClick={() => navigate("/teams/team-1")}>Go to referenced team</button>
      <NavigationState />
    </WorkspaceControllerProvider>
  );
}

describe("agent overview team navigation", () => {
  beforeEach(() => vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState()));
  afterEach(() => {
    localStorage.removeItem(CLOUD_AGENTS_STORAGE_KEY);
    localStorage.removeItem(`${PINNED_ENTITIES_STORAGE_KEY}:${location.pathname}:`);
  });

  it("opens the Scion profile with only the remote row selected", async () => {
    vi.mocked(listScionAgents).mockResolvedValue({
      owner: "alice",
      agents: [
        {
          agent_id: "remote-one",
          local_id: "agent-worker",
          display_name: "Developer",
          created_by: "alice",
          namespace: "user/alice",
          canonical_name: "user/alice/dev",
          description: "Review code",
          favorite: true,
          capacity: { online_workers: 1, schedulable_slots: 1 },
          intake: { state: "accepting" },
          repo_scope_policy: { mode: "selected_repos", repos: [{ repo: "user/alice/demo" }] },
          version_detail: {},
        },
      ],
    });
    render(
      <MemoryRouter initialEntries={["/agents/agent-worker"]}>
        <TeamNavigationContents />
      </MemoryRouter>,
    );
    const list = within(document.getElementById("agent-overview-list")!);
    const user = userEvent.setup();
    await user.click(await list.findByRole("button", { name: /Developer/ }));
    expect(screen.getByLabelText("Current URL")).toHaveTextContent("/agents?scion=remote-one");
    expect(list.getByRole("button", { name: /测试智能体/ })).not.toHaveAttribute("aria-current", "true");
    expect(list.getByRole("button", { name: /Developer/ })).toHaveAttribute("aria-current", "true");
    const profile = screen
      .getByRole("heading", { name: "Developer", level: 1 })
      .closest<HTMLElement>(".agent-detail-pane")!;
    expect(within(profile).getByRole("region", { name: "智能体介绍" })).toHaveTextContent("Review code");
    expect(within(profile).getByText("user/alice/demo")).toBeVisible();
    expect(within(profile).getByRole("button", { name: "新建任务" })).toBeEnabled();
    expect(within(profile).queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("shows the empty Teams filter on the team overview route", () => {
    render(<Page route="/teams" />);

    expect(screen.getByRole("button", { name: "团队 0" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("选一个智能体或团队")).toBeVisible();
  });

  it("keeps pin actions separate from selection and reveals collapsed matches when searching", async () => {
    render(
      <MemoryRouter initialEntries={["/teams/team-1"]}>
        <TeamNavigationContents />
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "全部 3" }));
    const list = within(document.getElementById("agent-overview-list")!);
    const selected = list.getByRole("button", { name: /回归团队 1/ });
    expect(selected).toHaveAttribute("aria-current", "true");
    const agent = () => list.getByRole("button", { name: /测试智能体/ });
    await user.click(within(agent().parentElement!).getByRole("button", { name: "置顶" }));

    const heading = list.getByRole("button", { name: "置顶", expanded: true });
    await user.click(heading);
    expect(heading).toHaveAttribute("aria-expanded", "false");
    expect(list.queryByRole("button", { name: /测试智能体/ })).not.toBeInTheDocument();
    expect(selected).toBeVisible();

    await user.type(screen.getByRole("textbox", { name: "搜索智能体和团队" }), "测试");
    expect(heading).toHaveAttribute("aria-expanded", "true");
    expect(agent()).toBeVisible();
    await user.click(within(agent().parentElement!).getByRole("button", { name: "取消置顶" }));
    expect(heading).not.toBeInTheDocument();
    expect(agent()).toBeVisible();
    expect(screen.getByLabelText("Current URL")).toHaveTextContent("/teams/team-1");
  });

  it("keeps All selected while switching between agent and team details, including history navigation", async () => {
    render(
      <MemoryRouter initialEntries={["/agents"]}>
        <TeamNavigationContents />
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    for (const [name, path] of [
      [/测试智能体/, "/agents/agent-worker"],
      [/回归团队 1/, "/teams/team-1"],
      [/回归团队 2/, "/teams/team-2"],
      [/测试智能体/, "/agents/agent-worker"],
      [/^Back$/, "/teams/team-2"],
      [/^Forward$/, "/agents/agent-worker"],
    ] as const) {
      const list = within(document.getElementById("agent-overview-list")!);
      const controls = name.source === "^Back$" || name.source === "^Forward$" ? screen : list;
      await user.click(controls.getByRole("button", { name }));
      await waitFor(() => expect(screen.getByLabelText("Current URL")).toHaveTextContent(path));
      expect(list.getByRole("button", { name: "全部 3" })).toHaveAttribute("aria-pressed", "true");
      expect(list.getByRole("button", { name: /测试智能体/ })).toBeVisible();
      expect(list.getByRole("button", { name: /回归团队 1/ })).toBeVisible();
      expect(list.getByRole("button", { name: /回归团队 2/ })).toBeVisible();
    }
    await waitFor(() => expect(screen.getByLabelText("Current URL")).toHaveTextContent("/agents/agent-worker"));
  });

  it("keeps the team filter and search when selecting another result", async () => {
    render(
      <MemoryRouter initialEntries={["/teams/team-1"]}>
        <TeamNavigationContents />
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox", { name: "搜索智能体和团队" }), "回归团队");
    await user.click(screen.getByRole("button", { name: /回归团队 2/ }));
    expect(await screen.findByRole("heading", { name: "回归团队 2", level: 1 })).toBeVisible();
    expect(screen.getByRole("button", { name: "团队 2" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("textbox", { name: "搜索智能体和团队" })).toHaveValue("回归团队");
  });

  it.each(["全部 4", "云端 1"])("preserves %s and the search when opening a cloud result", async (filterLabel) => {
    vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
    render(
      <MemoryRouter initialEntries={["/agents"]}>
        <TeamNavigationContents />
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: filterLabel }));
    await user.type(screen.getByRole("textbox", { name: "搜索智能体和团队" }), "合同");
    await user.click(screen.getByRole("button", { name: /合同条款审阅/ }));
    expect(await screen.findByRole("heading", { name: "合同条款审阅", level: 1 })).toBeVisible();
    expect(screen.getByRole("button", { name: filterLabel })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("textbox", { name: "搜索智能体和团队" })).toHaveValue("合同");
  });

  it.each(["/agents", "/teams/team-2"])(
    "switches the list to teams and clears the agent search when navigating from %s",
    async (route) => {
      render(
        <MemoryRouter initialEntries={[route]}>
          <TeamNavigationContents />
        </MemoryRouter>,
      );
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: "智能体 1" }));
      await user.type(screen.getByRole("textbox", { name: "搜索智能体和团队" }), "测试智能体");
      await user.click(screen.getByRole("button", { name: "Go to referenced team" }));
      expect(await screen.findByRole("heading", { name: "回归团队 1", level: 1 })).toBeVisible();
      expect(screen.getByRole("button", { name: "团队 2" })).toHaveAttribute("aria-pressed", "true");
      expect(screen.getByRole("button", { name: "智能体 1" })).toHaveAttribute("aria-pressed", "false");
      expect(screen.getByRole("textbox", { name: "搜索智能体和团队" })).toHaveValue("");
      expect(screen.getByRole("button", { name: /回归团队 1/ })).toBeVisible();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    },
  );

  it("selects the team filter when opening a team directly", async () => {
    render(
      <MemoryRouter initialEntries={["/teams/team-1"]}>
        <TeamNavigationContents />
      </MemoryRouter>,
    );
    expect(await screen.findByRole("heading", { name: "回归团队 1", level: 1 })).toBeVisible();
    expect(screen.getByRole("button", { name: "团队 2" })).toHaveAttribute("aria-pressed", "true");
  });

  it.each([
    { route: "/agents/agent-worker", filter: "智能体 1", query: "测试智能体" },
    { route: "/agents?cloud=agt_demo_contract_reviewer", filter: "云端 1", query: "合同" },
    { route: "/agents/agent-worker", filter: "全部 4", query: "测试智能体" },
    { route: "/agents/agent-worker", filter: "智能体 1", query: "测试智能体", remount: true },
  ])(
    "restores the $filter filter and search per history entry on Back and Forward",
    async ({ route, filter, query, remount }) => {
      vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
      localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
      render(
        <MemoryRouter initialEntries={[route]}>
          <TeamNavigationContents remountOnNavigation={remount} />
        </MemoryRouter>,
      );
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: filter }));
      await user.type(screen.getByRole("textbox", { name: "搜索智能体和团队" }), query);
      await user.click(screen.getByRole("button", { name: "Go to referenced team" }));
      await user.click(screen.getByRole("button", { name: "团队 2" }));
      await user.clear(screen.getByRole("textbox", { name: "搜索智能体和团队" }));
      await user.type(screen.getByRole("textbox", { name: "搜索智能体和团队" }), "回归团队 1");

      await user.click(screen.getByRole("button", { name: "Back" }));
      expect(screen.getByLabelText("Current URL")).toHaveTextContent(route);
      expect(screen.getByRole("button", { name: filter })).toHaveAttribute("aria-pressed", "true");
      expect(screen.getByRole("textbox", { name: "搜索智能体和团队" })).toHaveValue(query);

      await user.click(screen.getByRole("button", { name: "Forward" }));
      expect(screen.getByLabelText("Current URL")).toHaveTextContent("/teams/team-1");
      expect(screen.getByRole("button", { name: "团队 2" })).toHaveAttribute("aria-pressed", "true");
      expect(screen.getByRole("textbox", { name: "搜索智能体和团队" })).toHaveValue("回归团队 1");
    },
  );
});

describe("agent overview template market", () => {
  /**
   * 模板市场改版后（2026-12-07）的界面是「横幅 + 卡片网格」，
   * 点卡片打开的是一个**弹窗**里的模板详情（`HubDetailPane`）。
   *
   * ⚠️ 两条写测试时的注意点：
   *  1. 卡片的可点区域是一个 button，其可访问名 = 标题 + 说明，
   *     所以按名字查要用正则（`/Codex worker/`），别用精确字符串；
   *  2. 弹窗是 modal —— 它开着的时候页面其余部分带 `aria-hidden`，
   *     `screen.getByRole(...)` 查不到列表，需要先关弹窗或用 `within(dialog)`。
   */
  it.each([
    { kind: "builtin", id: "builtin.codex-worker", filter: "local" },
    { kind: "local", id: "local.worker", filter: "local" },
    { kind: "remote", id: "agentichub/worker", filter: "official" },
    { kind: "remote", id: "alice/worker", filter: "mine" },
  ])("shows the template avatar for $id in $filter templates", ({ kind, id, filter }) => {
    const saved: HubTemplate = {
      id,
      name: "Template with avatar",
      role: "worker",
      avatar: "avatar/3D-4.png",
      source: { kind },
    };
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [saved] }));
    render(<Page route={`/agents?tab=templates&filter=${filter}`} username="alice" />);
    const card = screen.getByRole("button", { name: /Template with avatar/ });
    expect(within(card).getByAltText("")).toHaveAttribute(
      "src",
      kind === "local" ? "avatar/3D-4.png" : "avatar/template.png",
    );
  });

  it.each([
    { kind: "builtin", id: "builtin.codex-worker", filter: "local" },
    { kind: "remote", id: "agentichub/worker", filter: "official" },
  ])("shows the shared avatar for official $id when no avatar is provided", ({ kind, id, filter }) => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({ data: [{ ...template, id, source: { kind } }] }),
    );
    render(<Page route={`/agents?tab=templates&filter=${filter}`} />);
    const card = screen.getByRole("button", { name: /Codex worker/ });
    expect(within(card).getByAltText("")).toHaveAttribute("src", "avatar/template.png");
  });

  it("keeps the bundled default avatar for local templates with no avatar", () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({ data: [{ ...template, id: "local.worker", source: { kind: "local" } }] }),
    );
    render(<Page route="/agents?tab=templates&filter=local" />);
    const card = screen.getByRole("button", { name: /Codex worker/ });
    expect(within(card).getByAltText("")).toHaveAttribute("src", "avatar/3D-1.png");
  });

  it.each(["local", "remote"])("displays and searches %s template display names", async (kind) => {
    const user = userEvent.setup();
    const saved: HubTemplate = {
      id: kind === "local" ? "local.internal-worker" : "alice/internal-worker",
      name: "internal-worker",
      role: "worker",
      display_name: "测试中文名",
      namespace: kind === "remote" ? "alice" : undefined,
      source: { kind },
    };
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [saved] }));
    render(<Page route="/agents?tab=templates&filter=all" username="alice" />);
    expect(screen.getByRole("button", { name: /测试中文名/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /internal-worker/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole("textbox"), "测试中文");
    await user.click(screen.getByRole("button", { name: /测试中文名/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("region", { name: "Template detail" })).toHaveTextContent(saved.id!);
  });

  it("switches template categories using the shared control's keyboard navigation", async () => {
    const user = userEvent.setup();
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [template] }));
    render(<Page />);
    screen.getByRole("radio", { name: "全部 1" }).focus();
    await user.keyboard("{ArrowRight} ");
    expect(screen.getByRole("radio", { name: "官方 0" })).toBeChecked();
    expect(screen.getByLabelText("Current URL")).toHaveTextContent("filter=official");
  });

  it("shows template tags on cards and finds templates by those tags", async () => {
    const user = userEvent.setup();
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({
        data: [
          { ...template, tags: ["合同审核"] },
          { ...template, id: "local.other", name: "Other worker" },
        ],
      }),
    );
    render(<Page />);
    expect(within(screen.getAllByRole("article")[0]).getByText("合同审核")).toBeVisible();

    await user.type(screen.getByRole("textbox", { name: "搜索模板名称、用途或标签" }), "合同审核");
    expect(screen.getByRole("button", { name: /Codex worker/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /Other worker/ })).not.toBeInTheDocument();
  });

  it("groups templates by source in a fixed order", () => {
    const remote = (id: string, name: string, namespace: string): HubTemplate => ({
      id,
      name,
      namespace,
      role: "worker",
      source: { kind: "remote" },
    });
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({
        data: [
          remote("bob/worker", "Bob worker", "bob"),
          remote("alice/worker", "Alice worker", "alice"),
          remote("agentichub/worker", "Hub worker", "agentichub"),
          { id: "local.worker", name: "Local worker", role: "worker", source: { kind: "local" } },
        ],
      }),
    );
    render(<Page route="/agents?tab=templates&filter=all" username="alice" />);

    expect(screen.getAllByRole("heading", { level: 2 }).map((heading) => heading.textContent)).toEqual([
      "云端模板 · 官方1",
      "云端模板 · 第三方1",
      "云端模板 · 我上传的1",
      "本地模板1",
    ]);
    const local = screen.getByRole("button", { name: /Local worker/ });
    const official = screen.getByRole("button", { name: /Hub worker/ });
    const third = screen.getByRole("button", { name: /Bob worker/ });
    const mine = screen.getByRole("button", { name: /Alice worker/ });
    expect(official.compareDocumentPosition(third) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(third.compareDocumentPosition(mine) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(mine.compareDocumentPosition(local) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("splits cloud templates into official, third-party and my uploads", async () => {
    const remote = (namespace: string): HubTemplate => ({
      id: `${namespace}/worker`,
      name: `${namespace} worker`,
      namespace,
      role: "worker",
      source: { kind: "remote" },
    });
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({ data: [remote("agentichub"), remote("alice"), remote("bob")] }),
    );
    const user = userEvent.setup();
    render(<Page route="/agents?tab=templates&filter=cloud" username="alice" />);
    expect(screen.getByRole("button", { name: /agentichub worker/ })).toBeVisible();
    expect(screen.getByRole("button", { name: /bob worker/ })).toBeVisible();
    expect(screen.getByRole("button", { name: /alice worker/ })).toBeVisible();
    await user.click(screen.getByRole("radio", { name: /^我上传的/ }));
    expect(screen.getByRole("button", { name: /alice worker/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /bob worker/ })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "管理云端模板" })).toHaveAttribute(
      "href",
      "https://qa.opencsg.com/agentichub?view=resources&subview=template",
    );
  });

  it("opens the template detail dialog and reflects it in the URL", async () => {
    const user = userEvent.setup();
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [template] }));
    render(<Page route="/agents?tab=templates" />);
    await user.click(screen.getByRole("button", { name: /Codex worker/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("region", { name: "Template detail" })).toHaveTextContent(
      "builtin.codex-worker",
    );
    expect(screen.getByLabelText("Current URL")).toHaveTextContent("template=builtin.codex-worker");
  });

  it("returns to the local list after closing a saved template loaded from the URL", async () => {
    const user = userEvent.setup();
    const local: HubTemplate = { id: "local.中文助手", name: "中文助手", role: "worker", source: { kind: "local" } };
    const route = "/agents?tab=templates&filter=local&template=local.%E4%B8%AD%E6%96%87%E5%8A%A9%E6%89%8B";
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ isLoading: true }));
    const view = render(<Page route={route} />);
    expect(screen.getByText("正在加载智能体模板…")).toBeInTheDocument();
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [template, local] }));
    view.rerender(<Page route={route} />);
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("region", { name: "Template detail" })).toHaveTextContent(local.id!);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getByRole("radio", { name: /^本地/ })).toBeChecked();
    expect(screen.getByRole("button", { name: /中文助手/ })).toBeVisible();
  });

  it("restores the opened template with browser back and forward", async () => {
    const locals: HubTemplate[] = [
      { id: "local.first", name: "First", role: "worker", source: { kind: "local" } },
      { id: "local.second", name: "Second", role: "worker", source: { kind: "local" } },
    ];
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: locals }));
    render(<Page route="/agents?tab=templates&filter=local" />);
    const user = userEvent.setup();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^First/ }));
    expect(await screen.findByRole("region", { name: "Template detail" })).toHaveTextContent("local.first");
    fireEvent.click(screen.getByText("Back"));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await user.click(screen.getByText("Forward"));
    expect(await screen.findByRole("region", { name: "Template detail" })).toHaveTextContent("local.first");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("shows a skeleton before the first load and keeps templates during a background refresh", () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ isLoading: true, isFetching: true }));
    const view = render(<Page />);
    expect(screen.getByText("正在加载智能体模板…")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Codex worker/ })).not.toBeInTheDocument();

    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [template], isFetching: true }));
    view.rerender(<Page />);
    expect(screen.getByText("正在刷新模板…")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Codex worker/ })).toBeInTheDocument();
    expect(screen.queryByText("正在加载智能体模板…")).not.toBeInTheDocument();
  });

  it("shows refresh progress without an empty state while waiting for templates", () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [], isFetching: true }));
    render(<Page />);
    expect(screen.getByText("正在刷新模板…")).toBeInTheDocument();
    expect(screen.queryByText("还没有这一类的模板")).not.toBeInTheDocument();
  });

  it("closes the drawer when a background refresh removes its remote template", async () => {
    const { useWorkspaceHubTemplatesQuery: useActualQuery } = await vi.importActual<
      typeof import("@/hooks/workspace/workspaceQueries")
    >("@/hooks/workspace/workspaceQueries");
    vi.mocked(useWorkspaceHubTemplatesQuery).mockImplementation(useActualQuery);
    const remote: HubTemplate = {
      ...template,
      id: "agentichub/visit-prep",
      name: "Visit Prep",
      source: { kind: "remote" },
    };
    let catalog = [remote];
    const fetch = vi.spyOn(hubAPI, "fetchHubTemplates").mockImplementation(async (scope) => {
      return scope === "remote" ? catalog : [template];
    });
    const now = Date.now();
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(now);
    try {
      const user = userEvent.setup();
      render(<Page route="/agents?tab=templates" />);
      const card = await screen.findByRole("button", { name: /Visit Prep/ });
      expect(fetch).toHaveBeenCalledWith("remote", false);
      await user.click(card);
      expect(await screen.findByRole("region", { name: "Template detail" })).toHaveTextContent(remote.id!);

      catalog = [];
      nowSpy.mockReturnValue(now + 301_000);
      act(() => window.dispatchEvent(new Event("focus")));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      await waitFor(() => expect(screen.queryByRole("button", { name: /Visit Prep/ })).not.toBeInTheDocument());
      expect(fetch.mock.calls.filter(([scope]) => scope === "remote")).toHaveLength(2);
      expect(screen.queryByRole("region", { name: "Template detail" })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: /Codex worker/ })).toBeVisible();
    } finally {
      nowSpy.mockRestore();
      fetch.mockRestore();
      vi.mocked(useWorkspaceHubTemplatesQuery).mockReset();
    }
  });

  it("refetches on window focus only after the template list is stale", async () => {
    const actual = await vi.importActual<typeof import("@/hooks/workspace/workspaceQueries")>(
      "@/hooks/workspace/workspaceQueries",
    );
    const remote: HubTemplate = {
      ...template,
      id: "agentichub/visit-prep",
      name: "Visit Prep",
      source: { kind: "remote" },
    };
    const fetch = vi.spyOn(hubAPI, "fetchHubTemplates").mockImplementation(async (scope) => {
      return scope === "remote" ? [remote] : [template];
    });
    const { wrapper } = createQueryWrapper();
    const Probe = () => {
      const query = actual.useWorkspaceHubTemplatesQuery({ enabled: true, refreshWhenVisible: true });
      return <output aria-label="template count">{query.data?.length ?? 0}</output>;
    };
    const now = Date.now();
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(now);
    try {
      renderView(<Probe />, { wrapper });
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
      await waitFor(() => expect(screen.getByLabelText("template count")).toHaveTextContent("2"));

      act(() => window.dispatchEvent(new Event("focus")));
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(fetch).toHaveBeenCalledTimes(2);

      nowSpy.mockReturnValue(now + 299_000);
      act(() => window.dispatchEvent(new Event("focus")));
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(fetch).toHaveBeenCalledTimes(2);

      nowSpy.mockReturnValue(now + 301_000);
      act(() => window.dispatchEvent(new Event("focus")));
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(4));
    } finally {
      nowSpy.mockRestore();
      fetch.mockRestore();
    }
  });

  it("refetches on visibility change only after the community read is stale", async () => {
    const actual = await vi.importActual<typeof import("@/hooks/workspace/workspaceQueries")>(
      "@/hooks/workspace/workspaceQueries",
    );
    const remote: HubTemplate = {
      ...template,
      id: "agentichub/visit-prep",
      name: "Visit Prep",
      source: { kind: "remote" },
    };
    const fetch = vi.spyOn(hubAPI, "fetchHubTemplates").mockImplementation(async (scope) => {
      return scope === "remote" ? [remote] : [template];
    });
    const { wrapper } = createQueryWrapper();
    const Probe = () => {
      const query = actual.useWorkspaceHubTemplatesQuery({ enabled: true, refreshWhenVisible: true });
      return <output aria-label="template count">{query.data?.length ?? 0}</output>;
    };
    const now = Date.now();
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(now);
    const visibilitySpy = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    try {
      renderView(<Probe />, { wrapper });
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));

      act(() => document.dispatchEvent(new Event("visibilitychange")));
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(fetch).toHaveBeenCalledTimes(2);

      nowSpy.mockReturnValue(now + 301_000);
      act(() => document.dispatchEvent(new Event("visibilitychange")));
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(4));
    } finally {
      visibilitySpy.mockRestore();
      nowSpy.mockRestore();
      fetch.mockRestore();
    }
  });

  it("reuses the community freshness timestamp after remount", async () => {
    const actual = await vi.importActual<typeof import("@/hooks/workspace/workspaceQueries")>(
      "@/hooks/workspace/workspaceQueries",
    );
    const remote: HubTemplate = {
      ...template,
      id: "agentichub/visit-prep",
      name: "Visit Prep",
      source: { kind: "remote" },
    };
    const fetch = vi.spyOn(hubAPI, "fetchHubTemplates").mockImplementation(async (scope) => {
      return scope === "remote" ? [remote] : [template];
    });
    const { wrapper } = createQueryWrapper();
    const Probe = () => {
      const query = actual.useWorkspaceHubTemplatesQuery({ enabled: true, refreshWhenVisible: true });
      return <output aria-label="template count">{query.data?.length ?? 0}</output>;
    };
    try {
      const first = renderView(<Probe />, { wrapper });
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
      first.unmount();

      renderView(<Probe />, { wrapper });
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(screen.getByLabelText("template count")).toHaveTextContent("2");
    } finally {
      fetch.mockRestore();
    }
  });

  it("keeps the freshness window anchored to the last successful community read", async () => {
    const actual = await vi.importActual<typeof import("@/hooks/workspace/workspaceQueries")>(
      "@/hooks/workspace/workspaceQueries",
    );
    const remote: HubTemplate = {
      ...template,
      id: "agentichub/visit-prep",
      name: "Visit Prep",
      source: { kind: "remote" },
    };
    let remoteAttempts = 0;
    const fetch = vi.spyOn(hubAPI, "fetchHubTemplates").mockImplementation(async (scope) => {
      if (scope !== "remote") return [template];
      remoteAttempts += 1;
      if (remoteAttempts === 2) throw new Error("community unavailable");
      return [remote];
    });
    const { wrapper } = createQueryWrapper();
    const Probe = () => {
      const query = actual.useWorkspaceHubTemplatesQuery({ enabled: true, refreshWhenVisible: true });
      return <output aria-label="template count">{query.data?.length ?? 0}</output>;
    };
    const now = Date.now();
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(now);
    try {
      renderView(<Probe />, { wrapper });
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));

      nowSpy.mockReturnValue(now + 301_000);
      act(() => window.dispatchEvent(new Event("focus")));
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(4));

      // The local source succeeded at +301s but the community read failed, so only
      // the community source is stale; the next focus retries just that source.
      act(() => window.dispatchEvent(new Event("focus")));
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(5));
    } finally {
      nowSpy.mockRestore();
      fetch.mockRestore();
    }
  });

  it("retries after the initial local template request fails", async () => {
    const actual = await vi.importActual<typeof import("@/hooks/workspace/workspaceQueries")>(
      "@/hooks/workspace/workspaceQueries",
    );
    const remote: HubTemplate = {
      ...template,
      id: "agentichub/visit-prep",
      name: "Visit Prep",
      source: { kind: "remote" },
    };
    let localAttempts = 0;
    const fetch = vi.spyOn(hubAPI, "fetchHubTemplates").mockImplementation(async (scope) => {
      if (scope !== "local") return [remote];
      localAttempts += 1;
      if (localAttempts === 1) throw new Error("local templates unavailable");
      return [template];
    });
    const { wrapper } = createQueryWrapper();
    const Probe = () => {
      const query = actual.useWorkspaceHubTemplatesQuery({ enabled: true, refreshWhenVisible: true });
      return <output aria-label="template count">{query.data?.length ?? 0}</output>;
    };
    try {
      renderView(<Probe />, { wrapper });
      // Local and community are independent queries: the local read fails while
      // the community read still succeeds on mount.
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));

      act(() => window.dispatchEvent(new Event("focus")));
      await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3));
      expect(screen.getByLabelText("template count")).toHaveTextContent("2");
    } finally {
      fetch.mockRestore();
    }
  });

  it("reports a community failure without hiding loaded templates and allows retry", async () => {
    const user = userEvent.setup();
    const refetch = vi.fn();
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [template], isError: true, refetch }));
    render(<Page />);
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("社区模板加载失败，已加载的模板仍可使用，请重试。");
    expect(screen.getByRole("button", { name: /Codex worker/ })).toBeInTheDocument();
    await user.click(within(alert).getByRole("button", { name: "重试" }));
    expect(refetch).toHaveBeenCalledOnce();
  });

  it("explains a failed initial load and offers a retry", async () => {
    const state = queryState({ isError: true });
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(state);
    render(<Page />);
    expect(screen.getByRole("heading", { name: "模板加载失败" })).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: "重试" }));
    expect(state.refetch).toHaveBeenCalledOnce();
  });

  it("distinguishes an empty category from an empty search", async () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [] }));
    render(<Page />);
    expect(screen.getByRole("heading", { name: "还没有这一类的模板" })).toBeInTheDocument();
    const user = userEvent.setup();
    await user.click(screen.getByRole("radio", { name: /^我上传的/ }));
    expect(screen.getByRole("heading", { name: "还没有这一类的模板" })).toBeInTheDocument();
    await user.type(screen.getByRole("textbox", { name: "搜索模板名称、用途或标签" }), "missing");
    expect(
      screen.getByRole("heading", { name: createTranslator("zh")("workspaceSearchNoResults") }),
    ).toBeInTheDocument();
  });

  it("shows the agent and team guide before an item is selected", () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState());
    render(<Page route="/agents" />);
    expect(screen.getByRole("heading", { name: "选一个智能体或团队" })).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(3);
    expect(screen.getByRole("button", { name: "新建智能体" })).toBeInTheDocument();
    expect(screen.getByText("点左侧任意一行，右边就是它的管理页")).toBeInTheDocument();
  });
});

describe("template market cloud sign-in", () => {
  const route = "/agents?tab=templates";
  beforeEach(() => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({
        data: [
          template,
          { id: "local.worker", name: "Local worker", role: "worker", source: { kind: "local" } },
          { id: "alice/worker", name: "Cloud worker", namespace: "alice", source: { kind: "remote" } },
        ],
      }),
    );
  });

  it("shows the sign-in prompt below the usable local templates", () => {
    render(<Page route={route} />);
    const local = screen.getByRole("button", { name: /Local worker/ });
    const prompt = screen.getByRole("region", { name: "登录后查看云端模板" });
    expect(local.compareDocumentPosition(prompt) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(prompt).getByText("你在 AgenticHub 上的模板，登录后才能列出来。")).toBeVisible();
    expect(within(prompt).getByRole("button", { name: "去登录" })).toBeEnabled();
  });

  it.each([false, true])("uses the existing authentication guard (authorized=%s)", async (authorized) => {
    const onRequireOpenCSGAuthentication = vi.fn(() => authorized);
    const onLogin = vi.fn();
    render(<Page route={route} onRequireOpenCSGAuthentication={onRequireOpenCSGAuthentication} onLogin={onLogin} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "去登录" }));
    expect(onRequireOpenCSGAuthentication).toHaveBeenCalledOnce();
    expect(onLogin).toHaveBeenCalledTimes(authorized ? 1 : 0);
  });

  it.each(["authBusy", "authPending"] as const)("disables sign-in while %s", (flag) => {
    render(<Page route={route} {...{ [flag]: true }} />);
    expect(screen.getByRole("button", { name: "去登录" })).toBeDisabled();
  });

  it("localizes the prompt and supports keyboard sign-in", async () => {
    const onLogin = vi.fn();
    render(<Page route={route} locale="en" onLogin={onLogin} />);
    const prompt = screen.getByRole("region", { name: "Sign in to see cloud templates" });
    within(prompt).getByRole("button", { name: "Sign in" }).focus();
    await userEvent.setup().keyboard("{Enter}");
    expect(onLogin).toHaveBeenCalledOnce();
  });

  it("hides the prompt after login and restores it after logout or session expiry", () => {
    const view = render(<Page route={route} />);
    view.rerender(<Page route={route} username="alice" />);
    expect(screen.queryByRole("button", { name: "去登录" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Cloud worker/ })).toBeVisible();
    view.rerender(<Page route={route} username="alice" authExpired />);
    expect(screen.getByRole("button", { name: "去登录" })).toBeVisible();
    view.rerender(<Page route={route} />);
    expect(screen.getByRole("button", { name: "去登录" })).toBeVisible();
  });

  it("shows the empty state instead of a cloud section when logged in with no remote templates", () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({ data: [{ id: "local.worker", name: "Local worker", role: "worker", source: { kind: "local" } }] }),
    );

    render(<Page route={`${route}&filter=third`} username="alice" />);
    expect(screen.getByRole("heading", { name: "还没有这一类的模板" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "去登录" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "管理云端模板" })).toBeVisible();
  });

  it.each([{ isLoading: true }, { isFetching: true }, { isError: true }])(
    "keeps sign-in available while templates are unavailable: %j",
    (state) => {
      vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState(state));
      render(<Page route={route} />);
      expect(screen.getByRole("button", { name: "去登录" })).toBeEnabled();
    },
  );

  it.each(["/agents", "/agents?tab=plaza"])("keeps this prompt scoped to the templates tab: %s", (route) => {
    render(<Page route={route} />);
    expect(screen.queryByRole("region", { name: "登录后查看云端模板" })).not.toBeInTheDocument();
  });

  it("hides this prompt on the local-only filter", () => {
    render(<Page route={`${route}&filter=local`} />);
    expect(screen.queryByRole("region", { name: "登录后查看云端模板" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Local worker/ })).toBeVisible();
  });
});

describe("agent overview list summaries", () => {
  beforeEach(() => vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState()));

  const agents: AgentLike[] = [
    { id: "online", name: "在线助手", status: "running" },
    { id: "offline", name: "离线助手", status: "stopped" },
    {
      id: "degraded",
      name: "网关异常助手",
      runtime: { state: "running", availability: { state: "degraded" } },
    },
  ];
  const teams: WorkspaceTeam[] = ["active", "paused", "archived"].map((status) => ({
    id: status,
    title: `${status} team`,
    lead_agent_id: "online",
    member_agent_ids: ["u-online", "offline", "offline"],
    status,
    created_at: "",
    updated_at: "",
  }));

  it("shows a Manager badge beside the manager's name and keeps the general role subtitle", () => {
    render(
      <Page
        route="/agents"
        agents={[
          { id: "agent-manager", name: "manager", display_name: "测试经理", role: "manager" },
          { id: "worker", name: "助手", role: "worker" },
        ]}
      />,
    );
    const row = within(screen.getByRole("button", { name: /测试经理.*Manager/ }));
    expect(row.getByText("Manager")).toHaveAttribute("data-tone", "primary");
    expect(row.getByText("通用")).toBeVisible();
    expect(within(screen.getByRole("button", { name: /助手/ })).queryByText("Manager")).not.toBeInTheDocument();
  });

  it("counts agents and teams without changing category totals when searching", async () => {
    render(<Page route="/agents" agents={agents} teams={teams} />);
    expect(screen.getByRole("button", { name: "全部 6" })).toHaveAttribute("aria-pressed", "true");
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "智能体 3" }));
    expect(screen.getByRole("button", { name: /在线助手/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /active team/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole("textbox"), "active");
    await user.click(screen.getByRole("button", { name: "团队 3" }));
    expect(screen.getByRole("button", { name: /active team/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /paused team/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "全部 6" })).toBeVisible();
  });

  it("shows availability rather than treating a running but degraded runtime as online", () => {
    const view = render(<Page route="/agents" agents={agents} />);
    expect(within(screen.getByRole("button", { name: /在线助手/ })).getByRole("img", { name: "在线" })).toHaveAttribute(
      "data-available",
      "true",
    );
    for (const name of ["离线助手", "网关异常助手"]) {
      expect(
        within(screen.getByRole("button", { name: new RegExp(name) })).getByRole("img", { name: "离线" }),
      ).toHaveAttribute("data-available", "false");
    }
    view.rerender(<Page route="/agents" agents={[{ ...agents[1], status: "running" }]} />);
    expect(within(screen.getByRole("button", { name: /离线助手/ })).getByRole("img", { name: "在线" })).toHaveAttribute(
      "data-available",
      "true",
    );
  });

  it("labels teams and summarizes their deduplicated membership and persisted status", () => {
    render(<Page route="/agents" agents={agents} teams={teams} />);
    for (const [index, status] of ["活跃", "已暂停", "已归档"].entries()) {
      const row = within(screen.getByRole("button", { name: new RegExp(teams[index].title) }));
      expect(row.getByText("团队")).toBeVisible();
      expect(row.getByText(`2 个成员 · ${status}`)).toBeVisible();
    }
  });

  it("counts visible templates by source category, excluding hidden builtins", async () => {
    const remote = (namespace: string): HubTemplate => ({
      id: `${namespace}/worker`,
      name: `${namespace} worker`,
      namespace,
      source: { kind: "remote" },
    });
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(
      queryState({
        data: [
          template,
          { id: "builtin.manager", name: "Manager template", role: "manager", source: { kind: "builtin" } },
          remote("agentichub"),
          remote("alice"),
          remote("bob"),
          { id: "local.worker", name: "Local worker", role: "worker", source: { kind: "local" } },
        ],
      }),
    );
    render(<Page route="/agents?tab=templates&filter=all" username="alice" />);

    expect(screen.getByRole("tab", { name: "智能体模板 5" })).toBeVisible();

    for (const [label, count] of [
      ["全部", 5],
      ["本地", 2],
      ["官方", 1],
      ["第三方", 1],
      ["我上传的", 1],
    ] as const) {
      expect(screen.getByRole("radio", { name: new RegExp(`^${label} ${count}$`) })).toBeVisible();
    }
    expect(screen.queryByRole("button", { name: /Manager template/ })).not.toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("radio", { name: /^我上传的/ }));
    expect(screen.getByRole("button", { name: /alice worker/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /bob worker|agentichub worker|Codex worker/ })).not.toBeInTheDocument();
  });

  it("does not claim zero templates while the initial request is pending", () => {
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ isLoading: true }));
    const view = render(<Page />);
    expect(screen.getByRole("tab", { name: "智能体模板" })).toBeVisible();
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState({ data: [] }));
    view.rerender(<Page />);
    expect(screen.getByRole("tab", { name: "智能体模板 0" })).toBeVisible();
    expect(screen.getByRole("radio", { name: /^全部 0$/ })).toBeVisible();
  });
});

describe("cloud agent plaza", () => {
  beforeEach(() => {
    vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
    localStorage.removeItem(CLOUD_AGENTS_STORAGE_KEY);
    vi.mocked(useWorkspaceHubTemplatesQuery).mockReturnValue(queryState());
  });
  afterEach(() => localStorage.removeItem(CLOUD_AGENTS_STORAGE_KEY));

  it("reserves a single line for the cloud badge beside a long agent name", async () => {
    const agent = { ...cloudAgentFixture[0], name: "agentichub/OpencsgSuperLongCloudAgentIdentifier" };
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([agent]));
    render(<Page route="/agents" />);

    const row = await screen.findByRole("button", { name: /agentichub\// });
    expect(within(row).getByText("云端")).toHaveClass("shrink-0", "whitespace-nowrap");
  });

  it("keeps cloud profile sections in the URL and restores them with browser history", async () => {
    const cloud = { ...cloudAgentFixture[0], cloudReadAvailable: true, type: "csgclaw", publisher: "Agentichub" };
    vi.mocked(fetchRelayCatalog).mockResolvedValue([cloud]);
    vi.mocked(fetchCloudProfile).mockResolvedValue({
      id: "worker",
      name: "Worker",
      description: "",
      runtime: "codex",
      model: "model",
      instructions: "Runtime instructions",
    });
    vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
      items: [],
      total: 0,
      list_revision: "1",
      has_more: false,
    });
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([cloud]));
    render(<Page route={`/agents?cloud=${cloud.id}`} />);
    await screen.findByRole("region", { name: "运行环境" });
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "指令" }));
    expect(await screen.findByRole("textbox", { name: "指令" })).toHaveValue("Runtime instructions");
    expect(screen.getByLabelText("Current URL")).toHaveTextContent(`cloud=${cloud.id}&tab=instructions`);
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(await screen.findByRole("region", { name: "运行环境" })).toBeVisible();
    expect(screen.getByRole("button", { name: "档案" })).toHaveAttribute("aria-current", "location");
    await user.click(screen.getByRole("button", { name: "Forward" }));
    expect(await screen.findByRole("textbox", { name: "指令" })).toHaveValue("Runtime instructions");
    await user.click(screen.getByRole("button", { name: "连接器" }));
    expect(screen.getByLabelText("Current URL")).toHaveTextContent(`cloud=${cloud.id}&tab=connectors`);
    expect(screen.getByRole("button", { name: "连接器" })).toHaveAttribute("aria-current", "location");
    expect(await screen.findByText("这个智能体还没有启用任何连接器。")).toBeVisible();
  });

  it("refreshes the displayed agent's availability while the plaza stays open", async () => {
    vi.useFakeTimers();
    const agent = cloudAgentFixture[0];
    let status: "online" | "offline" = "online";
    vi.mocked(fetchRelayCatalog).mockImplementation(async (_signal, _target, ids) =>
      ids?.length ? [{ ...agent, status }] : [{ ...agent, status: "offline" }],
    );
    const view = render(<Page route="/agents?tab=plaza" username="alice" />);
    try {
      await act(() => vi.advanceTimersByTimeAsync(100));
      await act(() => vi.advanceTimersByTimeAsync(100));
      expect(screen.getByText("在线")).toBeVisible();

      status = "offline";
      await act(() => vi.advanceTimersByTimeAsync(30_000));
      expect(screen.getByText("离线")).toBeVisible();

      status = "online";
      await act(() => vi.advanceTimersByTimeAsync(30_000));
      expect(screen.getByText("在线")).toBeVisible();
    } finally {
      view.unmount();
      vi.useRealTimers();
    }
  });

  it("filters one list by source and publisher without clearing the search", async () => {
    const user = userEvent.setup();
    const agent = { ...cloudAgentFixture[0], name: "合同助理", ownedByCurrentUser: true };
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    vi.mocked(listScionAgents).mockResolvedValueOnce({
      owner: "alice",
      agents: [
        {
          agent_id: "remote-dev",
          canonical_name: "team/dev",
          display_name: "合同审查",
          created_by: "bob",
          namespace: "team",
          description: "",
          favorite: false,
          capacity: { online_workers: 1, schedulable_slots: 2 },
          intake: { state: "accepting" },
          repo_scope_policy: { mode: "selected_repos", repos: [{ repo: "team/demo" }] },
          version_detail: {},
        },
      ],
    });
    render(<Page route="/agents?tab=plaza" username="alice" />);
    const remote = await screen.findByRole("heading", { name: "合同审查" });
    expect(remote.closest("article")?.parentElement).toBe(
      screen.getByRole("heading", { name: agent.name }).closest("article")?.parentElement,
    );
    expect(screen.getByRole("tab", { name: "智能体广场 2" })).toBeVisible();
    expect(screen.getByText("槽位 × 2")).toBeVisible();
    expect(screen.getByText("暂无简介")).toBeVisible();
    const search = screen.getByRole("textbox", { name: "搜索智能体名称、用途或发布者" });
    await user.type(search, "合同");
    const source = screen.getByRole("combobox", { name: "来源" });
    await user.click(source);
    await user.click(screen.getByRole("option", { name: "CSGScion" }));
    expect(screen.getByRole("radio", { name: "全部 1" })).toBeChecked();
    expect(screen.queryByRole("heading", { name: agent.name })).not.toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: "他人发布 1" }));
    await user.click(screen.getByRole("button", { name: "合同审查" }));
    expect(await screen.findByRole("dialog", { name: "Scion 智能体档案" })).toBeVisible();
    await user.keyboard("{Escape}");
    await user.click(source);
    await user.click(screen.getByRole("option", { name: "AgenticHub" }));
    expect(screen.getByRole("radio", { name: "他人发布 0" })).toBeChecked();
    expect(screen.queryAllByRole("article")).toHaveLength(0);
    await user.click(screen.getByRole("radio", { name: "我发布的 1" }));
    expect(screen.getByRole("heading", { name: agent.name })).toBeVisible();
    expect(search).toHaveValue("合同");
  });

  it("shows the added badge only for Scion agents in My agents", async () => {
    const agent = {
      agent_id: "remote-dev",
      canonical_name: "team/dev",
      display_name: "Developer",
      created_by: "bob",
      namespace: "team",
      description: "",
      favorite: true,
      capacity: { online_workers: 1, schedulable_slots: 2 },
      intake: { state: "accepting" },
      repo_scope_policy: { mode: "namespace_all" },
      version_detail: {},
    };
    vi.mocked(listScionAgents).mockResolvedValue({
      owner: "alice",
      agents: [agent, { ...agent, agent_id: "remote-qa", display_name: "QA", favorite: false }],
    });
    render(<Page route="/agents?tab=plaza" username="alice" />);
    const added = within((await screen.findByRole("heading", { name: "Developer" })).closest("article")!);
    const available = within(screen.getByRole("heading", { name: "QA" }).closest("article")!);
    expect(added.getByText("已添加")).toBeVisible();
    expect(added.getByText("槽位 × 2")).toBeVisible();
    expect(added.getByRole("button", { name: "查看智能体" })).toBeEnabled();
    expect(available.queryByText("已添加")).not.toBeInTheDocument();
    expect(available.getByRole("button", { name: "添加" })).toBeEnabled();
  });

  it("keeps the community order and labels only recommended agents", async () => {
    const base = cloudAgentFixture[0];
    vi.mocked(fetchRelayCatalog).mockResolvedValue([
      { ...base, id: "z-first", name: "Zulu", recommended: false },
      { ...base, id: "a-second", name: "Alpha", recommended: true },
    ]);
    render(<Page route="/agents?tab=plaza" username="alice" />);
    const first = await screen.findByRole("heading", { name: "Zulu" });
    const second = screen.getByRole("heading", { name: /Alpha.*推荐/ });
    expect(first.compareDocumentPosition(second)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(screen.getAllByText("推荐")).toHaveLength(1);
  });

  it.each(["card", "action"] as const)(
    "opens the plaza drawer from the %s and restores focus without clearing search",
    async (trigger) => {
      const user = userEvent.setup();
      const agent = { ...cloudAgentFixture[0], visibility: "private" as const, ownedByCurrentUser: false };
      vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
      render(<Page route="/agents?tab=plaza" username="alice" />);

      const search = await screen.findByRole("textbox", { name: "搜索智能体名称、用途或发布者" });
      await user.type(search, "合同");
      await user.click(screen.getByRole("radio", { name: "他人发布 1" }));
      const section = screen.getByRole("article");
      expect(within(section).getByText("私有")).toBeVisible();

      const card = within(section).getByRole("button", { name: agent.name });
      const opener = trigger === "card" ? card : within(section).getByRole("button", { name: "查看档案" });
      if (trigger === "card") {
        opener.focus();
        await user.keyboard("{Enter}");
      } else {
        await user.click(opener);
      }
      const dialog = await screen.findByRole("dialog", { name: "档案" });
      expect(within(dialog).getByRole("heading", { name: agent.name })).toBeVisible();
      expect(within(dialog).getByText("AgenticHub")).toBeVisible();
      expect(within(dialog).queryByRole("button", { name: createTranslator("zh")("agentStartTask") })).toBeNull();
      await user.keyboard("{Escape}");
      await waitFor(() => expect(opener).toHaveFocus());
      expect(search).toHaveValue("合同");
      expect(screen.getByRole("radio", { name: "他人发布 1" })).toBeChecked();
      expect(screen.queryByText("已添加")).not.toBeInTheDocument();

      await user.click(within(section).getByRole("button", { name: "添加" }));
      expect(within(section).getByText("已添加")).toBeVisible();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      await user.click(card);
      const addedDialog = await screen.findByRole("dialog", { name: "档案" });
      await user.click(within(addedDialog).getByRole("button", { name: "关闭" }));
      await user.click(within(section).getByRole("button", { name: "查看智能体" }));
      expect(screen.getByLabelText("Current URL")).toHaveTextContent(`cloud=${agent.id}`);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    },
  );

  it("includes the complete cloud description in the profile body", async () => {
    const description = "第一段：" + "完整的云端智能体说明。".repeat(15) + "\n第二段：保留换行和结尾。";
    const agent = { ...cloudAgentFixture[0], description };
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([agent]));
    render(<Page route={`/agents?cloud=${agent.id}`} />);
    const body = await screen.findByRole("region", { name: "说明" });
    expect(body.querySelector("p")?.textContent).toBe(description);
    expect(within(body).getByRole("heading", { name: "说明" })).toBeVisible();
    expect(body.closest(".agent-profile-scroll-region")).toBeInTheDocument();
  });

  it("switches from empty My scope back to all agents and adds one without leaving the plaza", async () => {
    const user = userEvent.setup();
    render(<Page route="/agents?tab=plaza" username="alice" />);
    await user.click(await screen.findByRole("radio", { name: /^我发布的/ }));
    await user.click(screen.getByRole("button", { name: "浏览全部智能体" }));
    expect(screen.getByRole("radio", { name: /^全部/ })).toBeChecked();
    expect(screen.getByLabelText("Current URL")).toHaveTextContent("/agents?tab=plaza");
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "添加" }));
    expect(screen.getByRole("heading", { name: cloudAgentFixture[0].name })).toBeVisible();
    expect(screen.getByText("已添加")).toBeVisible();
    await user.click(screen.getByRole("radio", { name: /^我发布的/ }));
    expect(screen.queryByRole("heading", { name: cloudAgentFixture[0].name })).not.toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem(CLOUD_AGENTS_STORAGE_KEY)!)).toEqual(cloudAgentFixture);
  });

  it.each(["loading", "failed", "ready"])(
    "offers authorization instead of the %s catalog when signed out",
    async (state) => {
      if (state === "loading") vi.mocked(fetchRelayCatalog).mockReturnValue(new Promise(() => {}));
      if (state === "failed") vi.mocked(fetchRelayCatalog).mockRejectedValue(new Error("Sign in required"));
      const onRequireOpenCSGAuthentication = vi.fn(() => false);
      render(<Page route="/agents?tab=plaza" onRequireOpenCSGAuthentication={onRequireOpenCSGAuthentication} />);
      await act(async () => {});

      expect(screen.getByRole("heading", { name: "智能体广场", level: 1 })).toBeVisible();
      expect(screen.getByText("看中的，招呼一声就来")).toBeVisible();
      const description = screen.getByText(createTranslator("zh")("agentPlazaDescription"));
      expect(description).toBeVisible();
      expect(description.compareDocumentPosition(screen.getByRole("button", { name: "授权登录" }))).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      );
      expect(screen.getByText("智能体广场是云端资源，登录账号后才能浏览和添加。")).toBeVisible();
      expect(screen.queryByText("正在加载已发布智能体…")).not.toBeInTheDocument();
      expect(screen.queryByText("无法加载智能体广场")).not.toBeInTheDocument();
      expect(screen.queryByRole("textbox", { name: "搜索智能体名称、用途或发布者" })).not.toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "合同条款审阅" })).not.toBeInTheDocument();
      await userEvent.setup().click(screen.getByRole("button", { name: "授权登录" }));
      expect(onRequireOpenCSGAuthentication).toHaveBeenCalledOnce();
    },
  );

  it("localizes the sign-in prompt and supports keyboard authorization", async () => {
    const onRequireOpenCSGAuthentication = vi.fn(() => false);
    render(
      <Page route="/agents?tab=plaza" locale="en" onRequireOpenCSGAuthentication={onRequireOpenCSGAuthentication} />,
    );
    expect(screen.getByText("The agent plaza lives in the cloud. Sign in to browse and add agents.")).toBeVisible();
    expect(screen.getByRole("heading", { name: "Agent Plaza", level: 1 })).toBeVisible();
    expect(screen.getByText(createTranslator("en")("agentPlazaDescription"))).toBeVisible();
    screen.getByRole("button", { name: "Authorize & sign in" }).focus();
    await userEvent.setup().keyboard("{Enter}");
    expect(onRequireOpenCSGAuthentication).toHaveBeenCalledOnce();
  });

  it("requires authorization again when the session has expired", () => {
    render(<Page route="/agents?tab=plaza" username="alice" authExpired />);
    expect(screen.getByRole("button", { name: "授权登录" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "添加" })).not.toBeInTheDocument();
  });

  it("preserves the introduction and allows reauthorization when the catalog rejects the current login", async () => {
    vi.mocked(fetchRelayCatalog).mockRejectedValue({ code: "relay_login_required" });
    const onLogin = vi.fn();
    const onRequireOpenCSGAuthentication = vi.fn(() => true);
    render(
      <Page
        route="/agents?tab=plaza"
        username="alice"
        onLogin={onLogin}
        onRequireOpenCSGAuthentication={onRequireOpenCSGAuthentication}
      />,
    );
    const button = await screen.findByRole("button", { name: "授权登录" });
    expect(screen.getByRole("heading", { name: "智能体广场", level: 1 })).toBeVisible();
    expect(screen.queryByText("无法加载智能体广场")).not.toBeInTheDocument();
    await userEvent.setup().click(button);
    expect(onRequireOpenCSGAuthentication).toHaveBeenCalledOnce();
    expect(onLogin).toHaveBeenCalledOnce();
  });

  it.each(["authBusy", "authPending"] as const)("disables authorization while %s", (flag) => {
    render(<Page route="/agents?tab=plaza" {...{ [flag]: true }} />);
    expect(screen.getByRole("button", { name: "授权登录" })).toBeDisabled();
  });

  it("replaces the sign-in prompt with the catalog after login and restores it after logout", async () => {
    const view = render(<Page route="/agents?tab=plaza" />);
    expect(screen.getByRole("button", { name: "授权登录" })).toBeVisible();
    const description = createTranslator("zh")("agentPlazaDescription");
    expect(screen.getByText(description)).toBeVisible();
    view.rerender(<Page route="/agents?tab=plaza" username="alice" />);
    expect(await screen.findByRole("button", { name: "添加" })).toBeVisible();
    expect(screen.getByText(description)).toBeVisible();
    expect(screen.queryByRole("button", { name: "授权登录" })).not.toBeInTheDocument();
    view.rerender(<Page route="/agents?tab=plaza" />);
    expect(screen.getByText(description)).toBeVisible();
    expect(screen.getByRole("button", { name: "授权登录" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "添加" })).not.toBeInTheDocument();
  });

  it("adds a cloud agent, opens its separate detail and removes it from My agents", async () => {
    const user = userEvent.setup();
    render(<Page route="/agents?tab=plaza" username="alice" />);
    expect(await screen.findByRole("heading", { name: "智能体广场" })).toBeVisible();
    expect(screen.getByRole("heading", { name: "合同条款审阅" })).toBeVisible();
    expect(screen.getByText("在线")).toBeVisible();
    expect(screen.queryByText("忙碌中")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "添加" }));
    expect(await screen.findByText("已添加")).toBeVisible();
    expect(screen.queryByRole("button", { name: "添加" })).not.toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem(CLOUD_AGENTS_STORAGE_KEY)!)).toEqual(cloudAgentFixture);
    await user.click(screen.getByRole("button", { name: "查看智能体" }));
    expect(screen.getByLabelText("Current URL")).toHaveTextContent("/agents?cloud=agt_demo_contract_reviewer");
    expect(screen.getByRole("heading", { name: "合同条款审阅" })).toBeVisible();
    expect(screen.getByRole("heading", { name: "档案" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "开始聊天" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "全部 1" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: /合同条款审阅\s*在线\s*云端/ })).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("tab", { name: "我的智能体 1" })).toHaveAttribute("aria-selected", "true");
    await user.click(screen.getByRole("button", { name: "更多" }));
    await user.click(screen.getByRole("menuitem", { name: "从我的智能体移除" }));
    expect(screen.getByRole("button", { name: "云端 0" })).toBeVisible();
    expect(JSON.parse(localStorage.getItem(CLOUD_AGENTS_STORAGE_KEY)!)).toEqual([]);
  });

  it("opens the existing template detail for an AgenticHub instance without leaving its profile", async () => {
    const agent = { ...cloudAgentFixture[0], publisher: "Agentichub", modelID: "instance-model" };
    const source: HubTemplate = { id: "alice/worker", name: "Worker", source: { kind: "remote" } };
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([agent]));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    vi.mocked(fetchCloudAgentTemplate).mockResolvedValue({ repo_path: "alice/worker" });
    vi.mocked(useWorkspaceHubTemplateQuery).mockReturnValue({ data: source } as UseQueryResult<HubTemplate>);
    render(<Page route={`/agents?cloud=${agent.id}`} />);
    expect(await screen.findByLabelText("Template detail")).toHaveTextContent("alice/worker");
    expect(screen.getByLabelText("Template detail")).toHaveTextContent("instance-model");
    await userEvent.setup().click(screen.getByRole("button", { name: "更多" }));
    expect(await screen.findByRole("menuitem", { name: "从我的智能体移除" })).toBeVisible();
    expect(screen.getByLabelText("Current URL")).toHaveTextContent(`/agents?cloud=${agent.id}`);
  });

  it("keeps cloud agent metadata visible when its source template fails and allows retry", async () => {
    const agent = {
      ...cloudAgentFixture[0],
      publisher: "Agentichub",
      creatorName: "Template creator",
      modelID: "instance-model",
      templateRepoPath: "alice/worker",
    };
    const refetch = vi.fn();
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([agent]));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    vi.mocked(useWorkspaceHubTemplateQuery).mockReturnValue(queryState<HubTemplate>({ isError: true, refetch }));
    const user = userEvent.setup();

    render(<Page route={`/agents?cloud=${agent.id}`} />);

    expect(await screen.findByText("暂时无法加载来源模板。")).toBeVisible();
    expect(screen.getByText("Template creator")).toBeVisible();
    expect(screen.getByText("Agentichub")).toBeVisible();
    expect(screen.getByText("instance-model")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "重试" }));
    expect(refetch).toHaveBeenCalledOnce();
  });

  it("opens the shared new-task page for the selected cloud agent", async () => {
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
    const user = userEvent.setup();
    render(<Page route="/agents?cloud=agt_demo_contract_reviewer" />);

    await user.click(await screen.findByRole("button", { name: "新建任务" }));

    expect(screen.getByLabelText("Current URL")).toHaveTextContent("/new?cloud=agt_demo_contract_reviewer");
  });

  it("restores added agents after remount and supports searching the plaza", async () => {
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
    const user = userEvent.setup();
    const view = render(<Page route="/agents?cloud=agt_demo_contract_reviewer" />);
    expect(await screen.findByRole("button", { name: /合同条款审阅\s*在线\s*云端/ })).toBeVisible();
    view.unmount();
    render(<Page route="/agents?tab=plaza" username="alice" />);
    expect(await screen.findByText("已添加")).toBeVisible();
    await user.type(screen.getByRole("textbox", { name: "搜索智能体名称、用途或发布者" }), "not found");
    expect(screen.queryByRole("heading", { name: "合同条款审阅" })).not.toBeInTheDocument();
    await user.clear(screen.getByRole("textbox", { name: "搜索智能体名称、用途或发布者" }));
    expect(screen.getByRole("heading", { name: "合同条款审阅" })).toBeVisible();
    expect(screen.getByRole("button", { name: "查看智能体" })).toBeVisible();
  });

  it("does not resurrect an unpublished agent from saved metadata", async () => {
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([]);
    render(<Page route="/agents?cloud=agt_demo_contract_reviewer" />);
    expect(await screen.findByText("这个云端智能体尚未添加")).toBeVisible();
    expect(screen.queryByRole("button", { name: /合同条款审阅/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "更多" })).not.toBeInTheDocument();
  });

  it("refreshes after publication and exposes recoverable directory errors", async () => {
    vi.mocked(fetchRelayCatalog).mockRejectedValue(new Error("Unavailable"));
    const user = userEvent.setup();
    render(<Page route="/agents?tab=plaza" username="alice" />);
    expect(await screen.findByText("无法加载智能体广场")).toBeVisible();
    vi.mocked(fetchRelayCatalog).mockResolvedValue([]);
    await user.click(screen.getByRole("button", { name: "重试" }));
    expect(await screen.findByRole("heading", { name: "智能体广场" })).toBeVisible();
    vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
    await act(async () => {
      window.dispatchEvent(new Event(RELAY_PUBLICATIONS_CHANGED_EVENT));
    });
    expect(await screen.findByRole("heading", { name: "合同条款审阅" })).toBeVisible();
  });

  it("shows an empty My scope before adding and keeps local agents separate", async () => {
    const user = userEvent.setup();
    render(<Page route="/agents?tab=plaza" username="alice" agents={[{ id: "agent-local", name: "Local worker" }]} />);
    await user.click(await screen.findByRole("radio", { name: /^我发布的/ }));
    expect(screen.getByText("当前来源下暂无你发布的智能体。")).toBeVisible();
    await user.click(screen.getByRole("tab", { name: "我的智能体 1" }));
    expect(screen.getByRole("button", { name: /Local worker/ })).toBeVisible();
    expect(screen.getByRole("button", { name: "云端 0" })).toBeVisible();
  });
});
