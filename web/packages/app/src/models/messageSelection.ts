/**
 * Helpers for the in-message "quote / copy" menu.
 *
 * Two independent halves, both framework-free so they can be table-tested:
 * - text: turn a DOM Range inside a rendered message into plain text, and turn
 *   that text into the Markdown quote block the composer will hold.
 * - geometry: place a menu next to a selection inside a scroll container
 *   without using fixed positioning, so the menu scrolls with the text.
 */

export const messageContentSelector = ".message-content";

/**
 * Owned by the message row rendered in ConversationMessageList. Kept here so the
 * two DOM contracts the menu depends on are declared in one place.
 */
export const messageRowSelector = "[data-message-id]";

/** Upper bound for a single quote so one selection cannot flood the draft. */
export const messageQuoteLimit = 2000;

const paragraphTags = new Set([
  "ADDRESS",
  "ARTICLE",
  "ASIDE",
  "BLOCKQUOTE",
  "DIV",
  "FIGURE",
  "FOOTER",
  "H1",
  "H2",
  "H3",
  "H4",
  "H5",
  "H6",
  "HEADER",
  "OL",
  "P",
  "PRE",
  "SECTION",
  "TABLE",
  "UL",
]);

const lineTags = new Set(["DD", "DL", "DT", "LI", "TR"]);

const ignoredTags = new Set(["SCRIPT", "STYLE", "SVG", "TEMPLATE", "TEXTAREA", "IMG"]);

type TextToken =
  | { kind: "text"; value: string }
  | { kind: "whitespace"; value: string }
  | { kind: "break"; count: 1 | 2 }
  | { kind: "tab" };

/**
 * Plain text of a rendered Range. Block elements become line breaks, table
 * cells become tabs, and decoration-only nodes (icons, diagrams) are skipped so
 * copying a list or a code block stays readable.
 */
export function selectionRangeText(range: Range): string {
  return plainTextFromFragment(range.cloneContents());
}

export function plainTextFromFragment(fragment: DocumentFragment): string {
  const tokens: TextToken[] = [];
  appendNodeText(fragment, tokens, false);
  return normalizeSelectionText(joinTokens(tokens));
}

/** Collapse rendering artifacts but keep the author's own spacing intact. */
export function normalizeSelectionText(raw: string): string {
  return (
    raw
      .replace(/\r\n?/g, "\n")
      .replace(/\u00a0/g, " ")
      // Zero-width characters carry no meaning here and break copy/quote output.
      // Alternation (not a character class) keeps them out of a joined sequence.
      .replace(/\u200b|\u200c|\u200d|\ufeff/g, "")
      .split("\n")
      .map((line) => line.replace(/[ \t]+$/g, ""))
      .join("\n")
      .replace(/[ \t]+$/g, "")
      .replace(/\n{3,}/g, "\n\n")
      .trim()
  );
}

export type TruncatedSelection = { text: string; truncated: boolean };

export function truncateSelectionText(text: string, limit = messageQuoteLimit): TruncatedSelection {
  if (text.length <= limit) return { text, truncated: false };
  let cut = text.slice(0, limit);
  const last = cut.charCodeAt(cut.length - 1);
  // Do not split a surrogate pair in half; the result would render as a box.
  if (last >= 0xd800 && last <= 0xdbff) cut = cut.slice(0, -1);
  return { text: `${cut.trimEnd()}…`, truncated: true };
}

/** The nearest rendered message body that owns `node`, or null when outside. */
export function selectionMessageBody(node: Node | null, container: HTMLElement): HTMLElement | null {
  const element = node instanceof Element ? node : (node?.parentElement ?? null);
  const body = element?.closest<HTMLElement>(messageContentSelector) ?? null;
  if (!body || !container.contains(body)) return null;
  return body;
}

/**
 * A Markdown blockquote for the composer. The composer is plain text, so the
 * quote stays readable before sending and renders as a quote afterwards.
 *
 * Attribution (sender, time) is deliberately left out: the wording is still a
 * design decision, and this helper is the single place to add it later.
 */
export function quoteBlockText(text: string): string {
  const normalized = normalizeSelectionText(text);
  if (!normalized) return "";
  return normalized
    .split("\n")
    .map((line) => (line ? `> ${line}` : ">"))
    .join("\n");
}

/**
 * What to insert given the current draft. Keeps a blank line between existing
 * text and the quote, and leaves the caret on a fresh line so the user can
 * keep typing without deleting anything.
 */
export function quoteInsertionText(existingDraft: string, block: string): string {
  if (!block) return "";
  if (!existingDraft.trim()) return `${block}\n\n`;
  if (existingDraft.endsWith("\n\n")) return `${block}\n\n`;
  if (existingDraft.endsWith("\n")) return `\n${block}\n\n`;
  return `\n\n${block}\n\n`;
}

/** Full text to insert when the user quotes `selectionText` into `existingDraft`. */
export function quoteDraftText(selectionText: string, existingDraft: string): string {
  return quoteInsertionText(existingDraft, quoteBlockText(truncateSelectionText(selectionText).text));
}

export type SelectionRect = {
  top: number;
  left: number;
  width: number;
  height: number;
};

