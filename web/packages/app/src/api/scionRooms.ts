import { get, post } from "@/api/client";

export type ScionIssue = {
  title: string;
  layer: number;
  critical: boolean;
  scope_paths?: string[];
  progress?: { branch: string; commit: string; agent_name: string; progress: string }[];
  number: number;
  state: string;
  board_lane: string;
  claim?: { agent_name: string; last_progress: string };
  relations?: { kind: string; number: number; state: string }[];
};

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

export function scionRepositories(signal: AbortSignal, prefix = "") {
  return get<{ repos: string[]; truncated: boolean }>(
    "/api/v1/connectors/scion/repositories?" + new URLSearchParams({ prefix }),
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

export function scionGraph(room: string, signal: AbortSignal) {
  return get<{ nodes: ScionIssue[] | null; truncated: boolean }>(endpoint(room) + "/scion?scope=repository", {
    signal,
    cache: "no-store",
  });
}
export function scionIssue(room: string, number: number, signal: AbortSignal) {
  return get<ScionIssue>(endpoint(room) + "/scion?issue=" + number, { signal, cache: "no-store" });
}
