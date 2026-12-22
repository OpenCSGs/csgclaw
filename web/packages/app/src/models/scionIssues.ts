import type { ScionGraphEdge, ScionIssue } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { scionActorName } from "@/models/scion";

export const issueStates = ["Review", "Blocked", "Deferred", "Active", "Ready", "Open", "Done"] as const;
export type IssueState = (typeof issueStates)[number];

export const stateLabel = {
  Review: "scionAwaitingReview",
  Blocked: "scionBlocked",
  Deferred: "scionDeferred",
  Active: "scionActive",
  Ready: "scionReady",
  Open: "scionOpen",
  Done: "scionDone",
} as const;

export function lane(issue: ScionIssue): IssueState {
  const stage = issue.claim?.stage || issue.claim?.last_stage;
  if (issue.state === "closed") return "Done";
  if (
    issue.blocked_triage ||
    issue.board_lane === "blocked" ||
    stage === "blocked" ||
    issue.relations?.some((r) => r.kind === "blocked_by" && (r.state === "open" || r.close_reason === "not_planned"))
  )
    return "Blocked";
  if (issue.awaiting_independent_review || ["review", "verifying", "submitted"].includes(issue.board_lane))
    return "Review";
  if (issue.board_lane === "deferred") return "Deferred";
  if (issue.claim || ["fixing", "in_progress", "claimed"].includes(issue.board_lane)) return "Active";
  if (issue.workspace_commit) return "Review";
  return issue.board_lane === "ready" ? "Ready" : "Open";
}

export function issueOwners(issue: ScionIssue): string[] {
  const claim = issue.claim && scionActorName(issue.actor_display_names, issue.claim.agent_id, issue.claim.agent_name);
  if (claim) return [claim];
  if (issue.assignees?.length) return issue.assignees.map((id) => scionActorName(issue.actor_display_names, id));
  return issue.workspace_owner ? [issue.workspace_owner] : [];
}

const kindKeys = {
  epic: "scionKind_epic",
  feature: "scionKind_feature",
  bug: "scionKind_bug",
  chore: "scionKind_chore",
  decision: "scionKind_decision",
  task: "scionKind_task",
} as const;
export function issueKindLabel(kind: string, t: TranslateFn) {
  return Object.hasOwn(kindKeys, kind) ? t(kindKeys[kind as keyof typeof kindKeys]) : kind;
}

export function issueDependencies(
  nodes: readonly ScionIssue[],
  edges: readonly ScionGraphEdge[] = [],
  repository = "",
) {
  const blockers = new Map(nodes.map((issue) => [issue.number, new Set<number>()]));
  const criticalEdges = new Set<string>();
  const repo = (repository || nodes[0]?.repo || "").replace(/^user\//, "");
  // Graph edges point from the prerequisite to the dependent, even for "blocked_by".
  for (const edge of edges) {
    if (edge.kind !== "blocked_by" || edge.from === edge.to || !blockers.has(edge.from) || !blockers.has(edge.to))
      continue;
    if ([edge.from_repo, edge.to_repo].some((name) => name && name.replace(/^user\//, "") !== repo)) continue;
    blockers.get(edge.to)?.add(edge.from);
    if (edge.critical) criticalEdges.add(`${edge.from}>${edge.to}`);
  }
  // Older responses may describe the same dependency on either issue.
  for (const issue of nodes) {
    for (const relation of issue.relations ?? []) {
      if (relation.kind === "blocked_by") blockers.get(issue.number)?.add(relation.number);
      if (relation.kind === "blocks") blockers.get(relation.number)?.add(issue.number);
    }
  }
  return { blockers, criticalEdges };
}
