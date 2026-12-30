import { connectorLogoSource } from "@/shared/connectorLogo";
import { resourceKey, resourceLabel, isResourceSnapshot, type ResourceSnapshot } from "./agentResources";
import {
  fileReferenceKey,
  isComposerFileReference,
  type ComposerFileReference,
  type FileReference,
} from "./fileReferences";

export type ComposerSegment =
  | {
      type: "scion-reference";
      repository: string;
      objectType: "issue" | "review" | "pipeline" | "file";
      objectID: string;
      revision?: string;
      label: string;
      url: string;
    }
  | { type: "resource"; text: string; resource: ResourceSnapshot; agentID?: string }
  | { type: "file"; reference: ComposerFileReference; text: string }
  | {
      text: string;
      type: "text";
    }
  | {
      type: "slash";
      text: string;
    }
  | {
      type: "mention";
      userId: string;
      userName: string;
    };

export type ComposerMentionUser = {
  display_name?: string;
  id: string;
  name?: string | null;
};

export type ComposerMentionState = {
  endOffset: number;
  query: string;
  startOffset: number;
  textNode?: Node;
};

export type ComposerScionReferenceState = ComposerMentionState;

export type ComposerSlashState = {
  endOffset: number;
  query: string;
  startOffset: number;
  textNode: Text;
  tokenElement?: HTMLElement;
};

type ComposerTextQueryContext = {
  isSlashToken?: boolean;
  offset: number;
  slashTokenElement?: HTMLElement;
  textBeforeCursor: string;
  textNode: Text;
};

type ComposerCaretDirection = "backward" | "forward";

const composerCaretAnchorSelector = '[data-composer-caret-anchor="true"]';

type ComposerKeyboardLikeEvent = {
  isComposing?: boolean;
  key?: string;
  keyCode?: number;
  nativeEvent?: {
    isComposing?: boolean;
    keyCode?: number;
    which?: number;
  };
  which?: number;
};

export function createMentionTokenElement(user: ComposerMentionUser): HTMLSpanElement {
  const token = document.createElement("span");
  token.className = "composer-mention-token";
  token.dataset.userId = user.id;
  token.dataset.userName = user.display_name || user.name || user.id;
  token.contentEditable = "false";
  token.textContent = `@${token.dataset.userName}`;
  return token;
}

export function createFileReferenceToken(reference: ComposerFileReference): HTMLSpanElement {
  const token = document.createElement("span");
  token.className = "composer-mention-token composer-file-token";
  token.dataset.composerFile = JSON.stringify(reference);
  token.contentEditable = "false";
  token.textContent = `@${reference.label}`;
  token.title = reference.source === "workspace" ? `${reference.agent_id}: ${reference.path}` : reference.name;
  return token;
}

export function createScionReferenceTokenElement(
  reference: Extract<ComposerSegment, { type: "scion-reference" }>,
  removeLabel?: string,
): HTMLSpanElement {
  const token = document.createElement("span");
  token.className = "composer-mention-token composer-scion-reference-token";
  token.dataset.composerScionReference = JSON.stringify(reference);
  token.contentEditable = "false";
  const name = document.createElement("span");
  name.className = "resource-tag-label";
  name.textContent = reference.objectType === "file" ? reference.label : `#${reference.label}`;
  token.append(name);
  token.title = `${reference.repository} · ${reference.objectType} · ${reference.objectID}${reference.revision ? ` · ${reference.revision}` : ""}`;
  if (removeLabel) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "resource-tag-remove";
    button.dataset.composerScionReferenceRemove = "true";
    button.setAttribute("aria-label", `${removeLabel} ${reference.label}`);
    token.append(button);
  }
  return token;
}

function isScionReference(value: unknown): value is Extract<ComposerSegment, { type: "scion-reference" }> {
  if (!value || typeof value !== "object") return false;
  const item = value as Record<string, unknown>;
  return (
    typeof item.repository === "string" &&
    Boolean(item.repository) &&
    (item.objectType === "issue" ||
      item.objectType === "review" ||
      item.objectType === "pipeline" ||
      (item.objectType === "file" && typeof item.revision === "string" && !!item.revision)) &&
    typeof item.objectID === "string" &&
    Boolean(item.objectID) &&
    typeof item.label === "string" &&
    typeof item.url === "string"
  );
}

export function composerFileReferences(segments: readonly ComposerSegment[]): FileReference[] {
  const unique = new Map<string, FileReference>();
  for (const segment of segments) {
    if (segment.type !== "file") continue;
    const ref = segment.reference;
    unique.set(
      fileReferenceKey(ref),
      ref.source === "workspace"
        ? { source: ref.source, agent_id: ref.agent_id, path: ref.path }
        : { source: ref.source, attachment_id: ref.attachment_id },
    );
  }
  return [...unique.values()];
}

export function createSlashTokenElement(value: unknown): HTMLSpanElement {
  const token = document.createElement("span");
  token.className = "composer-slash-token";
  token.dataset.composerSlashToken = "true";
  token.contentEditable = "false";
  token.textContent = String(value ?? "");
  return token;
}

