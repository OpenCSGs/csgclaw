import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, vi } from "vitest";
import { SCION_PAGE_SIZE_STORAGE_KEY } from "@/shared/storage/keys";
import { normalizeTaskList } from "@/models/tasks";
import { createTranslator } from "@/shared/i18n";
import { changeScionTask, listScionAgents } from "@/api/scionRegistry";
import {
  approveFlowStage,
  approveScion,
  scionArtifact,
  openScionReview,
  roomFlow,
  scionBoard,
  scionEpics,
  scionGraph,
  searchScionIssues,
  scionIssue,
  postScionIssueComment,
  updateScionIssue,
  type ScionIssue,
} from "@/api/scionRooms";
import { ScionContext, type ScionActions } from "@/components/business/ScionContext";
import { ScionTasks } from "./ScionTasks";
import { ScionIssueList } from "./ScionIssueList";
import { ScionIssueDetail } from "./ScionIssueDetail";
import { ScionPlan } from "./ScionPlan";

vi.mock("@/api/scionRegistry", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/scionRegistry")>()),
  listScionAgents: vi.fn(),
  changeScionTask: vi.fn(),
}));

vi.mock("@/api/scionRooms", () => ({
  roomFlow: vi.fn(),
  scionEpics: vi.fn(),
  searchScionIssues: vi.fn().mockResolvedValue({ issues: [], truncated: false }),
  approveFlowStage: vi.fn(),
  scionGraph: vi
    .fn()
    .mockResolvedValue({ nodes: [{ layer: 0, number: 7, title: "历史交付", board_lane: "ready", state: "open" }] }),
  scionIssue: vi.fn().mockResolvedValue({
    title: "历史交付",
    body: "核对已交付文件",
    scope_paths: ["demo/a.md"],
    comment_list: [{ id: 7, author: "dev", body: "Ready for QA" }],
    progress: [{ commit: "abcdef0123", branch: "task/demo" }],
  }),
  scionBrowse: vi.fn().mockResolvedValue({ content: "checkpoint text" }),
  postScionIssueComment: vi.fn(),
  updateScionIssue: vi.fn(),
  scionRefs: vi.fn().mockResolvedValue({
    default_branch: "trunk",
    branches: [
      { name: "trunk", changeset: "base" },
      { name: "task/a", changeset: "abc" },
    ],
  }),
  openScionReview: vi.fn().mockResolvedValue({ scion_review: 42, scion_review_target: "trunk" }),
  approveScion: vi.fn().mockResolvedValue([]),
  scionBoard: vi.fn().mockResolvedValue([{ number: 1, state: "closed", board_lane: "done" }]),
  scionArtifact: vi.fn().mockResolvedValue({ content: "verified text" }),
}));
const room = { id: "r", members: [], messages: [], scion_repository: "acme/demo" };
const t = createTranslator("zh");
function show(approved: boolean) {
  const tasks = normalizeTaskList(
    [
      { id: "root", title: "交付" },
      { id: "a", title: "协议" },
      { id: "b", title: "接口" },
      { id: "c", title: "验收", depends_on: ["a", "b"] },
    ].map((item, i) => ({
      ...item,
      room_id: "r",
      assignment_id: "r",
      assignment_type: "room",
      parent_id: i ? "root" : "",
      scion_path: i ? item.id + ".md" : "",
      scion_approved: approved,
      scion_issue: approved ? i : 0,
      scion_branch: approved ? "task/" + item.id : "",
      scion_commit: approved && i === 1 ? "c1" + "a".repeat(64) : "",
      status: approved && i === 1 ? "completed" : "pending",
    })),
  );
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionPlan room={room} tasks={tasks} t={t} />
    </QueryClientProvider>,
  );
}
it("collects human approval for a two-stage plan with the exact displayed children", async () => {
  const user = userEvent.setup();
  show(false);
  expect(screen.getByText("阶段 2")).toBeVisible();
  expect(screen.getByText("依赖 协议 · 接口")).toBeVisible();
  expect(approveScion).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: t("scionApprove") }));
  await waitFor(() => expect(approveScion).toHaveBeenCalledWith("r", "root", ["a", "b", "c"]));
});
it("previews the recorded version and requests its diff only on demand", async () => {
  const user = userEvent.setup();
  show(true);
  expect(screen.queryByText(t("scionApprove"))).not.toBeInTheDocument();
  expect(screen.getByText("依赖 #1 · #2")).toBeVisible();
  expect(scionArtifact).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: t("scionFile") }));
  expect(await screen.findByText("verified text")).toBeVisible();
  await user.click(screen.getByRole("button", { name: t("scionDiff") }));
  await waitFor(() =>
    expect(scionArtifact).toHaveBeenLastCalledWith("r", "a", "c1" + "a".repeat(64), true, expect.any(AbortSignal)),
  );
});

it("opens a review only after confirming the repository target", async () => {
  const user = userEvent.setup();
  show(true);
  expect(screen.getByText("task/a")).toBeVisible();
  await user.click(screen.getByRole("button", { name: t("scionReview") }));
  expect(await screen.findByText("trunk")).toBeVisible();
  expect(openScionReview).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: t("scionReviewConfirm") }));
  expect(await screen.findByRole("link", { name: "Review #42 → trunk" })).toHaveAttribute(
    "href",
    "https://scion.opencsg.com/acme/demo/reviews/42",
  );
  expect(openScionReview).toHaveBeenCalledWith("r", "a", "c1" + "a".repeat(64), "trunk");
});
it("shows native progress without a delivery file panel in repository issue details", async () => {
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks room={room} tasks={[]} t={t} onRefresh={() => {}} refreshing={false} loading={false} error="" />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  const issue = await screen.findByRole("button", { name: "#7 历史交付" });
  await user.click(issue);
  expect(await screen.findByRole("region", { name: t("scionComments") })).toHaveTextContent("Ready for QA");
  expect(screen.queryByRole("button", { name: "demo/a.md" })).not.toBeInTheDocument();
  expect(screen.queryByText(t("scionDeliveredFiles"))).not.toBeInTheDocument();
  await user.click(screen.getByText(t("scionIssueProgressHistory")));
  expect(screen.getByRole("link", { name: "abcdef01" })).toBeVisible();
});

