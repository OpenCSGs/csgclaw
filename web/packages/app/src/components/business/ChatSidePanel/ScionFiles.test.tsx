import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { scionBrowse } from "@/api/scionRooms";
import { ScionFiles } from "./ScionFiles";

vi.mock("@/api/scionRooms", () => ({
  scionRefs: vi.fn().mockResolvedValue({
    default_branch: "trunk",
    branches: [
      { name: "trunk", changeset: "abcdef01" },
      { name: "task/demo", changeset: "abcdef02" },
    ],
  }),
  scionBrowse: vi
    .fn()
    .mockImplementation(async (_room, _revision, path) =>
      path === "docs/a.md"
        ? { content: "remote file", truncated: true }
        : path === "docs"
          ? { entries: [{ kind: "file", name: "a.md" }] }
          : { entries: [{ kind: "dir", name: "docs" }] },
    ),
}));

it("browses a remote snapshot, resets the path on branch change and labels partial previews", async () => {
  const t = createTranslator("zh"),
    user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionFiles room="r" repo="acme/demo" t={t} />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "docs" }));
  await user.click(await screen.findByRole("button", { name: "a.md" }));
  expect(await screen.findByText("remote file")).toBeVisible();
  expect(screen.getByText(t("scionTruncated"))).toBeVisible();
  expect(scionBrowse).toHaveBeenLastCalledWith("r", "abcdef01", "docs/a.md", "read", expect.any(AbortSignal));
  await user.click(screen.getByRole("combobox", { name: t("scionBranch") }));
  await user.click(await screen.findByRole("option", { name: "task/demo" }));
  expect(await screen.findByRole("button", { name: "docs" })).toBeVisible();
  expect(scionBrowse).toHaveBeenLastCalledWith("r", "abcdef02", "", "list", expect.any(AbortSignal));
  expect(screen.queryByText("remote file")).not.toBeInTheDocument();
});
