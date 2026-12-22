import { render, screen } from "@testing-library/react";
import { ActionCard } from "@/components/business/MessageContent/ActionCard";
import type { ActionCardPayload } from "@/components/business/MessageContent/types";
import { ACTION_CONFIRM_COMPUTER_USE, ACTION_DENY_COMPUTER_USE } from "@/shared/constants/messages";
import { createTranslator } from "@/shared/i18n";

const data: ActionCardPayload = {
  kind: "action_card",
  title: "桌面访问请求",
  summary: "共享 30 分钟",
  fallback: "在侧边栏管理共享",
  actions: [
    { id: ACTION_CONFIRM_COMPUTER_USE, label: "共享桌面" },
    { id: ACTION_DENY_COMPUTER_USE, label: "拒绝", style: "danger" },
  ],
};
const t = createTranslator("zh");
const message = (status: string) => ({
  id: "card",
  metadata: { csgclaw: { computer_use_request: { request_id: "one", room_id: "room", status } } },
});

it.each([
  ["allowed", "已允许"],
  ["rejected", "已拒绝"],
  ["expired", "已过期"],
  ["canceled", "已取消"],
])("renders a settled desktop request from history (%s)", (status, label) => {
  render(<ActionCard data={data} t={t} message={message(status)} />);
  expect(screen.getByRole("status")).toHaveTextContent(data.title);
  expect(screen.getByRole("status")).toHaveTextContent(label);
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
  expect(screen.queryByText(data.summary!)).not.toBeInTheDocument();
  expect(screen.queryByText(data.fallback!)).not.toBeInTheDocument();
});

it("keeps failed shares retryable and collapses a successful decision before the message update", () => {
  const props = { data, t, message: message("pending"), onAction: vi.fn() };
  const key = "card:" + ACTION_CONFIRM_COMPUTER_USE;
  const { rerender } = render(<ActionCard {...props} feedback={{ key, tone: "error", message: "Retry" }} />);
  expect(screen.getByRole("button", { name: "共享桌面" })).toBeEnabled();
  expect(screen.getByRole("alert")).toHaveTextContent("Retry");
  rerender(<ActionCard {...props} feedback={{ key, tone: "info", message: "Working" }} />);
  expect(screen.getByRole("button", { name: "拒绝" })).toBeDisabled();
  rerender(<ActionCard {...props} feedback={{ key, tone: "success" }} />);
  expect(screen.getByRole("status")).toHaveTextContent("已允许");
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
});

it("only offers window sharing for application requests", () => {
  const request = message("pending");
  render(
    <ActionCard
      data={data}
      t={t}
      message={{
        ...request,
        metadata: {
          csgclaw: { computer_use_request: { ...request.metadata.csgclaw.computer_use_request, app: "Notes" } },
        },
      }}
      onAction={vi.fn()}
    />,
  );
  expect(screen.queryByRole("button", { name: "共享桌面" })).toBeNull();
  expect(screen.getByRole("button", { name: "选择窗口" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "拒绝" })).toBeEnabled();
});