it("dispatches an issue without a file list to a remote agent", async () => {
  const user = userEvent.setup();
  const member = { id: "scion_remote:dev", agent_id: "dev", name: "Dev", created_by: "alice" };
  vi.mocked(scionIssue).mockResolvedValueOnce({
    title: "历史交付",
    number: 7,
    state: "open",
    board_lane: "ready",
    layer: 0,
    critical: false,
  });
  vi.mocked(listScionAgents).mockResolvedValue({
    owner: "alice",
    agents: [
      {
        ...member,
        canonical_name: "alice/dev",
        display_name: "Dev",
        description: "",
        namespace: "alice",
        favorite: false,
        capacity: { online_workers: 1, schedulable_slots: 1 },
        intake: { state: "accepting" },
        repo_scope_policy: { mode: "namespace_all" },
        version_detail: {},
      },
    ],
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, scion_remote_members: [member] }}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  await user.click(await screen.findByRole("button", { name: "#7 历史交付" }));
  const panel = await screen.findByRole("region", { name: t("scionRemoteDispatch") });
  const button = within(panel).getByRole("button", { name: t("scionRemoteDispatch") });
  expect(button).toBeDisabled();
  await user.click(within(panel).getByRole("combobox", { name: t("scionRemoteSelection") }));
  await user.click(await screen.findByRole("option", { name: "Dev · " + t("scionAvailable") }));
  await user.click(button);
  expect(changeScionTask).toHaveBeenCalledWith("r", 7, { operation: "dispatch", member_id: member.id });
});

it.each(["zh", "en"] as const)(
  "announces initial issue loading in %s and preserves content during refresh",
  async (locale) => {
    const translate = createTranslator(locale);
    let resolveIssue!: (issue: ScionIssue) => void;
    const pending = new Promise<ScionIssue>((resolve) => {
      resolveIssue = resolve;
    });
    vi.mocked(scionIssue).mockReturnValueOnce(pending);
    const client = new QueryClient();
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={client}>
        <ScionTasks
          room={room}
          tasks={[]}
          t={translate}
          onRefresh={() => {}}
          refreshing={false}
          loading={false}
          error=""
        />
      </QueryClientProvider>,
    );
    await user.click(screen.getByText(translate("scionIssues")));
    await user.click(await screen.findByRole("button", { name: "#7 历史交付" }));
    const dialog = within(screen.getByRole("dialog"));
    expect(dialog.getByRole("status")).toHaveAttribute("aria-busy", "true");
    expect(dialog.getByRole("status")).toHaveTextContent(translate("scionWorking"));
    expect(dialog.getByRole("button", { name: translate("close") })).toBeEnabled();
    expect(dialog.queryByRole("textbox")).not.toBeInTheDocument();

    const issue: ScionIssue = {
      number: 7,
      title: "历史交付",
      body: "核对已交付文件",
      state: "open",
      layer: 0,
      critical: false,
      board_lane: "ready",
    };
    await act(async () => resolveIssue(issue));
    expect(await dialog.findByText(issue.body!)).toBeVisible();
    expect(dialog.queryByRole("status")).not.toBeInTheDocument();
    const draft = dialog.getByRole("textbox", { name: translate("scionWriteComment") });
    await user.type(draft, "unsent draft");

    let resolveRefresh!: (issue: ScionIssue) => void;
    vi.mocked(scionIssue).mockReturnValueOnce(
      new Promise<ScionIssue>((resolve) => {
        resolveRefresh = resolve;
      }),
    );
    await act(async () => {
      void client.invalidateQueries({ queryKey: ["scion-issue", "r", 7] });
    });
    expect(dialog.getByText(issue.body!)).toBeVisible();
    expect(draft).toHaveValue("unsent draft");
    expect(dialog.queryByRole("status")).not.toBeInTheDocument();
    await act(async () => resolveRefresh(issue));
  },
);

it("confirms the Scion close reason, shows the activity, and preserves the unsent draft", async () => {
  let remote: ScionIssue = {
    number: 7,
    state: "open",
    title: "历史交付",
    body: "核对已交付文件",
    layer: 0,
    critical: false,
    board_lane: "ready",
    permissions: { edit: true, write: false },
  };
  vi.mocked(scionIssue).mockImplementation(async () => remote);
  vi.mocked(updateScionIssue).mockImplementation(async (_room, _number, changes) => {
    if (!("state" in changes)) return remote;
    const previous = remote.timeline ?? [];
    remote = {
      ...remote,
      state: changes.state,
      close_reason: "close_reason" in changes ? changes.close_reason : undefined,
      timeline: [
        ...previous,
        {
          kind: changes.state === "closed" ? "closed" : "reopened",
          actor: "jialu",
          detail: "close_reason" in changes ? changes.close_reason : undefined,
          created_at_ms: 1000 + previous.length,
        },
      ],
    };
    return remote;
  });
  const commentsBefore = vi.mocked(postScionIssueComment).mock.calls.length;
  const user = userEvent.setup();
  try {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ScionTasks room={room} tasks={[]} t={t} onRefresh={() => {}} refreshing={false} loading={false} error="" />
      </QueryClientProvider>,
    );
    await user.click(screen.getByText(t("scionIssues")));
    await user.click(await screen.findByRole("button", { name: "#7 历史交付" }));
    const dialog = within(screen.getByRole("dialog"));
    const draft = await dialog.findByRole("textbox", { name: t("scionWriteComment") });
    await user.type(draft, "还没发出的评论");
    expect(dialog.queryByRole("combobox", { name: t("scionIssueTestStatus") })).not.toBeInTheDocument();
    const reasons = dialog.getByRole("button", { name: t("scionIssueCloseChoose") });
    await user.click(reasons);
    expect(screen.getByRole("menuitemcheckbox", { name: t("scionIssueCompleted") })).toBeChecked();
    await user.keyboard("{Escape}");
    expect(reasons).toHaveFocus();
    await user.click(reasons);
    await user.click(screen.getByRole("menuitemcheckbox", { name: t("scionIssueNotPlanned") }));
    expect(updateScionIssue).not.toHaveBeenCalled();
    await user.click(dialog.getByRole("button", { name: t("scionCloseNotPlanned") }));
    expect(updateScionIssue).toHaveBeenCalledWith("r", 7, { state: "closed", close_reason: "not_planned" });
    expect(await dialog.findByText(t("scionIssueNotPlanned"), { exact: true })).toBeVisible();
    expect(dialog.queryByRole("button", { name: t("scionIssueReopen") })).toBeNull();
    expect(dialog.getByRole("region", { name: t("scionComments") })).toHaveTextContent(t("scionIssueActivityClosed"));
    expect(draft).toHaveValue("还没发出的评论");
    expect(postScionIssueComment).toHaveBeenCalledTimes(commentsBefore);
  } finally {
    vi.mocked(scionIssue).mockResolvedValue({
      number: 7,
      state: "open",
      title: "历史交付",
      body: "核对已交付文件",
      layer: 0,
      critical: false,
      board_lane: "ready",
      scope_paths: ["demo/a.md"],
      comment_list: [{ id: 7, author: "dev", body: "Ready for QA" }],
      progress: [{ commit: "abcdef0123", branch: "task/demo", agent_name: "dev", progress: "" }],
    });
    vi.mocked(updateScionIssue).mockReset();
  }
});

