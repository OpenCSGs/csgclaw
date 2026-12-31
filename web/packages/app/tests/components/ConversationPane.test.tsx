import testWorkingTurnStyles from "@/components/business/ConversationPane/WorkingTurn.module.css";
import testConversationThreadsStyles from "@/components/business/ConversationPane/ConversationThreads.module.css";
import testConversationAttachmentsStyles from "@/components/business/ConversationPane/ConversationAttachments.module.css";
import testConversationMessageListStyles from "@/components/business/ConversationPane/ConversationMessageList.module.css";
import testMentionPickerStyles from "@/components/business/ConversationPane/MentionPicker.module.css";
import { createQueryWrapper } from "../helpers/queryClient";
import { createRef, useRef, useState } from "react";
import { MemoryRouter } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConversationPane } from "@/components/business/ConversationWorkspace/ConversationPane";
import { AgentActivityMsgTypes, CSGCLAW_AGENT_ACTIVITY_TYPE } from "@/shared/constants/messages";
import { CHAT_SIDE_PANEL_WIDTH_STORAGE_KEY } from "@/shared/storage/keys";
import type { ConversationPaneProps } from "@/components/business/ConversationPane";
import { scionGraph, scionIssue } from "@/api/scionRooms";
import { fetchMessagePageRequest } from "@/api/im";
import { agentToDraft } from "@/models/agents";
import type { IMConversation, IMMessage, IMUser, ThreadView, TranslateFn } from "@/models/conversations";
import {
  getCollapsedSelectionTextOffset,
  parseComposerSegments,
  segmentsToPlainText,
  type ComposerSegment,
} from "@/models/composer";

vi.mock("@/api/im", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/im")>();
  return {
    ...actual,
    fetchMessagesRequest: vi.fn(async () => []),
    fetchMessagePageRequest: vi.fn(async () => ({ messages: [], has_more: false })),
  };
});

vi.mock("@/shared/realtime/imEvents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/shared/realtime/imEvents")>()),
  subscribeIMEvents: vi.fn(() => () => undefined),
}));

vi.mock("@/api/scionRooms", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/scionRooms")>()),
  scionGraph: vi.fn(async () => ({ nodes: [], edges: [], truncated: false })),
  scionIssue: vi.fn(),
  scionRefs: vi.fn(async () => ({ branches: [] })),
}));

const users: IMUser[] = [
  {
    accent_hex: "#8b1d2c",
    avatar: "AD",
    id: "u-admin",
    name: "本地用户",
    role: "admin",
  },
  {
    accent_hex: "#0f5b66",
    avatar: "MG",
    id: "u-manager",
    name: "manager",
    role: "worker",
  },
];

const roomUsers: IMUser[] = [
  users[0],
  {
    accent_hex: "#4f2ec7",
    avatar: "D",
    id: "u-dev",
    name: "dev",
    role: "worker",
  },
  users[1],
  {
    accent_hex: "#1f57c8",
    avatar: "Q",
    id: "u-qa",
    name: "qa",
    role: "worker",
  },
  {
    accent_hex: "#047857",
    avatar: "U",
    id: "u-ux",
    name: "ux",
    role: "worker",
  },
  {
    accent_hex: "#0f5b66",
    avatar: "S",
    id: "u-sales",
    name: "sales",
    role: "worker",
  },
];

const usersById = new Map(users.map((user) => [user.id, user]));

function toolActivityContent(summary: string) {
  return JSON.stringify({
    type: CSGCLAW_AGENT_ACTIVITY_TYPE,
    content: {
      msgtype: AgentActivityMsgTypes.tool,
      body: "Tool running",
      tool: {
        id: "tool-1",
        input_summary: summary,
        kind: "execute",
        status: "running",
        title: "Run shell command",
      },
    },
  });
}

function questionActivityContent(id = "request-1", autoResolveAt = "") {
  return JSON.stringify({
    type: CSGCLAW_AGENT_ACTIVITY_TYPE,
    content: {
      msgtype: AgentActivityMsgTypes.question,
      body: "Question pending",
      question: {
        id,
        status: "pending",
        ...(autoResolveAt ? { auto_resolve_at: autoResolveAt } : {}),
        questions: [
          {
            id: "color",
            header: "Color",
            question: "Choose a color",
            options: [{ label: "Blue", description: "Cool" }],
          },
          {
            id: "detail",
            header: "Detail",
            question: "Add more detail",
            options: [],
          },
        ],
      },
    },
    channel: "csgclaw",
    event_id: `question-${id}`,
    origin_server_ts: 1,
    room_id: "room-1",
    sender: "manager",
    version: 1,
  });
}

const t: TranslateFn = (key, params = {}) => {
  const labels: Record<string, string> = {
    close: "Close",
    composerTip: "Enter to send",
    directMessagesSection: "Direct Messages",
    inputPlaceholder: "Message",
    tokenRateLabel: "Estimated output rate: {rate} tokens per second",
    localIdentityFallback: "Local user",
    conversationWorkingEditing: "Editing",
    conversationWorkingGeneratingReply: "Generating reply",
    conversationWorkingOpenActivity: "View {name}'s activity: {detail}",
    conversationWorkingPreparingReply: "Preparing a reply",
    conversationWorkingReading: "Reading",
    conversationWorkingReplying: "Replying",
    conversationWorkingRunning: "Running",
    conversationWorkingSearching: "Searching",
    conversationWorkingThinking: "Thinking",
    conversationWorkingUsingTool: "Using tool",
    conversationWorkingWaiting: "Waiting",
    deleteRoom: "deleteRoom",
    deleteRoomConfirm: "deleteRoomConfirm",
    deleteRoomConfirmBody: "deleteRoomConfirmBody",
    deleteRoomFailed: "deleteRoomFailed",
    "errors.room_has_active_tasks": "当前房间仍有未完成的任务。请先停止或完成任务，再删除房间。",
    agentActivityEmpty: "No activity yet",
    agentActivityChronological: "Chronological",
    agentActivityEventsCount: "{count} events",
    agentActivityLoadFailed: "Failed to load activity",
    agentActivityLoading: "Loading activity",
    agentActivityNoFilteredResults: "No matching activity",
    agentActivitySummaryLabel: "Activity summary",
    agentActivitySortLabel: "Activity order",
    agentActivityTimelineLabel: "Activity timeline",
    agentActivityTitle: "Activity",
    agentActivityToolCallsCount: "{count} tool calls",
    agentActivityNewestFirst: "Newest first",
    conversationActivityOpen: "Activity records",
    conversationActivityActorFilter: "Filter activity by participant",
    conversationActivityAllActors: "All",
    conversationActivityRoomTimeline: "Current conversation · {name} · Room activity",
    conversationActivityResize: "Resize activity side panel",
    chatSideResize: "Resize chat sidebar",
    latestThreadReply: "Latest reply",
    replyInThread: "Reply in thread",
    send: "Send",
    timestampToday: "Today",
    timestampYesterday: "Yesterday",
    threadComposerPlaceholder: "Reply in thread",
    threadNoReplies: "No replies",
    threadPanelTitle: "Thread",
    threadSingleReply: "{count} reply",
    previewAttachmentNamed: "Preview attachment: {name}",
  };
  if (key === "threadReplies") {
    return `${params.count ?? 0} replies`;
  }
  const label = labels[key] ?? key;
  return Object.entries(params).reduce((text, [name, value]) => text.replace(`{${name}}`, String(value)), label);
};

