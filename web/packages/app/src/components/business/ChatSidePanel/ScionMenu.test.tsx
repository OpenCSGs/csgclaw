import { ScionContext } from "@/components/business/ScionContext";
import { useRef } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createTranslator } from "@/shared/i18n";
import { SCION_PAGE_TAB_ID } from "@/models/chatSidePanel";
import { BrowserTab } from "./BrowserTab";
import { ChatToolsToolbar } from "./ChatToolsToolbar";
import { useChatSidePanel } from "./useChatSidePanel";

const runtime = vi.hoisted(() => ({ desktop: false }));
vi.mock("@/shared/platform/runtime", () => ({ isDesktopRuntime: () => runtime.desktop }));

afterEach(() => {
  runtime.desktop = false;
});

const t = createTranslator("zh");
const projectURL = "https://scion.opencsg.com/jialu/demo-1208";
function Toolbar({ repo }: { repo?: string }) {
  const controller = useChatSidePanel("me", repo || "normal", false);
  const active = controller.state.tabs.find((tab) => tab.id === controller.state.activeID);
  return (
    <>
      <ChatToolsToolbar
        controller={controller}
        triggerRef={useRef<HTMLElement | null>(null)}
        hasRoomTasks
        scionRepository={repo}
        onActivity={() => {}}
        t={t}
      />
      <button onClick={() => controller.patch({ open: false })}>Collapse</button>
      <button onClick={() => controller.closeTab("tasks")}>Close issues</button>
      <button onClick={() => controller.openTab({ id: "new", kind: "new" })}>New tab</button>
      <output data-testid="tab-count">{controller.state.tabs.length}</output>
      <output data-testid="active-tab">{active ? JSON.stringify(active) : ""}</output>
    </>
  );
}

it("keeps native files and issues in the toolbar and opens the remaining Scion pages in new web tabs", async () => {
  const user = userEvent.setup();
  render(<Toolbar repo="user/jialu/demo-1208" />);
  for (const [key, id] of [
    ["scionFiles", "files"],
    ["scionTasks", "tasks"],
    ["scionReviews", "reviews"],
  ] as const) {
    const action = screen.getByRole("button", { name: t(key) });
    await user.click(action);
    expect(action).toHaveAttribute("aria-pressed", "true");
    expect(JSON.parse(screen.getByTestId("active-tab").textContent!)).toEqual({ id, kind: id });
  }
  await user.click(screen.getByRole("button", { name: t("scionWorkspaceMenu") }));
  expect(screen.queryByRole("menuitem", { name: t("scionFiles") })).not.toBeInTheDocument();
  expect(screen.queryByRole("menuitem", { name: t("scionIssues") })).not.toBeInTheDocument();
  for (const [key, path] of [
    ["scionHome", ""],
    ["scionIssueBoard", "/issues?view=board"],
    ["scionIssueEpics", "/issues?view=epics"],
    ["scionIssueGraph", "/issues?view=graph"],
    ["scionIssueWorkbench", "/issues/workbench"],
    ["scionReviews", "/reviews"],
    ["scionBranches", "/refs"],
    ["scionPipelines", "/pipelines"],
  ] as const) {
    const link = screen.getByRole("menuitem", { name: t(key) });
    expect(link).toHaveAttribute("href", projectURL + path);
    expect(link).toHaveAttribute("target", "_blank");
  }
});

it("reuses the native Scion tab in the desktop app", async () => {
  runtime.desktop = true;
  const user = userEvent.setup();
  render(<Toolbar repo="jialu/demo-1208" />);
  for (const [key, path] of [
    ["scionHome", ""],
    ["scionReviews", "/reviews"],
  ] as const) {
    await user.click(screen.getByRole("button", { name: t("scionWorkspaceMenu") }));
    await user.click(screen.getByRole("menuitem", { name: t(key) }));
    expect(JSON.parse(screen.getByTestId("active-tab").textContent!)).toEqual({
      id: SCION_PAGE_TAB_ID,
      kind: "browser",
      url: projectURL + path,
    });
    expect(screen.getByRole("button", { name: t("chatBrowser") })).toHaveAttribute("aria-pressed", "false");
  }
});

it("replaces an old Scion embed in the web app with an external link", () => {
  const view = render(<BrowserTab scionPage url={projectURL} active t={t} onNavigate={vi.fn()} onPopup={vi.fn()} />);
  expect(view.container.querySelector("iframe")).toBeNull();
  expect(screen.getByRole("link", { name: t("scionOpenMenu") })).toHaveAttribute("href", projectURL);
});

it("keeps normal room shortcuts", () => {
  render(<Toolbar />);
  expect(screen.queryByRole("button", { name: t("scionWorkspaceMenu") })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: t("scionReviews") })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: t("chatFiles") })).toBeVisible();
});

it("distinguishes workspace shortcuts from the Scion repository links", async () => {
  const user = userEvent.setup();
  render(
    <ScionContext.Provider
      value={{ cite: vi.fn(), selected: () => false, binary: () => undefined, receipt: () => null }}
    >
      <Toolbar repo="jialu/demo-1208" />
    </ScionContext.Provider>,
  );
  const issues = screen.getByRole("button", { name: t("scionTasks") });
  const files = screen.getByRole("button", { name: t("scionFiles") });
  expect(issues).toHaveTextContent("议题");
  expect(files).toHaveTextContent("文件");
  await user.click(issues);
  expect(issues).toBeVisible();
  expect(issues).toHaveAttribute("aria-pressed", "true");
  await user.click(files);
  expect(issues).toHaveAttribute("aria-pressed", "false");
  expect(files).toHaveAttribute("aria-pressed", "true");
  await user.click(files);
  expect(files).toHaveAttribute("aria-pressed", "false");
  await user.click(issues);
  expect(screen.getByTestId("tab-count")).toHaveTextContent("2");
  expect(JSON.parse(screen.getByTestId("active-tab").textContent!)).toEqual({ id: "tasks", kind: "tasks" });
  await user.click(screen.getByText("New tab"));
  expect(issues).toBeVisible();
  expect(files).toBeVisible();
  await user.click(screen.getByRole("button", { name: t("scionWorkspaceMenu") }));
  expect(screen.queryByRole("menuitem", { name: t("scionReviews") })).toBeNull();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: t("scionMoreTools") }));
  expect(screen.queryByRole("menuitem", { name: t("scionReviews") })).toBeNull();
  await user.keyboard("{Escape}");
  const reviews = screen.getByRole("button", { name: t("scionReviews") });
  await user.click(reviews);
  expect(reviews).toHaveAttribute("aria-pressed", "true");
  expect(JSON.parse(screen.getByTestId("active-tab").textContent!)).toEqual({ id: "reviews", kind: "reviews" });
});
