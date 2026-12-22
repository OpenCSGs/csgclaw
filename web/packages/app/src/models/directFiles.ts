import {
  agentIdentityMatchesUser,
  localIdentitiesMatch,
  resolveUserByLocalIdentity,
  type IMConversation,
  type UsersById,
} from "./conversations";
import type { ComposerSegment } from "./composer";
import type { AgentLike } from "./agents";
import { isImageAttachment, type ComposerAttachmentDraft } from "./attachments";

type FilePathResolver = (file: File) => string;

// The path is visible to the entire room, including members not mentioned
// on this turn. Only use it when every peer is a known local runtime.
export function localFileResolver(
  getPath: FilePathResolver | undefined,
  cloud: boolean,
  peers: readonly (AgentLike | null | undefined)[],
) {
  if (!getPath || cloud || !peers.length) return;
  for (const agent of peers) {
    const kind = agent?.runtime?.kind || agent?.runtime_kind || agent?.runtime?.name || agent?.runtime_name;
    if ((kind !== "codex" && kind !== "dsh") || (agent?.runtime?.sandbox_enabled ?? agent?.sandbox_enabled)) return;
  }
  return getPath;
}

export function roomFileResolver(
  getPath: FilePathResolver | undefined,
  room: IMConversation | null | undefined,
  userID: string | undefined,
  agents: readonly AgentLike[],
  users: UsersById,
) {
  if (!getPath || !room || !userID) return;
  const peers = room.members
    .filter((id) => !localIdentitiesMatch(id, userID))
    .map((id) => {
      const peer = resolveUserByLocalIdentity(id, users) ?? { id };
      if ("role" in peer && peer.role === "cloud") return;
      return agents.find((agent) => agentIdentityMatchesUser(agent, peer));
    });
  return localFileResolver(getPath, Boolean(room.cloud_agent), peers);
}

export function markDirectFiles<T extends ComposerAttachmentDraft>(drafts: T[], enabled: boolean) {
  return enabled
    ? drafts.map((draft) => (draft.file && !isImageAttachment(draft) ? { ...draft, directPath: true } : draft))
    : drafts;
}

// Never switch a path-only selection back to a byte upload on failure.
export function prepareDirectFiles(files: File[], resolvePath?: FilePathResolver) {
  const paths: string[] = [];
  const attachments: File[] = [];
  for (const file of files) {
    if (!resolvePath || isImageAttachment({ mediaType: file.type })) {
      attachments.push(file);
      continue;
    }
    let path: string;
    try {
      path = resolvePath(file);
    } catch {
      return null;
    }
    if (!path || /[\r\n]/.test(path) || path.includes("\0")) return null;
    paths.push(path.startsWith("/") ? path : path.replaceAll("\\", "/"));
  }
  return {
    attachments,
    metadata: resolvePath ? { local_file_paths: true as const } : undefined,
    content: (text: string) => [text, ...paths.map((path) => JSON.stringify(path))].filter(Boolean).join("\n"),
  };
}

export function isLocalDocument(
  segment: ComposerSegment,
): segment is Extract<ComposerSegment, { type: "file" }> & { reference: { source: "workspace"; agent_id: string } } {
  if (segment.type !== "file" || segment.reference.source !== "workspace") return false;
  return (
    segment.reference.label.endsWith("/") ||
    !/\.(?:avif|bmp|gif|heic|ico|jpe?g|png|svg|tiff?|webp)$/i.test(segment.reference.path)
  );
}

// Use the authoritative path instead of the display label. Members of a
// group without a shared workspace resolve relative paths in different roots.
export function directMentionSegments(segments: ComposerSegment[], agentID?: string, root = "."): ComposerSegment[] {
  if (!agentID) return segments;
  return segments.map((segment) => {
    if (!isLocalDocument(segment)) return segment;
    const ref = segment.reference;
    if (ref.agent_id !== agentID) return segment;
    const directory = root.startsWith("/") ? root : root.replaceAll("\\", "/");
    return { type: "text", text: JSON.stringify(directory.replace(/\/$/, "") + "/" + ref.path) };
  });
}
