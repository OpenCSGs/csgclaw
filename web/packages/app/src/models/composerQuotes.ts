/**
 * Quoted excerpts attached to the composer, shown as chips above the editor.
 *
 * A quote is a snapshot taken at the moment the user clicked: later streaming,
 * collapsing or editing of the source message must not change what was quoted.
 * The list itself is composer state, not part of the persisted draft (#1064).
 */

import { messageQuoteLimit, normalizeSelectionText, quotePreviewText, truncateSelectionText } from "./messageSelection";

export type QuoteChip = {
  id: string;
  /** Source message, kept for callers that want to link back or dedupe. */
  messageID: string;
  /** Author and clock time as displayed on the source message; may be empty. */
  author: string;
  time: string;
  /** Quoted text, capped so one selection cannot flood the outgoing message. */
  text: string;
  /** Single line for the chip; the visual ellipsis is CSS's job. */
  preview: string;
};

export type QuoteSource = {
  text: string;
  messageID: string;
  author?: string;
  time?: string;
};

let sequence = 0;

function nextQuoteChipID(): string {
  sequence += 1;
  return `quote-${Date.now().toString(36)}-${sequence}`;
}

export function createQuoteChip(source: QuoteSource, limit = messageQuoteLimit): QuoteChip | null {
  const text = truncateSelectionText(normalizeSelectionText(source.text), limit).text;
  if (!text) return null;
  return {
    id: nextQuoteChipID(),
    messageID: source.messageID,
    author: (source.author ?? "").trim(),
    time: (source.time ?? "").trim(),
    text,
    preview: quotePreviewText(text),
  };
}

/**
 * Chips stack newest-first, as in the demo. Quoting the exact same excerpt
 * twice is a no-op rather than a duplicate line.
 */
export function appendQuoteChip(chips: readonly QuoteChip[], chip: QuoteChip): QuoteChip[] {
  if (chips.some((current) => current.messageID === chip.messageID && current.text === chip.text)) {
    return [...chips];
  }
  return [chip, ...chips];
}

export function removeQuoteChip(chips: readonly QuoteChip[], id: string): QuoteChip[] {
  return chips.filter((chip) => chip.id !== id);
}

/**
 * Quoted context prepended to the outgoing message.
 *
 * The send API has no structured quote field today, so the excerpts travel as a
 * Markdown blockquote ahead of the user's own text, each one attributed to its
 * source. This is the single seam to change when a payload-level field exists:
 * everything before it already works on structured chips, and nothing about the
 * editor depends on this format.
 */
export function quoteContextText(chips: readonly QuoteChip[]): string {
  return chips
    .slice()
    .reverse()
    .map((chip) => {
      const source = [chip.author, chip.time].filter(Boolean).join(" · ");
      const body = chip.text
        .split("\n")
        .map((line) => (line ? `> ${line}` : ">"))
        .join("\n");
      return source ? `> ${source}\n${body}` : body;
    })
    .join("\n\n");
}

export function withQuoteContext(content: string, context: string): string {
  if (!context) return content;
  const trimmed = content.trim();
  return trimmed ? `${context}\n\n${trimmed}` : context;
}