export function createResourceTokenElement(
  resource: ResourceSnapshot,
  agentID?: string,
  removeLabel?: string,
): HTMLSpanElement {
  const token = document.createElement("span");
  token.className = "resource-tag";
  token.dataset.resourceType = resource.type;
  token.dataset.composerResource = JSON.stringify(resource);
  if (agentID) token.dataset.resourceAgentId = agentID;
  token.contentEditable = "false";
  token.title = `${resource.source}:${resource.id}`;
  const logo =
    resource.type === "connector"
      ? connectorLogoSource(
          resource.connector_id,
          resource.source === "mcp" ? resource.id : undefined,
          resourceLabel(resource),
        )
      : undefined;
  if (logo) {
    const image = document.createElement("img");
    image.className = "resource-tag-brand";
    image.src = logo;
    image.alt = "";
    image.draggable = false;
    token.append(image);
  }
  const label = document.createElement("span");
  label.className = "resource-tag-label";
  label.textContent = resourceLabel(resource);
  token.append(label);
  if (removeLabel) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "resource-tag-remove";
    button.dataset.composerResourceRemove = "true";
    button.setAttribute("aria-label", `${removeLabel} ${resourceLabel(resource)}`);
    token.append(button);
  }
  return token;
}

export function updateComposerResourceLabels(root: HTMLElement, removeLabel: string): void {
  for (const token of root.querySelectorAll<HTMLElement>("[data-composer-scion-reference]")) {
    let remove = token.querySelector<HTMLButtonElement>("[data-composer-scion-reference-remove]");
    if (!remove) {
      remove = document.createElement("button");
      remove.type = "button";
      remove.className = "resource-tag-remove";
      remove.dataset.composerScionReferenceRemove = "true";
      token.append(remove);
    }
    const label = token.querySelector(".resource-tag-label")?.textContent || "";
    remove.setAttribute("aria-label", removeLabel + " " + label.replace(/^#/, ""));
  }
  for (const token of root.querySelectorAll<HTMLElement>("[data-composer-resource]")) {
    const button = token.querySelector("[data-composer-resource-remove]");
    const name = token.querySelector(".resource-tag-label")?.textContent ?? "";
    button?.setAttribute("aria-label", `${removeLabel} ${name}`);
  }
}

export function removeComposerResourceToken(root: HTMLElement | null | undefined, target: EventTarget | null): boolean {
  const button =
    target instanceof Element
      ? target.closest("[data-composer-resource-remove], [data-composer-scion-reference-remove]")
      : null;
  const token = button?.closest("[data-composer-resource], [data-composer-scion-reference]");
  if (!root || !token || !root.contains(token)) return false;
  const range = document.createRange();
  range.setStartBefore(token);
  range.collapse(true);
  token.remove();
  root.focus();
  const selection = window.getSelection();
  selection?.removeAllRanges();
  selection?.addRange(range);
  return true;
}

export function normalizeComposerSegmentsForDisplay(
  segments: readonly (ComposerSegment | null | undefined)[] | null | undefined,
): ComposerSegment[] {
  const normalized: ComposerSegment[] = [];
  for (const segment of segments ?? []) {
    if (!segment) {
      continue;
    }
    if (segment.type === "resource") {
      normalized.push(segment);
      continue;
    }
    if (segment.type === "mention") {
      normalized.push({ type: "mention", userId: segment.userId, userName: segment.userName });
      continue;
    }
    if (segment.type === "scion-reference") {
      normalized.push(segment);
      continue;
    }
    if (segment.type === "file") {
      normalized.push(segment);
      continue;
    }
    const text = String(segment.text ?? "");
    if (!text) {
      continue;
    }
    normalized.push(segment.type === "slash" ? { type: "slash", text } : { type: "text", text });
  }
  return normalized;
}

export function appendComposerSegments(
  parent: ParentNode | null | undefined,
  segments: readonly (ComposerSegment | null | undefined)[] | null | undefined,
  resourceRemoveLabel?: string,
): void {
  if (!parent) {
    return;
  }
  for (const segment of segments ?? []) {
    if (!segment) {
      continue;
    }
    if (segment.type === "resource") {
      parent.append(createResourceTokenElement(segment.resource, segment.agentID, resourceRemoveLabel));
      continue;
    }
    if (segment.type === "mention") {
      parent.append(
        createMentionTokenElement({
          id: segment.userId,
          name: segment.userName,
        }),
      );
      continue;
    }
    if (segment.type === "scion-reference") {
      parent.append(createScionReferenceTokenElement(segment, resourceRemoveLabel));
      continue;
    }
    if (segment.type === "file") {
      parent.append(createFileReferenceToken(segment.reference));
      continue;
    }
    if (segment.type === "slash") {
      parent.append(createSlashTokenElement(segment.text || ""));
      continue;
    }
    const parts = String(segment.text ?? "").split("\n");
    parts.forEach((part, index) => {
      if (part) {
        parent.append(document.createTextNode(part));
      }
      if (index < parts.length - 1) {
        parent.append(document.createElement("br"));
      }
    });
  }
}

export function renderComposerSegments(
  root: HTMLElement | null | undefined,
  segments: readonly (ComposerSegment | null | undefined)[] | null | undefined,
  resourceRemoveLabel?: string,
): void {
  if (!root) {
    return;
  }
  root.replaceChildren();
  appendComposerSegments(root, segments, resourceRemoveLabel);
}

export function parseComposerSegments(root: Node | null | undefined): ComposerSegment[] {
  if (!root) {
    return [];
  }
  const segments: ComposerSegment[] = [];
  collectComposerSegments(root, segments);
  return normalizeComposerSegments(segments);
}

export function collectComposerSegments(node: Node, segments: ComposerSegment[]): void {
  node.childNodes.forEach((child) => {
    if (child.nodeType === Node.TEXT_NODE) {
      segments.push({ type: "text", text: child.textContent ?? "" });
      return;
    }
    if (child.nodeType !== Node.ELEMENT_NODE) {
      return;
    }
    const element = child as HTMLElement;
    if (element.dataset?.composerResource) {
      try {
        const resource: unknown = JSON.parse(element.dataset.composerResource);
        if (isResourceSnapshot(resource))
          segments.push({
            type: "resource",
            text: resource.name,
            resource,
            ...(element.dataset.resourceAgentId ? { agentID: element.dataset.resourceAgentId } : {}),
          });
      } catch {
        /* 忽略已损坏的编辑器标签。 */
      }
      return;
    }
    if (element.dataset?.composerFile) {
      try {
        const token = JSON.parse(element.dataset.composerFile);
        const reference: unknown = { ...token, name: token?.name ?? token?.label };
        if (isComposerFileReference(reference)) {
          segments.push({ type: "file", reference, text: `@${reference.label}` });
          return;
        }
      } catch {
        /* Invalid tokens are read as plain text. */
      }
    }
    if (element.dataset?.composerScionReference) {
      try {
        const reference: unknown = JSON.parse(element.dataset.composerScionReference);
        if (isScionReference(reference)) segments.push(reference);
      } catch {
        /* Invalid references remain absent from the structured draft. */
      }
      return;
    }
    if (element.dataset?.userId) {
      segments.push({
        type: "mention",
        userId: element.dataset.userId,
        userName: element.dataset.userName || element.textContent?.replace(/^@/, "") || element.dataset.userId,
      });
      return;
    }
    if (element.dataset?.composerSlashToken) {
      segments.push({ type: "slash", text: element.textContent ?? "" });
      return;
    }
    if (element.dataset?.composerCaretAnchor) {
      return;
    }
    if (element.tagName === "BR") {
      segments.push({ type: "text", text: "\n" });
      return;
    }
    collectComposerSegments(element, segments);
    if (element.tagName === "DIV" || element.tagName === "P") {
      segments.push({ type: "text", text: "\n" });
    }
  });
}

export function normalizeComposerSegments(
  segments: readonly (ComposerSegment | null | undefined)[],
): ComposerSegment[] {
  const normalized: ComposerSegment[] = [];
  for (const segment of segments) {
    if (!segment) {
      continue;
    }
    if (segment.type === "mention") {
      if (!segment.userId) {
        continue;
      }
      normalized.push(segment);
      continue;
    }
    if (segment.type === "resource") {
      if (
        !normalized.some(
          (existing) =>
            existing.type === "resource" && resourceKey(existing.resource) === resourceKey(segment.resource),
        )
      )
        normalized.push(segment);
      continue;
    }
    if (segment.type === "file") {
      normalized.push(segment);
      continue;
    }
    if (segment.type === "scion-reference") {
      normalized.push(segment);
      continue;
    }
    if (segment.type === "slash") {
      normalized.push(segment);
      continue;
    }
    const text = segment.text ?? "";
    if (!text) {
      continue;
    }
    const previous = normalized[normalized.length - 1];
    if (previous?.type === "text") {
      previous.text += text;
    } else {
      normalized.push({ type: "text", text });
    }
  }
  for (;;) {
    const last = normalized[normalized.length - 1];
    if (last?.type !== "text" || !last.text.endsWith("\n")) {
      break;
    }
    last.text = last.text.replace(/\n+$/, "");
    if (!last.text) {
      normalized.pop();
    }
  }
  return normalized;
}

export function segmentsToPlainText(segments: readonly ComposerSegment[] | null | undefined): string {
  return (segments ?? [])
    .map((segment) => {
      if (segment.type === "mention") {
        return `@${segment.userName || segment.userId}`;
      }
      if (segment.type === "scion-reference")
        return segment.objectType === "file" ? segment.label : `#${segment.label}`;
      return segment.text ?? "";
    })
    .join("");
}

export function areComposerSegmentsEqual(
  left: readonly ComposerSegment[] | null | undefined,
  right: readonly ComposerSegment[] | null | undefined,
): boolean {
  if (left === right) {
    return true;
  }
  if (!left || !right || left.length !== right.length) {
    return false;
  }
  return left.every((segment, index) => {
    const other = right[index];
    if (!other || segment.type !== other.type) {
      return false;
    }
    if (segment.type === "resource") {
      return (
        other.type === "resource" &&
        segment.agentID === other.agentID &&
        JSON.stringify(segment.resource) === JSON.stringify(other.resource)
      );
    }
    if (segment.type === "mention") {
      if (other.type !== "mention") {
        return false;
      }
      return segment.userId === other.userId && segment.userName === other.userName;
    }
    if (segment.type === "file")
      return other.type === "file" && JSON.stringify(segment.reference) === JSON.stringify(other.reference);
    if (segment.type === "scion-reference")
      return other.type === "scion-reference" && JSON.stringify(segment) === JSON.stringify(other);
    if (other.type === "mention") {
      return false;
    }
    if (other.type === "scion-reference") return false;
    return segment.text === other.text;
  });
}

export function isComposerKeyboardEventComposing(event: ComposerKeyboardLikeEvent | null | undefined): boolean {
  const nativeEvent = event?.nativeEvent;
  return Boolean(
    event?.isComposing ||
    nativeEvent?.isComposing ||
    event?.keyCode === 229 ||
    nativeEvent?.keyCode === 229 ||
    event?.which === 229 ||
    nativeEvent?.which === 229,
  );
}

export function updateDrafts(
  current: Record<string, ComposerSegment[]>,
  conversationID: string,
  segments: readonly ComposerSegment[] | null | undefined,
): Record<string, ComposerSegment[]> {
  const normalized = normalizeComposerSegments(segments ?? []);
  const existing = current[conversationID] ?? [];
  if (areComposerSegmentsEqual(existing, normalized)) {
    return current;
  }
  if (normalized.length === 0) {
    if (!current[conversationID]) {
      return current;
    }
    const next = { ...current };
    delete next[conversationID];
    return next;
  }
  return { ...current, [conversationID]: normalized };
}

const messageMentionMarkupPattern = /<at\s+user_id="([^"]+)">([\s\S]*?)<\/at>/g;
const messageScionReferencePattern = /<scion_ref>([^<]*)<\/scion_ref>/g;

