import type { ScionComment, ScionReviewComment } from "@/api/scionRooms";

export type ThreadComment = ScionReviewComment & {
  parentID?: number;
  quote?: string;
};

// Scion issues persist replies as Markdown. Reviews use a native thread ID and
// can additionally quote an individual message within that thread.
const quoteHeader = /^> ([^\r\n]+) · #([1-9]\d*)\r?\n((?:>[^\r\n]*\r?\n)+)\r?\n/;

export function quoteScionComment(comment: ScionComment) {
  const author = comment.author.trim().replace(/\s+/g, " ");
  const text = Array.from(comment.body.trim());
  const excerpt = text.length > 400 ? text.slice(0, 400).join("") + "…" : text.join("");
  return `> ${author} · #${comment.id}\n> ${excerpt.replace(/\n/g, "\n> ")}\n\n`;
}

export function scionCommentThreads(comments: ScionReviewComment[]) {
  const byID = new Map(comments.map((comment) => [comment.id, comment]));
  const items = new Map<number, ThreadComment>();
  for (const comment of comments) {
    const match = quoteHeader.exec(comment.body);
    const quoted = match && byID.get(Number(match[2]));
    const parentID = comment.parent || comment.reply_to_comment_id;
    if (match && quoted && quoted.id !== comment.id && quoted.author.trim().replace(/\s+/g, " ") === match[1]) {
      items.set(comment.id, {
        ...comment,
        parentID: quoted.id,
        quote: match[3].replace(/^> ?/gm, "").trim(),
        body: comment.body.slice(match[0].length),
      });
    } else {
      items.set(comment.id, { ...comment, parentID });
    }
  }

  // Keep a single indentation level even for long chains. Missing parents
  // and cycles must leave every comment reachable by its room event.
  const roots = new Map<number, number>();
  const groups = new Map<number, ThreadComment[]>();
  for (const item of items.values()) {
    const visited = new Set<number>();
    let root = item;
    while (root.parentID && items.has(root.parentID) && !roots.has(root.id) && !visited.has(root.id)) {
      visited.add(root.id);
      root = items.get(root.parentID)!;
    }
    const rootID = roots.get(root.id) ?? root.id;
    for (const id of visited) roots.set(id, rootID);
    roots.set(item.id, rootID);
    const thread = groups.get(rootID) ?? [];
    if (item.id === rootID) thread.unshift(item);
    else thread.push(item);
    groups.set(rootID, thread);
  }
  return { threads: [...groups.values()], items };
}
