import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { CircleCheck, CircleDashed, CircleDot, CirclePause, Clock, Layers, ShieldCheck, Users } from "lucide-react";
import { roomFlow, type ScionGraphEdge, type ScionIssue } from "@/api/scionRooms";
import { SegmentedControl, SelectContent, SelectItem, SelectRoot, SelectTrigger, SelectValue } from "@/components/ui";
import { ScionFlowGraph } from "@/components/business/ScionFlowGraph";
import type { IMConversation, IMUser, TranslateFn } from "@/models/conversations";
import { issueDependencies, issueOwners, issueStates, lane, stateLabel, type IssueState } from "@/models/scionIssues";
import { ScionIssueDetail } from "./ScionIssueDetail";
import { ScionIssueRow } from "./ScionIssueRow";
import styles from "./ScionPlan.module.css";

const icons = {
  Review: ShieldCheck,
  Blocked: CirclePause,
  Deferred: Clock,
  Active: CircleDot,
  Ready: CircleDashed,
  Open: CircleDot,
  Done: CircleCheck,
};
const tones = {
  Review: "review",
  Blocked: "waiting",
  Deferred: "waiting",
  Active: "active",
  Ready: "ready",
  Open: "ready",
  Done: "done",
} as const;
const groupLabels = { state: "scionByState", agent: "scionByAgent", epic: "scionByEpic" } as const;

