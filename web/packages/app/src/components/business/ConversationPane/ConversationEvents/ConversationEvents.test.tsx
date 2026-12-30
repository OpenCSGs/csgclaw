import { createRef } from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { scionIssue, scionReview } from "@/api/scionRooms";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../../../../../tests/helpers/queryClient";
import { ConversationMessageList } from "../ConversationMessageList";
import { ConversationThreadPanel } from "../ConversationThreadPanel";
import { ConversationEvents } from "./ConversationEvents";

vi.mock("@/api/scionRooms", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/scionRooms")>()),
  scionReview: vi.fn(async (_room: string, number: number) => ({
    number,
    title: "Review " + number,
    state: "open",
    author: "dev",
    target: "main",
    revision: 1,
    head: "abc123",
    comments: [
      { id: 1, author: "Dev", body: "Root" },
      { id: 5, parent: 1, author: "QA", body: "Reply" },
    ],
  })),
  scionIssue: vi.fn(async (_room: string, number: number) => ({
    number,
    title: "Issue " + number,
    state: "open",
    body: "Acceptance criteria",
    comment_list: [{ id: 1, author: "Dev", body: "Ready for review" }],
  })),
}));

const issue = {
  kind: "event",
  sender_id: "dev",
  event: { key: "scion_issue_changed", title: "#2" },
  content: "fallback",
  created_at: "2026-10-12T19:32:00",
};
const changes = ["claimed", "impl", "delivered", "closed"].map((action) => ({
  ...issue,
  id: action,
  event: { ...issue.event, title: action === "claimed" ? "#9" : "#2" },
  metadata: { scion_action: action },
}));
const chat = { id: "chat", content: "Hello", sender_id: "dev", created_at: issue.created_at };
const usersById = new Map([["dev", { id: "dev", name: "Dev" }]]);

it.each([
  ["scion_issue_commented", "1", "Issue 2"],
  ["scion_review_commented", "5", "Review 2"],
  ["scion_review_mentioned", "5", "Review 2"],
] as const)("opens %s at the new comment, even for a reply", async (key, id, title) => {
  const user = userEvent.setup();
  const t = createTranslator("zh");
  const scroll = vi.fn();
  const originalScroll = HTMLElement.prototype.scrollIntoView;
  HTMLElement.prototype.scrollIntoView = scroll;
  try {
    const messages = [
      ...changes,
      {
        ...issue,
        id: "comment",
        event: { key, title: "#2" },
        metadata: { scion_comment_id: id, scion_reply_to_comment_id: "1" },
      },
    ];
    render(
      <ConversationMessageList
        conversation={{ id: "room", scion_repository: "demo/project", members: [], messages }}
        visibleMessages={messages}
        locale="zh"
        usersById={usersById}
        theme="dark"
        t={t}
        messageActionBusy=""
        messageActionFeedback={{}}
        messageListRef={createRef<HTMLElement>()}
        onMessageAction={vi.fn()}
        onOpenThread={vi.fn()}
        onPreviewUser={vi.fn()}
      />,
      { wrapper: createQueryWrapper().wrapper },
    );
    const group = screen.getByRole("button", { name: /5 条动态.*Dev.*评论/, expanded: false });
    expect(screen.queryByRole("button", { name: /查看.*评论/ })).not.toBeInTheDocument();
    await user.click(group);
    const button = screen.getByRole("button", { name: /查看.*评论/ });
    await user.click(button);
    const dialog = await screen.findByRole("dialog", { name: title });
    expect(key.startsWith("scion_review") ? scionReview : scionIssue).toHaveBeenLastCalledWith(
      "room",
      2,
      expect.any(AbortSignal),
    );
    const target = dialog.querySelector(`[data-scion-comment-id="${id}"]`);
    await waitFor(() => expect(target).toHaveFocus());
    expect(scroll).toHaveBeenCalledWith(expect.objectContaining({ block: "center" }));
    expect(scroll.mock.instances.at(-1)).toBe(target);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(button).toHaveFocus());
    expect(group).toHaveAttribute("aria-expanded", "true");
    await user.click(group);
    expect(screen.queryByRole("button", { name: /查看.*评论/ })).not.toBeInTheDocument();
  } finally {
    HTMLElement.prototype.scrollIntoView = originalScroll;
  }
});

