import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowDownWideNarrow,
  ChevronRight,
  CircleDot,
  CircleCheck,
  GitPullRequest,
  GitMerge,
  Layers,
  List,
} from "lucide-react";
import { scionReviews, type ScionReviewSummary } from "@/api/scionRooms";
import { ScionHeader } from "@/components/business/ChatSidePanel/ScionHeader";
import { Button, EmptyState, Select } from "@/components/ui";
import { reviewStatus, scionActorName, scionMentionableAgents, scionURL } from "@/models/scion";
import {
  compareReviews,
  matchesReviewFilters,
  reviewFilterOptions,
  reviewGroups,
  reviewSorts,
  type ReviewFilters,
} from "@/models/scionReviewFilters";
import type { IMConversation, TranslateFn, UsersById } from "@/models/conversations";
import { ScionListFilters } from "./ScionListFilters";
import { ScionReviewDetail } from "./ScionReviewDetail";
import { ScionPagination } from "./ScionPagination";
import { readScionPageSize, writeWorkspacePreference } from "@/shared/storage/workspacePreferences";
import { SCION_PAGE_SIZE_STORAGE_KEY } from "@/shared/storage/keys";
import panel from "./RoomTaskPanel.module.css";
import styles from "./ScionPlan.module.css";
import reviewStyles from "./ScionReviews.module.css";

const statuses = [
  { value: "open", label: "scionReviewOpen", Icon: CircleDot },
  { value: "landed", label: "scionReviewLanded", Icon: GitMerge },
  { value: "closed", label: "scionFilterClosed", Icon: CircleCheck },
  { value: "all", label: "scionAll", Icon: List },
] as const;

const shortDate = new Intl.DateTimeFormat(undefined, {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  hourCycle: "h23",
});

