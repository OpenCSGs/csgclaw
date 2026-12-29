import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import type { ScionIssue } from "@/api/scionRooms";
import { ScionIssueList } from "./ScionIssueList";

describe("Scion issue references", () => {
  it("references an issue and its epic without opening the issue", async () => {
    const issue: ScionIssue = {
      number: 42,
      title: "Child",
      layer: 0,
      critical: false,
      state: "open",
      board_lane: "open",
    };
    const onReference = vi.fn();
    const onSelect = vi.fn();
    render(
      <ScionIssueList
        groups={new Map([["#10", [issue]]])}
        epicTitles={new Map([["#10", "Epic"]])}
        group="epic"
        t={createTranslator("en")}
        onSelect={onSelect}
        onReference={onReference}
      />,
    );
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Reference issue #42 in composer" }));
    expect(onReference).toHaveBeenCalledWith(issue);
    await user.click(screen.getByRole("button", { name: "Reference issue #10 in composer" }));
    expect(onReference).toHaveBeenCalledWith({ number: 10, title: "Epic" });
    expect(onSelect).not.toHaveBeenCalled();
  });
});
