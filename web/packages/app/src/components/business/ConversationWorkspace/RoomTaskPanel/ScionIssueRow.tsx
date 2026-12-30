import { useContext } from "react";
import { ScionContext } from "@/components/business/ScionContext";
import { IconButton, Tooltip } from "@/components/ui";
import { Check, ChevronRight, MessageCircle } from "lucide-react";
import { QuoteIcon } from "@/components/business/Icons";
import type { ScionIssue } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { issueOwners, issueKindLabel, lane, stateLabel } from "@/models/scionIssues";
import styles from "./ScionPlan.module.css";

const stages = {
  plan: "scionPlanStage",
  impl: "scionImplStage",
  test: "scionTestStage",
  review: "scionReviewStage",
  blocked: "scionBlocked",
} as const;
function stageName(value: string | undefined, t: TranslateFn) {
  return value && Object.hasOwn(stages, value) ? t(stages[value as keyof typeof stages]) : value;
}
export function ScionIssueRow({
  issue,
  t,
  showState,
  current,
  onFocus,
  onSelect,
  onReference,
}: {
  issue: ScionIssue;
  t: TranslateFn;
  showState: boolean;
  current: boolean;
  onFocus: () => void;
  onReference?: (issue: ScionIssue) => void;
  onSelect: (issue: ScionIssue, trigger: HTMLButtonElement) => void;
}) {
  const actions = useContext(ScionContext);
  const blocked = issue.relations
    ?.filter((item) => item.kind === "blocked_by" && (item.state === "open" || item.close_reason === "not_planned"))
    .map((item) => "#" + item.number)
    .join(" · ");
  const owner = issueOwners(issue).join(", ");
  const stage = stageName(issue.claim?.stage || issue.claim?.last_stage, t);
  const title = issue.title || "#" + issue.number;
  const step = issue.checkpoint_step || issue.step;
  const picked = actions?.selected({ issue });
  const label = t(picked ? "scionInDraft" : "scionCite");
  const row = (
    <button
      type="button"
      className={styles.issueRow}
      data-issue-number={issue.number}
      aria-current={current || undefined}
      onFocus={onFocus}
      aria-label={"#" + issue.number + " " + title}
      aria-haspopup={actions?.openIssue ? undefined : "dialog"}
      onClick={(event) => onSelect(issue, event.currentTarget)}
    >
      <span className={styles.issueNumber}>#{issue.number}</span>
      <span className={styles.issueMain}>
        <strong title={title}>{title}</strong>
        {showState ||
        issue.is_handoff ||
        issue.kind ||
        owner ||
        stage ||
        blocked ||
        step ||
        issue.unlocks_count ||
        issue.parent_number ||
        issue.labels?.length ? (
          <span className={styles.issueMeta}>
            {issue.kind && <span className={styles.issueLabel}>{issueKindLabel(issue.kind, t)}</span>}
            {issue.is_handoff && <span className={styles.issueLabel}>{t("scionHandoff")}</span>}
            {showState && <span>{t(stateLabel[lane(issue)])}</span>}
            {owner && <span>{owner}</span>}
            {stage && <span>{stage}</span>}
            {!!step && <span>{t("scionIssueStep", { n: step })}</span>}
            {!!issue.unlocks_count && <span>{t("scionIssueUnlocks", { n: issue.unlocks_count })}</span>}
            {blocked && <span>{t("scionDepends", { items: blocked })}</span>}
            {!!issue.parent_number && <span title={t("scionIssueParent")}>↳ #{issue.parent_number}</span>}
            {issue.labels?.slice(0, 2).map((label) => (
              <span key={label} className={styles.issueLabel}>
                {label}
              </span>
            ))}
          </span>
        ) : null}
        {issue.claim?.last_progress && <span className={styles.issueProgress}>{issue.claim.last_progress}</span>}
      </span>
      {!!issue.comments && (
        <span className={styles.issueCount} title={t("scionComments")}>
          <MessageCircle size={14} /> {issue.comments}
        </span>
      )}
      <ChevronRight className={styles.issueArrow} size={15} aria-hidden="true" />
    </button>
  );
  if (!actions)
    return (
      <div className={styles.referenceRow}>
        {row}
        {onReference && (
          <IconButton
            size="sm"
            variant="tertiaryGray"
            icon={<QuoteIcon />}
            iconSize={16}
            label={t("scionReferenceIssueToComposer", { number: "#" + issue.number })}
            onClick={() => onReference(issue)}
          />
        )}
      </div>
    );
  return (
    <div className={styles.referenceRow} data-picked={picked}>
      {row}
      <Tooltip disableHoverableContent contentProps={{ side: "top", align: "end", sideOffset: 6 }} content={label}>
        <IconButton
          size="sm"
          variant="tertiaryGray"
          label={label + " #" + issue.number}
          iconSize={16}
          icon={picked ? <Check /> : <QuoteIcon />}
          disabled={actions.disabled}
          aria-disabled={picked || actions.disabled}
          onClick={() => {
            if (!picked) actions.cite({ issue });
          }}
        />
      </Tooltip>
    </div>
  );
}