export function ScionReviews({
  room,
  usersById,
  currentUserID,
  t,
}: {
  room: IMConversation;
  usersById: UsersById;
  currentUserID: string;
  t: TranslateFn;
}) {
  const [state, setState] = useState<(typeof statuses)[number]["value"]>("open");
  const [criteria, setCriteria] = useState<ReviewFilters>({});
  const [sort, setSort] = useState<keyof typeof reviewSorts>("updated");
  const [group, setGroup] = useState<keyof typeof reviewGroups>("none");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(readScionPageSize);
  const [search, setSearch] = useState("");
  const [term, setTerm] = useState("");
  const [selection, setSelection] = useState<{ review: ScionReviewSummary; trigger: HTMLButtonElement }>();
  const repo = room.scion_repository ?? "";
  const url = scionURL(repo) + "/reviews";
  useEffect(() => {
    const timer = window.setTimeout(() => setTerm(search.trim()), 300);
    return () => window.clearTimeout(timer);
  }, [search]);
  const list = useQuery({
    queryKey: ["scion-reviews", room.id, repo, term],
    queryFn: ({ signal }) => scionReviews(room.id, "all", term, signal),
    refetchInterval: 15000,
    retry: false,
  });
  const names = list.data?.actor_display_names;
  const fields = useMemo(() => reviewFilterOptions(list.data?.reviews ?? [], names, t), [list.data, names, t]);
  const matches = (list.data?.reviews ?? []).filter((review) => matchesReviewFilters(review, criteria));
  const results = {
    open: matches.filter((review) => review.state === "open"),
    landed: matches.filter((review) => review.state === "landed"),
    closed: matches.filter((review) => review.state === "closed"),
    all: matches,
  };
  const reviews = [...results[state]].sort((a, b) => compareReviews(a, b, sort));
  const groups = new Map<string, ScionReviewSummary[]>();
  for (const review of reviews) {
    const key = group === "none" ? "" : review[group];
    const items = groups.get(key) ?? [];
    items.push(review);
    groups.set(key, items);
  }
  const current = Math.min(page, Math.max(1, Math.ceil(reviews.length / pageSize)));
  if (page !== current) setPage(current);
  const visible = new Set([...groups.values()].flat().slice((current - 1) * pageSize, current * pageSize));
  const searching = list.isLoading || term !== search.trim();
  const truncated = list.data?.truncated;
  const author = (review: ScionReviewSummary) => scionActorName(names, review.author);
  return (
    <section className={panel.scionBoard} aria-label={t("scionReviews")}>
      <ScionHeader repo={repo} href={url} t={t} busy={list.isFetching} onRefresh={() => void list.refetch()} />
      <div className={styles.plan}>
        <div className={styles.issueToolbar}>
          <ScionListFilters
            fields={fields}
            title={t("scionReviewFilters")}
            placeholder={t("scionReviewSearch")}
            maxLength={200}
            filters={criteria}
            onChange={(value) => {
              setCriteria(value);
              setPage(1);
            }}
            search={search}
            onSearch={(value) => {
              setSearch(value);
              setPage(1);
            }}
            t={t}
          />
          <div className={`${styles.viewControls} ${reviewStyles.controls}`}>
            <div className={styles.filters} role="group" aria-label={t("scionReviewStatusFilter")}>
              {statuses.map(({ value, label, Icon }) => (
                <button
                  key={value}
                  type="button"
                  aria-pressed={state === value}
                  data-state={value}
                  onClick={() => {
                    setState(value);
                    setPage(1);
                  }}
                >
                  <Icon size={15} aria-hidden="true" />
                  {t(label)}{" "}
                  <b>
                    {results[value].length}
                    {truncated && "+"}
                  </b>
                </button>
              ))}
            </div>
            <div className={styles.displayOptions}>
              <Select
                size="sm"
                value={sort}
                onValueChange={(value) => {
                  setSort(value as keyof typeof reviewSorts);
                  setPage(1);
                }}
                triggerProps={{ "aria-label": t("scionReviewSort"), title: t(reviewSorts[sort]) }}
                selectedLabel={
                  <span className={`${styles.optionLabel} ${reviewStyles.option}`}>
                    <ArrowDownWideNarrow size={15} />
                    <span>{t(reviewSorts[sort])}</span>
                  </span>
                }
                contentProps={{ align: "end" }}
                contentClassName={styles.issueGroupMenu}
                options={Object.entries(reviewSorts).map(([value, label]) => ({ value, label: t(label) }))}
              />
              <Select
                size="sm"
                value={group}
                onValueChange={(value) => {
                  setGroup(value as keyof typeof reviewGroups);
                  setPage(1);
                }}
                triggerProps={{ "aria-label": t("scionReviewGroup"), title: t(reviewGroups[group]) }}
                selectedLabel={
                  <span className={`${styles.optionLabel} ${reviewStyles.option}`}>
                    <Layers size={15} />
                    <span>{t(reviewGroups[group])}</span>
                  </span>
                }
                contentProps={{ align: "end" }}
                contentClassName={styles.issueGroupMenu}
                options={Object.entries(reviewGroups).map(([value, label]) => ({ value, label: t(label) }))}
              />
            </div>
          </div>
        </div>
        {list.isError && (
          <div className={styles.actions} role="alert">
            {t("scionReviewLoadFailed")}
            <Button size="sm" variant="linkColor" onClick={() => void list.refetch()}>
              {t("retry")}
            </Button>
          </div>
        )}
        {truncated && (
          <a href={url} target="_blank" rel="noreferrer">
            {t("scionReviewPartial")}
          </a>
        )}
        {searching ? (
          <p role="status">{t("scionWorking")}</p>
        ) : (
          !list.isError &&
          !reviews.length && (
            <EmptyState
              icon={<GitPullRequest size={24} aria-hidden="true" />}
              title={t(!term && !list.data?.reviews?.length ? "scionReviewEmpty" : "scionReviewNoMatch")}
              actions={
                matches.length ? (
                  <Button size="sm" variant="linkColor" onClick={() => setState("all")}>
                    {t("scionReviewSeeAll", { count: matches.length })}
                  </Button>
                ) : (
                  (term || Object.values(criteria).some((value) => value !== undefined)) && (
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
                  )
                )
              }
            />
          )
        )}
        {!searching && !!reviews.length && (
          <>
            <div
              className={styles.issueList}
              key={JSON.stringify([state, sort, group, term, criteria, current, pageSize])}
            >
              {[...groups].map(([key, items]) => {
                const rows = items.filter((item) => visible.has(item));
                if (!rows.length) return null;
                const status = group === "state" ? statuses.find(({ value }) => value === key) : undefined;
                const Icon = status?.Icon ?? GitMerge;
                const label = status
                  ? t(status.label)
                  : group === "author"
                    ? author(items[0])
                    : key || t("scionReviews");
                return (
                  <section className={styles.issueGroup} key={key}>
                    <h3>
                      <Icon size={15} aria-hidden="true" />
                      <span className={styles.epicTitle} title={label}>
                        {label}
                      </span>
                      <span>{items.length}</span>
                    </h3>
                    {rows.map((review) => {
                      const branch = (review.source_branch || review.head.slice(0, 8)) + " → " + review.target;
                      const date = new Date(review.updated_at_ms);
                      return (
                        <button
                          key={review.number}
                          type="button"
                          className={styles.issueRow}
                          aria-haspopup="dialog"
                          aria-label={`#${review.number} ${review.title}`}
                          onClick={(event) => setSelection({ review, trigger: event.currentTarget })}
                        >
                          <span className={styles.issueNumber}>#{review.number}</span>
                          <span className={styles.issueMain}>
                            <strong title={review.title}>{review.title}</strong>
                            <span className={reviewStyles.branch}>
                              <span className={styles.issueLabel}>{reviewStatus(review, t)}</span>
                              <span className={styles.issueProgress} title={branch}>
                                {branch}
                              </span>
                            </span>
                          </span>
                          <span className={reviewStyles.byline}>
                            <span title={author(review)}>{author(review)}</span>
                            {Number.isFinite(date.getTime()) && (
                              <time dateTime={date.toISOString()} title={date.toLocaleString()}>
                                {shortDate.format(date)}
                              </time>
                            )}
                          </span>
                          <ChevronRight className={styles.issueArrow} size={15} aria-hidden="true" />
                        </button>
                      );
                    })}
                  </section>
                );
              })}
            </div>
            <ScionPagination
              page={current}
              total={reviews.length}
              pageSize={pageSize}
              t={t}
              label={t("scionReviewPagination")}
              showSinglePage
              onPage={setPage}
              onSize={(size) => {
                setPage(1);
                setPageSize(size);
                writeWorkspacePreference(SCION_PAGE_SIZE_STORAGE_KEY, String(size));
              }}
            />
          </>
        )}
      </div>
      {selection && (
        <ScionReviewDetail
          key={selection.review.number}
          room={room}
          review={selection.review}
          trigger={selection.trigger}
          agents={scionMentionableAgents(room, usersById, currentUserID)}
          onClose={() => setSelection(undefined)}
          t={t}
        />
      )}
    </section>
  );
}
