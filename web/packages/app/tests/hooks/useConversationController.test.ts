import { createQueryWrapper } from "../helpers/queryClient";
import { useState } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import {
  buildSlashPickerState,
  normalizeSlashShorthandForPayload,
  slashSkillCommandText,
  slashCommandInputText,
  slashPickerQueryForDraft,
  useConversationController,
} from "@/hooks/workspace/useConversationController";
import type { AgentLike } from "@/models/agents";
import { RoomTypes, type IMData, type LocaleCode, type TranslateFn } from "@/models/conversations";
import { WorkspacePaneTypes } from "@/models/routing";
import { openCSGAuthGuardStub } from "../helpers/openCSGAuthGuard";

vi.mock("@/shared/realtime/imEvents", () => ({
  subscribeIMEvents: () => () => {},
}));

const t: TranslateFn = (key) =>
  ({
    sendFailed: "Failed to send the message. Please retry.",
  })[key] ?? key;

const testData: IMData = {
  current_user_id: "u-admin",
  rooms: [
    {
      id: "room-1",
      is_direct: true,
      members: ["u-admin", "u-manager"],
      messages: [],
      title: "manager",
    },
  ],
  users: [
    {
      accent_hex: "#8b1d2c",
      avatar: "AD",
      id: "u-admin",
      name: "Admin",
      role: "admin",
    },
    {
      accent_hex: "#0f5b66",
      avatar: "MG",
      id: "u-manager",
      name: "manager",
      role: "worker",
    },
  ],
};

function useConversationControllerTestHarness(initialData = testData, agents: AgentLike[] = []) {
  const [data, setData] = useState<IMData | null>(initialData);
  return useConversationController({
    activeConversationId: "room-1",
    activePane: { type: WorkspacePaneTypes.conversation, id: "room-1" },
    agents,
    authBusyProvider: "",
    authStatuses: {},
    data,
    locale: "en" as LocaleCode,
    managerProfile: null,
    managerProfileIncomplete: false,
    hasObservedWorkLease: () => false,
    messageActionBusy: "",
    messageActionFeedback: {},
    navigatePane: () => {},
    onMessageAction: () => {},
    onProviderLogin: async () => {},
    openCSGAuthGuard: openCSGAuthGuardStub(),
    rooms: data?.rooms ?? [],
    selectComputer: () => {},
    selectConversation: () => {},
    setActiveConversationId: () => {},
    setBootstrapData: (value) => {
      setData((current) => (typeof value === "function" ? value(current) : value));
    },
    setShowToolCalls: () => {},
    showToolCalls: false,
    t,
    theme: "light",
    workingParticipantsForRoom: () => [],
  });
}

