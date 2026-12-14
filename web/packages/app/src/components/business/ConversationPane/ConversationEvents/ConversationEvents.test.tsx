import { createRef } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../../../../../tests/helpers/queryClient";
import { ConversationMessageList } from "../ConversationMessageList";
import { ConversationThreadPanel } from "../ConversationThreadPanel";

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
  metadata: { scion_action: action },
}));
const chat = { id: "chat", content: "Hello", sender_id: "dev", created_at: issue.created_at };
const usersById = new Map([["dev", { id: "dev", name: "Dev" }]]);

it("folds consecutive issue changes, preserves expansion on append, and keeps separate groups independent", async () => {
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
  const { rerender } = render(list(3, "zh"));
  const first = screen.getByRole("button", { name: "2 条更新：智能体事件 1 条，任务事件 1 条", expanded: false });
  const second = screen.getByRole("button", { name: "3 条更新：Scion 事件 3 条", expanded: false });
  expect(screen.getByText("Hello")).toBeVisible();
  expect(screen.queryByRole("link", { name: "在 Scion 打开" })).not.toBeInTheDocument();
  await user.click(second);
  expect(first).toHaveAttribute("aria-expanded", "false");
  rerender(list(4, "en"));
  const updated = screen.getByRole("button", { name: "4 updates: Scion (4)", expanded: true });
  const links = screen.getAllByRole("link", { name: "Open in Scion" });
  expect(links).toHaveLength(4);
  expect(links[0]).toHaveAttribute("href", "https://scion.opencsg.com/demo/project/issues/2");
  expect(links[0].closest(".message-event-row")).toHaveTextContent("19:32");
  expect(links[3].closest(".message-event-row")).toHaveTextContent("Dev closed #2");
  updated.focus();
  await user.keyboard("{Enter}");
  expect(updated).toHaveAttribute("aria-expanded", "false");
  await user.click(first);
  expect(screen.getByText(/Dev updated a task for Manager review/)).toBeVisible();
  expect(screen.queryByText(/private payload/)).not.toBeInTheDocument();
});

it("applies the disclosure to thread replies while keeping the root and a single notice visible", async () => {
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
      scionRepository="demo/project"
      thread={{
        room_id: "room",
        root: { ...chat, id: "root", content: "Task" },
        replies: [...changes, chat, { ...issue, id: "other", event: { key: "other" }, content: "Notice" }],
      }}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  expect(screen.getByText("Task", { selector: "[data-message-id=root] *" })).toBeVisible();
  expect(screen.getByText("Notice")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "4 条更新：Scion 事件 4 条", expanded: false }));
  expect(screen.getAllByRole("link", { name: "在 Scion 打开" })).toHaveLength(4);
});
