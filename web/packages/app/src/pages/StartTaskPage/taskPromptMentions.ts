import { directMentionSegments } from "@/models/directFiles";
import { composerFileReferences, serializeComposerSegments, type ComposerSegment } from "@/models/composer";
import type { ScionReference } from "@/api/scionRooms";

import { isComposerFileReference, type ComposerFileReference } from "@/models/fileReferences";

export type TaskPromptMention = { start: number; end: number } & (
  | { userId: string; userName: string }
  | { reference: ComposerFileReference }
  | { scionReference: ScionReference }
);

export function isStoredTaskPromptMention(value: unknown): value is TaskPromptMention {
  if (
    !value ||
    typeof value !== "object" ||
    !("start" in value) ||
    !("end" in value) ||
    typeof value.start !== "number" ||
    typeof value.end !== "number" ||
    !Number.isInteger(value.start) ||
    !Number.isInteger(value.end) ||
    value.start < 0 ||
    value.end <= value.start
  )
    return false;
  return "scionReference" in value
    ? Boolean(
        value.scionReference &&
          typeof value.scionReference === "object" &&
          "repository" in value.scionReference &&
          typeof value.scionReference.repository === "string" &&
          "object_id" in value.scionReference &&
          typeof value.scionReference.object_id === "string" &&
          "object_type" in value.scionReference &&
          (value.scionReference.object_type === "issue" || value.scionReference.object_type === "review" || value.scionReference.object_type === "pipeline") &&
          "label" in value.scionReference &&
          typeof value.scionReference.label === "string" &&
          "url" in value.scionReference &&
          typeof value.scionReference.url === "string",
      )
    : "reference" in value
    ? isComposerFileReference(value.reference)
    : "userId" in value &&
        typeof value.userId === "string" &&
        "userName" in value &&
        typeof value.userName === "string";
}

export function updateTaskPromptMentions(before: string, after: string, mentions: readonly TaskPromptMention[]) {
  let start = 0;
  while (start < before.length && start < after.length && before[start] === after[start]) start++;
  let oldEnd = before.length;
  let newEnd = after.length;
  while (oldEnd > start && newEnd > start && before[oldEnd - 1] === after[newEnd - 1]) {
    oldEnd--;
    newEnd--;
  }
  const shift = after.length - before.length;
  return mentions.flatMap((mention) => {
    if (mention.end <= start) return [mention];
    if (mention.start >= oldEnd) return [{ ...mention, start: mention.start + shift, end: mention.end + shift }];
    return [];
  });
}

function taskPromptSegments(value: string, mentions: readonly TaskPromptMention[], memberIDs: ReadonlySet<string>) {
  const segments: ComposerSegment[] = [];
  let offset = 0;
  for (const mention of [...mentions].sort((a, b) => a.start - b.start)) {
    const isScionReference = "scionReference" in mention;
    const name = isScionReference ? mention.scionReference.label : "reference" in mention ? mention.reference.label : mention.userName;
    const text = `${isScionReference ? "#" : "@"}${name}`;
    if (mention.start < offset || value.slice(mention.start, mention.end) !== text) continue;
    if (!("reference" in mention) && !("scionReference" in mention) && !memberIDs.has(mention.userId)) continue;
    segments.push({ type: "text", text: value.slice(offset, mention.start) });
    segments.push(
      "scionReference" in mention
        ? {
            type: "scion-reference",
            repository: mention.scionReference.repository,
            objectType: mention.scionReference.object_type,
            objectID: mention.scionReference.object_id,
            ...(mention.scionReference.revision ? { revision: mention.scionReference.revision } : {}),
            label: mention.scionReference.label,
            url: mention.scionReference.url,
          }
      : "reference" in mention
        ? { type: "file", text, reference: mention.reference }
        : { type: "mention", userId: mention.userId, userName: mention.userName },
    );
    offset = mention.end;
  }
  segments.push({ type: "text", text: value.slice(offset) });
  return segments;
}

export function serializeTaskPromptMentions(
  value: string,
  mentions: readonly TaskPromptMention[],
  memberIDs: ReadonlySet<string>,
  directAgentID?: string,
) {
  return serializeComposerSegments(
    directMentionSegments(taskPromptSegments(value, mentions, memberIDs), directAgentID),
  );
}

export function taskPromptFileReferences(
  value: string,
  mentions: readonly TaskPromptMention[],
  directAgentID?: string,
) {
  return composerFileReferences(directMentionSegments(taskPromptSegments(value, mentions, new Set()), directAgentID));
}

type FileMention = TaskPromptMention & { reference: ComposerFileReference };

export function withoutTaskPromptFiles(value: string, mentions: readonly TaskPromptMention[]) {
  let text = value;
  let remaining = [...mentions];
  const files = mentions
    .filter((mention): mention is FileMention => "reference" in mention)
    .sort((a, b) => b.start - a.start);
  for (const file of files) {
    if (text.slice(file.start, file.end) !== `@${file.reference.label}`) {
      // The text no longer matches this range. Drop the stale mention, but do
      // not guess and delete text that may now mean something else.
      remaining = remaining.filter((mention) => mention !== file);
      continue;
    }
    const end = text[file.end] === " " ? file.end + 1 : file.end;
    text = text.slice(0, file.start) + text.slice(end);
    remaining = remaining.flatMap((mention) => {
      if (mention === file) return [];
      const shift = mention.start >= end ? file.start - end : 0;
      return shift ? [{ ...mention, start: mention.start + shift, end: mention.end + shift }] : [mention];
    });
  }
  return { text, mentions: remaining };
}
