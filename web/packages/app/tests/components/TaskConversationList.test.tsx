import { emptyConversationFilters } from "@/models/conversationAgentFilter";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { TaskConversationList } from "@/components/business/TaskConversationList";
import { deleteRoomRequest } from "@/api/im";
import { fetchTaskConversationFilters, fetchTaskConversations } from "@/api/taskConversations";
import { fetchRelayCatalog, type RelayCatalogTarget } from "@/api/relay";
import { CLOUD_AGENT_AVATARS } from "@/shared/avatar";
import { cloudAgentFixture } from "../helpers/cloudAgentFixture";
import { useArchiveConfirmation } from "@/hooks/workspace/useArchiveConfirmation";
import { useTaskEntry, type TaskEntryController } from "@/hooks/workspace/useTaskEntry";
import { createQueryWrapper } from "../helpers/queryClient";
import { cloudAgentCatalogKey } from "@/hooks/workspace/useCloudAgentCatalog";
import type { CloudAgent } from "@/models/cloudAgents";
import { createTranslator } from "@/shared/i18n";

vi.mock("@/api/im", () => ({ deleteRoomRequest: vi.fn() }));
vi.mock("@/api/taskConversations", () => ({ fetchTaskConversations: vi.fn(), fetchTaskConversationFilters: vi.fn() }));
vi.mock("@/api/relay", () => ({ fetchRelayCatalog: vi.fn() }));
const room = { id: "r1", title: "Review", members: ["user-admin", "manager"], is_direct: true, messages: [] };