// Restore a message's serialized content as composer segments. A queued source
// event keeps the original content, including <at> tags; treating that markup
// as plain text would put the tag itself back into the composer.
export function composerSegmentsFromMessageContent(
  content: unknown,
  mentionableUsersByName: ReadonlyMap<string, ComposerMentionUser> | null | undefined,
): ComposerSegment[] {
  const text = String(content ?? "");
  if (!text) return [];
  const segments: ComposerSegment[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  const markup = new RegExp(`${messageMentionMarkupPattern.source}|${messageScionReferencePattern.source}`, "g");
  while ((match = markup.exec(text)) !== null) {
    if (match.index > lastIndex) {
      segments.push(...splitTextSegmentByMentions(text.slice(lastIndex, match.index), mentionableUsersByName));
    }
    if (match[1]) {
      segments.push({ type: "mention", userId: match[1], userName: match[2] || match[1] });
    } else if (match[3]) {
      try {
        const payload = JSON.parse(match[3]) as Record<string, unknown>;
        const reference: unknown = {
          repository: payload.repository,
          objectType: payload.type,
          objectID: payload.id,
          revision: payload.revision,
          label: payload.label,
          url: payload.url,
          type: "scion-reference",
        };
        if (isScionReference(reference)) segments.push(reference);
        else segments.push({ type: "text", text: match[0] });
      } catch {
        segments.push({ type: "text", text: match[0] });
      }
    }
    lastIndex = match.index + match[0].length;
  }
  if (lastIndex < text.length) {
    segments.push(...splitTextSegmentByMentions(text.slice(lastIndex), mentionableUsersByName));
  }
  return normalizeComposerSegments(segments);
}

export function serializeComposerSegments(segments: readonly ComposerSegment[] | null | undefined): string {
  return (segments ?? [])
    .map((segment) => {
      if (segment.type === "resource") return "";
      if (segment.type === "scion-reference") {
        const payload = JSON.stringify({
          repository: segment.repository,
          type: segment.objectType,
          id: segment.objectID,
          ...(segment.revision ? { revision: segment.revision } : {}),
          label: segment.label,
          url: segment.url,
        }).replaceAll("<", "\\u003c");
        return `<scion_ref>${payload}</scion_ref>`;
      }
      if (segment.type === "mention") {
        const userID = segment.userId || "";
        const userName = segment.userName || userID;
        return `<at user_id="${userID}">${userName}</at>`;
      }
      if (segment.type === "file") return `@${JSON.stringify(segment.reference.label)}`;
      return segment.text ?? "";
    })
    .join("");
}

export function indexComposerMentionNames(users: readonly ComposerMentionUser[]): Map<string, ComposerMentionUser> {
  const names = new Map<string, ComposerMentionUser>();
  for (const user of users) {
    if (!user.id) continue;
    for (const name of [user.name?.trim(), user.display_name?.trim()]) {
      if (!name) continue;
      const key = name.toLowerCase();
      const existing = names.get(key);
      // Keep the spelling of ambiguous names so a shorter alias cannot match their prefix.
      names.set(key, { name, id: !existing || existing.id === user.id ? user.id : "" });
    }
  }
  return names;
}

export function splitTextSegmentByMentions(
  text: unknown,
  mentionableUsersByName: ReadonlyMap<string, ComposerMentionUser> | null | undefined,
): ComposerSegment[] {
  const content = String(text ?? "");
  if (!content || !mentionableUsersByName || mentionableUsersByName.size === 0) {
    return content ? [{ type: "text", text: content }] : [];
  }
  const fullNames = [...mentionableUsersByName.values()]
    .map((user) => user.name ?? "")
    .filter((name) => name && !/^[\p{L}\p{M}\p{N}._-]+$/u.test(name))
    .sort((a, b) => b.length - a.length)
    .map((name) => name.replace(/[.*+?^${}()|[\]\\]/gu, "\\$&"))
    .join("|");
  const mentionPattern = fullNames
    ? new RegExp(
        `(^|[^\\p{L}\\p{M}\\p{N}._-])@((?:${fullNames})(?![\\p{L}\\p{M}\\p{N}._-])|[\\p{L}\\p{M}\\p{N}._-]+)`,
        "giu",
      )
    : /(^|[^\p{L}\p{M}\p{N}._-])@([\p{L}\p{M}\p{N}._-]+)/gu;
  const segments: ComposerSegment[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = mentionPattern.exec(content)) !== null) {
    const prefix = match[1] ?? "";
    const name = match[2] ?? "";
    const user = mentionableUsersByName.get(name.toLowerCase());
    if (!user?.id) {
      continue;
    }
    const mentionStart = match.index + prefix.length;
    if (mentionStart > lastIndex) {
      segments.push({ type: "text", text: content.slice(lastIndex, mentionStart) });
    }
    segments.push({
      type: "mention",
      userId: user.id,
      userName: user.name || user.id,
    });
    lastIndex = mentionStart + name.length + 1;
  }
  if (lastIndex < content.length) {
    segments.push({ type: "text", text: content.slice(lastIndex) });
  }
  return segments;
}