it("puts claimed issues awaiting independent review in the review group", async () => {
  vi.mocked(scionGraph).mockResolvedValueOnce({
    truncated: false,
    nodes: [
      {
        layer: 0,
        critical: false,
        number: 17,
        title: "独立复核",
        board_lane: "submitted",
        state: "open",
        awaiting_independent_review: true,
        claim: { agent_name: "QA", last_progress: "" },
      },
    ],
  });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks room={room} tasks={[]} t={t} onRefresh={() => {}} refreshing={false} loading={false} error="" />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  const issue = await screen.findByRole("button", { name: "#17 独立复核" });
  expect(issue.closest("section")).toHaveAttribute("data-lane", "Review");
});

it.each(["scion", "free"] as const)("opens the repository issue list directly in a %s room", async (type) => {
  vi.mocked(scionGraph).mockResolvedValueOnce({
    truncated: false,
    nodes: [{ number: 14, title: "已有议题", state: "open", board_lane: "ready", critical: false, layer: 0 }],
  });
  const roomBoard = vi.mocked(scionBoard).mock.calls.length;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type, is_direct: type === "free" }}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );
  expect(await screen.findByRole("button", { name: "#14 已有议题" })).toBeVisible();
  expect(screen.queryByText(t("scionRoomPlan"))).not.toBeInTheDocument();
  expect(vi.mocked(scionBoard).mock.calls).toHaveLength(roomBoard);
});

afterEach(() => window.localStorage.removeItem(SCION_PAGE_SIZE_STORAGE_KEY));

function showIssueList(nodes: ScionIssue[], pageSize?: number, actions: ScionActions | null = null) {
  if (pageSize) window.localStorage.setItem(SCION_PAGE_SIZE_STORAGE_KEY, String(pageSize));
  const client = new QueryClient();
  const key = ["scion-graph", room.id, true];
  const update = (items: ScionIssue[]) => client.setQueryData(key, { nodes: items, truncated: false });
  update(nodes);
  client.setQueryDefaults(key, { staleTime: Infinity });
  render(
    <QueryClientProvider client={client}>
      <ScionContext.Provider value={actions}>
        <ScionTasks
          room={{ ...room, type: "scion" }}
          tasks={[]}
          t={t}
          onRefresh={() => {}}
          refreshing={false}
          loading={false}
          error=""
        />
      </ScionContext.Provider>
    </QueryClientProvider>,
  );
  return update;
}

function issueRows() {
  return screen.getAllByRole("button", { name: /^#\d+ / }).map((row) => row.getAttribute("aria-label"));
}

const issueSample = Array.from(
  { length: 29 },
  (_, i): ScionIssue => ({
    number: i + 1,
    title: `Task ${i + 1}`,
    state: i < 16 ? "open" : "closed",
    board_lane: i < 7 ? "blocked" : i < 16 ? "ready" : "done",
    close_reason: i === 28 ? "not_planned" : undefined,
    critical: false,
    layer: 0,
  }),
);

it("groups room issues by state and keeps citation separate from opening a card", async () => {
  const user = userEvent.setup();
  const cite = vi.fn();
  const openIssue = vi.fn();
  const child = { ...issueSample[0], board_lane: "review", kind: "task", parent_number: 2, assignees: ["QA"] };
  const epic = { ...issueSample[1], board_lane: "in_progress", kind: "epic" };
  showIssueList([epic, child], undefined, {
    cite,
    openIssue,
    selected: () => false,
    binary: () => undefined,
    receipt: () => null,
  });
  expect(screen.getByRole("heading", { name: "待验收 1" })).toBeVisible();
  expect(screen.getByRole("heading", { name: "进行中 1" })).toBeVisible();
  expect(screen.getByRole("combobox", { name: t("scionIssueGroup") })).toHaveTextContent(t("scionByState"));
  expect(screen.getByRole("combobox", { name: t("scionIssueSort") })).toBeVisible();
  expect(issueRows()).toEqual(["#1 Task 1", "#2 Task 2"]);
  const row = screen.getByRole("button", { name: "#1 Task 1" });
  for (const text of ["#1", "任务", "QA", "↳ #2"]) expect(within(row).getByText(text)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "引用到对话 #1" }));
  expect(cite).toHaveBeenCalledWith({ issue: child });
  expect(openIssue).not.toHaveBeenCalled();
  await user.click(row);
  expect(openIssue).toHaveBeenCalledWith(child, row, true);
});

it("loads missing Epic titles in one request and keeps identically named groups distinct", async () => {
  const user = userEvent.setup();
  const title = "搜索功能交付";
  const load = vi
    .mocked(scionEpics)
    .mockClear()
    .mockResolvedValueOnce({
      issues: [
        { number: 16, title },
        { number: 31, title },
      ],
      truncated: false,
    });
  showIssueList([
    { ...issueSample[0], parent_number: 16 },
    { ...issueSample[1], parent_number: 16 },
    { ...issueSample[2], parent_number: 31 },
    { ...issueSample[3], parent_number: 16, parent_repo: "other/demo" },
    issueSample[4],
  ]);
  expect(load).not.toHaveBeenCalled();
  await user.click(screen.getByRole("combobox", { name: t("scionIssueGroup") }));
  await user.click(screen.getByRole("option", { name: t("scionByEpic") }));
  const heading = await screen.findByRole("heading", { name: `#16 ${title} 2` });
  expect(within(heading).getByText("#16")).toBeVisible();
  expect(within(heading).getByTitle(title)).toHaveTextContent(title);
  expect(screen.getByRole("heading", { name: `#31 ${title} 1` })).toBeVisible();
  expect(screen.getByRole("heading", { name: "#16 other/demo 1" })).toBeVisible();
  expect(screen.getByRole("heading", { name: t("scionNoEpic") + " 1" })).toBeVisible();
  expect(issueRows()).toHaveLength(5);
  expect(load).toHaveBeenCalledExactlyOnceWith(room.id, expect.any(AbortSignal));
});

it("uses titles already in the graph even when the Epic is filtered out", async () => {
  const user = userEvent.setup();
  const load = vi.mocked(scionEpics).mockClear();
  showIssueList([
    { ...issueSample[0], parent_number: 17 },
    { ...issueSample[16], kind: "epic", title: "Closed Epic" },
  ]);
  await user.click(screen.getByRole("combobox", { name: t("scionIssueGroup") }));
  await user.click(screen.getByRole("option", { name: t("scionByEpic") }));
  expect(screen.getByRole("heading", { name: "#17 Closed Epic 1" })).toBeVisible();
  expect(load).not.toHaveBeenCalled();
});