it("distinguishes the two collaboration modes in the compact task list", async () => {
  vi.mocked(fetchTaskConversations).mockResolvedValue({
    rooms: [
      room,
      { ...room, id: "r2", title: "Research", is_direct: false, type: "autonomous" },
      { ...room, id: "r3", title: "Review brief", is_direct: false, type: "on_demand" },
      { ...room, id: "r4", title: "Discussion", is_direct: false },
    ],
    total: 4,
    has_more: false,
  });
  render(
    <TaskConversationList
      compact
      entry={{ isWorking: () => false, busyID: "" } as unknown as TaskEntryController}
      currentUserID="user-admin"
      usersById={new Map()}
      t={createTranslator("en")}
      onSelect={vi.fn()}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  expect((await screen.findByText("Roundtable")).closest("button")).toHaveTextContent("Research");
  expect(screen.getByText("Moderated").closest("button")).toHaveTextContent("Review brief");
  expect(screen.getByRole("button", { name: "Review" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Discussion" })).toBeVisible();
});

it.each(["zh", "en"] as const)("shows CSGScion in the sidebar and archive (%s)", async (locale) => {
  vi.mocked(fetchTaskConversations).mockResolvedValue({
    rooms: [{ ...room, scion_repository: "acme/demo" }],
    total: 1,
    has_more: false,
  });
  const props = {
    entry: { isWorking: () => false, busyID: "" } as unknown as TaskEntryController,
    currentUserID: "user-admin",
    usersById: new Map(),
    t: createTranslator(locale),
    onSelect: vi.fn(),
  };
  const { rerender } = render(<TaskConversationList {...props} compact />, { wrapper: createQueryWrapper().wrapper });
  expect(await screen.findByText("CSGScion")).toBeVisible();
  rerender(<TaskConversationList {...props} archived />);
  expect(await screen.findByText("CSGScion")).toBeVisible();
});

describe("TaskConversationList cloud avatars", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(fetchRelayCatalog).mockReset().mockResolvedValue([]);
  });

  function renderCloudTask(
    archived = false,
    avatar = "1",
    catalog: readonly CloudAgent[] = [],
    target?: RelayCatalogTarget,
  ) {
    const reference = cloudAgentFixture[0];
    vi.mocked(fetchTaskConversations).mockResolvedValue({
      rooms: [
        {
          ...room,
          title: "Cloud task",
          members: ["user-admin", "cloud-user"],
          cloud_agent: { agent_id: reference.id, connection_id: reference.connectionID, user_id: "cloud-user" },
        },
      ],
      total: 1,
      has_more: false,
    });
    const queries = createQueryWrapper();
    if (catalog.length) queries.client.setQueryData(cloudAgentCatalogKey(undefined, target), catalog);
    render(
      <TaskConversationList
        compact={!archived}
        archived={archived}
        entry={{ isWorking: () => false, busyID: "" } as unknown as TaskEntryController}
        currentUserID="user-admin"
        usersById={new Map([["cloud-user", { id: "cloud-user", name: "123", avatar, role: "cloud" }]])}
        t={(key) => key}
        onSelect={vi.fn()}
      />,
      { wrapper: queries.wrapper },
    );
    return queries;
  }

  it.each([
    ["openclaw", "openclaw", false],
    ["langflow", "langflow", false],
    ["csgclaw", "csgclaw", false],
    ["code", "code", false],
    ["csgclaw-workspace", "csgclaw", true],
  ] as const)("matches %s to the %s icon in the task list (archived=%s)", async (type, icon, archived) => {
    renderCloudTask(archived, "1", [{ ...cloudAgentFixture[0], type }]);
    const task = await screen.findByRole("button", { name: "Cloud task" });
    await waitFor(() => expect(task.querySelector("img")).toHaveAttribute("src", CLOUD_AGENT_AVATARS[icon]));
    expect(task.querySelector(".agent-avatar-fallback")).not.toBeInTheDocument();
    expect(fetchRelayCatalog).not.toHaveBeenCalled();
  });

  it("uses a cloud icon for older tasks with only an initial and no cached metadata", async () => {
    renderCloudTask();
    const task = await screen.findByRole("button", { name: "Cloud task" });
    expect(task.querySelector("img")).toHaveAttribute("src", CLOUD_AGENT_AVATARS.csgclaw);
    expect(fetchRelayCatalog).not.toHaveBeenCalled();
  });

  it.each([false, true])("uses targeted-only cached metadata in the task list (archived=%s)", async (archived) => {
    const agent = { ...cloudAgentFixture[0], type: "code" };
    const target = { agent_id: agent.id, connection_id: agent.connectionID };
    const { client } = renderCloudTask(archived, "1", [agent], target);
    const task = await screen.findByRole("button", { name: "Cloud task" });
    expect(task.querySelector("img")).toHaveAttribute("src", CLOUD_AGENT_AVATARS.code);
    expect(client.getQueryData(cloudAgentCatalogKey())).toBeUndefined();
    expect(fetchRelayCatalog).not.toHaveBeenCalled();
  });

  it("does not use an icon from a different account connection", async () => {
    renderCloudTask(false, "1", [{ ...cloudAgentFixture[0], type: "code", connectionID: "other-login" }]);
    const task = await screen.findByRole("button", { name: "Cloud task" });
    expect(task.querySelector("img")).toHaveAttribute("src", CLOUD_AGENT_AVATARS.csgclaw);
    expect(fetchRelayCatalog).not.toHaveBeenCalled();
  });

  it("updates task avatars from shared cache changes without fetching the catalog", async () => {
    const { client } = renderCloudTask();
    const task = await screen.findByRole("button", { name: "Cloud task" });
    act(() => client.setQueryData(cloudAgentCatalogKey(), [{ ...cloudAgentFixture[0], type: "code" }]));
    await waitFor(() => expect(task.querySelector("img")).toHaveAttribute("src", CLOUD_AGENT_AVATARS.code));
    expect(fetchRelayCatalog).not.toHaveBeenCalled();
  });

  it("keeps an existing image when an old task is absent from the catalog", async () => {
    renderCloudTask(true, "avatar/pic-3.png");
    const task = await screen.findByRole("button", { name: "Cloud task" });
    expect(task.querySelector("img")).toHaveAttribute("src", "avatar/pic-3.png");
  });

  it("does not load the cloud catalog for a list containing only local tasks", async () => {
    setup();
    await screen.findByText("Review");
    expect(fetchRelayCatalog).not.toHaveBeenCalled();
  });
});
function Preference() {
  const [skip] = useArchiveConfirmation();
  return <output data-testid="preference">{String(skip)}</output>;
}
function setup(working = false, archived = false, compact = false, activeID?: string, onArchiveCurrent?: () => void) {
  vi.mocked(fetchTaskConversations).mockResolvedValue({ rooms: [room], total: 1, has_more: false });
  const patch = vi.fn().mockResolvedValue(undefined);
  const remove = vi.fn().mockResolvedValue(undefined);
  const entry = { patch, remove, isWorking: () => working, busyID: "" } as unknown as TaskEntryController;
  const usersById = new Map([{ id: "manager", name: "Manager", role: "worker" }].map((user) => [user.id, user]));
  render(
    <>
      <TaskConversationList
        archived={archived}
        compact={compact}
        activeID={activeID}
        entry={entry}
        currentUserID="user-admin"
        usersById={usersById}
        t={(key) => key}
        onSelect={vi.fn()}
        onArchiveCurrent={onArchiveCurrent}
      />
      <Preference />
    </>,
    { wrapper: createQueryWrapper().wrapper },
  );
  return { patch, remove };
}
describe("TaskConversationList archive management", () => {
  beforeEach(() => window.localStorage.clear());
  it.each([false, true])(
    "does not navigate away from a newly selected task after archive completes (skip=%s)",
    async (skip) => {
      if (skip) localStorage.setItem("csgclaw.task-entry.skip-archive-confirmation", "true");
      vi.mocked(fetchTaskConversations).mockResolvedValue({ rooms: [room], total: 1, has_more: false });
      let finish!: () => void;
      const patch = vi.fn(
        () =>
          new Promise<void>((resolve) => {
            finish = resolve;
          }),
      );
      const onArchiveCurrent = vi.fn();
      function Harness() {
        const [activeID, setActiveID] = useState("r1");
        return (
          <>
            <button onClick={() => setActiveID("r2")}>Switch task</button>
            <TaskConversationList
              compact
              activeID={activeID}
              entry={{ patch, remove: vi.fn(), isWorking: () => false, busyID: "" } as unknown as TaskEntryController}
              currentUserID="user-admin"
              usersById={new Map()}
              t={(key) => key}
              onSelect={vi.fn()}
              onArchiveCurrent={onArchiveCurrent}
            />
          </>
        );
      }
      render(<Harness />, { wrapper: createQueryWrapper().wrapper });
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: "taskEntryArchive · Review" }));
      if (!skip) await user.click(screen.getByRole("button", { name: "confirm" }));
      await waitFor(() => expect(patch).toHaveBeenCalled());
      // Change the active task while the archive request is still pending.
      if (!skip) {
        fireEvent.click(screen.getByRole("button", { name: "Switch task", hidden: true }));
      } else await user.click(screen.getByRole("button", { name: "Switch task" }));
      await act(async () => finish());
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(onArchiveCurrent).not.toHaveBeenCalled();
    },
  );
  it("exposes the full task title on hover", async () => {
    setup(false, false, true);
    const title = await screen.findByText("Review");
    await userEvent.setup().hover(title);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Review");
    expect(title).not.toHaveAttribute("title");
  });
  it("clears the search and restores the unfiltered list", async () => {
    const user = userEvent.setup();
    setup(false, false, true);
    const input = screen.getByRole("textbox", { name: "taskEntrySearchHistory" });
    expect(screen.queryByRole("button", { name: "taskEntryClearSearch" })).not.toBeInTheDocument();
    await user.type(input, "needle");
    await waitFor(() => expect(fetchTaskConversations).toHaveBeenLastCalledWith("needle", false, 0));
    await user.click(screen.getByRole("button", { name: "taskEntryClearSearch" }));
    expect(input).toHaveValue("");
    expect(input).toHaveFocus();
    expect(screen.queryByRole("button", { name: "taskEntryClearSearch" })).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("Review")).toBeInTheDocument());
  });
  it.each([
    {
      historicalMessage:
        "This beginning is intentionally long enough to overflow the available sidebar preview before the ending Needle",
      query: "needle",
      matchedText: "Needle",
    },
    {
      historicalMessage: "请搜索网页了解 OpenAI 最新公开文档里关于 Codex 的说明，并总结一句。",
      query: "总结一句",
      matchedText: "总结一句",
    },
  ])(
    "shows the matching historical message below the task title",
    async ({ historicalMessage, query, matchedText }) => {
      const user = userEvent.setup();
      const onSelect = vi.fn();
      vi.mocked(fetchTaskConversations).mockImplementation(async (query) => ({
        rooms: [
          {
            ...room,
            messages: [{ content: "Most recent message" }],
            search_match: query
              ? { id: "matched-message", content: historicalMessage, created_at: "2026-10-10T10:00:00Z" }
              : undefined,
          },
        ],
        total: 1,
        has_more: false,
      }));
      render(
        <TaskConversationList
          compact
          entry={
            {
              patch: vi.fn(),
              remove: vi.fn(),
              isWorking: () => false,
              busyID: "",
            } as unknown as TaskEntryController
          }
          currentUserID="user-admin"
          usersById={new Map()}
          t={(key) => key}
          onSelect={onSelect}
        />,
        { wrapper: createQueryWrapper().wrapper },
      );

      await user.type(screen.getByRole("textbox", { name: "taskEntrySearchHistory" }), query);
      const match = await screen.findByText(matchedText, { exact: true });
      expect(match.tagName).toBe("MARK");
      expect(match.closest("small")).toHaveTextContent(/^…/);
      expect(match.closest("small")).toHaveTextContent(matchedText);
      expect(match.closest("small")).not.toHaveTextContent("This beginning");
      expect(match.closest("small")).toHaveAttribute("title", historicalMessage);
      expect(match.closest("small")?.querySelector("time")).toBeNull();
      expect(fetchTaskConversations).toHaveBeenLastCalledWith(query, false, 0);
      await user.click(match);
      expect(onSelect).toHaveBeenCalledWith("r1", expect.objectContaining({ id: "matched-message" }));
    },
  );
  it("opens direct and collaboration conversations from the same list", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    vi.mocked(fetchTaskConversations).mockResolvedValue({
      rooms: [room, { ...room, id: "collaboration", title: "Release review", is_direct: false }],
      total: 2,
      has_more: false,
    });
    render(
      <TaskConversationList
        compact
        activeID="collaboration"
        entry={{
          liveRooms: new Map(),
          create: vi.fn(),
          onMessage: vi.fn(),
          patch: vi.fn(),
          remove: vi.fn(),
          open: vi.fn(),
          isWorking: () => false,
          busyID: "",
        }}
        currentUserID="user-admin"
        usersById={new Map()}
        t={(key) => key}
        onSelect={onSelect}
      />,
      { wrapper: createQueryWrapper().wrapper },
    );

    const collaboration = await screen.findByRole("button", { name: "Release review" });
    expect(collaboration).toHaveAttribute("aria-current", "page");
    await user.click(collaboration);
    await user.click(screen.getByRole("button", { name: "Review" }));
    expect(onSelect.mock.calls).toEqual([
      ["collaboration", undefined],
      ["r1", undefined],
    ]);
  });

  it("filters by the session directory instead of another task using the same Agent", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchTaskConversations).mockClear();
    vi.mocked(fetchTaskConversationFilters)
      .mockReset()
      .mockImplementation(async (_archived, query) =>
        query === "Shared"
          ? [{ is_direct: false, workspace_dir: "/projects/shared", count: 1 }]
          : [
              { is_direct: true, peer: "manager", workspace_dir: "/projects/first", count: 1000 },
              { is_direct: true, peer: "manager", workspace_dir: "/projects/second", count: 1 },
              { is_direct: false, workspace_dir: "/projects/shared", count: 1 },
            ],
      );
    const rooms = [
      { ...room, id: "first", title: "First project", configuration: { workspace_dir: "/projects/first" } },
      { ...room, id: "second", title: "Second project", configuration: { workspace_dir: "/projects/second" } },
      {
        ...room,
        id: "space",
        is_direct: false,
        title: "Shared project",
        configuration: { workspace_dir: "/projects/shared" },
      },
    ];
    vi.mocked(fetchTaskConversations).mockImplementation(async (query, _archived, _offset, filters) => {
      const matches = rooms.filter(
        (item) =>
          item.title.includes(query) &&
          (!filters?.directory || filters.directory === item.configuration.workspace_dir) &&
          (!filters?.owner || filters.owner === (item.is_direct ? "direct:user-manager" : "collaboration")),
      );
      return { rooms: matches, total: matches.length, has_more: false };
    });
    vi.mocked(fetchTaskConversations).mockResolvedValueOnce({ rooms: [room], total: 1002, has_more: true });
    function FilteredList({ collapsed }: { collapsed: boolean }) {
      const [filters, setFilters] = useState(emptyConversationFilters);
      return (
        <TaskConversationList
          compact
          collapsed={collapsed}
          filters={filters}
          onFiltersChange={setFilters}
          entry={{ isWorking: () => false, busyID: "" } as unknown as TaskEntryController}
          currentUserID="user-admin"
          usersById={new Map()}
          t={(key) => key}
          onSelect={vi.fn()}
        />
      );
    }
    const { rerender } = render(<FilteredList collapsed={false} />, { wrapper: createQueryWrapper().wrapper });
    await screen.findByText("Review");
    await user.click(screen.getByRole("button", { name: "iaSessionFilters" }));
    const owners = within(await screen.findByRole("group", { name: "iaSessionOwnerFilter" }));
    expect(fetchTaskConversationFilters).toHaveBeenCalledExactlyOnceWith(false, "");
    expect(fetchTaskConversations).toHaveBeenCalledExactlyOnceWith("", false, 0);
    const directories = within(screen.getByRole("group", { name: "iaSessionDirectoryFilter" }));
    const firstDirectory = directories.getByRole("button", { name: "/projects/first 1000" });
    expect(firstDirectory).not.toHaveAttribute("title");
    await user.hover(firstDirectory);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("/projects/first");
    await user.click(firstDirectory);
    expect(owners.getByRole("button", { name: /iaSessionOwnerAll 1000/ })).toHaveAttribute("aria-pressed", "true");
    expect(owners.getByRole("button", { name: "manager 1000" })).toBeVisible();
    expect(owners.queryByRole("button", { name: /iaRoomsTab/ })).not.toBeInTheDocument();
    expect(await screen.findByText("First project")).toBeInTheDocument();
    expect(screen.queryByText("Second project")).not.toBeInTheDocument();

    await user.click(owners.getByRole("button", { name: "manager 1000" }));
    expect(directories.queryByRole("button", { name: /shared/ })).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    const search = screen.getByRole("textbox", { name: "taskEntrySearchHistory" });
    await user.type(search, "Shared");
    await user.click(screen.getByRole("button", { name: "iaSessionFilters" }));
    const searchedOwners = within(await screen.findByRole("group", { name: "iaSessionOwnerFilter" }));
    await waitFor(() => expect(fetchTaskConversationFilters).toHaveBeenLastCalledWith(false, "Shared"));
    const selectedOwner = await screen.findByRole("button", { name: /manager 0/ });
    expect(selectedOwner).toHaveAttribute("aria-pressed", "true");
    expect(selectedOwner).toBeDisabled();
    expect(searchedOwners.queryByRole("button", { name: /iaRoomsTab/ })).not.toBeInTheDocument();
    expect(screen.getByText("iaSessionNoFilterMatches")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "iaSessionClearFilters" }));
    expect(search).toHaveValue("Shared");
    expect(await screen.findByText("Shared project")).toBeVisible();
    expect(screen.getByRole("button", { name: "iaRoomsTab 1" })).toBeVisible();
    expect(screen.queryByRole("button", { name: /manager/ })).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "taskEntryClearSearch" }));
    await user.click(screen.getByRole("button", { name: "iaSessionFilters" }));
    await user.click(await screen.findByRole("button", { name: /second 1/ }));
    expect(await screen.findByText("Second project")).toBeVisible();
    expect(fetchTaskConversations).toHaveBeenLastCalledWith("", false, 0, {
      owner: "",
      directory: "/projects/second",
      legacyPeers: [],
    });
    expect(vi.mocked(fetchTaskConversations).mock.calls.every(([, , offset]) => offset === 0)).toBe(true);
    await user.keyboard("{Escape}");
    rerender(<FilteredList collapsed />);
    expect(screen.getByRole("button", { name: "Second project" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "First project" })).not.toBeInTheDocument();
    rerender(<FilteredList collapsed={false} />);
    expect(screen.getByText("Second project")).toBeVisible();
  });
  it("preserves filtered order and selection through sidebar collapse and expansion", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchTaskConversationFilters).mockResolvedValue([
      { is_direct: true, peer: "manager", workspace_dir: "/projects/first", count: 1 },
      { is_direct: true, peer: "manager", workspace_dir: "/projects/second", count: 1 },
    ]);
    const rooms = [
      { ...room, id: "first", title: "First project", configuration: { workspace_dir: "/projects/first" } },
      { ...room, id: "second", title: "Second project", configuration: { workspace_dir: "/projects/second" } },
    ];
    vi.mocked(fetchTaskConversations).mockImplementation(async (_q, _archived, _offset, filters) => {
      const matches = rooms.filter(
        (item) => !filters?.directory || filters.directory === item.configuration.workspace_dir,
      );
      return { rooms: matches, total: matches.length, has_more: false };
    });
    function Harness() {
      const [collapsed, setCollapsed] = useState(false);
      const [filters, setFilters] = useState(emptyConversationFilters);
      return (
        <>
          <button onClick={() => setCollapsed((value) => !value)}>Toggle sidebar</button>
          <TaskConversationList
            compact
            collapsed={collapsed}
            filters={filters}
            onFiltersChange={setFilters}
            onExpand={() => setCollapsed(false)}
            entry={{ isWorking: () => false, busyID: "" } as unknown as TaskEntryController}
            activeID="first"
            currentUserID="user-admin"
            usersById={new Map()}
            t={(key) => key}
            onSelect={vi.fn()}
          />
        </>
      );
    }
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await screen.findByText("Second project");
    await user.click(screen.getByRole("button", { name: "Toggle sidebar" }));
    expect(screen.getByRole("button", { name: "iaSessionFilters" })).toBeVisible();
    expect(screen.queryByRole("textbox", { name: "taskEntrySearchHistory" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "iaSessionExpandWithFilter" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "taskEntrySearchHistory" }));
    expect(screen.getByRole("textbox", { name: "taskEntrySearchHistory" })).toHaveFocus();
    await user.click(screen.getByRole("button", { name: "iaSessionFilters" }));
    await user.click(await screen.findByRole("button", { name: /first 1/ }));
    await user.keyboard("{Escape}");
    expect(screen.getByText("First project")).toBeInTheDocument();
    expect(screen.queryByText("Second project")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Toggle sidebar" }));
    expect(screen.getByRole("button", { name: "First project" })).toHaveAttribute("aria-current", "page");
    expect(screen.queryByRole("button", { name: "Second project" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "taskEntrySearchHistory" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "iaSessionExpandWithFilter" }));
    expect(screen.getByText("First project")).toBeVisible();
    expect(screen.queryByText("Second project")).not.toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /first 1/ })).toHaveAttribute("aria-pressed", "true");
  });

  it("lets a keyboard user load the next history page from the collapsed rail", async () => {
    const user = userEvent.setup();
    let finishSecondPage!: () => void;
    const secondPage = new Promise<void>((resolve) => {
      finishSecondPage = resolve;
    });
    const pages = new Map([
      [0, [room]],
      [
        1,
        [
          { ...room, id: "r2", title: "Follow-up" },
          { ...room, id: "r3", title: "Another task" },
        ],
      ],
      [3, [{ ...room, id: "r4", title: "Last task" }]],
    ]);
    vi.mocked(fetchTaskConversations).mockImplementation(async (_query, _archived, offset) => {
      if (offset === 1) await secondPage;
      return { rooms: pages.get(offset ?? 0) ?? [], total: 4, has_more: (offset ?? 0) < 3 };
    });
    const onSelect = vi.fn();
    render(
      <TaskConversationList
        collapsed
        compact
        entry={{ isWorking: () => false, busyID: "" } as unknown as TaskEntryController}
        currentUserID="user-admin"
        usersById={new Map()}
        t={createTranslator("en")}
        onSelect={onSelect}
      />,
      { wrapper: createQueryWrapper().wrapper },
    );
    await screen.findByRole("button", { name: "Review" });
    await user.tab();
    await user.tab();
    const loadMore = screen.getByRole("button", { name: "Load more" });
    expect(loadMore).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(loadMore).toHaveFocus();
    expect(loadMore).toHaveAttribute("aria-disabled", "true");
    finishSecondPage();
    expect(await screen.findByRole("button", { name: "Follow-up" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("button", { name: "Another task" })).toHaveFocus();
    await user.tab();
    expect(loadMore).toHaveFocus();
    await user.keyboard(" ");
    expect(await screen.findByRole("button", { name: "Last task" })).toHaveFocus();
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
    expect(onSelect).not.toHaveBeenCalled();
  });
  it("offers pin and archive shortcuts without navigating the conversation", async () => {
    const user = userEvent.setup();
    const { patch } = setup(false, false, true);
    await user.click(await screen.findByRole("button", { name: "taskEntryPin · Review" }));
    await waitFor(() => expect(patch).toHaveBeenCalledWith("r1", { pinned: true }));
    await user.click(screen.getByRole("button", { name: "taskEntryArchive · Review" }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "confirm" })).toHaveClass("btn-primary");
    await user.click(screen.getByRole("button", { name: "cancel" }));
    expect(patch).toHaveBeenCalledTimes(1);
  });
  it("disables the archive shortcut while the task is running", async () => {
    setup(true, false, true);
    expect(await screen.findByRole("button", { name: "taskEntryArchive · Review" })).toBeDisabled();
  });
  it("updates the shared confirmation preference only after a successful archive", async () => {
    const user = userEvent.setup();
    const { patch } = setup();
    await user.click(await screen.findByRole("button", { name: "taskEntryMore · Review" }));
    await user.click(screen.getByRole("menuitem", { name: "taskEntryArchive" }));
    await user.click(screen.getByRole("checkbox", { name: "taskEntryDontAsk" }));
    await user.click(screen.getByRole("button", { name: "cancel" }));
    expect(screen.getByTestId("preference")).toHaveTextContent("false");
    expect(patch).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "taskEntryMore · Review" }));
    await user.click(screen.getByRole("menuitem", { name: "taskEntryArchive" }));
    await user.click(screen.getByRole("checkbox", { name: "taskEntryDontAsk" }));
    await user.click(screen.getByRole("button", { name: "confirm" }));
    await waitFor(() => expect(patch).toHaveBeenCalledWith("r1", { archived: true }));
    await waitFor(() => expect(screen.getByTestId("preference")).toHaveTextContent("true"));
  });

  it("opens the start panel after archiving the current conversation", async () => {
    const user = userEvent.setup();
    const onArchiveCurrent = vi.fn();
    const { patch } = setup(false, false, true, "r1", onArchiveCurrent);
    await user.click(await screen.findByRole("button", { name: "taskEntryMore · Review" }));
    await user.click(screen.getByRole("menuitem", { name: "taskEntryArchive" }));
    await user.click(screen.getByRole("button", { name: "confirm" }));
    await waitFor(() => expect(patch).toHaveBeenCalledWith("r1", { archived: true }));
    expect(onArchiveCurrent).toHaveBeenCalledOnce();
  });

  it("opens the start panel when the current conversation skips archive confirmation", async () => {
    window.localStorage.setItem("csgclaw.task-entry.skip-archive-confirmation", "true");
    const user = userEvent.setup();
    const onArchiveCurrent = vi.fn();
    const { patch } = setup(false, false, true, "r1", onArchiveCurrent);
    await user.click(await screen.findByRole("button", { name: "taskEntryMore · Review" }));
    await user.click(screen.getByRole("menuitem", { name: "taskEntryArchive" }));
    await waitFor(() => expect(patch).toHaveBeenCalledWith("r1", { archived: true }));
    expect(onArchiveCurrent).toHaveBeenCalledOnce();
  });
  it("keeps archive errors visible in the dialog and does not save the preference on failure", async () => {
    const user = userEvent.setup();
    const { patch } = setup();
    patch.mockRejectedValueOnce(new Error("Save failed"));
    await user.click(await screen.findByRole("button", { name: "taskEntryMore · Review" }));
    await user.click(screen.getByRole("menuitem", { name: "taskEntryArchive" }));
    await user.click(screen.getByRole("checkbox", { name: "taskEntryDontAsk" }));
    await user.click(screen.getByRole("button", { name: "confirm" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Save failed");
    expect(screen.getByRole("dialog")).toContainElement(screen.getByRole("alert"));
    expect(screen.getByTestId("preference")).toHaveTextContent("false");
  });

  it.each([false, true])("disables deletion while a conversation is running (archived=%s)", async (archived) => {
    const user = userEvent.setup();
    const { remove } = setup(true, archived);
    await user.click(await screen.findByRole("button", { name: "taskEntryMore · Review" }));
    const item = screen.getByRole("menuitem", { name: "taskEntryDelete" });
    expect(item).toHaveAttribute("data-disabled");
    fireEvent.click(item);
    expect(remove).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

it("confirms deletion, restores the row on failure, and removes it from cached history on success", async () => {
  const user = userEvent.setup();
  const page = { rooms: [room], total: 1, has_more: false };
  const fetch = vi.mocked(fetchTaskConversations).mockResolvedValue(page);
  let rejectDeletion!: (error: Error) => void;
  const remove = vi
    .mocked(deleteRoomRequest)
    .mockReset()
    .mockImplementationOnce(
      () =>
        new Promise<void>((_, reject) => {
          rejectDeletion = reject;
        }),
    )
    .mockResolvedValueOnce(undefined);
  const onDelete = vi.fn();
  function History() {
    const entry = useTaskEntry({
      currentUserID: "user-admin",
      rooms: [],
      onUpdate: vi.fn(),
      onMessage: vi.fn(),
      onDelete,
      onOpen: vi.fn(),
      isWorking: () => false,
    });
    return (
      <TaskConversationList
        entry={entry}
        currentUserID="user-admin"
        usersById={new Map()}
        t={(key) => key}
        onSelect={vi.fn()}
      />
    );
  }
  const { client, wrapper } = createQueryWrapper();
  client.setQueryData(["task-conversations", false, "review"], { pages: [page], pageParams: [0] });
  render(<History />, { wrapper });
  async function openDeleteDialog() {
    await user.click(await screen.findByRole("button", { name: "taskEntryMore · Review" }));
    await user.click(screen.getByRole("menuitem", { name: "taskEntryDelete" }));
  }
  await openDeleteDialog();
  await user.click(screen.getByRole("button", { name: "cancel" }));
  expect(remove).not.toHaveBeenCalled();

  await openDeleteDialog();
  await user.click(screen.getByRole("button", { name: "confirm" }));
  expect(remove).toHaveBeenCalledWith("r1");
  expect(screen.queryByRole("button", { name: "Review", hidden: true })).not.toBeInTheDocument();
  await act(async () => rejectDeletion(new Error("Delete failed")));
  expect(await screen.findByRole("alert")).toHaveTextContent("Delete failed");
  expect(screen.getByRole("button", { name: "Review", hidden: true })).toBeInTheDocument();
  expect(onDelete).not.toHaveBeenCalled();

  // Hold reconciliation open to verify the row is removed without waiting for it.
  fetch.mockImplementation(() => new Promise(() => {}));
  await user.click(screen.getByRole("button", { name: "confirm" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(screen.queryByRole("button", { name: "Review" })).not.toBeInTheDocument();
  expect(onDelete).toHaveBeenCalledWith("r1");
  expect(client.getQueryData(["task-conversations", false, "review"])).toMatchObject({
    pages: [{ rooms: [], total: 0 }],
  });
});
