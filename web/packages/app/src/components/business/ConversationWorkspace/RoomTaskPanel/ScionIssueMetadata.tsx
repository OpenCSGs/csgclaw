import { useQuery } from "@tanstack/react-query";
import { scionRefs, type ScionIssue, type ScionTestStatus } from "@/api/scionRooms";
import { SelectContent, SelectItem, SelectRoot, SelectTrigger, SelectValue } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionActorName, scionCloseReasonLabel, scionURL } from "@/models/scion";
import { issueKindLabel } from "@/models/scionIssues";
import styles from "./ScionPlan.module.css";

const testStatusLabels = {
  ready: "scionReady",
  plan: "scionPlanStage",
  impl: "scionImplStage",
  test: "scionTestStage",
  review: "scionIssueReviewVerification",
  done: "scionIssueAccepted",
  blocked: "scionBlocked",
} as const;
type TestStatusKey = keyof typeof testStatusLabels;

const relationLabels = {
  blocked_by: "scionIssueBlockedBy",
  blocks: "scionIssueBlocks",
  discovered_from: "scionIssueDiscoveredFrom",
  related: "scionIssueRelated",
  duplicates: "scionIssueDuplicate",
  supersedes: "scionIssueSupersedes",
} as const;

const activityLabels = {
  closed: "scionIssueActivityClosed",
  reopened: "scionIssueActivityReopened",
  edited: "scionIssueActivityEdited",
  assigned: "scionIssueActivityAssigned",
  unassigned: "scionIssueActivityUnassigned",
  labeled: "scionIssueActivityLabeled",
  unlabeled: "scionIssueActivityUnlabeled",
  milestoned: "scionIssueMilestone",
  demilestoned: "scionIssueMilestone",
  priority: "scionIssuePriority",
  difficulty: "scionIssueDifficulty",
  status: "scionIssueTestStatus",
  referenced: "scionIssueActivityReferenced",
} as const;

function mapLabel(labels: Record<string, string>, value: string, t: TranslateFn) {
  return Object.hasOwn(labels, value) ? t(labels[value]) : value;
}

export function IssueDate({ value }: { value?: number }) {
  if (!value) return null;
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return null;
  return (
    <time dateTime={date.toISOString()}>
      {new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(date)}
    </time>
  );
}

function DesignDocument({ room, doc, url }: { room: string; doc: string; url: string }) {
  const absolute = /^https?:\/\//i.test(doc);
  const relative =
    !absolute && doc.split("/").every((part) => part && part !== "." && part !== "..") && !doc.includes("\\");
  const ref = useQuery({
    queryKey: ["scion-refs", room],
    queryFn: ({ signal }) => scionRefs(room, signal),
    enabled: relative,
  }).data?.default_branch;
  const href = absolute
    ? doc
    : ref
      ? url + "/blob/" + encodeURIComponent(ref) + "/" + doc.split("/").map(encodeURIComponent).join("/")
      : "";
  return href ? (
    <a href={href} target="_blank" rel="noreferrer">
      {doc}
    </a>
  ) : (
    <span>{doc}</span>
  );
}

