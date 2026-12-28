import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import { createRef } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { AgentActivityMsgTypes, CSGCLAW_AGENT_ACTIVITY_TYPE } from "@/shared/constants/messages";
import { createTranslator } from "@/shared/i18n";
import * as memoryAPI from "@/api/agents";
import * as activitiesAPI from "@/api/agentActivities";
import { ConversationMessageList, type ConversationMessageListProps } from "./ConversationMessageList";

function messageListProps(): ConversationMessageListProps {
  const messages = Array.from({ length: 100 }, (_, index) => ({
    id: `message-${index}`,
    sender_id: "manager",
    content: `Reply ${index}`,
    created_at: "2026-10-12T08:00:00Z",
  }));
  return {
    conversation: { id: "room", members: ["manager"], messages, is_direct: true },
    visibleMessages: messages,
    usersById: new Map([["manager", { id: "manager", name: "Manager" }]]),
    locale: "en",
    theme: "light",
    t: (key) => key,
    messageActionBusy: "",
    messageActionFeedback: {},
    messageListRef: createRef<HTMLElement>(),
    onMessageAction: vi.fn(),
    onOpenThread: vi.fn(),
    onPreviewUser: vi.fn(),
  };
}

it("labels Relay messages with the remote account or computer while keeping local author names", async () => {
  const props = messageListProps();
  const local = { ...props.visibleMessages[0], id: "local", content: "Local" };
  const remote = {
    ...local,
    id: "remote",
    content: "Remote",
    metadata: { relay_origin: true, relay_device: "Work PC" },
  };
  const unknown = { ...remote, id: "unknown", metadata: { relay_origin: true } };
  const account = {
    ...remote,
    id: "account",
    metadata: {
      relay_origin: true,
      relay_account: "user-uuid",
      relay_account_name: "alice",
      relay_device: "Home PC",
    },
  };
  const messages = [local, remote, unknown, account];
  const client = new QueryClient();
  const key = workspaceQueryKeys.authStatus();
  client.setQueryData(key, { authenticated: true, user_uuid: "user-uuid" });
  render(
    <QueryClientProvider client={client}>
      <ConversationMessageList
        {...props}
        conversation={{ ...props.conversation, messages }}
        visibleMessages={messages}
        currentUserID="manager"
        t={createTranslator("zh")}
      />
    </QueryClientProvider>,
  );
  expect(screen.getByText("来自 Work PC")).toBeVisible();
  expect(screen.getByText("远端设备")).toBeVisible();
  expect(screen.getByText("alice")).toBeVisible();
  expect(screen.getByText("Manager")).toBeVisible();
  const avatar = screen.getByRole("button", { name: "详情预览 alice" });
  expect(avatar).toHaveTextContent("A");
  expect(screen.getByText("Home PC")).toBeVisible();
  await userEvent.click(avatar);
  const card = await screen.findByRole("dialog", { name: "详情预览 alice" });
  expect(card).toHaveTextContent("user-uuid");
  expect(card).toHaveTextContent("来自 Home PC");
  client.setQueryData(key, { authenticated: false, user_uuid: "user-uuid" });
  await waitFor(() => expect(document.body).not.toHaveTextContent("Home PC"));
  client.setQueryData(key, { authenticated: true, user_uuid: "user-uuid" });
  await waitFor(() => expect(card).toHaveTextContent("来自 Home PC"));
  client.setQueryData(key, { authenticated: true, user_uuid: "other" });
  await waitFor(() => expect(document.body).not.toHaveTextContent("Home PC"));
  expect(card).toHaveTextContent("alice");
  expect(props.onPreviewUser).not.toHaveBeenCalled();
});

