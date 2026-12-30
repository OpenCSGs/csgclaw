import { ScionContext } from "@/components/business/ScionContext";
import { useContext, useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowDownWideNarrow, CircleCheck, CircleDot, List, Layers } from "lucide-react";
import { roomFlow, scionEpics, searchScionIssues, type ScionGraphEdge, type ScionIssue } from "@/api/scionRooms";
import { Button, SegmentedControl, Select } from "@/components/ui";
import { ScionFlowGraph } from "@/components/business/ScionFlowGraph";
import type { IMConversation, IMUser, TranslateFn } from "@/models/conversations";
import { issueDependencies, issueOwners, issueStates, lane, stateLabel } from "@/models/scionIssues";
import {
  compareIssues,
  issueFilterOptions,
  issueSorts,
  matchesIssueFilters,
  type IssueFilters,
} from "@/models/scionIssueFilters";
import { ScionListFilters } from "./ScionListFilters";
import { ScionIssueDetail } from "./ScionIssueDetail";
import { ScionIssueList } from "./ScionIssueList";
import styles from "./ScionPlan.module.css";

const filters = [
  { value: "open", label: "scionFilterOpen", Icon: CircleDot },
  { value: "closed", label: "scionFilterClosed", Icon: CircleCheck },
  { value: "all", label: "scionAll", Icon: List },
] as const;
const tones = {
  Review: "review",
  Blocked: "waiting",
  Deferred: "waiting",
  Active: "active",
  Ready: "ready",
  Open: "ready",
  Done: "done",
} as const;
const groupLabels = {
  state: "scionByState",
  agent: "scionByAgent",
  epic: "scionByEpic",
  none: "scionUngrouped",
} as const;