it("keeps the Epic number and issue rows available if title lookup fails", async () => {
  const user = userEvent.setup();
  vi.mocked(scionEpics).mockRejectedValueOnce(new Error("unavailable"));
  showIssueList([{ ...issueSample[0], parent_number: 16 }]);
  await user.click(screen.getByRole("combobox", { name: t("scionIssueGroup") }));
  await user.click(screen.getByRole("option", { name: t("scionByEpic") }));
  expect(screen.getByRole("heading", { name: "#16 1" })).toBeVisible();
  expect(issueRows()).toEqual(["#1 Task 1"]);
});

it("filters the full list by closure and pages across status groups without losing issues", async () => {
  const user = userEvent.setup();
  showIssueList(issueSample, 10);
  const status = within(screen.getByRole("group", { name: "议题状态" }));
  expect(status.getAllByRole("button").map((button) => button.textContent)).toEqual([
    "未关闭 16",
    "已关闭 13",
    "全部 29",
  ]);
  expect(status.getByRole("button", { name: "未关闭 16", pressed: true })).toBeVisible();
  const pager = within(screen.getByRole("navigation", { name: "议题分页" }));
  expect(pager.getByRole("button", { name: "上一页" })).toBeDisabled();
  const first = issueRows();
  expect(first).toHaveLength(10);
  expect(screen.getByRole("heading", { name: "受阻 7" })).toBeVisible();
  expect(screen.getByRole("heading", { name: "就绪 9" })).toBeVisible();
  await user.click(pager.getByRole("button", { name: "下一页" }));
  expect(pager.getByRole("button", { name: "下一页" })).toBeDisabled();
  expect([...first, ...issueRows()]).toEqual(issueSample.slice(0, 16).map((i) => `#${i.number} ${i.title}`));
  await user.click(status.getByRole("button", { name: "已关闭 13" }));
  expect(issueRows()[0]).toBe("#17 Task 17");
  await user.click(screen.getByRole("button", { name: "第 2 页" }));
  expect(issueRows()).toEqual(["#27 Task 27", "#28 Task 28", "#29 Task 29"]);
  await user.click(status.getByRole("button", { name: "全部 29" }));
  expect(issueRows()[0]).toBe("#1 Task 1");
  await user.click(screen.getByRole("button", { name: "第 3 页" }));
  expect(issueRows()).toHaveLength(9);
  await user.click(screen.getByRole("button", { name: "上一页" }));
  expect(issueRows()[0]).toBe("#11 Task 11");
});

it("resets the page on search and clamps it when a refresh closes the last visible issue", async () => {
  const user = userEvent.setup();
  const update = showIssueList(issueSample, 10);
  const search = screen.getByRole("textbox", { name: t("scionIssueSearch") });
  await user.click(screen.getByRole("button", { name: "下一页" }));
  await user.type(search, "#1");
  expect(screen.getByRole("button", { name: "未关闭 8" })).toBeVisible();
  expect(screen.getByRole("button", { name: "已关闭 3" })).toBeVisible();
  expect(screen.getByRole("button", { name: "全部 11" })).toBeVisible();
  expect(screen.queryByRole("navigation")).not.toBeInTheDocument();
  await user.clear(search);
  expect(issueRows()[0]).toBe("#1 Task 1");
  await user.click(screen.getByRole("button", { name: "下一页" }));
  act(() => {
    update(issueSample.map((issue) => (issue.number > 10 ? { ...issue, state: "closed" } : issue)));
  });
  await waitFor(() => expect(screen.queryByRole("navigation")).not.toBeInTheDocument());
  expect(issueRows()).toHaveLength(10);
  act(() => {
    update(issueSample);
  });
  expect(await screen.findByRole("button", { name: "上一页" })).toBeDisabled();
});

it("keeps the first and last pages reachable and resets pagination when regrouping", async () => {
  const user = userEvent.setup();
  showIssueList(
    Array.from({ length: 81 }, (_, i) => ({
      ...issueSample[0],
      number: i + 1,
      title: `Task ${i + 1}`,
      assignees: i === 0 ? ["Alice", "Bob"] : ["Alice"],
    })),
    10,
  );
  const page = (n: number) => screen.getByRole("button", { name: `第 ${n} 页` });
  await user.click(page(3));
  await user.click(screen.getByRole("button", { name: "下一页" }));
  expect(page(4)).toHaveAttribute("aria-current", "page");
  await user.click(page(9));
  expect(issueRows()).toEqual(["#81 Task 81"]);
  await user.click(screen.getByRole("combobox", { name: t("scionIssueGroup") }));
  await user.click(screen.getByRole("option", { name: t("scionByAgent") }));
  expect(page(1)).toHaveAttribute("aria-current", "page");
  expect(new Set(issueRows()).size).toBe(10);
  expect(screen.getByRole("heading", { name: "Bob 1" })).toBeVisible();
  await user.click(page(2));
  expect(issueRows()[0]).toBe("#11 Task 11");
  expect(screen.queryByRole("heading", { name: "Bob 1" })).not.toBeInTheDocument();
});

it("slides page numbers in both directions, jumps by five or directly, and remembers the chosen size", async () => {
  const user = userEvent.setup();
  showIssueList(Array.from({ length: 404 }, (_, i) => ({ ...issueSample[0], number: i + 1, title: "Task" })));
  const nav = within(screen.getByRole("navigation"));
  const numbers = () =>
    nav
      .getAllByRole("button")
      .map((b) => b.textContent)
      .filter(Boolean);
  expect(issueRows()).toHaveLength(30);
  expect(numbers()).toEqual(["1", "2", "3", "4", "5", "…", "14"]);
  await user.click(nav.getByRole("button", { name: "跳至第 6 页" }));
  expect(numbers()).toEqual(["1", "…", "5", "6", "7", "…", "14"]);
  expect(screen.getByText("151–180 / 404 条")).toBeVisible();
  await user.click(nav.getByRole("button", { name: "下一页" }));
  expect(numbers()).toEqual(["1", "…", "6", "7", "8", "…", "14"]);
  await user.click(nav.getByRole("button", { name: "上一页" }));
  expect(nav.getByRole("button", { name: "第 6 页" })).toHaveAttribute("aria-current", "page");
  const settings = screen.getByRole("button", { name: "分页设置" });
  expect(screen.queryByRole("spinbutton")).not.toBeInTheDocument();
  await user.click(settings);
  const jump = screen.getByRole("spinbutton");
  await user.type(jump, "15{Enter}");
  expect(jump).toBeInvalid();
  await user.clear(jump);
  await user.type(jump, "14{Enter}");
  expect(numbers()).toEqual(["1", "…", "10", "11", "12", "13", "14"]);
  expect(issueRows()).toHaveLength(14);
  expect(screen.queryByRole("spinbutton")).not.toBeInTheDocument();
  await user.click(settings);
  await user.click(screen.getByRole("radio", { name: "50" }));
  expect(screen.getByText("1–50 / 404 条")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "全部 404" }));
  expect(issueRows()).toHaveLength(50);
  expect(window.localStorage.getItem(SCION_PAGE_SIZE_STORAGE_KEY)).toBe("50");
});

