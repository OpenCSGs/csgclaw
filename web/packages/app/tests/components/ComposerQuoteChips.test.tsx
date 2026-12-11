import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { ComposerQuoteChips } from "@/components/business/ConversationPane/ComposerQuoteChips";
import { createQuoteChip, composerQuoteMaxChips, type QuoteChip } from "@/models/composerQuotes";

const t = createTranslator("en");

function chip(text: string, author = "Manager", time = "22:02"): QuoteChip {
  const created = createQuoteChip({ text, messageID: "m1", author, time });
  if (!created) throw new Error("expected a chip");
  return created;
}

describe("ComposerQuoteChips", () => {
  it("renders nothing when there is nothing quoted", () => {
    const { container } = render(<ComposerQuoteChips chips={[]} onRemove={() => {}} t={t} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows who said it, when, and a one-line preview", () => {
    render(<ComposerQuoteChips chips={[chip("first line\nsecond line")]} onRemove={() => {}} t={t} />);

    expect(screen.getByText("Manager")).toBeTruthy();
    expect(screen.getByText("· 22:02")).toBeTruthy();
    // The preview is flattened; wrapping is CSS's job, not the model's.
    expect(screen.getByText("first line second line")).toBeTruthy();
  });

  it("keeps the newest quote on top", () => {
    render(<ComposerQuoteChips chips={[chip("newer"), chip("older")]} onRemove={() => {}} t={t} />);

    const previews = screen.getAllByText(/newer|older/).map((node) => node.textContent);
    expect(previews).toEqual(["newer", "older"]);
  });

  it("removes a single quote by id", () => {
    const first = chip("first");
    const second = chip("second");
    const onRemove = vi.fn();
    render(<ComposerQuoteChips chips={[first, second]} onRemove={onRemove} t={t} />);

    fireEvent.click(screen.getAllByRole("button", { name: /remove quote/i })[0]);

    expect(onRemove).toHaveBeenCalledWith(first.id);
  });

  it("renders a full stack, one remove button per quote", () => {
    const chips = Array.from({ length: composerQuoteMaxChips }, (_, index) => chip(`excerpt ${index}`));
    render(<ComposerQuoteChips chips={chips} onRemove={() => {}} t={t} />);

    expect(screen.getAllByRole("button", { name: /remove quote/i })).toHaveLength(composerQuoteMaxChips);
    expect(screen.getByText("excerpt 0")).toBeTruthy();
    expect(screen.getByText(`excerpt ${composerQuoteMaxChips - 1}`)).toBeTruthy();
  });
});
