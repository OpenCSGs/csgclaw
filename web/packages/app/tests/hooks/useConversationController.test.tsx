import { clearTestComposerDrafts } from "../helpers/composerDrafts";
import { composerDraftKey } from "@/shared/storage/composerDrafts";
import { createTranslator } from "@/shared/i18n";
import { ACTION_RETRY_COMPUTER_USE } from "@/shared/constants/messages";
import { CLOUD_SEND_CONSENT_STORAGE_KEY } from "@/shared/storage/keys";
import { createQueryWrapper } from "../helpers/queryClient";
import { cloudAgentFixture } from "../helpers/cloudAgentFixture";
import { renderHook, act, waitFor } from "@testing-library/react";
import type { KeyboardEvent as ReactKeyboardEvent } from "react";
import { vi } from "vitest";
import { useConversationController } from "@/hooks/workspace/useConversationController";
import * as scionRooms from "@/api/scionRooms";
import { WorkspacePaneTypes } from "@/models/routing";
import { openCSGAuthGuardStub } from "../helpers/openCSGAuthGuard";
import { MAX_ATTACHMENT_FILE_BYTES } from "@/models/attachments";
import { composerQuoteMaxChips } from "@/models/composerQuotes";
import { renderComposerSegments, type ComposerSegment } from "@/models/composer";
import { resourceSegment } from "@/models/conversationResources";
import { scionCloudAgent } from "@/models/scion";
import {
  applyIMEvent,
  RoomTypes,
  type IMConversation,
  type IMData,
  type IMMessage,
  type IMUser,
  type ThreadView,
  type TranslateFn,
} from "@/models/conversations";
import type { AgentLike } from "@/models/agents";
import type { AgentProfileLike } from "@/models/agents";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane";
import type { SendMessageRequestOptions } from "@/api/im";
import { type OpenCSGAuthGuard, useOpenCSGAuthGuard } from "@/hooks/workspace/useOpenCSGAuthGuard";
import { emptyAuthStatus } from "@/models/auth";
import { fetchAuthStatus } from "@/api/auth";

afterEach(clearTestComposerDrafts);

const subscribeIMEventsMock = vi.fn();
vi.mock("@/api/auth", () => ({ fetchAuthStatus: vi.fn() }));

const apiMocks = vi.hoisted(() => ({
  deleteRoomRequest: vi.fn(),
  fetchThreadRequest: vi.fn(),
  fetchTranscriptPage: vi.fn(),
  inviteRoomUsersRequest: vi.fn(),
  removeRoomUserRequest: vi.fn(),
  sendMessageRequest: vi.fn(),
  steerMessageRequest: vi.fn(),
}));

vi.mock("@/shared/realtime/imEvents", () => ({
  subscribeIMEvents: (handler: (payload: unknown) => void) => subscribeIMEventsMock(handler),
}));

vi.mock("@/api/im", async () => {
  const actual = await vi.importActual<typeof import("@/api/im")>("@/api/im");
  return {
    ...actual,
    deleteRoomRequest: apiMocks.deleteRoomRequest,
    fetchThreadRequest: apiMocks.fetchThreadRequest,
    fetchTranscriptPage: apiMocks.fetchTranscriptPage,
    inviteRoomUsersRequest: apiMocks.inviteRoomUsersRequest,
    removeRoomUserRequest: apiMocks.removeRoomUserRequest,
    sendMessageRequest: apiMocks.sendMessageRequest,
    steerMessageRequest: apiMocks.steerMessageRequest,
  };
});

const t: TranslateFn = (key) => key;

const users: IMUser[] = [
  { id: "u-admin", name: "admin", role: "admin", avatar: "AD", accent_hex: "#dc2626" },
  {
    id: "u-demo",
    name: "demo",
    role: "worker",
    avatar: "avatar/cartoon-3.png",
    accent_hex: "#4f46e5",
  },
];

const directConversation: IMConversation = {
  id: "room-1",
  is_direct: true,
  members: ["u-admin", "u-demo"],
  messages: [],
  title: "demo",
};

type ScrollableMessageList = HTMLElement & {
  setScrollHeight: (value: number) => void;
};

function nextAnimationFrame(): Promise<void> {
  return new Promise((resolve) => {
    if (typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(() => resolve());
      return;
    }
    window.setTimeout(resolve, 0);
  });
}

function createScrollableMessageList(scrollHeight: number, clientHeight: number): ScrollableMessageList {
  const element = document.createElement("section");
  let scrollHeightValue = scrollHeight;
  let scrollTop = 0;
  Object.defineProperties(element, {
    clientHeight: { configurable: true, get: () => clientHeight },
    scrollHeight: { configurable: true, get: () => scrollHeightValue },
    scrollTop: {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value;
      },
    },
  });
  return Object.assign(element, {
    setScrollHeight(value: number) {
      scrollHeightValue = value;
    },
  });
}

function dataWithMessages(messages: IMMessage[]): IMData {
  return {
    current_user_id: "u-admin",
    rooms: [{ ...directConversation, messages }],
    users,
  };
}

function groupConversationData(conversation: IMConversation): IMData {
  return {
    current_user_id: "u-admin",
    rooms: [conversation],
    users: [
      users[0],
      { id: "u-manager", name: "manager", role: "manager", avatar: "MG", accent_hex: "#2563eb" },
      { id: "u-dev", name: "dev", role: "worker", avatar: "DV", accent_hex: "#16a34a" },
      { id: "u-qa", name: "qa", role: "worker", avatar: "QA", accent_hex: "#9333ea" },
    ],
  };
}

function successfulMessage(content = "hello"): IMMessage {
  return {
    id: "msg-user",
    content,
    created_at: "2026-09-16T10:00:00Z",
    sender_id: "u-admin",
  };
}

function composerEditorWithMention(userID: string, userName: string, text: string): HTMLDivElement {
  const editor = document.createElement("div");
  const mention = document.createElement("span");
  mention.dataset.userId = userID;
  mention.dataset.userName = userName;
  mention.textContent = `@${userName}`;
  editor.append(mention, document.createTextNode(text));
  return editor;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, resolve, reject };
}

function renderConversationController(
  options: {
    activeConversationId?: string;
    routedConversationId?: string;
    agents?: AgentLike[];
    data?: IMData;
    managerProfile?: AgentProfileLike | null;
    managerProfileIncomplete?: boolean;
    authStatuses?: Parameters<typeof useConversationController>[0]["authStatuses"];
    cloudCatalog?: Parameters<typeof useConversationController>[0]["cloudCatalog"];
    cloudAvatarMetadata?: Parameters<typeof useConversationController>[0]["cloudAvatarMetadata"];
    scionRegistry?: Parameters<typeof useConversationController>[0]["scionRegistry"];
    addedCloudAgentIDs?: readonly string[];
    locale?: "en" | "zh";
    t?: TranslateFn;
    managerRuntimeUnavailable?: boolean;
    managerRuntimeWarning?: string;
    messageListActive?: boolean;
    openCSGAuthGuard?: OpenCSGAuthGuard;
    navigatePane?: Parameters<typeof useConversationController>[0]["navigatePane"];
    selectComputer?: Parameters<typeof useConversationController>[0]["selectComputer"];
    selectConversation?: Parameters<typeof useConversationController>[0]["selectConversation"];
    setBootstrapData?: (updater: unknown) => void;
    workingParticipantsForRoom?: (roomID: string | null | undefined) => ConversationWorkingParticipant[];
  } = {},
) {
  const agents: AgentLike[] = options.agents ?? [
    {
      id: "u-demo",
      name: "demo",
      role: "worker",
      avatar: "GI",
      runtime_kind: "codex",
      status: "running",
    },
  ];
  const defaultData = dataWithMessages([]);

  return renderHook(
    ({
      activeConversationId = directConversation.id,
      data = defaultData,
      messageListActive = true,
      cloudCatalog,
      addedCloudAgentIDs,
    }) =>
      useConversationController({
        activeConversationId,
        activePane: { type: WorkspacePaneTypes.conversation, id: options.routedConversationId ?? activeConversationId },
        agents,
        authBusyProvider: "",
        authStatuses: options.authStatuses ?? {},
        cloudCatalog,
        cloudAvatarMetadata: options.cloudAvatarMetadata,
        scionRegistry: options.scionRegistry,
        addedCloudAgentIDs,
        data,
        locale: options.locale ?? "en",
        managerProfile: options.managerProfile ?? null,
        managerProfileIncomplete: options.managerProfileIncomplete ?? false,
        managerRuntimeUnavailable: options.managerRuntimeUnavailable,
        managerRuntimeWarning: options.managerRuntimeWarning,
        hasObservedWorkLease: () => false,
        messageActionBusy: "",
        messageActionFeedback: { key: "", message: "" },
        messageListActive,
        navigatePane: options.navigatePane ?? vi.fn(),
        onMessageAction: vi.fn(),
        onProviderLogin: vi.fn(),
        openCSGAuthGuard: options.openCSGAuthGuard ?? openCSGAuthGuardStub(),
        rooms: data.rooms,
        selectComputer: options.selectComputer ?? vi.fn(),
        selectConversation: options.selectConversation ?? vi.fn(),
        setActiveConversationId: vi.fn(),
        setBootstrapData: options.setBootstrapData ?? vi.fn(),
        setShowToolCalls: vi.fn(),
        showToolCalls: false,
        t: options.t ?? t,
        theme: "light",
        workingParticipantsForRoom: options.workingParticipantsForRoom ?? (() => []),
      }),
    {
      wrapper: createQueryWrapper().wrapper,
      initialProps: {
        activeConversationId: options.activeConversationId,
        data: options.data,
        messageListActive: options.messageListActive,
        cloudCatalog: options.cloudCatalog,
        addedCloudAgentIDs: options.addedCloudAgentIDs,
      },
    },
  );
}