it("combines issue filters by IDs and actual handoffs, clears individual conditions, and sorts across groups", async () => {
  const user = userEvent.setup();
  const shared = {
    author: "a1",
    actor_display_names: { a1: "小明", u1: "小红" },
    assignees: ["u1", "u2"],
    labels: ["UI", "all"],
    milestone: 3,
    milestone_title: "Beta",
    priority: "high",
    difficulty: "easy",
  };
  showIssueList([
    { ...issueSample[0], ...shared, created_at_ms: 20, comments: 3 },
    { ...issueSample[1], ...shared, is_handoff: true, created_at_ms: 10, comments: 5 },
    { ...issueSample[2], author: "a2", is_handoff: true, created_at_ms: 30 },
    { ...issueSample[16], ...shared, is_handoff: true },
  ]);
  const choose = async (label: string, value: string) => {
    await user.click(screen.getByRole("combobox", { name: label }));
    await user.click(screen.getByRole("option", { name: value }));
  };
  expect(issueRows()[0]).toBe("#3 Task 3");
  await user.click(screen.getByRole("button", { name: "筛选" }));
  await choose("作者", "小明");
  await choose("负责人", "小红");
  await choose("标记", "all");
  await choose("里程碑", "Beta");
  await choose("优先级", "高");
  await choose("难度", "简单");
  await user.click(screen.getByRole("switch", { name: "仅交接单" }));
  await user.keyboard("{Escape}");
  expect(issueRows()).toEqual(["#2 Task 2"]);
  expect(screen.getByRole("button", { name: "已关闭 1" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "移除仅交接单" }));
  expect(issueRows()).toEqual(["#1 Task 1", "#2 Task 2"]);
  await choose("议题排序", "评论最多");
  expect(issueRows()[0]).toBe("#2 Task 2");
  await user.click(screen.getByRole("button", { name: "清除筛选" }));
  await choose("议题分组", "不分组");
  expect(issueRows()).toHaveLength(3);
  expect(screen.queryByRole("heading")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "筛选" }));
  await choose("难度", "无");
  await user.keyboard("{Escape}");
  expect(issueRows()).toEqual(["#3 Task 3"]);
});

it("searches issue bodies across states and limits results to the current board", async () => {
  const user = userEvent.setup();
  vi.mocked(searchScionIssues).mockResolvedValueOnce({ issues: [{ number: 29 }, { number: 123 }], truncated: false });
  showIssueList(issueSample);
  await user.type(screen.getByRole("textbox", { name: t("scionIssueSearch") }), "正文");
  await user.click(await screen.findByRole("button", { name: "查看全部 1 条匹配议题" }));
  expect(issueRows()).toEqual(["#29 Task 29"]);
  await user.click(screen.getByRole("button", { name: "清除搜索" }));
  expect(issueRows()).toHaveLength(29);
});

it("keeps title matches and the query when body search fails, and retries in place", async () => {
  const user = userEvent.setup();
  vi.mocked(searchScionIssues)
    .mockRejectedValueOnce(new Error("Offline"))
    .mockResolvedValueOnce({ issues: [{ number: 2 }], truncated: false });
  showIssueList(issueSample.slice(0, 3));
  const input = screen.getByRole("textbox", { name: t("scionIssueSearch") });
  await user.type(input, "Task 1");
  expect(await screen.findByRole("alert")).toHaveTextContent(t("scionSearchFailed"));
  expect(issueRows()).toEqual(["#1 Task 1"]);
  await user.click(screen.getByRole("button", { name: t("retry") }));
  expect(await screen.findByRole("button", { name: "#2 Task 2" })).toBeVisible();
  expect(input).toHaveValue("Task 1");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});

it("opens issue details and posts a comment, retaining the draft if the request fails", async () => {
  vi.mocked(postScionIssueComment)
    .mockRejectedValueOnce(new Error("Scion unavailable"))
    .mockResolvedValueOnce({ id: 8, author: "jialu", body: "已核对交付" });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks room={room} tasks={[]} t={t} onRefresh={() => {}} refreshing={false} loading={false} error="" />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  const title = await screen.findByRole("button", { name: "#7 历史交付" });
  await user.click(title);
  const dialog = within(screen.getByRole("dialog", { name: "历史交付" }));
  expect(await dialog.findByText("核对已交付文件")).toBeVisible();
  expect(dialog.queryByText("流程待批准")).not.toBeInTheDocument();
  expect(dialog.getByText("Ready for QA")).toBeVisible();
  expect(dialog.getByRole("link", { name: t("scionOpenMenu") })).toHaveAttribute(
    "href",
    "https://scion.opencsg.com/acme/demo/issues/7",
  );
  const input = dialog.getByRole("textbox", { name: t("scionWriteComment") });
  const submit = dialog.getByRole("button", { name: t("scionPostComment") });
  expect(submit).toBeDisabled();
  await user.type(input, " 已核对交付 ");
  vi.mocked(scionIssue).mockRejectedValueOnce(new Error("Could not check Scion"));
  await user.click(submit);
  expect(await dialog.findByText(t("scionCommentFailed"))).toBeVisible();
  expect(await dialog.findByText(t("scionIssueLoadFailed"))).toBeVisible();
  expect(input).toHaveValue(" 已核对交付 ");
  expect(submit).toBeDisabled();
  await user.click(dialog.getByRole("button", { name: t("retry") }));
  await waitFor(() => expect(submit).toBeEnabled());
  await user.click(submit);
  expect(await dialog.findByText("已核对交付")).toBeVisible();
  expect(input).toHaveValue("");
  expect(postScionIssueComment).toHaveBeenCalledTimes(2);
  expect(postScionIssueComment).toHaveBeenLastCalledWith("r", 7, "已核对交付");
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.getByRole("button", { name: "#7 历史交付" })).toHaveFocus());
});

