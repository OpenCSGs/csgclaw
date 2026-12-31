import { clearTestComposerDrafts } from "../helpers/composerDrafts";
import { getComposerDraft, saveComposerDraft, startTaskDraftKey } from "@/shared/storage/composerDrafts";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createQueryWrapper } from "../helpers/queryClient";
import { fetchConversationResourceBatch, matchAgentSkillShorthand } from "@/api/agentResources";
import { MemoryRouter, useLocation } from "react-router-dom";
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import { useWorkspaceDialogs } from "@/hooks/workspace/useWorkspaceDialogs";
import { sendMessageRequest } from "@/api/im";
import { transcribeAgentAudio } from "@/api/speechRecognition";
import {
  beginScionLogin,
  createAppResource,
  fetchAppDefinitions,
  fetchAppResource,
  fetchAppResources,
  type AppInstallation,
} from "@/api/apps";
import { scionRepositories } from "@/api/scionRooms";
import { fetchWorkspaceDirectory } from "@/api/chatFiles";
import { StartTaskPage } from "@/pages/StartTaskPage/StartTaskPage";
import type { IMConversation, LocaleCode } from "@/models/conversations";
import { createTranslator } from "@/shared/i18n";
import { createDriveDirectory, getDriveChildFolderCounts, listDriveFiles } from "@/api/driveFiles";
import { getMissingDriveDirectories, getPersonalDrive } from "@/api/driveWorkspace";
import { fetchRelayCatalog } from "@/api/relay";
import { cloudAgentFixture } from "../helpers/cloudAgentFixture";
import {
  CLOUD_AGENTS_STORAGE_KEY,
  CLOUD_ATTACHMENT_CONSENT_STORAGE_KEY,
  CLOUD_SEND_CONSENT_STORAGE_KEY,
  DRIVE_SHOW_HIDDEN_PREFIX,
  PINNED_ENTITIES_STORAGE_KEY,
  TASK_DIRECTORIES_STORAGE_KEY,
  TASK_EXAMPLES_HIDDEN_STORAGE_KEY,
} from "@/shared/storage/keys";

afterEach(clearTestComposerDrafts);

vi.mock("@/api/agents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/agents")>()),
  listServerDirectories: vi.fn(async (path: string) => ({ path, parent: "", directories: [] })),
}));
vi.mock("@/api/chatFiles", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/chatFiles")>()),
  fetchWorkspaceDirectory: vi.fn().mockResolvedValue({ entries: [] }),
}));
vi.mock("@/api/scionRegistry", () => ({
  listScionAgents: vi.fn().mockResolvedValue({
    owner: "alice",
    agents: [
      {
        agent_id: "remote-dev",
        local_id: "worker",
        canonical_name: "acme/dev",
        display_name: "Remote Developer",
        created_by: "bob",
        favorite: true,
        description: "",
        version_detail: {},
        intake: { state: "accepting" },
        capacity: { online_workers: 1, schedulable_slots: 1 },
        repo_scope_policy: { mode: "selected_repos", repos: [{ repo: "acme/demo" }] },
      },
      {
        agent_id: "registry-only",
        canonical_name: "acme/other",
        display_name: "Registry Only",
        created_by: "bob",
        favorite: false,
        description: "",
        version_detail: {},
        intake: { state: "accepting" },
        capacity: { online_workers: 1, schedulable_slots: 1 },
        repo_scope_policy: { mode: "namespace_all" },
      },
    ],
  }),
}));
vi.mock("@/api/scionRooms", () => ({
  scionRepositories: vi
    .fn()
    .mockResolvedValue({ repos: ["acme/demo", "other/project"], truncated: false, owner: "alice" }),
}));
vi.mock("@/api/apps", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/apps")>()),
  beginScionLogin: vi.fn(),
  createAppResource: vi.fn(),
  fetchAppDefinitions: vi.fn(),
  fetchAppResource: vi.fn(),
  fetchAppResources: vi.fn(),
}));
vi.mock("@/api/agentResources", () => ({
  fetchConversationResourceBatch: vi.fn(),
  matchAgentSkillShorthand: vi.fn().mockResolvedValue(""),
}));
vi.mock("@/api/driveFiles", () => ({
  createDriveDirectory: vi.fn(),
  listDriveFiles: vi.fn(),
  getDriveChildFolderCounts: vi.fn().mockResolvedValue({}),
}));
vi.mock("@/api/driveWorkspace", async (load) => ({
  ...(await load<typeof import("@/api/driveWorkspace")>()),
  getMissingDriveDirectories: vi.fn().mockResolvedValue([]),
  getPersonalDrive: vi.fn().mockResolvedValue({
    drive_id: "personal-alice",
    legacy_drive_ids: ["legacy-alice"],
    user_id: "alice",
    mount_point: "/Users/alice/CSGDrive/opencsg-stg/alice",
  }),
}));
vi.mock("@/api/relay", () => ({ fetchRelayCatalog: vi.fn().mockResolvedValue([]) }));
vi.mock("@/api/im", () => ({ sendMessageRequest: vi.fn() }));
vi.mock("@/api/speechRecognition", () => ({ transcribeAgentAudio: vi.fn() }));
const room: IMConversation = {
  id: "task-1",
  title: "Task",
  is_direct: true,
  members: ["user-admin", "manager"],
  messages: [],
};
function DialogButtons() {
  const { openSettings, close } = useWorkspaceDialogs();
  return (
    <>
      <button onClick={() => openSettings()}>Open settings</button>
      <button onClick={close}>Close settings</button>
    </>
  );
}
function setup(
  path = "/new",
  model = "test-model",
  options: {
    provider?: string;
    authenticated?: boolean;
    configuration?: { model_provider_id?: string; model_id?: string; workspace_dir?: string };
    managerDirectory?: string;
    teamLead?: string;
    managerDisplayName?: string;
    locale?: LocaleCode;
    workerName?: string;
    delayAgents?: boolean;
    historyState?: unknown;
    onHistoryState?: (state: unknown) => void;
    onRoute?: (path: string) => void;
  } = {},
) {
  const create = vi.fn().mockResolvedValue(room);
  const open = vi.fn();
  const onMessage = vi.fn();
  const onCreateAgent = vi.fn();
  const onCreateTeam = vi.fn();
  const requireAuth = vi.fn(() => options.authenticated ?? true);
  const t = options.locale ? createTranslator(options.locale) : (key: string) => key;
  const controller = {
    ready: true,
    t,
    openAgentSettings: vi.fn(),
    agentViewProps: { authStatuses: { codex: { authenticated: options.authenticated ?? true } } },
    taskEntry: { create, open, onMessage },
    sidebarProps: {
      t,
      locale: options.locale || "zh",
      currentUserID: "user-admin",
      authStatus: { authenticated: options.authenticated ?? false, user_id: "alice" },
      onRequireOpenCSGAuthentication: requireAuth,
      usersById: new Map(),
      workerAgentItems: [
        {
          id: "u-manager",
          name: "Manager",
          display_name: options.managerDisplayName,
          role: "manager",
          user_id: "manager",
          model_config: { model_id: model },
          runtime_kind: "codex",
          runtime_options: { local_workspace_dir: options.managerDirectory },
        },
        {
          id: "u-worker",
          name: options.workerName || "Worker",
          role: "worker",
          description: "Database maintenance",
          user_id: "worker",
          model_id: model,
          model_provider_id: options.provider,
          runtime_kind: "codex",
        },
        { id: "u-outsider", name: "Outside team", user_id: "outsider", model_id: model },
      ],
      teams: [
        { id: "team-1", title: "Team", lead_agent_id: options.teamLead ?? "u-manager", member_agent_ids: ["u-worker"] },
      ],
      onCreateAgent,
      onCreateCustomAgent: onCreateAgent,
      onCreateTeam,
      onOpenCreateTeam: vi.fn(),
      onSelectAgent: vi.fn(),
    },
  } as unknown as WorkspaceController;
  function HistoryState() {
    const location = useLocation();
    options.onHistoryState?.(location.state);
    options.onRoute?.(location.pathname + location.search);
    return null;
  }
  function renderPage(loaded: boolean) {
    return (
      <MemoryRouter
        initialEntries={[
          {
            pathname: path.split("?")[0],
            search: path.includes("?") ? `?${path.split("?")[1]}` : "",
            state: options.historyState ?? { configuration: options.configuration },
          },
        ]}
      >
        <WorkspaceControllerProvider
          controller={
            loaded
              ? controller
              : ({
                  ...controller,
                  sidebarProps: { ...controller.sidebarProps!, workerAgentItems: [] },
                } as WorkspaceController)
          }
        >
          <StartTaskPage />
          <DialogButtons />
          <HistoryState />
        </WorkspaceControllerProvider>
      </MemoryRouter>
    );
  }
  const view = render(renderPage(!options.delayAgents), { wrapper: createQueryWrapper().wrapper });
  return {
    create,
    open,
    onMessage,
    onCreateAgent,
    onCreateTeam,
    requireAuth,
    unmount: view.unmount,
    container: view.container,
    loadAgents: () => view.rerender(renderPage(true)),
  };
}

describe("task example visibility", () => {
  beforeEach(() => {
    localStorage.removeItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY);
    sessionStorage.removeItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY);
  });
  afterEach(() => {
    localStorage.removeItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY);
    sessionStorage.removeItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY);
  });

  it("keeps dismissal in the current tab and restores examples in a new session", () => {
    const first = setup();
    fireEvent.click(screen.getByRole("button", { name: "iaStartExamplesHide" }));
    expect(screen.queryByRole("button", { name: "iaStartExamplesHide" })).not.toBeInTheDocument();
    first.unmount();

    const sameTab = setup();
    expect(screen.queryByRole("button", { name: "iaStartExamplesHide" })).not.toBeInTheDocument();
    sameTab.unmount();

    sessionStorage.removeItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY);
    setup();
    expect(screen.getByRole("button", { name: "iaStartExamplesHide" })).toBeVisible();
  });

  it("ignores a dismissal saved permanently by older versions", () => {
    localStorage.setItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY, "true");
    setup();
    expect(screen.getByRole("button", { name: "iaStartExamplesHide" })).toBeVisible();
  });
});

describe("task presets", () => {
  beforeEach(() => {
    sessionStorage.removeItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY);
    vi.mocked(sendMessageRequest)
      .mockReset()
      .mockResolvedValue({} as never);
  });

  it.each([
    ["/new", "knowledgeCard", "把资料变成易懂图文知识卡", "咖啡冲煮入门", ["manager"]],
    ["/new?agent=u-worker", "meetingNotes", "编写项目会议纪要模板", "版本上线复盘会", ["worker"]],
    ["/new", "aiTrends", "生成“近一年 AI 趋势”情报简报式PPT", "近 12 个月", ["manager"]],
    ["/new?team=team-1", "members", "查看协作空间成员并列出职责", "不要推测或编造", ["manager", "worker"]],
    ["/new?team=team-1", "research", "调研 Agent 落地现状", "\n1.产品与厂商", ["manager", "worker"]],
    ["/new?team=team-1", "review", "公告改动评审", "\n“我们很高兴地宣布", ["manager", "worker"]],
  ] as const)("starts %s with the full %s preset", async (path, key, title, content, members) => {
    const { create, open } = setup(path, "test-model", { locale: "zh" });
    const prompt = createTranslator("zh")(`iaStartExample_${key}_prompt`);
    const user = userEvent.setup();

    expect(create).not.toHaveBeenCalled();
    if (path.includes("team=")) {
      await user.click(screen.getByRole("combobox", { name: createTranslator("zh")("scionRepo") }));
      await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    }
    await user.click(screen.getByRole("button", { name: title }));

    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    window.dispatchEvent(new Event("pagehide"));
    const recipient = path.includes("team=")
      ? "team:team-1"
      : path.includes("agent=")
        ? "agent:u-worker"
        : "agent:u-manager";
    expect(localStorage.getItem(startTaskDraftKey("user-admin", recipient))).toBeNull();
    expect(prompt).toContain(content);
    expect(sendMessageRequest).toHaveBeenCalledWith(expect.objectContaining({ content: prompt }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({ member_ids: members, is_direct: !path.includes("team=") }),
    );
  });

  it.each([
    [
      "/new",
      [
        "Turn materials into a visual knowledge card",
        "Write a project meeting notes template",
        "Create an AI trends briefing presentation",
      ],
      "List workspace members and responsibilities",
    ],
    [
      "/new?team=team-1",
      [
        "List workspace members and responsibilities",
        "Research real-world Agent adoption",
        "Review a launch announcement",
      ],
      "Turn materials into a visual knowledge card",
    ],
  ] as const)("shows localized presets for %s", (path, titles, otherTargetTitle) => {
    setup(path, "test-model", { locale: "en" });
    for (const title of titles) expect(screen.getByRole("button", { name: title })).toBeVisible();
    expect(screen.queryByRole("button", { name: otherTargetTitle })).not.toBeInTheDocument();
  });
});