describe("useConversationController", () => {
  it("prepares a desktop retry for the requesting agent without sending it", () => {
    const { result } = renderConversationController();
    const action = { id: ACTION_RETRY_COMPUTER_USE, label: "Draft a retry" };
    const retry = (roomID: string) =>
      result.current.conversationViewProps.onMessageAction(action, {
        id: "expired",
        metadata: {
          csgclaw: {
            computer_use_request: { room_id: roomID, agent_id: "u-demo", request_id: "approval", status: "expired" },
          },
        },
      });
    const sentBefore = apiMocks.sendMessageRequest.mock.calls.length;
    act(() => void retry("another-room"));
    expect(result.current.conversationViewProps.draftSegments).toEqual([]);
    act(() => void retry(directConversation.id));
    act(() => void retry(directConversation.id));
    expect(result.current.conversationViewProps.draftSegments).toEqual([
      { type: "mention", userId: "u-demo", userName: expect.any(String) },
      { type: "text", text: " computerUse.approvalRetryPrompt" },
    ]);
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledTimes(sentBefore);
  });

  it.each([false, true])("keeps an explicit route missing from bootstrap (other rooms: %s)", (hasOtherRooms) => {
    const navigatePane = vi.fn();
    const selectComputer = vi.fn();
    const selectConversation = vi.fn();
    const data = dataWithMessages([]);
    renderConversationController({
      activeConversationId: directConversation.id,
      routedConversationId: "missing",
      data: hasOtherRooms ? data : { ...data, rooms: [] },
      navigatePane,
      selectComputer,
      selectConversation,
    });
    expect(navigatePane).not.toHaveBeenCalled();
    expect(selectComputer).not.toHaveBeenCalled();
    expect(selectConversation).not.toHaveBeenCalled();
  });

  it("uses shared avatar metadata without treating it as cloud availability", () => {
    const agent = { ...cloudAgentFixture[0], type: "code" };
    const data = {
      ...dataWithMessages([]),
      rooms: [
        {
          ...directConversation,
          cloud_agent: { agent_id: agent.id, connection_id: agent.connectionID, user_id: "u-demo" },
        },
      ],
    };
    const { result } = renderConversationController({ data, cloudCatalog: null, cloudAvatarMetadata: [agent] });
    expect(result.current.conversationViewProps.usersById.get("u-demo")?.avatar).toBe("avatar/cloud-code.png");
    expect(result.current.conversationViewProps.composerDisabledReason).toBe("cloudChatStatusUnavailable");
  });

  it("blocks cloud sends when the agent is offline, missing, or removed from My agents", async () => {
    const agent = cloudAgentFixture[0];
    const cloudConversation = {
      ...directConversation,
      cloud_agent: { agent_id: agent.id, connection_id: agent.connectionID, user_id: "u-demo" },
    };
    const data = { ...dataWithMessages([]), rooms: [cloudConversation] };
    const addedCloudAgentIDs = [agent.id];
    const { result, rerender } = renderConversationController({ data, cloudCatalog: [agent], addedCloudAgentIDs });
    const editor = document.createElement("div");
    editor.textContent = "Follow-up";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    expect(result.current.conversationViewProps.composerDisabledReason).toBe("");
    apiMocks.sendMessageRequest.mockClear();
    for (const cloudCatalog of [[{ ...agent, status: "offline" as const }], []]) {
      rerender({ data, cloudCatalog, addedCloudAgentIDs });
      expect(result.current.conversationViewProps.composerDisabledReason).toBe("cloudChatOffline");
      await act(async () => result.current.conversationViewProps.onSendMessage());
      expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    }
    rerender({ data, cloudCatalog: [agent], addedCloudAgentIDs: [] });
    expect(result.current.conversationViewProps.composerDisabledReason).toBe("cloudChatRemoved");
    await act(async () => result.current.conversationViewProps.onSendMessage());
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    rerender({ data, cloudCatalog: [agent], addedCloudAgentIDs });
    expect(result.current.conversationViewProps.composerDisabledReason).toBe("");
  });

  it("carries quoted excerpts with the message and clears them after sending", async () => {
    apiMocks.sendMessageRequest.mockClear();
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage("with quote"));
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "my take";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    act(() => {
      result.current.conversationViewProps.onAddQuote!({
        text: "hello\nworld",
        messageID: "m-src",
        author: "Manager",
        time: "22:02",
      });
    });
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(1);

    await act(async () => result.current.conversationViewProps.onSendMessage());

    const payload = apiMocks.sendMessageRequest.mock.lastCall![0];
    expect(payload.content).toBe("> Manager · 22:02\n> hello\n> world\n\nmy take");
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(0);
  });

  it("stops accepting quotes at the cap and leaves the draft alone", () => {
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "draft";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    act(() => {
      for (let index = 0; index < composerQuoteMaxChips + 2; index += 1) {
        result.current.conversationViewProps.onAddQuote!({ text: `excerpt ${index}`, messageID: "m-src" });
      }
    });

    expect(result.current.conversationViewProps.quoteChips).toHaveLength(composerQuoteMaxChips);
    expect(editor.textContent).toBe("draft");
  });

  it("clears the quotes even when the draft changes while sending", async () => {
    apiMocks.sendMessageRequest.mockClear();
    let finish: (message: unknown) => void = () => {};
    apiMocks.sendMessageRequest.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "my take";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
      result.current.conversationViewProps.onAddQuote!({ text: "hello", messageID: "m-src" });
    });

    let sending: Promise<void> = Promise.resolve();
    await act(async () => {
      sending = result.current.conversationViewProps.onSendMessage();
      await Promise.resolve();
    });
    // The user keeps typing while the request is in flight.
    editor.textContent = "my take, edited";
    act(() => result.current.conversationViewProps.onSyncComposer());

    await act(async () => {
      finish(successfulMessage("with quote"));
      await sending;
    });

    // The quote left with that message; the newer draft is the user's.
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(0);
    expect(editor.textContent).toBe("my take, edited");
  });

  it("keeps quotes added during a pending request when the draft is untouched", async () => {
    apiMocks.sendMessageRequest.mockClear();
    let finish: (message: unknown) => void = () => {};
    apiMocks.sendMessageRequest.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "my take";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
      result.current.conversationViewProps.onAddQuote!({ text: "hello", messageID: "m-src" });
    });
    const oldChip = result.current.conversationViewProps.quoteChips[0];

    let sending: Promise<void> = Promise.resolve();
    await act(async () => {
      sending = result.current.conversationViewProps.onSendMessage();
      await Promise.resolve();
    });
    // A new quote arrives while the request is in flight; the body is untouched.
    act(() => {
      result.current.conversationViewProps.onAddQuote!({ text: "world", messageID: "m-src-2" });
    });
    const newChip = result.current.conversationViewProps.quoteChips[0];

    await act(async () => {
      finish(successfulMessage("with quote"));
      await sending;
    });

    const chips = result.current.conversationViewProps.quoteChips;
    expect(chips).toHaveLength(1);
    expect(chips.find((chip) => chip.id === oldChip.id)).toBeUndefined();
    expect(chips.find((chip) => chip.id === newChip.id)?.text).toBe("world");
  });

  it("keeps pending quotes and the edited draft when the body changes while sending", async () => {
    apiMocks.sendMessageRequest.mockClear();
    let finish: (message: unknown) => void = () => {};
    apiMocks.sendMessageRequest.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "my take";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
      result.current.conversationViewProps.onAddQuote!({ text: "hello", messageID: "m-src" });
    });
    const oldChip = result.current.conversationViewProps.quoteChips[0];

    let sending: Promise<void> = Promise.resolve();
    await act(async () => {
      sending = result.current.conversationViewProps.onSendMessage();
      await Promise.resolve();
    });
    // The user edits the body and adds another quote while the request is pending.
    editor.textContent = "my take, edited";
    act(() => {
      result.current.conversationViewProps.onSyncComposer();
      result.current.conversationViewProps.onAddQuote!({ text: "world", messageID: "m-src-2" });
    });
    const newChip = result.current.conversationViewProps.quoteChips[0];

    await act(async () => {
      finish(successfulMessage("with quote"));
      await sending;
    });

    const chips = result.current.conversationViewProps.quoteChips;
    expect(chips).toHaveLength(1);
    expect(chips.find((chip) => chip.id === oldChip.id)).toBeUndefined();
    expect(chips.find((chip) => chip.id === newChip.id)?.text).toBe("world");
    expect(editor.textContent).toBe("my take, edited");
  });

  it("keeps every quote when the send fails", async () => {
    apiMocks.sendMessageRequest.mockClear();
    apiMocks.sendMessageRequest.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "my take";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
      result.current.conversationViewProps.onAddQuote!({ text: "hello", messageID: "m-src" });
    });
    const chip = result.current.conversationViewProps.quoteChips[0];

    await act(async () => result.current.conversationViewProps.onSendMessage());

    // Nothing left the composer, so the quote is still the user's to retry with.
    expect(result.current.conversationViewProps.quoteChips.map((current) => current.id)).toEqual([chip.id]);
    expect(editor.textContent).toBe("my take");
  });

  it("says why the eleventh quote is refused instead of dropping it", async () => {
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    // Let the bootstrap effects settle first: a late clear of composerError
    // would otherwise wipe the message this test is about.
    await act(async () => {});
    act(() => {
      for (let index = 0; index < 10; index += 1) {
        result.current.conversationViewProps.onAddQuote!({ text: `excerpt ${index}`, messageID: `m-${index}` });
      }
    });
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(10);
    expect(result.current.conversationViewProps.composerError).toBe("");

    act(() => result.current.conversationViewProps.onAddQuote!({ text: "one too many", messageID: "m-extra" }));

    // Over the cap the click has to explain itself: an unchanged list alone
    // reads as a dead button.
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(10);
    expect(result.current.conversationViewProps.composerError).toMatch(/limit/i);
  });

  it("refuses to send a slash command while quotes are attached", async () => {
    apiMocks.sendMessageRequest.mockClear();
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "/new";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
      result.current.conversationViewProps.onAddQuote!({ text: "hello", messageID: "m-src" });
    });

    await act(async () => result.current.conversationViewProps.onSendMessage());

    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toMatch(/slash/i);
  });

  it("sends a Scion follow-up without a confirmation or a saved consent preference", async () => {
    const agent = scionCloudAgent({
      agent_id: "remote-dev",
      canonical_name: "acme/dev",
      display_name: "Developer",
      namespace: "acme",
      created_by: "alice",
      description: "",
      favorite: true,
      capacity: { online_workers: 1, schedulable_slots: 1 },
      intake: { state: "accepting" },
      repo_scope_policy: { mode: "no_repo" },
      version_detail: {},
    });
    const room: IMConversation = {
      ...directConversation,
      cloud_agent: { provider: "scion", agent_id: "remote-dev", connection_id: "", user_id: "u-demo" },
    };
    apiMocks.sendMessageRequest.mockResolvedValueOnce(successfulMessage("Follow-up"));
    const data = { ...dataWithMessages([]), rooms: [room] };
    const { result, rerender } = renderConversationController({ data, cloudCatalog: [agent] });
    for (const [state, workers, reason] of [
      ["full", 1, "scionChatBusy"],
      ["accepting", 1, "scionChatBusy"],
      ["paused", 1, "scionChatPaused"],
      ["offline", 0, "cloudChatOffline"],
    ] as const) {
      const unavailable = scionCloudAgent({
        ...agent.scion!,
        intake: { state },
        capacity: { online_workers: workers, schedulable_slots: 0 },
      });
      rerender({ data, cloudCatalog: [unavailable] });
      expect(result.current.conversationViewProps.composerDisabledReason).toBe(reason);
    }
    rerender({ data, cloudCatalog: [agent] });
    expect(result.current.conversationViewProps.composerDisabledReason).toBe("");
    const editor = document.createElement("div");
    editor.textContent = "Follow-up";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => result.current.conversationViewProps.onSendMessage());
    expect(result.current.conversationViewProps.cloudSendConfirmation).toBeNull();
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ room_id: room.id, content: "Follow-up", attachments: [] }),
      expect.anything(),
    );
    expect(localStorage.getItem(CLOUD_SEND_CONSENT_STORAGE_KEY)).toBeNull();
  });

  it("confirms cloud conversation sends and remembers an explicit opt-out", async () => {
    const cloudConversation = {
      ...directConversation,
      cloud_agent: { agent_id: "agt_cloud", connection_id: "conn", user_id: "u-demo" },
    };
    apiMocks.sendMessageRequest.mockClear();
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage("/literal @demo"));
    const { result } = renderConversationController({
      data: { ...dataWithMessages([]), rooms: [cloudConversation] },
      managerProfileIncomplete: true,
      cloudCatalog: [{ ...cloudAgentFixture[0], id: "agt_cloud", connectionID: "conn" }],
      addedCloudAgentIDs: ["agt_cloud"],
    });
    const editor = document.createElement("div");
    editor.textContent = "/literal @demo";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => result.current.conversationViewProps.onSendMessage());
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    try {
      await act(async () => result.current.conversationViewProps.cloudSendConfirmation!.onConfirm(true));
      expect(apiMocks.sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({
          content: "/literal @demo",
          attachments: [],
          resource_refs: [],
          file_references: [],
        }),
        expect.anything(),
      );
      editor.textContent = "Follow-up";
      act(() => result.current.conversationViewProps.onSyncComposer());
      await act(async () => result.current.conversationViewProps.onSendMessage());
      expect(result.current.conversationViewProps.cloudSendConfirmation).toBeNull();
      expect(apiMocks.sendMessageRequest).toHaveBeenLastCalledWith(
        expect.objectContaining({ content: "Follow-up" }),
        expect.anything(),
      );
    } finally {
      localStorage.removeItem(CLOUD_SEND_CONSENT_STORAGE_KEY);
      apiMocks.sendMessageRequest.mockReset();
    }
  });

  it.each([
    ["zh", "网络连接失败，请检查网络后重试。"],
    ["en", "The network request failed. Check your connection and try again."],
  ] as const)("localizes fetch failures in %s", async (locale, expectedMessage) => {
    const { result } = renderConversationController({
      data: dataWithMessages([]),
      locale,
      t: (key) => (key === "sendNetworkError" ? expectedMessage : key),
    });
    apiMocks.sendMessageRequest.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    const editor = document.createElement("div");
    editor.textContent = "hello";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(result.current.conversationViewProps.composerError).toBe(expectedMessage);
  });

  it("does not restore a deleted attachment from a late poll when no thread is open", async () => {
    const original: IMMessage = {
      id: "with-file",
      sender_id: "u-admin",
      content: "File",
      attachments: [{ id: "file", name: "file.txt", url: "file.txt", size: 1, content_type: "text/plain" }],
    };
    let data = dataWithMessages([original]);
    const snapshot = deferred<IMMessage[]>();
    apiMocks.fetchTranscriptPage.mockReturnValueOnce(
      snapshot.promise.then((messages) => ({ messages, has_more: false, etag: "" })),
    );
    const { result } = renderConversationController({
      data,
      setBootstrapData: (updater) => {
        data = typeof updater === "function" ? (updater as (current: IMData) => IMData)(data) : data;
      },
    });
    expect(apiMocks.fetchTranscriptPage).toHaveBeenCalledWith(directConversation.id, "", "", expect.any(AbortSignal));
    const event = { type: "room.attachment_deleted", room_id: directConversation.id, attachment_id: "file" };
    act(() => {
      data = applyIMEvent(data, event);
      result.current.handleRealtimeEvent(event);
    });
    await act(async () => {
      snapshot.resolve([original]);
    });
    expect(data.rooms[0].messages[0].attachments).toEqual([]);
  });

  it.each(["thread.created", "thread.updated"])(
    "invalidates an in-flight snapshot on %s without an open thread",
    async (type) => {
      const root = successfulMessage("Question");
      let data = dataWithMessages([root]);
      const snapshot = deferred<IMMessage[]>();
      apiMocks.fetchTranscriptPage.mockReturnValueOnce(
        snapshot.promise.then((messages) => ({ messages, has_more: false, etag: "" })),
      );
      const { result } = renderConversationController({
        data,
        setBootstrapData: (updater) => {
          data = typeof updater === "function" ? (updater as (current: IMData) => IMData)(data) : data;
        },
      });
      const event = {
        type,
        thread: { room_id: directConversation.id, root, summary: { root_id: root.id, reply_count: 1 } },
      };
      act(() => {
        data = applyIMEvent(data, event);
        result.current.handleRealtimeEvent(event);
      });
      await act(async () => {
        snapshot.resolve([root, { ...root, id: "stale" }]);
      });
      expect(data.rooms[0].messages.map((message) => message.id)).toEqual([root.id]);
      expect(data.rooms[0].messages[0].thread?.reply_count).toBe(1);
    },
  );

  it("invalidates snapshots for every room when a user is deleted", async () => {
    const root = successfulMessage("Question");
    const removed = { id: "removed", sender_id: "u-demo", content: "Reply" };
    let data = dataWithMessages([root, removed]);
    data.rooms[0].members = ["u-admin", "u-demo", "u-other"];
    const snapshot = deferred<IMMessage[]>();
    apiMocks.fetchTranscriptPage.mockReturnValueOnce(
      snapshot.promise.then((messages) => ({ messages, has_more: false, etag: "" })),
    );
    const { result } = renderConversationController({
      data,
      setBootstrapData: (updater) => {
        data = typeof updater === "function" ? (updater as (current: IMData) => IMData)(data) : data;
      },
    });
    const event = { type: "user.deleted", user: { id: "u-demo" } };
    act(() => {
      data = applyIMEvent(data, event);
      result.current.handleRealtimeEvent(event);
    });
    await act(async () => {
      snapshot.resolve([root, removed]);
    });
    expect(data.rooms).toHaveLength(1);
    expect(data.rooms[0].messages.map((message) => message.id)).toEqual([root.id]);
  });

  beforeEach(() => {
    localStorage.clear();
    subscribeIMEventsMock.mockReset();
    subscribeIMEventsMock.mockReturnValue(() => {});
    apiMocks.deleteRoomRequest.mockReset();
    apiMocks.fetchThreadRequest.mockReset();
    apiMocks.fetchTranscriptPage.mockReset().mockRejectedValue(new Error("No snapshot configured"));
    apiMocks.inviteRoomUsersRequest.mockReset();
    apiMocks.removeRoomUserRequest.mockReset();
    apiMocks.sendMessageRequest.mockReset();
  });

  it("mentions local agents by their bound names and keeps the recipient ID and remote member", () => {
    const room: IMConversation = {
      ...directConversation,
      type: RoomTypes.scion,
      is_direct: false,
      scion_repository: "acme/demo",
      members: ["u-admin", "user-bgsd5a", "user-r2rpxp"],
      scion_remote_members: [{ id: "remote", agent_id: "dev", name: "dev-1", created_by: "alice" }],
    };
    const data = groupConversationData(room);
    data.users.push(
      { id: "user-bgsd5a", name: "bgsd5a", role: "worker" },
      { id: "user-r2rpxp", name: "r2rpxp", role: "worker" },
    );
    const { result } = renderConversationController({
      activeConversationId: room.id,
      data,
      agents: [
        { id: "agent-bgsd5a", user_id: "user-bgsd5a", name: "产品经理 1.0", role: "worker" },
        { id: "agent-r2rpxp", user_id: "user-r2rpxp", name: "后端工程师 1.0", role: "worker" },
      ],
    });
    const editor = document.createElement("div");
    editor.textContent = "@";
    document.body.append(editor);
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      window.getSelection()!.collapse(editor.firstChild, 1);
      result.current.conversationViewProps.onSyncComposer();
    });
    const { mentionCandidates, onApplyMention, mentionableUsersByName } = result.current.conversationViewProps;
    expect(mentionCandidates).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: "user-bgsd5a", display_name: "产品经理 1.0" }),
        expect.objectContaining({ id: "user-r2rpxp", display_name: "后端工程师 1.0" }),
        expect.objectContaining({ id: "user-scion-dev", display_name: "dev-1 · Scion" }),
      ]),
    );
    expect(mentionableUsersByName.get("产品经理 1.0")?.id).toBe("user-bgsd5a");
    act(() => onApplyMention(mentionCandidates.find((user) => user.id === "user-bgsd5a")!));
    expect(result.current.conversationViewProps.draftSegments[0]).toEqual({
      type: "mention",
      userId: "user-bgsd5a",
      userName: "产品经理 1.0",
    });
    editor.remove();
  });

  it("opens # in the bound room, inserts the selected review and checks its revision before sending", async () => {
    const room: IMConversation = {
      ...directConversation,
      type: RoomTypes.scion,
      is_direct: false,
      scion_repository: "acme/demo",
      members: ["u-admin", "u-dev"],
      coordinator_id: "u-dev",
    };
    const review = {
      repository: "acme/demo",
      object_type: "review" as const,
      object_id: "32",
      revision: "2",
      label: "review · #32 · v2",
      url: "https://scion.opencsg.com/acme/demo/reviews/32?revision=2",
    };
    const search = vi
      .spyOn(scionRooms, "searchScionReferences")
      .mockResolvedValueOnce({ references: [{ ...review, object_type: "issue" }, review] })
      .mockResolvedValueOnce({ references: [{ ...review, revision: "3" }] })
      .mockResolvedValueOnce({ references: [review] });
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage());
    const { result } = renderConversationController({
      activeConversationId: room.id,
      data: groupConversationData(room),
      agents: [{ id: "u-dev", name: "dev", role: "worker", status: "running" }],
    });
    const editor = document.createElement("div");
    editor.textContent = "#";
    document.body.append(editor);
    const view = () => result.current.conversationViewProps;
    act(() => {
      view().editorRef.current = editor;
      window.getSelection()!.collapse(editor.firstChild, 1);
      view().onSyncComposer();
    });
    expect(view().scionReferencePicker.scionReferenceOpen).toBe(true);
    const key = (key: string) =>
      act(() =>
        view().onComposerKeyDown({ key, preventDefault: vi.fn() } as unknown as ReactKeyboardEvent<HTMLElement>),
      );
    key("Enter");
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    await waitFor(() => expect(view().scionReferencePicker.scionReferences).toHaveLength(2));
    expect(search).toHaveBeenCalledWith("acme/demo", "", expect.any(AbortSignal));
    key("ArrowDown");
    key("Enter");
    expect(view().draftSegments[0]).toMatchObject({
      type: "scion-reference",
      objectType: "review",
      objectID: "32",
      revision: "2",
    });
    expect(view().scionReferencePicker.scionReferenceOpen).toBe(false);
    await act(async () => view().onSendMessage());
    expect(view().composerError).toBe("scionReferenceRevisionChanged");
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    await act(async () => view().onSendMessage());
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ content: expect.stringContaining("<scion_ref>") }),
      expect.anything(),
    );
    search.mockRestore();
    editor.remove();
  });

  it("debounces # searches, keeps the previous list visible and cancels on space", async () => {
    const room = { ...directConversation, scion_repository: "acme/demo" };
    const reference: scionRooms.ScionReference = {
      repository: "acme/demo",
      object_type: "issue",
      object_id: "44",
      label: "issue · #44 · Search",
      url: "https://scion.opencsg.com/acme/demo/issues/44",
    };
    const pending = deferred<{ references: scionRooms.ScionReference[] }>();
    const search = vi
      .spyOn(scionRooms, "searchScionReferences")
      .mockResolvedValueOnce({ references: [reference] })
      .mockReturnValueOnce(pending.promise);
    const { result } = renderConversationController({ data: groupConversationData(room) });
    const view = () => result.current.conversationViewProps;
    const editor = document.createElement("div");
    document.body.append(editor);
    const type = (value: string) => {
      editor.textContent = value;
      act(() => {
        view().editorRef.current = editor;
        window.getSelection()!.collapse(editor.firstChild, value.length);
        view().onSyncComposer();
      });
    };
    vi.useFakeTimers();
    try {
      type("#");
      await act(() => vi.advanceTimersByTimeAsync(250));
      type("#4");
      await act(() => vi.advanceTimersByTimeAsync(150));
      type("#44");
      expect(view().scionReferencePicker.scionReferences).toEqual([reference]);
      expect(view().scionReferencePicker.scionReferenceLoading).toBe(true);
      act(() => view().scionReferencePicker.onApplyScionReference(reference));
      expect(editor.textContent).toBe("#44");
      await act(() => vi.advanceTimersByTimeAsync(250));
      expect(search.mock.calls.map(([, query]) => query)).toEqual(["", "44"]);
      type("#44 ");
      expect(view().scionReferencePicker.scionReferenceOpen).toBe(false);
      expect(search.mock.calls[1][2].aborted).toBe(true);
      type("#44 more");
      await act(async () => pending.resolve({ references: [reference] }));
      expect(view().scionReferencePicker.scionReferences).toEqual([]);
      expect(view().scionReferencePicker.scionReferenceOpen).toBe(false);
      expect(editor.textContent).toBe("#44 more");
    } finally {
      vi.useRealTimers();
      search.mockRestore();
      editor.remove();
    }
  });

  it("lets an unbound room choose a repository and dismiss # without reopening on keyup", async () => {
    const repositories = vi.spyOn(scionRooms, "scionRepositories").mockResolvedValue({
      repos: ["acme/zeta", "acme/demo"],
      truncated: false,
    });
    const search = vi.spyOn(scionRooms, "searchScionReferences").mockResolvedValue({ references: [] });
    const { result } = renderConversationController();
    const view = () => result.current.conversationViewProps;
    const editor = document.createElement("div");
    editor.textContent = "#32";
    document.body.append(editor);
    act(() => {
      view().editorRef.current = editor;
      window.getSelection()!.collapse(editor.firstChild, 3);
      view().onSyncComposer();
    });
    await waitFor(() =>
      expect(view().scionReferencePicker.scionReferenceRepositories).toEqual(["acme/demo", "acme/zeta"]),
    );
    act(() => view().scionReferencePicker.onSelectScionReferenceRepository("acme/demo"));
    await waitFor(() => expect(search).toHaveBeenCalledWith("acme/demo", "32", expect.any(AbortSignal)));
    act(() =>
      view().onComposerKeyDown({
        key: "Escape",
        preventDefault: vi.fn(),
      } as unknown as ReactKeyboardEvent<HTMLElement>),
    );
    act(() => view().onSyncComposer());
    expect(view().scionReferencePicker.scionReferenceOpen).toBe(false);
    expect(editor.textContent).toBe("#32");
    repositories.mockRestore();
    search.mockRestore();
    editor.remove();
  });

  it("retries repository discovery when # is reopened after a failure", async () => {
    const repositories = vi
      .spyOn(scionRooms, "scionRepositories")
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ repos: ["acme/demo", "acme/zeta"], truncated: false });
    const { result } = renderConversationController();
    const view = () => result.current.conversationViewProps;
    const editor = document.createElement("div");
    document.body.append(editor);
    const sync = (value: string) => {
      editor.textContent = value;
      act(() => {
        view().editorRef.current = editor;
        window.getSelection()!.collapse(editor.firstChild ?? editor, value.length);
        view().onSyncComposer();
      });
    };
    sync("#");
    await waitFor(() => expect(view().scionReferencePicker.scionReferenceError).toBeTruthy());
    sync("");
    sync("#");
    await waitFor(() =>
      expect(view().scionReferencePicker.scionReferenceRepositories).toEqual(["acme/demo", "acme/zeta"]),
    );
    expect(repositories).toHaveBeenCalledTimes(2);
    repositories.mockRestore();
    editor.remove();
  });

  it.each([false, undefined])("hides cloud resource selection without a read capability (%s)", (cloudReadAvailable) => {
    const cloud = { ...cloudAgentFixture[0], cloudReadAvailable, type: "csgclaw" };
    const conversation = {
      ...directConversation,
      cloud_agent: { agent_id: cloud.id, connection_id: cloud.connectionID, user_id: "u-demo" },
    };
    const { result } = renderConversationController({
      data: { ...dataWithMessages([]), rooms: [conversation] },
      cloudCatalog: [cloud],
      addedCloudAgentIDs: [cloud.id],
    });
    expect(result.current.conversationViewProps.resourceAgentID).toBe("");
  });

  it("sends selected cloud resources through the persisted message API", async () => {
    const cloud = { ...cloudAgentFixture[0], cloudReadAvailable: true, type: "csgclaw" };
    const conversation = {
      ...directConversation,
      cloud_agent: { agent_id: cloud.id, connection_id: cloud.connectionID, user_id: "u-demo" },
    };
    const { result } = renderConversationController({
      data: { ...dataWithMessages([]), rooms: [conversation] },
      cloudCatalog: [cloud],
      addedCloudAgentIDs: [cloud.id],
    });
    const resource = { source: "skill" as const, id: "review", type: "skill" as const, name: "Review" };
    act(() => result.current.conversationViewProps.onPickResources([resource]));
    expect(result.current.conversationViewProps.resourceAgentID).toMatch(/^cloud-resource:/);
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage(""));
    await act(async () => result.current.conversationViewProps.onSendMessage());
    await act(async () => result.current.conversationViewProps.cloudSendConfirmation!.onConfirm(true));
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        room_id: conversation.id,
        content: "",
        resource_refs: [{ source: "skill", id: "review" }],
      }),
      expect.anything(),
    );
    expect(result.current.conversationViewProps.draftSegments).toEqual([]);
  });

  it.each([
    ["executor_resources_unsupported", "errors.executor_resources_unsupported"],
    ["cloud_resources_unavailable", "cloudResourceSendFailed"],
    ["resource_service_unavailable", "cloudResourceSendFailed"],
    ["cloud_endpoint_unavailable", "errors.cloud_endpoint_unavailable"],
    ["cloud_resource_access_denied", "errors.cloud_resource_access_denied"],
  ])("localizes cloud resource send errors for %s and preserves the selected skill", async (code, copyKey) => {
    for (const locale of ["zh", "en"] as const) {
      const t = createTranslator(locale);
      const cloud = { ...cloudAgentFixture[0], cloudReadAvailable: true, type: "csgclaw" };
      const conversation = {
        ...directConversation,
        cloud_agent: { agent_id: cloud.id, connection_id: cloud.connectionID, user_id: "u-demo" },
      };
      const view = renderConversationController({
        data: { ...dataWithMessages([]), rooms: [conversation] },
        cloudCatalog: [cloud],
        addedCloudAgentIDs: [cloud.id],
        locale,
        t,
      });
      act(() =>
        view.result.current.conversationViewProps.onPickResources([
          { source: "skill", id: "review", type: "skill", name: "Review" },
        ]),
      );
      apiMocks.sendMessageRequest.mockRejectedValue({
        code,
        status: 409,
        message: "Cloud agent resources could not be read",
      });
      await act(async () => view.result.current.conversationViewProps.onSendMessage());
      if (view.result.current.conversationViewProps.cloudSendConfirmation) {
        await act(async () => view.result.current.conversationViewProps.cloudSendConfirmation!.onConfirm(true));
      }
      expect(view.result.current.conversationViewProps.sendError).toBe(t(copyKey));
      expect(view.result.current.conversationViewProps.sendError).not.toContain(
        "Cloud agent resources could not be read",
      );
      expect(view.result.current.conversationViewProps.draftSegments).toEqual([
        expect.objectContaining({ type: "resource", resource: expect.objectContaining({ id: "review" }) }),
      ]);
      view.unmount();
    }
  });

  it.each(["composer", "thread"])("%s 保留失败选择，重试复用请求身份，成功后清空资源", async (scope) => {
    const root = { id: "root", content: "任务", sender_id: "u-admin" };
    const { result } = renderConversationController({
      data: dataWithMessages([root]),
      agents: [{ id: "u-demo", name: "demo", role: "worker", runtime_kind: "codex", status: "running" }],
    });
    const selected = [{ source: "skill" as const, id: "review", type: "skill" as const, name: "review" }];
    if (scope === "thread") {
      await act(async () => result.current.conversationViewProps.onOpenThread(root));
      act(() => result.current.conversationViewProps.onPickThreadResources(selected));
    } else {
      act(() => result.current.conversationViewProps.onPickResources(selected));
    }
    const send = () =>
      scope === "thread"
        ? result.current.conversationViewProps.onSendThreadReply()
        : result.current.conversationViewProps.onSendMessage();
    const segments = () =>
      scope === "thread"
        ? result.current.conversationViewProps.threadDraftSegments
        : result.current.conversationViewProps.draftSegments;
    apiMocks.sendMessageRequest.mockRejectedValueOnce({ code: "resource_disabled", message: "资源停用" });
    await act(async () => {
      await send();
    });
    expect(segments()).toEqual([expect.objectContaining({ type: "resource", agentID: "u-demo" })]);
    const first = apiMocks.sendMessageRequest.mock.calls[0][0];
    expect(first).toMatchObject({ content: "", resource_refs: [{ source: "skill", id: "review" }] });
    if (scope === "thread") expect(first.relates_to).toEqual({ rel_type: "m.thread", event_id: "root" });
    apiMocks.sendMessageRequest.mockResolvedValueOnce(successfulMessage(""));
    apiMocks.fetchThreadRequest.mockResolvedValue({ root, replies: [] });
    await act(async () => {
      await send();
    });
    expect(apiMocks.sendMessageRequest.mock.calls[1][0].client_message_id).toBe(first.client_message_id);
    expect(segments()).toEqual([]);
    act(() =>
      scope === "thread"
        ? result.current.conversationViewProps.onPickThreadResources([{ ...selected[0], id: "other" }])
        : result.current.conversationViewProps.onPickResources([{ ...selected[0], id: "other" }]),
    );
    apiMocks.sendMessageRequest.mockResolvedValueOnce(successfulMessage(""));
    await act(async () => {
      await send();
    });
    expect(apiMocks.sendMessageRequest.mock.calls[2][0].client_message_id).not.toBe(first.client_message_id);
  });

  it("rechecks the group file policy at send when membership changes mid-draft", async () => {
    vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
    try {
      const room = {
        ...directConversation,
        is_direct: false,
        type: RoomTypes.free,
        members: ["u-admin", "u-dev"],
        configuration: { workspace_dir: "/shared" },
      };
      const data = groupConversationData(room);
      const { result, rerender } = renderConversationController({
        data,
        agents: [{ id: "u-dev", name: "dev", role: "worker", runtime_kind: "codex", status: "running" }],
      });
      const editor = document.createElement("div");
      const file = { source: "workspace" as const, agent_id: "u-dev", path: "docs/report.md" };
      act(() => {
        result.current.conversationViewProps.editorRef.current = editor;
        renderComposerSegments(editor, [
          { type: "file", text: "@report.md", reference: { ...file, label: "report.md", name: "report.md" } },
        ]);
        result.current.conversationViewProps.onSyncComposer();
      });
      rerender({ data: groupConversationData({ ...room, members: [...room.members, "u-qa"] }) });
      apiMocks.sendMessageRequest.mockClear().mockRejectedValue({ message: "retry" });
      await act(async () => {
        await result.current.conversationViewProps.onSendMessage();
      });
      expect(apiMocks.sendMessageRequest.mock.lastCall![0].file_references).toEqual([file]);
      rerender({ data });
      apiMocks.sendMessageRequest.mockResolvedValueOnce(successfulMessage(""));
      await act(async () => {
        await result.current.conversationViewProps.onSendMessage();
      });
      expect(apiMocks.sendMessageRequest.mock.lastCall![0]).toMatchObject({
        content: '"./docs/report.md"',
        file_references: [],
        metadata: { local_file_paths: true },
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each([true, false])(
    "resolves an unshared group reference against the source agent (available=%s)",
    async (available) => {
      vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
      const fetchDirectory = vi
        .spyOn(await import("@/api/chatFiles"), "fetchWorkspaceDirectory")
        .mockResolvedValue(available ? { absolute_path: "D:\\Dev 工作区" } : {});
      try {
        const data = groupConversationData({
          ...directConversation,
          is_direct: false,
          type: RoomTypes.free,
          members: ["u-admin", "u-dev", "u-qa"],
        });
        const { result } = renderConversationController({
          data,
          agents: [
            { id: "u-dev", name: "dev", role: "worker", runtime_kind: "codex", status: "running" },
            { id: "u-qa", name: "qa", role: "worker", runtime_kind: "codex", status: "running" },
          ],
        });
        const editor = document.createElement("div");
        act(() => {
          result.current.conversationViewProps.editorRef.current = editor;
          renderComposerSegments(editor, [
            {
              type: "file",
              text: "@probe.docx",
              reference: {
                source: "workspace",
                agent_id: "u-dev",
                path: "docs/probe.docx",
                name: "probe.docx",
                label: "probe.docx",
              },
            },
          ]);
          result.current.conversationViewProps.onSyncComposer();
        });
        apiMocks.sendMessageRequest.mockClear().mockResolvedValueOnce(successfulMessage(""));
        await act(async () => {
          await result.current.conversationViewProps.onSendMessage();
        });
        expect(fetchDirectory).toHaveBeenCalledWith("u-dev", "", undefined, "room-1");
        if (!available) {
          expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
          expect(result.current.conversationViewProps.composerError).toBe("chatWorkspacePathGone");
          return;
        }
        const sent = apiMocks.sendMessageRequest.mock.lastCall![0];
        expect(sent.content).toBe('"D:/Dev 工作区/docs/probe.docx"');
        expect(sent.file_references ?? []).toEqual([]);
      } finally {
        fetchDirectory.mockRestore();
        vi.unstubAllGlobals();
      }
    },
  );

  it.each(["composer", "thread"])("sends a local group document as a path in the %s", async (scope) => {
    vi.stubGlobal("csgclawDesktop", { getFilePath: () => "D:\\合同 甲\\probe.docx" });
    try {
      const root = { id: "root", content: "Review", sender_id: "u-admin" };
      const data = groupConversationData({
        ...directConversation,
        is_direct: false,
        type: RoomTypes.free,
        members: ["u-admin", "u-dev", "u-qa"],
        messages: [root],
      });
      const { result } = renderConversationController({
        data,
        agents: [
          { id: "u-dev", name: "dev", role: "worker", runtime_kind: "codex", status: "running" },
          { id: "u-qa", name: "qa", role: "worker", runtime_kind: "dsh", status: "running" },
        ],
      });
      const file = new File(["test"], "probe.docx");
      apiMocks.sendMessageRequest.mockResolvedValueOnce(successfulMessage(""));
      if (scope === "thread") {
        await act(async () => result.current.conversationViewProps.onOpenThread(root));
        act(() => result.current.conversationViewProps.onAddThreadAttachments?.([file]));
        await act(async () => {
          await result.current.conversationViewProps.onSendThreadReply();
        });
      } else {
        act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
        await act(async () => {
          await result.current.conversationViewProps.onSendMessage();
        });
      }
      const sent = apiMocks.sendMessageRequest.mock.lastCall![0];
      expect(sent.attachments).toEqual([]);
      expect(sent.content).toBe('"D:/合同 甲/probe.docx"');
      expect(sent.metadata?.local_file_paths).toBe(true);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each(["composer", "thread"])(
    "sends the real workspace path without uploading a restored %s mention",
    async (scope) => {
      vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
      try {
        const root = { id: "root", content: "Review", sender_id: "u-admin" };
        const { result } = renderConversationController({
          data: dataWithMessages([root]),
          agents: [{ id: "u-demo", name: "demo", role: "worker", runtime_kind: "codex", status: "running" }],
        });
        if (scope === "thread") await act(async () => result.current.conversationViewProps.onOpenThread(root));
        const segments: ComposerSegment[] = [
          { type: "text", text: "Read " },
          {
            type: "file",
            text: "@a.docx",
            reference: {
              source: "workspace",
              agent_id: "u-demo",
              name: "a.docx",
              path: "合同 甲/a.docx",
              label: "a.docx",
            },
          },
        ];
        act(() => {
          if (scope === "thread") result.current.conversationViewProps.onThreadDraftChange(segments);
          else {
            const editor = document.createElement("div");
            result.current.conversationViewProps.editorRef.current = editor;
            renderComposerSegments(editor, segments);
            result.current.conversationViewProps.onSyncComposer();
          }
        });
        apiMocks.sendMessageRequest.mockResolvedValueOnce(successfulMessage(""));
        await act(async () => {
          if (scope === "thread") await result.current.conversationViewProps.onSendThreadReply();
          else await result.current.conversationViewProps.onSendMessage();
        });
        const sent = apiMocks.sendMessageRequest.mock.lastCall![0];
        expect(sent.file_references ?? []).toEqual([]);
        expect(sent.content).toBe('Read "./合同 甲/a.docx"');
        expect(sent.metadata?.local_file_paths).toBe(true);
      } finally {
        vi.unstubAllGlobals();
      }
    },
  );

  it.each(["composer", "thread"])("keeps file and resource identities in %s sends and retries", async (scope) => {
    const root = { id: "root", content: "Review", sender_id: "u-admin" };
    const { result } = renderConversationController({
      data: dataWithMessages([root]),
      agents: [{ id: "u-demo", name: "demo", role: "worker", runtime_kind: "codex", status: "running" }],
    });
    if (scope === "thread") await act(async () => result.current.conversationViewProps.onOpenThread(root));
    const editor = document.createElement("div");
    const setDraft = (path: string, id: string) => {
      const segments: ComposerSegment[] = [
        resourceSegment({ source: "mcp", id, type: "connector", name: "Search" }, "u-demo"),
        {
          type: "file",
          text: "@notes.md",
          reference: { source: "workspace", agent_id: "u-demo", path, label: "notes.md" },
        },
      ];
      act(() => {
        if (scope === "thread") result.current.conversationViewProps.onThreadDraftChange(segments);
        else {
          result.current.conversationViewProps.editorRef.current = editor;
          renderComposerSegments(editor, segments);
          result.current.conversationViewProps.onSyncComposer();
        }
      });
    };
    const send = async () => {
      await act(async () => {
        if (scope === "thread") await result.current.conversationViewProps.onSendThreadReply();
        else await result.current.conversationViewProps.onSendMessage();
      });
      return apiMocks.sendMessageRequest.mock.lastCall![0];
    };
    apiMocks.sendMessageRequest.mockRejectedValue({ message: "Temporary failure" });
    setDraft("docs/notes.md", "search");
    const first = await send();
    expect(first).toMatchObject({
      resource_refs: [{ source: "mcp", id: "search" }],
      file_references: [{ source: "workspace", agent_id: "u-demo", path: "docs/notes.md" }],
    });
    expect((await send()).client_message_id).toBe(first.client_message_id);
    setDraft("other/notes.md", "search");
    const changedFile = await send();
    expect(changedFile.content).toBe(first.content);
    expect(changedFile.client_message_id).not.toBe(first.client_message_id);
    setDraft("other/notes.md", "other-search");
    expect((await send()).client_message_id).not.toBe(changedFile.client_message_id);
  });

  it.each(["composer", "thread"])(
    "continues a worker task in the %s with an incomplete and unavailable Manager",
    async (scope) => {
      const root = { id: "root", content: "first prompt", sender_id: "u-admin" };
      const { result } = renderConversationController({
        managerProfileIncomplete: true,
        managerRuntimeUnavailable: true,
        managerProfile: { provider: "codex", model_id: "", profile_complete: false },
        authStatuses: { codex: { authenticated: false } },
        agents: [
          {
            id: "u-demo",
            role: "worker",
            status: "running",
            model_config: { model_provider_id: "local", model_id: "worker-model", profile_complete: true },
          },
        ],
        data: dataWithMessages([root]),
      });
      apiMocks.sendMessageRequest.mockResolvedValue({ id: "reply", content: "continue", sender_id: "u-admin" });
      if (scope === "thread") {
        await act(async () => {
          await result.current.conversationViewProps.onOpenThread(root);
        });
        act(() => result.current.conversationViewProps.onThreadDraftChange([{ type: "text", text: "continue" }]));
        expect(result.current.conversationViewProps.threadComposerDisabledReason).toBe("");
        await act(async () => {
          await result.current.conversationViewProps.onSendThreadReply();
        });
      } else {
        const editor = document.createElement("div");
        editor.textContent = "continue";
        act(() => {
          result.current.conversationViewProps.editorRef.current = editor;
          result.current.conversationViewProps.onSyncComposer();
        });
        expect(result.current.conversationViewProps.composerDisabledReason).toBe("");
        await act(async () => {
          await result.current.conversationViewProps.onSendMessage();
        });
      }
      expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
      expect(apiMocks.sendMessageRequest.mock.calls[0][0].room_id).toBe("room-1");
    },
  );

  it.each(["opencsg", "codex"])("authenticates the %s room override instead of the Agent default", async (provider) => {
    const guard = { ...openCSGAuthGuardStub(false), requireAuthentication: vi.fn(() => false) };
    const data = dataWithMessages([]);
    data.rooms[0].configuration = { model_provider_id: provider, model_id: "override-model" };
    const { result } = renderConversationController({
      data,
      openCSGAuthGuard: guard,
      authStatuses: { codex: { authenticated: false } },
      agents: [
        {
          id: "u-demo",
          role: "worker",
          status: "running",
          model_config: { model_provider_id: "local", model_id: "default", profile_complete: false },
        },
      ],
    });
    const editor = document.createElement("div");
    editor.textContent = "continue";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    expect(result.current.conversationViewProps.composerDisabledReason).toBe("");
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    if (provider === "opencsg") expect(guard.requireAuthentication).toHaveBeenCalledOnce();
    else expect(result.current.conversationViewProps.composerError).toBe("authRequired");
  });

  it.each([RoomTypes.free, RoomTypes.onDemand])("checks only the selected %s room recipients", async (type) => {
    const data = dataWithMessages([]);
    data.rooms[0] = { ...data.rooms[0], is_direct: false, type, manager_id: "u-demo" };
    const { result } = renderConversationController({
      data,
      managerProfileIncomplete: true,
      agents: [{ id: "u-demo", role: "manager", status: "running", model_config: { profile_complete: false } }],
    });
    const editor = document.createElement("div");
    editor.textContent = "message to people";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    apiMocks.sendMessageRequest.mockResolvedValue({ id: "reply", content: "message to people", sender_id: "u-admin" });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });
    if (type === RoomTypes.onDemand) {
      expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
      expect(result.current.conversationViewProps.composerDisabledReason).toBe("profileIncomplete");
    } else {
      expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
      expect(result.current.conversationViewProps.composerDisabledReason).toBe("");
    }
  });

  it("renders and sends to the routed task while the previous selection is stale", async () => {
    const oldRoom = {
      ...directConversation,
      id: "manager-room",
      title: "Manager",
      messages: [{ id: "old", content: "old manager task", sender_id: "manager" }],
    };
    const nextRoom = {
      ...directConversation,
      id: "worker-task",
      title: "Worker task",
      messages: [{ id: "new", content: "new task", sender_id: "u-admin" }],
    };
    apiMocks.sendMessageRequest.mockResolvedValue({ id: "reply", content: "continue", sender_id: "u-admin" });
    const { result } = renderConversationController({
      activeConversationId: oldRoom.id,
      routedConversationId: nextRoom.id,
      data: { ...dataWithMessages([]), rooms: [oldRoom, nextRoom] },
    });
    expect(result.current.selectedConversation?.id).toBe(nextRoom.id);
    expect(result.current.visibleMessages.map((message) => message.id)).toEqual(["new"]);
    const editor = document.createElement("div");
    editor.textContent = "continue";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledWith(
      expect.objectContaining({ room_id: nextRoom.id, content: "continue" }),
      expect.anything(),
    );
  });

  it("keeps an unopened thread local until the first reply is sent", async () => {
    const root: IMMessage = {
      id: "msg-root",
      content: "Start here",
      created_at: "2026-07-14T09:29:00Z",
      sender_id: "u-admin",
    };
    const { result } = renderConversationController({ data: dataWithMessages([root]) });

    await act(async () => {
      await result.current.conversationViewProps.onOpenThread(root);
    });

    expect(apiMocks.fetchThreadRequest).not.toHaveBeenCalled();
    expect(result.current.activeThreadRootID).toBe("msg-root");
    expect(result.current.conversationViewProps.activeThreadView).toMatchObject({
      room_id: "room-1",
      root,
      replies: [],
      summary: null,
    });

    act(() => {
      result.current.conversationViewProps.onCloseThread();
    });

    expect(result.current.activeThreadRootID).toBe("");
    expect(result.current.conversationViewProps.activeThreadView).toBeNull();
  });

  it("closes the open thread only when its root message is deleted", async () => {
    const root: IMMessage = {
      id: "msg-root",
      content: "Start here",
      created_at: "2026-07-14T09:29:00Z",
      sender_id: "u-admin",
    };
    const other: IMMessage = {
      id: "msg-other",
      content: "Another root",
      created_at: "2026-07-14T09:29:01Z",
      sender_id: "u-admin",
    };
    apiMocks.fetchTranscriptPage.mockResolvedValue({ messages: [root, other], has_more: false, etag: "" });
    apiMocks.fetchThreadRequest.mockResolvedValue({ room_id: "room-1", root, replies: [], summary: null });
    const { result } = renderConversationController({ data: dataWithMessages([root, other]) });

    await act(async () => {
      await result.current.conversationViewProps.onOpenThread(root);
    });
    expect(result.current.activeThreadRootID).toBe("msg-root");

    act(() => {
      result.current.handleRealtimeEvent({ type: "message.deleted", room_id: "room-1", message: { id: "msg-other" } });
    });
    expect(result.current.activeThreadRootID).toBe("msg-root");

    act(() => {
      result.current.handleRealtimeEvent({ type: "message.deleted", room_id: "room-1", message: { id: "msg-root" } });
    });
    expect(result.current.activeThreadRootID).toBe("");
    expect(result.current.conversationViewProps.activeThreadView).toBeNull();
  });

  it("refetches the open thread after a reply is deleted", async () => {
    const root: IMMessage = {
      id: "msg-root",
      content: "Start here",
      created_at: "2026-07-14T09:29:00Z",
      sender_id: "u-admin",
    };
    const reply: IMMessage = {
      id: "msg-reply",
      content: "Reply",
      created_at: "2026-07-14T09:29:01Z",
      sender_id: "u-admin",
      relates_to: { rel_type: "m.thread", event_id: "msg-root" },
    };
    apiMocks.fetchTranscriptPage.mockResolvedValue({ messages: [root], has_more: false, etag: "" });
    apiMocks.fetchThreadRequest.mockResolvedValue({ room_id: "room-1", root, replies: [], summary: null });
    const { result } = renderConversationController({ data: dataWithMessages([root]) });

    await act(async () => {
      await result.current.conversationViewProps.onOpenThread(root);
    });
    act(() => {
      result.current.handleRealtimeEvent({ type: "message.deleted", room_id: "room-1", message: { id: reply.id } });
    });
    await act(async () => {});
    expect(apiMocks.fetchThreadRequest).toHaveBeenCalledWith("room-1", "msg-root");
    expect(result.current.conversationViewProps.activeThreadView?.replies).toEqual([]);
  });

  it("propagates room deletion failures to the confirmation dialog", async () => {
    apiMocks.deleteRoomRequest.mockRejectedValue({
      status: 409,
      code: "room_has_active_tasks",
      message: "finish or stop active room tasks before deleting the room",
    });
    const { result } = renderConversationController();

    await expect(result.current.conversationViewProps.onDeleteRoom("room-1")).rejects.toMatchObject({
      code: "room_has_active_tasks",
    });
    expect(result.current.conversationViewProps.composerError).toBe("");
  });

  it("keeps the thread root anchored while the thread panel opens and closes", async () => {
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) =>
      window.setTimeout(() => callback(performance.now()), 0),
    );
    vi.stubGlobal("cancelAnimationFrame", (handle: number) => window.clearTimeout(handle));
    try {
      const root: IMMessage = {
        id: "msg-root",
        content: "Start here",
        created_at: "2026-07-14T09:29:00Z",
        sender_id: "u-admin",
      };
      const data = dataWithMessages([root]);
      const { result, rerender } = renderConversationController({ data, messageListActive: false });
      const messageList = createScrollableMessageList(3000, 400);
      let rootDocumentTop = 860;
      const rootRow = document.createElement("div");
      rootRow.className = "message-row";
      rootRow.dataset.messageId = root.id;
      rootRow.getBoundingClientRect = () => new DOMRect(0, rootDocumentTop - messageList.scrollTop, 100, 40);
      messageList.appendChild(rootRow);
      result.current.conversationViewProps.messageListRef.current = messageList;
      rerender({ data, messageListActive: true });
      await act(async () => {
        await nextAnimationFrame();
        await nextAnimationFrame();
      });

      act(() => {
        messageList.scrollTop = 600;
        messageList.dispatchEvent(new Event("scroll"));
      });
      await act(async () => {
        await nextAnimationFrame();
      });

      await act(async () => {
        const opening = result.current.conversationViewProps.onOpenThread(root);
        rootDocumentTop += 1000;
        await opening;
      });
      await act(async () => {
        await nextAnimationFrame();
        await nextAnimationFrame();
      });
      expect(messageList.scrollTop).toBe(1600);

      act(() => {
        result.current.conversationViewProps.onCloseThread();
        rootDocumentTop -= 1000;
      });
      await act(async () => {
        await nextAnimationFrame();
        await nextAnimationFrame();
      });
      expect(messageList.scrollTop).toBe(600);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("loads a persisted thread when the root already has replies", async () => {
    const root: IMMessage = {
      id: "msg-root",
      content: "Start here",
      created_at: "2026-07-14T09:29:00Z",
      sender_id: "u-admin",
      thread: {
        reply_count: 1,
        root_id: "msg-root",
      },
    };
    apiMocks.fetchThreadRequest.mockResolvedValue({
      room_id: "room-1",
      root,
      replies: [{ id: "msg-reply", content: "Reply", sender_id: "u-demo" }],
      summary: root.thread,
    });
    const { result } = renderConversationController({ data: dataWithMessages([root]) });

    await act(async () => {
      await result.current.conversationViewProps.onOpenThread(root);
    });

    expect(apiMocks.fetchThreadRequest).toHaveBeenCalledWith("room-1", "msg-root");
    expect(result.current.conversationViewProps.activeThreadView?.replies).toHaveLength(1);
  });

  describe("thread selection changes", () => {
    const firstRoot: IMMessage = {
      id: "root-first",
      content: "First thread",
      sender_id: "u-admin",
      thread: { root_id: "root-first", reply_count: 1 },
    };
    const secondRoot: IMMessage = { id: "root-second", content: "Second thread", sender_id: "u-admin" };
    const firstView: ThreadView = { room_id: "room-1", root: firstRoot, replies: [], summary: firstRoot.thread };
    const secondView: ThreadView = { room_id: "room-1", root: secondRoot, replies: [], summary: null };

    it("keeps replies addressed to the thread shown after an older load finishes", async () => {
      const load = deferred<ThreadView>();
      apiMocks.fetchThreadRequest.mockReturnValueOnce(load.promise).mockResolvedValue(secondView);
      const { result } = renderConversationController({ data: dataWithMessages([firstRoot, secondRoot]) });
      let opening!: Promise<void>;
      act(() => {
        opening = result.current.conversationViewProps.onOpenThread(firstRoot);
      });
      await act(async () => {
        await result.current.conversationViewProps.onOpenThread(secondRoot);
      });
      await act(async () => {
        load.resolve(firstView);
        await opening;
      });

      expect(result.current.conversationViewProps.activeThreadView?.root?.id).toBe(secondRoot.id);
      act(() => {
        result.current.conversationViewProps.onThreadDraftChange([{ type: "text", text: "Reply to this thread" }]);
      });
      apiMocks.sendMessageRequest.mockResolvedValue({
        id: "reply-new",
        content: "Reply to this thread",
        sender_id: "u-admin",
        relates_to: { rel_type: "m.thread", event_id: secondRoot.id },
      });
      await act(async () => {
        await result.current.conversationViewProps.onSendThreadReply();
      });

      expect(apiMocks.sendMessageRequest).toHaveBeenCalledWith(
        expect.objectContaining({ relates_to: { rel_type: "m.thread", event_id: secondRoot.id } }),
      );
    });

    it.each(["close", "switch room"])("discards a delayed thread load after %s", async (action) => {
      const load = deferred<ThreadView>();
      apiMocks.fetchThreadRequest.mockReturnValue(load.promise);
      const data = dataWithMessages([firstRoot]);
      data.rooms.push({ ...directConversation, id: "room-2", messages: [] });
      const { result, rerender } = renderConversationController({ data });
      let opening!: Promise<void>;
      act(() => {
        opening = result.current.conversationViewProps.onOpenThread(firstRoot);
      });
      if (action === "close") {
        act(() => result.current.conversationViewProps.onCloseThread());
      } else {
        rerender({ activeConversationId: "room-2", data });
      }
      await act(async () => {
        load.resolve(firstView);
        await opening;
      });

      expect(result.current.activeThreadRootID).toBe("");
      expect(result.current.conversationViewProps.activeThreadView).toBeNull();
      expect(result.current.conversationViewProps.threadLoading).toBe(false);
    });

    it("ignores a previous load when the same thread is reopened", async () => {
      const oldLoad = deferred<ThreadView>();
      const newLoad = deferred<ThreadView>();
      apiMocks.fetchThreadRequest.mockReturnValueOnce(oldLoad.promise).mockReturnValueOnce(newLoad.promise);
      const { result } = renderConversationController({ data: dataWithMessages([firstRoot, secondRoot]) });
      let oldOpening!: Promise<void>;
      let newOpening!: Promise<void>;
      act(() => {
        oldOpening = result.current.conversationViewProps.onOpenThread(firstRoot);
      });
      await act(async () => {
        await result.current.conversationViewProps.onOpenThread(secondRoot);
      });
      act(() => {
        newOpening = result.current.conversationViewProps.onOpenThread(firstRoot);
      });
      await act(async () => {
        oldLoad.reject(new Error("Previous request failed"));
        await oldOpening;
      });

      expect(result.current.conversationViewProps.threadError).toBe("");
      expect(result.current.conversationViewProps.threadLoading).toBe(true);
      await act(async () => {
        newLoad.resolve(firstView);
        await newOpening;
      });
      expect(result.current.conversationViewProps.activeThreadView).toEqual(firstView);
      expect(result.current.conversationViewProps.threadLoading).toBe(false);
    });

    it("keeps a thread selected from another room when navigation completes", async () => {
      const load = deferred<ThreadView>();
      apiMocks.fetchThreadRequest.mockReturnValue(load.promise);
      const data = dataWithMessages([]);
      data.rooms.push({ ...directConversation, id: "room-2", messages: [firstRoot] });
      const { result, rerender } = renderConversationController({ data });
      let opening!: Promise<void>;
      act(() => {
        opening = result.current.openThreadInConversation("room-2", firstRoot);
      });
      rerender({ activeConversationId: "room-2", data });
      await act(async () => {
        load.resolve({ ...firstView, room_id: "room-2" });
        await opening;
      });

      expect(result.current.activeThreadRootID).toBe(firstRoot.id);
      expect(result.current.conversationViewProps.activeThreadView).toMatchObject({
        room_id: "room-2",
        root: { id: firstRoot.id },
      });
    });

    it("does not replace a reopened thread or its cached messages with an older response", async () => {
      const oldLoad = deferred<ThreadView>();
      const newLoad = deferred<ThreadView>();
      const setBootstrapData = vi.fn();
      apiMocks.fetchThreadRequest.mockReturnValueOnce(oldLoad.promise).mockReturnValueOnce(newLoad.promise);
      const { result } = renderConversationController({
        data: dataWithMessages([firstRoot, secondRoot]),
        setBootstrapData,
      });
      let oldOpening!: Promise<void>;
      let newOpening!: Promise<void>;
      act(() => {
        oldOpening = result.current.conversationViewProps.onOpenThread(firstRoot);
      });
      await act(async () => {
        await result.current.conversationViewProps.onOpenThread(secondRoot);
      });
      act(() => {
        newOpening = result.current.conversationViewProps.onOpenThread(firstRoot);
      });
      const newView = { ...firstView, replies: [{ id: "latest-reply", sender_id: "u-demo", content: "Latest reply" }] };
      await act(async () => {
        newLoad.resolve(newView);
        await newOpening;
      });
      await act(async () => {
        oldLoad.resolve(firstView);
        await oldOpening;
      });

      expect(result.current.conversationViewProps.activeThreadView).toEqual(newView);
      expect(setBootstrapData).toHaveBeenCalledTimes(1);
    });

    it.each(["success", "failure"])(
      "keeps the selected thread after a pending reply refresh ends in %s",
      async (outcome) => {
        const refresh = deferred<ThreadView>();
        apiMocks.fetchThreadRequest.mockResolvedValueOnce(firstView).mockReturnValueOnce(refresh.promise);
        apiMocks.sendMessageRequest.mockResolvedValue({
          id: "reply-new",
          content: "Reply",
          sender_id: "u-admin",
          relates_to: { rel_type: "m.thread", event_id: firstRoot.id },
        });
        const { result } = renderConversationController({ data: dataWithMessages([firstRoot, secondRoot]) });
        await act(async () => {
          await result.current.conversationViewProps.onOpenThread(firstRoot);
        });
        act(() => {
          result.current.conversationViewProps.onThreadDraftChange([{ type: "text", text: "Reply" }]);
        });
        let sending!: Promise<void>;
        await act(async () => {
          sending = result.current.conversationViewProps.onSendThreadReply();
          await Promise.resolve();
        });
        expect(apiMocks.fetchThreadRequest).toHaveBeenCalledTimes(2);
        await act(async () => {
          await result.current.conversationViewProps.onOpenThread(secondRoot);
        });
        await act(async () => {
          if (outcome === "success") {
            refresh.resolve(firstView);
          } else {
            refresh.reject(new Error("Previous thread refresh failed"));
          }
          await sending;
        });

        expect(result.current.activeThreadRootID).toBe(secondRoot.id);
        expect(result.current.conversationViewProps.activeThreadView?.root?.id).toBe(secondRoot.id);
        expect(result.current.conversationViewProps.threadError).toBe("");
      },
    );
  });

  it("blocks thread replies when every conversation agent is offline", async () => {
    const root: IMMessage = {
      id: "msg-root",
      content: "Start here",
      created_at: "2026-07-14T09:29:00Z",
      sender_id: "u-admin",
    };
    const { result } = renderConversationController({
      agents: [
        {
          id: "u-demo",
          name: "demo",
          role: "worker",
          runtime_kind: "codex",
          status: "runtime_unavailable",
        },
      ],
      data: dataWithMessages([root]),
    });

    await act(async () => {
      await result.current.conversationViewProps.onOpenThread(root);
    });
    act(() => {
      result.current.conversationViewProps.onThreadDraftChange([{ type: "text", text: "reply" }]);
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendThreadReply();
    });

    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.threadError).toBe("conversationAgentOffline");
  });

  it.each(["failed", "unknown", "exited", "profile_incomplete"])(
    "submits pending offline Codex %s to backend recovery",
    async (state) => {
      apiMocks.sendMessageRequest.mockResolvedValue({ id: "recovery-message", content: "hi", sender_id: "u-admin" });
      const { result } = renderConversationController({
        agents: [
          {
            id: "u-demo",
            name: "demo",
            role: "worker",
            runtime: { kind: "codex", state },
            model_config: { model_provider_id: "fixture", model_id: "test-model", env_restart_required: true },
          },
        ],
      });
      const editor = document.createElement("div");
      editor.textContent = "hi";
      act(() => {
        result.current.conversationViewProps.editorRef.current = editor;
        result.current.conversationViewProps.onSyncComposer();
      });
      await act(async () => {
        await result.current.conversationViewProps.onSendMessage();
      });
      expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
    },
  );

  it("queues a message when a running gateway is temporarily degraded", async () => {
    apiMocks.sendMessageRequest.mockResolvedValue({
      id: "msg-user",
      content: "hi",
      created_at: "2026-07-30T04:00:00Z",
      sender_id: "u-admin",
    });
    const { result } = renderConversationController({
      agents: [
        {
          id: "u-demo",
          name: "demo",
          role: "worker",
          runtime_kind: "codex",
          status: "running",
          runtime: {
            state: "running",
            availability: { state: "degraded", expires_at: "2099-01-01T00:00:00Z" },
          },
        },
      ],
    });
    const editor = document.createElement("div");
    editor.textContent = "hi";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
  });

  it("keeps the draft and opens login instead of sending with an unauthenticated OpenCSG profile", async () => {
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const { result } = renderConversationController({
      agents: [
        {
          id: "u-demo",
          model_config: { model_provider_id: "opencsg" },
          name: "demo",
          role: "worker",
          status: "running",
        },
      ],
      openCSGAuthGuard,
    });
    const editor = document.createElement("div");
    editor.textContent = "keep this draft";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).toHaveBeenCalledOnce();
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.draftText).toBe("keep this draft");
  });

  it("does not require OpenCSG login when the direct-message agent uses another model provider", async () => {
    apiMocks.sendMessageRequest.mockResolvedValue({
      id: "msg-user",
      content: "hello",
      created_at: "2026-09-16T10:00:00Z",
      sender_id: "u-admin",
    });
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const { result } = renderConversationController({
      agents: [
        {
          id: "u-demo",
          model_provider_id: "default",
          model_id: "qwen3.8-flash",
          name: "demo",
          role: "worker",
          status: "running",
        },
      ],
      managerProfile: { model_provider_id: "opencsg" },
      openCSGAuthGuard,
    });
    const editor = document.createElement("div");
    editor.textContent = "hello";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).not.toHaveBeenCalled();
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
  });

  it("does not infer OpenCSG authentication from the legacy profile provider", async () => {
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage());
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const { result } = renderConversationController({
      agents: [
        {
          id: "u-demo",
          model_config: { provider: "csghub" },
          name: "demo",
          role: "worker",
          status: "running",
        },
      ],
      openCSGAuthGuard,
    });
    const editor = document.createElement("div");
    editor.textContent = "hello";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).not.toHaveBeenCalled();
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
  });

  it("checks only the manager for a human message in an on-demand group", async () => {
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage());
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const conversation: IMConversation = {
      id: "room-on-demand",
      type: RoomTypes.onDemand,
      manager_id: "u-manager",
      members: ["u-admin", "u-manager", "u-dev", "u-qa"],
      messages: [],
      title: "on-demand team",
    };
    const { result } = renderConversationController({
      activeConversationId: conversation.id,
      agents: [
        {
          id: "u-manager",
          model_config: { model_provider_id: "opencsg" },
          name: "manager",
          role: "manager",
          status: "running",
        },
        {
          id: "u-dev",
          model_config: { model_provider_id: "opencsg" },
          name: "dev",
          role: "worker",
          status: "running",
        },
        {
          id: "u-qa",
          model_config: { model_provider_id: "opencsg" },
          name: "qa",
          role: "worker",
          status: "running",
        },
      ],
      data: groupConversationData(conversation),
      managerProfile: { model_provider_id: "default", model_id: "qwen3.8-flash" },
      openCSGAuthGuard,
    });
    const editor = document.createElement("div");
    editor.textContent = "please plan this work";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).not.toHaveBeenCalled();
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
  });

  it("requires OpenCSG login when the on-demand manager handling the message uses OpenCSG", async () => {
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const conversation: IMConversation = {
      id: "room-on-demand",
      type: RoomTypes.onDemand,
      manager_id: "u-manager",
      members: ["u-admin", "u-manager", "u-dev"],
      messages: [],
      title: "on-demand team",
    };
    const { result } = renderConversationController({
      activeConversationId: conversation.id,
      agents: [
        {
          id: "u-manager",
          model_provider_id: "default",
          name: "manager",
          role: "manager",
          status: "running",
        },
        {
          id: "u-dev",
          model_provider_id: "default",
          name: "dev",
          role: "worker",
          status: "running",
        },
      ],
      data: groupConversationData(conversation),
      managerProfile: { model_provider_id: "opencsg" },
      openCSGAuthGuard,
    });
    const editor = document.createElement("div");
    editor.textContent = "please plan this work";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).toHaveBeenCalledOnce();
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
  });

  it("keeps the draft and allows retry when a model 401 leaves the OpenCSG login valid", async () => {
    const error = { status: 401, code: "authentication_error", message: "Model service authentication failed." };
    apiMocks.sendMessageRequest.mockReset().mockRejectedValueOnce(error).mockResolvedValueOnce(successfulMessage());
    const guard = openCSGAuthGuardStub();
    guard.handleAuthenticationError = vi.fn(async () => false);
    const { result } = renderConversationController({
      agents: [{ id: "u-demo", name: "demo", role: "worker", status: "running", model_provider_id: "opencsg" }],
      openCSGAuthGuard: guard,
    });
    const editor = document.createElement("div");
    editor.textContent = "hello";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    await act(async () => result.current.conversationViewProps.onSendMessage());
    expect(guard.handleAuthenticationError).toHaveBeenCalledWith(error, {
      signal: apiMocks.sendMessageRequest.mock.calls[0][1].signal,
    });
    expect(result.current.conversationViewProps.sendError).toBe(error.message);
    expect(editor.textContent).toBe("hello");

    await act(async () => result.current.conversationViewProps.onSendMessage());
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledTimes(2);
    expect(result.current.conversationViewProps.sendError).toBe("");
  });

  it("stops a send during a 401 status check and retries before the check returns", async () => {
    const check = deferred<unknown>();
    vi.mocked(fetchAuthStatus).mockReturnValueOnce(check.promise);
    apiMocks.sendMessageRequest
      .mockReset()
      .mockRejectedValueOnce({ status: 401 })
      .mockResolvedValueOnce(successfulMessage());
    const status = { ...emptyAuthStatus(), authenticated: true, logged_in_at: "2026-09-16T08:05:00Z" };
    const { result: guard } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));
    const { result } = renderConversationController({
      agents: [{ id: "u-demo", name: "demo", role: "worker", status: "running", model_provider_id: "opencsg" }],
      openCSGAuthGuard: guard.current,
    });
    const editor = document.createElement("div");
    editor.textContent = "hello";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      void result.current.conversationViewProps.onSendMessage();
    });
    expect(fetchAuthStatus).toHaveBeenCalledOnce();
    expect(result.current.conversationViewProps.sendStatus).toBe("sending");
    await act(async () => result.current.conversationViewProps.onStopSend?.());
    expect(result.current.conversationViewProps.sendError).toBe("sendStopped");
    expect(editor.textContent).toBe("hello");

    await act(async () => result.current.conversationViewProps.onSendMessage());
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledTimes(2);
    expect(result.current.conversationViewProps.sendError).toBe("");
    await act(async () => check.resolve({ authenticated: false }));
    expect(guard.current.dialogOpen).toBe(false);
    expect(guard.current.authenticated).toBe(true);
  });

  it("handles an unresolved OpenCSG runtime authentication failure already present when the room loads", async () => {
    const runtimeError: IMMessage = {
      id: "runtime-auth-error",
      content: "Model service authentication failed.",
      created_at: "2026-09-16T08:10:00Z",
      sender_id: "u-manager",
      metadata: { csgclaw: { error_code: "authentication_error", runtime_error: true } },
    };
    const conversation: IMConversation = {
      id: "room-on-demand",
      type: RoomTypes.onDemand,
      manager_id: "u-manager",
      members: ["u-admin", "u-manager"],
      messages: [runtimeError],
      title: "on-demand team",
    };
    const openCSGAuthGuard = openCSGAuthGuardStub();
    openCSGAuthGuard.handleRuntimeAuthenticationError = vi.fn(() => true);

    renderConversationController({
      activeConversationId: conversation.id,
      agents: [{ id: "u-manager", name: "manager", role: "manager", status: "running" }],
      data: groupConversationData(conversation),
      managerProfile: { model_provider_id: "opencsg" },
      openCSGAuthGuard,
    });

    await waitFor(() => {
      expect(openCSGAuthGuard.handleRuntimeAuthenticationError).toHaveBeenCalledWith(runtimeError);
    });
  });

  it("does not treat another provider's runtime authentication failure as an OpenCSG logout", () => {
    const runtimeError: IMMessage = {
      id: "runtime-auth-error",
      content: "Model service authentication failed.",
      created_at: "2026-09-16T08:10:00Z",
      sender_id: "u-manager",
      metadata: { csgclaw: { error_code: "authentication_error", runtime_error: true } },
    };
    const conversation: IMConversation = {
      id: "room-on-demand",
      type: RoomTypes.onDemand,
      manager_id: "u-manager",
      members: ["u-admin", "u-manager"],
      messages: [runtimeError],
      title: "on-demand team",
    };
    const openCSGAuthGuard = openCSGAuthGuardStub();
    openCSGAuthGuard.handleRuntimeAuthenticationError = vi.fn(() => true);

    renderConversationController({
      activeConversationId: conversation.id,
      agents: [{ id: "u-manager", name: "manager", role: "manager", status: "running" }],
      data: groupConversationData(conversation),
      managerProfile: { model_provider_id: "default" },
      openCSGAuthGuard,
    });

    expect(openCSGAuthGuard.handleRuntimeAuthenticationError).not.toHaveBeenCalled();
  });

  it.each([
    ["hello", "qa", false],
    ["@qa please check", "qa", true],
    ["@dev please check", "qa", false],
    ["@QA Reviewer (v2) please check", "QA Reviewer (v2)", true],
    ['@"notes/@qa.txt" please check', "qa", false],
  ] as const)("checks the Scion recipient for %s", async (content, reviewerName, needsLogin) => {
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage());
    const guard = { ...openCSGAuthGuardStub(false), requireAuthentication: vi.fn(() => false) };
    const room: IMConversation = {
      id: "research",
      type: RoomTypes.scion,
      coordinator_id: "u-dev",
      members: ["u-admin", "u-dev", "u-qa"],
      messages: [],
    };
    const data = groupConversationData(room);
    data.users = data.users.map((user) => (user.id === "u-qa" ? { ...user, name: reviewerName } : user));
    const { result } = renderConversationController({
      activeConversationId: room.id,
      agents: [
        { id: "u-dev", name: "dev", role: "worker", status: "running", model_provider_id: "local" },
        {
          id: "u-qa",
          name: reviewerName,
          role: "worker",
          status: "running",
          model_config: { model_provider_id: "opencsg" },
        },
      ],
      data,
      openCSGAuthGuard: guard,
    });
    const editor = document.createElement("div");
    editor.textContent = content;
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });
    expect(guard.requireAuthentication).toHaveBeenCalledTimes(needsLogin ? 1 : 0);
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledTimes(needsLogin ? 0 : 1);
  });

  it("checks only mentioned agents in a free group", async () => {
    apiMocks.sendMessageRequest.mockResolvedValue(successfulMessage());
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const conversation: IMConversation = {
      id: "room-free",
      type: RoomTypes.free,
      members: ["u-admin", "u-dev", "u-qa"],
      messages: [],
      notify_all_agents: false,
      title: "free team",
    };
    const agents: AgentLike[] = [
      {
        id: "u-dev",
        model_provider_id: "default",
        name: "dev",
        role: "worker",
        status: "running",
      },
      {
        id: "u-qa",
        model_config: { model_provider_id: "opencsg" },
        name: "qa",
        role: "worker",
        status: "running",
      },
    ];
    const { result } = renderConversationController({
      activeConversationId: conversation.id,
      agents,
      data: groupConversationData(conversation),
      openCSGAuthGuard,
    });
    const editor = composerEditorWithMention("u-dev", "dev", " please review this");

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).not.toHaveBeenCalled();
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
  });

  it("requires OpenCSG login for a mentioned OpenCSG agent or an OpenCSG agent notified by the room", async () => {
    const openCSGAuthGuard = openCSGAuthGuardStub(false);
    openCSGAuthGuard.requireAuthentication = vi.fn(() => false);
    const agents: AgentLike[] = [
      {
        id: "u-dev",
        model_provider_id: "default",
        name: "dev",
        role: "worker",
        status: "running",
      },
      {
        id: "u-qa",
        model_config: { model_provider_id: "opencsg" },
        name: "qa",
        role: "worker",
        status: "running",
      },
    ];
    const mentionedConversation: IMConversation = {
      id: "room-free-mentioned",
      type: RoomTypes.free,
      members: ["u-admin", "u-dev", "u-qa"],
      messages: [],
      notify_all_agents: false,
      title: "free team",
    };
    const mentioned = renderConversationController({
      activeConversationId: mentionedConversation.id,
      agents,
      data: groupConversationData(mentionedConversation),
      openCSGAuthGuard,
    });
    const mentionedEditor = composerEditorWithMention("u-qa", "qa", " please test this");

    act(() => {
      mentioned.result.current.conversationViewProps.editorRef.current = mentionedEditor;
      mentioned.result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await mentioned.result.current.conversationViewProps.onSendMessage();
    });
    expect(openCSGAuthGuard.requireAuthentication).toHaveBeenCalledOnce();
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();

    mentioned.unmount();
    openCSGAuthGuard.requireAuthentication.mockClear();
    const notifyAllConversation: IMConversation = {
      ...mentionedConversation,
      id: "room-free-notify-all",
      notify_all_agents: true,
    };
    const notifyAll = renderConversationController({
      activeConversationId: notifyAllConversation.id,
      agents,
      data: groupConversationData(notifyAllConversation),
      openCSGAuthGuard,
    });
    const notifyAllEditor = document.createElement("div");
    notifyAllEditor.textContent = "please review this";

    act(() => {
      notifyAll.result.current.conversationViewProps.editorRef.current = notifyAllEditor;
      notifyAll.result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await notifyAll.result.current.conversationViewProps.onSendMessage();
    });

    expect(openCSGAuthGuard.requireAuthentication).toHaveBeenCalledOnce();
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
  });

  it("shows the specific manager runtime warning when sending is blocked", async () => {
    const { result } = renderConversationController({
      managerRuntimeUnavailable: true,
      managerRuntimeWarning: "Docker is not running",
      agents: [{ id: "u-demo", role: "manager", status: "running" }],
    });
    const editor = document.createElement("div");
    editor.textContent = "hi";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toBe("Docker is not running");
  });

  it("keeps member management unavailable in direct messages", () => {
    const { result } = renderConversationController();

    expect(result.current.conversationViewProps.inviteActionLabel).toBe("memberManagement");

    act(() => {
      result.current.conversationViewProps.onInviteAction();
    });

    expect(result.current.conversationViewProps.memberPanelProps).toBeNull();
  });

  it("keeps external membership changes in the current room member panel", async () => {
    const conversation = { ...directConversation, is_direct: false, members: ["u-admin", "u-dev"] };
    const data = groupConversationData(conversation);
    const setBootstrapData = vi.fn();
    const updated = { ...conversation, members: [...conversation.members, "source"] };
    apiMocks.inviteRoomUsersRequest.mockResolvedValue(updated);
    apiMocks.removeRoomUserRequest.mockResolvedValue(conversation);
    const { result } = renderConversationController({ data, setBootstrapData });
    act(() => result.current.conversationViewProps.onInviteAction());
    await act(async () => {
      await result.current.conversationViewProps.memberPanelProps?.onExternalMembershipChange("source", true);
    });
    expect(apiMocks.inviteRoomUsersRequest).toHaveBeenCalledWith({
      room_id: conversation.id,
      inviter_id: "u-admin",
      user_ids: ["source"],
      locale: "en",
    });
    expect(setBootstrapData).toHaveBeenCalled();
    expect(result.current.conversationViewProps.memberPanelProps).not.toBeNull();
    await act(async () => {
      await result.current.conversationViewProps.memberPanelProps?.onExternalMembershipChange("source", false);
    });
    expect(apiMocks.removeRoomUserRequest).toHaveBeenCalledWith({
      room_id: conversation.id,
      inviter_id: "u-admin",
      member_id: "source",
      locale: "en",
    });
    expect(result.current.conversationViewProps.memberPanelProps).not.toBeNull();
  });

  it("invites selected local and Scion members together without mixing their identities", async () => {
    const conversation = {
      ...directConversation,
      type: RoomTypes.scion,
      scion_repository: "acme/demo",
      is_direct: false,
      members: ["u-admin", "u-dev"],
    };
    const remote = {
      agent_id: "remote-dev",
      canonical_name: "acme/dev",
      display_name: "Dev",
      namespace: "acme",
      description: "",
      created_by: "alice",
      favorite: true,
      avatar: "avatar/3D-2.png",
      capacity: { online_workers: 0, schedulable_slots: 0 },
      intake: { state: "accepting" },
      repo_scope_policy: { mode: "namespace_all" },
      version_detail: {},
    };
    apiMocks.inviteRoomUsersRequest.mockResolvedValue(conversation);
    const { result } = renderConversationController({
      data: groupConversationData(conversation),
      agents: [{ id: "agent-qa" }],
      scionRegistry: {
        data: { agents: [remote, { ...remote, agent_id: "registry-only", favorite: false }], owner: "alice" },
        isError: false,
      },
    });
    act(() => result.current.conversationViewProps.onInviteAction());
    expect(result.current.conversationViewProps.memberPanelProps?.candidates.map((item) => item.id)).not.toContain(
      "user-scion-registry-only",
    );
    act(() =>
      result.current.conversationViewProps.memberPanelProps?.onInviteUserIDsChange(["u-qa", "user-scion-remote-dev"]),
    );
    await act(async () => result.current.conversationViewProps.memberPanelProps?.onInvite());
    expect(apiMocks.inviteRoomUsersRequest).toHaveBeenCalledWith(
      expect.objectContaining({
        user_ids: ["u-qa"],
        scion_remote_members: [{ agent_id: "remote-dev" }],
      }),
    );
  });

  it("retains invitation selection after failure and prevents duplicate submissions", async () => {
    const conversation = { ...directConversation, is_direct: false, members: ["u-admin", "u-dev"] };
    const request = deferred<IMConversation>();
    apiMocks.inviteRoomUsersRequest.mockReturnValue(request.promise);
    const { result } = renderConversationController({
      data: groupConversationData(conversation),
      agents: [{ id: "agent-qa" }],
    });
    act(() => result.current.conversationViewProps.onInviteAction());
    act(() => result.current.conversationViewProps.memberPanelProps?.onInviteUserIDsChange(["u-qa", "u-orphan"]));
    let pending: Promise<void> | undefined;
    act(() => {
      pending = result.current.conversationViewProps.memberPanelProps?.onInvite();
      void result.current.conversationViewProps.memberPanelProps?.onInvite();
    });
    expect(apiMocks.inviteRoomUsersRequest).toHaveBeenCalledOnce();
    expect(apiMocks.inviteRoomUsersRequest).toHaveBeenCalledWith(expect.objectContaining({ user_ids: ["u-qa"] }));
    expect(result.current.conversationViewProps.memberPanelProps?.inviteBusy).toBe(true);
    await act(async () => {
      request.reject(new Error("Invitation failed"));
      await pending;
    });
    expect(result.current.conversationViewProps.memberPanelProps).toMatchObject({
      inviteUserIDs: ["u-qa", "u-orphan"],
      inviteBusy: false,
      submitError: "Invitation failed",
    });
  });

  it("keeps member panels independent between rooms and ignores the previous room's request error", async () => {
    const conversation = { ...directConversation, is_direct: false, members: ["u-admin", "u-dev"] };
    const nextConversation = { ...conversation, id: "room-next" };
    const data = { ...groupConversationData(conversation), rooms: [conversation, nextConversation] };
    const request = deferred<IMConversation>();
    apiMocks.inviteRoomUsersRequest.mockReturnValue(request.promise);
    const { result, rerender } = renderConversationController({ data });
    act(() => result.current.conversationViewProps.onInviteAction());
    let pending: Promise<void> | undefined;
    act(() => {
      pending = result.current.conversationViewProps.memberPanelProps?.onExternalMembershipChange("source", true);
    });
    rerender({ activeConversationId: "room-next", data, messageListActive: true });
    expect(result.current.conversationViewProps.memberPanelProps).toBeNull();
    act(() => result.current.conversationViewProps.onInviteAction());
    expect(result.current.conversationViewProps.memberPanelProps?.memberActionBusyID).toBe("source");
    await act(async () => {
      request.reject(new Error("Old room request failed"));
      await pending;
    });
    expect(result.current.conversationViewProps.memberPanelProps?.memberActionError).toBe("");
  });

  it("restores each room's member panel without carrying invitation selections or errors", async () => {
    const conversation = { ...directConversation, is_direct: false, members: ["u-admin", "u-dev"] };
    const nextConversation = { ...conversation, id: "room-next" };
    const data = { ...groupConversationData(conversation), rooms: [conversation, nextConversation] };
    apiMocks.inviteRoomUsersRequest.mockRejectedValue(new Error("Invitation failed"));
    const { result, rerender } = renderConversationController({ data, agents: [{ id: "agent-qa" }] });
    act(() => result.current.conversationViewProps.onInviteAction());
    act(() => result.current.conversationViewProps.memberPanelProps?.onInviteUserIDsChange(["u-qa"]));
    await act(async () => result.current.conversationViewProps.memberPanelProps?.onInvite());
    expect(result.current.conversationViewProps.memberPanelProps?.submitError).toBe("Invitation failed");
    rerender({ activeConversationId: "room-next", data, messageListActive: true });
    expect(result.current.conversationViewProps.memberPanelProps).toBeNull();
    act(() => result.current.conversationViewProps.onInviteAction());
    act(() => result.current.conversationViewProps.memberPanelProps?.onInviteUserIDsChange(["u-manager"]));
    rerender({ activeConversationId: conversation.id, data, messageListActive: true });
    expect(result.current.conversationViewProps.memberPanelProps).toMatchObject({
      inviteUserIDs: [],
      submitError: "",
      memberActionError: "",
    });
    rerender({ activeConversationId: "room-next", data, messageListActive: true });
    expect(result.current.conversationViewProps.memberPanelProps?.inviteUserIDs).toEqual([]);
    act(() => result.current.conversationViewProps.memberPanelProps?.onClose());
    rerender({ activeConversationId: conversation.id, data, messageListActive: true });
    expect(result.current.conversationViewProps.memberPanelProps).not.toBeNull();
  });

  it.each([false, true])("completes an invitation with another room selected: %s", async (changeRoom) => {
    const conversation = { ...directConversation, is_direct: false, members: ["u-admin", "u-dev"] };
    const nextConversation = { ...conversation, id: "room-next" };
    const data = { ...groupConversationData(conversation), rooms: [conversation, nextConversation] };
    const request = deferred<IMConversation>();
    apiMocks.inviteRoomUsersRequest.mockReturnValue(request.promise);
    const { result, rerender, unmount } = renderConversationController({ data, agents: [{ id: "agent-qa" }] });
    act(() => result.current.conversationViewProps.onInviteAction());
    act(() => result.current.conversationViewProps.memberPanelProps?.onInviteUserIDsChange(["u-qa"]));
    let pending: Promise<void> | undefined;
    act(() => {
      pending = result.current.conversationViewProps.memberPanelProps?.onInvite();
    });
    if (changeRoom) {
      rerender({ activeConversationId: nextConversation.id, data, messageListActive: true });
      act(() => result.current.conversationViewProps.onInviteAction());
    }
    await act(async () => {
      request.resolve({ ...conversation, members: [...conversation.members, "u-qa"] });
      await pending;
    });
    if (changeRoom) expect(result.current.conversationViewProps.memberPanelProps).not.toBeNull();
    else expect(result.current.conversationViewProps.memberPanelProps).toBeNull();
    unmount();
    const restored = renderConversationController({
      data,
      activeConversationId: changeRoom ? nextConversation.id : conversation.id,
    });
    if (changeRoom) expect(restored.result.current.conversationViewProps.memberPanelProps).not.toBeNull();
    else expect(restored.result.current.conversationViewProps.memberPanelProps).toBeNull();
  });

  it("scopes the saved member panel to the current user and hides it in direct conversations", () => {
    const conversation = { ...directConversation, is_direct: false, members: ["u-admin", "u-dev"] };
    const data = groupConversationData(conversation);
    const { result, rerender } = renderConversationController({ data });
    act(() => result.current.conversationViewProps.onInviteAction());
    rerender({
      activeConversationId: conversation.id,
      data: { ...data, current_user_id: "u-dev" },
      messageListActive: true,
    });
    expect(result.current.conversationViewProps.memberPanelProps).toBeNull();
    rerender({ activeConversationId: conversation.id, data, messageListActive: true });
    expect(result.current.conversationViewProps.memberPanelProps).not.toBeNull();
    rerender({
      activeConversationId: conversation.id,
      data: { ...data, rooms: [{ ...conversation, is_direct: true }] },
      messageListActive: true,
    });
    expect(result.current.conversationViewProps.memberPanelProps).toBeNull();
  });

  it("does not mark a participant working from message send or activity", async () => {
    apiMocks.sendMessageRequest.mockResolvedValue({
      id: "msg-user",
      content: "hi",
      created_at: "2026-06-16T10:00:00Z",
      sender_id: "u-admin",
    });
    const { result } = renderConversationController();
    const editor = document.createElement("div");
    editor.textContent = "hi";

    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });

    expect(result.current.conversationViewProps.workingParticipants).toEqual([]);

    act(() => {
      result.current.handleRealtimeEvent({
        type: "message.created",
        room_id: "room-1",
        message: {
          id: "msg-tool",
          content: '📄 Web Fetch: from https://example.com {"url":"https://example.com"}',
          created_at: "2026-06-16T10:00:10Z",
          metadata: { codex: { delivery_kind: "tool", request_id: "msg-user" } },
          sender_id: "u-demo",
        },
      });
    });

    expect(result.current.conversationViewProps.workingParticipants).toEqual([]);

    act(() => {
      result.current.handleRealtimeEvent({
        type: "message.created",
        room_id: "room-1",
        message: {
          id: "msg-reply",
          content: "hello",
          created_at: "2026-06-16T10:00:20Z",
          sender_id: "u-demo",
        },
      });
    });

    expect(result.current.conversationViewProps.workingParticipants).toEqual([]);
  });

  it("keeps the chat draft when Enter is pressed during dictation", () => {
    const { result } = renderConversationController();
    const editor = document.createElement("div");
    editor.textContent = "Existing draft";
    result.current.conversationViewProps.editorRef.current = editor;
    act(() => result.current.conversationViewProps.onSyncComposer());
    const preventDefault = vi.fn();
    act(() =>
      result.current.conversationViewProps.onComposerKeyDown(
        { key: "Enter", preventDefault } as unknown as ReactKeyboardEvent<HTMLElement>,
        true,
      ),
    );
    expect(preventDefault).toHaveBeenCalledOnce();
    expect(apiMocks.sendMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.draftText).toBe("Existing draft");
  });

  it.each(["", "Next message"])("preserves only new edits after Enter sends a draft (%j)", async (nextDraft) => {
    const key = composerDraftKey("u-admin", directConversation.id);
    let completeSend!: (message: IMMessage) => void;
    apiMocks.sendMessageRequest.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          completeSend = resolve;
        }),
    );
    const { result } = renderConversationController();
    const editor = document.createElement("div");
    editor.textContent = "Send this message";
    result.current.conversationViewProps.editorRef.current = editor;
    act(() => result.current.conversationViewProps.onSyncComposer());

    const preventDefault = vi.fn();
    act(() =>
      result.current.conversationViewProps.onComposerKeyDown({
        key: "Enter",
        preventDefault,
      } as unknown as ReactKeyboardEvent<HTMLElement>),
    );
    expect(preventDefault).toHaveBeenCalledOnce();
    expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
    // The composer also synchronizes its DOM on keyup, while the send is pending.
    act(() => result.current.conversationViewProps.onSyncComposer());
    if (nextDraft) {
      editor.textContent = nextDraft;
      act(() => result.current.conversationViewProps.onSyncComposer());
    }
    await act(async () => completeSend(successfulMessage("Send this message")));
    window.dispatchEvent(new Event("pagehide"));

    expect(editor.textContent).toBe(nextDraft);
    expect(result.current.conversationViewProps.draftText).toBe(nextDraft);
    if (nextDraft) {
      expect(localStorage.getItem(key)).toContain(nextDraft);
    } else {
      expect(localStorage.getItem(key)).toBeNull();
    }
  });

  it("restores drafts by room and clears the sent room when navigation completes before sending", async () => {
    const roomID = directConversation.id;
    const other = { ...directConversation, id: "room-other" };
    const data = { ...dataWithMessages([]), rooms: [directConversation, other] };
    const key = composerDraftKey(data.current_user_id, roomID);
    const otherKey = composerDraftKey(data.current_user_id, other.id);
    localStorage.setItem(key, JSON.stringify({ segments: [{ type: "text", text: "First room" }] }));
    localStorage.setItem(otherKey, JSON.stringify({ segments: [{ type: "text", text: "Other room" }] }));
    let completeSend!: (message: IMMessage) => void;
    apiMocks.sendMessageRequest.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          completeSend = resolve;
        }),
    );
    const { result, rerender, unmount } = renderConversationController({ data });
    expect(result.current.conversationViewProps.draftText).toBe("First room");
    let send!: Promise<void>;
    act(() => {
      send = result.current.conversationViewProps.onSendMessage() as Promise<void>;
    });

    rerender({ activeConversationId: other.id, data });
    expect(result.current.conversationViewProps.draftText).toBe("Other room");
    await act(async () => {
      completeSend(successfulMessage("First room"));
      await send;
    });
    expect(localStorage.getItem(key)).toBeNull();
    expect(result.current.conversationViewProps.draftText).toBe("Other room");
    unmount();

    const remounted = renderConversationController({ data });
    expect(remounted.result.current.conversationViewProps.draftText).toBe("");
    remounted.rerender({ activeConversationId: other.id, data });
    expect(remounted.result.current.conversationViewProps.draftText).toBe("Other room");
  });

  it("keeps a failed room draft and immediately removes it when explicitly cleared", async () => {
    const key = composerDraftKey("u-admin", directConversation.id);
    apiMocks.sendMessageRequest.mockRejectedValueOnce(new Error("Failed"));
    const { result } = renderConversationController();
    const editor = document.createElement("div");
    editor.textContent = "Unsent message";
    result.current.conversationViewProps.editorRef.current = editor;
    act(() => result.current.conversationViewProps.onSyncComposer());
    window.dispatchEvent(new Event("pagehide"));
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });
    expect(localStorage.getItem(key)).toContain("Unsent message");
    expect(result.current.conversationViewProps.draftText).toBe("Unsent message");

    act(() => result.current.conversationViewProps.onClearDraft?.());
    window.dispatchEvent(new Event("pagehide"));
    expect(localStorage.getItem(key)).toBeNull();
    expect(result.current.conversationViewProps.draftText).toBe("");
  });

  it("tracks upload progress, stops an in-flight send, and keeps the draft retryable", async () => {
    apiMocks.sendMessageRequest.mockImplementation(
      (_payload, options: SendMessageRequestOptions) =>
        new Promise((_resolve, reject) => {
          options.signal?.addEventListener(
            "abort",
            () => reject(new DOMException("The request was aborted.", "AbortError")),
            { once: true },
          );
        }),
    );
    const { result } = renderConversationController();
    const file = new File(["report"], "report.pdf", { type: "application/pdf" });

    act(() => {
      result.current.conversationViewProps.onAddAttachments?.([file]);
    });
    let sendPromise: Promise<void> | undefined;
    act(() => {
      sendPromise = result.current.conversationViewProps.onSendMessage() as Promise<void>;
    });

    expect(result.current.conversationViewProps.sendStatus).toBe("sending");
    const options = apiMocks.sendMessageRequest.mock.calls[0][1] as SendMessageRequestOptions;
    act(() => {
      options.onUploadProgress?.(48);
    });
    expect(result.current.conversationViewProps.sendProgress).toBe(48);

    act(() => {
      result.current.conversationViewProps.onStopSend?.();
    });
    await act(async () => {
      await sendPromise;
    });

    expect(options.signal?.aborted).toBe(true);
    expect(result.current.conversationViewProps.sendStatus).toBe("failed");
    expect(result.current.conversationViewProps.sendError).toBe("sendStopped");
    expect(result.current.conversationViewProps.attachmentDrafts).toHaveLength(1);
  });

  it("restores a removed attachment and reports duplicate selections", () => {
    const { result } = renderConversationController();
    const file = new File(["same"], "report.pdf", { type: "application/pdf" });

    act(() => {
      result.current.conversationViewProps.onAddAttachments?.([file]);
    });
    const draftID = result.current.conversationViewProps.attachmentDrafts?.[0]?.id;
    expect(draftID).toBeTruthy();

    act(() => {
      result.current.conversationViewProps.onAddAttachments?.([file]);
    });
    expect(result.current.conversationViewProps.composerError).toBe("attachmentDuplicate");

    act(() => {
      result.current.conversationViewProps.onRemoveAttachment?.(draftID || "");
    });
    expect(result.current.conversationViewProps.attachmentDrafts).toHaveLength(0);
    expect(result.current.conversationViewProps.removedAttachmentCount).toBe(1);
    expect(result.current.conversationViewProps.removedAttachmentName).toBe("report.pdf");

    act(() => {
      result.current.conversationViewProps.onUndoRemoveAttachment?.();
    });
    expect(result.current.conversationViewProps.attachmentDrafts).toHaveLength(1);
    expect(result.current.conversationViewProps.removedAttachmentCount).toBe(0);
    expect(result.current.conversationViewProps.removedAttachmentName).toBe("");
  });

  it("restores a batch of quickly removed attachments in their original order", () => {
    const { result } = renderConversationController();
    const files = [
      new File(["a"], "a.txt", { type: "text/plain" }),
      new File(["b"], "b.txt", { type: "text/plain" }),
      new File(["c"], "c.txt", { type: "text/plain" }),
    ];

    act(() => {
      result.current.conversationViewProps.onAddAttachments?.(files);
    });
    const attachmentIDs = result.current.conversationViewProps.attachmentDrafts?.map((draft) => draft.id) ?? [];
    for (const attachmentID of attachmentIDs) {
      act(() => {
        result.current.conversationViewProps.onRemoveAttachment?.(attachmentID);
      });
    }

    expect(result.current.conversationViewProps.attachmentDrafts).toHaveLength(0);
    expect(result.current.conversationViewProps.removedAttachmentCount).toBe(3);
    expect(result.current.conversationViewProps.removedAttachmentName).toBe("");

    act(() => {
      result.current.conversationViewProps.onUndoRemoveAttachment?.();
    });

    expect(result.current.conversationViewProps.attachmentDrafts?.map((draft) => draft.name)).toEqual([
      "a.txt",
      "b.txt",
      "c.txt",
    ]);
    expect(result.current.conversationViewProps.removedAttachmentCount).toBe(0);
  });

  it("clears duplicate attachment errors when switching conversations", () => {
    const otherConversation: IMConversation = {
      ...directConversation,
      id: "room-2",
      title: "other agent",
    };
    const data: IMData = {
      ...dataWithMessages([]),
      rooms: [directConversation, otherConversation],
    };
    const { result, rerender } = renderConversationController({ data });
    const file = new File(["same"], "report.pdf", { type: "application/pdf" });

    act(() => {
      result.current.conversationViewProps.onAddAttachments?.([file]);
    });
    act(() => {
      result.current.conversationViewProps.onAddAttachments?.([file]);
    });
    expect(result.current.conversationViewProps.composerError).toBe("attachmentDuplicate");

    rerender({ activeConversationId: "room-2", data, messageListActive: true });
    expect(result.current.conversationViewProps.composerError).toBe("");

    rerender({ activeConversationId: directConversation.id, data, messageListActive: true });
    expect(result.current.conversationViewProps.composerError).toBe("");
  });

  describe("attachment warnings", () => {
    const root: IMMessage = { id: "msg-root", content: "Start here", sender_id: "u-admin" };

    function oversizedFile(): File {
      const file = new File(["large"], "large.txt", { type: "text/plain" });
      Object.defineProperty(file, "size", { value: MAX_ATTACHMENT_FILE_BYTES + 1 });
      return file;
    }

    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("expires a composer warning after five seconds and restarts the timeout for the same warning", () => {
      const { result } = renderConversationController();
      const file = oversizedFile();

      act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
      expect(result.current.conversationViewProps.composerError).toBe("attachmentTooLarge");
      act(() => vi.advanceTimersByTime(5000));
      expect(result.current.conversationViewProps.composerError).toBe("");

      act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
      act(() => vi.advanceTimersByTime(4000));
      act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
      act(() => vi.advanceTimersByTime(1000));
      expect(result.current.conversationViewProps.composerError).toBe("attachmentTooLarge");
      act(() => vi.advanceTimersByTime(4000));
      expect(result.current.conversationViewProps.composerError).toBe("");
      expect(result.current.conversationViewProps.attachmentDrafts).toHaveLength(0);
    });

    it("clears a warning on room changes without expiring the next room's warning early", () => {
      const data: IMData = {
        ...dataWithMessages([]),
        rooms: [directConversation, { ...directConversation, id: "room-2" }],
      };
      const { result, rerender, unmount } = renderConversationController({ data });
      const file = oversizedFile();

      act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
      act(() => vi.advanceTimersByTime(4000));
      rerender({ activeConversationId: "room-2", data });
      expect(result.current.conversationViewProps.composerError).toBe("");
      act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
      act(() => vi.advanceTimersByTime(1000));
      expect(result.current.conversationViewProps.composerError).toBe("attachmentTooLarge");

      rerender({ activeConversationId: directConversation.id, data });
      expect(result.current.conversationViewProps.composerError).toBe("");
      act(() => result.current.conversationViewProps.onAddAttachments?.([file]));
      unmount();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("expires thread warnings and clears them when the thread changes or closes", async () => {
      const secondRoot: IMMessage = { id: "msg-second", content: "Another thread", sender_id: "u-admin" };
      const { result, unmount } = renderConversationController({ data: dataWithMessages([root, secondRoot]) });
      const file = oversizedFile();
      await act(async () => result.current.conversationViewProps.onOpenThread(root));

      act(() => result.current.conversationViewProps.onAddThreadAttachments?.([file]));
      expect(result.current.conversationViewProps.threadError).toBe("attachmentTooLarge");
      act(() => vi.advanceTimersByTime(5000));
      expect(result.current.conversationViewProps.threadError).toBe("");

      act(() => result.current.conversationViewProps.onAddThreadAttachments?.([file]));
      act(() => vi.advanceTimersByTime(4000));
      await act(async () => result.current.conversationViewProps.onOpenThread(secondRoot));
      expect(result.current.conversationViewProps.threadError).toBe("");
      act(() => result.current.conversationViewProps.onAddThreadAttachments?.([file]));
      act(() => vi.advanceTimersByTime(1000));
      expect(result.current.conversationViewProps.threadError).toBe("attachmentTooLarge");
      act(() => result.current.conversationViewProps.onCloseThread());
      await act(async () => result.current.conversationViewProps.onOpenThread(secondRoot));
      expect(result.current.conversationViewProps.threadError).toBe("");

      act(() => result.current.conversationViewProps.onAddThreadAttachments?.([file]));
      unmount();
      expect(vi.getTimerCount()).toBe(0);
    });

    it.each(["composer", "thread"])("preserves a %s send failure when an attachment warning expires", async (scope) => {
      apiMocks.sendMessageRequest.mockRejectedValue(new Error("Upload failed. Try again."));
      const { result } = renderConversationController({ data: dataWithMessages([root]) });
      const file = new File(["valid"], "valid.txt", { type: "text/plain" });
      if (scope === "thread") {
        await act(async () => result.current.conversationViewProps.onOpenThread(root));
      }
      const addAttachments = () => {
        const props = result.current.conversationViewProps;
        return scope === "thread" ? props.onAddThreadAttachments : props.onAddAttachments;
      };
      const displayedError = () => {
        const props = result.current.conversationViewProps;
        return scope === "thread" ? props.threadError : props.composerError;
      };
      act(() => addAttachments()?.([oversizedFile()]));
      expect(displayedError()).toBe("attachmentTooLarge");
      act(() => addAttachments()?.([file]));
      expect(displayedError()).toBe("");
      act(() => addAttachments()?.([oversizedFile()]));
      expect(displayedError()).toBe("attachmentTooLarge");
      act(() => {
        const props = result.current.conversationViewProps;
        if (scope === "thread") {
          props.onRemoveThreadAttachment?.(props.threadAttachmentDrafts?.[0]?.id ?? "");
        } else {
          props.onRemoveAttachment?.(props.attachmentDrafts?.[0]?.id ?? "");
        }
      });
      expect(displayedError()).toBe("");
      act(() => addAttachments()?.([file]));
      act(() => addAttachments()?.([oversizedFile()]));

      await act(async () => {
        const props = result.current.conversationViewProps;
        await (scope === "thread" ? props.onSendThreadReply() : props.onSendMessage());
      });
      expect(apiMocks.sendMessageRequest).toHaveBeenCalledOnce();
      expect(displayedError()).toBe("Upload failed. Try again.");
      act(() => vi.advanceTimersByTime(5000));
      expect(displayedError()).toBe("Upload failed. Try again.");
      act(() => addAttachments()?.([oversizedFile()]));
      act(() => vi.advanceTimersByTime(5000));
      expect(displayedError()).toBe("Upload failed. Try again.");
    });
  });

  it("does not derive working participants from recent message history", () => {
    const { result } = renderConversationController({
      data: dataWithMessages([
        {
          id: "msg-user",
          content: "hi",
          created_at: new Date().toISOString(),
          sender_id: "u-admin",
        },
        {
          id: "msg-tool",
          content: '📄 Web Fetch: from https://example.com {"url":"https://example.com"}',
          created_at: new Date().toISOString(),
          metadata: { codex: { delivery_kind: "tool", request_id: "msg-user" } },
          sender_id: "u-demo",
        },
      ]),
    });

    expect(result.current.conversationViewProps.workingParticipants).toEqual([]);
  });

  it("uses the participant work lease selector as the authoritative working source", () => {
    const workingParticipantsForRoom = vi.fn(() => [{ id: "u-demo", name: "demo" }]);
    const { result } = renderConversationController({ workingParticipantsForRoom });

    expect(result.current.conversationViewProps.workingParticipants).toEqual([{ id: "u-demo", name: "demo" }]);
    expect(workingParticipantsForRoom).toHaveBeenCalledWith("room-1", []);
  });

  it("scrolls the message list to the bottom when it becomes active", () => {
    const { result, rerender } = renderConversationController({ messageListActive: false });
    const messageList = createScrollableMessageList(900, 240);
    result.current.conversationViewProps.messageListRef.current = messageList;

    expect(messageList.scrollTop).toBe(0);

    rerender({ messageListActive: true });

    expect(messageList.scrollTop).toBe(900);
  });

  it("scrolls to the bottom when an already-active message list mounts after reload data arrives", async () => {
    const { result, rerender } = renderConversationController({
      data: dataWithMessages([]),
      messageListActive: true,
    });
    const messageList = createScrollableMessageList(900, 240);

    expect(messageList.scrollTop).toBe(0);
    result.current.conversationViewProps.messageListRef.current = messageList;

    rerender({
      data: dataWithMessages([
        {
          id: "msg-after-reload",
          content: "latest message",
          created_at: "2026-07-15T08:00:00Z",
          sender_id: "u-demo",
        },
      ]),
      messageListActive: true,
    });

    await act(async () => {
      await nextAnimationFrame();
    });
    expect(messageList.scrollTop).toBe(900);
  });

  it("keeps an active message list pinned when new visible messages arrive", async () => {
    const firstMessage: IMMessage = {
      id: "msg-1",
      content: "hello",
      created_at: "2026-06-16T10:00:00Z",
      sender_id: "u-admin",
    };
    const secondMessage: IMMessage = {
      id: "msg-2",
      content: "reply",
      created_at: "2026-06-16T10:01:00Z",
      sender_id: "u-demo",
    };
    const initialData = dataWithMessages([firstMessage]);
    const { result, rerender } = renderConversationController({
      data: initialData,
      messageListActive: false,
    });
    const messageList = createScrollableMessageList(900, 240);
    result.current.conversationViewProps.messageListRef.current = messageList;
    rerender({ data: initialData, messageListActive: true });

    Object.defineProperty(messageList, "scrollHeight", {
      configurable: true,
      get: () => 1120,
    });
    rerender({
      data: dataWithMessages([firstMessage, secondMessage]),
      messageListActive: true,
    });

    await waitFor(() => expect(messageList.scrollTop).toBe(1120));
  });

  it("keeps an active message list pinned when an existing visible message changes", async () => {
    const firstMessage: IMMessage = {
      id: "msg-1",
      content: "loading",
      created_at: "2026-06-16T10:00:00Z",
      sender_id: "u-demo",
    };
    const initialData = dataWithMessages([firstMessage]);
    const { result, rerender } = renderConversationController({
      data: initialData,
      messageListActive: false,
    });
    const messageList = createScrollableMessageList(900, 240);
    result.current.conversationViewProps.messageListRef.current = messageList;
    rerender({ data: initialData, messageListActive: true });

    messageList.setScrollHeight(1120);
    rerender({
      data: dataWithMessages([{ ...firstMessage, content: "final answer with more rendered content" }]),
      messageListActive: true,
    });

    await waitFor(() => expect(messageList.scrollTop).toBe(1120));
  });

  it("does not follow incoming messages when the user has scrolled away from the bottom", async () => {
    const firstMessage: IMMessage = {
      id: "msg-1",
      content: "hello",
      created_at: "2026-06-16T10:00:00Z",
      sender_id: "u-admin",
    };
    const secondMessage: IMMessage = {
      id: "msg-2",
      content: "reply",
      created_at: "2026-06-16T10:01:00Z",
      sender_id: "u-demo",
    };
    const initialData = dataWithMessages([firstMessage]);
    const { result, rerender } = renderConversationController({
      data: initialData,
      messageListActive: false,
    });
    const messageList = createScrollableMessageList(900, 240);
    result.current.conversationViewProps.messageListRef.current = messageList;
    rerender({ data: initialData, messageListActive: true });
    await nextAnimationFrame();

    act(() => {
      messageList.scrollTop = 120;
      messageList.dispatchEvent(new Event("scroll"));
    });
    await act(async () => {
      await nextAnimationFrame();
    });

    messageList.setScrollHeight(1120);
    rerender({
      data: dataWithMessages([firstMessage, secondMessage]),
      messageListActive: true,
    });
    await act(async () => {
      await nextAnimationFrame();
    });

    expect(messageList.scrollTop).toBe(120);
  });

  it("preserves history position without announcing the user's own message", async () => {
    const firstMessage: IMMessage = {
      id: "msg-1",
      content: "hello",
      created_at: "2026-06-16T10:00:00Z",
      sender_id: "u-demo",
    };
    const initialData = dataWithMessages([firstMessage]);
    apiMocks.sendMessageRequest.mockResolvedValue({
      id: "msg-user",
      content: "my reply",
      created_at: "2026-06-16T10:01:00Z",
      sender_id: "u-admin",
    });
    const { result, rerender } = renderConversationController({
      data: initialData,
      messageListActive: false,
    });
    const messageList = createScrollableMessageList(900, 240);
    result.current.conversationViewProps.messageListRef.current = messageList;
    rerender({ data: initialData, messageListActive: true });
    await nextAnimationFrame();

    act(() => {
      messageList.scrollTop = 120;
      messageList.dispatchEvent(new Event("scroll"));
    });
    await act(async () => {
      await nextAnimationFrame();
    });
    messageList.setScrollHeight(1120);

    const editor = document.createElement("div");
    editor.textContent = "my reply";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
    await act(async () => {
      await result.current.conversationViewProps.onSendMessage();
    });
    rerender({
      data: dataWithMessages([
        firstMessage,
        {
          id: "msg-user",
          content: "my reply",
          created_at: "2026-06-16T10:01:00Z",
          sender_id: "u-admin",
        },
      ]),
      messageListActive: true,
    });

    await waitFor(() => {
      expect(messageList.scrollTop).toBe(120);
      expect(result.current.conversationViewProps.hasNewMessages).toBe(false);
    });
  });

  it("keeps a single message-list scroll listener across data rerenders", () => {
    const firstMessage: IMMessage = {
      id: "msg-1",
      content: "hello",
      created_at: "2026-06-16T10:00:00Z",
      sender_id: "u-admin",
    };
    const secondMessage: IMMessage = {
      id: "msg-2",
      content: "reply",
      created_at: "2026-06-16T10:01:00Z",
      sender_id: "u-demo",
    };
    const initialData = dataWithMessages([firstMessage]);
    const { result, rerender } = renderConversationController({
      data: initialData,
      messageListActive: false,
    });
    const messageList = createScrollableMessageList(900, 240);
    const addEventListenerSpy = vi.spyOn(messageList, "addEventListener");
    result.current.conversationViewProps.messageListRef.current = messageList;

    rerender({ data: initialData, messageListActive: true });
    rerender({ data: dataWithMessages([firstMessage, secondMessage]), messageListActive: true });

    expect(addEventListenerSpy.mock.calls.filter(([event]) => event === "scroll")).toHaveLength(1);
  });

  it("does not open its own IM event subscription", () => {
    renderConversationController();

    expect(subscribeIMEventsMock).not.toHaveBeenCalled();
  });

  it("replaces an untouched draft instead of stacking the withdrawn text on it", async () => {
    const { result } = renderConversationController({ data: dataWithMessages([]) });
    const editor = document.createElement("div");
    editor.textContent = "typed before the withdraw";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    const item = {
      id: "message-untouched",
      room_id: directConversation.id,
      text: "queued text",
      state: "queued" as const,
      created_at: "2026-01-01T00:00:00Z",
    };
    const plan = result.current.conversationViewProps.onBeforeRestoreQueuedMessage!(item);
    expect(plan.needsConfirmation).toBe(true);

    await act(async () => {
      await result.current.conversationViewProps.onRestoreQueuedMessage!(item, [], plan.capturedDraft);
    });

    // The draft is re-parsed from storage inside the update, so the restore has to
    // recognise its own snapshot by content; comparing array identity would stack
    // the withdrawn text under a draft the user never touched.
    expect(result.current.conversationViewProps.draftText).toBe("queued text");
  });

  it("pins every queued withdrawal to the draft it was confirmed against", async () => {
    const otherRoom = { ...directConversation, id: "room-other", messages: [] };
    const data: IMData = { ...dataWithMessages([]), rooms: [{ ...directConversation, messages: [] }, otherRoom] };
    const { result } = renderConversationController({ data });

    const editor = document.createElement("div");
    editor.textContent = "typed before the withdraw";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    const item = {
      id: "message-a",
      room_id: directConversation.id,
      text: "queued text",
      state: "queued" as const,
      created_at: "2026-01-01T00:00:00Z",
    };
    const plan = result.current.conversationViewProps.onBeforeRestoreQueuedMessage!(item);
    expect(plan.needsConfirmation).toBe(true);
    expect(plan.capturedDraft?.content).toEqual([{ type: "text", text: "typed before the withdraw" }]);

    // A confirmation for a room that is not on screen captures nothing, and must
    // not take the first snapshot with it.
    const elsewhere = result.current.conversationViewProps.onBeforeRestoreQueuedMessage!({
      ...item,
      id: "message-b",
      room_id: otherRoom.id,
    });
    expect(elsewhere.capturedDraft).toBeNull();
    expect(plan.capturedDraft?.content).toEqual([{ type: "text", text: "typed before the withdraw" }]);

    // A second confirmation in the same room captures the newer draft. The first
    // snapshot has to survive that, or the first restore would compare the live
    // draft against itself and replace what the user typed.
    editor.textContent = "typed before the withdraw, plus more";
    act(() => {
      result.current.conversationViewProps.onSyncComposer();
    });
    const second = result.current.conversationViewProps.onBeforeRestoreQueuedMessage!({
      ...item,
      id: "message-c",
    });
    expect(second.capturedDraft?.content).toEqual([{ type: "text", text: "typed before the withdraw, plus more" }]);
    expect(plan.capturedDraft?.content).toEqual([{ type: "text", text: "typed before the withdraw" }]);

    await act(async () => {
      await result.current.conversationViewProps.onRestoreQueuedMessage!(item, [], plan.capturedDraft);
    });

    // The snapshot no longer matches the live draft, so the restore keeps what the
    // user typed and puts the withdrawn text below it instead of replacing it.
    const restored = result.current.conversationViewProps.draftText;
    expect(restored).toContain("queued text");
    expect(restored).toContain("plus more");
  });
});