it("uses the current Agent name for delegated Scion issue authors, comments and claims", async () => {
  const subject = "agent:8ee7b1";
  const claim = { stage: "test", agent_id: subject, agent_name: "agent-dev", last_progress: "核对格式" };
  const issue = {
    number: 23,
    layer: 0,
    critical: false,
    title: "验收",
    state: "open",
    board_lane: "in_progress",
    author: subject,
    actor_display_names: { [subject]: "协作验收员" },
    claim,
  };
  vi.mocked(scionGraph).mockResolvedValueOnce({ nodes: [issue], truncated: false });
  const previous = vi.mocked(scionIssue).getMockImplementation();
  vi.mocked(scionIssue)
    .mockReset()
    .mockResolvedValue({
      ...issue,
      comment_list: [{ id: 17, body: "验收通过", author: subject }],
      workspace_attachments: [
        {
          id: "data",
          name: "measurements.csv",
          kind: "file",
          media_type: "text/csv",
          size_bytes: 8,
          sha256: "sha",
          created_at: "",
          download_url: "/api/v1/attachments/data",
        },
      ],
    });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks room={room} tasks={[]} t={t} onRefresh={() => {}} refreshing={false} loading={false} error="" />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  const row = await screen.findByRole("button", { name: "#23 验收" });
  expect(within(row).getByText("协作验收员")).toBeVisible();
  await user.click(row);
  const dialog = await screen.findByRole("dialog", { name: "验收" });
  const comments = await within(dialog).findByRole("region", { name: t("scionComments") });
  expect(within(comments).getByText("协作验收员")).toBeVisible();
  expect(within(dialog).queryByText(subject)).not.toBeInTheDocument();
  expect(within(dialog).getByRole("link", { name: "measurements.csv" })).toHaveAttribute(
    "download",
    "measurements.csv",
  );
  vi.mocked(scionIssue).mockReset();
  if (previous) vi.mocked(scionIssue).mockImplementation(previous);
});

it.each(["autonomous", "free"])("uses native issue stages and filters in a %s workspace", async (type) => {
  const issue = {
    layer: 0,
    number: 1,
    critical: false,
    title: "已提交",
    board_lane: "ready",
    state: "open",
    workspace_commit: "c1",
  };
  const nodes = [
    issue,
    {
      ...issue,
      number: 2,
      title: "测试文件",
      claim: { stage: "test", agent_name: "Alice", last_progress: "核对格式" },
    },
    {
      ...issue,
      number: 3,
      layer: 1,
      title: "等待文件",
      board_lane: "blocked",
      relations: [{ kind: "blocked_by", number: 2, state: "open" }],
    },
  ];
  if (type === "free") vi.mocked(scionGraph).mockResolvedValueOnce({ nodes, truncated: false });
  else vi.mocked(scionBoard).mockResolvedValueOnce(nodes);
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type: type === "free" ? "free" : "autonomous", is_direct: type === "free" }}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );
  expect(await screen.findByText("测试")).toBeVisible();
  expect(screen.getByRole("heading", { name: /待验收/ })).toBeVisible();
  expect(screen.getByRole("button", { name: /全部 3/ })).toBeVisible();
  expect(screen.getByRole("button", { name: "未关闭 3", pressed: true })).toBeVisible();
  expect(screen.getByRole("heading", { name: /受阻 1/ })).toBeVisible();
  expect(screen.getByText("依赖 #2")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "已关闭 0" }));
  expect(screen.queryByText("测试文件")).not.toBeInTheDocument();
  expect(screen.getByText(t("scionNoMatch"))).toBeVisible();
  await user.click(screen.getByRole("button", { name: "全部 3" }));
  expect(screen.getByText("测试文件")).toBeVisible();
});

