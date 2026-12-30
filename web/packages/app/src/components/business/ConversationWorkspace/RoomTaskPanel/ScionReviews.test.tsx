import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { scionReview, scionReviews, scionReviewDiff, postScionReviewComment } from "@/api/scionRooms";
import { createTranslator } from "@/shared/i18n";
import { ScionContext } from "@/components/business/ScionContext";
import { ScionReviews } from "./ScionReviews";
import { SCION_PAGE_SIZE_STORAGE_KEY } from "@/shared/storage/keys";

vi.mock("@/api/scionRooms", () => ({
  scionReview: vi.fn(),
  scionReviews: vi.fn(),
  scionReviewDiff: vi.fn(),
  postScionReviewComment: vi.fn(),
}));

const review = {
  number: 8,
  state: "open" as const,
  title: "Preview",
  author: "dev",
  target: "main",
  head: "a".repeat(64),
  revision: 2,
  updated_at_ms: 1700000000000,
};
const users = new Map([
  ["qa", { id: "qa", name: "QA", role: "worker" }],
  ["outside", { id: "outside", name: "Other", role: "worker" }],
  ["me", { id: "me", name: "Me", role: "human" }],
]);

afterEach(() => window.localStorage.removeItem(SCION_PAGE_SIZE_STORAGE_KEY));

