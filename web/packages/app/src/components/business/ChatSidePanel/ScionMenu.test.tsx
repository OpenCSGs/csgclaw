import { useRef } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createTranslator } from "@/shared/i18n";
import { ChatToolsToolbar } from "./ChatToolsToolbar";
import { useChatSidePanel } from "./useChatSidePanel";

const t = createTranslator("zh");
function Toolbar({ repo }: { repo?: string }) {
  const controller = useChatSidePanel("me", repo || "normal", false);
  return (
    <ChatToolsToolbar
      controller={controller}
      triggerRef={useRef<HTMLElement | null>(null)}
      hasRoomTasks
      scionRepository={repo}
      onActivity={() => {}}
      t={t}
    />
  );
}
it("opens the room tools and links each Scion destination to this repository", async () => {
  const user = userEvent.setup();
  render(<Toolbar repo="user/jialu/demo-1208" />);
  for (const key of ["scionTasks", "scionFiles"] as const) {
    const action = screen.getByRole("button", { name: t(key) });
    await user.click(action);
    expect(action).toHaveAttribute("aria-pressed", "true");
  }
  await user.click(screen.getByRole("button", { name: t("scionOpenMenu") }));
  for (const [key, path] of [
    ["scionHome", ""],
    ["scionIssues", "/issues"],
    ["scionReviews", "/reviews"],
    ["scionBranches", "/refs"],
    ["scionPipelines", "/pipelines"],
  ] as const) {
    const link = await screen.findByRole("menuitem", { name: t(key) });
    expect(link).toHaveAttribute("href", "https://scion.opencsg.com/jialu/demo-1208" + path);
    expect(link).toHaveAttribute("target", "_blank");
  }
});
it("keeps normal room actions without Scion shortcuts", () => {
  render(<Toolbar />);
  expect(screen.queryByRole("button", { name: t("scionOpenMenu") })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: t("chatFiles") })).toBeVisible();
});
