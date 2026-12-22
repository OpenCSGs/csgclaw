import type { ScionIssue } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { scionActorName } from "@/models/scion";

export const issueFields = ["author", "assignees", "labels", "milestone", "priority", "difficulty"] as const;
type Field = (typeof issueFields)[number];
// Undefined means unrestricted. An empty string selects issues without this field.
export type IssueFilters = Partial<Record<Field, string>> & { handoffs?: boolean };

const priorities = ["urgent", "high", "medium", "low"];
const difficulties = ["easy", "medium", "hard"];
const fieldLabels = {
  author: "scionIssueAuthor",
  assignees: "scionIssueAssignee",
  labels: "scionIssueLabels",
  milestone: "scionIssueMilestone",
  priority: "scionIssuePriority",
  difficulty: "scionIssueDifficulty",
};

function values(issue: ScionIssue, field: Field): string[] {
  if (field === "labels" || field === "assignees") return issue[field] ?? [];
  const value = issue[field];
  return value ? [String(value)] : [];
}

export function matchesIssueFilters(issue: ScionIssue, filters: IssueFilters) {
  if (filters.handoffs && !issue.is_handoff) return false;
  return issueFields.every((field) => {
    const selected = filters[field];
    if (selected === undefined) return true;
    const items = values(issue, field);
    return selected === "" ? !items.length : items.includes(selected);
  });
}

export function issueFilterOptions(nodes: ScionIssue[], t: TranslateFn) {
  return issueFields.map((field) => {
    const options = new Map<string, string>();
    const levels = field === "priority" ? priorities : field === "difficulty" ? difficulties : [];
    for (const level of levels) options.set(level, t("scionLevel_" + level));
    for (const issue of nodes) {
      for (const id of values(issue, field)) {
        if (field === "author" || field === "assignees") {
          const name = scionActorName(issue.actor_display_names, id);
          if (name !== id || !options.has(id)) options.set(id, name);
        } else if (field === "milestone") {
          if (issue.milestone_title || !options.has(id)) options.set(id, issue.milestone_title || "#" + id);
        } else if (!options.has(id)) options.set(id, id);
      }
    }
    const items = [...options].map(([value, label]) => ({ value, label }));
    if (!levels.length) items.sort((a, b) => a.label.localeCompare(b.label, undefined, { numeric: true }));
    if (field !== "author") items.unshift({ value: "", label: t("scionNone") });
    return { field, label: t(fieldLabels[field]), items };
  });
}

export const issueSorts = {
  newest: "scionSortNewest",
  oldest: "scionSortOldest",
  updated: "scionSortUpdated",
  comments: "scionSortComments",
  priority: "scionSortPriority",
};

export function compareIssues(a: ScionIssue, b: ScionIssue, sort: keyof typeof issueSorts) {
  const newest = (b.created_at_ms ?? 0) - (a.created_at_ms ?? 0);
  if (sort === "oldest") return -newest;
  if (sort === "updated") return (b.updated_at_ms ?? 0) - (a.updated_at_ms ?? 0) || newest;
  if (sort === "comments") return (b.comments ?? 0) - (a.comments ?? 0) || newest;
  if (sort === "priority") {
    const rank = (issue: ScionIssue) => {
      const index = priorities.indexOf(issue.priority ?? "");
      return index < 0 ? priorities.length : index;
    };
    return rank(a) - rank(b) || newest;
  }
  return newest;
}