export function normalizeTextMentions(
  segments: readonly (ComposerSegment | null | undefined)[] | null | undefined,
  mentionableUsersByName: Map<string, ComposerMentionUser> | null | undefined,
): ComposerSegment[] {
  const normalized: ComposerSegment[] = [];
  for (const segment of segments ?? []) {
    if (!segment) {
      continue;
    }
    if (segment.type === "mention" || segment.type === "file" || segment.type === "scion-reference") {
      normalized.push(segment);
      continue;
    }
    normalized.push(...splitTextSegmentByMentions(segment.text ?? "", mentionableUsersByName));
  }
  return normalizeComposerSegments(normalized);
}

export function getMentionCandidates(
  users: readonly (ComposerMentionUser | null | undefined)[] | null | undefined,
  query: unknown,
  options: { limit?: number } = {},
): ComposerMentionUser[] {
  const normalizedQuery = String(query ?? "")
    .trim()
    .toLowerCase();
  const validUsers = (users ?? []).filter((user): user is ComposerMentionUser => Boolean(user?.id));
  if (!normalizedQuery) {
    return validUsers;
  }
  const limit = Number.isFinite(options.limit) ? options.limit : 5;
  return validUsers
    .filter((user) => {
      const name = String(user.name ?? "").toLowerCase();
      return name.includes(normalizedQuery) || Boolean(user.display_name?.toLowerCase().includes(normalizedQuery));
    })
    .slice(0, limit);
}

