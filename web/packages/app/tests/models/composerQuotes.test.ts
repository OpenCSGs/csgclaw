import { beforeEach, describe, expect, it } from "vitest";
import {
  appendQuoteChip,
  canQuoteMore,
  composerQuoteMaxChips,
  composerQuoteTotalLimit,
  createQuoteChip,
  quoteContextText,
  quoteTextLength,
  removeQuoteChip,
  withQuoteContext,
  type QuoteChip,
} from "@/models/composerQuotes";

function chip(text: string, messageID = "m1", author = "Manager", time = "22:02"): QuoteChip {
  const created = createQuoteChip({ text, messageID, author, time });
  if (!created) throw new Error("expected a chip");
  return created;
}

describe("createQuoteChip", () => {
  it("keeps the snapshot and builds a one-line preview", () => {
    const created = chip("first line\nsecond line");
    expect(created.text).toBe("first line\nsecond line");
    expect(created.preview).toBe("first line second line");
    expect(created.author).toBe("Manager");
    expect(created.time).toBe("22:02");
  });

  it("trims attribution and tolerates its absence", () => {
    const created = createQuoteChip({ text: "hi", messageID: "m1", author: "  ", time: "  " });
    expect(created?.author).toBe("");
    expect(created?.time).toBe("");
  });

  it("caps a very long selection", () => {
    const created = createQuoteChip({ text: "x".repeat(2100), messageID: "m1" }, 100);
    expect(created?.text.length).toBeLessThanOrEqual(101);
    expect(created?.text.endsWith("…")).toBe(true);
  });

  it("rejects an empty selection", () => {
    expect(createQuoteChip({ text: "   ", messageID: "m1" })).toBeNull();
  });

  it("gives every chip a distinct id", () => {
    expect(chip("a").id).not.toBe(chip("a").id);
  });
});

describe("appendQuoteChip", () => {
  it("stacks newest first", () => {
    const first = chip("first");
    const second = chip("second");
    expect(appendQuoteChip([first], second).map((item) => item.text)).toEqual(["second", "first"]);
  });

  it("keeps the same excerpt quoted twice as two chips", () => {
    // The demo shows two identical quotes stacked; identity is the id, not the text.
    const first = chip("same");
    const second = chip("same");
    const chips = appendQuoteChip([first], second);
    expect(chips).toEqual([second, first]);
    expect(chips[0].id).not.toBe(chips[1].id);
  });

  it("keeps two different excerpts from one message", () => {
    const chips = appendQuoteChip([chip("first")], chip("second"));
    expect(chips).toHaveLength(2);
  });

  it("stops accepting chips at the cap and keeps the ones already there", () => {
    const full = Array.from({ length: composerQuoteMaxChips }, (_, index) => chip(`excerpt ${index}`));
    const result = appendQuoteChip(full, chip("one too many"));
    expect(result).toBe(full);
    expect(result).toHaveLength(composerQuoteMaxChips);
    expect(canQuoteMore(full, "one too many")).toBe(false);
  });

  it("accepts a quote that exactly fills the total and rejects one char more", () => {
    const filled = Array.from({ length: 9 }, () => chip("x".repeat(2000)));
    expect(quoteTextLength(filled)).toBe(18000);
    const fits = chip("x".repeat(2000));
    expect(canQuoteMore(filled, fits.text)).toBe(true);

    const withFits = appendQuoteChip(filled, fits);
    expect(withFits).toHaveLength(composerQuoteMaxChips);
    expect(quoteTextLength(withFits)).toBe(composerQuoteTotalLimit);
    expect(appendQuoteChip(withFits, chip("x"))).toBe(withFits);
  });

  it("stops on total length even when the chip count still has room", () => {
    // Built directly: a single selection is capped at 2000, but the guard must
    // not depend on that staying true.
    const heavy: QuoteChip[] = Array.from({ length: 5 }, () => ({ ...chip("seed"), text: "x".repeat(5000) }));
    expect(quoteTextLength(heavy)).toBe(25000);
    expect(canQuoteMore(heavy, "x")).toBe(false);
    expect(appendQuoteChip(heavy, chip("x"))).toBe(heavy);
  });
});

describe("removeQuoteChip", () => {
  it("drops only the requested chip", () => {
    const keep = chip("keep");
    const drop = chip("drop");
    expect(removeQuoteChip([keep, drop], drop.id)).toEqual([keep]);
  });
});

describe("quoteContextText", () => {
  it("attributes a single quote", () => {
    expect(quoteContextText([chip("hello")])).toBe("> Manager · 22:02\n> hello");
  });

  it("omits attribution when the source is unknown", () => {
    const created = createQuoteChip({ text: "hello", messageID: "m1" })!;
    expect(quoteContextText([created])).toBe("> hello");
  });

  it("quotes every line of a multi-line excerpt", () => {
    expect(quoteContextText([chip("one\n\ntwo")])).toBe("> Manager · 22:02\n> one\n>\n> two");
  });

  it("writes the oldest quote first, matching reading order", () => {
    const chips: QuoteChip[] = [chip("newer"), chip("older")];
    expect(quoteContextText(chips).split("\n\n")).toHaveLength(2);
    expect(quoteContextText(chips).indexOf("older")).toBeLessThan(quoteContextText(chips).indexOf("newer"));
  });

  it("is empty without chips", () => {
    expect(quoteContextText([])).toBe("");
  });
});

describe("withQuoteContext", () => {
  let context = "";
  beforeEach(() => {
    context = quoteContextText([chip("hello")]);
  });

  it("puts the quote above the user's own text", () => {
    expect(withQuoteContext("my message", context)).toBe(`${context}\n\nmy message`);
  });

  it("returns the text untouched without quotes", () => {
    expect(withQuoteContext("my message", "")).toBe("my message");
  });

  it("returns just the quote when the text is blank", () => {
    expect(withQuoteContext("   ", context)).toBe(context);
  });
});
