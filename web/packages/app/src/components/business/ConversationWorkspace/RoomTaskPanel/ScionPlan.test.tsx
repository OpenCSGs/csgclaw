import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { vi } from "vitest";
import { normalizeTaskList } from "@/models/tasks";
import { createTranslator } from "@/shared/i18n";
import { approveScion, scionArtifact, openScionReview } from "@/api/scionRooms";
import { ScionTasks } from "./ScionTasks";
import { ScionPlan } from "./ScionPlan";

vi.mock("@/api/scionRooms", () => ({
  scionGraph: vi
    .fn()
    .mockResolvedValue({ nodes: [{ layer: 0, number: 7, title: "历史交付", board_lane: "ready", state: "open" }] }),
  scionIssue: vi
    .fn()
    .mockResolvedValue({ scope_paths: ["demo/a.md"], progress: [{ commit: "abcdef0123", branch: "task/demo" }] }),
  scionBrowse: vi.fn().mockResolvedValue({ content: "checkpoint text" }),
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
it("shows repository issues beyond the current plan and previews a checkpoint", async () => {
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionTasks room={room} tasks={[]} t={t} onRefresh={() => {}} refreshing={false} loading={false} error="" />
    </QueryClientProvider>,
  );
  await user.click(screen.getByText(t("scionIssues")));
  expect(await screen.findByRole("link", { name: "#7 历史交付" })).toHaveAttribute(
    "href",
    "https://scion.opencsg.com/acme/demo/issues/7",
  );
  await user.click(screen.getByRole("button", { name: t("scionCheckpoint") }));
  await user.click(await screen.findByRole("button", { name: "demo/a.md" }));
  expect(await screen.findByText("checkpoint text")).toBeVisible();
});