function renderThreadPane({
  agents = [],
  conversationTitle = "manager",
  conversationMembers = users,
  conversationType,
  isDirect = true,
  messages,
  onClearRoomMessages = vi.fn(),
  onCloseThread = vi.fn(),
  onDeleteRoom = vi.fn(),
  onOpenAgentDetail = vi.fn(),
  onPreserveMessageAnchor = vi.fn(),
  onPreviewUser = vi.fn(),
  onRemoveMember = vi.fn(),
  onSendMessage = vi.fn(),
  replies = [],
  showToolCalls = false,
  mentionCandidates = [],
  mentionIndex = 0,
  visibleMessages,
  memberActionBusyID = "",
  memberActionError = "",
  onClearMemberActionError = vi.fn(),
  onApplyMention = vi.fn(),
  agentDetailPanelProps = null,
  agentDetailPanelStateRef,
  usersByIdOverride = usersById,
  statefulThreads = false,
  initialThreadRootID = "msg-root",
  onRestoreThread = vi.fn(),
  workingParticipants = [],
  onStopWorkingTurn = vi.fn(),
  cloudAgent,
  scionMembers,
  scionRepository = conversationType === "scion" ? "https://scion.opencsg.com/acme/demo" : undefined,
}: {
  agents?: NonNullable<ConversationPaneProps["agents"]>;
  agentDetailPanelProps?: ConversationPaneProps["agentDetailPanelProps"];
  agentDetailPanelStateRef?: { close?: () => void };
  conversationTitle?: string;
  conversationMembers?: IMUser[];
  conversationType?: IMConversation["type"];
  isDirect?: boolean;
  messages?: IMConversation["messages"];
  visibleMessages?: IMConversation["messages"];
  mentionCandidates?: IMUser[];
  mentionIndex?: number;
  onClearRoomMessages?: (id: string) => void;
  onCloseThread?: () => void;
  onDeleteRoom?: ConversationPaneProps["onDeleteRoom"];
  onApplyMention?: (user: IMUser) => void;
  onOpenAgentDetail?: NonNullable<ConversationPaneProps["onOpenAgentDetail"]>;
  onPreserveMessageAnchor?: NonNullable<ConversationPaneProps["onPreserveMessageAnchor"]>;
  onPreviewUser?: (user: IMUser) => void;
  onRemoveMember?: (memberID: string) => void;
  onSendMessage?: ConversationPaneProps["onSendMessage"];
  memberActionBusyID?: string;
  memberActionError?: string;
  onClearMemberActionError?: () => void;
  replies?: ThreadView["replies"];
  showToolCalls?: boolean;
  usersByIdOverride?: ConversationPaneProps["usersById"];
  statefulThreads?: boolean;
  initialThreadRootID?: string;
  onRestoreThread?: (rootID: string) => void;
  workingParticipants?: ConversationPaneProps["workingParticipants"];
  onStopWorkingTurn?: ConversationPaneProps["onStopWorkingTurn"];
  cloudAgent?: IMConversation["cloud_agent"];
  scionMembers?: IMConversation["scion_remote_members"];
  scionRepository?: string;
} = {}) {
  const root = {
    content: "Hi! How can I help you today?",
    created_at: "2026-05-25T08:13:00Z",
    id: "msg-root",
    sender_id: "u-manager",
  };
  vi.mocked(fetchMessagePageRequest).mockResolvedValue({
    messages: [...(messages ?? [root]), ...(replies ?? [])],
    has_more: false,
  });
  const thread: ThreadView = {
    replies,
    room_id: "room-1",
    root,
    summary: {
      context_summary: { root_excerpt: root.content },
      reply_count: 0,
      root_id: root.id,
    },
  };

  function Harness({ timelineMessages = messages || [root] }: { timelineMessages?: IMMessage[] }) {
    const conversation: IMConversation = {
      id: "room-1",
      is_direct: isDirect,
      members: conversationMembers.map((user) => user.id),
      messages: timelineMessages,
      title: conversationTitle,
      type: conversationType,
      scion_repository: scionRepository,
      cloud_agent: cloudAgent,
      scion_remote_members: scionMembers,
    };
    const [selection, setSelection] = useState(() =>
      initialThreadRootID ? { roomID: conversation.id, rootID: initialThreadRootID } : null,
    );
    const restoreCount = useRef(0);
    const [showChannelTools, setShowChannelTools] = useState(false);
    const [showMemberList, setShowMemberList] = useState(false);
    const [memberPanelOpen, setMemberPanelOpen] = useState(false);
    const [inviteUserIDs, setInviteUserIDs] = useState<string[]>([]);
    const [showTools, setShowTools] = useState(showToolCalls);
    const [threadDraftSegments, setThreadDraftSegments] = useState<ComposerSegment[]>([]);
    const [draftSegments, setDraftSegments] = useState<ComposerSegment[]>([]);
    const editorRef = useRef<HTMLDivElement>(null);
    const [agentDetailOpen, setAgentDetailOpen] = useState(Boolean(agentDetailPanelProps));
    if (agentDetailPanelStateRef) {
      agentDetailPanelStateRef.close = () => setAgentDetailOpen(false);
    }
    return (
      <ConversationPane
        activeThreadSelection={selection}
        activeThreadView={{
          ...thread,
          root: timelineMessages.find((message) => message.id === selection?.rootID) ?? root,
        }}
        agents={agents}
        workingParticipants={workingParticipants}
        onStopWorkingTurn={onStopWorkingTurn}
        authBusyProvider=""
        authStatuses={{}}
        channelToolsRef={createRef<HTMLDivElement>()}
        composerError=""
        conversation={conversation}
        conversationMembers={conversationMembers}
        currentUserID="u-admin"
        draftSegments={draftSegments}
        draftText={segmentsToPlainText(draftSegments)}
        editorRef={editorRef}
        inviteActionLabel="Invite"
        locale="zh"
        logAgent={null}
        managerProfile={null}
        composerDisabledReason=""
        memberMenuRef={createRef<HTMLDivElement>()}
        mentionCandidates={mentionCandidates}
        mentionIndex={mentionIndex}
        mentionableUsersByName={new Map([["manager", users[1]]])}
        messageActionBusy=""
        messageActionFeedback={{}}
        messageListRef={createRef<HTMLElement>()}
        memberActionBusyID={memberActionBusyID}
        memberActionError={memberActionError}
        onApplyMention={onApplyMention}
        onClearRoomMessages={onClearRoomMessages}
        onClearMemberActionError={onClearMemberActionError}
        onCloseThread={() => {
          if (statefulThreads) setSelection(null);
          onCloseThread();
        }}
        onComposerCompositionEnd={() => {}}
        onComposerCompositionStart={() => {}}
        onComposerKeyDown={() => {}}
        onDeleteRoom={onDeleteRoom}
        onInviteAction={() => setMemberPanelOpen((open) => !open)}
        onMessageAction={() => {}}
        onOpenAgentDetail={onOpenAgentDetail}
        onPreserveMessageAnchor={onPreserveMessageAnchor}
        onOpenThread={(message) => {
          if (statefulThreads && message.id) setSelection({ roomID: conversation.id, rootID: message.id });
        }}
        onRestoreThread={
          statefulThreads
            ? (rootID) => {
                onRestoreThread(rootID);
                if (++restoreCount.current > 6) throw new Error("Thread roots keep alternating");
                setSelection({ roomID: conversation.id, rootID });
              }
            : undefined
        }
        onRemoveMember={onRemoveMember}
        onProviderLogin={() => {}}
        onPreviewUser={onPreviewUser}
        onSendMessage={onSendMessage}
        onSendThreadReply={() => {}}
        onSyncComposer={() => setDraftSegments(parseComposerSegments(editorRef.current))}
        onToggleChannelTools={setShowChannelTools}
        onToggleMemberList={setShowMemberList}
        onToggleToolCalls={setShowTools}
        selectedMessageCount={timelineMessages.length}
        agentDetailPanelProps={agentDetailOpen ? agentDetailPanelProps : null}
        memberPanelProps={
          memberPanelOpen && !isDirect
            ? {
                agents,
                candidates: [],
                currentUserID: "u-admin",
                inviteUserIDs,
                members: conversationMembers,
                memberActionBusyID,
                memberActionError,
                onRemoveMember,
                onExternalMembershipChange: () => {},
                onClose: () => setMemberPanelOpen(false),
                onInvite: () => {},
                onInviteUserIDsChange: setInviteUserIDs,
                onPreviewUser,
                t,
              }
            : null
        }
        showChannelTools={showChannelTools}
        showMemberList={showMemberList}
        showToolCalls={showTools}
        t={t}
        theme="light"
        threadDraftSegments={threadDraftSegments}
        threadError=""
        threadLoading={false}
        onThreadDraftChange={setThreadDraftSegments}
        usersById={usersByIdOverride}
        visibleMessages={visibleMessages ?? timelineMessages}
      />
    );
  }

  const renderContent = (timelineMessages?: IMMessage[]) => {
    const pane = <Harness timelineMessages={timelineMessages} />;
    return cloudAgent || conversationType === "on_demand" ? <MemoryRouter>{pane}</MemoryRouter> : pane;
  };
  const view = render(renderContent(), { wrapper: createQueryWrapper().wrapper });
  return {
    ...view,
    rerenderMessages: (timelineMessages: IMMessage[]) => view.rerender(renderContent(timelineMessages)),
  };
}