describe("useConversationController slash skill helpers", () => {
  it("prefers the manager direct conversation for the empty conversation route", async () => {
    const managerData: IMData = {
      ...testData,
      rooms: [
        {
          id: "room-general",
          is_direct: false,
          members: ["u-admin"],
          messages: [],
          title: "general",
        },
        {
          id: "dm-manager",
          is_direct: true,
          members: ["u-admin", "u-manager"],
          messages: [],
          title: "manager",
        },
      ],
    };
    const navigatePane = vi.fn();
    const setActiveConversationId = vi.fn();

    renderHook(
      () =>
        useConversationController({
          activeConversationId: "",
          activePane: { type: WorkspacePaneTypes.conversation, id: "" },
          agents: [],
          authBusyProvider: "",
          authStatuses: {},
          data: managerData,
          locale: "en" as LocaleCode,
          managerProfile: null,
          managerProfileIncomplete: false,
          hasObservedWorkLease: () => false,
          messageActionBusy: "",
          messageActionFeedback: {},
          navigatePane,
          onMessageAction: () => {},
          onProviderLogin: async () => {},
          openCSGAuthGuard: openCSGAuthGuardStub(),
          preferredFallbackConversationId: "dm-manager",
          rooms: managerData.rooms,
          selectComputer: () => {},
          selectConversation: () => {},
          setActiveConversationId,
          setBootstrapData: () => {},
          setShowToolCalls: () => {},
          showToolCalls: false,
          t,
          theme: "light",
          workingParticipantsForRoom: () => [],
        }),
      { wrapper: createQueryWrapper().wrapper },
    );

    await waitFor(() => {
      expect(setActiveConversationId).toHaveBeenCalledWith("dm-manager");
    });
    expect(navigatePane).toHaveBeenCalledWith(
      { type: WorkspacePaneTypes.conversation, id: "dm-manager" },
      managerData.rooms,
      { replace: true },
    );
  });

  it("keeps the skill picker open only while editing the command name", () => {
    expect(slashPickerQueryForDraft("/")).toBe("");
    expect(slashPickerQueryForDraft("  /sk")).toBe("sk");
    expect(slashPickerQueryForDraft("/skill-creator ")).toBeNull();
    expect(slashPickerQueryForDraft("/skill-creator make a skill")).toBeNull();
    expect(slashPickerQueryForDraft("hello /skill-creator")).toBeNull();
  });

  it("hides the legacy new command while retaining skills and other suggestions", () => {
    expect(
      buildSlashPickerState({
        draftText: "/",
        enabled: true,
        skillOptions: [{ name: "skill-creator", description: "Create useful skills" }, { name: "new" }],
      }).candidates,
    ).toEqual([
      { description: "建议创建智能体，不会自动执行", name: "创建智能体", type: "command" },
      { description: "建议创建智能体团队，不会自动执行", name: "创建智能体团队", type: "command" },
      { description: "建议创建房间，不会自动执行", name: "创建房间", type: "command" },
      { description: "Create useful skills", name: "skill-creator", type: "skill" },
    ]);
    expect(
      buildSlashPickerState({
        draftText: "/ne",
        enabled: true,
        skillOptions: [{ name: "skill-creator" }],
      }).candidates,
    ).toEqual([]);
    expect(
      buildSlashPickerState({
        draftText: "/existing prompt",
        enabled: true,
        query: "",
        skillOptions: [{ name: "skill-creator" }],
      }).candidates,
    ).toEqual([
      { description: "建议创建智能体，不会自动执行", name: "创建智能体", type: "command" },
      { description: "建议创建智能体团队，不会自动执行", name: "创建智能体团队", type: "command" },
      { description: "建议创建房间，不会自动执行", name: "创建房间", type: "command" },
      { description: undefined, name: "skill-creator", type: "skill" },
    ]);
  });

  it("shows all three management commands disabled outside the Manager DM", () => {
    const { candidates } = buildSlashPickerState({
      draftText: "/",
      enabled: true,
      canManage: false,
      skillOptions: [{ name: "review" }],
    });
    expect(candidates.slice(0, 3).every((candidate) => candidate.disabled)).toBe(true);
    expect(candidates[3].disabled).toBeUndefined();
  });

  it("selects identically named skills by their relative directories", () => {
    const ids = ["team/tools/review", "user/review"];
    const { candidates } = buildSlashPickerState({
      draftText: "/review",
      enabled: true,
      skillOptions: ids.map((id) => ({ id, name: "review" })),
    });
    expect(candidates.map((item) => item.name)).toEqual(ids);
    for (const id of ids) {
      expect(normalizeSlashShorthandForPayload("/" + id, id)).toBe(slashSkillCommandText(id));
    }
  });

  it("renders selected skills as canonical slash-command XML", () => {
    expect(slashSkillCommandText("skill-creator")).toBe(
      '<slash-command name="use-skill" arg="skill-creator"></slash-command>',
    );
    expect(slashSkillCommandText('a&b"c<d>')).toBe(
      '<slash-command name="use-skill" arg="a&amp;b&quot;c&lt;d&gt;"></slash-command>',
    );
  });

  it("renders skill input as /slug command text", () => {
    expect(slashCommandInputText("skill-creator")).toBe("/skill-creator ");
    expect(slashCommandInputText(" agent-teams ")).toBe("/agent-teams ");
  });

  it("normalizes slash-command shorthand into canonical XML before send", () => {
    expect(normalizeSlashShorthandForPayload("/skill-creator", "skill-creator")).toBe(
      '<slash-command name="use-skill" arg="skill-creator"></slash-command>',
    );
    expect(normalizeSlashShorthandForPayload("/skill-creator build a review", "skill-creator")).toBe(
      '<slash-command name="use-skill" arg="skill-creator"></slash-command> build a review',
    );
    expect(normalizeSlashShorthandForPayload("  /skill-creator   build a review  ", "skill-creator")).toBe(
      '<slash-command name="use-skill" arg="skill-creator"></slash-command> build a review',
    );
    expect(normalizeSlashShorthandForPayload("/new")).toBe(
      '<slash-command name="new" arg="conversation"></slash-command>',
    );
    expect(normalizeSlashShorthandForPayload("/new reset before rebuild")).toBe(
      '<slash-command name="new" arg="conversation"></slash-command> reset before rebuild',
    );
    expect(normalizeSlashShorthandForPayload("/new conversation reset before rebuild")).toBe(
      '<slash-command name="new" arg="conversation"></slash-command> conversation reset before rebuild',
    );
  });

  it("does not normalize invalid shorthand payloads", () => {
    expect(normalizeSlashShorthandForPayload("/skill/../creator")).toBe("/skill/../creator");
    expect(normalizeSlashShorthandForPayload("/")).toBe("/");
    expect(normalizeSlashShorthandForPayload("hello /skill-creator")).toBe("hello /skill-creator");
    expect(normalizeSlashShorthandForPayload("//skill-creator")).toBe("//skill-creator");
  });
});

