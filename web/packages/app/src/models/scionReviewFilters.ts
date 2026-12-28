import type { ScionReviewSummary } from "@/api/scionRooms";
import type { TranslateFn } from "./conversations";
import { scionActorName } from "./scion";

const fields = {
  author: "scionIssueAuthor",
  reviewers: "scionReviewReviewers",
  assignees: "scionIssueAssignee",
  target: "scionTarget",
  labels: "scionIssueLabels",
  milestone: "scionIssueMilestone",
  progress: "scionReviewStageFilter",
};
type Field = keyof typeof fields;
export type ReviewFilters = Partial<Record<Field, string>>;
const progressLabels = {
  draft: "scionReviewDraft",
  ready: "scionReviewReady",
  approved: "scionReviewApproved",
};

function values(review: ScionReviewSummary, field: Field) {
  switch (field) {
    case "reviewers":
      return review.reviewer_requests?.map(({ name }) => name) ?? [];
    case "assignees":
    case "labels":
      return review[field] ?? [];
    case "milestone":
      return review.milestone ? [String(review.milestone)] : [];
    case "progress":
      if (review.state !== "open") return [];
      return [review.draft ? "draft" : review.approved ? "approved" : "ready"];
    default:
      return review[field] ? [review[field]] : [];
  }
}

export function reviewFilterOptions(
  reviews: ScionReviewSummary[],
  names: Record<string, string> | undefined,
  t: TranslateFn,
) {
  return (Object.keys(fields) as Field[]).map((field) => {
    const ids = new Set(reviews.flatMap((review) => values(review, field)));
    const items = Array.from(ids, (value) => {
      if (field === "progress") return { value, label: t(progressLabels[value as keyof typeof progressLabels]) };
      if (field === "milestone") return { value, label: "#" + value };
      if (field === "labels" || field === "target") return { value, label: value };
      return { value, label: scionActorName(names, value) };
    });
    items.sort((a, b) => a.label.localeCompare(b.label, undefined, { numeric: true }));
    if (field !== "author" && field !== "target" && field !== "progress") {
      items.unshift({ value: "", label: t("scionNone") });
    }
    return { field, label: t(fields[field]), items };
  });
}

export function matchesReviewFilters(review: ScionReviewSummary, filters: ReviewFilters) {
  return (Object.keys(filters) as Field[]).every((field) => {
    const selected = filters[field];
    if (selected === undefined) return true;
    const items = values(review, field);
    return selected === "" ? !items.length : items.includes(selected);
  });
}

export const reviewSorts = {
  updated: "scionSortUpdated",
  newest: "scionSortNewest",
  oldest: "scionSortOldest",
};
export const reviewGroups = {
  none: "scionUngrouped",
  state: "scionByState",
  author: "scionReviewByAuthor",
  target: "scionReviewByTarget",
};

export function compareReviews(a: ScionReviewSummary, b: ScionReviewSummary, sort: keyof typeof reviewSorts) {
  const created = (b.created_at_ms ?? 0) - (a.created_at_ms ?? 0) || b.number - a.number;
  if (sort === "oldest") return -created;
  return sort === "updated" ? b.updated_at_ms - a.updated_at_ms || created : created;
}