it("renders the flow DAG, opens stage issue details to comment, and approves a review stage", async () => {
  const initialFlow = {
    kind: "pyramid" as const,
    stages: [
      {
        id: "s1",
        title: "统筹拆解",
        owner: "u-lead",
        owner_name: "统筹者",
        human_review: true,
        status: "review" as const,
        issue: 7,
        path: "plan.md",
        commit: "abcdef0123",
      },
      {
        id: "s2",
        title: "前端实现",
        owner: "u-dev",
        owner_name: "开发者",
        depends_on: ["s1"],
        status: "waiting" as const,
      },
      {
        id: "s3",
        title: "后端实现",
        owner: "u-qa",
        owner_name: "测试员",
        depends_on: ["s1"],
        status: "waiting" as const,
      },
      {
        id: "s4",
        title: "汇总验收",
        owner: "u-lead",
        owner_name: "统筹者",
        depends_on: ["s2", "s3"],
        human_review: true,
        status: "waiting" as const,
      },
    ],
  };
  const approvedFlow = {
    ...initialFlow,
    stages: initialFlow.stages.map((stage) =>
      stage.id === "s1"
        ? { ...stage, approved: true, status: "done" as const }
        : stage.id === "s2" || stage.id === "s3"
          ? { ...stage, status: "ready" as const }
          : stage,
    ),
  };
  vi.mocked(roomFlow).mockResolvedValue(initialFlow);
  vi.mocked(approveFlowStage).mockResolvedValueOnce(approvedFlow);
  vi.mocked(postScionIssueComment).mockResolvedValueOnce({ id: 9, author: "jialu", body: "拆解清晰" });

  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type: "scion", flow: initialFlow }}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );

  expect(screen.getByText("0 / 4 个环节已完成")).toBeVisible();
  expect(screen.getByText(t("flowPyramid"))).toBeVisible();

  // Clicking a DAG node with a linked issue opens the Scion issue & comment dialog.
  const stageNode = screen.getByRole("button", { name: /统筹拆解.*#7/ });
  await user.click(stageNode);
  const dialog = within(screen.getByRole("dialog", { name: "历史交付" }));
  expect(await dialog.findByText("核对已交付文件")).toBeVisible();
  expect(dialog.getByRole("status")).toHaveTextContent("流程待批准");
  expect(dialog.getByRole("status")).toHaveTextContent("「流程」页的「等待您验收」中点击此环节的「批准」");
  await user.type(dialog.getByRole("textbox", { name: t("scionWriteComment") }), "拆解清晰");
  await user.click(dialog.getByRole("button", { name: t("scionPostComment") }));
  expect(await dialog.findByText("拆解清晰")).toBeVisible();
  await user.keyboard("{Escape}");

  // Preview the delivered file inline and approve the human review gate.
  await user.click(screen.getByRole("button", { name: t("flowViewDelivery") }));
  expect(await screen.findByText("checkpoint text")).toBeVisible();
  await user.click(screen.getByRole("button", { name: t("flowApprove") }));
  await waitFor(() => expect(approveFlowStage).toHaveBeenCalledWith("r", "s1"));
  expect(await screen.findByText("1 / 4 个环节已完成")).toBeVisible();
  await user.click(screen.getByRole("button", { name: /统筹拆解.*#7/ }));
  expect(within(screen.getByRole("dialog")).queryByText("流程待批准")).not.toBeInTheDocument();
});

it("keeps flow approval pending when an issue in the repository list is marked accepted", async () => {
  const issue: ScionIssue = {
    number: 7,
    title: "交付草案",
    state: "open",
    board_lane: "review",
    layer: 0,
    critical: false,
  };
  const flow = {
    kind: "linear" as const,
    stages: [
      { id: "draft", title: "草案", owner: "dev", issue: 7, human_review: true, status: "review" as const },
      { id: "next", title: "下一步", owner: "qa", depends_on: ["draft"], status: "waiting" as const },
    ],
  };
  const accepted = { ...issue, test_status: "done" as const };
  // The flow tab can have a stale snapshot when the issue dialog opens.
  const initialFlow = {
    ...flow,
    stages: flow.stages.map((stage) => (stage.id === "draft" ? { ...stage, status: "active" as const } : stage)),
  };
  vi.mocked(roomFlow).mockResolvedValueOnce(initialFlow).mockResolvedValueOnce(flow).mockResolvedValueOnce(flow);
  vi.mocked(scionGraph).mockResolvedValueOnce({ nodes: [issue], truncated: false });
  vi.mocked(scionIssue).mockResolvedValueOnce(issue).mockResolvedValueOnce(accepted);
  vi.mocked(updateScionIssue).mockResolvedValueOnce(accepted);
  const approvalsBefore = vi.mocked(approveFlowStage).mock.calls.length;
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type: "scion", flow: initialFlow }}
        tasks={[]}
        t={t}
        loading={false}
        refreshing={false}
        error=""
        onRefresh={() => {}}
      />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  await user.click(await screen.findByRole("button", { name: "#7 交付草案" }));
  const dialog = within(screen.getByRole("dialog", { name: "交付草案" }));
  const statusPicker = await dialog.findByRole("combobox", { name: t("scionIssueTestStatus") });
  expect(await dialog.findByText("流程待批准")).toBeVisible();
  await user.click(statusPicker);
  await user.click(screen.getByRole("option", { name: t("scionIssueAccepted") }));
  await waitFor(() => expect(statusPicker).toHaveTextContent("已验收"));
  expect(updateScionIssue).toHaveBeenLastCalledWith("r", 7, { test_status: "done" });
  expect(dialog.getByText("流程待批准")).toBeVisible();
  expect(approveFlowStage).toHaveBeenCalledTimes(approvalsBefore);
});

it("previews typed Markdown without submitting or changing the draft", async () => {
  const user = userEvent.setup();
  const postsBefore = vi.mocked(postScionIssueComment).mock.calls.length;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks room={room} tasks={[]} t={t} loading={false} refreshing={false} error="" onRefresh={() => {}} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  await user.click(await screen.findByRole("button", { name: "#7 历史交付" }));
  const dialog = within(screen.getByRole("dialog"));
  const input = await dialog.findByRole("textbox", { name: t("scionWriteComment") });
  await user.type(input, "**Ready**");
  await user.click(dialog.getByRole("radio", { name: t("workspacePreviewPreviewTab") }));
  expect(dialog.getByText("Ready", { selector: "strong" })).toBeVisible();
  await user.click(dialog.getByRole("radio", { name: t("scionCommentWriteTab") }));
  expect(input).toHaveValue("**Ready**");
  expect(postScionIssueComment).toHaveBeenCalledTimes(postsBefore);
});

it("lets a user quote a comment and explicitly mention a room Agent in the reply", async () => {
  vi.mocked(postScionIssueComment).mockResolvedValueOnce({ id: 9, author: "me", body: "@QA Please review" });
  const user = userEvent.setup();
  const qa = { id: "qa", name: "QA", role: "worker" };
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type: "scion", members: ["qa"] }}
        usersById={new Map([["qa", qa]])}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "#7 历史交付" }));
  const dialog = within(screen.getByRole("dialog", { name: "历史交付" }));
  await user.click(await dialog.findByRole("button", { name: t("scionQuoteReply", { name: "dev" }) }));
  const input = dialog.getByRole("textbox", { name: t("scionWriteComment") });
  expect(dialog.getByText(t("scionReplyingTo", { name: "dev" }))).toBeVisible();
  expect(input).toHaveFocus();
  await user.type(input, "@q");
  expect(await dialog.findByRole("option", { name: /QA/ })).toBeVisible();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(input).toHaveValue("@QA "));
  await user.type(input, "Please review");
  await user.click(dialog.getByRole("radio", { name: t("workspacePreviewPreviewTab") }));
  expect(input).not.toBeVisible();
  expect(dialog.getByText("@QA Please review", { selector: "p" })).toBeVisible();
  await user.click(dialog.getByRole("radio", { name: t("scionCommentWriteTab") }));
  expect(input).toHaveValue("@QA Please review");
  await user.click(input);
  await user.keyboard("{Meta>}{Enter}{/Meta}");
  await waitFor(() => expect(postScionIssueComment).toHaveBeenLastCalledWith("r", 7, "@QA Please review", ["qa"], 7));
  expect(await dialog.findByText("@QA Please review")).toBeVisible();
});

it("shows the assigned Agent and live status on linked issue cards and retains dependencies while searching", async () => {
  const user = userEvent.setup();
  const input: ScionIssue[] = [
    {
      number: 11,
      layer: 0,
      critical: false,
      title: "Collect sources",
      kind: "task",
      state: "closed",
      board_lane: "completed",
      workspace_owner: "Researcher",
    },
    {
      number: 12,
      layer: 1,
      critical: false,
      title: "Verify sources",
      state: "open",
      board_lane: "in_progress",
      kind: "bug",
      claim: { agent_name: "Verifier", last_progress: "Checking" },
      relations: [{ kind: "blocked_by", number: 11, state: "closed" }],
    },
    {
      number: 13,
      layer: 0,
      critical: false,
      title: "Separate request",
      state: "open",
      board_lane: "ready",
      parent_number: 11,
    },
  ];
  vi.mocked(scionGraph).mockResolvedValueOnce({ nodes: input, truncated: false });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type: "scion" }}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByText(t("scionDependencyView")));
  const graph = screen.getByRole("group", { name: t("scionDependencyView") });
  expect(within(graph).getByRole("button", { name: /Collect sources, Researcher/ })).toBeVisible();
  const current = within(graph).getByRole("button", { name: /Verify sources, Verifier/ });
  expect(current).toHaveTextContent(t("scionActive"));
  expect(graph.querySelectorAll("path[marker-end]")).toHaveLength(1);
  await user.type(screen.getByRole("textbox", { name: t("scionIssueSearch") }), "#12");
  expect(within(graph).getAllByRole("button")).toHaveLength(2);
  expect(graph.querySelectorAll("path[marker-end]")).toHaveLength(1);
  await user.click(current);
  expect(await screen.findByRole("dialog")).toBeVisible();
});

