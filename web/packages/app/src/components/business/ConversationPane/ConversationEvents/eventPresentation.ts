import {
  formatMessagePreviewText,
  scionCommentEvent,
  userDisplayName,
  type IMMessage,
  type TranslateFn,
  type UsersById,
} from "@/models/conversations";

// Presentation only. Preserve the original event, including inbox targets and comment IDs.
const changes = new Set([
  "created",
  "updated",
  "assigned",
  "claimed",
  "released",
  "delivered",
  "closed",
  "not_planned",
  "reopened",
  "blocked",
  "requested",
  "approved",
  "changes_requested",
  "landed",
]);

const graphemes = new Intl.Segmenter(undefined, { granularity: "grapheme" });

function shorten(value: string, limit: number) {
  let count = 0;
  for (const { index } of graphemes.segment(value)) {
    if (count++ === limit) return value.slice(0, index).trimEnd() + "…";
  }
  return value;
}

function commentPreview(value: string, names: string[]) {
  const heading = value.match(/^#{1,6}\s+(.+)/);
  let text = formatMessagePreviewText(heading?.[1] || value)
    .replace(/^[-*>]\s+/, "")
    .replace(/\*\*([^*]+)\*\*|`([^`]+)`/g, "$1$2");
  // Only remove leading mentions that the event already identifies as recipients.
  while (text.startsWith("@")) {
    const name = names.find(
      (name) => text.startsWith("@" + name) && /^[\s,，、:：]|^$/.test(text.slice(name.length + 1)),
    );
    if (!name) break;
    text = text.slice(name.length + 1).replace(/^[\s,，、:：]+/, "");
  }
  return text;
}

export function collaborationEvent(message: IMMessage, users: UsersById, t: TranslateFn) {
  const { event, metadata: data } = message;
  if (!event) return;
  const comment = scionCommentEvent(message);
  const handoff = event.key === "scion_handoff";
  if (!comment && !handoff && event.key !== "scion_issue_changed" && event.key !== "scion_review_changed") return;

  // A review handoff can also carry its source issue. A downstream handoff names the next issue instead.
  const review =
    !!comment?.review ||
    event.key === "scion_review_changed" ||
    (handoff && !!data?.review_number && !data.prerequisite);
  const branch = handoff && !review && !data?.handoff_issue && !data?.prerequisite;
  const kind = branch ? "branch" : review ? "review" : "issue";
  const ref = event.title || "";
  const number = !branch && /^#[1-9]\d*$/.test(ref) ? Number(ref.slice(1)) : undefined;
  if (!ref || (!branch && !Number.isSafeInteger(number))) return;

  const title = review ? data?.review_title : data?.issue_title;
  const object = t("collaboration." + kind);
  const link = {
    number,
    review,
    commentID: comment?.commentID,
    title: (typeof title === "string" && title) || object,
    object,
  };
  let action = typeof data?.scion_action === "string" ? data.scion_action : "";
  if (handoff) action = kind === "issue" && !data?.revision && !data?.prerequisite ? "assigned" : "handoff";
  else if (comment) action = "commented";
  // Unknown and legacy actions keep their existing translated sentence and detail link.
  else if (!changes.has(action)) return { link };

  const ids = new Set(event.target_ids);
  if ((action === "assigned" || action === "created") && typeof data?.issue_assignee === "string")
    ids.add(data.issue_assignee);
  const names = Array.from(ids, (id) => userDisplayName(id, users)).filter(Boolean);
  if (names.length && comment) action = "mentioned";
  if (names.length && action === "created") action = "createdAssigned";
  if (!names.length && (action === "assigned" || handoff)) return { link };

  const actor = userDisplayName(event.actor_id || message.sender_id, users);
  const item = object + " " + ref;
  const mentions = names.map((name) => "@" + name);
  const separator = t("collaboration.separator");
  const extra = names.length > 2 ? t("collaboration.more", { count: names.length, extra: names.length - 2 }) : "";
  const sentence = (targets: string) => t("collaboration.actions." + action, { actor, item, targets });
  const summary = sentence(mentions.slice(0, 2).join(separator) + extra);
  const raw = comment ? data?.comment_excerpt : title;
  const text = !handoff && typeof raw === "string" ? raw.trim() : "";
  const preview = comment
    ? commentPreview(text, names)
    : text
        .replace(/^\[(?:feature|acceptance)\]\s*/i, "")
        .replace(/\s+/g, " ")
        .trim();
  return {
    link,
    summary,
    preview: shorten(preview, comment ? 24 : 20),
    tooltip: [sentence(mentions.join(separator)), text].filter(Boolean).join(" · "),
  };
}
