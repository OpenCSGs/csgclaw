import { useState } from "react";
import { useIsFetching, useQuery, useQueryClient } from "@tanstack/react-query";
import { ScionHeader } from "@/components/business/ChatSidePanel/ScionHeader";
import {
  CircleCheck,
  CircleDashed,
  CircleDot,
  CirclePause,
  ChevronRight,
  MessageCircle,
  Search,
  ShieldCheck,
} from "lucide-react";
import { SegmentedControl, TextInput } from "@/components/ui";
import { scionBoard, scionGraph, type ScionIssue } from "@/api/scionRooms";
import { isActiveScionAgent, scionActorName, scionURL } from "@/models/scion";
import {
  usesUnreadNotifications,
  type TranslateFn,
  type IMConversation,
  type IMUser,
  type UsersById,
} from "@/models/conversations";
import type { WorkspaceTask } from "@/models/tasks";
import { ScionPlan } from "./ScionPlan";
import { ScionFlowView } from "./ScionFlowView";
import { ScionIssueDetail } from "./ScionIssueDetail";
import styles from "./ScionPlan.module.css";
import panel from "./RoomTaskPanel.module.css";

type Props = {
  usersById?: UsersById;
  currentUserID?: string;
  room: IMConversation;
  tasks: readonly WorkspaceTask[];
  t: TranslateFn;
  onRefresh: () => void;
  loading: boolean;
  refreshing: boolean;
  error: string;
};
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
const issueStates = ["Review", "Blocked", "Active", "Ready", "Open", "Done"] as const;
type IssueState = (typeof issueStates)[number];

const stateLabel = {
  Review: "scionAwaitingReview",
  Blocked: "scionBlocked",
  Active: "scionActive",
  Ready: "scionReady",
  Open: "scionOpen",
  Done: "scionDone",
} as const;

const stateIcon = {
  Review: ShieldCheck,
  Blocked: CirclePause,
  Active: CircleDot,
  Ready: CircleDashed,
  Open: CircleDot,
  Done: CircleCheck,
};

function lane(issue: ScionIssue): IssueState {
  const stage = issue.claim?.stage || issue.claim?.last_stage;
  if (issue.state === "closed") return "Done";
  if (
    issue.blocked_triage ||
    issue.board_lane === "blocked" ||
    stage === "blocked" ||
    issue.relations?.some((r) => r.kind === "blocked_by" && (r.state === "open" || r.close_reason === "not_planned"))
  )
    return "Blocked";
  if (issue.awaiting_independent_review || ["review", "submitted"].includes(issue.board_lane)) return "Review";
  if (issue.claim || ["fixing", "in_progress", "claimed"].includes(issue.board_lane)) return "Active";
  if (issue.workspace_commit) return "Review";
  return issue.board_lane === "ready" ? "Ready" : "Open";
}