it.each(["on_demand", "autonomous"] as const)("formats and copies only agent replies in %s rooms", async (type) => {
  const props = messageListProps();
  const content = "① A-Developer：task-5  \n工作区现状：**完成**\n\n";
  const messages = [
    { id: "reply", sender_id: "manager", content },
    { id: "own", sender_id: "me", content },
    { id: "other", sender_id: "visitor", content },
  ];
  props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
  props.usersById.set("me", { id: "me", name: "Me" });
  props.usersById.set("visitor", { id: "visitor", name: "Visitor" });
  props.currentUserID = "me";
  props.visibleMessages = messages;
  const conversation = { ...props.conversation, messages, type, is_direct: false };
  const user = userEvent.setup();
  const { container, rerender } = render(<ConversationMessageList {...props} conversation={conversation} />);
  expect(container.querySelectorAll("[data-agent-report]")).toHaveLength(1);
  const row = container.querySelector<HTMLElement>('[data-message-id="reply"]')!;
  const body = row.querySelector("[data-agent-report] .long-message-content")!;
  expect(body.querySelectorAll("[data-report-line]")).toHaveLength(2);
  expect(body.querySelector("strong")?.textContent).toBe("完成");
  const range = document.createRange();
  range.selectNodeContents(body);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
  const setData = vi.fn();
  fireEvent.copy(document.body, { clipboardData: { setData } });
  expect(setData).toHaveBeenCalledWith("text/plain", content);
  selection.removeAllRanges();
  await user.click(within(row).getByRole("button", { name: "copyToClipboard" }));
  expect(await navigator.clipboard.readText()).toBe(content);
  rerender(<ConversationMessageList {...props} conversation={{ ...conversation, is_direct: true }} />);
  expect(container.querySelector("[data-agent-report]")).toBeNull();
});

it("keeps the same report markup when switching from hosted to roundtable", () => {
  const props = messageListProps();
  props.usersById.set("worker", { id: "worker", name: "Worker", role: "worker" });
  const messages = [{ id: "answer", sender_id: "worker", content: "① B-Planner：task-16\n工作区现状：**完成**" }];
  const room = { ...props.conversation, messages, is_direct: false };
  const view = (type: "on_demand" | "autonomous" | "free" | "scion", scion_repository?: string) => (
    <ConversationMessageList {...props} visibleMessages={messages} conversation={{ ...room, type, scion_repository }} />
  );
  const { container, rerender } = render(view("on_demand"));
  const report = () => container.querySelector("[data-agent-report]");
  const hosted = report()!.outerHTML;
  rerender(view("autonomous"));
  expect(report()?.outerHTML).toBe(hosted);
  rerender(view("free"));
  expect(report()).toBeNull();
  rerender(view("scion"));
  expect(report()).toBeNull();
  rerender(view("autonomous", "OpenCSG/agentichub"));
  expect(report()).toBeNull();
});

it.each([
  ["single-agent direct", { is_direct: true }, false],
  ["hosted on-demand", { is_direct: false, type: "on_demand" }, true],
  ["roundtable autonomous", { is_direct: false, type: "autonomous" }, true],
  [
    "repository-bound autonomous",
    { is_direct: false, type: "autonomous", scion_repository: "OpenCSG/agentichub" },
    false,
  ],
  ["free room", { is_direct: false, type: "free" }, false],
  ["Scion room", { is_direct: false, type: "scion", scion_repository: "OpenCSG/agentichub" }, false],
  [
    "cloud-agent room",
    {
      is_direct: false,
      type: "on_demand",
      cloud_agent: { agent_id: "agent", connection_id: "connection", user_id: "user" },
    },
    false,
  ],
] as const)(
  "applies shared chat typography to both authors and scopes agent enhancements in %s",
  (_label, overrides, reportExpected) => {
    const props = messageListProps();
    const messages = [
      { id: "agent", sender_id: "manager", content: "① A-Developer：task-5\n工作区现状：**完成**" },
      { id: "user", sender_id: "me", content: "你好" },
    ];
    props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
    props.usersById.set("me", { id: "me", name: "Me" });
    props.currentUserID = "me";
    props.visibleMessages = messages;
    const conversation = { ...props.conversation, messages, ...overrides };
    const { container } = render(<ConversationMessageList {...props} conversation={conversation} />);
    const agentRow = container.querySelector<HTMLElement>('[data-message-id="agent"]')!;
    const userRow = container.querySelector<HTMLElement>('[data-message-id="user"]')!;

    expect(agentRow.querySelector("[data-chat-typography]")).toBeInTheDocument();
    expect(userRow.querySelector("[data-chat-typography]")).toBeInTheDocument();
    expect(agentRow.querySelector("[data-agent-formatting]")).toBeInTheDocument();
    expect(userRow.querySelector("[data-agent-formatting]")).toBeNull();
    expect(Boolean(agentRow.querySelector("[data-agent-report]"))).toBe(reportExpected);
    expect(userRow.querySelector("[data-agent-report]")).toBeNull();
  },
);

