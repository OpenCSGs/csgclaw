import { mentionQueryBeforeCursor, mentionTokenSeparator } from "@/models/composer";

export type GuideMention = { start: number; end: number; query: string };

export function guideMentionAt(value: string, start: number, end = start): GuideMention | null {
  if (start !== end) return null;
  const query = mentionQueryBeforeCursor(value.slice(0, start));
  return query === null ? null : { start: start - query.length - 1, end: start, query };
}

export function insertGuideMention(value: string, mention: GuideMention, name: string) {
  const text = mentionTokenSeparator(value.slice(0, mention.start)) + `@${name} `;
  return {
    value: value.slice(0, mention.start) + text + value.slice(mention.end),
    caret: mention.start + text.length,
  };
}