export function ScionIssueBrowser({
  room,
  nodes,
  edges,
  t,
  url,
  mentionableAgents,
  onReferenceIssue,
}: {
  room: IMConversation;
  nodes: ScionIssue[];
  edges?: ScionGraphEdge[];
  t: TranslateFn;
  url: string;
  mentionableAgents: IMUser[];
  onReferenceIssue?: (issue: Pick<ScionIssue, "number" | "title">) => void;
}) {
  const actions = useContext(ScionContext);
  const [search, setSearch] = useState("");
  const [criteria, setCriteria] = useState<IssueFilters>({});
  const fields = useMemo(() => issueFilterOptions(nodes, t), [nodes, t]);
  const [sort, setSort] = useState<keyof typeof issueSorts>("newest");
  const [view, setView] = useState("list");
  const [group, setGroup] = useState<keyof typeof groupLabels>("state");
  const [filter, setFilter] = useState<(typeof filters)[number]["value"]>("open");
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
  const [term, setTerm] = useState("");
  // Number lookups are local. Wait for typing to pause before asking Scion to search bodies.
  const searchText = /^#\d*$/.test(query) ? "" : query;
  useEffect(() => {
    const timer = window.setTimeout(() => setTerm(searchText), 300);
    return () => window.clearTimeout(timer);
  }, [searchText]);
  const fullText = useQuery({
    queryKey: ["scion-issue-search", room.id, searchText],
    queryFn: ({ signal }) => searchScionIssues(room.id, searchText, signal),
    enabled: !!searchText && term === searchText,
    retry: false,
    refetchInterval: 15000,
  });
  const searching = !!searchText && fullText.isPending;
  const numbers = new Set(fullText.isError ? [] : fullText.data?.issues?.map((issue) => issue.number));
  const matches = nodes.filter(
    (issue) =>
      matchesIssueFilters(issue, criteria) &&
      (!query ||
        numbers.has(issue.number) ||
        [issue.title, issue.body, `#${issue.number}`].some((s) => s?.toLowerCase().includes(query))),
  );
  const results = {
    open: matches.filter((issue) => issue.state !== "closed"),
    closed: matches.filter((issue) => issue.state === "closed"),
    all: matches,
  };
  const issues = results[filter].sort((a, b) => compareIssues(a, b, sort));
  const groups = new Map<string, ScionIssue[]>();
  const epicTitles = new Map<string, string>();
  const missingEpics = new Set<number>();
  if (group === "state") for (const state of issueStates) groups.set(state, []);
  for (const issue of issues) {
    let keys: string[];
    if (group === "none") keys = ["none"];
    else if (group === "state") keys = [lane(issue)];
    else if (group === "agent") {
      keys = issueOwners(issue);
      if (!keys.length) keys = [t("scionNoOwner")];
    } else {
      const parent = issue.parent_number || (issue.kind === "epic" || issue.child_summary?.total ? issue.number : 0);
      const external =
        issue.parent_repo &&
        issue.parent_repo !== issue.repo &&
        issue.parent_repo.replace(/^user\//, "") !== room.scion_repository?.replace(/^user\//, "");
      const key = parent ? `#${parent}` : t("scionNoEpic");
      keys = [external && parent ? `${key} ${issue.parent_repo}` : key];
      if (parent && !external) {
        const title = byNumber.get(parent)?.title?.trim();
        if (title) epicTitles.set(key, title);
        else missingEpics.add(parent);
      }
    }
    for (const key of keys) {
      const bucket = groups.get(key) ?? [];
      bucket.push(issue);
      groups.set(key, bucket);
    }
  }
  const epics = useQuery({
    queryKey: ["scion-issue", room.id, "epics"],
    queryFn: ({ signal }) => scionEpics(room.id, signal),
    enabled: view === "list" && missingEpics.size > 0,
    staleTime: 60000,
    refetchInterval: 60000,
    retry: false,
  });
  for (const epic of epics.data?.issues ?? []) {
    if (missingEpics.has(epic.number) && epic.title.trim()) epicTitles.set(`#${epic.number}`, epic.title.trim());
  }
  const select = (issue: ScionIssue, trigger: HTMLButtonElement, fromList = false) =>
    actions?.openIssue ? actions.openIssue(issue, trigger, fromList) : setSelection({ issue, trigger });
  const { blockers, criticalEdges } = issueDependencies(nodes, edges, room.scion_repository);
  const graphNumbers = new Set(matches.map((issue) => issue.number));
  if (view === "graph" && matches.length < nodes.length) {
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
        <ScionListFilters
          fields={fields}
          title={t("scionIssueFilters")}
          placeholder={t("scionIssueSearch")}
          toggle={{
            label: t("scionHandoffsOnly"),
            checked: !!criteria.handoffs,
            onChange: (handoffs) => setCriteria({ ...criteria, handoffs }),
          }}
          filters={criteria}
          onChange={setCriteria}
          search={search}
          onSearch={setSearch}
          t={t}
        />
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
            <div className={styles.displayOptions}>
              <Select
                size="sm"
                value={sort}
                onValueChange={(value) => setSort(value as keyof typeof issueSorts)}
                triggerProps={{ "aria-label": t("scionIssueSort"), title: t(issueSorts[sort]) }}
                selectedLabel={
                  <span className={styles.optionLabel}>
                    <ArrowDownWideNarrow size={15} />
                    <span>{t(issueSorts[sort])}</span>
                  </span>
                }
                contentProps={{ align: "end" }}
                contentClassName={styles.issueGroupMenu}
                options={Object.entries(issueSorts).map(([value, label]) => ({ value, label: t(label) }))}
              />
              <Select
                size="sm"
                value={group}
                onValueChange={(value) => setGroup(value as keyof typeof groupLabels)}
                triggerProps={{ "aria-label": t("scionIssueGroup"), title: t(groupLabels[group]) }}
                selectedLabel={
                  <span className={styles.optionLabel}>
                    <Layers size={15} />
                    <span>{t(groupLabels[group])}</span>
                  </span>
                }
                contentProps={{ align: "end" }}
                contentClassName={styles.issueGroupMenu}
                options={Object.entries(groupLabels).map(([value, label]) => ({ value, label: t(label) }))}
              />
            </div>
          )}
        </div>
        {view === "list" && (
          <div className={styles.filters} role="group" aria-label={t("scionIssueStatusFilter")}>
            {filters.map(({ value, label, Icon }) => (
              <button
                key={value}
                type="button"
                aria-pressed={filter === value}
                data-state={value}
                onClick={() => setFilter(value)}
              >
                <Icon size={15} aria-hidden="true" />
                {t(label)} <b>{results[value].length}</b>
              </button>
            ))}
          </div>
        )}
      </div>
      {searching && (
        <p role="status" className={styles.searchNotice}>
          {t("scionSearching")}
        </p>
      )}
      {fullText.isError && (
        <p role="alert">
          {t("scionSearchFailed")}{" "}
          <Button size="sm" variant="linkColor" onClick={() => void fullText.refetch()}>
            {t("retry")}
          </Button>
        </p>
      )}
      {(fullText.data?.truncated || (view === "list" && missingEpics.size > 0 && epics.data?.truncated)) && (
        <a href={url + "/issues"} target="_blank" rel="noreferrer">
          {t("scionPartial")}
        </a>
      )}
      {!searching &&
        (!fullText.isError || matches.length > 0) &&
        (view === "graph" ? !matches.length : !issues.length) && (
          <div className={styles.empty}>
            <p>{t("scionNoMatch")}</p>
            {matches.length ? (
              <Button size="sm" variant="linkColor" onClick={() => setFilter("all")}>
                {t("scionSeeAllMatches", { count: matches.length })}
              </Button>
            ) : (
              <Button
                size="sm"
                variant="linkColor"
                onClick={() => {
                  setCriteria({});
                  setSearch("");
                }}
              >
                {t("scionResetSearch")}
              </Button>
            )}
          </div>
        )}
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
        <ScionIssueList
          onReference={onReferenceIssue}
          key={JSON.stringify([room.id, query, filter, group, sort, criteria])}
          groups={groups}
          epicTitles={epicTitles}
          group={group}
          t={t}
          onSelect={(issue, trigger) => select(issue, trigger, true)}
        />
      )}
      {selection && (
        <ScionIssueDetail
          key={selection.issue.number}
          room={room.id}
          repository={room.scion_repository ?? ""}
          trigger={selection.trigger}
          issue={selection.issue}
          remoteMembers={room.scion_remote_members}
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
