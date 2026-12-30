import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { scionBrowse, type ScionText } from "@/api/scionRooms";
import csvIcon from "@/assets/file-types/csv.svg?url";
import pdfIcon from "@/assets/file-types/pdf.svg?url";
import mdIcon from "@/assets/file-types/md.svg?url";
import { ScionContext } from "@/components/business/ScionContext";
import { ScionHeader } from "./ScionHeader";
import { ScionFiles } from "./ScionFiles";

vi.mock("@/api/scionRooms", () => ({
  scionRefs: vi.fn().mockResolvedValue({
    default_branch: "trunk",
    branches: [
      { name: "trunk", changeset: "abcdef01" },
      { name: "task/demo", changeset: "abcdef02" },
    ],
  }),
  scionBrowse: vi.fn(),
}));

async function openDocs(
  files: Record<string, Partial<ScionText>>,
  locale: "zh" | "en" = "zh",
  onReference?: (path: string, url: string) => void,
) {
  const user = userEvent.setup();
  const t = createTranslator(locale);
  vi.mocked(scionBrowse).mockImplementation(async (_room, _revision, path) => {
    if (!path) return { entries: [{ name: "docs", kind: "dir", size: 0 }] };
    if (path === "docs") return { entries: Object.keys(files).map((name) => ({ name, kind: "file", size: 0 })) };
    return files[path.slice("docs/".length)];
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ScionFiles room="r" repo="acme/demo" t={t} onReference={onReference} />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "docs" }));
  return { user, t };
}

it("references files and folders at the selected revision", async () => {
  const onReference = vi.fn();
  const { user } = await openDocs({ "a.md": { content: "test" } }, "en", onReference);
  await user.click(await screen.findByRole("button", { name: "Reference a.md in composer" }));
  expect(onReference).toHaveBeenCalledWith("docs/a.md", "https://scion.opencsg.com/acme/demo/blob/abcdef01/docs/a.md");
  await user.click(screen.getByRole("button", { name: "Up one level" }));
  await user.click(await screen.findByRole("button", { name: "Reference docs in composer" }));
  expect(onReference).toHaveBeenCalledWith("docs", "https://scion.opencsg.com/acme/demo/tree/abcdef01/docs");
});

it("browses a remote snapshot, resets the path on branch change and labels partial previews", async () => {
  const { user, t } = await openDocs({ "a.md": { content: "remote file", truncated: true } });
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

it("renders GFM by default and switches to the unchanged source without rereading the file", async () => {
  const content = [
    "# 交付报告",
    "",
    "| 项目 | 内容 |",
    "| --- | --- |",
    "| 交付路径 | `docs/report.md` |",
    "",
    "> **证据标记**",
    "",
    "1. [上级说明](../README.md)",
    "",
    "```sh",
    "scn issue list",
    "```",
  ].join("\n");
  const { user, t } = await openDocs({ "report.MARKDOWN": { content, truncated: true } });
  await user.click(await screen.findByRole("button", { name: "report.MARKDOWN" }));
  expect(await screen.findByRole("heading", { level: 1, name: "交付报告" })).toBeVisible();
  expect(screen.getByRole("columnheader", { name: "项目" })).toBeVisible();
  expect(screen.getByRole("cell", { name: "docs/report.md" })).toBeVisible();
  expect(screen.getByText("证据标记", { selector: "blockquote strong" })).toBeVisible();
  expect(screen.getByRole("link", { name: "上级说明" })).toHaveAttribute(
    "href",
    "https://scion.opencsg.com/acme/demo/blob/abcdef01/README.md",
  );
  expect(screen.getByText("scn issue list", { selector: "pre code" })).toBeVisible();
  const reads = vi.mocked(scionBrowse).mock.calls.length;
  await user.click(screen.getByRole("radio", { name: "源码" }));
  expect(screen.getByText(/# 交付报告/, { selector: "pre" }).textContent).toBe(content);
  expect(screen.getByText(t("scionTruncated"))).toBeVisible();
  await user.click(screen.getByRole("radio", { name: "预览" }));
  expect(screen.getByRole("table")).toBeVisible();
  expect(scionBrowse).toHaveBeenCalledTimes(reads);
});

it("keeps repository markup inert and leaves plain text, empty and binary files out of preview mode", async () => {
  const { user, t } = await openDocs(
    {
      "a.md": {
        content: "# Intro\n\n<style>body{display:none}</style>\n\n[bad](javascript:alert)\n\n![chart](chart.png)",
      },
      "a.txt": { content: "# Plain text" },
      "empty.md": { content: "" },
      "binary.md": { content: null, binary: true },
    },
    "en",
  );
  await user.click(await screen.findByRole("button", { name: "a.md" }));
  const article = await screen.findByRole("article");
  expect(article.querySelector("img, style, script")).toBeNull();
  expect(screen.getByText("bad")).not.toHaveAttribute("href");
  expect(screen.getByRole("link", { name: "chart" })).toHaveAttribute("rel", "noopener noreferrer");
  await user.click(screen.getByRole("radio", { name: "Code" }));
  await user.click(screen.getByRole("button", { name: "Up one level" }));
  for (const [name, expected] of [
    ["a.txt", "# Plain text"],
    ["empty.md", t("resourcesWorkspaceEmptyFile")],
    ["binary.md", t("scionBinary")],
  ] as const) {
    await user.click(await screen.findByRole("button", { name }));
    expect(await screen.findByText(expected)).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Preview" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Up one level" }));
  }
  await user.click(await screen.findByRole("button", { name: "a.md" }));
  expect(await screen.findByRole("heading", { name: "Intro" })).toBeVisible();
});

it("uses the Drive SVG and format label without changing the file button name", async () => {
  await openDocs({ "budget.CSV": {}, "report.pdf": {}, "README.md": {} });
  for (const [name, label, icon] of [
    ["budget.CSV", "CSV", csvIcon],
    ["report.pdf", "PDF", pdfIcon],
    ["README.md", "MD", mdIcon],
  ]) {
    const file = await screen.findByRole("button", { name });
    expect(within(file).getByText(label)).toBeInTheDocument();
    expect(file.querySelector('img[alt=""]')).toHaveAttribute("src", icon);
  }
});

it("links the short repository name to the active Scion view and places hints below the actions", async () => {
  const t = createTranslator("zh");
  const user = userEvent.setup();
  const refresh = vi.fn();
  const href = "https://scion.opencsg.com/acme/team/demo/issues";
  render(
    <ScionContext.Provider
      value={{ cite: vi.fn(), selected: () => false, binary: () => undefined, receipt: () => null }}
    >
      <ScionHeader repo="acme/team/demo" href={href} t={t} busy={false} onRefresh={refresh} />
    </ScionContext.Provider>,
  );
  const link = screen.getByRole("link", { name: t("scionOpenMenu") });
  expect(link).toHaveTextContent("demo");
  expect(link).toHaveAttribute("href", href);
  const button = screen.getByRole("button", { name: t("scionRefresh") });
  await user.hover(button);
  const hint = await screen.findByRole("tooltip");
  expect(hint.closest("[data-side]")).toHaveAttribute("data-side", "bottom");
  await user.click(button);
  expect(refresh).toHaveBeenCalledTimes(1);
});