describe("useConversationController send errors", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("shows the complete API error body when message send fails", async () => {
    const fullError =
      "Error processing message: LLM call failed after retries: API request failed:\n" +
      "Status: 500\n" +
      'Body: {"error":{"message":"Post \\"https://chatgpt.com/backend-api/codex/responses\\": EOF","type":"server_error","code":"internal_server_error","param":null}}';
    const fetchMock = vi.fn<typeof fetch>(async () => new Response(fullError, { status: 500 }));
    vi.stubGlobal("fetch", fetchMock);
    vi.stubGlobal(
      "EventSource",
      class {
        onmessage: ((event: MessageEvent) => void) | null = null;
        onerror: ((event: Event) => void) | null = null;
        close() {}
      },
    );

    const { result } = renderHook(() => useConversationControllerTestHarness(), {
      wrapper: createQueryWrapper().wrapper,
    });
    const editor = document.createElement("div");
    editor.textContent = "hello";

    await act(async () => {
      (result.current.conversationViewProps.editorRef as { current: HTMLDivElement | null }).current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await waitFor(() => expect(result.current.conversationViewProps.draftText).toBe("hello"));

    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    await waitFor(() => expect(result.current.conversationViewProps.composerError).toBe(fullError));
  });
});

describe("useConversationController skill shorthand routing", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it.each([
    { content: "/review check this", skillAvailable: true, outgoing: slashSkillCommandText("review") + " check this" },
    { content: "/opt/project check this", skillAvailable: false, outgoing: "/opt/project check this" },
  ])("sends $content to the on-demand manager", async ({ content, skillAvailable, outgoing }) => {
    const data: IMData = {
      ...testData,
      rooms: [
        {
          ...testData.rooms[0],
          is_direct: false,
          type: RoomTypes.onDemand,
          manager_id: "u-manager",
          members: ["u-admin", "u-manager", "u-worker"],
        },
      ],
    };
    const agents: AgentLike[] = [
      { id: "u-manager", name: "Manager", role: "manager", status: "running" },
      { id: "u-worker", name: "Worker", role: "worker", status: "running" },
    ];
    const fetchMock = vi.fn<typeof fetch>(async (url, init) => {
      if (String(url).includes("skill-summaries") && new URL(String(url), location.href).searchParams.get("search")) {
        return skillAvailable
          ? Response.json({ items: [{ id: "review", name: "review", enabled: true }] })
          : new Response("Unavailable", { status: 503 });
      }
      if (init?.method === "POST" && String(url).endsWith("/messages")) {
        return Response.json({ id: "message-1", room_id: "room-1", content: outgoing });
      }
      return Response.json({ items: [], messages: [] });
    });
    vi.stubGlobal("fetch", fetchMock);
    const { result } = renderHook(() => useConversationControllerTestHarness(data, agents), {
      wrapper: createQueryWrapper().wrapper,
    });
    const editor = document.createElement("div");
    editor.textContent = content;
    await act(async () => {
      (result.current.conversationViewProps.editorRef as { current: HTMLDivElement | null }).current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(
      fetchMock.mock.calls.some(
        ([url]) =>
          String(url).includes("/agents/u-manager/skill-summaries") &&
          new URL(String(url), location.href).searchParams.get("search") === content.split(" ")[0].slice(1),
      ),
    ).toBe(true);
    const send = fetchMock.mock.calls.find(
      ([url, init]) => init?.method === "POST" && String(url).endsWith("/messages"),
    );
    expect(JSON.parse(String(send?.[1]?.body))).toMatchObject({ content: outgoing });
  });
});