function IssueList({
  room,
  nodes,
  t,
  url,
  mentionableAgents,
}: {
  room: IMConversation;
  nodes: ScionIssue[];
  mentionableAgents: IMUser[];
  t: TranslateFn;
  url: string;
}) {
  const [filter, setFilter] = useState<IssueState | "All">("All");
  const [search, setSearch] = useState("");
  const [selection, setSelection] = useState<{ issue: ScionIssue; trigger: HTMLButtonElement }>();
  const query = search.trim().toLowerCase();
  const matches = nodes.filter(
    (issue) =>
      !query ||
      [issue.title, String(issue.number), "#" + issue.number].some((text) => text?.toLowerCase().includes(query)),
  );
  const groups = issueStates.map((state) => ({ state, issues: matches.filter((issue) => lane(issue) === state) }));
  const shown = groups.filter(({ state, issues }) => issues.length > 0 && (filter === "All" || filter === state));

  return (
    <>
      <div className={styles.issueToolbar}>
        <div className={styles.issueSearch}>
          <Search size={15} aria-hidden="true" />
          <TextInput
            size="sm"
            value={search}
            aria-label={t("scionIssueSearch")}
            placeholder={t("scionIssueSearch")}
            onChange={(event) => setSearch(event.target.value)}
          />
        </div>
        <div className={styles.filters}>
          <button type="button" aria-pressed={filter === "All"} onClick={() => setFilter("All")}>
            {t("scionAll")} <b>{matches.length}</b>
          </button>
          {groups
            .filter(({ state, issues }) => issues.length > 0 || state === filter)
            .map(({ state, issues }) => (
              <button
                key={state}
                type="button"
                data-lane={state}
                aria-pressed={filter === state}
                onClick={() => setFilter(state)}
              >
                {t(stateLabel[state])} <b>{issues.length}</b>
              </button>
            ))}
        </div>
      </div>
      {!shown.length && <p className={styles.empty}>{t("scionNoMatch")}</p>}
      {shown.map(({ state, issues }) => {
        const Icon = stateIcon[state];
        return (
          <section className={styles.issueGroup} key={state} data-lane={state}>
            <h3>
              <Icon size={15} aria-hidden="true" /> {t(stateLabel[state])} <span>{issues.length}</span>
            </h3>
            {issues.map((issue) => {
              const blocked = issue.relations
                ?.filter(
                  (item) =>
                    item.kind === "blocked_by" && (item.state === "open" || item.close_reason === "not_planned"),
                )
                .map((item) => "#" + item.number)
                .join(" · ");
              const owner = issue.claim
                ? scionActorName(issue.actor_display_names, issue.claim.agent_id, issue.claim.agent_name)
                : issue.assignees?.map((id) => scionActorName(issue.actor_display_names, id)).join(", ");
              const stage = stageName(issue.claim?.stage || issue.claim?.last_stage, t);
              const title = issue.title || "#" + issue.number;
              const step = issue.checkpoint_step || issue.step;
              return (
                <button
                  key={issue.number}
                  type="button"
                  className={styles.issueRow}
                  aria-label={"#" + issue.number + " " + title}
                  aria-haspopup="dialog"
                  onClick={(event) => setSelection({ issue, trigger: event.currentTarget })}
                >
                  <span className={styles.issueNumber}>#{issue.number}</span>
                  <span className={styles.issueMain}>
                    <strong title={title}>{title}</strong>
                    {owner ||
                    stage ||
                    blocked ||
                    step ||
                    issue.unlocks_count ||
                    issue.parent_number ||
                    issue.labels?.length ? (
                      <span className={styles.issueMeta}>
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
                    {issue.claim?.last_progress && (
                      <span className={styles.issueProgress}>{issue.claim.last_progress}</span>
                    )}
                  </span>
                  {!!issue.comments && (
                    <span className={styles.issueCount} title={t("scionComments")}>
                      <MessageCircle size={14} /> {issue.comments}
                    </span>
                  )}
                  <ChevronRight className={styles.issueArrow} size={15} aria-hidden="true" />
                </button>
              );
            })}
          </section>
        );
      })}
      {selection && (
        <ScionIssueDetail
          key={selection.issue.number}
          room={room.id}
          repository={room.scion_repository ?? ""}
          trigger={selection.trigger}
          issue={selection.issue}
          url={url}
          agents={mentionableAgents}
          canComment={!room.archived}
          t={t}
          onClose={() => setSelection(undefined)}
        />
      )}
    </>
  );
}

export function ScionTasks({ room, tasks, t, onRefresh, loading, refreshing, error, usersById, currentUserID }: Props) {
  const mentionableAgents =
    room.type === "on_demand"
      ? []
      : room.members
          .map((id) => usersById?.get(id))
          .filter((user): user is IMUser => Boolean(user && user.id !== currentUserID && isActiveScionAgent(user)));
  const [view, setView] = useState<"flow" | "plan" | "repo">(room.flow ? "flow" : "plan");
  const repoView = view === "repo";
  const flowView = view === "flow" && !!room.flow;
  const client = useQueryClient();
  const flowFetching = useIsFetching({ queryKey: ["scion-flow", room.id] }) > 0;
  const managed = !room.is_direct && !usesUnreadNotifications(room);
  const graph = useQuery({
    queryKey: ["scion-graph", room.id, repoView],
    queryFn: async ({ signal }) =>
      repoView ? scionGraph(room.id, signal) : { nodes: await scionBoard(room.id, signal), truncated: false },
    enabled: !flowView && (repoView || !managed),
    retry: false,
    refetchInterval: 15000,
  });
  const nodes = graph.data?.nodes ?? [];
  const repo = room.scion_repository ?? "";
  const url = scionURL(repo);
  return (
    <>
      <ScionHeader
        repo={repo}
        href={url + "/issues"}
        t={t}
        busy={flowView ? flowFetching : repoView || !managed ? graph.isFetching : loading || refreshing}
        onRefresh={() => {
          if (flowView) {
            void client.invalidateQueries({ queryKey: ["scion-flow", room.id] });
            void client.invalidateQueries({ queryKey: ["scion-issue", room.id] });
          } else if (repoView || !managed) {
            void graph.refetch();
            void client.invalidateQueries({ queryKey: ["scion-issue", room.id] });
          } else {
            onRefresh();
            void client.invalidateQueries({ queryKey: ["scion-board", room.id] });
          }
        }}
      />
      <div className={styles.switcher}>
        <SegmentedControl
          size="sm"
          label={t("scionTasks")}
          value={flowView ? "flow" : repoView ? "repo" : "plan"}
          onChange={(v) => setView(v === "repo" ? "repo" : v === "flow" ? "flow" : "plan")}
          options={[
            ...(room.flow ? [{ value: "flow", label: t("flowTab") }] : []),
            { value: "plan", label: t("scionRoomPlan") },
            { value: "repo", label: t("scionIssues") },
          ]}
        />
      </div>
      {flowView ? (
        <ScionFlowView room={room} t={t} mentionableAgents={mentionableAgents} />
      ) : repoView || !managed ? (
        <div className={styles.plan} key={String(repoView)}>
          {graph.isError ? (
            <p role="alert">{t("scionFailed")}</p>
          ) : graph.isLoading ? (
            <p role="status">{t("scionWorking")}</p>
          ) : !nodes.length ? (
            <p className={styles.empty}>{t(repoView ? "scionNoIssues" : "scionNoRoom")}</p>
          ) : null}
          {graph.data?.truncated && (
            <a href={url + "/issues"} target="_blank" rel="noreferrer">
              {t("scionPartial")}
            </a>
          )}
          {nodes.length > 0 && (
            <IssueList room={room} nodes={nodes} url={url} t={t} mentionableAgents={mentionableAgents} />
          )}
        </div>
      ) : loading ? (
        <p role="status" className={panel.message}>
          {t("roomPlanLoading")}
        </p>
      ) : error ? (
        <p role="alert" className={panel.message}>
          {t("roomPlanLoadFailed")} {error}
        </p>
      ) : (
        <ScionPlan room={room} tasks={tasks} t={t} />
      )}
    </>
  );
}