it("uses shared chat typography for another human and a relay while keeping agent-only formatting scoped", () => {
  const props = messageListProps();
  const content = "普通正文 task-5\n\n工作区现状：**完成**";
  const messages = [
    { id: "agent", sender_id: "manager", content },
    { id: "human", sender_id: "visitor", content },
    { id: "relay", sender_id: "visitor", content, metadata: { relay_origin: true, relay_device: "Work PC" } },
    { id: "own", sender_id: "me", content },
  ];
  props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
  props.usersById.set("visitor", { id: "visitor", name: "Visitor" });
  props.usersById.set("me", { id: "me", name: "Me" });
  props.currentUserID = "me";
  props.visibleMessages = messages;
  const conversation = { ...props.conversation, messages, is_direct: false, type: "autonomous" as const };
  const { container } = render(<ConversationMessageList {...props} conversation={conversation} />);

  for (const id of ["human", "relay", "own"]) {
    const row = container.querySelector<HTMLElement>(`[data-message-id="${id}"]`)!;
    expect(row.querySelector("[data-chat-typography]")).toBeInTheDocument();
    expect(row.querySelector("[data-agent-formatting]")).toBeNull();
    expect(row.querySelector("[data-agent-report]")).toBeNull();
  }
  const agent = container.querySelector<HTMLElement>('[data-message-id="agent"]')!;
  expect(agent.querySelector("[data-agent-formatting]")).toBeInTheDocument();
  expect(agent.querySelector("[data-agent-report]")).toBeInTheDocument();
});

it("preserves raw mentions for hosted agents and keeps resource previews on the old copy path", async () => {
  const props = messageListProps();
  const content = '<at user_id="u1">Alice</at> task-5';
  const refs = [{ id: "plan", source: "skill", type: "skill", name: "Plan" }];
  const metadata = { csgclaw: { resource_selection: { version: 1, refs } } };
  const messages = [{ id: "m1", sender_id: "manager", content, metadata }];
  const conversation = { ...props.conversation, is_direct: false, messages, type: "on_demand" as const };
  props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
  const user = userEvent.setup();
  const { rerender } = render(
    <ConversationMessageList {...props} conversation={conversation} visibleMessages={messages} />,
  );
  await user.click(screen.getByRole("button", { name: "copyToClipboard" }));
  expect(await navigator.clipboard.readText()).toBe(content);
  rerender(
    <ConversationMessageList
      key="free"
      {...props}
      conversation={{ ...conversation, type: "free" }}
      visibleMessages={messages}
    />,
  );
  await user.click(screen.getByRole("button", { name: "copyToClipboard" }));
  expect(await navigator.clipboard.readText()).toBe("[plan] @Alice task-5");
});

it.each(["on_demand", "autonomous"] as const)("copies Scion links and keeps resource-only copy in %s", async (type) => {
  const props = messageListProps();
  props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
  const tag =
    '<scion_ref>{"repository":"OpenCSG/agentichub","type":"issue","id":"545","label":"issue #545","url":"https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/545"}</scion_ref>';
  const refs = [{ id: "plan", source: "skill", type: "skill", name: "Plan" }];
  const messages = [
    { id: "link", sender_id: "manager", content: "查看 " + tag + " 进展" },
    {
      id: "resource",
      sender_id: "manager",
      content: "",
      metadata: { csgclaw: { resource_selection: { version: 1, refs } } },
    },
  ];
  const user = userEvent.setup();
  const { container } = render(
    <ConversationMessageList
      {...props}
      conversation={{ ...props.conversation, is_direct: false, type, messages }}
      visibleMessages={messages}
    />,
  );
  const link = screen.getByRole("link", { name: "#issue #545" });
  const range = document.createRange();
  range.setStart(link.firstChild!, 2);
  range.setEnd(link.firstChild!, 5);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
  const setData = vi.fn();
  fireEvent.copy(document.body, { clipboardData: { setData } });
  selection.removeAllRanges();
  expect(setData).toHaveBeenCalledWith("text/plain", tag);
  const resource = container.querySelector<HTMLElement>('[data-message-id="resource"]')!;
  await user.click(within(resource).getByRole("button", { name: "copyToClipboard" }));
  expect(await navigator.clipboard.readText()).toBe("[plan]");
});