it.each(["scion_issue_commented", "scion_issue_changed"])(
  "opens the handoff thread on a grouped %s event",
  async (key) => {
    const user = userEvent.setup();
    const t = createTranslator("zh");
    const onOpenThread = vi.fn();
    const root = {
      ...issue,
      id: "topic",
      event: { key, title: "#2" },
      metadata: { scion_comment_id: "1", scion_action: "created" },
      thread: { root_id: "topic", reply_count: 1 },
    };
    const messages = [changes[0], root];
    render(
      <ConversationMessageList
        conversation={{ id: "room", scion_repository: "demo/project", members: [], messages }}
        visibleMessages={messages}
        locale="zh"
        usersById={usersById}
        theme="dark"
        t={t}
        messageActionBusy=""
        messageActionFeedback={{}}
        messageListRef={createRef<HTMLElement>()}
        onMessageAction={vi.fn()}
        onOpenThread={onOpenThread}
        onPreviewUser={vi.fn()}
      />,
      { wrapper: createQueryWrapper().wrapper },
    );
    await user.click(screen.getByRole("button", { name: /2 条动态/ }));
    await user.click(screen.getByRole("button", { name: t("threadReplies", { count: 1 }) }));
    expect(onOpenThread).toHaveBeenCalledWith(root);
  },
);