// "@" opens a mention query unless it directly follows an ASCII word character, another "@" or a
// path separator, so punctuation and CJK text can be typed right before it while "a@b", "@@Dev" and
// a URL or path segment such as "https://x.com/@handle" stay plain text.
const mentionTriggerPattern = /(?:^|[^A-Za-z0-9_@/\\])@([^\s@]*)$/;

export function mentionQueryBeforeCursor(textBeforeCursor: string): string | null {
  const match = mentionTriggerPattern.exec(textBeforeCursor);
  return match ? (match[1] ?? "") : null;
}

export function scionReferenceQueryBeforeCursor(textBeforeCursor: string): string | null {
  return /(?:^|\s)#([^\s#]*)$/u.exec(textBeforeCursor)?.[1] ?? null;
}

// Plain-text mention parsing needs a non-word character right before "@", so an inserted mention
// keeps a separating space whenever the text before it would otherwise block the parser.
export function mentionTokenSeparator(textBefore: string): string {
  return /[\p{L}\p{M}\p{N}._-]$/u.test(textBefore) ? " " : "";
}

export function getComposerMentionState(root: HTMLElement | null | undefined): ComposerMentionState | null {
  return getComposerTextQueryState(root, "@");
}

export function getComposerScionReferenceState(
  root: HTMLElement | null | undefined,
): ComposerScionReferenceState | null {
  return getComposerTextQueryState(root, "#");
}

export function replaceScionReferenceQueryWithToken(
  root: HTMLElement | null | undefined,
  state: ComposerScionReferenceState | null | undefined,
  reference: Extract<ComposerSegment, { type: "scion-reference" }>,
): boolean {
  if (!root || !state?.textNode || !root.contains(state.textNode)) return false;
  const range = document.createRange();
  range.setStart(state.textNode, state.startOffset);
  range.setEnd(state.textNode, state.endOffset);
  range.deleteContents();
  const token = createScionReferenceTokenElement(reference);
  range.insertNode(token);
  const space = document.createTextNode(" ");
  token.after(space);
  const selection = window.getSelection();
  const caret = document.createRange();
  caret.setStart(space, 1);
  caret.collapse(true);
  selection?.removeAllRanges();
  selection?.addRange(caret);
  return true;
}