it("displays repaired Scion text but copies the original source", async () => {
  const props = messageListProps();
  const content = "结果：\\n- 查看 https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/545";
  const messages = [{ id: "reply", sender_id: "manager", content }];
  props.agents = [{ id: "manager", name: "Manager" }];
  props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
  props.currentUserID = "me";
  props.visibleMessages = messages;
  const conversation = {
    ...props.conversation,
    messages,
    type: "on_demand" as const,
    is_direct: false,
    scion_repository: "OpenCSG/agentichub",
  };
  const user = userEvent.setup();
  const { container } = render(<ConversationMessageList {...props} conversation={conversation} />);
  const row = container.querySelector<HTMLElement>('[data-message-id="reply"]')!;
  const body = row.querySelector("[data-agent-report] .long-message-content")!;
  expect(body.textContent).toContain("查看 https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/545");
  const range = document.createRange();
  range.selectNodeContents(body);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
  const setData = vi.fn();
  fireEvent.copy(document.body, { clipboardData: { setData } });
  expect(setData).toHaveBeenCalledWith("text/plain", content);
  selection.removeAllRanges();
  await user.click(within(row).getByRole("button", { name: "copyToClipboard" }));
  expect(await navigator.clipboard.readText()).toBe(content);
});

it("displays the localized interruption but copies the original source", async () => {
  const props = messageListProps();
  const messages = [
    {
      id: "reply",
      sender_id: "manager",
      content: "原始占位内容",
      metadata: { csgclaw: { delivery_kind: "turn_stopped" } },
    },
  ];
  props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
  props.currentUserID = "me";
  props.visibleMessages = messages;
  const conversation = { ...props.conversation, messages, type: "on_demand" as const, is_direct: false };
  const user = userEvent.setup();
  const { container } = render(<ConversationMessageList {...props} conversation={conversation} />);
  const row = container.querySelector<HTMLElement>('[data-message-id="reply"]')!;
  const body = row.querySelector("[data-agent-report] .long-message-content")!;
  expect(body.textContent).toBe("conversationInterrupted");
  const range = document.createRange();
  range.selectNodeContents(body);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
  const setData = vi.fn();
  fireEvent.copy(document.body, { clipboardData: { setData } });
  expect(setData).toHaveBeenCalledWith("text/plain", messages[0].content);
  selection.removeAllRanges();
  await user.click(within(row).getByRole("button", { name: "copyToClipboard" }));
  expect(await navigator.clipboard.readText()).toBe(messages[0].content);
});

it.each(["on_demand", "autonomous"] as const)(
  "keeps active replies private and copies the completed source in %s",
  async (type) => {
    const props = messageListProps();
    props.usersById.set("manager", { id: "manager", name: "Manager", role: "manager" });
    const view = (content: string, status: string) => {
      const messages = [
        {
          id: "reply",
          sender_id: "manager",
          content,
          metadata: {
            csgclaw: {
              turn_progress: { id: "turn", status, started_at: "2026-12-25T10:58:00Z", revision: 1, items: [] },
            },
          },
        },
      ];
      return (
        <ConversationMessageList
          {...props}
          conversation={{ ...props.conversation, messages, type, is_direct: false }}
          visibleMessages={messages}
        />
      );
    };
    const user = userEvent.setup();
    const { container, rerender } = render(view("开头", "running"));
    const source = "开头 **新增内容**  \n";
    expect(container.querySelector("[data-agent-report]")).toBeNull();
    rerender(view(source, "succeeded"));
    const body = container.querySelector("[data-agent-report] .message-content")!;
    expect(body.textContent).toContain("新增内容");
    const range = document.createRange();
    range.selectNodeContents(body);
    const selection = window.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
    const setData = vi.fn();
    fireEvent.copy(document.body, { clipboardData: { setData } });
    selection.removeAllRanges();
    expect(setData).toHaveBeenCalledWith("text/plain", source);
    await user.click(screen.getByRole("button", { name: "copyToClipboard" }));
    expect(await navigator.clipboard.readText()).toBe(source);
  },
);

