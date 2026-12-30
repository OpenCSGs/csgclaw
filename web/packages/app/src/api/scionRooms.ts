import { get, patch, post, resolveRequestPath, apiErrorFromResponse } from "@/api/client";
import type { MessageAttachment } from "@/models/attachments";
import type { CollaborationFlow } from "@/models/scionFlow";

export type ScionComment = {
  id: number;
  author: string;
  body: string;
  created_at_ms?: number;
  notice_failed?: boolean;
  reply_to_comment_id?: number;
};

export type ScionReviewSummary = {
  number: number;
  title: string;
  author: string;
  state: "open" | "landed" | "closed";
  draft?: boolean;
  approved?: boolean;
  source_branch?: string;
  source_repo?: string;
  target: string;
  head: string;
  revision: number;
  created_at_ms?: number;
  updated_at_ms: number;
  assignees?: string[];
  reviewer_requests?: { name: string }[];
  labels?: string[];
  milestone?: number;
};

export type ScionReviewComment = ScionComment & {
  parent?: number;
  path?: string;
  line?: number;
  revision?: number;
  deleted?: boolean;
  minimized?: boolean;
  resolved?: boolean;
};

export type ScionReviewDetail = ScionReviewSummary & {
  description: string;
  locked?: boolean;
  checks_state?: string;
  requested_reviewers?: string[];
  comments: ScionReviewComment[] | null;
  actor_display_names?: Record<string, string>;
};

export type ScionReviewFile = { path: string; status: string; binary?: boolean; patch?: string };

export function scionReviews(room: string, state: string, query: string, signal: AbortSignal) {
  const params = new URLSearchParams({ state, query });
  return get<{
    reviews: ScionReviewSummary[] | null;
    truncated: boolean;
    actor_display_names?: Record<string, string>;
  }>(`${endpoint(room)}/scion/reviews?${params}`, { signal, cache: "no-store" });
}

export function scionReview(room: string, number: number, signal: AbortSignal) {
  return get<ScionReviewDetail>(`${endpoint(room)}/scion/reviews/${number}`, { signal, cache: "no-store" });
}

export function scionReviewDiff(room: string, number: number, revision: number, path: string, signal: AbortSignal) {
  const params = new URLSearchParams({ revision: String(revision) });
  if (path) params.set("path", path);
  return get<{ files: ScionReviewFile[] | null }>(`${endpoint(room)}/scion/reviews/${number}/diff?${params}`, {
    signal,
    cache: "no-store",
  });
}

export function postScionReviewComment(
  room: string,
  number: number,
  body: string,
  mentionIDs: string[],
  replyTo?: number,
) {
  return post<ScionReviewComment>(`${endpoint(room)}/scion/reviews/${number}/comments`, {
    body,
    mention_ids: mentionIDs,
    ...(replyTo ? { reply_to_comment_id: replyTo } : {}),
  });
}

export type ScionIssue = {
  remote_task?: import("@/api/scionRegistry").ScionRemoteTask;
  repo?: string;
  title: string;
  acceptance?: string;
  checkpoint_step?: number;
  step?: number;
  unlocks_count?: number;
  awaiting_independent_review?: boolean;
  author?: string;
  actor_display_names?: Record<string, string>;
  comments?: number;
  labels?: string[];
  milestone?: number;
  milestone_title?: string;
  is_handoff?: boolean;
  difficulty?: string;
  parent_repo?: string;
  linked_to_room?: boolean;
  body?: string;
  workspace_attachments?: MessageAttachment[];
  workspace_owner?: string;
  workspace_commit?: string;
  workspace_review?: number;
  comment_list?: ScionComment[];
  kind?: string;
  priority?: string;
  parent_number?: number;
  assignees?: string[];
  effective_lane?: string;
  updated_at_ms?: number;
  created_at_ms?: number;
  closed_at_ms?: number;
  closed_by?: string;
  close_reason?: ScionCloseReason;
  design_doc?: string;
  test_status?: ScionTestStatus;
  defer_until_ms?: number;
  blocked_triage?: boolean;
  child_summary?: { done?: number; total: number };
  submission?: { phase: string; review: number };
  timeline?: { kind: string; actor?: string; detail?: string; created_at_ms?: number }[];
  permissions?: { edit: boolean; write: boolean };
  layer: number;
  critical: boolean;
  scope_paths?: string[];
  progress?: {
    stage?: string;
    created_at_ms?: number;
    branch: string;
    commit: string;
    agent_name: string;
    agent_id?: string;
    progress: string;
  }[];
  number: number;
  state: string;
  board_lane: string;
  claim?: { last_stage?: string; stage?: string; agent_name: string; agent_id?: string; last_progress: string };
  relations?: { kind: string; number: number; state: string; title?: string; close_reason?: ScionCloseReason }[];
};

export type ScionReference = {
  kind?: string;
  title?: string;
  repository: string;
  object_type: "issue" | "review" | "pipeline";
  object_id: string;
  revision?: string;
  label: string;
  state?: string;
  url: string;
};

export type ScionCloseReason = "completed" | "not_planned";
export type ScionTestStatus = "" | "ready" | "plan" | "impl" | "test" | "review" | "done" | "blocked";
export type ScionIssueUpdate =
  | { state: "closed"; close_reason: ScionCloseReason }
  | { state: "open" }
  | { title?: string; body?: string }
  | { test_status: ScionTestStatus };

function endpoint(room: string) {
  return "/api/v1/rooms/" + encodeURIComponent(room);
}