describe("StartTaskPage task preparation", () => {
  beforeEach(() => vi.mocked(sendMessageRequest).mockReset());
  it("records and inserts speech in two clicks without sending the task", async () => {
    const stopTrack = vi.fn();
    const stream = { getTracks: () => [{ stop: stopTrack }] };
    const getUserMedia = vi.fn().mockResolvedValue(stream);
    vi.stubGlobal(
      "MediaRecorder",
      class {
        static isTypeSupported() {
          return true;
        }
        mimeType = "audio/webm";
        stream = stream;
        state = "inactive";
        ondataavailable: ((event: { data: Blob }) => void) | null = null;
        onstop: (() => void) | null = null;
        start() {
          this.state = "recording";
        }
        stop() {
          this.state = "inactive";
          this.ondataavailable?.({ data: new Blob(["recording"]) });
          this.onstop?.();
        }
      },
    );
    const mediaDevices = Object.getOwnPropertyDescriptor(navigator, "mediaDevices");
    Object.defineProperty(navigator, "mediaDevices", { configurable: true, value: { getUserMedia } });
    vi.mocked(transcribeAgentAudio).mockResolvedValue({ text: "整理会议纪要" });
    const { create, unmount } = setup("/new", "test-model", { locale: "zh" });
    try {
      const user = userEvent.setup();
      const prompt = screen.getByRole("textbox", { name: /描述任务/ });
      fireEvent.change(prompt, { target: { value: "原有草稿" } });
      const speech = screen.getByRole("button", { name: "开始录音" });
      const send = screen.getByRole("button", { name: "开始任务" });
      expect(speech.closest("div")?.nextElementSibling).toContainElement(send);
      await user.click(speech);
      expect(getUserMedia).toHaveBeenCalledWith({ audio: true });
      expect(transcribeAgentAudio).not.toHaveBeenCalled();
      const add = screen.getByRole("button", { name: "添加内容" });
      await user.click(add);
      expect(screen.getByRole("button", { name: "技能" })).toBeDisabled();
      expect(stopTrack).not.toHaveBeenCalled();
      expect(send).toBeDisabled();
      fireEvent.keyDown(prompt, { key: "Enter" });
      expect(create).not.toHaveBeenCalled();
      await user.keyboard("{Escape}");
      await user.click(await screen.findByRole("button", { name: "完成录音并转写" }));
      await waitFor(() => expect(prompt).toHaveValue("原有草稿\n整理会议纪要"));
      expect(transcribeAgentAudio).toHaveBeenCalledWith("u-manager", expect.any(Blob), expect.any(AbortSignal));
      expect(stopTrack).toHaveBeenCalledOnce();
      expect(send).toBeEnabled();
      await user.click(add);
      expect(screen.getByRole("button", { name: "技能" })).toBeEnabled();
      expect(create).not.toHaveBeenCalled();
      expect(sendMessageRequest).not.toHaveBeenCalled();
    } finally {
      unmount();
      vi.unstubAllGlobals();
      if (mediaDevices) Object.defineProperty(navigator, "mediaDevices", mediaDevices);
      else Reflect.deleteProperty(navigator, "mediaDevices");
    }
  });

  it("adds a suggested command before the original draft and waits for explicit send", async () => {
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    const { create } = setup("/new", "test-model", { locale: "zh" });
    const user = userEvent.setup();
    const prompt = screen.getByRole("textbox", { name: /描述任务/ });
    const draft = "我想创建智能体。\n它需要监控 Token 用量。";
    const content = `/创建智能体\n${draft}`;
    fireEvent.change(prompt, { target: { value: draft } });

    await user.click(screen.getByRole("button", { name: "/ 创建智能体" }));
    expect(prompt).toHaveValue(content);
    expect(prompt).toHaveFocus();
    expect(create).not.toHaveBeenCalled();
    expect(sendMessageRequest).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "开始任务" }));
    await waitFor(() => expect(sendMessageRequest).toHaveBeenCalledWith(expect.objectContaining({ content })));
  });

  it("keeps existing text when the start-panel creation template is switched", async () => {
    const { create } = setup("/new", "test-model", { locale: "zh" });
    const user = userEvent.setup();
    const editor = screen.getByRole<HTMLTextAreaElement>("textbox", { name: /描述任务/ });
    fireEvent.change(editor, { target: { value: "保留这条备注" } });

    await user.click(screen.getByRole("button", { name: /这件事交给谁/ }));
    await user.click(screen.getByRole("button", { name: "新建团队" }));
    expect(editor.value).toContain("团队要达成的目标");

    await user.click(screen.getByRole("button", { name: /这件事交给谁/ }));
    await user.click(screen.getByRole("button", { name: "新建智能体" }));
    expect(editor.value).toContain("/创建智能体\n");
    expect(editor.value).toContain("补充：保留这条备注");
    expect(editor.value).not.toContain("团队要达成的目标");
    await waitFor(() => expect(editor).toHaveFocus());
    expect(editor.selectionStart).toBe("/创建智能体\n".length);
    expect(create).not.toHaveBeenCalled();
  });

  it.each(["新建智能体", "新建团队"])("keeps both targets' draft assets when selecting %s", async (action) => {
    const workerKey = startTaskDraftKey("user-admin", "agent:u-worker");
    const managerKey = startTaskDraftKey("user-admin", "agent:u-manager");
    const attachment = (name: string) => ({
      id: name,
      kind: "file" as const,
      name,
      mediaType: "text/plain",
      sizeBytes: 1,
      file: new File(["a"], name, { type: "text/plain" }),
    });
    const workerResources = [{ source: "mcp", id: "worker-search", name: "Worker Search", type: "connector" }];
    const managerResources = [{ source: "mcp", id: "manager-search", name: "Manager Search", type: "connector" }];
    const reference = {
      source: "workspace",
      agent_id: "u-manager",
      path: "notes.md",
      name: "notes.md",
      label: "notes.md",
    };
    const workerDraft = { text: "Worker instruction", resources: workerResources, mentions: [] };
    const managerDraft = {
      text: "Use @notes.md",
      resources: managerResources,
      mentions: [{ start: 4, end: 13, reference }],
    };
    const workerFiles = [attachment("worker.txt")];
    const managerFiles = [attachment("manager.txt")];
    saveComposerDraft(workerKey, workerDraft, workerFiles);
    saveComposerDraft(managerKey, managerDraft, managerFiles);
    setup("/new?agent=u-worker", "test-model", { locale: "zh" });
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /这件事交给谁/ }));
    await user.click(screen.getByRole("button", { name: action }));

    expect(getComposerDraft(workerKey)).toEqual({ content: workerDraft, attachments: workerFiles });
    const saved = getComposerDraft(managerKey);
    const editor = screen.getByRole<HTMLTextAreaElement>("textbox", { name: /描述任务/ });
    expect(editor.value).toContain("Worker instruction\n\nUse @notes.md");
    const start = editor.value.lastIndexOf("@notes.md");
    expect(saved).toEqual({
      content: { text: editor.value, resources: managerResources, mentions: [{ start, end: start + 9, reference }] },
      attachments: managerFiles,
    });

    await user.click(screen.getByRole("button", { name: /这件事交给谁/ }));
    await user.click(screen.getByRole("button", { name: /^Worker/ }));
    expect(editor).toHaveValue(workerDraft.text);
  });

  it("imports the same source instructions only once when switching creation templates", async () => {
    setup("/new?agent=u-worker", "test-model", { locale: "zh" });
    const user = userEvent.setup();
    const editor = screen.getByRole<HTMLTextAreaElement>("textbox", { name: /描述任务/ });
    const choose = async (name: string | RegExp) => {
      await user.click(screen.getByRole("button", { name: /这件事交给谁/ }));
      await user.click(screen.getByRole("button", { name }));
    };
    const instruction = "Worker instructions\n\nInclude usage metrics";
    fireEvent.change(editor, { target: { value: instruction } });
    await choose("新建团队");
    await choose(/^Worker/);
    await choose("新建智能体");
    expect(editor.value).toContain("/创建智能体\n");
    expect(editor.value.split(instruction)).toHaveLength(2);

    await choose(/^Worker/);
    const revised = "Worker instructions\n\nInclude latency metrics";
    fireEvent.change(editor, { target: { value: revised } });
    await choose("新建团队");
    expect(editor.value).toContain(instruction);
    expect(editor.value).toContain(revised);
  });

  it.each(["/Create Agent", "/Create Room"])("removes the %s shortcut in one Backspace", (command) => {
    setup();
    const prompt = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "taskEntryPrompt" });
    fireEvent.change(prompt, { target: { value: `${command}\nKeep this draft.` } });
    prompt.setSelectionRange(command.length + 1, command.length + 1);

    fireEvent.keyDown(prompt, { key: "Backspace" });

    expect(prompt).toHaveValue("Keep this draft.");
    expect(prompt.selectionStart).toBe(0);
  });
  it("localizes the Create Agent shortcut and preserves its command on send", async () => {
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    setup("/new", "test-model", { locale: "en" });
    const user = userEvent.setup();
    const prompt = screen.getByRole("textbox", { name: /describe your task/i });
    fireEvent.change(prompt, { target: { value: "Create an agent to summarize notes." } });

    await user.click(screen.getByRole("button", { name: /\/\s*Create Agent/i }));
    expect(prompt).toHaveValue("/Create Agent\nCreate an agent to summarize notes.");

    await user.click(screen.getByRole("button", { name: "Start task" }));
    await waitFor(() =>
      expect(sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({ content: "/创建智能体\nCreate an agent to summarize notes." }),
      ),
    );
  });
  it("renders and sends the first task on HTTP without crypto.randomUUID", async () => {
    const getRandomValues = globalThis.crypto.getRandomValues.bind(globalThis.crypto);
    vi.stubGlobal("crypto", { getRandomValues });
    try {
      vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
      const { create, open } = setup();
      fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "hello" } });
      fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
      await waitFor(() => expect(open).toHaveBeenCalledWith(room));
      expect(create).toHaveBeenCalledOnce();
      expect(sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({
          content: "hello",
          client_message_id: expect.stringMatching(/^[0-9a-f-]{36}$/),
        }),
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });
  it.each([
    ["/", "u-manager"],
    ["/new?agent=u-worker", "u-worker"],
  ])("opens resource management for the selected agent from %s", async (path, agentID) => {
    vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
      items: [],
      total: 0,
      list_revision: "r",
      has_more: false,
    });
    setup(path);
    const user = userEvent.setup();
    for (const [label, tab] of [
      ["composerResourceSkill", "skills"],
      ["composerResourceConnector", "connectors"],
      ["composerResourceKnowledge", "connectors"],
    ]) {
      await user.click(screen.getByRole("button", { name: "composerAddContent" }));
      await user.click(screen.getByRole("button", { name: label }));
      expect(screen.getByRole("link", { name: "composerResourceManage" })).toHaveAttribute(
        "href",
        `#/agents/${agentID}?tab=${tab}`,
      );
      await user.keyboard("{Escape}");
      await waitFor(() => expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveFocus());
    }
  });

  it("focuses the task prompt when starting a task with the selected agent", () => {
    setup("/new?agent=u-worker");
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveFocus();
  });

  it.each(["opencsg", "codex"])(
    "checks %s authentication for the selected room model before the first prompt",
    async (provider) => {
      const { create, requireAuth } = setup("/new?agent=u-worker", "default-model", {
        authenticated: false,
        provider: "local",
        configuration: { model_provider_id: provider, model_id: "override-model" },
      });
      fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "continue" } });
      fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
      if (provider === "opencsg") expect(requireAuth).toHaveBeenCalledOnce();
      else expect(await screen.findByRole("alert")).toHaveTextContent("authRequired");
      expect(create).not.toHaveBeenCalled();
      expect(sendMessageRequest).not.toHaveBeenCalled();
    },
  );

  it("does not create a session until sending, and preserves the created session and message id on retry", async () => {
    vi.mocked(sendMessageRequest)
      .mockRejectedValueOnce(new Error("network failure"))
      .mockResolvedValueOnce({} as never);
    const { create, open } = setup();
    expect(create).not.toHaveBeenCalled();
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "  检查代码  " } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await screen.findByRole("alert");
    expect(create).toHaveBeenCalledTimes(1);
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({ title: "检查代码", auto_title: true, is_direct: true, member_ids: ["manager"] }),
    );
    expect(open).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("  检查代码  ");
    fireEvent.click(screen.getByRole("button", { name: "retrySend" }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(create).toHaveBeenCalledTimes(1);
    const sends = vi.mocked(sendMessageRequest).mock.calls;
    expect(sends[0][0].client_message_id).toBe(sends[1][0].client_message_id);
  });
  it("localizes an unavailable working directory and clears the error after the prompt changes", async () => {
    const { create } = setup("/new?agent=u-worker", "test-model", { locale: "zh" });
    create.mockRejectedValueOnce({
      status: 400,
      code: "working_directory_unavailable",
      message: "working directory is unavailable",
    });
    const prompt = screen.getByRole("textbox", { name: /描述任务/ });
    fireEvent.change(prompt, { target: { value: "检查目录" } });
    fireEvent.click(screen.getByRole("button", { name: "开始任务" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("工作目录不存在或不可用，请选择一个可访问的目录。");
    fireEvent.change(prompt, { target: { value: "检查目录并修复" } });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
  it("keeps the created-session retry alert while editing the prompt", async () => {
    vi.mocked(sendMessageRequest).mockRejectedValueOnce(new Error("network failure"));
    setup();
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    fireEvent.change(prompt, { target: { value: "hello" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("taskEntryRetryCreated");
    fireEvent.change(prompt, { target: { value: "hello again" } });
    expect(screen.getByRole("alert")).toHaveTextContent("taskEntryRetryCreated");
  });
  it("clears post-creation validation errors on edit without showing the created-session retry state", async () => {
    vi.mocked(sendMessageRequest).mockRejectedValueOnce(new Error("network failure"));
    setup("/new?agent=u-worker");
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    fireEvent.change(prompt, { target: { value: "hello" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("taskEntryRetryCreated");

    fireEvent.change(prompt, { target: { value: "/Create Agent" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    expect(screen.getByRole("alert")).toHaveTextContent("slashManagerOnly");
    expect(screen.getByRole("alert")).not.toHaveTextContent("taskEntryRetryCreated");
    expect(screen.queryByRole("button", { name: "retrySend" })).not.toBeInTheDocument();

    fireEvent.change(prompt, { target: { value: "/Create Agent now" } });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
  it("clears the old directory error when the same path is applied again", async () => {
    const { create } = setup("/new?agent=u-worker", "test-model", {
      locale: "zh",
      configuration: { workspace_dir: "/workspace/project" },
    });
    create.mockRejectedValueOnce({
      status: 400,
      code: "working_directory_unavailable",
      message: "working directory is unavailable",
    });
    const user = userEvent.setup();
    fireEvent.change(screen.getByRole("textbox", { name: /描述任务/ }), { target: { value: "检查目录" } });
    await user.click(screen.getByRole("button", { name: "开始任务" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("工作目录不存在或不可用，请选择一个可访问的目录。");

    await user.click(screen.getByRole("combobox", { name: "工作目录" }));
    await user.click(screen.getByRole("option", { name: "输入路径…" }));
    fireEvent.change(screen.getByRole("textbox", { name: "工作目录路径" }), {
      target: { value: "/workspace/project" },
    });
    await user.click(screen.getByRole("button", { name: "应用" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
  it("stores the accepted first message before opening the conversation", async () => {
    const message = { id: "first", sender_id: "user-admin", content: "hello" };
    vi.mocked(sendMessageRequest).mockResolvedValue(message);
    const { open, onMessage } = setup();
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "hello" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(onMessage).toHaveBeenCalledWith(room.id, message);
    expect(onMessage.mock.invocationCallOrder[0]).toBeLessThan(open.mock.invocationCallOrder[0]);
  });
  it("creates and opens a task for the selected worker instead of Manager", async () => {
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    const { create, open } = setup("/new?agent=u-worker");
    expect(screen.queryByRole("combobox", { name: "collaborationMode" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "hi" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({ member_ids: ["worker"], is_direct: true, type: "free" }),
    );
    expect(sendMessageRequest).toHaveBeenCalledWith(expect.objectContaining({ room_id: room.id, content: "hi" }));
  });
  it.each(["/new", "/new?team=team-1"])(
    "opens the preloaded workspace list directly and refreshes on request (%s)",
    async (path) => {
      const list = vi.mocked(scionRepositories).mockClear();
      vi.mocked(fetchAppResources).mockClear();
      const user = userEvent.setup();
      setup(path);
      expect(list).not.toHaveBeenCalled();
      const group = path.includes("team=");
      await user.click(screen.getByRole("combobox", { name: group ? "scionRepo" : "iaWorkdirTitle" }));
      expect(list).toHaveBeenCalledExactlyOnceWith(expect.any(AbortSignal), "");
      if (!group) await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
      expect(fetchAppResources).not.toHaveBeenCalled();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("combobox", { name: "scionSearch" })).toHaveFocus();
      expect(screen.getByRole("option", { name: "acme/demo" })).toBeVisible();
      if (group) {
        expect(screen.queryByRole("button", { name: "scionLocal" })).toBeNull();
        const link = screen.getByRole("link", { name: "scionNewRepository" });
        expect(link).toHaveAttribute("href", "https://scion.opencsg.com/");
        expect(link).toHaveAttribute("target", "_blank");
      } else {
        await user.click(screen.getByRole("button", { name: "scionLocal" }));
        expect(screen.getByRole("combobox", { name: "iaWorkdirSearch" })).toHaveFocus();
        await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
        expect(screen.getByRole("option", { name: "acme/demo" })).toBeVisible();
      }
      expect(list).toHaveBeenCalledTimes(1);

      list.mockResolvedValueOnce({ repos: ["acme/new"], truncated: false });
      await user.click(screen.getByRole("button", { name: "scionRefresh" }));
      expect(await screen.findByRole("option", { name: "acme/new" })).toBeVisible();
      expect(screen.queryByRole("option", { name: "acme/demo" })).not.toBeInTheDocument();
      expect(list).toHaveBeenCalledTimes(2);
    },
  );
  it("puts the team's recently used repositories first and keeps the entire searchable list", async () => {
    const user = userEvent.setup();
    const list = vi.mocked(scionRepositories);
    const response = { repos: ["acme/demo", "other/project", "org/tools"], owner: "team-history", truncated: false };
    list.mockResolvedValueOnce(response);
    setup("/new?team=team-1");
    const picker = screen.getByRole("combobox", { name: "scionRepo" });
    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "other/project" }));
    await user.click(picker);
    await user.click(screen.getByRole("option", { name: "org/tools" }));
    await user.click(picker);
    const recent = screen.getByRole("group", { name: "scionRecentlyUsed" });
    expect(
      within(recent)
        .getAllByRole("option")
        .map((row) => row.textContent),
    ).toEqual(["org/tools", "other/project"]);
    expect(screen.getAllByRole("option")).toHaveLength(3);
    expect(screen.getByRole("option", { name: "org/tools" })).toHaveAttribute("aria-selected", "true");
    await user.type(screen.getByRole("combobox", { name: "scionSearch" }), "demo");
    expect(screen.getByRole("option", { name: "acme/demo" })).toBeVisible();
    expect(screen.queryByRole("group", { name: "scionRecentlyUsed" })).toBeNull();
    await user.clear(screen.getByRole("combobox", { name: "scionSearch" }));
    list.mockResolvedValueOnce({ ...response, repos: ["acme/demo", "other/project"] });
    await user.click(screen.getByRole("button", { name: "scionRefresh" }));
    await waitFor(() => expect(screen.queryByRole("option", { name: "org/tools" })).toBeNull());
    expect(screen.getByRole("option", { name: "other/project" })).toBeVisible();
    list.mockResolvedValueOnce({ ...response, owner: "another-account" });
    await user.click(screen.getByRole("button", { name: "scionRefresh" }));
    await screen.findByRole("option", { name: "org/tools" });
    expect(screen.queryByRole("group", { name: "scionRecentlyUsed" })).toBeNull();
  });
  it("limits the first view, searches beyond it, and remembers the selected repository for this account", async () => {
    const user = userEvent.setup();
    const repos = ["alpha/core10", "beta/core2", "alpha/core2", "org/app", "org/cli", "org/old"];
    const response = {
      repos,
      truncated: false,
      owner: "recent-test",
      last_activity_ms: { "org/cli": 300, "org/app": 200 },
    };
    const list = vi.mocked(scionRepositories);
    list.mockResolvedValueOnce(response);
    const first = setup();
    await user.click(screen.getByRole("button", { name: "taskQuickScion" }));
    const active = await screen.findByRole("group", { name: "scionRecentlyActive" });
    expect(within(active).getAllByRole("option")).toHaveLength(5);
    expect(within(active).getAllByRole("option")[0]).toHaveAccessibleName("org/cli");
    await user.click(screen.getByRole("button", { name: "scionAllRepositories" }));
    const all = screen.getAllByRole("option");
    expect(all).toHaveLength(6);
    expect(all[2]).toHaveAccessibleName("alpha/core2");
    expect(all[3]).toHaveAccessibleName("beta/core2");
    expect(all[4]).toHaveAccessibleName("alpha/core10");
    await user.click(screen.getByRole("button", { name: "scionRecentRepositories" }));
    await user.type(screen.getByRole("combobox", { name: "scionSearch" }), "old");
    await user.click(screen.getByRole("option", { name: "org/old" }));
    first.unmount();

    list.mockResolvedValueOnce(response);
    setup();
    await user.click(screen.getByRole("button", { name: "taskQuickScion" }));
    const recent = await screen.findByRole("group", { name: "scionRecentlyUsed" });
    expect(within(recent).getByRole("option", { name: "org/old" })).toBeVisible();
    expect(screen.getAllByRole("option", { name: "org/old" })).toHaveLength(1);
    list.mockResolvedValueOnce({ ...response, owner: "other" });
    await user.click(screen.getByRole("button", { name: "scionRefresh" }));
    await waitFor(() => expect(screen.queryByRole("group", { name: "scionRecentlyUsed" })).toBeNull());
    list.mockResolvedValueOnce({ ...response, repos: repos.slice(0, 5) });
    await user.click(screen.getByRole("button", { name: "scionRefresh" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "scionRefresh" })).toBeEnabled());
    expect(screen.queryByRole("option", { name: "org/old" })).toBeNull();
  });
  it("shares an in-flight preload with the repository picker and allows retry after failure", async () => {
    let fail!: (error: Error) => void;
    const pending = new Promise<never>((_, reject) => {
      fail = reject;
    });
    const list = vi.mocked(scionRepositories).mockClear().mockReturnValueOnce(pending);
    const user = userEvent.setup();
    setup("/new?team=team-1");
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    expect(list).toHaveBeenCalledTimes(1);
    expect(await screen.findByText("scionWorking")).toBeVisible();
    expect(screen.getByRole("button", { name: "scionRefresh" })).toBeDisabled();
    expect(list.mock.calls[0][0].aborted).toBe(false);
    fail(new Error("offline"));
    expect(await screen.findByText("scionRepositoryLoadFailed")).toHaveAttribute("role", "alert");
    expect(list).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "scionRefresh" }));
    expect(await screen.findByRole("option", { name: "acme/demo" })).toBeVisible();
    expect(list).toHaveBeenCalledTimes(2);
  });
  it.each([false, true])("selects Scion with a room workspace (direct=%s)", async (direct) => {
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    const { create, open } = setup(direct ? "/new?agent=u-worker" : "/new?team=team-1", "test-model", {
      authenticated: true,
      historyState: {
        configuration: {
          drive_id: "personal-alice",
          workspace_dir: "/Users/alice/CSGDrive/opencsg-stg/alice",
          scion_repository: direct ? "https://scion.opencsg.com/acme/previous" : undefined,
        },
      },
    });
    const user = userEvent.setup();
    const directoryPicker = screen.getByRole("combobox", { name: direct ? "iaWorkdirTitle" : "scionRepo" });
    await waitFor(() => expect(directoryPicker).toHaveTextContent(direct ? "acme/previous" : "scionChoose"));
    await user.click(directoryPicker);
    if (direct) {
      const options = screen.getAllByRole("option");
      const cloudOption = screen.getByRole("option", { name: "driveBrowseDirectories" });
      const scionOption = screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" });
      const manualOption = screen.getByRole("option", { name: "driveEnterPath" });
      expect(options.indexOf(scionOption)).toBe(options.indexOf(cloudOption) + 1);
      expect(options.indexOf(manualOption)).toBe(options.indexOf(scionOption) + 2);
      expect(scionOption).toHaveTextContent(/^iaWorkdirCsgScionEntry$/);
      expect(scionOption.querySelector("img")).toHaveAttribute("src", "icons/csgscion.svg");
      await user.click(scionOption);
    } else {
      expect(screen.queryByRole("combobox", { name: "iaWorkdirTitle" })).toBeNull();
      expect(screen.queryByRole("option", { name: "driveBrowseDirectories" })).toBeNull();
      expect(screen.queryByRole("option", { name: "driveEnterPath" })).toBeNull();
    }
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await user.type(await screen.findByPlaceholderText("scionSearch"), "demo");
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    expect(screen.getByRole("combobox", { name: direct ? "iaWorkdirTitle" : "scionRepo" })).toHaveTextContent(
      direct ? "Scion · acme/demo" : "Scion · demo",
    );
    expect(screen.queryByRole("combobox", { name: "collaborationMode" })).not.toBeInTheDocument();
    if (!direct) {
      expect(screen.getByText("scionStartCoordinator")).toBeVisible();
      expect(screen.queryByRole("combobox", { name: "flowPicker" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "scionTeamEntry" })).toBeNull();
    }
    expect(screen.getByPlaceholderText("scionInputPlaceholder")).toBeVisible();
    fireEvent.change(screen.getByRole("textbox", { name: direct ? "taskEntryPrompt" : "scionInputPlaceholder" }), {
      target: { value: "hello" },
    });
    fireEvent.click(screen.getByRole("button", { name: direct ? "taskEntryStart" : "send" }));
    await waitFor(() => expect(open).toHaveBeenCalled());
    const req = create.mock.calls[0]?.[0];
    expect(req).toMatchObject({
      type: direct ? "free" : "scion",
      is_direct: direct,
      scion_repository: "acme/demo",
    });
    expect(req).not.toHaveProperty("scion_branch");
    expect(req?.configuration?.scion_repository).toBeUndefined();
    expect(req).not.toHaveProperty("flow");
    expect(req?.configuration?.workspace_dir).toBeFalsy();
    expect(req?.configuration?.drive_id).toBeUndefined();
  });
  it("opens CSGScion authorization and resumes repository selection when connected", async () => {
    const list = vi
      .mocked(scionRepositories)
      .mockClear()
      .mockRejectedValueOnce({ status: 401, code: "scion_account_required" });
    vi.mocked(fetchAppDefinitions).mockResolvedValue([
      {
        kind: "cli",
        app_id: "scion",
        name: "Scion",
        description: "CSGScion",
        version: "1",
        interface: {},
        config_schema: {},
        auth_methods: [],
        oauth_supported: false,
      },
    ]);
    const resource: AppInstallation = {
      kind: "cli",
      installation_id: "scion-account",
      agent_id: "",
      app_id: "scion",
      name: "Scion",
      enabled: true,
      authorized: false,
      disconnected: true,
      status: "needs_configuration",
      config: {},
      credentials_set: {},
      tools: [],
      created_at: "",
      updated_at: "",
    };
    vi.mocked(fetchAppResources).mockResolvedValue([]);
    vi.mocked(createAppResource).mockResolvedValue(resource);
    const loginURL = "https://example.test/authorize";
    vi.mocked(beginScionLogin).mockResolvedValue({ login_url: loginURL });
    const remoteTab = { opener: window, location: { href: "" } };
    const openTab = vi.spyOn(window, "open").mockReturnValue(remoteTab as unknown as Window);
    vi.mocked(fetchAppResource).mockImplementation(async () => {
      const authorized = remoteTab.location.href === loginURL;
      return { ...resource, authorized, disconnected: !authorized };
    });
    try {
      const { create } = setup("/new?agent=u-worker");
      const user = userEvent.setup();
      const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
      await user.type(prompt, "Keep this draft");
      await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
      expect(list).toHaveBeenCalledTimes(1);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
      const dialog = await screen.findByRole("dialog", { name: "CSGScion" });
      expect(list).toHaveBeenCalledTimes(1);
      expect(screen.queryByRole("option", { name: "acme/demo" })).not.toBeInTheDocument();
      await user.click(within(dialog).getByRole("button", { name: "scionCLIConnect" }));
      await waitFor(() => expect(remoteTab.location.href).toBe(loginURL));
      expect(beginScionLogin).toHaveBeenCalledWith("scion-account", expect.any(String), { completeInNewTab: true });
      fireEvent(window, new Event("focus"));
      await user.click(await screen.findByRole("option", { name: "acme/demo" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("Keep this draft");
      expect(create).not.toHaveBeenCalled();
    } finally {
      openTab.mockRestore();
    }
  });
  it.each(["team:team-1", 'squad:["u-worker"]', "solo"])("requires a repository before starting %s", async (target) => {
    const { create, open } = setup("/new", "test-model", { historyState: { draftSelection: { target } } });
    const user = userEvent.setup();
    const picker = screen.getByRole("combobox", { name: "scionRepo" });
    expect(screen.getByRole("button", { name: "taskQuickScion" })).toBeVisible();
    expect(screen.getByText("scionStartNeedsRepository")).toBeVisible();
    expect(screen.getByRole("alert")).toHaveTextContent("scionRepositoryRequired");
    expect(screen.queryByRole("combobox", { name: "iaWorkdirTitle" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "collaborationMode" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "taskEntryEmptyRoom" })).toBeDisabled();
    await user.type(screen.getByRole("textbox", { name: "scionInputPlaceholder" }), "Draft{Enter}");
    expect(screen.getByRole("button", { name: "send" })).toBeDisabled();
    expect(create).not.toHaveBeenCalled();
    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    expect(picker).toHaveTextContent("Scion · demo");
    expect(picker).toHaveAccessibleDescription("Scion · acme/demo");
    expect(screen.getByRole("textbox", { name: "scionInputPlaceholder" })).toHaveValue("Draft");
    expect(screen.getByRole("button", { name: "send" })).toBeEnabled();
    expect(screen.queryByText("scionRepositoryRequired")).toBeNull();
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    await waitFor(() => expect(open).toHaveBeenCalled());
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "scion",
        scion_repository: "acme/demo",
        is_direct: false,
        member_ids: target === "solo" ? ["manager"] : ["manager", "worker"],
      }),
    );
  });

  it.each([
    ["u-worker", "Please review"],
    ["u-manager", "@QA Reviewer please review"],
  ])("checks the Scion recipient's model with team leader %s and prompt %s", async (teamLead, prompt) => {
    const { create, requireAuth } = setup("/new?team=team-1", "test-model", {
      provider: "opencsg",
      authenticated: false,
      teamLead,
      workerName: "QA Reviewer",
    });
    const user = userEvent.setup();
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.type(screen.getByRole("textbox", { name: "scionInputPlaceholder" }), prompt);
    await user.click(screen.getByRole("button", { name: "send" }));
    expect(requireAuth).toHaveBeenCalledOnce();
    expect(create).not.toHaveBeenCalled();
  });

  it("invites a Scion registration of a local agent without an online worker or a lease", async () => {
    const { listScionAgents } = await import("@/api/scionRegistry");
    const registry = await listScionAgents("acme/demo", new AbortController().signal);
    vi.mocked(listScionAgents).mockResolvedValueOnce({
      ...registry,
      agents: registry.agents.map((agent) => ({ ...agent, capacity: { online_workers: 0, schedulable_slots: 0 } })),
    });
    const { create } = setup();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "taskQuickTeam" }));
    expect(within(screen.getByRole("dialog")).queryByRole("combobox", { name: "iaWorkdirTitle" })).toBeNull();
    await user.click(await screen.findByRole("checkbox", { name: "Remote Developer" }));
    await user.click(screen.getByRole("button", { name: "iaSquadStart" }));
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "scion",
        scion_repository: "acme/demo",
        member_ids: ["manager"],
        scion_remote_members: [{ agent_id: "remote-dev" }],
      }),
    );
  });
  it("restores the chosen local leader and creates a Scion room without the former leader", async () => {
    const user = userEvent.setup();
    let historyState: unknown;
    const first = setup("/new", "test-model", {
      onHistoryState: (state) => {
        historyState = state;
      },
    });
    await user.click(screen.getByRole("button", { name: "taskQuickTeam" }));
    await user.click(screen.getByRole("checkbox", { name: "Worker" }));
    await user.click(screen.getByRole("combobox", { name: "scionLeader" }));
    await user.click(screen.getByRole("option", { name: "Worker" }));
    await user.click(screen.getByRole("checkbox", { name: "Manager" }));
    await user.click(await screen.findByRole("checkbox", { name: "Remote Developer" }));
    expect(screen.getByRole("img", { name: "Remote Developer" })).toBeVisible();
    await user.click(screen.getByRole("combobox", { name: "scionLeader" }));
    expect(screen.queryByRole("option", { name: "Remote Developer" })).toBeNull();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "iaSquadStart" }));
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    first.unmount();

    const { create } = setup("/new", "test-model", { historyState });
    await user.click(screen.getByRole("button", { name: "taskQuickTeam" }));
    expect(screen.getByRole("combobox", { name: "scionLeader" })).toHaveTextContent("Worker");
    expect(screen.getByRole("checkbox", { name: "Manager" })).not.toBeChecked();
    expect(await screen.findByRole("checkbox", { name: "Remote Developer" })).toBeChecked();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "scion",
        coordinator_id: "worker",
        member_ids: ["worker"],
        manager_id: undefined,
        scion_remote_members: [{ agent_id: "remote-dev" }],
      }),
    );
  });
  it("requires a repository for a mixed collaboration", async () => {
    const { create } = setup("/new", "");
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "taskQuickTeam" }));
    await user.click(await screen.findByRole("checkbox", { name: "Remote Developer" }));
    expect(screen.queryByRole("checkbox", { name: "Registry Only" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "iaSquadStart" }));
    expect(screen.getByRole("button", { name: "taskEntryEmptyRoom" })).toBeDisabled();
    expect(create).not.toHaveBeenCalled();
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({
          coordinator_id: "manager",
          type: "scion",
          member_ids: ["manager"],
          scion_remote_members: [{ agent_id: "remote-dev" }],
        }),
      ),
    );
    expect(create.mock.calls[0][0].scion_repository).toBe("acme/demo");
  });
  it("keeps the selected repository and sends remote IDs separately from local members", async () => {
    const { create } = setup();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "taskQuickScion" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "taskQuickTeam" }));
    await user.click(screen.getByRole("checkbox", { name: "Worker" }));
    await user.click(await screen.findByRole("checkbox", { name: "Remote Developer" }));
    expect(screen.queryByRole("checkbox", { name: "Registry Only" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "iaSquadStart" }));
    expect(screen.getByRole("combobox", { name: "scionRepo" })).toHaveTextContent("Scion · demo");
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "scion",
        coordinator_id: "manager",
        member_ids: ["manager", "worker"],
        scion_remote_members: [{ agent_id: "remote-dev" }],
        scion_repository: "acme/demo",
      }),
    );
  });
  it("returns focus to the entry that opened the repository picker", async () => {
    const user = userEvent.setup();
    setup();
    const quick = screen.getByRole("button", { name: "taskQuickScion" });
    await user.click(quick);
    await screen.findByRole("option", { name: "acme/demo" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(quick).toHaveFocus());
    await user.click(screen.getByRole("button", { name: "taskQuickTeam" }));
    expect(within(screen.getByRole("dialog")).queryByRole("combobox", { name: "scionRepo" })).toBeNull();
    expect(screen.getByRole("combobox", { name: "scionLeader" })).toHaveTextContent("Manager");
    expect(screen.getByRole("checkbox", { name: "Worker" })).toBeVisible();
  });

  it("keeps the prompt and local leader when changing repositories after choosing a remote member", async () => {
    const user = userEvent.setup();
    const { create } = setup("/new", "test-model", {
      historyState: {
        draftSelection: {
          target: 'squad:{"members":["u-manager","u-worker","scion_remote:remote-dev"],"leader":"u-worker"}',
          scionRepo: "acme/demo",
        },
      },
    });
    await user.type(screen.getByRole("textbox", { name: "scionInputPlaceholder" }), "Keep the draft");
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "other/project" }));
    expect(screen.getByRole("textbox", { name: "scionInputPlaceholder" })).toHaveValue("Keep the draft");
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "scion",
        scion_repository: "other/project",
        coordinator_id: "worker",
        member_ids: ["manager", "worker"],
      }),
    );
    expect(create.mock.calls[0][0].scion_remote_members).toEqual([{ agent_id: "remote-dev" }]);
  });

  it("keeps the selected Scion leader without a repository", async () => {
    const user = userEvent.setup();
    const { create } = setup("/new", "test-model", {
      historyState: { draftSelection: { target: 'squad:{"members":["u-manager","u-worker"],"leader":"u-worker"}' } },
    });
    expect(screen.getByText("scionStartNeedsRepository")).toBeVisible();
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "scion",
        coordinator_id: "worker",
        member_ids: ["manager", "worker"],
      }),
    );
    expect(create.mock.calls[0][0].scion_repository).toBe("acme/demo");
  });

  it("keeps the team in preparation after cancelling the repository picker", async () => {
    const { create } = setup("/new?team=team-1");
    const user = userEvent.setup();
    const choose = screen.getByRole("button", { name: "scionChoose" });
    await user.click(choose);
    await screen.findByRole("option", { name: "acme/demo" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(choose).toHaveFocus());
    expect(screen.getByRole("button", { name: "taskEntryEmptyRoom" })).toBeDisabled();
    expect(create).not.toHaveBeenCalled();
  });
  it("keeps configuration failure in preparation without creating an unusable conversation", async () => {
    const { create } = setup("/new", "");
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "Task" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    expect(screen.getByRole("status")).toHaveTextContent("taskEntryModelMissing");
    expect(screen.getByRole("button", { name: "taskEntryStart" })).toBeDisabled();
    expect(create).not.toHaveBeenCalled();
  });
  it("preserves the unsent task while Settings opens and closes on the same page", () => {
    setup();
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), {
      target: { value: "unsubmitted task" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Open settings" }));
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("unsubmitted task");
    fireEvent.click(screen.getByRole("button", { name: "Close settings" }));
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("unsubmitted task");
  });
  it("reports a stale target instead of silently doing nothing", async () => {
    const { create } = setup("/new?agent=deleted");
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { target: { value: "Task" } });
    fireEvent.click(screen.getByRole("button", { name: "taskEntryStart" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("taskEntryMissingTarget");
    expect(create).not.toHaveBeenCalled();
  });
});

describe("new task member mentions", () => {
  beforeEach(() =>
    vi
      .mocked(sendMessageRequest)
      .mockReset()
      .mockResolvedValue({} as never),
  );

  it("shows the Manager display name in the target picker and submits participant mentions by ID", async () => {
    const user = userEvent.setup();
    setup("/new?team=team-1", "test-model", {
      managerDisplayName: "Atlas",
      historyState: { draftSelection: { scionRepo: "acme/demo" } },
    });
    await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    await user.type(screen.getByRole("textbox", { name: "iaTargetSearch" }), "Atlas");
    expect(screen.getByText("Atlas", { exact: true })).toBeVisible();
    await user.keyboard("{Escape}");

    const editor = screen.getByRole("textbox", { name: "scionInputPlaceholder" });
    await user.type(editor, "@Atl");
    await user.keyboard("{Enter}");
    expect(editor).toHaveValue("@Atlas ");
    await user.type(editor, "review");
    await user.keyboard("{Enter}");
    await waitFor(() =>
      expect(sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({ content: '<at user_id="manager">Atlas</at> review' }),
      ),
    );
  });

  it("preserves a pasted participant mention as a structured reference", async () => {
    setup("/new?agent=u-worker");
    const user = userEvent.setup();
    const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.click(editor);
    await user.paste("Review\r\n@Worker please");
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await waitFor(() =>
      expect(sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({ content: 'Review\n<at user_id="worker">Worker</at> please' }),
      ),
    );
  });

  it.each([
    ["Atlas", "@atlas review", '<at user_id="manager">Atlas</at> review'],
    ["İpek", "@İpek review", '<at user_id="manager">İpek</at> review'],
    ["Team Lead [EU]", "@Team Lead [EU] review", '<at user_id="manager">Team Lead [EU]</at> review'],
    ["Worker", "@Worker review", "@Worker review"],
    ["Manager", "@Manager review", '<at user_id="manager">Manager</at> review'],
    ["Atlas", "@Manager review", '<at user_id="manager">Manager</at> review'],
  ])("handles pasted mentions with Manager display name %s and text %s", async (managerDisplayName, paste, content) => {
    const user = userEvent.setup();
    setup("/new?team=team-1", "test-model", {
      managerDisplayName,
      historyState: { draftSelection: { scionRepo: "acme/demo" } },
    });
    await user.click(screen.getByRole("textbox", { name: "scionInputPlaceholder" }));
    await user.paste(paste);
    await user.click(screen.getByRole("button", { name: "send" }));
    await waitFor(() => expect(sendMessageRequest).toHaveBeenCalledWith(expect.objectContaining({ content })));
  });

  it("preserves the exact Unicode spelling of a pasted canonical name", async () => {
    const user = userEvent.setup();
    setup("/new?team=team-1", "test-model", {
      workerName: "İpek",
      historyState: { draftSelection: { scionRepo: "acme/demo" } },
    });
    await user.click(screen.getByRole("textbox", { name: "scionInputPlaceholder" }));
    await user.paste("@İpek review");
    await user.click(screen.getByRole("button", { name: "send" }));
    await waitFor(() =>
      expect(sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({ content: '<at user_id="worker">İpek</at> review' }),
      ),
    );
  });

  it("browses a workspace directory with Tab and references a child file", async () => {
    vi.mocked(fetchWorkspaceDirectory).mockImplementation(async (_agent, path) => ({
      entries:
        path === "docs"
          ? [{ name: "guide.md", path: "docs/guide.md", type: "file" }]
          : [{ name: "docs", path: "docs", type: "dir" }],
    }));
    try {
      const user = userEvent.setup();
      setup();
      const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
      await user.type(editor, "Review @docs");
      await screen.findByRole("option", { name: /docs/ });
      await user.keyboard("{Tab}");
      expect(editor).toHaveValue("Review @");
      await screen.findByRole("option", { name: /guide.md/ });
      await user.keyboard("{Enter}");
      await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
      await waitFor(() =>
        expect(sendMessageRequest).toHaveBeenCalledWith(
          expect.objectContaining({
            file_references: [expect.objectContaining({ path: "docs/guide.md" })],
          }),
        ),
      );
    } finally {
      vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({ entries: [] });
    }
  });

  it("shows an empty directory and allows keyboard navigation back", async () => {
    vi.mocked(fetchWorkspaceDirectory).mockImplementation(async (_agent, path) => ({
      entries: path ? [] : [{ name: "docs", path: "docs", type: "dir" }],
    }));
    try {
      const user = userEvent.setup();
      const { create } = setup();
      const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
      await user.type(editor, "Review @docs");
      await screen.findByRole("option", { name: /docs/ });
      await user.keyboard("{Tab}");
      expect(await screen.findByText("agentWorkspaceEmpty")).toBeVisible();
      expect(screen.getByText("docs/")).toBeVisible();
      await user.keyboard("{Enter}");
      expect(create).not.toHaveBeenCalled();
      await user.keyboard("{ArrowLeft}");
      expect(await screen.findByRole("option", { name: /docs/ })).toBeVisible();
    } finally {
      vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({ entries: [] });
    }
  });

  it.each(["click", "keyboard"])("retries a failed directory request via %s", async (activation) => {
    vi.mocked(fetchWorkspaceDirectory).mockRejectedValue(new Error("unreadable"));
    try {
      setup("/new", "test-model", { configuration: { workspace_dir: "/shared-project" } });
      const user = userEvent.setup();
      const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
      await user.type(editor, "@");
      expect(await screen.findByText("chatWorkspaceFilesLoadFailed")).toBeVisible();
      expect(screen.getByRole("option", { name: /Manager/ })).toBeVisible();
      const retry = screen.getByRole("button", { name: "retry" });
      vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
        entries: [{ name: "guide.md", path: "guide.md", type: "file" }],
      });
      if (activation === "keyboard") {
        await user.tab();
        expect(retry).toHaveFocus();
        await user.keyboard("{Enter}");
      } else {
        await user.click(retry);
      }
      expect(await screen.findByRole("option", { name: /guide.md/ })).toBeVisible();
      expect(editor).toHaveFocus();
    } finally {
      vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({ entries: [] });
    }
  });

  it("sends a local workspace mention without a managed attachment", async () => {
    vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      absolute_path: "/shared-project",
      entries: [{ name: "probe.docx", path: "probe.docx", type: "file" }],
    });
    try {
      vi.mocked(sendMessageRequest)
        .mockClear()
        .mockResolvedValue({} as never);
      setup("/new", "test-model", { configuration: { workspace_dir: "/shared-project" } });
      const user = userEvent.setup();
      await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Read @probe");
      await screen.findByRole("option", { name: /probe.docx/ });
      await user.keyboard("{Enter}");
      expect(sendMessageRequest).not.toHaveBeenCalled();
      await user.keyboard("{Enter}");
      await waitFor(() => expect(sendMessageRequest).toHaveBeenCalled());
      const sent = vi.mocked(sendMessageRequest).mock.lastCall![0];
      expect(sent.file_references ?? []).toEqual([]);
      expect(sent.content).toBe('Read "./probe.docx"');
      expect(sent.metadata?.local_file_paths).toBe(true);
    } finally {
      vi.unstubAllGlobals();
      vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({ entries: [] });
    }
  });

  it("ignores an old local workspace when preparing a team draft", async () => {
    vi.mocked(fetchWorkspaceDirectory).mockClear();
    setup("/new?team=team-1", "test-model", { configuration: { workspace_dir: "/shared-project" } });
    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox", { name: "scionInputPlaceholder" }), "@");
    expect(screen.getByRole("option", { name: /Manager/ })).toBeVisible();
    expect(fetchWorkspaceDirectory).not.toHaveBeenCalled();
    expect(screen.queryByText("chatMentionFiles")).toBeNull();
  });

  it("selects a team member without submitting and sends a structured participant reference", async () => {
    const user = userEvent.setup();
    const { create, open } = setup("/new?team=team-1", "test-model", {
      workerName: "测试工程师 Linda",
      historyState: { draftSelection: { scionRepo: "acme/demo" } },
    });
    const editor = screen.getByRole("textbox", { name: "scionInputPlaceholder" });
    await user.type(editor, "请 @");
    expect(screen.getByRole("option", { name: /Manager/ })).toBeVisible();
    expect(screen.queryByRole("option", { name: /Outside team/ })).not.toBeInTheDocument();
    await user.keyboard("{ArrowDown}");
    fireEvent.select(editor);
    await user.keyboard("{Enter}");
    expect(editor).toHaveValue("请 @测试工程师 Linda ");
    expect(create).not.toHaveBeenCalled();
    expect(editor).toHaveFocus();
    await user.type(editor, "检查代码");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(create).toHaveBeenCalledWith(expect.objectContaining({ member_ids: ["manager", "worker"] }));
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        content: '请 <at user_id="worker">测试工程师 Linda</at> 检查代码',
      }),
    );
  });

  it("filters mentions, preserves a selection when text is prepended, and only offers the direct recipient", async () => {
    const user = userEvent.setup();
    setup("/new?agent=u-worker");
    const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(editor, "@Wor");
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.click(screen.getByRole("option", { name: /Worker/ }));
    await user.keyboard("{Home}");
    await user.keyboard("请 ");
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await waitFor(() => expect(sendMessageRequest).toHaveBeenCalled());
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ content: '请 <at user_id="worker">Worker</at>' }),
    );
  });

  it("dismisses the picker with Escape and avoids selecting or sending during IME composition", async () => {
    const user = userEvent.setup();
    const { create } = setup("/new?team=team-1");
    const editor = screen.getByRole("textbox", { name: "scionInputPlaceholder" });
    await user.type(editor, "@");
    fireEvent.keyDown(editor, { key: "Enter", isComposing: true });
    expect(editor).toHaveValue("@");
    expect(create).not.toHaveBeenCalled();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    expect(editor).toHaveValue("@");
    fireEvent.compositionStart(editor);
    fireEvent.change(editor, { target: { value: "@测", selectionStart: 2, selectionEnd: 2 } });
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
  });
});