describe("ConversationMessageList render isolation", () => {
  it("offers a back-to-bottom action while reading older messages and prioritizes the new message notice", () => {
    const props = messageListProps();
    const onFollowLatest = vi.fn();
    const { rerender } = render(<ConversationMessageList {...props} onFollowLatest={onFollowLatest} />);
    expect(screen.queryByRole("button", { name: "backToBottom" })).not.toBeInTheDocument();

    rerender(<ConversationMessageList {...props} isAwayFromBottom onFollowLatest={onFollowLatest} />);
    fireEvent.click(screen.getByRole("button", { name: "backToBottom" }));
    expect(onFollowLatest).toHaveBeenCalledOnce();

    rerender(<ConversationMessageList {...props} isAwayFromBottom hasNewMessages onFollowLatest={onFollowLatest} />);
    expect(screen.queryByRole("button", { name: "backToBottom" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "newMessages · progressLatest" })).toBeInTheDocument();
  });

  it("keeps the video card after the confirmation when the agent reply moves", () => {
    const props = messageListProps();
    props.usersById.set("local", { id: "local", name: "Local user" });
    props.currentUserID = "local";
    const turn = { id: "turn", sender_id: "manager", content: "Preparing", created_at: "2026-10-12T08:00:00Z" };
    const confirmation = {
      id: "answer",
      sender_id: "local",
      content: "Confirm generation",
      created_at: "2026-10-12T08:00:01Z",
    };
    const video = {
      id: "video",
      sender_id: "manager",
      content: "Animate a kitten",
      created_at: "2026-10-12T08:00:02Z",
      metadata: { video_generation: { state: "generating" }, codex: { turn_message_id: "turn" } },
    };
    const messages = [turn, confirmation, video];
    const { container, rerender } = render(
      <ConversationMessageList
        {...props}
        conversation={{ ...props.conversation, messages }}
        visibleMessages={messages}
      />,
    );
    const messageIDs = () =>
      Array.from(container.querySelectorAll("[data-message-id]"), (node) => node.getAttribute("data-message-id"));
    expect(messageIDs()).toEqual(["turn", "answer", "video"]);
    const cardMessage = container.querySelector('[data-message-id="video"]');
    const finalMessages = [confirmation, video, { ...turn, content: "Submitted", created_at: "2026-10-12T08:00:03Z" }];
    rerender(
      <ConversationMessageList
        {...props}
        conversation={{ ...props.conversation, messages: finalMessages }}
        visibleMessages={finalMessages}
      />,
    );
    expect(messageIDs()).toEqual(["answer", "video", "turn"]);
    expect(container.querySelector('[data-message-id="video"]')).toBe(cardMessage);
  });

  it.each([
    [
      "agent_archived",
      "Worker 因智能体归档已被移出协作空间",
      "Worker was removed from the collaboration space because the agent was archived",
    ],
    ["agent_restored", "Worker 已恢复并加入协作空间", "Worker was restored and rejoined the collaboration space"],
    [
      "agent_deleted",
      "Worker 因智能体删除已被移出协作空间",
      "Worker was removed from the collaboration space because the agent was deleted",
    ],
  ])("renders %s as a centered system notice and updates it when the language changes", (key, zh, en) => {
    const props = messageListProps();
    const messages = [
      {
        id: `notice-${key}`,
        sender_id: "admin",
        kind: "event",
        content: en,
        event: { key, actor_id: "admin", target_ids: ["user-worker"] },
      },
    ];
    const usersById = new Map(props.usersById).set("user-worker", { id: "user-worker", name: "Worker" });
    const { rerender } = render(
      <ConversationMessageList
        {...props}
        locale="zh"
        usersById={usersById}
        conversation={{ ...props.conversation, is_direct: false, messages }}
        visibleMessages={messages}
      />,
    );
    expect(screen.getByText(zh).closest(".message-event-row")).not.toBeNull();
    expect(screen.queryByRole("button", { name: /profilePreview/ })).not.toBeInTheDocument();
    rerender(
      <ConversationMessageList
        {...props}
        locale="en"
        usersById={usersById}
        conversation={{ ...props.conversation, is_direct: false, messages }}
        visibleMessages={messages}
      />,
    );
    expect(screen.getByText(en).closest(".message-event-row")).not.toBeNull();
    expect(screen.queryByText(zh)).not.toBeInTheDocument();
  });

  it("keeps history unchanged during composer updates and invokes the latest event handlers", () => {
    const props = messageListProps();
    const renderMessageFooter = vi.fn(() => null);
    const firstPreview = vi.fn();
    const { rerender } = render(
      <ConversationMessageList {...props} renderMessageFooter={renderMessageFooter} onPreviewUser={firstPreview} />,
    );
    expect(renderMessageFooter).toHaveBeenCalledTimes(100);
    const latestPreview = vi.fn();
    const latestThread = vi.fn();
    for (let index = 0; index < 10; index++) {
      rerender(
        <ConversationMessageList
          {...props}
          renderMessageFooter={renderMessageFooter}
          onPreviewUser={latestPreview}
          onOpenThread={latestThread}
          onMessageAction={() => undefined}
          onCitationSelect={() => undefined}
          onPreviewAttachment={() => undefined}
        />,
      );
    }
    // Adding optional handlers changes the rendered capabilities once.
    expect(renderMessageFooter).toHaveBeenCalledTimes(200);
    fireEvent.click(screen.getAllByRole("button", { name: "profilePreview Manager" })[0]);
    expect(latestPreview).toHaveBeenCalledWith(props.usersById.get("manager"), expect.any(HTMLElement));
    expect(firstPreview).not.toHaveBeenCalled();
    fireEvent.click(screen.getAllByRole("button", { name: "replyInThread" })[0]);
    expect(latestThread).toHaveBeenCalledWith(props.visibleMessages[0]);
  });

  it("keeps failed answers retryable and hides the confirmation as soon as submission succeeds", async () => {
    const user = userEvent.setup();
    const respond = vi
      .spyOn(activitiesAPI, "respondToUserInput")
      .mockRejectedValueOnce(new Error("Try again"))
      .mockResolvedValueOnce({ id: "layout-request", status: "answered", questions: [] });
    const props = messageListProps();
    const question = {
      id: "choice-message",
      sender_id: "manager",
      content: "## Questions\n\nPick a layout",
      metadata: {
        codex: { turn_id: "layout-turn" },
        csgclaw: {
          agent_activity: {
            type: CSGCLAW_AGENT_ACTIVITY_TYPE,
            content: {
              msgtype: AgentActivityMsgTypes.question,
              question: {
                id: "layout-request",
                status: "pending",
                questions: [
                  { id: "layout", header: "Layout", question: "Pick a layout", options: [{ label: "Minimal" }] },
                ],
              },
            },
          },
        },
      },
    };
    props.usersById.set("user", { id: "user", name: "User" });
    const userPrompt = { id: "prompt", sender_id: "user", content: "Format the article" };
    const answer = {
      id: "answer",
      sender_id: "user",
      content: "Minimal selected",
      metadata: {
        csgclaw: { request_user_input: { kind: "answer", request_id: "layout-request" } },
      },
    };
    const final = {
      id: "final",
      sender_id: "manager",
      content: "Article formatted",
      created_at: "2026-11-25T02:00:03Z",
      metadata: { codex: { delivery_kind: "final" } },
    };
    const settled = structuredClone(question);
    Object.assign(settled.metadata.csgclaw.agent_activity.content.question, {
      status: "answered",
      resolved_at: "2026-11-25T02:00:02Z",
    });
    const view = (messages: ConversationMessageListProps["visibleMessages"]) => (
      <ConversationMessageList
        {...props}
        conversation={{ ...props.conversation, messages }}
        visibleMessages={messages}
      />
    );
    const { rerender } = render(view([userPrompt, question]));
    const option = await screen.findByRole("radio", { name: /Minimal/ });
    expect(option.closest("[data-message-id=choice-message]")).not.toBeNull();
    await user.click(option);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(option).toHaveAttribute("aria-checked", "true");
    await user.click(option);
    await waitFor(() => expect(option.closest("[data-message-id=choice-message]")).not.toBeInTheDocument());
    expect(respond).toHaveBeenCalledTimes(2);

    const ordinaryMessage = { id: "ordinary", sender_id: "user", content: "## 回答\n\n我选极简风" };
    rerender(view([userPrompt, settled, answer, ordinaryMessage]));
    expect(screen.getByText("我选极简风")).toBeInTheDocument();
    expect(screen.queryByText("Minimal selected")).not.toBeInTheDocument();
    expect(screen.queryByText("Pick a layout")).not.toBeInTheDocument();
    rerender(view([userPrompt, settled, answer, ordinaryMessage, final]));
    expect(screen.getByText("Format the article")).toBeInTheDocument();
    expect(screen.getByText("Article formatted")).toBeInTheDocument();
    expect(screen.queryByText("Minimal selected")).not.toBeInTheDocument();
    expect(screen.queryByText("Pick a layout")).not.toBeInTheDocument();
    respond.mockRestore();
  });

  it("renders new history, translation and theme changes without losing existing messages", () => {
    const props = messageListProps();
    const { rerender } = render(<ConversationMessageList {...props} />);
    const newMessage = { id: "latest", sender_id: "manager", content: "New reply" };
    const messages = [...props.visibleMessages, newMessage];
    rerender(
      <ConversationMessageList
        {...props}
        conversation={{ ...props.conversation, messages }}
        visibleMessages={messages}
        theme="dark"
        t={(key) => `translated ${key}`}
      />,
    );
    expect(screen.getByText("New reply")).toBeInTheDocument();
    expect(screen.getByText("Reply 0")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "translated profilePreview Manager" })).toHaveLength(101);
  });
});