describe("conversation steering target", () => {
  const worker: ConversationWorkingParticipant = {
    id: "u-demo",
    name: "demo",
    participantID: "pt-demo",
    leaseID: "lease-demo",
    canSteer: true,
    roomID: "room-1",
  };
  const manager: ConversationWorkingParticipant = {
    id: "u-manager",
    name: "manager",
    participantID: "pt-manager",
    leaseID: "lease-manager",
    canSteer: true,
    roomID: "room-1",
  };
  const managerRoom: IMConversation = { ...directConversation, manager_id: "u-manager", messages: [] };
  const managerData: IMData = {
    current_user_id: "u-admin",
    rooms: [managerRoom],
    users,
  };

  function seedSteerDraft(result: ReturnType<typeof renderConversationController>["result"]) {
    const editor = document.createElement("div");
    editor.textContent = "change course";
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });
  }

  async function steer(result: ReturnType<typeof renderConversationController>["result"]) {
    await act(async () => {
      await result.current.conversationViewProps.onSteerMessage?.();
    });
  }

  it("does not fall back to the only worker while the configured manager is idle", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [worker],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toBe("steerNoActiveTurn");
  });

  it("steers the manager turn when the manager is working", async () => {
    apiMocks.steerMessageRequest.mockReset();
    apiMocks.steerMessageRequest.mockResolvedValue({});
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [worker, manager],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).toHaveBeenCalledTimes(1);
    expect(apiMocks.steerMessageRequest).toHaveBeenCalledWith({
      room_id: "room-1",
      participant_id: "pt-manager",
      content: "change course",
      lease_id: "lease-manager",
    });
  });

  it("does not steer a manager thread turn", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [worker, { ...manager, threadRootID: "root-1" }],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toBe("steerNoActiveTurn");
  });

  it("keeps the single-worker fallback when the room has no manager", async () => {
    apiMocks.steerMessageRequest.mockReset();
    apiMocks.steerMessageRequest.mockResolvedValue({});
    const { result } = renderConversationController({
      workingParticipantsForRoom: () => [worker],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).toHaveBeenCalledTimes(1);
    expect(apiMocks.steerMessageRequest).toHaveBeenCalledWith({
      room_id: "room-1",
      participant_id: "pt-demo",
      content: "change course",
      lease_id: "lease-demo",
    });
  });

  it("reports a stale turn instead of claiming the guidance landed", async () => {
    apiMocks.steerMessageRequest.mockReset();
    apiMocks.steerMessageRequest.mockRejectedValue({ code: "steer_stale_turn" });
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [manager],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).toHaveBeenCalledTimes(1);
    expect(result.current.conversationViewProps.composerError).toBe("steerStaleTurn");
  });

  it("does not steer a working row that carries no lease", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [{ ...manager, leaseID: undefined }],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toBe("steerNoActiveTurn");
  });

  it("does not steer a turn whose runtime does not accept guidance", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [{ ...manager, canSteer: false }],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toBe("steerNoActiveTurn");
  });

  it("keeps quote chips when guidance is steered", async () => {
    apiMocks.steerMessageRequest.mockReset();
    apiMocks.steerMessageRequest.mockResolvedValue({});
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [manager],
    });
    seedSteerDraft(result);
    act(() => {
      result.current.conversationViewProps.onAddQuote!({ text: "quoted", messageID: "m-src" });
    });
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(1);

    await steer(result);

    expect(apiMocks.steerMessageRequest).toHaveBeenCalledTimes(1);
    // Only the plain text was sent as guidance, so the quote is still the user's.
    expect(result.current.conversationViewProps.quoteChips).toHaveLength(1);
  });

  it("leaves a draft the user changed while the guidance was in flight", async () => {
    apiMocks.steerMessageRequest.mockReset();
    let finish: () => void = () => {};
    apiMocks.steerMessageRequest.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve({});
        }),
    );
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [manager],
    });
    seedSteerDraft(result);

    let steering: Promise<void> = Promise.resolve();
    await act(async () => {
      steering = result.current.conversationViewProps.onSteerMessage!();
      await Promise.resolve();
    });
    const editor = result.current.conversationViewProps.editorRef.current!;
    editor.textContent = "next message";
    act(() => result.current.conversationViewProps.onSyncComposer());

    await act(async () => {
      finish();
      await steering;
    });

    expect(editor.textContent).toBe("next message");
  });

  it("does not steer a cloud-agent conversation", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: {
        ...managerData,
        rooms: [{ ...managerRoom, cloud_agent: { agent_id: "agt_cloud", connection_id: "conn", user_id: "u-demo" } }],
      },
      workingParticipantsForRoom: () => [manager],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
  });

  it("does not steer a collaboration transcript", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: {
        ...managerData,
        rooms: [{ ...managerRoom, is_direct: false, members: ["u-admin", "u-manager"] }],
      },
      workingParticipantsForRoom: () => [manager],
    });
    seedSteerDraft(result);

    await steer(result);

    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
  });

  it("does not steer a draft that carries a file reference", async () => {
    apiMocks.steerMessageRequest.mockReset();
    const { result } = renderConversationController({
      data: managerData,
      workingParticipantsForRoom: () => [manager],
    });
    const editor = document.createElement("div");
    editor.textContent = "review this ";
    const token = document.createElement("span");
    token.dataset.composerFile = JSON.stringify({
      source: "workspace",
      agent_id: "pt-demo",
      path: "src/main.ts",
      name: "main.ts",
      label: "main.ts",
    });
    token.textContent = "@main.ts";
    editor.append(token);
    act(() => {
      result.current.conversationViewProps.editorRef.current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    await steer(result);

    // The chip's reference has no channel on the steer payload: sending only its
    // label would drop the file and then clear the chip from the composer.
    expect(apiMocks.steerMessageRequest).not.toHaveBeenCalled();
    expect(result.current.conversationViewProps.composerError).toBe("steerTextOnly");
  });
});
