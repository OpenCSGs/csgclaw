import { describe, expect, it } from "vitest";
import {
  messageQuoteLimit,
  normalizeSelectionText,
  plainTextFromFragment,
  quoteBlockText,
  quoteDraftText,
  quoteInsertionText,
  selectionMenuLayout,
  selectionMessageBody,
  selectionRangeText,
  selectionVisibleInContainer,
  truncateSelectionText,
} from "@/models/messageSelection";

function fragmentFrom(html: string): DocumentFragment {
  const template = document.createElement("template");
  template.innerHTML = html;
  return template.content;
}

describe("message selection text", () => {
  it("keeps block boundaries as paragraph gaps", () => {
    expect(plainTextFromFragment(fragmentFrom("<p>first</p><p>second</p>"))).toBe("first\n\nsecond");
  });

  it("keeps list items on separate lines", () => {
    expect(plainTextFromFragment(fragmentFrom("<ul><li>one</li><li>two</li></ul>"))).toBe("one\ntwo");
  });

  it("preserves code block indentation and line breaks", () => {
    const html = "<pre><code>if (ok) {\n  run();\n}</code></pre>";
    expect(plainTextFromFragment(fragmentFrom(html))).toBe("if (ok) {\n  run();\n}");
  });

  it("separates table cells with tabs and rows with breaks", () => {
    const html = "<table><tbody><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></tbody></table>";
    expect(plainTextFromFragment(fragmentFrom(html))).toBe("a\tb\nc\td");
  });

  it("drops decoration-only nodes such as diagrams and icons", () => {
    expect(plainTextFromFragment(fragmentFrom("<p>keep<svg><text>drop</text></svg></p>"))).toBe("keep");
  });

  it("turns br into a line break", () => {
    expect(plainTextFromFragment(fragmentFrom("a<br>b"))).toBe("a\nb");
  });

  it("drops citation chips because their label is a document title, not the text", () => {
    const html = '<p>see <button data-citation-id="1">Guide.pdf</button> for details</p>';
    expect(plainTextFromFragment(fragmentFrom(html))).toBe("see for details");
  });

  it("turns a horizontal rule into a paragraph gap", () => {
    expect(plainTextFromFragment(fragmentFrom("<p>a</p><hr><p>b</p>"))).toBe("a\n\nb");
  });

  it("reads a live range", () => {
    const host = document.createElement("div");
    host.innerHTML = "<p>alpha</p><p>beta</p>";
    document.body.append(host);
    const range = document.createRange();
    range.setStart(host.firstElementChild!.firstChild!, 0);
    range.setEnd(host.lastElementChild!.firstChild!, 4);
    expect(selectionRangeText(range)).toBe("alpha\n\nbeta");
    host.remove();
  });
});

describe("normalizeSelectionText", () => {
  it("removes zero-width characters and normalizes newlines", () => {
    expect(normalizeSelectionText("a\r\n\u200bb\u00a0c")).toBe("a\nb c");
  });

  it("trims line ends and collapses blank runs", () => {
    expect(normalizeSelectionText("  a  \n\n\n\n  b  ")).toBe("a\n\n  b");
  });

  it("returns an empty string for whitespace-only selections", () => {
    expect(normalizeSelectionText(" \n\t \u200b ")).toBe("");
  });
});

describe("truncateSelectionText", () => {
  it("leaves short selections untouched", () => {
    expect(truncateSelectionText("short", 10)).toEqual({ text: "short", truncated: false });
  });

  it("marks long selections and appends an ellipsis", () => {
    expect(truncateSelectionText("abcdefghij", 4)).toEqual({ text: "abcd…", truncated: true });
  });

  it("never splits a surrogate pair", () => {
    // "😀" is two UTF-16 code units; cutting at 1 must not leave half of it.
    expect(truncateSelectionText("😀abcdef", 1).text).toBe("…");
  });
});

describe("quoteBlockText", () => {
  it("prefixes every line and keeps blank lines inside the quote", () => {
    expect(quoteBlockText("one\n\ntwo")).toBe("> one\n>\n> two");
  });

  it("ignores whitespace-only selections", () => {
    expect(quoteBlockText("   ")).toBe("");
  });
});

