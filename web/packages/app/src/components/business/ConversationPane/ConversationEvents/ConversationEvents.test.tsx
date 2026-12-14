import { createRef } from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { scionIssue } from "@/api/scionRooms";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../../../../../tests/helpers/queryClient";
import { ConversationMessageList } from "../ConversationMessageList";
import { ConversationThreadPanel } from "../ConversationThreadPanel";
import { ConversationEvents } from "./ConversationEvents";

vi.mock("@/api/scionRooms", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/scionRooms")>()),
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
    const text = screen.getByTitle(t("scionEventCreated", { actor: "Dev", issue: "#2 " + title }));
    expect(text).toHaveTextContent(title);
    const view = screen.getByRole("button", { name: t("taskEntryView") + " #2" });
    expect(text).not.toContainElement(view);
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
  const second = screen.getByRole("button", { name: "3 条更新：Scion 事件 3 条", expanded: false });
  expect(screen.getByText("Hello")).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看 #9" })).not.toBeInTheDocument();
  await user.click(second);
  expect(first).toHaveAttribute("aria-expanded", "false");
  rerender(list(4, "en"));
  const updated = screen.getByRole("button", { name: "4 updates: Scion (4)", expanded: true });
  const buttons = screen.getAllByRole("button", { name: /^View #/ });
  expect(buttons).toHaveLength(4);
  expect(buttons[0].closest(".message-event-row")).toHaveTextContent("19:32");
  expect(buttons[3].closest(".message-event-row")).toHaveTextContent("Dev closed #2");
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
  await user.click(screen.getByRole("button", { name: "4 条更新：Scion 事件 4 条", expanded: false }));
  expect(screen.getAllByRole("button", { name: /^查看 #/ })).toHaveLength(5);
  const view = screen.getByRole("button", { name: "查看 #14" });
  expect(view).toHaveTextContent("查看");
  await user.click(view);
  const dialog = await screen.findByRole("dialog", { name: "Issue 14" });
  expect(within(dialog).getByText("Ready for review")).toBeVisible();
  expect(within(dialog).queryByText("添加评论")).not.toBeInTheDocument();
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