describe("ConversationPane", () => {
  it("keeps the issue list mounted under a dialog and returns to the last issue read", async () => {
    const user = userEvent.setup();
    const nodes = [2, 1].map((number) => ({
      number,
      title: "Task " + number,
      state: "open" as const,
      board_lane: "ready" as const,
      critical: false,
      layer: 0,
    }));
    const graph = { nodes, edges: [], truncated: false };
    // The progress summary and the repository list each load the graph.
    vi.mocked(scionGraph).mockResolvedValueOnce(graph).mockResolvedValueOnce(graph);
    vi.mocked(scionIssue).mockResolvedValueOnce(nodes[0]).mockResolvedValueOnce(nodes[1]);
    renderThreadPane({ isDirect: false, conversationType: "scion" });
    await user.click(screen.getByRole("button", { name: "scionTasks" }));
    const first = await screen.findByRole("button", { name: "#2 Task 2" });
    const second = screen.getByRole("button", { name: "#1 Task 1" });
    await user.click(first);
    const dialog = await screen.findByRole("dialog", { name: /Task 2/ });
    expect(first).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "scionNextIssue" }));
    await screen.findByRole("dialog", { name: /Task 1/ });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(second).toHaveFocus();
    vi.mocked(scionIssue).mockResolvedValueOnce(nodes[0]);
    await user.click(first);
    await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(first).toHaveFocus());
  });

  it.each([false, true])("folds only human messages in the transcript and thread (direct=%s)", (isDirect) => {
    const colleague = { id: "u-colleague", name: "Colleague", role: "human" };
    const root = { id: "msg-root", content: "User request", sender_id: "u-admin" };
    const replies = [
      { id: "reply", content: "Agent report", sender_id: "u-manager" },
      { id: "follow-up", content: "Colleague request", sender_id: colleague.id },
    ];
    const height = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(420);
    try {
      const { container } = renderThreadPane({
        isDirect,
        conversationType: isDirect ? undefined : "scion",
        usersByIdOverride: new Map(usersById).set(colleague.id, colleague),
        messages: [root, ...replies],
        replies,
      });
      for (const selector of [".messages", ".thread-panel-body"]) {
        const pane = within(container.querySelector<HTMLElement>(selector)!);
        for (const message of [root, ...replies]) {
          const row = pane.getByText(message.content).closest<HTMLElement>("[data-message-id]")!;
          const toggle = within(row).queryByRole("button", { name: "messageLongExpand" });
          if (message.sender_id === "u-manager") {
            expect(toggle).toBeNull();
          } else {
            expect(toggle).toHaveAttribute("aria-expanded", "false");
          }
        }
      }
    } finally {
      height.mockRestore();
    }
  });

  it.each([
    ["autonomous", "autonomousCollaboration"],
    ["on_demand", "onDemandCollaboration"],
  ] as const)("shows the %s mode with the room title", (conversationType, label) => {
    const { container } = renderThreadPane({ isDirect: false, conversationType });
    const badge = container.querySelector(`.chat-header [data-mode="${conversationType}"]`);
    expect(badge).toHaveTextContent(label);
    expect(badge?.closest(".sr-only, [hidden], [aria-hidden=true]")).toBeNull();
    expect(container.querySelector(".composer")).not.toHaveTextContent(label);
    if (conversationType === "autonomous") {
      expect(container.querySelector(".chat-header")).toHaveTextContent("collaborationExperimental");
      expect(screen.queryByRole("button", { name: "roomTasksOpen" })).not.toBeInTheDocument();
    } else {
      expect(container.querySelector(".chat-header")).not.toHaveTextContent("collaborationExperimental");
      expect(screen.getByRole("button", { name: "roomTasksOpen" })).toBeVisible();
    }
  });

  it.each(["on_demand", "autonomous"] as const)("keeps existing %s conversations usable", async (conversationType) => {
    const user = userEvent.setup();
    const onSendMessage = vi.fn();
    const { container } = renderThreadPane({
      isDirect: false,
      conversationType,
      initialThreadRootID: "",
      onSendMessage,
    });
    expect(screen.getByText("Hi! How can I help you today?")).toBeVisible();
    const composer = within(container.querySelector(".composer-box") as HTMLElement);
    await user.type(composer.getByRole("textbox"), "Please continue");
    await user.click(composer.getByRole("button", { name: "Send" }));
    expect(onSendMessage).toHaveBeenCalledOnce();
  });

  it("separates thread execution from public replies only in collaboration rooms", () => {
    const reply: IMMessage = {
      id: "thread-result",
      sender_id: "u-manager",
      content: "Thread result",
      created_at: "2026-11-11T12:00:00Z",
      metadata: {
        csgclaw: {
          turn_progress: {
            id: "thread-turn",
            revision: 1,
            status: "succeeded",
            started_at: "2026-11-11T12:00:00Z",
            ended_at: "2026-11-11T12:02:00Z",
            items: [
              {
                id: "read",
                kind: "tool",
                tool: { name: "read_file", actions: ["read"], status: "completed", input: "private execution" },
              },
            ],
          },
        },
      },
    };
    renderThreadPane({
      isDirect: false,
      conversationType: "autonomous",
      replies: [
        reply,
        { id: "claim", sender_id: "u-manager", content: "Thread acknowledgment", created_at: "2026-11-11T12:01:00Z" },
        {
          id: "coordination",
          sender_id: "u-manager",
          content: "Claimed task-17",
          metadata: { csgclaw: { delivery_kind: "autonomous_task_update" } },
        },
      ],
    });
    const thread = screen.getByRole("complementary", { name: "Thread" });
    expect(within(thread).getByText("Thread result")).toBeVisible();
    expect(within(thread).queryByText("private execution")).not.toBeInTheDocument();
    expect(within(thread).queryByRole("region", { name: "collaborationActivity" })).not.toBeInTheDocument();
    const messages = [...thread.querySelectorAll("[data-message-id]")].filter(
      (message) => message.getAttribute("data-message-id") !== "msg-root",
    );
    expect(messages.map((message) => message.getAttribute("data-message-id"))).toEqual(["claim", "thread-result"]);
  });

  it("opens the remote profile from a thread even with a same-name local agent", () => {
    const remote = { id: "user-scion-dev", name: "dev-1", display_name: "dev-1 · Scion", role: "cloud" };
    const onOpenAgentDetail = vi.fn();
    const onPreviewUser = vi.fn();
    renderThreadPane({
      isDirect: false,
      conversationType: "scion",
      agents: [{ id: "local-dev", name: remote.name }],
      usersByIdOverride: new Map([...usersById, [remote.id, remote]]),
      replies: [{ id: "reply", sender_id: remote.id, content: "Done" }],
      onOpenAgentDetail,
      onPreviewUser,
    });
    const avatar = screen.getByRole("button", { name: /scionRemoteProfile dev-1/ });
    fireEvent.click(avatar);
    expect(onPreviewUser).toHaveBeenCalledWith(remote, avatar);
    expect(onOpenAgentDetail).not.toHaveBeenCalled();
  });

  it("uses the Scion group toolbar without repository actions for a shared directory", () => {
    renderThreadPane({
      isDirect: false,
      conversationType: "scion",
      scionRepository: "",
      scionMembers: [{ id: "scion_remote:dev", agent_id: "dev", name: "Developer", created_by: "bob" }],
    });
    expect(screen.getByText(t("scionRemoteGroup", { count: 1 }))).toBeVisible();
    expect(screen.getByRole("button", { name: "scionMoreTools" })).toBeVisible();
    expect(screen.getByRole("button", { name: "chatFiles" })).toBeVisible();
    for (const name of ["scionTasks", "scionReviews", "scionWorkspaceMenu"]) {
      expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    }
  });

  it("shows a Scion member working without a local lease until its matching reply arrives", () => {
    const request = { id: "job", sender_id: "u-admin", content: "Hello", metadata: { scion_chat_target: "dev" } };
    const { rerenderMessages } = renderThreadPane({
      isDirect: false,
      conversationType: "scion",
      scionMembers: [{ id: "scion_remote:dev", agent_id: "dev", name: "Developer", created_by: "bob" }],
      messages: [request],
      onStopWorkingTurn: vi.fn(),
    });
    const dock = screen.getByRole("region", { name: t("collaborationActivity") });
    expect(dock).toHaveTextContent("Developer");
    expect(dock).toHaveTextContent(t("agentPlazaCloud"));
    expect(dock.querySelector("img")?.getAttribute("src")).toMatch(/^avatar\//);
    expect(dock).toHaveTextContent(t("scionRemoteReplying"));
    expect(dock.querySelector("[data-work-lease-id]")).toBeNull();
    expect(within(dock).queryByRole("button")).toBeNull();
    rerenderMessages([
      request,
      { id: "reply", sender_id: "user-scion-dev", client_message_id: "relay-reply:job", content: "Done" },
    ]);
    expect(dock).not.toBeInTheDocument();
  });

  it("keeps Scion direct chat text-only when opening the conversation", () => {
    renderThreadPane({
      cloudAgent: { user_id: "user-scion-dev", agent_id: "dev", connection_id: "", provider: "scion" },
    });
    expect(screen.queryByLabelText("iaWorkdirTitle")).toBeNull();
    expect(screen.queryByLabelText("addAttachment")).toBeNull();
    expect(screen.queryByRole("button", { name: "scionWorkspaceMenu" })).toBeNull();
    expect(screen.getByRole("button", { name: "taskEntryNew" })).toBeEnabled();
  });

  it("uses the cloud agent name without its identity suffix for both pending and completed replies", () => {
    const job = { id: "cloud-job", sender_id: "u-admin", content: "Hello" };
    const cloudUser = { ...users[1], name: "manager-cloud-c30d6746", role: "cloud" };
    const { container, rerenderMessages } = renderThreadPane({
      cloudAgent: { user_id: "u-manager", agent_id: "agt_cloud", connection_id: "connection" },
      isDirect: true,
      messages: [job],
      usersByIdOverride: new Map([...usersById, [cloudUser.id, cloudUser]]),
    });
    const pending = screen.getByText("Preparing a reply").closest(".message-row");
    expect(container.querySelector(".chat-kicker")).toHaveTextContent(/^manager$/);
    expect(pending?.querySelector(".message-author")).toHaveTextContent(/^manager$/);
    expect(pending?.querySelector(".avatar")).toBeInTheDocument();
    expect(container.querySelector(".composer")).not.toHaveTextContent(/Preparing a reply|cloudChatWaiting/);

    rerenderMessages([
      job,
      { id: "cloud-reply", sender_id: "u-manager", client_message_id: "relay-reply:cloud-job", content: "Cloud reply" },
    ]);
    const reply = screen.getByText("Cloud reply").closest(".message-row");
    expect(reply?.querySelector(".message-author")).toHaveTextContent(/^manager$/);
    expect(screen.queryByText("Preparing a reply")).not.toBeInTheDocument();
  });

  it.each([true, false])("keeps the pending reply visible and stops the right turn (direct: %s)", async (isDirect) => {
    const participant = {
      id: "u-manager",
      name: "manager",
      participantID: "pt-manager",
      roomID: "room-1",
      requestID: "request-pending",
      leaseID: "lease-pending",
      canStop: true,
    };
    const onStopWorkingTurn = vi.fn();
    const { container } = renderThreadPane({ isDirect, workingParticipants: [participant], onStopWorkingTurn });
    const pending = screen.getByText("Preparing a reply").closest(isDirect ? ".message-row" : "[data-work-lease-id]");
    expect(pending).not.toBeNull();
    if (isDirect) expect(pending?.querySelector(".avatar")).toBeInTheDocument();
    else expect(pending?.closest("[aria-label='collaborationActivity']")).not.toBeNull();
    expect(container.querySelector(".composer > .composer-working")).not.toBeInTheDocument();
    const stopButton = screen.getByRole("button", { name: "conversationWorkingStopAria" });
    expect(stopButton.closest(isDirect ? ".composer-box" : "[data-work-lease-id]")).not.toBeNull();
    await userEvent.click(stopButton);
    expect(onStopWorkingTurn).toHaveBeenCalledWith(expect.objectContaining(participant));
  });

  it.each(["pending", "progress"])("switches from Stop to Send while drafting during a %s turn", async (stage) => {
    const user = userEvent.setup();
    const participant = {
      id: "u-manager",
      name: "manager",
      participantID: "pt-manager",
      roomID: "room-1",
      requestID: "request-follow-up",
      leaseID: "lease-follow-up",
      canStop: true,
    };
    const onStopWorkingTurn = vi.fn();
    const { container } = renderThreadPane({
      workingParticipants: [participant],
      onStopWorkingTurn,
      messages:
        stage === "progress"
          ? [
              {
                id: "progress-follow-up",
                sender_id: "u-manager",
                content: "\u200b",
                metadata: {
                  csgclaw: {
                    request_id: participant.requestID,
                    turn_progress: {
                      id: "turn-follow-up",
                      revision: 1,
                      status: "running",
                      started_at: "2026-11-11T00:00:00Z",
                      items: [],
                    },
                  },
                },
              },
            ]
          : [],
    });
    const composer = container.querySelector(".composer-box") as HTMLElement;
    const editor = within(composer).getByRole("textbox");
    expect(within(composer).getByRole("button", { name: "conversationWorkingStopAria" })).toBeEnabled();

    await user.type(editor, "Follow up");
    expect(within(composer).getByRole("button", { name: "Send" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "conversationWorkingStopAria" })).not.toBeInTheDocument();

    await user.clear(editor);
    const stop = screen.getByRole("button", { name: "conversationWorkingStopAria" });
    expect(composer).toContainElement(stop);
    await user.click(stop);
    expect(onStopWorkingTurn).toHaveBeenCalledWith(expect.objectContaining(participant));
  });

  it("shows the sampled rate in a pending reply header", () => {
    renderThreadPane({
      workingParticipants: [
        {
          id: "u-manager",
          name: "manager",
          roomID: "room-1",
          leaseID: "lease-pending",
          requestID: "request-pending",
          outputTokensPerSecond: 18,
          outputRateExpiresAt: performance.now() + 2500,
        },
      ],
    });
    expect(
      screen
        .getByLabelText("Estimated output rate: 18 tokens per second")
        .closest("[data-work-lease-id] .message-meta"),
    ).toBeInTheDocument();
  });

  it("shows the sampled thinking rate for a pending thread reply", () => {
    renderThreadPane({
      workingParticipants: [
        {
          id: "u-manager",
          name: "manager",
          roomID: "room-1",
          leaseID: "lease-thread-pending",
          requestID: "request-thread-pending",
          threadRootID: "msg-root",
          workStage: "thinking",
          outputTokensPerSecond: 18,
          outputRateExpiresAt: performance.now() + 2500,
        },
      ],
    });
    const rate = screen.getByLabelText("Estimated output rate: 18 tokens per second");
    expect(rate.closest(".composer-working")).toBeInTheDocument();
  });

  it.each(["running", "succeeded", "canceled"])(
    "replaces the pending reply with a matching %s message without duplicating controls",
    (status) => {
      const participant = {
        id: "u-manager",
        name: "manager",
        participantID: "pt-manager",
        roomID: "room-1",
        requestID: "request-pending",
        leaseID: "lease-pending",
        canStop: true,
        outputTokensPerSecond: 18,
        outputRateExpiresAt: performance.now() + 2500,
      };
      const { container } = renderThreadPane({
        workingParticipants: [participant],
        messages: [
          {
            id: "progress-message",
            sender_id: "u-manager",
            content: status === "running" ? "\u200b" : "Done",
            metadata: {
              csgclaw: {
                request_id: "request-pending",
                turn_progress: {
                  id: "turn-pending",
                  revision: 1,
                  status,
                  started_at: "2026-10-19T00:00:00Z",
                  items: [],
                },
              },
            },
          },
        ],
      });
      expect(container.querySelector("[data-work-lease-id]")).not.toBeInTheDocument();
      expect(container.querySelector(".composer > .composer-working")).not.toBeInTheDocument();
      expect(container.querySelector(`.message-row .${testWorkingTurnStyles["composer-working-stop"]}`)).toBeNull();
      const stop = screen.queryByRole("button", { name: "conversationWorkingStopAria" });
      if (status === "running") {
        expect(stop?.closest(".composer-box")).toBeInTheDocument();
        expect(
          screen.getByLabelText("Estimated output rate: 18 tokens per second").closest(".message-meta"),
        ).toBeInTheDocument();
      } else {
        expect(stop).not.toBeInTheDocument();
        expect(screen.queryByLabelText("Estimated output rate: 18 tokens per second")).not.toBeInTheDocument();
      }
    },
  );

  beforeEach(() => {
    window.localStorage.clear();
  });

  it("switches from thread A to B without restoring A again", async () => {
    const user = userEvent.setup();
    const onRestoreThread = vi.fn();
    const view = renderThreadPane({
      statefulThreads: true,
      onRestoreThread,
      messages: [
        { id: "msg-root", content: "Thread A", sender_id: "u-manager", created_at: "2026-05-25T08:13:00Z" },
        { id: "thread-b", content: "Thread B", sender_id: "u-manager", created_at: "2026-05-25T08:14:00Z" },
      ],
    });
    await waitFor(() =>
      expect(document.querySelector(`.${testConversationThreadsStyles["thread-root"]}`)).toHaveTextContent("Thread A"),
    );
    const row = screen.getByText("Thread B").closest(".message-row") as HTMLElement;
    await user.hover(row);
    await user.click(row.querySelector(".thread-hover-button") as HTMLButtonElement);
    await waitFor(() =>
      expect(document.querySelector(`.${testConversationThreadsStyles["thread-root"]}`)).toHaveTextContent("Thread B"),
    );
    expect(onRestoreThread).not.toHaveBeenCalled();
    view.unmount();
    renderThreadPane({
      statefulThreads: true,
      onRestoreThread,
      messages: [{ id: "msg-root", content: "Thread A", sender_id: "u-manager", created_at: "2026-05-25T08:13:00Z" }],
    });
    await waitFor(() =>
      expect(document.querySelector(`.${testConversationThreadsStyles["thread-root"]}`)).toHaveTextContent("Thread A"),
    );
    expect(onRestoreThread).not.toHaveBeenCalled();
  });

  it.each([
    ["scionTasks", /6 replies/],
    ["scionFiles", /Latest reply/],
  ] as const)("reactivates the same thread from %s on a message click", async (tool, button) => {
    const user = userEvent.setup();
    const root = {
      id: "msg-root",
      sender_id: "u-admin",
      content: "Review issue #1",
      thread: {
        root_id: "msg-root",
        reply_count: 6,
        latest_reply: { id: "reply", sender_id: "u-manager", content: "Approved" },
      },
    };
    const props = { isDirect: false, conversationType: "scion" as const, statefulThreads: true, messages: [root] };
    const view = renderThreadPane(props);
    const shortcut = () => screen.getByRole("button", { name: tool });
    const selectedTab = () => screen.getByRole("tab", { selected: true });
    const clickReply = () => user.click(screen.getByRole("button", { name: button }));
    expect(selectedTab()).toHaveTextContent("Thread");
    await user.click(shortcut());
    expect(screen.queryByRole("tab", { name: tool })).not.toBeInTheDocument();
    view.rerenderMessages([
      { ...root, thread: { ...root.thread, latest_reply: { ...root.thread.latest_reply, content: "Updated" } } },
    ]);
    expect(shortcut()).toHaveAttribute("aria-pressed", "true");
    await clickReply();
    expect(selectedTab()).toHaveTextContent("Thread");
    expect(screen.getByRole("complementary", { name: "Thread" })).toHaveTextContent(root.content);

    await user.click(shortcut());
    view.unmount();
    renderThreadPane({ ...props, initialThreadRootID: "" });
    expect(shortcut()).toHaveAttribute("aria-pressed", "true");
    await clickReply();
    expect(selectedTab()).toHaveTextContent("Thread");

    await user.click(screen.getByRole("button", { name: "chatSideCollapse" }));
    await clickReply();
    expect(selectedTab()).toHaveTextContent("Thread");
    expect(screen.getAllByRole("tab", { name: "Thread" })).toHaveLength(1);
  });

  it("opens activity in a tab while retaining the active thread", async () => {
    const user = userEvent.setup();
    const onCloseThread = vi.fn();

    renderThreadPane({
      agents: [{ id: "u-manager", name: "manager", role: "worker" }],
      isDirect: false,
      onCloseThread,
    });

    expect(document.querySelector(".thread-panel")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Activity records" }));

    expect(onCloseThread).not.toHaveBeenCalled();
    expect(screen.getByRole("heading", { name: "Activity" })).toBeInTheDocument();
    expect(document.querySelector(".conversation-activity-panel")).toBeInTheDocument();
    expect(document.querySelector(".thread-panel")).toBeInTheDocument();
    expect(document.querySelector(".thread-panel")?.closest("[role=tabpanel]")).toHaveAttribute("hidden");
  });

  it("shows newest activity first by default", async () => {
    const user = userEvent.setup();
    renderThreadPane({
      agents: [{ id: "u-manager", name: "manager", role: "worker" }],
      isDirect: false,
      messages: [
        { id: "older", sender_id: "u-manager", created_at: "2026-07-16T10:00:00Z", content: "older event" },
        { id: "newer", sender_id: "u-manager", created_at: "2026-07-16T10:01:00Z", content: "newer event" },
      ],
    });

    await user.click(screen.getByRole("button", { name: "Activity records" }));

    expect(screen.getByRole("radio", { name: "Newest first" })).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("radio", { name: "Newest first" })).toHaveAttribute(
      "data-csg-control",
      "segmented-control",
    );
    const rows = within(document.querySelector(".conversation-activity-panel") as HTMLElement).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("newer event");
    expect(rows[1]).toHaveTextContent("older event");
  });

  it("includes user prompts in the conversation activity timeline", async () => {
    const user = userEvent.setup();
    renderThreadPane({
      agents: [{ id: "u-manager", name: "manager", role: "worker" }],
      conversationMembers: [users[1]],
      isDirect: false,
      messages: [
        { id: "prompt", sender_id: "u-admin", created_at: "2026-07-16T10:00:00Z", content: "check Chengdu weather" },
        { id: "reply", sender_id: "u-manager", created_at: "2026-07-16T10:01:00Z", content: "checking now" },
      ],
    });

    await user.click(screen.getByRole("button", { name: "Activity records" }));

    const panel = document.querySelector(".conversation-activity-panel") as HTMLElement;
    expect(within(panel).getAllByText("message")).toHaveLength(2);
    expect(within(panel).getByText("check Chengdu weather")).toBeInTheDocument();
    expect(within(panel).getAllByText("本地用户")).toHaveLength(2);
    expect(within(panel).getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");

    await user.click(within(panel).getByRole("button", { name: "本地用户" }));

    expect(within(panel).getByText("check Chengdu weather")).toBeInTheDocument();
    expect(within(panel).queryByText("checking now")).not.toBeInTheDocument();

    await user.click(within(panel).getByRole("button", { name: "本地用户" }));

    expect(within(panel).getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");
    expect(within(panel).getByText("checking now")).toBeInTheDocument();
  });

  it("drags the participant filters horizontally without selecting a filter", async () => {
    const user = userEvent.setup();
    renderThreadPane({
      agents: [
        { id: "u-dev", name: "dev", role: "worker" },
        { id: "u-manager", name: "manager", role: "worker" },
      ],
      conversationMembers: roomUsers,
      isDirect: false,
      messages: [
        { id: "dev-message", sender_id: "u-dev", created_at: "2026-07-16T10:00:00Z", content: "dev update" },
        {
          id: "manager-message",
          sender_id: "u-manager",
          created_at: "2026-07-16T10:01:00Z",
          content: "manager update",
        },
      ],
      usersByIdOverride: new Map(roomUsers.map((roomUser) => [roomUser.id, roomUser])),
    });

    await user.click(screen.getByRole("button", { name: "Activity records" }));

    const filters = screen.getByRole("group", { name: "Filter activity by participant" });
    const allFilter = within(filters).getByRole("button", { name: "All" });
    const devFilter = within(filters).getByRole("button", { name: "dev" });
    Object.defineProperties(filters, {
      hasPointerCapture: { configurable: true, value: vi.fn(() => true) },
      releasePointerCapture: { configurable: true, value: vi.fn() },
      scrollLeft: { configurable: true, value: 120, writable: true },
      setPointerCapture: { configurable: true, value: vi.fn() },
    });

    fireEvent.pointerDown(devFilter, { button: 0, clientX: 200, pointerId: 7 });
    fireEvent.pointerMove(devFilter, { clientX: 140, pointerId: 7 });
    fireEvent.pointerUp(devFilter, { clientX: 140, pointerId: 7 });
    fireEvent.click(devFilter);

    expect(filters.scrollLeft).toBe(180);
    expect(allFilter).toHaveAttribute("aria-pressed", "true");
    expect(devFilter).toHaveAttribute("aria-pressed", "false");

    fireEvent.pointerDown(devFilter, { button: 0, clientX: 140, pointerId: 8 });
    fireEvent.pointerUp(devFilter, { clientX: 140, pointerId: 8 });
    fireEvent.click(devFilter);

    expect(devFilter).toHaveAttribute("aria-pressed", "true");
  });

  it("restores and persists the shared sidebar width", async () => {
    const bounds = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(0, 0, 1200, 900));
    window.localStorage.setItem(CHAT_SIDE_PANEL_WIDTH_STORAGE_KEY, "512");
    const user = userEvent.setup();
    renderThreadPane({
      agents: [{ id: "u-manager", name: "manager", role: "worker" }],
      isDirect: false,
    });

    await user.click(screen.getByRole("button", { name: "Activity records" }));
    const separator = screen.getByRole("separator", { name: "Resize chat sidebar" });
    expect(separator).toHaveAttribute("aria-valuenow", "512");

    separator.focus();
    await user.keyboard("{ArrowLeft}");

    expect(separator).toHaveAttribute("aria-valuenow", "536");
    await waitFor(() => {
      expect(window.localStorage.getItem(CHAT_SIDE_PANEL_WIDTH_STORAGE_KEY)).toBe("536");
    });
    bounds.mockRestore();
  });

  it("advances after an option answer and keeps it while navigating", async () => {
    const user = userEvent.setup();
    const question = {
      content: questionActivityContent("request-1", new Date(Date.now() + 120_000).toISOString()),
      created_at: "2026-05-25T08:14:00Z",
      id: "question-request-1",
      sender_id: "u-manager",
    };
    renderThreadPane({
      messages: [
        {
          content: "Hi! How can I help you today?",
          created_at: "2026-05-25T08:13:00Z",
          id: "msg-root",
          sender_id: "u-manager",
        },
        question,
      ],
    });

    expect(screen.getAllByText("Choose a color")).toHaveLength(1);
    const answerMode = within(screen.getByRole("region", { name: "questionAnswerMode" }));
    expect(answerMode.getByRole("heading", { name: "Choose a color" })).toBeInTheDocument();
    expect(screen.getByRole("timer")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "questionRequest" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("questionFreeformAnswer")).not.toBeInTheDocument();
    expect(
      within(screen.getByRole("region", { name: "questionAnswerMode" })).getByRole("button", {
        name: "questionPrevious",
      }),
    ).toBeDisabled();
    expect(
      within(screen.getByRole("region", { name: "questionAnswerMode" })).getByRole("button", { name: "questionNext" }),
    ).toBeEnabled();
    expect(screen.getByLabelText("Message")).toBeInTheDocument();

    await user.click(screen.getByRole("radio", { name: /Blue/ }));
    await waitFor(() => expect(screen.queryByRole("radiogroup", { name: "Choose a color" })).not.toBeInTheDocument());
    expect(screen.getByRole("heading", { name: "Add more detail" })).toBeInTheDocument();

    await user.click(
      within(screen.getByRole("region", { name: "questionAnswerMode" })).getByRole("button", {
        name: "questionPrevious",
      }),
    );
    const selectedOption = screen.getByRole("radio", { name: /Blue/ });
    expect(selectedOption).toHaveAttribute("aria-checked", "true");
    await user.click(selectedOption);
    expect(screen.getByRole("heading", { name: "Add more detail" })).toBeInTheDocument();
  });

  it("supports the same option navigation in thread answer mode", async () => {
    const user = userEvent.setup();
    renderThreadPane({
      replies: [
        {
          content: questionActivityContent("thread-request", new Date(Date.now() + 120_000).toISOString()),
          created_at: "2026-05-25T08:14:00Z",
          id: "question-thread-request",
          sender_id: "u-manager",
          relates_to: { rel_type: "m.thread", event_id: "msg-root" },
        },
      ],
    });

    expect(screen.queryByLabelText("questionFreeformAnswer")).not.toBeInTheDocument();
    expect(screen.getByRole("timer")).toBeInTheDocument();
    expect(
      within(screen.getByRole("region", { name: "questionAnswerMode" })).getByRole("button", { name: "questionNext" }),
    ).toBeEnabled();
    expect(screen.getByRole("textbox", { name: "Reply in thread" })).toBeInTheDocument();

    await user.click(screen.getByRole("radio", { name: /Blue/ }));
    await user.click(
      within(screen.getByRole("region", { name: "questionAnswerMode" })).getByRole("button", {
        name: "questionPrevious",
      }),
    );
    const selectedOption = screen.getByRole("radio", { name: /Blue/ });
    expect(selectedOption).toHaveAttribute("aria-checked", "true");
    await user.click(selectedOption);
    expect(screen.getByRole("heading", { name: "Add more detail" })).toBeInTheDocument();
  });

  it("reopens a discussion from a settled question without showing the question transcript", async () => {
    const user = userEvent.setup();
    const content = JSON.parse(questionActivityContent());
    content.content.question.status = "answered";
    const reply: IMMessage = {
      id: "layout-reply",
      content: "Use blue for the sidebar",
      sender_id: "u-admin",
      relates_to: { rel_type: "m.thread", event_id: "msg-root" },
    };
    const question: IMMessage = {
      id: "msg-root",
      sender_id: "u-manager",
      content: "## Questions\n\nChoose a color",
      metadata: { csgclaw: { agent_activity: content } },
      thread: { root_id: "msg-root", reply_count: 1, latest_reply: reply },
    };
    renderThreadPane({ statefulThreads: true, messages: [question], replies: [reply] });

    const threadPanel = () => screen.getByRole("complementary", { name: "Thread" });
    expect(within(threadPanel()).getByText(reply.content)).toBeInTheDocument();
    expect(screen.queryByText("Choose a color")).not.toBeInTheDocument();
    expect(within(threadPanel()).queryByText("noVisibleMessages")).not.toBeInTheDocument();
    await user.click(within(threadPanel()).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("complementary", { name: "Thread" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "1 reply" }));
    expect(within(threadPanel()).getByText(reply.content)).toBeInTheDocument();
    expect(screen.queryByText("Choose a color")).not.toBeInTheDocument();
  });

  it("hides legacy zero-reply thread summaries from the timeline", () => {
    const { container } = renderThreadPane({
      messages: [
        {
          content: "No reply yet",
          created_at: "2026-07-14T09:29:00Z",
          id: "msg-root",
          sender_id: "u-manager",
          thread: {
            reply_count: 0,
            root_id: "msg-root",
          },
        },
      ],
    });

    expect(container.querySelector(".messages .message-thread-actions")).not.toBeInTheDocument();
  });

  it.each(["worker", "agent", "manager", undefined])(
    "shows the peer name above the direct task title (role %s)",
    (role) => {
      const agent = { ...users[1], name: "测试工程师 Linda", role };
      const { container } = renderThreadPane({
        conversationTitle: "Investigate login",
        usersByIdOverride: new Map([...usersById, [agent.id, agent]]),
      });

      expect(container.querySelector(".chat-kicker")).toHaveTextContent("测试工程师 Linda");
      expect(container.querySelector(".chat-kicker strong")).not.toBeInTheDocument();
      expect(container.querySelector(".chat-title")).toHaveTextContent("Investigate login");
      expect(screen.queryByText("Direct Messages")).not.toBeInTheDocument();
    },
  );

  it("shows the collaboration space label without message counts when some messages are filtered", () => {
    const messages = [
      {
        content: "visible answer",
        created_at: "2026-05-25T08:13:00Z",
        id: "msg-visible",
        sender_id: "u-manager",
      },
      {
        content: toolActivityContent("hidden command"),
        created_at: "2026-05-25T08:14:00Z",
        id: "msg-hidden-tool",
        sender_id: "u-manager",
      },
    ];

    const { container } = renderThreadPane({
      isDirect: false,
      conversationTitle: "测试空间",
      messages,
      visibleMessages: [messages[0]],
    });

    expect(screen.queryByText("1/2")).not.toBeInTheDocument();
    expect(container.querySelector(".chat-kicker")).toHaveTextContent("iaRoomsTab");
    expect(container.querySelector(".chat-title")).toHaveTextContent("测试空间");
  });

  it("shows the complete room title on hover and keyboard focus", async () => {
    const user = userEvent.setup();
    const title = "Anonymous Session: e932c5cd-1865-4f0e-bca7-784377fcc3af | Agent: dev (agent-u26ehm)";
    renderThreadPane({ conversationTitle: title, isDirect: false });

    const titleElement = screen.getByText(title, { selector: ".chat-title" });
    expect(titleElement).toHaveAttribute("tabindex", "0");

    await user.hover(titleElement);
    expect(await screen.findByRole("tooltip")).toHaveTextContent(title);

    await user.unhover(titleElement);
    titleElement.focus();
    expect(await screen.findByRole("tooltip")).toHaveTextContent(title);
  });

  it("opens human message profile previews only on click", async () => {
    const user = userEvent.setup();
    const onOpenAgentDetail = vi.fn();
    const onPreviewUser = vi.fn();

    renderThreadPane({
      onOpenAgentDetail,
      onPreviewUser,
    });

    const avatar = screen.getAllByRole("button", { name: "profilePreview manager" })[0] as HTMLElement;
    await user.hover(avatar);
    expect(onPreviewUser).not.toHaveBeenCalled();

    await user.click(avatar);
    expect(onPreviewUser).toHaveBeenCalledWith(expect.objectContaining({ id: "u-manager" }), avatar);
    expect(onOpenAgentDetail).not.toHaveBeenCalled();
  });

  it("opens the profile drawer when clicking an agent avatar", async () => {
    const user = userEvent.setup();
    const onOpenAgentDetail = vi.fn();
    const onPreviewUser = vi.fn();

    renderThreadPane({
      agents: [{ id: "u-manager", name: "manager", role: "worker" }],
      onOpenAgentDetail,
      onPreviewUser,
    });

    const avatar = screen.getAllByRole("button", { name: "agentDetailPanel manager" })[0] as HTMLElement;
    await user.hover(avatar);
    expect(onPreviewUser).not.toHaveBeenCalled();

    onPreviewUser.mockClear();
    await user.click(avatar);
    expect(onOpenAgentDetail).toHaveBeenCalledWith(expect.objectContaining({ id: "u-manager" }), avatar);
    expect(onPreviewUser).not.toHaveBeenCalled();
  });

  it("opens the profile drawer when the message sender id is a channel identity alias", async () => {
    const user = userEvent.setup();
    const weatherUser: IMUser = {
      avatar: "O",
      id: "user-codex-weather",
      name: "codex-weather",
      role: "worker",
    };
    const userAliases = new Map<string, IMUser>([
      ...usersById,
      [weatherUser.id, weatherUser],
      ["codex-weather", weatherUser],
    ]);
    const onOpenAgentDetail = vi.fn();
    const onPreviewUser = vi.fn();

    renderThreadPane({
      agents: [{ id: "codex-weather", name: "Codex weather", role: "worker" }],
      conversationMembers: [users[0], weatherUser],
      messages: [
        {
          content: "Weather report",
          created_at: "2026-05-25T08:13:00Z",
          id: "msg-weather",
          sender_id: "codex-weather",
        },
      ],
      onOpenAgentDetail,
      onPreviewUser,
      usersByIdOverride: userAliases,
    });

    const avatar = screen.getByRole("button", { name: "agentDetailPanel codex-weather" });
    await user.click(avatar);

    expect(onOpenAgentDetail).toHaveBeenCalledWith(expect.objectContaining({ id: "codex-weather" }), avatar);
    expect(onPreviewUser).not.toHaveBeenCalled();
  });

  it("renders agent details as a modal drawer with keyboard dismissal", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const onOpenDM = vi.fn();
    const { container } = renderThreadPane({
      agentDetailPanelProps: {
        item: {
          id: "u-manager",
          name: "manager",
          role: "worker",
        },
        t,
        onClose,
        onDelete: vi.fn(),
        onInvite: vi.fn(),
        onOpenDM,
        onRecreate: vi.fn(),
        onStart: vi.fn(),
        onStop: vi.fn(),
      },
    });

    const dialog = screen.getByRole("dialog", { name: "agentDetailPanel" });
    const closeButton = within(dialog).getByRole("button", { name: /close/i });
    const backdrop = document.querySelector(".agent-detail-drawer-backdrop");

    expect(dialog).toHaveAttribute("aria-modal", "true");
    expect(container).not.toContainElement(dialog);
    expect(backdrop).toBeInTheDocument();
    expect(dialog.querySelector(".agent-detail-side-panel-bar")?.firstElementChild).toBe(closeButton);
    await waitFor(() => expect(closeButton).toHaveFocus());

    await user.hover(closeButton);
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(screen.queryByRole("tooltip", { name: "Close" })).not.toBeInTheDocument();
    expect(closeButton).toHaveAttribute("aria-label", "Close");

    await user.click(closeButton);
    expect(onClose).toHaveBeenCalledTimes(1);

    onClose.mockClear();
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);

    onClose.mockClear();
    await user.click(within(dialog).getByRole("button", { name: "openDM" }));
    expect(onClose).toHaveBeenCalledWith(false, { skipUnsavedCheck: true });
    expect(onOpenDM).toHaveBeenCalledWith(expect.objectContaining({ id: "u-manager" }));
  });

  it.each([true, false])(
    "guards new-task navigation from the agent drawer when closing is allowed: %s",
    async (allowed) => {
      const onNewTask = vi.fn();
      const onOpenDM = vi.fn();
      const onClose = vi.fn(() => allowed);
      const item = { id: "agent-dev", name: "Developer", role: "worker" };
      renderThreadPane({
        agentDetailPanelProps: {
          item,
          t,
          onClose,
          onNewTask,
          onOpenDM,
          onDelete: vi.fn(),
          onInvite: vi.fn(),
          onRecreate: vi.fn(),
          onStart: vi.fn(),
          onStop: vi.fn(),
        },
      });
      const dialog = screen.getByRole("dialog", { name: "agentDetailPanel" });
      expect(within(dialog).queryByRole("button", { name: "openDM" })).not.toBeInTheDocument();
      await userEvent.setup().click(within(dialog).getByRole("button", { name: "agentStartTask" }));
      expect(onClose).toHaveBeenCalledWith(false, { skipUnsavedCheck: true });
      expect(onNewTask).toHaveBeenCalledTimes(allowed ? 1 : 0);
      if (allowed) expect(onNewTask).toHaveBeenCalledWith(item);
      expect(onOpenDM).not.toHaveBeenCalled();
    },
  );
  it("keeps avatar editing interactive inside the agent detail drawer", async () => {
    const user = userEvent.setup();
    const onDraftChange = vi.fn();
    const item = {
      id: "u-manager",
      name: "manager",
      role: "worker",
      avatar: "avatar/3D-1.png",
    };
    const draft = agentToDraft(item);

    renderThreadPane({
      agentDetailPanelProps: {
        item,
        draft,
        savedDraft: draft,
        t,
        onClose: vi.fn(),
        onDelete: vi.fn(),
        onDraftChange,
        onInvite: vi.fn(),
        onOpenDM: vi.fn(),
        onRecreate: vi.fn(),
        onSave: vi.fn(),
        onStart: vi.fn(),
        onStop: vi.fn(),
      },
    });

    const drawer = screen.getByRole("dialog", { name: "agentDetailPanel" });
    await user.click(within(drawer).getByRole("button", { name: /editAvatar/ }));

    const avatarEditor = screen.getByRole("dialog", { name: "editAvatar" });
    expect(drawer).not.toContainElement(avatarEditor);
    await user.click(within(avatarEditor).getByRole("radio", { name: "agentAvatarStyle3D 2" }));
    await user.click(within(avatarEditor).getByRole("button", { name: "avatarApply" }));

    expect(onDraftChange).toHaveBeenCalledWith(expect.objectContaining({ avatar: "avatar/3D-2.png" }));
    expect(screen.getByRole("dialog", { name: "agentDetailPanel" })).toBeInTheDocument();
  });

  it("keeps agent details open when unsaved changes block direct-message navigation", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn(async () => false);
    const onOpenDM = vi.fn();
    renderThreadPane({
      agentDetailPanelProps: {
        item: {
          id: "u-manager",
          name: "manager",
          role: "worker",
        },
        t,
        onClose,
        onDelete: vi.fn(),
        onInvite: vi.fn(),
        onOpenDM,
        onRecreate: vi.fn(),
        onStart: vi.fn(),
        onStop: vi.fn(),
      },
    });

    await user.click(
      within(screen.getByRole("dialog", { name: "agentDetailPanel" })).getByRole("button", { name: "openDM" }),
    );

    expect(onClose).toHaveBeenCalledWith(false, { skipUnsavedCheck: true });
    expect(onOpenDM).not.toHaveBeenCalled();
  });

  it("does not queue an attachment preview when agent-detail closing is blocked", async () => {
    const onClose = vi.fn(async () => false);
    const panelState: { close?: () => void } = {};
    renderThreadPane({
      agentDetailPanelProps: {
        item: { id: "u-manager", name: "manager", role: "worker" },
        t,
        onClose,
        onDelete: vi.fn(),
        onInvite: vi.fn(),
        onOpenDM: vi.fn(),
        onRecreate: vi.fn(),
        onStart: vi.fn(),
        onStop: vi.fn(),
      },
      agentDetailPanelStateRef: panelState,
      messages: [
        {
          attachments: [
            {
              created_at: "2026-09-01T00:00:00Z",
              download_url: "/api/v1/attachments/report?token=test",
              id: "report",
              kind: "file",
              media_type: "text/plain",
              name: "report.txt",
              sha256: "sha",
              size_bytes: 12,
            },
          ],
          content: "Generated file",
          created_at: "2026-09-01T00:00:00Z",
          id: "message-with-file",
          sender_id: "u-manager",
        },
      ],
    });

    const attachmentButton = document.querySelector<HTMLButtonElement>(
      `.${testConversationAttachmentsStyles["message-file-attachment"]}`,
    );
    expect(attachmentButton).not.toBeNull();
    await act(async () => fireEvent.click(attachmentButton!));
    expect(onClose).toHaveBeenCalledWith(false);
    act(() => panelState.close?.());
    expect(screen.queryByLabelText("attachmentPreview")).not.toBeInTheDocument();
  });

  it("keeps the clicked attachment near the viewport after opening its preview", async () => {
    const onPreserveMessageAnchor = vi.fn();
    renderThreadPane({
      onPreserveMessageAnchor,
      messages: [
        {
          attachments: [
            {
              created_at: "2026-09-02T00:00:00Z",
              download_url: "/api/v1/attachments/nearby?token=test",
              id: "nearby",
              kind: "file",
              media_type: "text/plain",
              name: "nearby.txt",
              sha256: "sha",
              size_bytes: 12,
            },
          ],
          content: "Nearby file",
          created_at: "2026-09-02T00:00:00Z",
          id: "message-nearby-file",
          sender_id: "u-manager",
        },
      ],
    });

    const attachmentButton = document.querySelector<HTMLButtonElement>(
      `.${testConversationAttachmentsStyles["message-file-attachment"]}`,
    );
    expect(attachmentButton).not.toBeNull();
    fireEvent.click(attachmentButton!);

    expect(onPreserveMessageAnchor).toHaveBeenCalledWith(attachmentButton);
  });

  it("keeps nested agent skill dialogs inside the active drawer layer", async () => {
    const user = userEvent.setup();
    const item = {
      id: "u-manager",
      name: "manager",
      role: "worker",
    };
    const draft = agentToDraft(item);
    renderThreadPane({
      agentDetailPanelProps: {
        draft,
        item,
        savedDraft: draft,
        skills: [{ name: "alpha", description: "Alpha skill" }],
        t,
        workspaceSupported: true,
        onClose: vi.fn(),
        onDelete: vi.fn(),
        onDeleteSkill: vi.fn(),
        onInvite: vi.fn(),
        onOpenDM: vi.fn(),
        onRecreate: vi.fn(),
        onStart: vi.fn(),
        onStop: vi.fn(),
      },
    });

    const drawer = screen.getByRole("dialog", { name: "agentDetailPanel" });
    await user.click(within(drawer).getByRole("button", { name: /agentProfileSkillsTab/ }));
    await user.click(within(drawer).getByRole("button", { name: /alpha.*Alpha skill/ }));
    await user.click(within(drawer).getByRole("button", { name: "profileRemoveResource" }));

    const confirmation = screen.getByRole("dialog", { name: "agentDeleteSkill" });
    expect(drawer).toContainElement(confirmation);
  });

  it("keeps the caret after a slash query typed before existing composer text", async () => {
    const user = userEvent.setup();
    const conversation: IMConversation = {
      id: "dm-1",
      is_direct: true,
      members: users.map((item) => item.id),
      messages: [],
      title: "manager",
    };

    function Harness() {
      const [showChannelTools, setShowChannelTools] = useState(false);
      const [showMemberList, setShowMemberList] = useState(false);
      const [draftSegments, setDraftSegments] = useState<ComposerSegment[]>([
        { type: "text", text: " existing prompt" },
      ]);
      const editorRef = useRef<HTMLDivElement | null>(null);

      return (
        <ConversationPane
          activeThreadView={null}
          authBusyProvider=""
          authStatuses={{}}
          channelToolsRef={createRef<HTMLDivElement>()}
          composerError=""
          conversation={conversation}
          conversationMembers={users}
          currentUserID="u-admin"
          draftSegments={draftSegments}
          draftText={segmentsToPlainText(draftSegments)}
          editorRef={editorRef}
          inviteActionLabel="Invite"
          locale="zh"
          logAgent={{ id: "u-manager", name: "manager" }}
          managerProfile={null}
          composerDisabledReason=""
          memberMenuRef={createRef<HTMLDivElement>()}
          mentionCandidates={[]}
          mentionIndex={0}
          mentionableUsersByName={new Map()}
          messageActionBusy=""
          messageActionFeedback={{}}
          messageListRef={createRef<HTMLElement>()}
          memberActionBusyID=""
          memberActionError=""
          onApplyMention={() => {}}
          onApplySlashCandidate={() => {}}
          onClearRoomMessages={() => {}}
          onClearMemberActionError={() => {}}
          onCloseThread={() => {}}
          onComposerCompositionEnd={() => {}}
          onComposerCompositionStart={() => {}}
          onComposerKeyDown={() => {}}
          onDeleteRoom={() => {}}
          onInviteAction={() => {}}
          onMessageAction={() => {}}
          onOpenThread={() => {}}
          onRemoveMember={() => {}}
          onProviderLogin={() => {}}
          onPreviewUser={() => {}}
          onSendMessage={() => {}}
          onSendThreadReply={() => {}}
          onSyncComposer={() => {
            const editor = editorRef.current;
            if (!editor) {
              return;
            }
            setDraftSegments(parseComposerSegments(editor) as ComposerSegment[]);
          }}
          onToggleChannelTools={setShowChannelTools}
          onToggleMemberList={setShowMemberList}
          onToggleToolCalls={() => {}}
          selectedMessageCount={0}
          showChannelTools={showChannelTools}
          showMemberList={showMemberList}
          showToolCalls={false}
          slashCandidates={[]}
          slashIndex={0}
          slashPickerLoading={false}
          slashPickerOpen={false}
          t={t}
          theme="light"
          threadDraftSegments={[]}
          threadError=""
          threadLoading={false}
          onThreadDraftChange={() => {}}
          usersById={usersById}
          visibleMessages={[]}
        />
      );
    }

    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    const editor = screen.getByLabelText("Message");
    const existingText = editor.firstChild;
    expect(existingText?.nodeType).toBe(Node.TEXT_NODE);
    (editor as HTMLElement).focus();
    const range = document.createRange();
    range.setStart(existingText || editor, 0);
    range.collapse(true);
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);
    await user.keyboard("/abc");

    expect(editor).toHaveTextContent("/abc existing prompt");
    expect(getCollapsedSelectionTextOffset(editor)).toBe(4);
  });

  it("opens conversation activity from the working indicator", async () => {
    const user = userEvent.setup();
    const conversation: IMConversation = {
      id: "dm-1",
      is_direct: true,
      members: users.map((item) => item.id),
      messages: [],
      title: "manager",
    };

    function Harness() {
      const [showChannelTools, setShowChannelTools] = useState(false);
      const [showMemberList, setShowMemberList] = useState(false);

      return (
        <ConversationPane
          activeThreadView={null}
          authBusyProvider=""
          authStatuses={{}}
          channelToolsRef={createRef<HTMLDivElement>()}
          composerError=""
          conversation={conversation}
          conversationMembers={users}
          currentUserID="u-admin"
          draftSegments={[]}
          draftText=""
          editorRef={createRef<HTMLDivElement>()}
          inviteActionLabel="Invite"
          locale="en"
          logAgent={{ id: "u-manager", name: "manager" }}
          managerProfile={null}
          composerDisabledReason=""
          memberMenuRef={createRef<HTMLDivElement>()}
          mentionCandidates={[]}
          mentionIndex={0}
          mentionableUsersByName={new Map()}
          messageActionBusy=""
          messageActionFeedback={{}}
          messageListRef={createRef<HTMLElement>()}
          onApplyMention={() => {}}
          onClearRoomMessages={() => {}}
          onClearMemberActionError={() => {}}
          onCloseThread={() => {}}
          onComposerCompositionEnd={() => {}}
          onComposerCompositionStart={() => {}}
          onComposerKeyDown={() => {}}
          onDeleteRoom={() => {}}
          onInviteAction={() => {}}
          onMessageAction={() => {}}
          onOpenThread={() => {}}
          onProviderLogin={() => {}}
          onPreviewUser={() => {}}
          onSendMessage={() => {}}
          onSendThreadReply={() => {}}
          onSyncComposer={() => {}}
          onThreadDraftChange={() => {}}
          onToggleChannelTools={setShowChannelTools}
          onToggleMemberList={setShowMemberList}
          onToggleToolCalls={() => {}}
          selectedMessageCount={0}
          showChannelTools={showChannelTools}
          showMemberList={showMemberList}
          showToolCalls={false}
          t={t}
          theme="light"
          threadDraftSegments={[]}
          threadError=""
          threadLoading={false}
          usersById={usersById}
          visibleMessages={[]}
          workingParticipants={[
            { id: "u-atlas", name: "Atlas" },
            { id: "u-bram", name: "Bram" },
          ]}
        />
      );
    }

    const view = render(<Harness />, { wrapper: createQueryWrapper().wrapper });

    const pendingRows = screen.getAllByRole("status").map((status) => status.closest(".message-row"));
    expect(pendingRows[0]).toHaveTextContent("AtlasPreparing a reply");
    expect(pendingRows[1]).toHaveTextContent("BramPreparing a reply");
    expect(screen.queryByRole("button", { name: "View activity" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "View Atlas's activity: Preparing a reply" }));

    expect(screen.getByRole("heading", { name: "Activity" })).toBeInTheDocument();
    expect(document.querySelector(".conversation-activity-panel")).toBeInTheDocument();

    view.unmount();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    expect(screen.queryByRole("button", { name: "View activity" })).not.toBeInTheDocument();
  });

  it("shows one date divider per day without times", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-06-03T12:00:00+08:00"));

    try {
      const { container } = renderThreadPane({
        messages: [
          {
            content: "Morning",
            created_at: "2026-05-11T10:25:00+08:00",
            id: "msg-morning",
            sender_id: "u-manager",
          },
          {
            content: "Afternoon",
            created_at: "2026-05-11T16:45:00+08:00",
            id: "msg-afternoon",
            sender_id: "u-manager",
          },
          {
            content: "Next day",
            created_at: "2026-05-12T09:15:00+08:00",
            id: "msg-next-day",
            sender_id: "u-manager",
          },
        ],
      });

      expect(
        [...container.querySelectorAll(`.${testConversationMessageListStyles["message-time-divider-label"]}`)].map(
          (item) => ({
            tooltip: item.getAttribute("data-tooltip"),
            text: item.textContent,
            title: item.getAttribute("title"),
          }),
        ),
      ).toEqual([
        { text: "5月11日", title: null, tooltip: "2026-05-11 10:25:00" },
        { text: "5月12日", title: null, tooltip: "2026-05-12 09:15:00" },
      ]);
      expect(
        container.querySelector(`.message-row .${testConversationMessageListStyles["message-timestamp"]}`),
      ).toHaveAttribute("data-tooltip", "2026-05-11 10:25:00");
      expect(
        [...container.querySelectorAll(`.message-row .${testConversationMessageListStyles["message-timestamp"]}`)].map(
          (item) => item.textContent,
        ),
      ).toEqual(["10:25", "16:45", "09:15"]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("offers mention choices inside the thread composer", async () => {
    const user = userEvent.setup();
    renderThreadPane();

    const threadComposer = within(screen.getByRole("complementary", { name: "Thread" })).getByRole("textbox", {
      name: "Reply in thread",
    });
    await user.type(threadComposer, "@");

    expect(screen.getByText("@manager")).toBeInTheDocument();
    expect(screen.getByRole("listbox").parentElement).toContainElement(threadComposer);
    await user.keyboard("manager more");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("renders main composer mention choices as clickable options", async () => {
    const user = userEvent.setup();
    const onApplyMention = vi.fn();
    renderThreadPane({
      mentionCandidates: roomUsers,
      mentionIndex: 1,
      onApplyMention,
    });

    const options = screen.getAllByRole("option");
    expect(options).toHaveLength(roomUsers.length);
    expect(options[1]).toHaveClass(testMentionPickerStyles["mention-option"], "active");
    expect(options[1]).toHaveAttribute("aria-selected", "true");

    await user.click(options[2]);
    expect(onApplyMention).toHaveBeenCalledWith(roomUsers[2]);
  });

  it("keeps keyboard selection while navigating thread mention choices", async () => {
    const user = userEvent.setup();
    renderThreadPane();

    const threadComposer = within(screen.getByRole("complementary", { name: "Thread" })).getByRole("textbox", {
      name: "Reply in thread",
    });
    await user.type(threadComposer, "@");
    await user.keyboard("{ArrowDown}");

    expect(screen.getByText("@manager").closest("button")).toHaveClass("active");
  });

  it("scrolls the active thread mention option into view while navigating", async () => {
    const user = userEvent.setup();
    const scrollIntoView = vi.fn();
    const originalScrollIntoView = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = scrollIntoView;

    try {
      renderThreadPane({ conversationMembers: roomUsers });

      const threadComposer = within(screen.getByRole("complementary", { name: "Thread" })).getByRole("textbox", {
        name: "Reply in thread",
      });
      await user.type(threadComposer, "@");
      await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}{ArrowDown}{ArrowDown}");

      expect(screen.getByText("@sales").closest("button")).toHaveClass("active");
      expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    } finally {
      HTMLElement.prototype.scrollIntoView = originalScrollIntoView;
    }
  });

  it("opens profile preview from thread message avatars", async () => {
    const user = userEvent.setup();
    const onPreviewUser = vi.fn();
    renderThreadPane({ conversationMembers: users, onPreviewUser });

    const threadPanel = screen.getByRole("complementary", { name: "Thread" });
    await user.click(within(threadPanel).getByRole("button", { name: "profilePreview manager" }));

    expect(onPreviewUser).toHaveBeenCalledWith(users[1], expect.any(HTMLElement));
  });

  it("hides tool-call replies in the thread panel when tool calls are off", () => {
    renderThreadPane({
      replies: [
        {
          content: toolActivityContent("hidden shell output"),
          created_at: "2026-05-25T08:14:00Z",
          id: "msg-tool",
          sender_id: "u-manager",
        },
        {
          content: "Visible answer",
          created_at: "2026-05-25T08:15:00Z",
          id: "msg-answer",
          sender_id: "u-manager",
        },
      ],
      showToolCalls: false,
    });

    const threadPanel = screen.getByRole("complementary", { name: "Thread" });
    expect(within(threadPanel).queryByText("hidden shell output")).not.toBeInTheDocument();
    expect(within(threadPanel).getByText("Visible answer")).toBeInTheDocument();
    expect(threadPanel.querySelector(".thread-section-title")).toBeNull();
  });

  it("folds the details of enabled tool-call replies in direct threads", async () => {
    renderThreadPane({
      isDirect: true,
      showToolCalls: true,
      replies: [{ id: "tool-reply", sender_id: "u-manager", content: toolActivityContent("visible shell output") }],
    });

    const threadPanel = screen.getByRole("complementary", { name: "Thread" });
    expect(within(threadPanel).queryByText("visible shell output")).not.toBeInTheDocument();
    await userEvent.click(within(threadPanel).getByRole("button", { name: "progressToolDetails" }));
    expect(within(threadPanel).getByText("visible shell output")).toBeVisible();
    expect(screen.queryByRole("button", { name: "channelTools" })).not.toBeInTheDocument();
  });

  it("成员管理与工具侧栏互相切换并保留已经打开的话题", async () => {
    const bounds = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(0, 0, 1200, 900));
    try {
      const user = userEvent.setup();
      const onCloseThread = vi.fn();
      renderThreadPane({ isDirect: false, onCloseThread });
      await user.click(screen.getByRole("button", { name: "Activity records" }));
      expect(screen.getByRole("tab", { name: "Activity records" })).toHaveAttribute("aria-selected", "true");

      await user.click(screen.getByRole("button", { name: "Invite" }));
      expect(screen.getByRole("complementary", { name: "memberManagementTitle" })).toBeInTheDocument();
      expect(screen.queryByRole("complementary", { name: "chatSidePanel" })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Invite" })).toHaveAttribute("aria-pressed", "true");
      expect(screen.getByRole("button", { name: "Activity records" })).toHaveAttribute("aria-pressed", "false");

      await user.click(screen.getByRole("button", { name: "Activity records" }));
      expect(screen.queryByRole("complementary", { name: "memberManagementTitle" })).not.toBeInTheDocument();
      expect(screen.getByRole("tab", { name: "Activity records" })).toHaveAttribute("aria-selected", "true");
      await user.click(screen.getByRole("tab", { name: "Thread" }));
      expect(screen.getByRole("complementary", { name: "Thread" })).toHaveTextContent("Hi! How can I help you today?");
      expect(onCloseThread).not.toHaveBeenCalled();
    } finally {
      bounds.mockRestore();
    }
  });

  it("切换成员侧栏时保留浏览器地址草稿并恢复工具按钮状态", async () => {
    const bounds = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(0, 0, 1200, 900));
    try {
      const user = userEvent.setup();
      renderThreadPane({ isDirect: false });
      const browserButton = screen.getByRole("button", { name: "chatBrowser" });
      await user.click(browserButton);
      const address = screen.getByRole("textbox", { name: "chatBrowserAddress" });
      await user.type(address, "https://example.com/release");
      const memberButton = screen.getByRole("button", { name: "Invite" });
      await user.click(memberButton);
      expect(screen.queryByRole("textbox", { name: "chatBrowserAddress" })).not.toBeInTheDocument();
      expect(browserButton).toHaveAttribute("aria-pressed", "false");
      await user.click(memberButton);
      expect(screen.getByRole("textbox", { name: "chatBrowserAddress" })).toHaveValue("https://example.com/release");
      expect(browserButton).toHaveAttribute("aria-pressed", "true");
      expect(memberButton).toHaveAttribute("aria-pressed", "false");
    } finally {
      bounds.mockRestore();
    }
  });

  it("keeps a running thread stoppable while its panel is suspended for member management", async () => {
    const bounds = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(0, 0, 1200, 900));
    try {
      const user = userEvent.setup();
      const participant = {
        id: "u-manager",
        name: "manager",
        participantID: "pt-manager",
        roomID: "room-1",
        requestID: "request-thread",
        leaseID: "lease-thread",
        threadRootID: "msg-root",
        canStop: true,
      };
      const onStopWorkingTurn = vi.fn();
      renderThreadPane({
        isDirect: false,
        workingParticipants: [participant],
        onStopWorkingTurn,
        replies: [
          {
            id: "thread-progress",
            sender_id: "u-manager",
            content: "\u200b",
            relates_to: { rel_type: "m.thread", event_id: "msg-root" },
            metadata: {
              csgclaw: {
                request_id: "request-thread",
                turn_progress: {
                  id: "turn-thread",
                  revision: 1,
                  status: "running",
                  started_at: "2026-10-19T00:00:00Z",
                  items: [],
                },
              },
            },
          },
        ],
      });
      await user.click(screen.getByRole("button", { name: "Invite" }));
      expect(screen.queryByRole("complementary", { name: "Thread" })).not.toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "conversationWorkingStopAria" }));
      expect(onStopWorkingTurn).toHaveBeenCalledWith(expect.objectContaining(participant));
    } finally {
      bounds.mockRestore();
    }
  });

  it("成员侧栏打开时通过消息的话题入口切换到所选话题", async () => {
    const bounds = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(0, 0, 1200, 900));
    try {
      const user = userEvent.setup();
      renderThreadPane({
        isDirect: false,
        statefulThreads: true,
        messages: [
          { id: "msg-root", content: "Thread A", sender_id: "u-manager" },
          { id: "thread-b", content: "Thread B", sender_id: "u-manager" },
        ],
      });
      await user.click(screen.getByRole("button", { name: "Invite" }));
      const row = screen.getByText("Thread B").closest(".message-row") as HTMLElement;
      await user.hover(row);
      await user.click(row.querySelector(".thread-hover-button") as HTMLButtonElement);
      expect(screen.queryByRole("complementary", { name: "memberManagementTitle" })).not.toBeInTheDocument();
      expect(screen.getByRole("complementary", { name: "Thread" })).toHaveTextContent("Thread B");
    } finally {
      bounds.mockRestore();
    }
  });

  it("直接会话隐藏通道工具与成员管理入口", () => {
    const onClearRoomMessages = vi.fn();
    renderThreadPane({ isDirect: true, onClearRoomMessages });
    expect(screen.queryByRole("button", { name: "Invite" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "membersTitle" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "channelTools" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "deleteRoom" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "clearRoomMessages" })).not.toBeInTheDocument();
    expect(onClearRoomMessages).not.toHaveBeenCalled();
  });

  it("hides direct conversation tools and preserves room member management alongside side-panel actions", () => {
    const direct = renderThreadPane({ isDirect: true });
    expect(screen.getByRole("button", { name: "Activity records" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "chatFiles" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "chatBrowser" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Invite" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "channelTools" })).not.toBeInTheDocument();
    direct.unmount();

    renderThreadPane({ isDirect: false });
    expect(screen.getByRole("button", { name: "Invite" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Activity records" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "chatFiles" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "chatBrowser" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "channelTools" })).not.toBeInTheDocument();
  });
});