it("StartTask 使用规范化输入检查资源组合，校验失败时不创建会话", async () => {
  vi.mocked(matchAgentSkillShorthand).mockResolvedValueOnce("review").mockResolvedValueOnce("review");
  vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
    items: [{ source: "mcp", id: "search", type: "connector", name: "Search", enabled: true, available: true }],
    total: 1,
    list_revision: "r",
    has_more: false,
  });
  vi.mocked(sendMessageRequest)
    .mockReset()
    .mockResolvedValue({} as never);
  const { create, open } = setup("/new?agent=u-worker");
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "composerAddContent" }));
  await user.click(screen.getByRole("button", { name: "composerResourceConnector" }));
  await user.click(await screen.findByRole("option", { name: "Search" }));
  const input = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  await user.type(input, "/review");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  expect(await screen.findByText("composerResourceMessageInvalid")).toBeVisible();
  expect(create).not.toHaveBeenCalled();
  expect(sendMessageRequest).not.toHaveBeenCalled();
  await user.type(input, " 检查项目");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() => expect(open).toHaveBeenCalledWith(room));
  expect(create).toHaveBeenCalledTimes(1);
  expect(sendMessageRequest).toHaveBeenCalledWith(
    expect.objectContaining({
      content: "检查项目",
      resource_refs: [
        { source: "mcp", id: "search" },
        { source: "skill", id: "review" },
      ],
    }),
  );
});