it("shows a retry when the linked comment is missing and keeps the issue available", async () => {
  const t = createTranslator("en");
  const user = userEvent.setup();
  render(
    <ConversationEvents
      events={[
        { ...issue, event: { key: "scion_issue_commented", title: "#2" }, metadata: { scion_comment_id: "999" } },
      ]}
      locale="en"
      usersById={usersById}
      t={t}
      scionRoom={{ id: "room", scion_repository: "demo/project", members: [], messages: [] }}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  await user.click(screen.getByRole("button", { name: /View comment #999/ }));
  expect(await screen.findByText(t("scionCommentMissing", { comment: 999 }))).toBeVisible();
  expect(screen.getByRole("button", { name: t("retry") })).toBeVisible();
  expect(screen.getByText("Ready for review")).toBeVisible();
});

it.each(["zh", "en"] as const)(
  "keeps a long issue event available in %s with a separate view action",
  async (locale) => {
    const t = createTranslator(locale);
    const title = "网页版初始化时自动登录所在站点（当前显示未登录 OpenCSG）".repeat(4);
    const user = userEvent.setup();
    render(
      <ConversationEvents
        events={[{ ...issue, metadata: { scion_action: "created", issue_title: title } }]}
        locale={locale}
        usersById={usersById}
        t={t}
        scionRoom={{ id: "room", scion_repository: "demo/project", members: [], messages: [] }}
      />,
      { wrapper: createQueryWrapper().wrapper },
    );
    const text = screen.getByTitle((value) => value.endsWith(title));
    expect(text).toHaveTextContent(title.slice(0, 20) + "…");
    const view = screen.getByRole("button", { name: locale === "zh" ? "查看议题 #2" : "View Issue #2" });
    expect(view).toHaveTextContent(t("taskEntryView"));
    expect(text).not.toContainElement(view);
    expect(view).not.toHaveTextContent(title.slice(0, 5));
    await user.click(view);
    expect(await screen.findByRole("dialog", { name: "Issue 2" })).toBeVisible();
  },
);

it("opens the selected issue and preserves independent event groups across updates and dialog closes", async () => {
  vi.mocked(scionIssue).mockClear();
  const user = userEvent.setup();
  const list = (count: number, locale: "zh" | "en") => {
    const messages = [
      { ...issue, id: "member", event: { key: "agent_archived", target_ids: ["dev"] } },
      { ...issue, id: "feedback", event: { key: "task_feedback" }, content: "private payload" },
      chat,
      ...changes.slice(0, count),
    ];
    return (
      <ConversationMessageList
        conversation={{ id: "room", members: ["dev"], messages, scion_repository: "user/demo/project" }}
        visibleMessages={messages}
        usersById={usersById}
        locale={locale}
        theme="dark"
        t={createTranslator(locale)}
        messageActionBusy=""
        messageActionFeedback={{}}
        messageListRef={createRef<HTMLElement>()}
        onMessageAction={vi.fn()}
        onOpenThread={vi.fn()}
        onPreviewUser={vi.fn()}
      />
    );
  };
  const { rerender } = render(list(3, "zh"), { wrapper: createQueryWrapper().wrapper });
  const first = screen.getByRole("button", { name: "2 条更新：智能体事件 1 条，任务事件 1 条", expanded: false });
  const second = screen.getByRole("button", { name: /3 条动态.*交付.*议题 #2/, expanded: false });
  expect(screen.getByText("Hello")).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看议题 #9" })).not.toBeInTheDocument();
  await user.click(second);
  expect(first).toHaveAttribute("aria-expanded", "false");
  rerender(list(4, "en"));
  const updated = screen.getByRole("button", { name: "4 updates", expanded: true });
  const buttons = screen.getAllByRole("button", { name: /^View Issue #/ });
  expect(buttons).toHaveLength(4);
  expect(buttons[0].closest(".message-event-row")).toHaveTextContent("19:32");
  expect(buttons[3].closest(".message-event-row")).toHaveTextContent(/Dev\s*closed\s*Issue #2/);
  expect(screen.queryByRole("link", { name: "Open in Scion" })).not.toBeInTheDocument();
  expect(scionIssue).not.toHaveBeenCalled();
  for (const [button, number] of [
    [buttons[0], 9],
    [buttons[3], 2],
  ] as const) {
    await user.click(button);
    const dialog = await screen.findByRole("dialog", { name: "Issue " + number });
    expect(scionIssue).toHaveBeenLastCalledWith("room", number, expect.any(AbortSignal));
    expect(within(dialog).getByText("Acceptance criteria")).toBeVisible();
    expect(within(dialog).getByText("Ready for review")).toBeVisible();
    expect(within(dialog).getByRole("link", { name: "Open in Scion" })).toHaveAttribute(
      "href",
      "https://scion.opencsg.com/demo/project/issues/" + number,
    );
    await user.keyboard("{Escape}");
    await waitFor(() => expect(button).toHaveFocus());
    expect(updated).toHaveAttribute("aria-expanded", "true");
  }
  updated.focus();
  await user.keyboard("{Enter}");
  expect(updated).toHaveAttribute("aria-expanded", "false");
  await user.click(first);
  expect(screen.getByText(/Dev updated a task for Manager review/)).toBeVisible();
  expect(screen.queryByText(/private payload/)).not.toBeInTheDocument();
});

it("opens a standalone issue mention in an archived thread without enabling comments", async () => {
  const user = userEvent.setup();
  render(
    <ConversationThreadPanel
      disabled={false}
      draftSegments={[]}
      error=""
      loading={false}
      locale="zh"
      onClose={vi.fn()}
      onDraftChange={vi.fn()}
      onPreviewUser={vi.fn()}
      onSend={vi.fn()}
      showToolCalls={false}
      t={createTranslator("zh")}
      theme="light"
      usersById={usersById}
      scionRoom={{ id: "room", scion_repository: "demo/project", members: ["dev"], messages: [], archived: true }}
      thread={{
        room_id: "room",
        root: { ...chat, id: "root", content: "Task" },
        replies: [
          ...changes,
          chat,
          { ...issue, id: "other", event: { key: "other" }, content: "Notice" },
          { ...chat, id: "next" },
          { ...issue, id: "mention", event: { key: "scion_issue_mentioned", title: "#14" } },
        ],
      }}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  expect(screen.getByText("Task", { selector: "[data-message-id=root] *" })).toBeVisible();
  expect(screen.getByText("Notice")).toBeVisible();
  await user.click(screen.getByRole("button", { name: /4 条动态.*关闭.*议题 #2/, expanded: false }));
  expect(screen.getAllByRole("button", { name: /^查看议题 #/ })).toHaveLength(5);
  const view = screen.getByRole("button", { name: "查看议题 #14" });
  expect(view).toHaveTextContent("查看");
  await user.click(view);
  const dialog = await screen.findByRole("dialog", { name: "Issue 14" });
  expect(within(dialog).getByText("Ready for review")).toBeVisible();
  expect(within(dialog).queryByText("添加评论")).not.toBeInTheDocument();
});

it("applies shared chat typography to thread root and replies without enabling report layout", () => {
  render(
    <ConversationThreadPanel
      collaboration
      disabled={false}
      draftSegments={[]}
      error=""
      loading={false}
      locale="zh"
      onClose={vi.fn()}
      onDraftChange={vi.fn()}
      onPreviewUser={vi.fn()}
      onSend={vi.fn()}
      showToolCalls={false}
      t={createTranslator("zh")}
      theme="light"
      currentUserID="me"
      usersById={
        new Map([
          ["dev", { id: "dev", name: "Dev", role: "manager" }],
          ["me", { id: "me", name: "Me" }],
        ])
      }
      scionRoom={{ id: "room", scion_repository: "demo/project", members: ["dev"], messages: [], archived: true }}
      thread={{
        room_id: "room",
        root: { ...chat, id: "root", content: "**任务正文**" },
        replies: [
          { ...chat, id: "reply", content: "Reply" },
          { ...chat, id: "own", sender_id: "me", content: "我的回复" },
        ],
      }}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );

  for (const id of ["root", "reply"]) {
    const row = document.querySelector<HTMLElement>(`[data-message-id="${id}"]`)!;
    expect(row.querySelector("[data-chat-typography]")).toBeInTheDocument();
    expect(row.querySelector("[data-agent-formatting]")).toBeInTheDocument();
    expect(row.querySelector("[data-agent-report]")).toBeNull();
    expect(row.querySelector(".message-content")).toBeInTheDocument();
  }
  const own = document.querySelector<HTMLElement>('[data-message-id="own"]')!;
  expect(own).toHaveClass("own");
  expect(own.querySelector("[data-chat-typography]")).toBeInTheDocument();
  expect(own.querySelector("[data-agent-formatting]")).toBeNull();
  expect(own.querySelector("[data-agent-report]")).toBeNull();

  const rootBody = document.querySelector<HTMLElement>('[data-message-id="root"] .message-content')!;
  const range = document.createRange();
  range.selectNodeContents(rootBody);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
  const setData = vi.fn();
  const copy = new Event("copy", { bubbles: true, cancelable: true });
  Object.defineProperty(copy, "clipboardData", { value: { setData } });
  try {
    document.body.dispatchEvent(copy);
    expect(setData).toHaveBeenCalledWith("text/plain", "**任务正文**");
    expect(copy.defaultPrevented).toBe(true);
  } finally {
    selection.removeAllRanges();
  }
});

it.each([
  ["#9", ""],
  ["#0", "demo/project"],
  ["#9 description", "demo/project"],
  ["#9007199254740993", "demo/project"],
])("hides issue actions for invalid references (%s, %s)", (title, repository) => {
  render(
    <ConversationEvents
      events={[{ ...issue, event: { ...issue.event, title } }]}
      locale="zh"
      usersById={usersById}
      t={createTranslator("zh")}
      scionRoom={{ id: "room", scion_repository: repository, members: [], messages: [] }}
    />,
  );
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
  expect(screen.queryByRole("link")).not.toBeInTheDocument();
});

it("previews the latest Scion update and opens the review from an addressed event", async () => {
  const user = userEvent.setup();
  const t = createTranslator("zh");
  const handoff = {
    ...issue,
    id: "handoff",
    event: { key: "scion_handoff", title: "#2", target_ids: ["dev"] },
    metadata: { review_number: 2, revision: "a123456789" },
  };
  render(
    <ConversationEvents
      events={[issue, handoff]}
      usersById={usersById}
      locale="zh"
      t={t}
      scionRoom={{ id: "room", scion_repository: "demo/project", members: [], messages: [] }}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  expect(screen.getByRole("button", { expanded: false })).toHaveAccessibleName("2 条动态 · Dev 将评审 #2 交给 @Dev");
  expect(screen.queryByText(/a1234567/)).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { expanded: false }));
  await user.click(screen.getAllByRole("button", { name: /#2/ }).at(-1)!);
  expect(await screen.findByRole("dialog", { name: "Review 2" })).toBeInTheDocument();
  await user.keyboard("{Escape}");
});

it("switches both object labels in place, preserving same-number issue and review destinations", async () => {
  const user = userEvent.setup();
  const events = [
    { ...issue, id: "task", metadata: { scion_action: "created", issue_title: "[acceptance] Weather" } },
    {
      ...issue,
      id: "comment",
      event: { key: "scion_review_commented", title: "#2", target_ids: ["dev"] },
      metadata: { scion_comment_id: "5", comment_excerpt: "## @Dev Good to go" },
    },
  ];
  const list = (locale: "zh" | "en") => (
    <ConversationEvents
      events={events}
      usersById={usersById}
      locale={locale}
      t={createTranslator(locale)}
      scionRoom={{ id: "room", scion_repository: "demo/project", members: [], messages: [] }}
    />
  );
  const { rerender } = render(list("zh"), { wrapper: createQueryWrapper().wrapper });
  const toggle = screen.getByRole("button", { name: "2 条动态 · Dev 在评审 #2 的评论中提及了 @Dev" });
  expect(toggle).not.toHaveTextContent("Good to go");
  await user.click(toggle);
  expect(toggle).toHaveAccessibleName("2 条动态");
  expect(screen.getByText("Dev 创建了议题 #2").closest(".message-event-row")).toHaveTextContent("「Weather」");
  expect(screen.getByRole("button", { name: "查看评审 #2 的评论 #5" }).closest(".message-event-row")).toHaveTextContent(
    "@Dev「Good to go」",
  );
  rerender(list("en"));
  expect(toggle).toHaveAccessibleName("2 updates");
  expect(
    screen.getByRole("button", { name: "View comment #5 on Review #2" }).closest(".message-event-row"),
  ).toHaveTextContent("“Good to go”");
  await user.click(screen.getByRole("button", { name: "View Issue #2" }));
  expect(await screen.findByRole("dialog", { name: "Issue 2" })).toBeVisible();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "View comment #5 on Review #2" }));
  const review = await screen.findByRole("dialog", { name: "Review 2" });
  expect(within(review).getByRole("radio", { name: "Files changed" })).toBeVisible();
  expect(review).not.toHaveTextContent(/scion[A-Z]/);
  await user.keyboard("{Escape}");
  await user.click(toggle);
  expect(toggle).toHaveAccessibleName("2 updates · Dev mentioned @Dev in a comment on Review #2");
});
