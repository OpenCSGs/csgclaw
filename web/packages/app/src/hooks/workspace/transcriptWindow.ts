import type { fetchTranscriptPage } from "@/api/im";
import type { IMMessage } from "@/models/conversations";

type Page = NonNullable<Awaited<ReturnType<typeof fetchTranscriptPage>>>;
type ReadPage = (before: string, etag: string) => Promise<Page | null>;

export type TranscriptWindow = {
  // IDs are in confirmed server order. Page validators belong to the original exclusive cursor.
  ids: string[];
  pages: Map<string, Page>;
  hasOlder: boolean;
};

export function emptyTranscriptWindow(): TranscriptWindow {
  return { ids: [], pages: new Map(), hasOlder: false };
}

type WindowRead = { window: TranscriptWindow; messages: IMMessage[]; changed: boolean };

// A regular read stops at the previous head. A recovery read checks through the oldest
// displayed ID, reusing historical cursors wherever the server pages overlap them.
export async function readTranscriptWindow(
  previous: TranscriptWindow,
  older: boolean,
  recover: boolean,
  fetchPage: ReadPage,
): Promise<WindowRead | null> {
  const previousHead = previous.pages.get("");
  const floor = previous.ids[0];
  let before = older ? floor : "";
  const pages = new Map(recover && !older ? [] : previous.pages);
  const previousHeadIDs = new Set(previousHead?.messages.map((m) => m.id));
  const parts: IMMessage[][] = [];
  let prefix: string[] = [];
  let hasOlder: boolean;
  let changed = false;
  const visited = new Set<string>();
  while (true) {
    if (visited.has(before)) throw new Error("Message cursor did not advance");
    visited.add(before);
    const prior = previous.pages.get(before);
    const page = (await fetchPage(before, prior?.etag ?? "")) ?? prior;
    if (!page) throw new Error("Missing cached message page");
    if (page.cursor_missing) return null;
    if (!older && !recover && !before && page === prior) return { window: previous, messages: [], changed: false };
    pages.set(before, page);
    changed ||= page !== prior;
    const rows = page.messages;
    hasOlder = page.has_more;
    parts.push(rows);
    if (older || !previousHead) break;

    if (recover && previous.hasOlder && floor) {
      const index = rows.findIndex((m) => m.id === floor);
      if (index >= 0) {
        parts[parts.length - 1] = rows.slice(index);
        hasOlder = index > 0 || page.has_more;
        break;
      }
      // If the oldest message itself was deleted, its original historical page
      // still establishes the edge of the window.
      if (before && prior?.messages[0]?.id === floor) break;
    }
    if (!page.has_more || !rows[0]?.id) break;
    if (!recover) {
      const overlap = rows.find((m) => previousHeadIDs.has(m.id));
      if (overlap?.id) {
        prefix = previous.ids.slice(0, previous.ids.indexOf(overlap.id));
        hasOlder = previous.hasOlder;
        break;
      }
    }
    // Pick a cached request boundary contained in this page. Keep its message
    // exactly once: the next request uses an exclusive before cursor.
    const index = recover ? rows.findIndex((m) => m.id && previous.pages.has(m.id) && !visited.has(m.id)) : -1;
    if (index > 0) parts[parts.length - 1] = rows.slice(index);
    before = rows[Math.max(0, index)].id!;
  }
  const messages = parts.reverse().flat();
  const received = messages.flatMap((m) => (m.id ? [m.id] : []));
  const incoming = new Set(received);
  const ids = older
    ? [...received, ...previous.ids.filter((id) => !incoming.has(id))]
    : [...prefix.filter((id) => !incoming.has(id)), ...received];
  // A clear/replacement or a completed recovery can discard obsolete cache entries.
  if (!older && !recover && !hasOlder && !prefix.length && parts.length === 1)
    for (const key of pages.keys()) if (key) pages.delete(key);
  return { window: { ids, pages, hasOlder }, messages, changed };
}