it("StartTask 支持单个 skill 的空正文输入", async () => {
  vi.mocked(matchAgentSkillShorthand).mockResolvedValueOnce("review");
  vi.mocked(sendMessageRequest)
    .mockReset()
    .mockResolvedValue({} as never);
  const { create, open } = setup("/new?agent=u-worker");
  const user = userEvent.setup();
  await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "/review");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() => expect(open).toHaveBeenCalledWith(room));
  expect(create).toHaveBeenCalledTimes(1);
  expect(sendMessageRequest).toHaveBeenCalledWith(
    expect.objectContaining({ content: "", resource_refs: [{ source: "skill", id: "review" }] }),
  );
});

it.each([false, true])("sends a slash path as task text when lookup failure is %s", async (lookupFails) => {
  if (lookupFails) vi.mocked(matchAgentSkillShorthand).mockRejectedValueOnce(new Error("Skills unavailable"));
  else vi.mocked(matchAgentSkillShorthand).mockResolvedValueOnce("");
  vi.mocked(sendMessageRequest)
    .mockReset()
    .mockResolvedValue({} as never);
  const { open } = setup("/new?agent=u-worker");
  const user = userEvent.setup();
  const content = "/opt/project 检查项目";
  await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), content);
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() => expect(open).toHaveBeenCalledWith(room));
  expect(matchAgentSkillShorthand).toHaveBeenCalledWith(content, "u-worker", true);
  expect(sendMessageRequest).toHaveBeenCalledWith(expect.objectContaining({ content, resource_refs: [] }));
});