export function scionBoard(room: string, signal: AbortSignal) {
  return get<ScionIssue[]>(endpoint(room) + "/scion", { signal, cache: "no-store" });
}
export function approveScion(room: string, parent: string, ids: string[]) {
  return post(endpoint(room) + "/tasks/" + encodeURIComponent(parent) + "/scion", { task_ids: ids });
}
export function scionArtifact(room: string, task: string, commit: string, diff: boolean, signal: AbortSignal) {
  const params = new URLSearchParams({ commit, diff: diff ? "1" : "0" });
  return get<{ content: string }>(endpoint(room) + "/tasks/" + encodeURIComponent(task) + "/artifact?" + params, {
    signal,
    cache: "no-store",
  });
}

export function scionRepositories(signal: AbortSignal, prefix = "", agentID?: string) {
  const params = new URLSearchParams({ prefix });
  if (agentID) params.set("agent_id", agentID);
  return get<{ repos: string[]; truncated: boolean; owner?: string; last_activity_ms?: Record<string, number> }>(
    "/api/v1/connectors/scion/repositories?" + params,
    { signal, cache: "no-store" },
  );
}
export type ScionBranch = { name: string; changeset: string };
export type ScionEntry = { name: string; kind: string; size: number };
export type ScionText = { path: string; content: string | null; truncated: boolean; binary: boolean };
export function scionRefs(room: string, signal: AbortSignal) {
  return get<{ branches: ScionBranch[] | null; default_branch: string }>(
    endpoint(room) + "/scion/files?operation=refs",
    { signal, cache: "no-store" },
  );
}
export function scionBrowse(
  room: string,
  revision: string,
  path: string,
  operation: "list" | "read",
  signal: AbortSignal,
) {
  return get<{ entries?: ScionEntry[] | null } & Partial<ScionText>>(
    endpoint(room) + "/scion/files?" + new URLSearchParams({ revision, path, operation }),
    { signal, cache: "no-store" },
  );
}
export function openScionReview(room: string, task: string, commit: string, target: string) {
  return post<{ scion_review: number; scion_review_target: string }>(
    endpoint(room) + "/tasks/" + encodeURIComponent(task) + "/scion/review",
    { commit, target },
  );
}

export type ScionGraphEdge = {
  from: number;
  from_repo?: string;
  to: number;
  to_repo?: string;
  kind: string;
  critical?: boolean;
};

export function scionGraph(room: string, signal: AbortSignal) {
  return get<{ nodes: ScionIssue[] | null; edges?: ScionGraphEdge[]; truncated: boolean }>(
    endpoint(room) + "/scion?scope=repository",
    {
      signal,
      cache: "no-store",
    },
  );
}
export function scionEpics(room: string, signal: AbortSignal) {
  return get<{ issues: Pick<ScionIssue, "number" | "title">[] | null; truncated: boolean }>(
    endpoint(room) + "/scion?scope=epics",
    { signal, cache: "no-store" },
  );
}
export function searchScionIssues(room: string, query: string, signal: AbortSignal) {
  return get<{ issues: { number: number }[] | null; truncated: boolean }>(
    endpoint(room) + "/scion?" + new URLSearchParams({ scope: "search", query }),
    { signal, cache: "no-store" },
  );
}

export function searchScionReferences(repository: string, query: string, signal: AbortSignal) {
  const branchMatch = query.match(/(?:^|\s)branch:([^\s]+)/i);
  const search = query.replace(/(?:^|\s)branch:[^\s]+/gi, " ").trim();
  const params = new URLSearchParams({ repository, query: search });
  if (branchMatch?.[1]) params.set("branch", branchMatch[1]);
  return get<{ references: ScionReference[] }>("/api/v1/connectors/scion/references?" + params, {
    signal,
    cache: "no-store",
  });
}

export function scionIssue(room: string, number: number, signal: AbortSignal) {
  return get<ScionIssue>(endpoint(room) + "/scion?issue=" + number, { signal, cache: "no-store" });
}

export function updateScionIssue(room: string, number: number, update: ScionIssueUpdate) {
  return patch<ScionIssue>(`${endpoint(room)}/scion/issues/${number}`, update);
}

export function postScionIssueComment(
  room: string,
  number: number,
  body: string,
  mentionIDs?: string[],
  replyTo?: number,
) {
  return post<ScionComment>(`${endpoint(room)}/scion/issues/${number}/comments`, {
    body,
    ...(mentionIDs?.length ? { mention_ids: mentionIDs } : {}),
    ...(replyTo ? { reply_to_comment_id: replyTo } : {}),
  });
}

export function roomFlow(room: string, signal: AbortSignal) {
  return get<CollaborationFlow>(endpoint(room) + "/flow", { signal, cache: "no-store" });
}

export function approveFlowStage(room: string, stage: string) {
  return post<CollaborationFlow>(`${endpoint(room)}/flow/stages/${encodeURIComponent(stage)}/approve`, {});
}

export function submitScionAttachments(room: string, repository: string, message: string, branch: string) {
  return post<{ branch: string; revision: string }>(endpoint(room) + "/scion/files", {
    message_id: message,
    repository,
    branch,
  });
}
export async function readScionBinary(room: string, revision: string, path: string, signal: AbortSignal) {
  const response = await fetch(
    resolveRequestPath(endpoint(room) + "/scion/files?" + new URLSearchParams({ revision, path, operation: "binary" })),
    { cache: "no-store", signal },
  );
  if (!response.ok) throw await apiErrorFromResponse(response);
  const blob = await response.blob();
  return new File([blob], path.split("/").at(-1) ?? path, { type: blob.type });
}