export function IssueProperties({
  issue,
  url,
  room,
  t,
  onStatusChange,
  busy,
}: {
  issue: ScionIssue;
  url: string;
  room: string;
  t: TranslateFn;
  onStatusChange?: (status: ScionTestStatus) => void;
  busy: boolean;
}) {
  const name = (id?: string, label?: string) => scionActorName(issue.actor_display_names, id, label);
  const assignees = issue.assignees?.map((id) => name(id)).join(", ");
  const claimed = issue.claim && name(issue.claim.agent_id, issue.claim.agent_name);
  const review = issue.workspace_review || issue.submission?.review;
  const parentRepo = issue.parent_repo;
  const parentUrl = parentRepo?.startsWith("org:")
    ? "https://scion.opencsg.com/orgs/" +
      parentRepo.slice(4).split("/").map(encodeURIComponent).join("/") +
      "?tab=issues"
    : (parentRepo ? scionURL(parentRepo) : url) + "/issues/" + issue.parent_number;
  const reportedStatus = issue.claim?.stage || issue.progress?.[0]?.stage;
  const shownStatus = issue.test_status || reportedStatus;
  const step = issue.step ?? issue.checkpoint_step;
  const attributes = [
    [t("scionIssueKind"), issue.kind && issueKindLabel(issue.kind, t)],
    [t("scionIssueAssignee"), assignees || issue.workspace_owner],
    [t("scionIssueClaimedBy"), claimed],
    [t("scionIssuePriority"), issue.priority],
    [t("scionIssueDifficulty"), issue.difficulty],
    [t("scionIssueLabels"), issue.labels?.join(" · ")],
    [t("scionIssueMilestone"), issue.milestone ? "#" + issue.milestone : ""],
    [
      t("scionIssueChildren"),
      issue.child_summary?.total
        ? t("scionIssueChildrenDone", { count: issue.child_summary.done ?? 0, total: issue.child_summary.total })
        : "",
    ],
    [
      t("scionIssueProgressLabel"),
      typeof step === "number" && issue.kind !== "epic" ? t("scionIssueStep", { n: step }) : "",
    ],
  ].filter(([, value]) => Boolean(value));
  const hasClosure = issue.state === "closed" && !!(issue.closed_by || issue.closed_at_ms);
  if (
    !(
      attributes.length ||
      shownStatus ||
      onStatusChange ||
      hasClosure ||
      issue.defer_until_ms ||
      issue.parent_number ||
      issue.design_doc ||
      review ||
      issue.relations?.length ||
      issue.progress?.length
    )
  )
    return null;
  return (
    <aside className={styles.issueProperties} aria-label={t("scionIssueProperties")}>
      <h3>{t("scionIssueProperties")}</h3>
      <dl>
        {(shownStatus || onStatusChange) && (
          <div>
            <dt>{t("scionIssueTestStatus")}</dt>
            <dd>
              {onStatusChange ? (
                <SelectRoot
                  value={issue.test_status || "follow"}
                  disabled={busy}
                  onValueChange={(value) => onStatusChange(value === "follow" ? "" : (value as TestStatusKey))}
                >
                  <SelectTrigger size="sm" aria-label={t("scionIssueTestStatus")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="follow">{t("scionIssueFollowAgent")}</SelectItem>
                    {Object.entries(testStatusLabels).map(([value, label]) => (
                      <SelectItem key={value} value={value}>
                        {t(label)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </SelectRoot>
              ) : shownStatus ? (
                mapLabel(testStatusLabels, shownStatus, t)
              ) : null}
              {onStatusChange && !issue.test_status && reportedStatus && (
                <span className={styles.meta}>{mapLabel(testStatusLabels, reportedStatus, t)}</span>
              )}
            </dd>
          </div>
        )}
        {attributes.map(([title, value]) => (
          <div key={title}>
            <dt>{title}</dt>
            <dd>{value}</dd>
          </div>
        ))}
        {hasClosure && (
          <div>
            <dt>{t("scionIssueClosedBy")}</dt>
            <dd>
              {name(issue.closed_by)} <IssueDate value={issue.closed_at_ms} />
            </dd>
          </div>
        )}
        {!!issue.defer_until_ms && (
          <div>
            <dt>{t("scionIssueDeferredUntil")}</dt>
            <dd>
              <IssueDate value={issue.defer_until_ms} />
            </dd>
          </div>
        )}
        {!!issue.parent_number && (
          <div>
            <dt>{t("scionIssueParent")}</dt>
            <dd>
              <a href={parentUrl} target="_blank" rel="noreferrer">
                #{issue.parent_number}
              </a>
            </dd>
          </div>
        )}
        {issue.design_doc && (
          <div>
            <dt>{t("scionIssueDesignDoc")}</dt>
            <dd>
              <DesignDocument room={room} doc={issue.design_doc} url={url} />
            </dd>
          </div>
        )}
        {!!review && (
          <div>
            <dt>{t("scionIssueLinkedReview")}</dt>
            <dd>
              <a href={url + "/reviews/" + review} target="_blank" rel="noreferrer">
                #{review}
              </a>
            </dd>
          </div>
        )}
        {!!issue.relations?.length && (
          <div>
            <dt>{t("scionIssueDependencies")}</dt>
            <dd>
              <ul className={styles.issueRelations}>
                {issue.relations.map((item) => (
                  <li key={`${item.kind}:${item.number}`}>
                    <span>{mapLabel(relationLabels, item.kind, t)} </span>
                    <a href={url + "/issues/" + item.number} target="_blank" rel="noreferrer">
                      #{item.number} {item.title}
                    </a>
                    {item.state === "closed" && item.close_reason && (
                      <span className={styles.meta}> · {scionCloseReasonLabel(item.close_reason, t)}</span>
                    )}
                  </li>
                ))}
              </ul>
            </dd>
          </div>
        )}
      </dl>
      {!!issue.progress?.length && <IssueProgress issue={issue} url={url} t={t} />}
    </aside>
  );
}

function IssueProgress({ issue, url, t }: { issue: ScionIssue; url: string; t: TranslateFn }) {
  return (
    <details className={styles.issueHistory}>
      <summary>{t("scionIssueProgressHistory")}</summary>
      <ul>
        {issue.progress?.map((item, index) => (
          <li key={`${item.created_at_ms}-${index}`}>
            <div>
              {[
                item.stage && mapLabel(testStatusLabels, item.stage, t),
                scionActorName(issue.actor_display_names, item.agent_id, item.agent_name),
              ]
                .filter(Boolean)
                .join(" · ")}{" "}
              <IssueDate value={item.created_at_ms} />
            </div>
            {item.progress && <p>{item.progress}</p>}
            {item.commit && (
              <div className={styles.meta}>
                {item.branch}{" "}
                <a href={url + "/commit/" + encodeURIComponent(item.commit)} target="_blank" rel="noreferrer">
                  {item.commit.slice(0, 8)}
                </a>
              </div>
            )}
          </li>
        ))}
      </ul>
    </details>
  );
}

export function IssueEvent({
  event,
  names,
  t,
}: {
  event: NonNullable<ScionIssue["timeline"]>[number];
  names: ScionIssue["actor_display_names"];
  t: TranslateFn;
}) {
  const { kind, actor, detail, created_at_ms } = event;
  const description =
    kind === "closed" && (detail === "completed" || detail === "not_planned")
      ? scionCloseReasonLabel(detail, t)
      : detail;
  return (
    <div>
      <strong>{scionActorName(names, actor)}</strong> {mapLabel(activityLabels, kind, t)}
      {description && <span> · {description}</span>} <IssueDate value={created_at_ms} />
    </div>
  );
}