it("removes a selected resource while preserving the task text", async () => {
  vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
    items: [{ source: "mcp", id: "search", type: "connector", name: "Search", enabled: true, available: true }],
    total: 1,
    list_revision: "r",
    has_more: false,
  });
  vi.mocked(sendMessageRequest)
    .mockReset()
    .mockResolvedValue({} as never);
  const { open } = setup("/new?agent=u-worker");
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "composerAddContent" }));
  await user.click(screen.getByRole("button", { name: "composerResourceConnector" }));
  await user.click(await screen.findByRole("option", { name: "Search" }));
  await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Check project");
  const remove = screen.getByRole("button", { name: "remove Search" });
  expect(remove.closest(".resource-tag")).toHaveAttribute("data-resource-type", "connector");
  await user.click(remove);
  expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("Check project");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() => expect(open).toHaveBeenCalledWith(room));
  expect(sendMessageRequest).toHaveBeenCalledWith(
    expect.objectContaining({ content: "Check project", resource_refs: [] }),
  );
});

it("hides the empty-draft placeholder while a resource is attached and restores it after removal", async () => {
  vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
    items: [{ source: "skill", id: "review", name: "Review", type: "skill", enabled: true, available: true }],
    total: 1,
    list_revision: "r",
    has_more: false,
  });
  setup();
  const user = userEvent.setup();
  const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  expect(editor).toHaveAttribute("placeholder", "iaStartComposerPlaceholder");
  await user.click(screen.getByRole("button", { name: "composerAddContent" }));
  await user.click(screen.getByRole("button", { name: "composerResourceSkill" }));
  await user.click(await screen.findByTitle("skill:review"));
  expect(editor).toHaveAttribute("placeholder", "");
  await waitFor(() => expect(editor).toHaveFocus());
  await user.click(screen.getByRole("button", { name: "remove /review" }));
  expect(editor).toHaveAttribute("placeholder", "iaStartComposerPlaceholder");
});

describe("collaboration repository selection", () => {
  it("keeps a retry key until the selected repository changes", async () => {
    const user = userEvent.setup();
    const { create, open } = setup("/new?team=team-1", "test-model", { managerDirectory: "/manager-private" });
    const picker = screen.getByRole("combobox", { name: "scionRepo" });
    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.type(screen.getByRole("textbox", { name: "scionInputPlaceholder" }), "Check repository");
    create.mockRejectedValueOnce(new Error("response lost")).mockRejectedValueOnce(new Error("response lost"));
    await user.click(screen.getByRole("button", { name: "send" }));
    await screen.findByRole("alert");
    await user.click(screen.getByRole("button", { name: "send" }));
    await screen.findByRole("alert");
    expect(create.mock.calls[1][0].client_request_id).toBe(create.mock.calls[0][0].client_request_id);
    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "other/project" }));
    await user.click(screen.getByRole("button", { name: "send" }));
    await waitFor(() => expect(open).toHaveBeenCalled());
    expect(create.mock.calls[2][0].client_request_id).not.toBe(create.mock.calls[0][0].client_request_id);
    expect(create.mock.calls[2][0].scion_repository).toBe("other/project");
    expect(create.mock.calls[2][0].configuration).toBeUndefined();
  });
});

describe("cloud task targets", () => {
  it("explains a busy Scion agent once and keeps the message unsent", async () => {
    const { listScionAgents } = await import("@/api/scionRegistry");
    const registry = await listScionAgents("", new AbortController().signal);
    vi.mocked(listScionAgents).mockResolvedValueOnce({
      ...registry,
      agents: [
        { ...registry.agents[0], intake: { state: "full" }, capacity: { online_workers: 1, schedulable_slots: 0 } },
      ],
    });
    const { create } = setup("/new?cloud=scion_remote%3Aremote-dev");
    expect(await screen.findByText("scionChatBusy")).toBeVisible();
    expect(screen.queryByText("cloudChatOffline")).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Hello{Enter}");
    expect(screen.getByRole("button", { name: "taskEntryStart" })).toBeDisabled();
    expect(create).not.toHaveBeenCalled();
  });

  it.each([
    { scionRepo: "acme/demo", configuration: {} },
    { configuration: { workspace_dir: "/previous/path" } },
    { configuration: { drive_id: "personal-alice" } },
  ])("starts a text-only Scion chat without restoring a directory from $configuration", async (selection) => {
    const target = "cloud:scion_remote:remote-dev";
    const { create, open } = setup("/new?cloud=scion_remote%3Aremote-dev", "", {
      historyState: { draftSelection: { target, ...selection } },
    });
    const user = userEvent.setup();
    vi.mocked(scionRepositories).mockClear();
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    await screen.findByRole("button", { name: /iaTargetLabel.*Remote Developer/ });
    expect(screen.queryByText("iaStartSubtitleDirect")).toBeNull();
    expect(screen.queryByRole("combobox", { name: "iaWorkdirTitle" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "scionRepo" })).toBeNull();
    expect(screen.queryByLabelText("addAttachment")).not.toBeInTheDocument();
    await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "hello #42");
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    const request = create.mock.calls[0][0];
    expect(request).toMatchObject({
      type: "free",
      is_direct: true,
      member_ids: [],
      configuration: undefined,
    });
    expect(request.cloud_agent).toEqual({ provider: "scion", agent_id: "remote-dev", connection_id: "" });
    expect(request).not.toHaveProperty("scion_repository");
    expect(scionRepositories).not.toHaveBeenCalled();
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ content: "hello #42", attachments: [], resource_refs: [] }),
    );
  });
  it("clears the repository when switching from a local task to a Scion agent", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { historyState: { draftSelection: { scionRepo: "acme/demo" } } });
    expect(screen.getByLabelText("iaWorkdirTitle")).toHaveTextContent("Scion · acme/demo");
    await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    await user.click(await screen.findByText("Remote Developer"));
    expect(screen.queryByText("iaStartSubtitleDirect")).toBeNull();
    expect(screen.queryByLabelText("iaWorkdirTitle")).toBeNull();
    expect(screen.queryByRole("button", { name: "taskQuickScion" })).toBeNull();
    await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    await user.click(screen.getByText("Worker"));
    expect(screen.getByLabelText("iaWorkdirTitle")).toHaveTextContent("iaWorkdirDefault");
  });
  it("offers only attachments for a CSGClaw-published cloud agent", async () => {
    const agent = { ...cloudAgentFixture[0], publisher: "CSGClaw", type: "csgclaw", cloudReadAvailable: true };
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([agent]));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    setup(`/new?cloud=${agent.id}`, "");
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "composerAddContent" }));
    expect(screen.getByRole("button", { name: "addAttachment" })).toBeEnabled();
    for (const name of ["composerResourceSkill", "composerResourceConnector", "composerResourceKnowledge"]) {
      expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    }
  });

  it.each([
    cloudAgentFixture[0],
    { ...cloudAgentFixture[0], publisher: "CSGClaw", visibility: "private", relayResourceQuery: true } as const,
  ])("selects resources from a $publisher agent and includes them in the first task message", async (agent) => {
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([agent]));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([agent]);
    vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
      items: [{ source: "mcp", id: "search", type: "connector", name: "Cloud Search", enabled: true, available: true }],
      total: 1,
      list_revision: "r",
      has_more: false,
    });
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    const { open } = setup("/new?cloud=agt_demo_contract_reviewer", "");
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "composerAddContent" }));
    expect(screen.getByRole("button", { name: "composerResourceSkill" })).toBeVisible();
    expect(screen.getByRole("button", { name: "composerResourceKnowledge" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "composerResourceConnector" }));
    await user.click(await screen.findByRole("option", { name: "Cloud Search" }));
    expect(fetchConversationResourceBatch).toHaveBeenCalledWith(
      expect.stringContaining("cloud-resource:"),
      "connector",
      "",
      expect.objectContaining({ search: "" }),
      expect.anything(),
    );
    await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Search contract");
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await user.click(await screen.findByRole("button", { name: "cloudPrivacyContinue" }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ content: "Search contract", resource_refs: [{ source: "mcp", id: "search" }] }),
    );
  });
  afterEach(() => {
    localStorage.removeItem(CLOUD_AGENTS_STORAGE_KEY);
    localStorage.removeItem(CLOUD_ATTACHMENT_CONSENT_STORAGE_KEY);
    localStorage.removeItem(CLOUD_SEND_CONSENT_STORAGE_KEY);
    vi.mocked(fetchRelayCatalog).mockResolvedValue([]);
  });
  it.each(["/new", "/new?cloud=agt_demo_contract_reviewer"])(
    "starts a cloud task without a local model from %s",
    async (route) => {
      localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
      vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
      vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
      const { create, open, requireAuth } = setup(route, "");
      const user = userEvent.setup();
      if (route === "/new") {
        await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
        await user.click(await screen.findByRole("button", { name: /合同条款审阅/ }));
      }
      expect(await screen.findByRole("button", { name: /iaTargetLabel.*合同条款审阅/ })).toBeVisible();
      expect(screen.queryByRole("group", { name: "collaborationMode" })).not.toBeInTheDocument();
      expect(screen.queryByText("taskEntryModelMissing")).not.toBeInTheDocument();
      expect(screen.getByLabelText("addAttachment")).toBeEnabled();
      fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), {
        target: { value: "Review this contract" },
      });
      await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
      expect(await screen.findByRole("dialog", { name: "cloudPrivacyTitle" })).toBeVisible();
      expect(create).not.toHaveBeenCalled();
      await user.click(screen.getByRole("button", { name: "cancel" }));
      expect(create).not.toHaveBeenCalled();
      expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("Review this contract");
      fireEvent.keyDown(screen.getByRole("textbox", { name: "taskEntryPrompt" }), { key: "Enter" });
      await user.click(await screen.findByRole("button", { name: "cloudPrivacyContinue" }));
      await waitFor(() => expect(open).toHaveBeenCalledWith(room));
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({
          cloud_agent: { agent_id: cloudAgentFixture[0].id, connection_id: cloudAgentFixture[0].connectionID },
          member_ids: [],
          type: "free",
          is_direct: true,
          configuration: undefined,
          manager_id: undefined,
        }),
      );
      expect(requireAuth).not.toHaveBeenCalled();
    },
  );
  it("confirms the first attachment send even when text confirmation was dismissed permanently", async () => {
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
    localStorage.setItem(CLOUD_SEND_CONSENT_STORAGE_KEY, "true");
    vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
    vi.mocked(sendMessageRequest)
      .mockReset()
      .mockResolvedValue({} as never);
    const { create } = setup("/new?cloud=agt_demo_contract_reviewer", "");
    const user = userEvent.setup();
    await screen.findByRole("button", { name: /iaTargetLabel.*合同条款审阅/ });
    const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    const file = new File(["contract"], "contract.txt", { type: "text/plain" });
    fireEvent.paste(editor, { clipboardData: { files: [file], getData: () => "" } });
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));

    const dialog = within(await screen.findByRole("dialog", { name: "cloudPrivacyTitle" }));
    expect(create).not.toHaveBeenCalled();
    expect(sendMessageRequest).not.toHaveBeenCalled();
    await user.click(dialog.getByRole("checkbox", { name: "cloudPrivacyRemember" }));
    await user.click(dialog.getByRole("button", { name: "cloudPrivacyContinue" }));
    await waitFor(() =>
      expect(sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({ content: "", attachments: [file] }),
        expect.objectContaining({ signal: expect.any(AbortSignal) }),
      ),
    );
    expect(localStorage.getItem(CLOUD_ATTACHMENT_CONSENT_STORAGE_KEY)).toBe("true");
  });

  it.each([true, false])("opens the agent plaza from the cloud tab (has agents = %s)", async (hasAgents) => {
    const { listScionAgents } = await import("@/api/scionRegistry");
    if (!hasAgents) vi.mocked(listScionAgents).mockResolvedValueOnce({ owner: "alice", agents: [] });
    const onRoute = vi.fn();
    setup("/new", "test-model", { onRoute });
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    await user.click(await screen.findByRole("radio", { name: `agentPlazaCloud ${hasAgents ? 1 : 0}` }));
    const summon = screen.getByRole("link", { name: "iaTargetOpenCloudPlaza" });
    expect(summon).toHaveAttribute("href", "/agents?tab=plaza");
    await user.click(summon);
    expect(onRoute).toHaveBeenLastCalledWith("/agents?tab=plaza");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("finds a cloud agent by publisher and description but excludes it from local squads", async () => {
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(cloudAgentFixture));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([...cloudAgentFixture]);
    setup();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    await user.click(await screen.findByRole("radio", { name: "agentPlazaCloud 2" }));
    const search = screen.getByRole("textbox", { name: "iaTargetSearch" });
    for (const term of ["agentichub", "风险等级", "OpenCSG"]) {
      fireEvent.change(search, { target: { value: term } });
      expect(screen.getByRole("button", { name: /合同条款审阅/ })).toBeVisible();
    }
    await user.clear(search);
    await user.click(screen.getByRole("radio", { name: /iaTargetGroupTeams/ }));
    await user.click(screen.getByRole("button", { name: "iaSquadEntry" }));
    expect(screen.queryByText("合同条款审阅")).not.toBeInTheDocument();
    expect(await screen.findByRole("checkbox", { name: "Remote Developer" })).toBeVisible();
    expect(screen.getByText("scionNoRepositoryBound")).toBeVisible();
  });

  it("keeps an offline cloud agent visible and unavailable for selection", async () => {
    const offline = { ...cloudAgentFixture[0], status: "offline" as const };
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([offline]));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([offline]);
    setup();
    await userEvent.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    expect(await screen.findByRole("button", { name: /合同条款审阅/ })).toBeDisabled();
  });

  it("keeps one offline notice and preserves the draft when Enter is pressed", async () => {
    const offline = { ...cloudAgentFixture[0], status: "offline" as const };
    localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify([offline]));
    vi.mocked(fetchRelayCatalog).mockResolvedValue([offline]);
    const { create } = setup(`/new?cloud=${offline.id}`);
    const user = userEvent.setup();
    expect(await screen.findByText("cloudChatOffline")).toHaveAttribute("role", "status");
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(prompt, "Hello{Enter}");
    expect(prompt).toHaveValue("Hello");
    expect(screen.getByRole("button", { name: "taskEntryStart" })).toBeDisabled();
    expect(screen.getAllByText("cloudChatOffline")).toHaveLength(1);
    expect(screen.queryByRole("dialog", { name: "cloudPrivacyTitle" })).not.toBeInTheDocument();
    expect(create).not.toHaveBeenCalled();
  });
});