function getComposerTextQueryState(
  root: HTMLElement | null | undefined,
  marker: "@" | "#",
): ComposerMentionState | null {
  if (!root) {
    return null;
  }
  const selection = window.getSelection();
  if (!selection?.isCollapsed || selection.rangeCount === 0) {
    return null;
  }
  const range = selection.getRangeAt(0);
  if (!root.contains(range.startContainer)) {
    return null;
  }
  const context = getActiveTextQueryContext(range.startContainer, range.startOffset);
  if (!context) {
    return null;
  }
  const query =
    marker === "#"
      ? scionReferenceQueryBeforeCursor(context.textBeforeCursor)
      : mentionQueryBeforeCursor(context.textBeforeCursor);
  if (query === null) return null;
  if (marker === "#") {
    if (context.textNode.parentElement?.closest("a, code, pre")) return null;
    const prefix = range.cloneRange();
    prefix.selectNodeContents(root);
    prefix.setEnd(range.startContainer, range.startOffset);
    const beforeCaret = prefix.toString();
    const fenceCount = beforeCaret.match(/```/g)?.length ?? 0;
    const inlineCodeCount = beforeCaret.replace(/```/g, "").match(/`/g)?.length ?? 0;
    if (fenceCount % 2 === 1 || inlineCodeCount % 2 === 1) return null;
  }
  return {
    query,
    textNode: context.textNode,
    startOffset: context.offset - query.length - 1,
    endOffset: context.offset,
  };
}

export function getActiveTextQueryContext(node: Node, offset: number): ComposerTextQueryContext | null {
  if (node.nodeType === Node.TEXT_NODE) {
    return {
      textNode: node as Text,
      offset,
      textBeforeCursor: (node.textContent ?? "").slice(0, offset),
    };
  }
  if (node.nodeType !== Node.ELEMENT_NODE) {
    return null;
  }
  const child = node.childNodes[offset - 1];
  if (!child || isComposerTokenNode(child)) {
    return null;
  }
  let textNode: Text | null = child.nodeType === Node.TEXT_NODE ? (child as Text) : null;
  if (!textNode) {
    const walker = document.createTreeWalker(child, NodeFilter.SHOW_TEXT);
    let current: Node | null;
    while ((current = walker.nextNode())) textNode = current as Text;
  }
  if (!textNode) return null;
  return {
    textNode,
    offset: textNode.textContent?.length ?? 0,
    textBeforeCursor: textNode.textContent ?? "",
  };
}

export function getComposerSlashState(root: HTMLElement | null | undefined): ComposerSlashState | null {
  if (!root) {
    return null;
  }
  const selection = window.getSelection();
  if (!selection || selection.rangeCount === 0) {
    return null;
  }
  const range = selection.getRangeAt(0);
  if (!root.contains(range.startContainer)) {
    return null;
  }
  let context = getActiveTextQueryContext(range.startContainer, range.startOffset);
  if (!context && range.startContainer.nodeType === Node.ELEMENT_NODE) {
    const tokenContext = getAdjacentSlashTokenContext(range.startContainer, range.startOffset);
    if (tokenContext) {
      context = {
        textNode: tokenContext.textNode,
        offset: tokenContext.textNode.textContent?.length ?? 0,
        textBeforeCursor: tokenContext.textNode.textContent ?? "",
        isSlashToken: true,
        slashTokenElement: tokenContext.element,
      };
    }
  }
  if (!context) {
    return null;
  }
  if (context.isSlashToken) {
    const query = (context.textBeforeCursor ?? "").replace(/^\//, "");
    return {
      query,
      startOffset: 0,
      endOffset: context.offset,
      textNode: context.textNode,
      tokenElement: context.slashTokenElement,
    };
  }
  const match = context.textBeforeCursor.match(/(^|\s)\/([^\s]*)$/);
  if (!match) {
    return null;
  }
  const query = match[2] ?? "";
  return {
    query,
    startOffset: context.offset - query.length - 1,
    endOffset: context.offset,
    textNode: context.textNode,
  };
}

export function getComposerSlashQueryAtSelection(root: HTMLElement | null | undefined): string | null {
  const selection = window.getSelection();
  if (!root || !selection?.isCollapsed) {
    return null;
  }
  const state = getComposerSlashState(root);
  if (!state) {
    return null;
  }

  const prefixRange = document.createRange();
  prefixRange.selectNodeContents(root);
  prefixRange.setEnd(state.textNode, state.startOffset);
  const prefix = prefixRange.cloneContents();
  prefix.querySelectorAll("[data-composer-resource]").forEach((element) => element.remove());
  if (prefix.textContent?.trim()) {
    return null;
  }
  return state.query.toLowerCase();
}

export function replaceMentionQueryWithToken(
  root: HTMLElement | null | undefined,
  mentionState: ComposerMentionState | null | undefined,
  user: ComposerMentionUser | null | undefined,
): boolean {
  if (!root || !mentionState?.textNode || !user) {
    return false;
  }
  const range = document.createRange();
  range.setStart(mentionState.textNode, mentionState.startOffset);
  range.setEnd(mentionState.textNode, mentionState.endOffset);
  range.deleteContents();

  const spacer = document.createTextNode(" ");
  const token = createMentionTokenElement(user);
  const fragment = document.createDocumentFragment();
  fragment.append(token, spacer);
  range.insertNode(fragment);

  const selection = window.getSelection();
  if (!selection) {
    root.focus();
    return true;
  }
  const afterRange = document.createRange();
  afterRange.setStart(spacer, spacer.textContent?.length ?? 0);
  afterRange.collapse(true);
  selection.removeAllRanges();
  selection.addRange(afterRange);
  root.focus();
  return true;
}

export function insertComposerLineBreak(root: HTMLElement | null | undefined): void {
  if (!root) {
    return;
  }
  const selection = window.getSelection();
  if (!selection || selection.rangeCount === 0) {
    return;
  }
  const range = selection.getRangeAt(0);
  if (!root.contains(range.startContainer)) {
    return;
  }
  range.deleteContents();

  const trailingRange = document.createRange();
  trailingRange.setStart(range.startContainer, range.startOffset);
  trailingRange.setEnd(root, root.childNodes.length);
  const insertsAtEnd = !hasComposerContent(trailingRange.cloneContents());

  root.querySelectorAll(composerCaretAnchorSelector).forEach((anchor) => anchor.remove());

  const br = document.createElement("br");
  range.insertNode(br);

  const nextRange = document.createRange();
  if (insertsAtEnd) {
    const caretAnchor = document.createElement("br");
    caretAnchor.dataset.composerCaretAnchor = "true";
    br.after(caretAnchor);
    nextRange.setStartBefore(caretAnchor);
  } else {
    const spacer = document.createTextNode("");
    br.after(spacer);
    nextRange.setStart(spacer, 0);
  }
  nextRange.collapse(true);
  selection.removeAllRanges();
  selection.addRange(nextRange);
}

function hasComposerContent(node: Node): boolean {
  return Array.from(node.childNodes).some((child) => {
    if (child.nodeType === Node.TEXT_NODE) {
      return Boolean(child.textContent);
    }
    if (child.nodeType !== Node.ELEMENT_NODE) {
      return false;
    }
    const element = child as HTMLElement;
    if (element.dataset?.composerCaretAnchor) {
      return false;
    }
    if (
      element.tagName === "BR" ||
      element.dataset?.userId ||
      element.dataset?.composerSlashToken ||
      element.dataset?.composerResource ||
      element.dataset?.composerFile
    ) {
      return true;
    }
    return hasComposerContent(element);
  });
}

export function insertPlainTextAtSelection(text: string): void {
  const selection = window.getSelection();
  if (!selection || selection.rangeCount === 0) {
    return;
  }
  const range = selection.getRangeAt(0);
  range.deleteContents();
  const node = document.createTextNode(text);
  range.insertNode(node);
  const nextRange = document.createRange();
  nextRange.setStart(node, text.length);
  nextRange.collapse(true);
  selection.removeAllRanges();
  selection.addRange(nextRange);
}

export function insertComposerSegmentsAtSelection(segments: readonly ComposerSegment[] | null | undefined): void {
  const selection = window.getSelection();
  if (!selection || selection.rangeCount === 0) {
    return;
  }
  const range = selection.getRangeAt(0);
  range.deleteContents();
  const marker = document.createTextNode("");
  const fragment = document.createDocumentFragment();
  appendComposerSegments(fragment, segments);
  fragment.append(marker);
  range.insertNode(fragment);
  const nextRange = document.createRange();
  nextRange.setStart(marker, 0);
  nextRange.collapse(true);
  selection.removeAllRanges();
  selection.addRange(nextRange);
}

export function replaceComposerSlashWithSegments(
  root: HTMLElement | null | undefined,
  segments: readonly ComposerSegment[] | null | undefined,
  resourceRemoveLabel?: string,
): boolean {
  const slashState = getComposerSlashState(root);
  if (!slashState) {
    return false;
  }

  const range = document.createRange();
  if (slashState.tokenElement) {
    range.selectNode(slashState.tokenElement);
  } else {
    const endOffset = replacementEndsWithWhitespace(segments)
      ? consumeSingleFollowingWhitespace(slashState.textNode, slashState.endOffset)
      : slashState.endOffset;
    range.setStart(slashState.textNode, slashState.startOffset);
    range.setEnd(slashState.textNode, endOffset);
  }
  range.deleteContents();

  const marker = document.createTextNode("");
  const fragment = document.createDocumentFragment();
  appendComposerSegments(fragment, segments, resourceRemoveLabel);
  fragment.append(marker);
  range.insertNode(fragment);

  const selection = window.getSelection();
  if (!selection) {
    return true;
  }
  const nextRange = document.createRange();
  nextRange.setStart(marker, marker.textContent.length);
  nextRange.collapse(true);
  selection.removeAllRanges();
  selection.addRange(nextRange);
  return true;
}

export function getCollapsedSelectionTextOffset(root: Node | null | undefined): number | null {
  if (!root) {
    return null;
  }
  const selection = window.getSelection();
  if (!selection || selection.rangeCount === 0 || !selection.isCollapsed) {
    return null;
  }
  const range = selection.getRangeAt(0);
  if (!root.contains(range.startContainer)) {
    return null;
  }
  const prefixRange = range.cloneRange();
  prefixRange.selectNodeContents(root);
  prefixRange.setEnd(range.startContainer, range.startOffset);
  return prefixRange.toString().length;
}

export function removeAdjacentMentionToken(
  root: HTMLElement | null | undefined,
  direction: ComposerCaretDirection,
): boolean {
  if (!root) {
    return false;
  }
  const selection = window.getSelection();
  if (!selection || selection.rangeCount === 0 || !selection.isCollapsed) {
    return false;
  }
  const range = selection.getRangeAt(0);
  if (!root.contains(range.startContainer)) {
    return false;
  }
  const token = findAdjacentMentionToken(range.startContainer, range.startOffset, direction);
  if (!token) {
    return false;
  }
  const sibling = direction === "backward" ? token.nextSibling : token.previousSibling;
  if (direction === "backward" && isComposerShortcutToken(token)) {
    const caret = document.createRange();
    caret.setStartBefore(token);
    caret.collapse(true);
    token.remove();
    if (sibling instanceof Text && sibling.data.startsWith(" ")) {
      sibling.deleteData(0, 1);
      if (!sibling.data) sibling.remove();
    }
    selection.removeAllRanges();
    selection.addRange(caret);
    return true;
  }
  token.remove();
  if (sibling?.nodeType === Node.TEXT_NODE && sibling.textContent === " ") {
    sibling.remove();
  }
  placeCaretNearNode(
    root,
    direction === "backward" ? (sibling?.previousSibling ?? root) : (sibling?.nextSibling ?? root),
    direction,
  );
  return true;
}

export function findAdjacentMentionToken(
  node: Node,
  offset: number,
  direction: ComposerCaretDirection,
): HTMLElement | null {
  if (node.nodeType === Node.TEXT_NODE) {
    if (direction === "backward" && offset > 0) {
      if (offset === 1 && node.textContent?.startsWith(" ") && isComposerShortcutToken(node.previousSibling)) {
        return node.previousSibling;
      }
      return null;
    }
    if (direction === "forward" && offset < (node.textContent?.length ?? 0)) {
      return null;
    }
    const sibling = direction === "backward" ? node.previousSibling : node.nextSibling;
    return isComposerTokenNode(sibling) ? sibling : null;
  }
  if (node.nodeType !== Node.ELEMENT_NODE) {
    return null;
  }
  const index = direction === "backward" ? offset - 1 : offset;
  const sibling = node.childNodes[index];
  if (
    direction === "backward" &&
    sibling?.nodeType === Node.TEXT_NODE &&
    sibling.textContent === " " &&
    isComposerShortcutToken(sibling.previousSibling)
  ) {
    return sibling.previousSibling;
  }
  return isComposerTokenNode(sibling) ? sibling : null;
}

function isComposerShortcutToken(node: Node | null | undefined): node is HTMLElement {
  return (
    node instanceof HTMLElement &&
    (Boolean(node.dataset.composerSlashToken) ||
      Boolean(node.dataset.composerScionReference) ||
      node.dataset.resourceType === "skill")
  );
}

function isComposerTokenNode(node: Node | null | undefined): node is HTMLElement {
  if (node?.nodeType !== Node.ELEMENT_NODE) {
    return false;
  }
  const element = node as HTMLElement;
  return Boolean(
    element.dataset?.userId ||
    element.dataset?.composerSlashToken ||
    element.dataset?.composerResource ||
    element.dataset?.composerFile ||
    element.dataset?.composerScionReference,
  );
}

function getAdjacentSlashTokenContext(node: Node, offset: number): { element: HTMLElement; textNode: Text } | null {
  if (node.nodeType !== Node.ELEMENT_NODE) {
    return null;
  }
  const previous = node.childNodes[offset - 1];
  if (!previous || previous.nodeType !== Node.ELEMENT_NODE) {
    return null;
  }
  const element = previous as HTMLElement;
  if (!element.dataset?.composerSlashToken) {
    return null;
  }
  const textNode = element.firstChild;
  return textNode?.nodeType === Node.TEXT_NODE ? { element, textNode: textNode as Text } : null;
}

function replacementEndsWithWhitespace(segments: readonly ComposerSegment[] | null | undefined): boolean {
  for (let index = (segments?.length ?? 0) - 1; index >= 0; index -= 1) {
    const segment = segments?.[index];
    if (!segment || segment.type === "mention" || segment.type === "file" || segment.type === "scion-reference") {
      continue;
    }
    const text = String(segment.text ?? "");
    if (!text) {
      continue;
    }
    return /\s$/.test(text);
  }
  return false;
}

function consumeSingleFollowingWhitespace(textNode: Text, offset: number): number {
  const text = textNode.textContent ?? "";
  return /\s/.test(text.charAt(offset)) ? offset + 1 : offset;
}

export function placeCaretNearNode(
  root: HTMLElement,
  node: Node | null | undefined,
  direction: ComposerCaretDirection,
): void {
  const selection = window.getSelection();
  if (!selection) {
    root.focus();
    return;
  }
  const range = document.createRange();
  if (node?.nodeType === Node.TEXT_NODE) {
    const offset = direction === "backward" ? (node.textContent?.length ?? 0) : 0;
    range.setStart(node, offset);
  } else if (node?.parentNode) {
    const parent = node.parentNode;
    const index = Array.prototype.indexOf.call(parent.childNodes, node);
    range.setStart(parent, direction === "backward" ? index + 1 : index);
  } else {
    range.setStart(root, root.childNodes.length);
  }
  range.collapse(true);
  selection.removeAllRanges();
  selection.addRange(range);
  root.focus();
}

export function placeCaretAtEnd(root: HTMLElement): void {
  placeCaretNearNode(root, root.lastChild, "backward");
}