describe("quoteInsertionText", () => {
  it("starts an empty draft with the quote", () => {
    expect(quoteInsertionText("", "> hi")).toBe("> hi\n\n");
  });

  it("keeps a blank line after existing text", () => {
    expect(quoteInsertionText("draft", "> hi")).toBe("\n\n> hi\n\n");
    expect(quoteInsertionText("draft\n", "> hi")).toBe("\n> hi\n\n");
    expect(quoteInsertionText("draft\n\n", "> hi")).toBe("> hi\n\n");
  });

  it("inserts nothing for an empty block", () => {
    expect(quoteInsertionText("draft", "")).toBe("");
  });
});

describe("quoteDraftText", () => {
  it("appends the quote below an existing draft", () => {
    expect(quoteDraftText("hello", "draft")).toBe("\n\n> hello\n\n");
  });

  it("truncates a selection that is too long to quote", () => {
    const draft = quoteDraftText("x".repeat(messageQuoteLimit + 50), "");
    expect(draft).toContain("…");
    expect(draft.length).toBeLessThan(messageQuoteLimit + 20);
  });
});

describe("selectionMenuLayout", () => {
  const container = { top: 100, left: 40, width: 600, height: 400, scrollTop: 0, scrollLeft: 0 };
  const menu = { width: 120, height: 36 };

  it("sits above the selection when there is room", () => {
    const layout = selectionMenuLayout({ anchor: { top: 300, left: 200, width: 80, height: 18 }, container, menu });
    expect(layout).toEqual({ left: 140, top: 156, side: "above" });
  });

  it("flips below when the selection is near the top of the list", () => {
    const layout = selectionMenuLayout({ anchor: { top: 110, left: 200, width: 80, height: 18 }, container, menu });
    expect(layout).toEqual({ left: 140, top: 36, side: "below" });
  });

  it("clamps to the container edges instead of overflowing", () => {
    const left = selectionMenuLayout({ anchor: { top: 300, left: 42, width: 10, height: 18 }, container, menu });
    expect(left.left).toBe(6);

    const right = selectionMenuLayout({ anchor: { top: 300, left: 630, width: 10, height: 18 }, container, menu });
    expect(right.left).toBe(474);
  });

  it("accounts for scroll offset so the menu tracks the content", () => {
    const scrolled = { ...container, scrollTop: 500 };
    const layout = selectionMenuLayout({
      anchor: { top: 300, left: 200, width: 80, height: 18 },
      container: scrolled,
      menu,
    });
    expect(layout.top).toBe(656);
  });
});

describe("selectionVisibleInContainer", () => {
  const container = { top: 100, left: 40, width: 600, height: 400, scrollTop: 0, scrollLeft: 0 };

  it("detects a selection that scrolled out of view", () => {
    expect(selectionVisibleInContainer({ top: 60, left: 0, width: 10, height: 10 }, container)).toBe(false);
    expect(selectionVisibleInContainer({ top: 520, left: 0, width: 10, height: 10 }, container)).toBe(false);
  });

  it("keeps a partially visible selection", () => {
    expect(selectionVisibleInContainer({ top: 110, left: 0, width: 10, height: 10 }, container)).toBe(true);
  });
});

describe("selectionMessageBody", () => {
  it("finds the rendered body that owns the selection", () => {
    const list = document.createElement("section");
    list.innerHTML = '<div class="message-row"><div class="message-content"><p id="hit">text</p></div></div>';
    const hit = list.querySelector("#hit")!;
    expect(selectionMessageBody(hit.firstChild, list)).toBe(list.querySelector(".message-content"));
  });

  it("ignores nodes outside the list or outside a message body", () => {
    const list = document.createElement("section");
    list.innerHTML = '<div class="message-row"><p id="bare">text</p></div>';
    expect(selectionMessageBody(list.querySelector("#bare")!.firstChild, list)).toBeNull();
    expect(selectionMessageBody(document.body, list)).toBeNull();
  });
});