it("keeps the text but replaces draft files when the working directory changes", async () => {
  vi.mocked(fetchWorkspaceDirectory).mockImplementation(async (_agent, _path, _signal, _room, dir) => ({
    entries: [
      {
        name: dir === "/new-project" ? "new.md" : "old.md",
        path: dir === "/new-project" ? "new.md" : "old.md",
        type: "file",
      },
    ],
  }));
  vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
  const user = userEvent.setup();
  setup("/new", "test-model", { configuration: { workspace_dir: "/old-project" } });
  await user.click(screen.getByRole("button", { name: "chatSideExpand" }));
  await user.click(screen.getByRole("button", { name: /chatWorkspaceFiles/ }));
  const oldFile = await screen.findByRole("button", { name: /^old.md/ });
  const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  await user.type(prompt, "Review ");
  await user.click(screen.getByRole("button", { name: "chatFileReference old.md" }));
  expect(prompt).toHaveValue("Review @old.md ");
  await user.click(oldFile);
  expect(screen.getByRole("tab", { name: "old.md" })).toBeInTheDocument();
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
  const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(directory);
  await user.type(directory, "/new-project");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));
  expect(screen.queryByRole("tab", { name: "old.md" })).not.toBeInTheDocument();
  expect(prompt).toHaveValue("Review ");
  expect(await screen.findByRole("button", { name: /^new.md/ })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "chatSideCollapse" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "chatSideExpand" })).toHaveFocus());
  await user.type(prompt, "@new");
  expect(prompt).toHaveValue("Review @new");
  await screen.findByRole("option", { name: /new.md/ });
  await user.keyboard("{Enter}");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(sendMessageRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({
        content: 'Review @"new.md"',
        file_references: [{ source: "workspace", agent_id: "u-manager", path: "new.md" }],
      }),
    ),
  );
  vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({ entries: [] });
});

it("sends a direct workspace path from the new task picker only after the second Enter", async () => {
  vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
  try {
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      entries: [{ name: "test 合同.docx", path: "test 合同.docx", type: "file" }],
    });
    vi.mocked(sendMessageRequest)
      .mockClear()
      .mockResolvedValue({} as never);
    const user = userEvent.setup();
    setup("/new", "test-model", { configuration: { workspace_dir: "/project" } });
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(prompt, "Read @test");
    await screen.findByRole("option", { name: /test 合同.docx/ });
    await user.keyboard("{Enter}");
    expect(sendMessageRequest).not.toHaveBeenCalled();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(sendMessageRequest).toHaveBeenCalled());
    const sent = vi.mocked(sendMessageRequest).mock.lastCall![0];
    expect(sent.file_references ?? []).toEqual([]);
    expect(sent.content).toBe('Read "./test 合同.docx"');
  } finally {
    vi.unstubAllGlobals();
  }
});

it("keeps text and source attachments when the working directory changes", async () => {
  vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
  const user = userEvent.setup();
  const { create } = setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
  const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  const file = new File(["notes"], "notes.md", { type: "text/markdown" });
  fireEvent.paste(prompt, { clipboardData: { files: [file], getData: () => "" } });
  await user.type(prompt, "Review notes");
  expect(within(screen.getByRole("list", { name: "attachments" })).getAllByRole("listitem")).toHaveLength(1);

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
  const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(directory);
  await user.type(directory, "/project-b");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  await waitFor(() => expect(prompt).toHaveValue("Review notes"));
  expect(within(screen.getByRole("list", { name: "attachments" })).getAllByRole("listitem")).toHaveLength(1);
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(sendMessageRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ content: "Review notes", attachments: [file] }),
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    ),
  );
  expect(create).toHaveBeenCalledWith(expect.objectContaining({ configuration: { workspace_dir: "/project-b" } }));
});

it("keeps an attachment when switching workspaces without text", async () => {
  const user = userEvent.setup();
  setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
  const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  const file = new File(["notes"], "notes.md", { type: "text/markdown" });
  fireEvent.paste(prompt, { clipboardData: { files: [file], getData: () => "" } });
  expect(screen.getByRole("list", { name: "attachments" })).toBeInTheDocument();

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
  const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(directory);
  await user.type(directory, "/project-b");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(within(screen.getByRole("list", { name: "attachments" })).getAllByRole("listitem")).toHaveLength(1);
});

it("keeps selected resources when switching workspaces", async () => {
  vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
    items: [{ source: "skill", id: "review", name: "Review", type: "skill", enabled: true, available: true }],
    total: 1,
    list_revision: "r",
    has_more: false,
  });
  const user = userEvent.setup();
  setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
  await user.click(screen.getByRole("button", { name: "composerAddContent" }));
  await user.click(screen.getByRole("button", { name: "composerResourceSkill" }));
  await user.click(await screen.findByTitle("skill:review"));
  expect(screen.getByRole("button", { name: "remove /review" })).toBeVisible();

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
  const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(directory);
  await user.type(directory, "/project-b");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(screen.getByRole("button", { name: "remove /review" })).toBeVisible();
});

it("keeps the current draft when switching back and forth between workspaces", async () => {
  const user = userEvent.setup();
  setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
  const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  await user.type(prompt, "A draft");

  const selectDirectory = async (path: string) => {
    await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
    await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
    const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
    await user.clear(directory);
    await user.type(directory, path);
    await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));
  };

  await selectDirectory("/project-b");
  await waitFor(() => expect(prompt).toHaveValue("A draft"));
  await selectDirectory("/project-a");
  await waitFor(() => expect(prompt).toHaveValue("A draft"));
  await selectDirectory("/project-b");
  await waitFor(() => expect(prompt).toHaveValue("A draft"));
});

it("keeps each workspace's edits separate after the initial copy", async () => {
  const user = userEvent.setup();
  setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
  const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  await user.type(prompt, "A draft");

  const selectDirectory = async (path: string) => {
    await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
    await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
    const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
    await user.clear(directory);
    await user.type(directory, path);
    await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));
  };

  await selectDirectory("/project-b");
  await waitFor(() => expect(prompt).toHaveValue("A draft"));
  await user.clear(prompt);
  await user.type(prompt, "B edited");
  await selectDirectory("/project-a");
  await waitFor(() => expect(prompt).toHaveValue("A draft"));
  await selectDirectory("/project-b");
  await waitFor(() => expect(prompt).toHaveValue("B edited"));
});

it("keeps an existing target workspace draft instead of overwriting it", async () => {
  localStorage.setItem(
    startTaskDraftKey("user-admin", "agent:u-manager", "", "/project-b"),
    JSON.stringify({ text: "B draft" }),
  );
  const user = userEvent.setup();
  setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
  const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  await user.type(prompt, "A draft");

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
  const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(directory);
  await user.type(directory, "/project-b");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  await waitFor(() => expect(prompt).toHaveValue("B draft"));
});

async function selectWorkspace(user: ReturnType<typeof userEvent.setup>, path: string) {
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
  const directory = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(directory);
  await user.type(directory, path);
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));
}

describe("start task draft copies", () => {
  const projectA = startTaskDraftKey("user-admin", "agent:u-manager", "", "/project-a");
  const projectB = startTaskDraftKey("user-admin", "agent:u-manager", "", "/project-b");

  beforeEach(() => {
    vi.mocked(sendMessageRequest)
      .mockReset()
      .mockResolvedValue({} as never);
  });

  it("clears the untouched source draft after sending from the copied workspace", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(prompt, "A draft");
    await selectWorkspace(user, "/project-b");
    await waitFor(() => expect(prompt).toHaveValue("A draft"));
    expect(getComposerDraft(projectA).content.text).toBe("A draft");

    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));

    await waitFor(() => expect(localStorage.getItem(projectB)).toBeNull());
    expect(localStorage.getItem(projectA)).toBeNull();
  });

  it("keeps the source draft when it was edited before the copy is sent", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(prompt, "A draft");
    await selectWorkspace(user, "/project-b");
    await waitFor(() => expect(prompt).toHaveValue("A draft"));
    await selectWorkspace(user, "/project-a");
    await waitFor(() => expect(prompt).toHaveValue("A draft"));
    await user.clear(prompt);
    await user.type(prompt, "A edited");
    await selectWorkspace(user, "/project-b");
    await waitFor(() => expect(prompt).toHaveValue("A draft"));

    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));

    await waitFor(() => expect(localStorage.getItem(projectB)).toBeNull());
    expect(getComposerDraft(projectA).content.text).toBe("A edited");
  });

  it("clears the copied draft when the original workspace sends instead", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(prompt, "A draft");
    await selectWorkspace(user, "/project-b");
    await waitFor(() => expect(prompt).toHaveValue("A draft"));
    await selectWorkspace(user, "/project-a");
    await waitFor(() => expect(prompt).toHaveValue("A draft"));

    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));

    await waitFor(() => expect(localStorage.getItem(projectA)).toBeNull());
    expect(localStorage.getItem(projectB)).toBeNull();
  });

  it("clears the source attachments after sending an attachment-only copy", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    const file = new File(["notes"], "notes.md", { type: "text/markdown" });
    fireEvent.paste(prompt, { clipboardData: { files: [file], getData: () => "" } });
    await selectWorkspace(user, "/project-b");
    expect(within(screen.getByRole("list", { name: "attachments" })).getAllByRole("listitem")).toHaveLength(1);
    expect(getComposerDraft(projectA).attachments).toHaveLength(1);

    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));

    await waitFor(() => expect(localStorage.getItem(projectB)).toBeNull());
    expect(getComposerDraft(projectA).attachments).toHaveLength(0);
    expect(localStorage.getItem(projectA)).toBeNull();
  });

  it("keeps a draft another tab saved while the task is sending", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { configuration: { workspace_dir: "/project-a" } });
    const prompt = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    await user.type(prompt, "A draft");
    const savedInAnotherTab = JSON.stringify({ text: "newer draft" });
    localStorage.setItem(projectA, savedInAnotherTab);

    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));

    await waitFor(() => expect(sendMessageRequest).toHaveBeenCalled());
    expect(localStorage.getItem(projectA)).toBe(savedInAnotherTab);
    await waitFor(() => expect(prompt).toHaveValue("newer draft"));
  });
});

describe("start task targets", () => {
  const openPicker = (user: ReturnType<typeof userEvent.setup>) =>
    user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));

  async function openSquad(user: ReturnType<typeof userEvent.setup>) {
    await openPicker(user);
    await user.click(screen.getByRole("button", { name: "iaSquadEntry" }));
  }

  it("filters real targets, counts the lead once and offers team shortcuts above saved teams", async () => {
    const user = userEvent.setup();
    setup("/new", "test-model", { locale: "zh", managerDisplayName: "Atlas" });
    await user.click(screen.getByRole("button", { name: /这件事交给谁/ }));
    await user.click(screen.getByRole("radio", { name: "智能体 4" }));
    expect(screen.queryByText("Team")).not.toBeInTheDocument();
    const search = screen.getByRole("textbox", { name: "搜索名字、简介或角色" });
    for (const query of ["DATA", "领域"]) {
      fireEvent.change(search, { target: { value: query } });
      expect(screen.getByRole("radio", { name: "全部 1" })).toBeVisible();
      expect(screen.getByText("Worker")).toBeVisible();
      expect(screen.queryByText("Atlas")).not.toBeInTheDocument();
    }
    await user.clear(search);
    await user.click(screen.getByRole("radio", { name: "团队 1" }));
    expect(screen.queryByText("Worker")).not.toBeInTheDocument();
    const team = screen.getByRole("button", { name: "Team 2 位成员" });
    const squad = screen.getByRole("button", { name: "临时组队" });
    expect(squad.compareDocumentPosition(team) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "协作空间 · 仅 Atlas 1 位成员" }));
    expect(screen.getByRole("button", { name: /这件事交给谁.*仅 Atlas/ })).toBeVisible();
  });

  it("does not show team shortcuts or stale teams until the agents arrive", async () => {
    const user = userEvent.setup();
    const { listScionAgents } = await import("@/api/scionRegistry");
    vi.mocked(listScionAgents).mockResolvedValueOnce({ owner: "alice", agents: [] });
    const { loadAgents } = setup("/new", "test-model", { delayAgents: true });
    expect(screen.getByRole("button", { name: /iaTargetLabel.*iaTargetEmptyAll/ })).toBeVisible();
    await openPicker(user);
    expect(screen.getByRole("dialog")).toHaveTextContent("iaTargetEmptyAll");
    expect(screen.queryByText("Team")).not.toBeInTheDocument();
    expect(screen.queryByText("iaSquadEntry")).not.toBeInTheDocument();
    expect(screen.queryByText("iaStartRoomSolo")).not.toBeInTheDocument();
    loadAgents();
    expect(screen.getByText("iaSquadEntry")).toBeVisible();
  });

  it("restores an ad-hoc group and sends only to its members without creating a team", async () => {
    const user = userEvent.setup();
    let historyState: unknown;
    const first = setup("/new", "test-model", {
      onHistoryState: (state) => {
        historyState = state;
      },
    });
    await openSquad(user);
    expect(screen.getByRole("combobox", { name: "scionLeader" })).toHaveTextContent("Manager");
    expect(screen.getByRole("checkbox", { name: "Manager" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Manager" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "iaSquadStart" })).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: "Worker" }));
    expect(screen.getByRole("img", { name: "Worker" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "iaSquadStart" }));
    expect(screen.getByRole("button", { name: /iaTargetLabel.*iaSquadChip/ })).toBeVisible();
    expect(first.onCreateTeam).not.toHaveBeenCalled();
    const editor = screen.getByRole("textbox", { name: "scionInputPlaceholder" });
    expect(editor).toHaveAttribute("placeholder", "iaStartPlaceholderTeam");
    await user.type(editor, "review");
    window.dispatchEvent(new Event("pagehide"));
    first.unmount();

    const { create, open, onCreateTeam } = setup("/new", "test-model", { historyState });
    vi.mocked(sendMessageRequest).mockResolvedValue({} as never);
    await openSquad(user);
    expect(screen.getByRole("checkbox", { name: "Worker" })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "iaSquadBack" }));
    await user.keyboard("{Escape}");
    const restored = screen.getByRole("textbox", { name: "scionInputPlaceholder" });
    expect(restored).toHaveValue("review");
    await user.type(restored, " @Wor");
    await user.keyboard("{Enter}");
    expect(restored).toHaveValue("review @Worker ");
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "send" }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        is_direct: false,
        type: "scion",
        coordinator_id: "manager",
        member_ids: ["manager", "worker"],
        source_team_id: undefined,
      }),
    );
    expect(onCreateTeam).not.toHaveBeenCalled();
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ content: 'review <at user_id="worker">Worker</at>' }),
    );
  });

  it("does not silently drop missing members when reopening a group draft", async () => {
    const user = userEvent.setup();
    const { create } = setup("/new", "test-model", {
      historyState: { draftSelection: { target: 'squad:["u-worker","u-missing"]' } },
    });
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(await screen.findByText("iaSquadMembersMissing")).toBeVisible();
    expect(create).not.toHaveBeenCalled();
  });

  it("keeps the leader and remote member when changing the repository", async () => {
    const user = userEvent.setup();
    const { onCreateTeam } = setup();
    onCreateTeam.mockResolvedValueOnce({
      id: "review",
      title: "Review",
      lead_agent_id: "u-worker",
      member_agent_ids: ["u-manager"],
    });
    await openSquad(user);
    await user.click(screen.getByRole("checkbox", { name: "Worker" }));
    await user.click(screen.getByRole("combobox", { name: "scionLeader" }));
    await user.click(screen.getByRole("option", { name: "Worker" }));
    await user.click(await screen.findByRole("checkbox", { name: "Remote Developer" }));
    await user.click(screen.getByRole("button", { name: "iaSquadStart" }));
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "other/project" }));
    await openSquad(user);
    const remote = await screen.findByRole("checkbox", { name: "Remote Developer" });
    expect(remote).toBeChecked();
    expect(screen.getByRole("button", { name: "iaSquadSaveTeam" })).toBeDisabled();
    await user.click(remote);
    await user.click(screen.getByRole("button", { name: "iaSquadSaveTeam" }));
    expect(screen.getByRole("combobox", { name: "scionLeader" })).toHaveTextContent("Worker");
    await user.type(screen.getByRole("textbox", { name: "teamNameLabel" }), "Review");
    await user.click(screen.getByRole("button", { name: "save" }));
    expect(onCreateTeam).toHaveBeenCalledWith({
      title: "Review",
      lead_agent_id: "u-worker",
      member_agent_ids: ["u-manager", "u-worker"],
    });
  });

  it("retains edits on save failure, then selects the created team before the list refreshes", async () => {
    const user = userEvent.setup();
    const { onCreateTeam, create } = setup();
    onCreateTeam.mockRejectedValueOnce(new Error("Try again")).mockResolvedValueOnce({
      id: "team-new",
      title: "Review",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-worker"],
    });
    await openSquad(user);
    await user.click(screen.getByRole("checkbox", { name: "Worker" }));
    await user.click(screen.getByRole("button", { name: "iaSquadSaveTeam" }));
    const name = screen.getByRole("textbox", { name: "teamNameLabel" });
    await user.type(name, "  ");
    expect(screen.getByRole("button", { name: "save" })).toBeDisabled();
    await user.type(name, "Review");
    fireEvent.keyDown(name, { key: "Enter", isComposing: true });
    expect(onCreateTeam).not.toHaveBeenCalled();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("alert")).toHaveTextContent("Try again");
    expect(name).toHaveValue("  Review");
    expect(screen.getByRole("checkbox", { name: "Worker" })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "save" }));
    expect(onCreateTeam).toHaveBeenLastCalledWith({
      title: "Review",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-manager", "u-worker"],
    });
    expect(await screen.findByRole("button", { name: /iaTargetLabel.*Review/ })).toBeVisible();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
    await user.click(await screen.findByRole("option", { name: "acme/demo" }));
    await user.click(screen.getByRole("button", { name: "taskEntryEmptyRoom" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({ member_ids: ["manager", "worker"], source_team_id: "team-new" }),
    );
  });
});

