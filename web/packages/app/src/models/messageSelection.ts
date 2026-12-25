/**
 * Helpers for the in-message "quote / copy" menu.
 *
 * Two independent halves, both framework-free so they can be table-tested:
 * - text: turn a DOM Range inside a rendered message into plain text.
 * - geometry: place a menu next to a selection inside a scroll container
 *   without using fixed positioning, so the menu scrolls with the text.
 */

import { mentionMarkupPattern } from "@/components/business/MessageContent/mentions";

export const messageContentSelector = ".message-content";

/**
 * Owned by the message row rendered in ConversationMessageList. Kept here so the
 * two DOM contracts the menu depends on are declared in one place.
 */
export const messageRowSelector = "[data-message-id]";

/** Upper bound for a single quote so one selection cannot flood the draft. */
export const messageQuoteLimit = 2000;

const scionReferencePattern = /<scion_ref>([^<]*)<\/scion_ref>/g;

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

// Keep the original outside the selectable DOM. The wrapper survives the
// transition between a streaming body and the measured collapse component.
const messageSources = new WeakMap<HTMLElement, string>();

export function bindMessageSource(element: HTMLElement | null, source: string) {
  if (element) messageSources.set(element, source);
}

export function sourceSelection(range: Range): string | undefined {
  const node = range.commonAncestorContainer;
  const body = (node instanceof Element ? node : node.parentElement)?.closest(messageContentSelector);
  const wrapper = body?.closest<HTMLElement>("[data-agent-report]");
  if (!body || !wrapper) return;
  const source = messageSources.get(wrapper);
  if (source === undefined) return;

  const before = document.createRange();
  before.selectNodeContents(body);
  before.setEnd(range.startContainer, range.startOffset);
  const after = document.createRange();
  after.selectNodeContents(body);
  after.setStart(range.endContainer, range.endOffset);
  const selected = range.toString();
  // Only an exact full range owns the whole source. Outside spaces can be
  // deliberately unselected, even when the selection contains every word.
  const prefix = before.toString();
  const suffix = after.toString();
  if (!prefix && !suffix) return source;
  if (body.textContent === source) return selected;
  // Marked emits separator newlines around block elements.
  if (/^\n*$/.test(prefix) && /^\n*$/.test(suffix) && !source.startsWith("\n") && !source.endsWith("\n")) return source;

  // Markdown may omit list markers, table separators or emphasis between
  // the endpoints. Locate the visible text runs in reading order.
  const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
  const mentions = Array.from(source.matchAll(mentionMarkupPattern));
  const scionReferences = Array.from(source.matchAll(scionReferencePattern), (match) => {
    let label = "";
    try {
      const reference = JSON.parse(match[1]) as { label?: unknown } | null;
      label = String(reference?.label ?? "");
    } catch {
      // An unrenderable reference stays in the source; it has no anchor to map.
    }
    const index = match.index ?? 0;
    return { index, end: index + match[0].length, label };
  });
  let cursor = 0;
  let start: number | undefined;
  let end: number | undefined;
  for (let text = walker.nextNode(); text; text = walker.nextNode()) {
    const value = text.textContent ?? "";
    if (!value.trim() && text.parentElement?.closest("pre") == null) continue;
    const scionAnchor = text.parentElement?.closest<HTMLElement>(".message-scion-reference");
    const scion = scionAnchor && scionReferences.find((ref) => ref.index >= cursor && `#${ref.label}` === value);
    if (scion && scionAnchor) {
      // A reference is one atomic visible label. Even a selection that starts or
      // ends inside the link must copy the complete original tag.
      cursor = scion.end;
      if (!range.intersectsNode(scionAnchor)) continue;
      start ??= scion.index;
      end = scion.end;
      continue;
    }
    const userID = text.parentElement?.closest<HTMLElement>(".message-mention")?.dataset.userId;
    const mention = userID && mentions.find((m) => m.index >= cursor && m[1] === userID && "@" + m[2] === value);
    const offset = source.indexOf(value, cursor);
    // A displayed @name can be a literal or a rendered <at> tag.
    if (mention && (offset < 0 || mention.index < offset)) {
      const from = mention.index;
      cursor = from + mention[0].length;
      if (!range.intersectsNode(text)) continue;
      const name = from + mention[0].indexOf(">") + 1;
      start ??= text === range.startContainer && range.startOffset > 0 ? name + range.startOffset - 1 : from;
      end = text === range.endContainer && range.endOffset < value.length ? name + range.endOffset - 1 : cursor;
      continue;
    }
    if (offset < 0) continue;
    cursor = offset + value.length;
    if (!range.intersectsNode(text)) continue;
    start ??= offset + (text === range.startContainer ? range.startOffset : 0);
    end = offset + (text === range.endContainer ? range.endOffset : value.length);
  }
  return start !== undefined && end !== undefined ? source.slice(start, end) : selected;
}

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

/** One-line preview for a quote chip. CSS owns the visual ellipsis. */
export function quotePreviewText(text: string): string {
  return normalizeSelectionText(text).replace(/\s+/g, " ").trim();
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
  // Right edges line up with the selection, as in the demo; a short word would
  // otherwise push the menu over the middle of the sentence it quotes.
  const anchoredLeft = anchorLeft + anchor.width - menu.width;
  const maxLeft = Math.max(visibleLeft, visibleRight - menu.width);

  return {
    left: Math.round(clamp(anchoredLeft, visibleLeft, maxLeft)),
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

  // Report line wrappers already have literal separators. Treating them as
  // paragraphs would double single line breaks in quoted excerpts.
  const paragraph = paragraphTags.has(tag) && !element?.hasAttribute("data-report-line");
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