export function ScionIssueBrowser({
  room,
  nodes,
  edges,
  search,
  t,
  url,
  mentionableAgents,
}: {
  room: IMConversation;
  nodes: ScionIssue[];
  edges?: ScionGraphEdge[];
  search: string;
  t: TranslateFn;
  url: string;
  mentionableAgents: IMUser[];
}) {
  const [view, setView] = useState("list");
  const [group, setGroup] = useState<keyof typeof groupLabels>("state");
  const [filter, setFilter] = useState<IssueState | "All">("All");
  const [selection, setSelection] = useState<{ issue: ScionIssue; trigger: HTMLButtonElement }>();
  const flow = useQuery({
    queryKey: ["scion-flow", room.id],
    queryFn: ({ signal }) => roomFlow(room.id, signal),
    enabled: Boolean(selection && room.flow),
    placeholderData: room.flow,
    retry: false,
    refetchInterval: 8000,
  });
  const byNumber = new Map(nodes.map((issue) => [issue.number, issue]));
  const query = search.trim().toLowerCase();
  const matches = nodes.filter(
    (issue) => !query || [issue.title, `#${issue.number}`].some((s) => s?.toLowerCase().includes(query)),
  );
  const counts = new Map(issueStates.map((state) => [state, matches.filter((issue) => lane(issue) === state).length]));
  const issues = filter === "All" ? matches : matches.filter((issue) => lane(issue) === filter);
  const groups = new Map<string, ScionIssue[]>();
  if (group === "state") for (const state of issueStates) groups.set(state, []);
  for (const issue of issues) {
    let keys: string[];
    if (group === "state") keys = [lane(issue)];
    else if (group === "agent") {
      keys = issueOwners(issue);
      if (!keys.length) keys = [t("scionNoOwner")];
    } else {
      const parent = issue.parent_number || (issue.kind === "epic" || issue.child_summary?.total ? issue.number : 0);
      const external =
        issue.parent_repo &&
        issue.parent_repo !== issue.repo &&
        issue.parent_repo.replace(/^user\//, "") !== room.scion_repository?.replace(/^user\//, "");
      const title = external ? issue.parent_repo : byNumber.get(parent)?.title;
      keys = [parent ? [`#${parent}`, title].filter(Boolean).join(" ") : t("scionNoEpic")];
    }
    for (const key of keys) {
      const bucket = groups.get(key) ?? [];
      bucket.push(issue);
      groups.set(key, bucket);
    }
  }
  const select = (issue: ScionIssue, trigger: HTMLButtonElement) => setSelection({ issue, trigger });
  const { blockers, criticalEdges } = issueDependencies(nodes, edges, room.scion_repository);
  const graphNumbers = new Set(matches.map((issue) => issue.number));
  if (query && view === "graph") {
    const matched = new Set(graphNumbers);
    for (const [dependent, prerequisites] of blockers) {
      for (const prerequisite of prerequisites) {
        if (matched.has(dependent)) graphNumbers.add(prerequisite);
        if (matched.has(prerequisite)) graphNumbers.add(dependent);
      }
    }
  }
  const graphStages =
    view === "graph"
      ? nodes
          .filter((issue) => graphNumbers.has(issue.number))
          .map((issue) => {
            const dependencies = Array.from(blockers.get(issue.number) ?? []);
            const state = lane(issue);
            return {
              id: String(issue.number),
              issue: issue.number,
              layer: issue.layer,
              title: issue.title || `#${issue.number}`,
              owner: issueOwners(issue).join(", "),
              depends_on: dependencies.map(String),
              dependenciesLabel: dependencies.length
                ? t("scionDepends", { items: dependencies.map((n) => `#${n}`).join(", ") })
                : "",
              status: tones[state],
              statusLabel: t(stateLabel[state]),
            };
          })
      : [];
  return (
    <>
      <div className={styles.issueToolbar}>
        <div className={styles.viewControls}>
          <SegmentedControl
            size="sm"
            label={t("scionIssueView")}
            value={view}
            onChange={setView}
            options={[
              { value: "list", label: t("scionIssueList") },
              { value: "graph", label: t("scionDependencyView") },
            ]}
          />
          {view === "list" && (
            <SelectRoot
              value={group}
              onValueChange={(v) => {
                if (Object.hasOwn(groupLabels, v)) setGroup(v as keyof typeof groupLabels);
              }}
            >
              <SelectTrigger aria-label={t("scionIssueGroup")} size="sm">
                <SelectValue />
              </SelectTrigger>
              <SelectContent align="end" collisionPadding={12} className={styles.issueGroupMenu}>
                {Object.entries(groupLabels).map(([key, label]) => (
                  <SelectItem value={key} key={key}>
                    {t(label)}
                  </SelectItem>
                ))}
              </SelectContent>
            </SelectRoot>
          )}
        </div>
        {view === "list" && (
          <div className={styles.filters}>
            <button type="button" aria-pressed={filter === "All"} onClick={() => setFilter("All")}>
              {t("scionAll")} <b>{matches.length}</b>
            </button>
            {issueStates
              .filter((state) => counts.get(state) || filter === state)
              .map((state) => (
                <button key={state} type="button" aria-pressed={filter === state} onClick={() => setFilter(state)}>
                  {t(stateLabel[state])} <b>{counts.get(state)}</b>
                </button>
              ))}
          </div>
        )}
      </div>
      {(view === "graph" ? !matches.length : !issues.length) && <p className={styles.empty}>{t("scionNoMatch")}</p>}
      {view === "graph" ? (
        <ScionFlowGraph
          horizontal
          criticalEdges={criticalEdges}
          stages={graphStages}
          t={t}
          label={t("scionDependencyView")}
          onSelect={(stage, trigger) => {
            const issue = byNumber.get(stage.issue!);
            if (issue) select(issue, trigger);
          }}
        />
      ) : (
        [...groups]
          .filter(([, items]) => items.length)
          .map(([key, items]) => {
            const Icon = group === "state" ? icons[key as IssueState] : group === "agent" ? Users : Layers;
            return (
              <section className={styles.issueGroup} key={key} data-lane={group === "state" ? key : undefined}>
                <h3>
                  <Icon size={15} aria-hidden="true" />
                  {group === "state" ? t(stateLabel[key as IssueState]) : key}
                  <span>{items.length}</span>
                </h3>
                {items.map((issue) => (
                  <ScionIssueRow
                    key={issue.number}
                    issue={issue}
                    showState={group !== "state"}
                    t={t}
                    onSelect={select}
                  />
                ))}
              </section>
            );
          })
      )}
      {selection && (
        <ScionIssueDetail
          key={selection.issue.number}
          room={room.id}
          repository={room.scion_repository ?? ""}
          trigger={selection.trigger}
          issue={selection.issue}
          flow={flow.data}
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