it("moves pinned targets above groups without selecting them and preserves the order after remount", async () => {
  const user = userEvent.setup();
  const key = `${PINNED_ENTITIES_STORAGE_KEY}:${location.pathname}:user-admin`;
  try {
    const first = setup();
    const openPicker = () => user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    const pinAction = (target: string, action: "iaPin" | "iaUnpin") =>
      within(screen.getByText(target, { exact: true }).closest("li")!).getByRole("button", { name: action });
    await openPicker();
    await user.click(pinAction("Worker", "iaPin"));
    await user.click(pinAction("Team", "iaPin"));
    expect(screen.getByRole("button", { name: /iaTargetLabel.*Manager/ })).toBeInTheDocument();
    first.unmount();

    setup();
    await openPicker();
    const team = pinAction("Team", "iaUnpin");
    const worker = pinAction("Worker", "iaUnpin");
    expect(team.compareDocumentPosition(worker) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const heading = screen.getByRole("button", { name: "iaPinned", expanded: true });
    await user.click(heading);
    expect(team).not.toBeInTheDocument();
    expect(worker).not.toBeInTheDocument();
    await user.click(heading);
    expect(pinAction("Worker", "iaUnpin")).toBeVisible();
    await user.click(pinAction("Team", "iaUnpin"));
    expect(pinAction("Team", "iaPin")).toBeInTheDocument();
  } finally {
    localStorage.removeItem(key);
  }
});

it("selects a slash skill from the shared picker and shows the connector logo", async () => {
  vi.mocked(fetchConversationResourceBatch).mockResolvedValue({
    items: [{ source: "skill", type: "skill", id: "feishu-docs", name: "feishu-docs", available: true, enabled: true }],
    total: 1,
    list_revision: "r",
    has_more: false,
  });
  vi.mocked(sendMessageRequest)
    .mockReset()
    .mockResolvedValue({} as never);
  const { create } = setup();
  const user = userEvent.setup();
  const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  await user.click(editor);
  await user.paste("/fei");
  const option = await screen.findByRole("option", { name: /feishu-docs/ });
  expect(option.querySelector("img")).toHaveAttribute("src", "icons/feishu.png");
  await user.keyboard("{Enter}");
  expect(create).not.toHaveBeenCalled();
  expect(editor).toHaveValue("");
  await user.type(editor, "Summarize the document");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        content: "Summarize the document",
        resource_refs: [{ source: "skill", id: "feishu-docs" }],
      }),
    ),
  );
});

it("shows pasted and dropped attachment drafts and sends restored files only once", async () => {
  vi.mocked(sendMessageRequest)
    .mockReset()
    .mockResolvedValue({} as never);
  const { create } = setup();
  const user = userEvent.setup();
  const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
  const pasted = new File(["image data"], "image.png", { type: "image/png" });
  const dropped = new File(["notes"], "notes.md", { type: "text/markdown" });
  fireEvent.paste(editor, { clipboardData: { files: [pasted], getData: () => "" } });
  fireEvent.drop(editor, { dataTransfer: { files: [pasted, dropped] } });
  const strip = screen.getByRole("list", { name: "attachments" });
  expect(within(strip).getAllByRole("listitem")).toHaveLength(2);
  expect(screen.getByRole("alert")).toHaveTextContent("attachmentDuplicate");
  await user.click(within(strip).getAllByRole("button", { name: "removeAttachmentNamed" })[0]);
  expect(within(strip).getAllByRole("listitem")).toHaveLength(1);
  await user.click(screen.getByRole("button", { name: "undo" }));
  expect(within(strip).getAllByRole("listitem")).toHaveLength(2);
  expect(create).not.toHaveBeenCalled();

  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ content: "", attachments: [pasted, dropped] }),
      expect.objectContaining({ signal: expect.any(AbortSignal), onUploadProgress: expect.any(Function) }),
    ),
  );
});

describe("start composer drafts", () => {
  const key = startTaskDraftKey("user-admin", "agent:u-manager");

  it("keeps early input when the default Agent and its directory finish loading", async () => {
    const { loadAgents } = setup("/new", "test-model", { delayAgents: true, managerDirectory: "/default" });
    const editor = screen.getByRole("textbox", { name: "taskEntryPrompt" });
    fireEvent.change(editor, { target: { value: "Typed before agents loaded" } });
    loadAgents();
    await waitFor(() => expect(editor).toHaveValue("Typed before agents loaded"));
    window.dispatchEvent(new Event("pagehide"));
    expect(localStorage.getItem(startTaskDraftKey("user-admin", "agent:u-manager", "", "/default"))).toContain(
      "Typed before agents loaded",
    );
  });

  it("isolates pending drafts when two workspaces for the same Agent load independently", async () => {
    const route = "/new?agent=u-manager";
    localStorage.setItem(
      startTaskDraftKey("user-admin", "agent:u-manager", "", "/project-b"),
      JSON.stringify({ text: "Project B draft" }),
    );
    const projectA = setup(route, "test-model", {
      delayAgents: true,
      configuration: { workspace_dir: "/project-a" },
    });
    const editorA = within(projectA.container).getByRole("textbox", { name: "taskEntryPrompt" });
    fireEvent.change(editorA, { target: { value: "Project A private draft" } });
    window.dispatchEvent(new Event("pagehide"));

    const projectB = setup(route, "test-model", {
      delayAgents: true,
      configuration: { workspace_dir: "/project-b" },
    });
    projectB.loadAgents();
    const editorB = within(projectB.container).getByRole("textbox", { name: "taskEntryPrompt" });
    expect(editorB).toHaveValue("Project B draft");

    projectA.loadAgents();
    await waitFor(() => expect(editorA).toHaveValue("Project A private draft"));
    expect(editorB).toHaveValue("Project B draft");
  });

  it("restores the recipient and directory recorded in the current history entry", async () => {
    let historyState: unknown;
    const user = userEvent.setup();
    const first = setup("/new", "test-model", {
      onHistoryState: (state) => {
        historyState = state;
      },
    });
    await user.click(screen.getByRole("button", { name: /iaTargetLabel/ }));
    await user.click(screen.getByRole("button", { name: /^Worker/ }));
    await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
    await user.click(screen.getByRole("option", { name: "driveEnterPath" }));
    await user.type(screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" }), "/work/other");
    await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));
    await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Worker draft");
    await user.click(screen.getByRole("button", { name: "Open settings" }));
    await user.click(screen.getByRole("button", { name: "Close settings" }));
    window.dispatchEvent(new Event("pagehide"));
    first.unmount();

    setup("/new", "test-model", { historyState });
    expect(screen.getByRole("button", { name: /iaTargetLabel.*Worker/ })).toBeVisible();
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("Worker draft");
  });

  it("saves the last edit on pagehide, restores it on return, and clears it explicitly", () => {
    const first = setup();
    fireEvent.change(screen.getByRole("textbox", { name: "taskEntryPrompt" }), {
      target: { value: "Unfinished task" },
    });
    window.dispatchEvent(new Event("pagehide"));
    expect(JSON.parse(localStorage.getItem(key) ?? "{}")).toMatchObject({ text: "Unfinished task" });
    first.unmount();

    const returned = setup();
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("Unfinished task");
    fireEvent.click(screen.getByRole("button", { name: "clearDraft" }));
    expect(localStorage.getItem(key)).toBeNull();
    returned.unmount();
    setup();
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("");
  });

  it("isolates prompts and attachments by recipient and workspace when opening a new task", async () => {
    const user = userEvent.setup();
    const options = { configuration: { workspace_dir: "/project-a" } };
    const first = setup("/new?agent=u-manager", "test-model", options);
    await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Private draft");
    await user.upload(screen.getByLabelText("addAttachment"), new File(["private"], "private.txt"));
    expect(screen.getByTitle("private.txt")).toBeVisible();
    first.unmount();

    const otherRecipient = setup("/new?agent=u-worker", "test-model", options);
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("");
    expect(screen.queryByTitle("private.txt")).not.toBeInTheDocument();
    otherRecipient.unmount();

    const otherWorkspace = setup("/new?agent=u-manager", "test-model", {
      configuration: { workspace_dir: "/project-b" },
    });
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("");
    expect(screen.queryByTitle("private.txt")).not.toBeInTheDocument();
    otherWorkspace.unmount();

    setup("/new?agent=u-manager", "test-model", options);
    expect(screen.getByRole("textbox", { name: "taskEntryPrompt" })).toHaveValue("Private draft");
    expect(screen.getByTitle("private.txt")).toBeVisible();
  });

  it("shows restored attachment metadata, requires reselection, and clears after a successful send", async () => {
    const attachment = new File(["file content"], "notes.txt", { type: "text/plain" });
    localStorage.setItem(
      key,
      JSON.stringify({
        text: "Review these notes",
        attachments: [
          {
            id: "draft-notes",
            kind: "file",
            name: attachment.name,
            sizeBytes: attachment.size,
            mediaType: attachment.type,
          },
        ],
      }),
    );
    vi.mocked(sendMessageRequest).mockResolvedValueOnce({
      id: "sent",
      sender_id: "user-admin",
      content: "Review these notes",
    });
    const user = userEvent.setup();
    const { open } = setup();
    expect(screen.getByTitle("notes.txt")).toBeVisible();
    expect(screen.getByText("attachmentReselect")).toBeVisible();
    expect(screen.getByRole("button", { name: "taskEntryStart" })).toBeDisabled();

    await user.upload(screen.getByLabelText("addAttachment"), attachment);
    expect(screen.queryByText("attachmentReselect")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await waitFor(() => expect(open).toHaveBeenCalledWith(room));
    expect(sendMessageRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ content: "Review these notes", attachments: [attachment] }),
      expect.anything(),
    );
    expect(localStorage.getItem(key)).toBeNull();
  });
});

it("searches beyond the first five recent directories and keeps the default and actions available", async ({
  onTestFinished,
}) => {
  const user = userEvent.setup();
  const paths = Array.from({ length: 8 }, (_, i) => `/projects/folder-${i + 1}`);
  localStorage.setItem(TASK_DIRECTORIES_STORAGE_KEY, JSON.stringify(paths));
  onTestFinished(() => localStorage.removeItem(TASK_DIRECTORIES_STORAGE_KEY));
  setup();
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  const menu = within(screen.getByRole("listbox", { name: "iaWorkdirTitle" }));
  const recent = menu.getByRole("group", { name: "driveRecentDirectories" });
  expect(within(recent).getAllByRole("option")).toHaveLength(paths.length);
  const search = screen.getByRole("combobox", { name: "iaWorkdirSearch" });
  await user.type(search, "folder-8");
  expect(within(recent).getAllByRole("option")).toHaveLength(1);
  expect(within(recent).getByRole("option", { name: "folder-8" })).toBeVisible();
  await user.type(search, "x");
  expect(menu.queryByRole("group", { name: "driveRecentDirectories" })).toBeNull();
  for (const name of ["iaWorkdirDefault", "driveBrowseDirectories", "iaWorkdirCsgScionEntry", "driveEnterPath"]) {
    expect(menu.getByRole("option", { name })).toBeVisible();
  }
  expect(menu.getAllByRole("option")).toHaveLength(5);
});

it("checks full paths on each menu opening and forgets only missing folders in the current drive", async ({
  onTestFinished,
}) => {
  const key =
    "csgclaw.taskEntry.driveFolders." + JSON.stringify(["personal-alice", "/Users/alice/CSGDrive/opencsg-stg/alice"]);
  const otherKey = "csgclaw.taskEntry.driveFolders.other";
  onTestFinished(() => {
    localStorage.removeItem(key);
    localStorage.removeItem(otherKey);
  });
  const folders = ["one/Archive", "two/Archive", ""];
  localStorage.setItem(key, JSON.stringify(folders));
  localStorage.setItem(otherKey, JSON.stringify(["one/Archive"]));
  vi.mocked(getMissingDriveDirectories).mockResolvedValueOnce(["one/Archive"]);
  const user = userEvent.setup();
  setup("/new?agent=u-worker", "test-model", {
    authenticated: true,
    historyState: {
      configuration: {
        drive_id: "personal-alice",
        workspace_dir: "/Users/alice/CSGDrive/opencsg-stg/alice/one/Archive",
      },
    },
  });
  const menu = screen.getByRole("combobox", { name: "iaWorkdirTitle" });
  await user.click(menu);
  expect(await screen.findByTitle("two/Archive")).toBeVisible();
  expect(screen.queryByTitle("one/Archive")).toBeNull();
  expect(getMissingDriveDirectories).toHaveBeenCalledWith("personal-alice", folders, expect.any(AbortSignal));
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual(["two/Archive", ""]);
  expect(JSON.parse(localStorage.getItem(otherKey)!)).toEqual(["one/Archive"]);
  expect(menu).toHaveTextContent("iaWorkdirDefault");
  expect(screen.getByRole("alert")).toHaveTextContent("driveRecentMissingReset");
  expect(screen.getByText("two/Archive")).toBeVisible();
  await user.click(screen.getByPlaceholderText("iaWorkdirSearch"));
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
  vi.mocked(getMissingDriveDirectories).mockRejectedValueOnce(new Error("Mount temporarily unavailable"));
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Mount temporarily unavailable");
  expect(screen.queryByTitle("two/Archive")).toBeNull();
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual(["two/Archive", ""]);
  await user.click(screen.getByRole("button", { name: "driveRetry" }));
  expect(await screen.findByTitle("two/Archive")).toBeVisible();
  expect(screen.getByRole("option", { name: /driveMountAll/ })).toBeVisible();
});