describe("private message memory marks", () => {
  it("marks the source and its final reply and forgets their shared source", async () => {
    const props = messageListProps();
    const source = { id: "source", sender_id: "user-admin", content: "Remember my report preference" };
    const reply = {
      id: "reply",
      sender_id: "user-manager",
      content: "Saved",
      metadata: {
        csgclaw: { delivery_kind: "final" },
        diagnostics: { room_id: "room", source_id: "source" },
      },
    };
    const marks = vi.spyOn(memoryAPI, "fetchAgentMemoryMarks").mockResolvedValue({
      available: true,
      enabled: true,
      revision: 1,
      sources: [{ room_id: "room", message_id: "source" }],
    });
    const forget = vi.spyOn(memoryAPI, "forgetAgentMemory").mockResolvedValue({
      available: true,
      enabled: true,
      ready: false,
      name: "MEMORY.md",
      revision: 2,
      entries: [],
      content: "",
      status: "idle",
    });
    try {
      const { container } = render(
        <ConversationMessageList
          {...props}
          agents={[{ id: "agent-manager", name: "manager", user_id: "user-manager", memory_supported: true }]}
          currentUserID="user-admin"
          usersById={
            new Map([
              ["user-admin", { id: "user-admin", name: "User" }],
              ["user-manager", { id: "user-manager", name: "Manager" }],
            ])
          }
          conversation={{
            id: "room",
            is_direct: true,
            members: ["user-admin", "user-manager"],
            messages: [source, reply],
          }}
          visibleMessages={[source, reply]}
        />,
      );
      expect(await screen.findAllByText("agentMemoryUpdated")).toHaveLength(2);
      const replyRow = container.querySelector('[data-message-id="reply"]') as HTMLElement;
      fireEvent.click(within(replyRow).getByRole("button", { name: "agentMemoryForget" }));
      expect(await within(replyRow).findByText("agentMemoryForgotten")).toBeInTheDocument();
      expect(forget).toHaveBeenCalledWith("agent-manager", "room", "source");
    } finally {
      marks.mockRestore();
      forget.mockRestore();
    }
  });
});