it("draws repository edges without per-issue relations and separates unconnected issues", async () => {
  const user = userEvent.setup();
  vi.mocked(scionGraph).mockResolvedValueOnce({
    nodes: [20, 21, 22, 23].map((number) => ({
      number,
      title: `Task ${number}`,
      state: "open",
      board_lane: "ready",
      critical: false,
      layer: number === 21 || number === 22 ? 1 : 0,
    })),
    edges: [
      { from: 20, to: 21, from_repo: "user/acme/demo", kind: "blocked_by", critical: true },
      { from: 20, to: 22, kind: "blocked_by" },
    ],
    truncated: false,
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks
        room={{ ...room, type: "scion" }}
        tasks={[]}
        t={t}
        onRefresh={() => {}}
        refreshing={false}
        loading={false}
        error=""
      />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByText(t("scionDependencyView")));
  const graph = screen.getByRole("group", { name: t("scionDependencyView") });
  expect(within(graph).getByText(t("scionLayer", { n: 1 }))).toBeVisible();
  expect(within(graph).getByText(t("scionUnconnectedIssues", { count: 1 }))).toBeVisible();
  expect(graph.querySelectorAll("path[data-critical]")).toHaveLength(1);
  await user.hover(within(graph).getByText("#20"));
  expect(graph.querySelectorAll("path[data-highlighted]")).toHaveLength(2);
  await user.type(screen.getByRole("textbox", { name: t("scionIssueSearch") }), "#21");
  expect(within(graph).getAllByRole("button")).toHaveLength(2);
  expect(within(graph).getByRole("button", { name: /Task 20/ })).toBeVisible();
  expect(graph.querySelectorAll("path[marker-end]")).toHaveLength(1);
});

it("restores the issue list offset after opening details even if hidden content reflows", async () => {
  const user = userEvent.setup();
  const issue = issueSample[0];
  const openIssue = vi.fn();
  const view = (detail: boolean) => (
    <ScionContext.Provider
      value={{
        openIssue,
        cite: vi.fn(),
        selected: () => false,
        receipt: () => null,
        detail: detail ? <div /> : undefined,
      }}
    >
      <ScionIssueList
        groups={new Map([["Open", [issue]]])}
        epicTitles={new Map()}
        group="state"
        onSelect={openIssue}
        t={t}
      />
    </ScionContext.Provider>
  );
  const { rerender } = render(view(false));
  const row = screen.getByRole("button", { name: "#1 Task 1" });
  const list = row.closest("section")!.parentElement!;
  list.scrollTop = 405;
  await user.click(row);
  expect(openIssue).toHaveBeenCalledWith(issue, row);
  rerender(view(true));
  list.scrollTop = 0;
  rerender(view(false));
  expect(list.scrollTop).toBe(405);
});

it("moves by issue rather than reference, including across pages and repeated owners", async () => {
  const user = userEvent.setup();
  window.localStorage.setItem(SCION_PAGE_SIZE_STORAGE_KEY, "10");
  const items = issueSample.slice(0, 12).reverse();
  const publish = vi.fn();
  const openIssue = vi.fn();
  const view = (number?: number, nodes = items) => (
    <ScionContext.Provider
      value={{
        openIssue,
        cite: vi.fn(),
        selected: () => false,
        receipt: () => null,
        detail: number ? <div /> : undefined,
        listIssueNumber: number,
        setIssueNavigation: publish,
      }}
    >
      <ScionIssueList
        groups={
          new Map([
            ["A", nodes.slice(0, 10)],
            ["B", nodes.slice(9)],
          ])
        }
        epicTitles={new Map()}
        group="agent"
        onSelect={openIssue}
        t={t}
      />
    </ScionContext.Provider>
  );
  const { rerender } = render(view());
  const row = (n: number) => screen.getAllByRole("button", { name: "#" + n + " Task " + n })[0];
  row(4).focus();
  await user.keyboard("{ArrowDown}");
  expect(row(3)).toHaveFocus();
  await user.keyboard("{ArrowDown}");
  expect(row(2)).toHaveFocus();
  await user.keyboard("{ArrowUp}");
  expect(row(3)).toHaveFocus();
  await user.keyboard("{Enter}");
  expect(openIssue).toHaveBeenCalledWith(items[9], row(3));
  rerender(view(3));
  expect(publish).toHaveBeenLastCalledWith(
    expect.objectContaining({ index: 9, total: 12, next: expect.objectContaining({ number: 2 }) }),
  );
  rerender(view(2));
  rerender(view());
  expect(row(2)).toHaveFocus();
  expect(row(2)).toHaveAttribute("aria-current", "true");
  await user.keyboard("{Tab}");
  expect(screen.getByRole("button", { name: t("scionCite") + " #2" })).toHaveFocus();
  rerender(view(1));
  expect(publish).toHaveBeenLastCalledWith(expect.objectContaining({ index: 11, next: undefined }));
  rerender(view(1, items.slice(0, 11)));
  expect(publish).toHaveBeenLastCalledWith(
    expect.objectContaining({ index: -1, next: undefined, previous: undefined }),
  );
});

it("protects the issue dialog comment editor and allows Escape only when empty", async () => {
  const user = userEvent.setup();
  const onClose = vi.fn(),
    onNavigate = vi.fn();
  const issue = issueSample[0];
  vi.mocked(scionIssue).mockResolvedValueOnce(issue);
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionIssueDetail
        issue={issue}
        room={room.id}
        repository="demo/test"
        trigger={document.createElement("button")}
        url="https://example.org"
        t={t}
        navigation={{ number: issue.number, index: 0, total: 2, next: issueSample[1] }}
        onNavigate={onNavigate}
        onClose={onClose}
      />
    </QueryClientProvider>,
  );
  const input = await screen.findByRole("textbox", { name: t("scionWriteComment") });
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("button", { name: t("close") })).toBeEnabled();
  const next = dialog.getByRole("button", { name: t("scionNextIssue") });
  expect(screen.getByRole("button", { name: t("scionPreviousIssue") })).toBeDisabled();
  await user.click(next);
  expect(onNavigate).toHaveBeenCalledWith(issueSample[1]);
  await user.click(input);
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  await user.type(input, "草稿{Escape}");
  expect(input).toHaveValue("草稿");
  expect(next).toBeDisabled();
  expect(onClose).not.toHaveBeenCalled();
  await user.clear(input);
  await user.keyboard("{Escape}");
  expect(onClose).toHaveBeenCalledTimes(1);
});
