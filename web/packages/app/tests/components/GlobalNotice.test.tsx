import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { GlobalNoticeProvider, useGlobalNotice } from "@/components/ui";
import { styleRules } from "../helpers/styleRules";

function Harness() {
  const { showNotice } = useGlobalNotice();
  return (
    <button
      type="button"
      onClick={() =>
        showNotice({
          title: "Install Node.js first",
          message: "Install Node.js 24 LTS and try again.",
          closeLabel: "Close",
          tone: "warning",
        })
      }
    >
      Show notice
    </button>
  );
}

describe("GlobalNotice", () => {
  it("shows and dismisses an app-level warning", async () => {
    const user = userEvent.setup();
    render(
      <GlobalNoticeProvider>
        <Harness />
      </GlobalNoticeProvider>,
    );

    await user.click(screen.getByRole("button", { name: "Show notice" }));
    expect(screen.getByText("Install Node.js first")).toBeInTheDocument();
    expect(screen.getByText("Install Node.js 24 LTS and try again.")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByText("Install Node.js first")).not.toBeInTheDocument();
  });

  it("runs undo once and keeps a replacement error open when the success toast closes", async () => {
    const user = userEvent.setup();
    const undo = vi.fn();
    function UndoExample() {
      const { showNotice } = useGlobalNotice();
      return (
        <button
          type="button"
          onClick={() =>
            showNotice({
              tone: "success",
              message: "Removed",
              closeLabel: "Close",
              action: {
                label: "Undo",
                onSelect: () => {
                  undo();
                  showNotice({ tone: "error", message: "Undo failed", closeLabel: "Close" });
                },
              },
            })
          }
        >
          Remove
        </button>
      );
    }
    render(
      <GlobalNoticeProvider>
        <UndoExample />
      </GlobalNoticeProvider>,
    );
    await user.click(screen.getByRole("button", { name: "Remove" }));
    expect(screen.getByText("Removed").closest("[data-global-notice]")).toHaveAttribute(
      "data-global-notice",
      "success",
    );
    await user.click(screen.getByRole("button", { name: "Undo" }));
    expect(undo).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Undo failed").closest("[data-global-notice]")).toHaveAttribute(
      "data-global-notice",
      "error",
    );
    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByText("Undo failed")).toBeNull();
  });

  it("stays below the desktop titlebar and out of its drag region", () => {
    const source = readFileSync(resolve("../csgclaw-ui/src/components/GlobalNotice/GlobalNotice.module.css"), "utf8");
    const viewport = styleRules(source).find((rule) => rule.selectorText === ".global-notice-viewport");
    const top = viewport?.style.getPropertyValue("top") ?? "";

    expect(top).toContain("--app-overlay-top-inset");
    expect(top).toMatch(/20px\s*\+/);
    expect(top).toMatch(/--app-overlay-top-inset,\s*0px\)/);
    expect(source).toMatch(/\.global-notice-viewport\s*\{[^}]*-webkit-app-region:\s*no-drag/);
  });

  it("keeps the notice clear of right-aligned workspace notices", () => {
    const source = readFileSync(resolve("../csgclaw-ui/src/components/GlobalNotice/GlobalNotice.module.css"), "utf8");
    const tokens = readFileSync(resolve("src/shared/styles/tokens.css"), "utf8");
    const viewport = styleRules(source).find((rule) => rule.selectorText === ".global-notice-viewport");

    expect(viewport?.style.getPropertyValue("width")).toContain("--global-notice-right-reserve");
    expect(viewport?.style.getPropertyValue("transform")).toContain("--global-notice-right-reserve");
    expect(source).toMatch(/--global-notice-right-reserve:\s*var\(\s*--csgclaw-ui-app-notice-right-reserve,/);
    expect(source).toMatch(/var\(--app-notice-right-reserve,\s*0px\)/);
    expect(tokens).toMatch(
      /:root:has\(\[data-app-top-notice\]\)\s*\{\s*--app-notice-right-reserve:\s*clamp\(0px,\s*calc\(1504px - 100vw\),\s*492px\)/,
    );
    expect(
      readFileSync(resolve("src/pages/WorkspacePage/components/AuthLoginNotice/AuthLoginNotice.tsx"), "utf8"),
    ).toContain("data-app-top-notice");
    expect(
      readFileSync(resolve("src/pages/WorkspacePage/components/OutdatedDataNotice/OutdatedDataNotice.tsx"), "utf8"),
    ).toContain("data-app-top-notice");
  });
});