export type SelectionMenuAnchor = {
  /** Selection rectangle in viewport coordinates. */
  anchor: SelectionRect;
  container: {
    top: number;
    left: number;
    width: number;
    height: number;
    scrollTop: number;
    scrollLeft: number;
  };
  menu: { width: number; height: number };
  gap?: number;
  inset?: number;
};

export type SelectionMenuLayout = {
  /** Offsets in the container's content coordinate space. */
  left: number;
  top: number;
  side: "above" | "below";
};

/**
 * Place the menu above the selection, flip below when there is no room, and
 * clamp it inside the visible part of the scroll container. The result is a
 * content-space offset, so the menu sticks to the sentence while scrolling.
 */
export function selectionMenuLayout({
  anchor,
  container,
  menu,
  gap = 8,
  inset = 6,
}: SelectionMenuAnchor): SelectionMenuLayout {
  const anchorTop = anchor.top - container.top + container.scrollTop;
  const anchorLeft = anchor.left - container.left + container.scrollLeft;
  const visibleTop = container.scrollTop + inset;
  const visibleBottom = container.scrollTop + container.height - inset;
  const visibleLeft = container.scrollLeft + inset;
  const visibleRight = container.scrollLeft + container.width - inset;

  const above = anchorTop - gap - menu.height;
  const below = anchorTop + anchor.height + gap;
  const side: SelectionMenuLayout["side"] = above >= visibleTop ? "above" : "below";
  const rawTop = side === "above" ? above : below;
  const maxTop = Math.max(visibleTop, visibleBottom - menu.height);
  const centeredLeft = anchorLeft + anchor.width / 2 - menu.width / 2;
  const maxLeft = Math.max(visibleLeft, visibleRight - menu.width);

  return {
    left: Math.round(clamp(centeredLeft, visibleLeft, maxLeft)),
    top: Math.round(clamp(rawTop, visibleTop, maxTop)),
    side,
  };
}

/** True when the selection has scrolled out of the visible part of the list. */
export function selectionVisibleInContainer(
  anchor: SelectionRect,
  container: SelectionMenuAnchor["container"],
  inset = 0,
): boolean {
  const top = anchor.top - container.top;
  const bottom = top + anchor.height;
  return bottom > inset && top < container.height - inset;
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max);
}

function appendNodeText(node: Node, tokens: TextToken[], preserveWhitespace: boolean): void {
  if (node.nodeType === Node.TEXT_NODE) {
    const value = node.nodeValue ?? "";
    if (value) tokens.push({ kind: preserveWhitespace ? "whitespace" : "text", value });
    return;
  }
  if (node.nodeType !== Node.ELEMENT_NODE && node.nodeType !== Node.DOCUMENT_FRAGMENT_NODE) return;

  const element = node.nodeType === Node.ELEMENT_NODE ? (node as Element) : null;
  // SVG elements report a lower-case tagName; normalize so the skip list works.
  const tag = element ? element.tagName.toUpperCase() : "";
  // Citation chips are controls that happen to live inside the text; their
  // label is a document title, not something the author wrote here.
  if (element?.matches("button[data-citation-id]")) return;
  if (element && ignoredTags.has(tag)) return;
  if (tag === "BR") {
    tokens.push({ kind: "break", count: 1 });
    return;
  }
  if (tag === "HR") {
    tokens.push({ kind: "break", count: 2 });
    return;
  }

  const paragraph = paragraphTags.has(tag);
  const line = lineTags.has(tag);
  const preserve = preserveWhitespace || tag === "PRE" || tag === "CODE";
  if (paragraph) tokens.push({ kind: "break", count: 2 });
  if (line) tokens.push({ kind: "break", count: 1 });
  for (const child of Array.from(node.childNodes)) appendNodeText(child, tokens, preserve);
  if (tag === "TD" || tag === "TH") tokens.push({ kind: "tab" });
  if (paragraph) tokens.push({ kind: "break", count: 2 });
  if (line) tokens.push({ kind: "break", count: 1 });
}

/**
 * Adjacent breaks collapse into the strongest one, so `<p>a</p><p>b</p>` keeps a
 * paragraph gap while list items stay one per line. Outside code, runs of spaces
 * collapse and line-leading spaces are dropped, because HTML formatting puts them
 * there rather than the author.
 */
function joinTokens(tokens: readonly TextToken[]): string {
  let result = "";
  let pendingBreaks = 0;
  for (const token of tokens) {
    if (token.kind === "break") {
      pendingBreaks = Math.max(pendingBreaks, token.count);
      continue;
    }
    const atLineStart = !result || result.endsWith("\n");
    if (!result) {
      // Do not start the text with blank lines; leading padding is trimmed later.
      pendingBreaks = 0;
    } else if (pendingBreaks > 0) {
      result += "\n".repeat(pendingBreaks);
      pendingBreaks = 0;
    }
    if (token.kind === "tab") {
      // A cell separator is only meaningful between content, not at line start.
      if (result && !result.endsWith("\n")) result += "\t";
      continue;
    }
    if (token.kind === "whitespace") {
      result += token.value;
      continue;
    }
    const trimmed = atLineStart ? token.value.replace(/^[ \t]+/, "") : token.value;
    const collapsed = trimmed.replace(/ {2,}/g, " ");
    // Dropping a chip or an icon must not leave a double gap behind it.
    result += result.endsWith(" ") && collapsed.startsWith(" ") ? collapsed.replace(/^ +/, "") : collapsed;
  }
  return result;
}