it("keeps review filters and view settings accessible in the room sidebar", async () => {
  const user = userEvent.setup();
  vi.mocked(scionReviews).mockResolvedValue({
    reviews: [review, { ...review, number: 9, state: "landed", title: "Merged change", source_branch: "fix/receipt" }],
    truncated: false,
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionContext.Provider
        value={{ cite: vi.fn(), selected: () => false, binary: () => undefined, receipt: () => null }}
      >
        <ScionReviews
          room={{ id: "r", type: "scion", members: ["me", "qa"], messages: [], scion_repository: "acme/demo" }}
          usersById={users}
          currentUserID="me"
          t={createTranslator("zh")}
        />
      </ScionContext.Provider>
    </QueryClientProvider>,
  );
  expect(await screen.findByRole("heading", { name: /代码评审/ })).toHaveTextContent("代码评审1");
  expect(screen.getByRole("button", { name: "待处理 1" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("combobox", { name: "评审排序" })).toBeVisible();
  expect(screen.getByRole("combobox", { name: "评审分组" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "已合入 1" }));
  const row = within(screen.getByRole("button", { name: "#9 Merged change" }));
  expect(row.getByText("#9")).toBeVisible();
  expect(row.getByText("已合入")).toBeVisible();
  expect(row.getByText("fix/receipt → main")).toBeVisible();
  expect(row.getByText("dev")).toBeVisible();
  expect(screen.queryByRole("button", { name: "#8 Preview" })).toBeNull();
});

it("counts all statuses before paging and resets the page after filtering, sorting or grouping", async () => {
  const user = userEvent.setup();
  const t = createTranslator("zh");
  const reviews = Array.from({ length: 23 }, (_, i) => ({
    ...review,
    number: i + 1,
    created_at_ms: i + 1,
    state: i < 12 ? ("open" as const) : i < 22 ? ("landed" as const) : ("closed" as const),
    author: i % 2 ? "dev" : "qa",
    target: i < 18 ? "main" : "release",
    reviewer_requests: [{ name: "qa" }],
  }));
  vi.mocked(scionReviews).mockResolvedValue({ reviews, truncated: false });
  window.localStorage.setItem(SCION_PAGE_SIZE_STORAGE_KEY, "10");
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionReviews
        room={{ id: "r", type: "scion", members: ["me", "qa"], messages: [], scion_repository: "acme/demo" }}
        usersById={users}
        currentUserID="me"
        t={t}
      />
    </QueryClientProvider>,
  );
  const button = (name: string) => screen.getByRole("button", { name });
  const choose = async (name: string, option: string) => {
    await user.click(screen.getByRole("combobox", { name }));
    await user.click(screen.getByRole("option", { name: option }));
  };
  await user.click(await screen.findByRole("button", { name: "全部 23" }));
  expect(button("已合入 10")).toBeVisible();
  expect(button("已关闭 1")).toBeVisible();
  await user.click(button("下一页"));
  expect(button("#13 Preview")).toBeVisible();
  await choose("评审排序", "最早创建");
  expect(button("#1 Preview")).toBeVisible();
  await user.click(button("下一页"));
  await choose("评审分组", "按作者");
  expect(button("上一页")).toBeDisabled();
  await user.click(button("下一页"));
  await user.click(button("筛选"));
  await choose("评审人", "qa");
  await choose("作者", "dev");
  await choose("目标分支", "main");
  await user.keyboard("{Escape}");
  expect(button("全部 9")).toBeVisible();
  expect(button("待处理 6")).toBeVisible();
  expect(button("已合入 3")).toBeVisible();
  expect(screen.getByText("1–9 / 9 条")).toBeVisible();
  expect(button("分页设置")).toBeVisible();
  expect(button("#2 Preview")).toBeVisible();
  await user.click(button("移除作者 · dev"));
  expect(button("全部 18")).toBeVisible();
  await user.click(button("清除筛选"));
  expect(button("全部 23")).toBeVisible();
});

it.each(["free", "scion"] as const)("opens changes and replies to a review with a room mention in %s", async (type) => {
  const t = createTranslator(type === "free" ? "zh" : "en");
  const user = userEvent.setup();
  const room = {
    id: "r",
    type,
    is_direct: type === "free",
    scion_repository: "acme/demo",
    members: ["me", "qa"],
    messages: [],
  };
  vi.mocked(scionReviews).mockResolvedValue({ reviews: [review], truncated: false });
  vi.mocked(scionReview).mockResolvedValue({
    ...review,
    description: "Please check",
    comments: [{ id: 12, parent: 7, author: "dev", body: "One more look?" }],
  });
  vi.mocked(scionReviewDiff).mockResolvedValue({ files: [{ path: "src/main.go", status: "M", patch: "+done" }] });
  vi.mocked(postScionReviewComment).mockResolvedValue({
    id: 13,
    author: "me",
    body: "@QA verify",
    notice_failed: true,
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionReviews room={room} usersById={users} currentUserID="me" t={t} />
    </QueryClientProvider>,
  );
  const row = await screen.findByRole("button", { name: "#8 Preview" });
  await user.click(row);
  const dialog = within(screen.getByRole("dialog"));
  await user.click(await dialog.findByRole("button", { name: t("scionReviewReply", { name: "dev" }) }));
  const editor = dialog.getByRole("textbox", { name: t("scionWriteComment") });
  fireEvent.keyDown(editor, { key: "Enter", metaKey: true, isComposing: true });
  expect(editor).toHaveValue("");
  await user.type(editor, "@");
  expect(dialog.getAllByRole("option")).toHaveLength(1);
  await user.keyboard("{Enter}");
  await user.type(editor, "verify");
  await user.click(dialog.getByRole("radio", { name: type === "free" ? "文件变更" : "Files changed" }));
  await user.click(await dialog.findByRole("button", { name: /src\/main.go/ }));
  expect(await dialog.findByText("+done")).toBeVisible();
  expect(scionReviewDiff).toHaveBeenLastCalledWith("r", 8, 2, "src/main.go", expect.any(AbortSignal));
  await user.click(dialog.getByRole("radio", { name: /\(1\)/ }));
  expect(dialog.getByRole("textbox", { name: t("scionWriteComment") })).toHaveValue("@QA verify");
  const input = dialog.getByRole("textbox", { name: t("scionWriteComment") });
  await user.click(input);
  fireEvent.keyDown(input, { key: "Enter", metaKey: true, keyCode: 229 });
  expect(input).toHaveValue("@QA verify");
  await user.keyboard("{Control>}{Enter}{/Control}");
  await waitFor(() => expect(postScionReviewComment).toHaveBeenLastCalledWith("r", 8, "@QA verify", ["qa"], 7));
  expect(await dialog.findByText(t("scionCommentNoticeFailed"))).toBeVisible();
  expect(dialog.getByText("@QA verify")).toBeVisible();
  await user.click(dialog.getByRole("button", { name: t("close") }));
  await waitFor(() => expect(row).toHaveFocus());
});