it("selects the entire personal drive only after its mount check succeeds", async () => {
  const { create } = setup("/new?agent=u-worker", "test-model", { authenticated: true });
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockRejectedValue(new Error("Drive endpoint unavailable"));
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveBrowseDirectories" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Drive endpoint unavailable");
  expect(screen.queryByRole("radio", { name: "driveMountAll" })).toBeNull();
  expect(screen.getByRole("button", { name: "driveUseAll" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "driveNewProject" })).toBeDisabled();
  vi.mocked(listDriveFiles).mockResolvedValue([]);
  await user.click(screen.getByRole("button", { name: "driveRetry" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "driveUseAll" })).toBeEnabled());
  expect(screen.queryByRole("alert")).toBeNull();
  await user.click(screen.getByRole("button", { name: "driveUseAll" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Check files");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        configuration: expect.objectContaining({
          drive_id: "personal-alice",
          workspace_dir: "/Users/alice/CSGDrive/opencsg-stg/alice",
        }),
      }),
    ),
  );
});

it("uses the current breadcrumb as the working directory and verifies it on confirmation", async () => {
  setup("/new?agent=u-worker", "test-model", { authenticated: true, locale: "zh" });
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => {
    const name = path ? "Archive" : "Reports";
    return [{ name, path: path ? path + "/" + name : name, is_dir: true, mime_type: "", modified_at: "" }];
  });
  await user.click(screen.getByRole("combobox", { name: "工作目录" }));
  await user.click(screen.getByRole("option", { name: "云盘目录" }));
  const dialog = within(await screen.findByRole("dialog", { name: "选择云盘目录" }));
  expect(dialog.queryByRole("radio")).toBeNull();
  expect(dialog.queryByRole("button", { name: "选择 Reports" })).toBeNull();
  expect(dialog.getByText("任务仍可访问整个云盘。")).toBeVisible();
  await user.click(await dialog.findByRole("button", { name: "Reports" }));
  const search = dialog.getByRole("searchbox", { name: "搜索云盘文件夹" });
  await user.type(search, "arch");
  expect(dialog.getByRole("button", { name: "使用这个目录" })).toBeDisabled();
  await user.click(await dialog.findByRole("button", { name: "Archive" }));
  expect(search).toHaveValue("");
  const location = dialog.getByRole("navigation");
  expect(location).toHaveTextContent("Reports");
  expect(within(location).getByText("Archive")).toHaveAttribute("aria-current", "page");
  await user.click(within(location).getByRole("button", { name: "Reports" }));
  expect(within(location).getByText("Reports")).toHaveAttribute("aria-current", "page");
  await user.click(await dialog.findByRole("button", { name: "Archive" }));
  vi.mocked(getMissingDriveDirectories).mockResolvedValueOnce(["Reports/Archive"]);
  await waitFor(() => expect(screen.getByRole("button", { name: "使用这个目录" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "使用这个目录" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Reports/Archive");
  expect(screen.getByRole("dialog")).toBeVisible();
  expect(getMissingDriveDirectories).toHaveBeenCalledWith(
    "personal-alice",
    ["Reports/Archive"],
    expect.any(AbortSignal),
  );
  await user.click(screen.getByRole("button", { name: "使用这个目录" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.getByRole("combobox", { name: "工作目录" })).toHaveTextContent("Archive");
});

it("never confirms the previous directory if the opened project is unavailable", async () => {
  setup("/new?agent=u-worker", "test-model", { authenticated: true });
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => {
    if (path) throw new Error("Project is unavailable");
    return [{ name: "Reports", path: "Reports", is_dir: true, mime_type: "", modified_at: "" }];
  });
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveBrowseDirectories" }));
  const search = await screen.findByRole("searchbox", { name: "driveSearchFolders" });
  await user.type(search, "missing");
  expect(await screen.findByText("driveNoMatchingFolders")).toBeVisible();
  expect(screen.getByRole("button", { name: "driveUseAll" })).toBeDisabled();
  await user.clear(search);
  await user.click(await screen.findByRole("button", { name: "Reports" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Project is unavailable");
  expect(screen.queryByRole("button", { name: "driveUseAll" })).toBeNull();
  expect(screen.getByRole("button", { name: "driveUseFolder" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "driveNewFolder" })).toBeDisabled();
  await user.click(within(screen.getByRole("navigation")).getByRole("button", { name: "driveAllProjects" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "driveUseAll" })).toBeEnabled());
  expect(screen.queryByRole("alert")).toBeNull();
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "cancel" }));
  expect(screen.getByRole("combobox", { name: "iaWorkdirTitle" })).not.toHaveTextContent("Reports");
});

it("checks the mount again when reopening the drive picker and allows retry", async () => {
  setup("/new?agent=u-worker", "test-model", { authenticated: true });
  const user = userEvent.setup();
  const openPicker = async () => {
    await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
    await user.click(screen.getByRole("option", { name: "driveBrowseDirectories" }));
  };
  vi.mocked(listDriveFiles).mockResolvedValue([]);
  await openPicker();
  await screen.findByText("driveNoProjects");
  await user.keyboard("{Escape}");
  vi.mocked(listDriveFiles).mockRejectedValueOnce(new Error("Drive mount failed"));
  await openPicker();
  expect(await screen.findByRole("alert")).toHaveTextContent("Drive mount failed");
  expect(screen.getByRole("button", { name: "driveUseAll" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "driveRetry" }));
  await screen.findByText("driveNoProjects");
  expect(screen.getByRole("button", { name: "driveNewProject" })).toBeEnabled();
});

it("uses Drive visibility for recent folders, folder search and subfolder counts", async ({ onTestFinished }) => {
  const key =
    "csgclaw.taskEntry.driveFolders." + JSON.stringify(["personal-alice", "/Users/alice/CSGDrive/opencsg-stg/alice"]);
  localStorage.setItem(key, JSON.stringify([".config/old"]));
  onTestFinished(() => {
    localStorage.removeItem(key);
    for (const name of Object.keys(localStorage))
      if (name.startsWith(DRIVE_SHOW_HIDDEN_PREFIX)) localStorage.removeItem(name);
  });
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([
    { name: ".config", path: ".config", is_dir: true, mime_type: "", modified_at: "" },
  ]);
  vi.mocked(getDriveChildFolderCounts).mockClear();
  setup("/new?agent=u-worker", "test-model", { authenticated: true });
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  expect(screen.queryByRole("option", { name: "old" })).toBeNull();
  await user.click(screen.getByRole("option", { name: "driveBrowseDirectories" }));
  await screen.findByRole("button", { name: "driveShowHidden" });
  expect(screen.queryByRole("button", { name: ".config" })).toBeNull();
  const input = screen.getByPlaceholderText("driveSearchFolders");
  await user.type(input, "config");
  expect(screen.getByRole("button", { name: "driveUseAll" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: ".config" })).toBeNull();
  await user.clear(input);
  await user.click(screen.getByRole("button", { name: "driveShowHidden" }));
  expect(await screen.findByRole("button", { name: ".config" })).toBeVisible();
  await waitFor(() =>
    expect(getDriveChildFolderCounts).toHaveBeenCalledWith("personal-alice", "", expect.any(AbortSignal), false),
  );
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual([".config/old"]);
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  expect(await screen.findByText("old")).toBeVisible();
});
it("keeps folder creation, browsing and selection available when counts fail", async () => {
  setup("/new?agent=u-worker", "test-model", { authenticated: true });
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => [
    { name: "Child", path: path ? path + "/Child" : "Child", is_dir: true, mime_type: "", modified_at: "" },
  ]);
  const counts = vi.mocked(getDriveChildFolderCounts);
  counts.mockRejectedValueOnce(new Error("counts unavailable")).mockRejectedValueOnce(new Error("counts unavailable"));
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "driveBrowseDirectories" }));
  await waitFor(() => expect(counts).toHaveBeenCalledWith("personal-alice", "", expect.any(AbortSignal), true));
  const child = await screen.findByRole("button", { name: "Child" });
  expect(child).not.toHaveAttribute("aria-description");
  await user.click(screen.getByRole("button", { name: "driveNewProject" }));
  expect(await screen.findByRole("textbox", { name: "driveProjectName" })).toBeVisible();
  await user.keyboard("{Escape}");
  await user.click(child);
  await waitFor(() => expect(counts).toHaveBeenCalledWith("personal-alice", "Child", expect.any(AbortSignal), true));
  await user.click(screen.getByRole("button", { name: "driveNewFolder" }));
  expect(await screen.findByRole("textbox", { name: "driveFolderName" })).toBeVisible();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "driveUseFolder" }));
  expect(screen.getByRole("combobox", { name: "iaWorkdirTitle" })).toHaveTextContent("Child");
});

it("creates a project, then selects its new subfolder for the conversation", async () => {
  const { create } = setup("/new?agent=u-worker", "test-model", { authenticated: true, locale: "zh" });
  const t = createTranslator("zh");
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([]);
  vi.mocked(createDriveDirectory).mockReset().mockResolvedValue(undefined);
  const menu = screen.getByRole("combobox", { name: t("iaWorkdirTitle") });
  await user.click(menu);
  await user.click(screen.getByRole("option", { name: t("driveBrowseDirectories") }));
  const newProject = screen.getByRole("button", { name: "新建项目" });
  await waitFor(() => expect(newProject).toBeEnabled());
  expect(screen.getByRole("button", { name: "使用全部目录" })).toBeEnabled();
  await user.click(newProject);
  let name = screen.getByRole("textbox", { name: "项目名称" });
  expect(name).toHaveValue("新建项目");
  await user.keyboard("{Escape}");
  await waitFor(() => expect(newProject).toHaveFocus());
  expect(createDriveDirectory).not.toHaveBeenCalled();
  await user.click(newProject);
  name = screen.getByRole("textbox", { name: "项目名称" });
  await user.clear(name);
  expect(screen.getByRole("button", { name: "创建" })).toBeDisabled();
  await user.type(name, "bad/name{Enter}");
  expect(await screen.findByText(t("errors.drive_file_invalid_path"))).toBeVisible();
  expect(createDriveDirectory).not.toHaveBeenCalled();
  await user.clear(name);
  vi.mocked(createDriveDirectory).mockRejectedValueOnce({ code: "drive_file_exists" });
  await user.type(name, "Reports{Enter}");
  expect(await screen.findByText(t("errors.drive_file_exists"))).toBeVisible();
  expect(name).toHaveValue("Reports");
  await user.clear(name);
  await user.type(name, "Research{Enter}");
  expect(createDriveDirectory).toHaveBeenLastCalledWith("personal-alice", "Research", true);
  const folder = await screen.findByRole("button", { name: "新建文件夹" });
  await waitFor(() => expect(folder).toBeEnabled());
  await user.click(folder);
  name = screen.getByRole("textbox", { name: "文件夹名称" });
  expect(name).toHaveValue("新建文件夹");
  expect(screen.getByText(t("driveCreateLocation", { path: "全部项目 / Research" }))).toBeVisible();
  await user.clear(name);
  await user.type(name, "Notes{Enter}");
  expect(createDriveDirectory).toHaveBeenLastCalledWith("personal-alice", "Research/Notes", true);
  await user.click(await screen.findByRole("button", { name: "使用这个目录" }));
  await waitFor(() => expect(menu).toHaveTextContent("Notes"));
  await user.type(screen.getByRole("textbox", { name: t("taskEntryPrompt") }), "Check files");
  await user.click(screen.getByRole("button", { name: t("taskEntryStart") }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        configuration: expect.objectContaining({
          drive_id: "personal-alice",
          workspace_dir: "/Users/alice/CSGDrive/opencsg-stg/alice/Research/Notes",
        }),
      }),
    ),
  );
});

it.each(["/new?agent=u-worker", "/new?agent=u-manager"])(
  "uses the signed-in account’s personal drive in the new conversation at %s",
  async (path) => {
    const { create } = setup(path, "test-model", {
      authenticated: true,
      historyState: { configuration: { drive_id: "old-mount", workspace_dir: "/mnt/drive-1" } },
    });
    const user = userEvent.setup();
    expect(screen.queryByRole("button", { name: "driveCloudDrive" })).toBeNull();
    await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
    vi.mocked(listDriveFiles).mockImplementation(async (_id, path) => {
      if (path === "Reports")
        return [{ name: "Archive", path: "Reports/Archive", is_dir: true, mime_type: "", modified_at: "" }];
      if (path) return [];
      return [
        { name: "Reports", path: "Reports", is_dir: true, mime_type: "", modified_at: "" },
        { name: "note.txt", path: "note.txt", is_dir: false, size_bytes: 3, mime_type: "text/plain", modified_at: "" },
      ];
    });
    vi.mocked(getDriveChildFolderCounts).mockResolvedValueOnce({ Reports: 1 });
    await user.click(screen.getByRole("option", { name: "driveBrowseDirectories" }));
    expect(await screen.findByText("driveOneSubfolder")).toBeVisible();
    await user.type(await screen.findByRole("searchbox", { name: "driveSearchFolders" }), "rep");
    expect(screen.queryByRole("button", { name: "note.txt" })).toBeNull();
    expect(getPersonalDrive).toHaveBeenCalled();
    expect(listDriveFiles).toHaveBeenCalledWith("personal-alice", "", expect.anything(), true);
    expect(screen.getByRole("dialog")).toHaveTextContent("driveAllProjects");
    expect(screen.getByRole("dialog")).not.toHaveTextContent("drive-1");
    await user.click(await screen.findByRole("button", { name: "Reports" }));
    await user.click(await screen.findByRole("button", { name: "Archive" }));
    await screen.findByText("driveNoSubfolders");
    await user.click(screen.getByRole("button", { name: "driveUseFolder" }));
    expect(screen.getByRole("combobox", { name: "iaWorkdirTitle" })).toHaveTextContent("Archive");
    await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
    await user.click(await screen.findByRole("option", { name: /Archive/ }));
    await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Check files");
    await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        expect.objectContaining({
          configuration: expect.objectContaining({
            workspace_dir: "/Users/alice/CSGDrive/opencsg-stg/alice/Reports/Archive",
            drive_id: "personal-alice",
          }),
        }),
      ),
    );
  },
);

it("keeps a draft folder and uses the current Drive ID after an upgrade", async () => {
  const folder = "/Users/alice/CSGDrive/opencsg-stg/alice/Reports";
  const { create } = setup("/new?agent=u-worker", "test-model", {
    authenticated: true,
    historyState: { configuration: { drive_id: "legacy-alice", workspace_dir: folder } },
  });
  const user = userEvent.setup();
  await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Check files");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        configuration: expect.objectContaining({ drive_id: "personal-alice", workspace_dir: folder }),
      }),
    ),
  );
});

it("starts a task at the current mount when a saved workspace is outside it", async () => {
  const { create } = setup("/new?agent=u-worker", "test-model", {
    authenticated: true,
    historyState: { configuration: { drive_id: "personal-alice", workspace_dir: "/outside/project" } },
  });
  const user = userEvent.setup();
  await user.type(screen.getByRole("textbox", { name: "taskEntryPrompt" }), "Check files");
  await user.click(screen.getByRole("button", { name: "taskEntryStart" }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        configuration: expect.objectContaining({
          drive_id: "personal-alice",
          workspace_dir: "/Users/alice/CSGDrive/opencsg-stg/alice",
        }),
      }),
    ),
  );
});
