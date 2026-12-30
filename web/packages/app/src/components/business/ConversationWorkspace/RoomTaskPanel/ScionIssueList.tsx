import { useContext, useLayoutEffect, useRef, useState } from "react";
import { ScionContext } from "@/components/business/ScionContext";
import { CircleCheck, CircleDashed, CircleDot, CirclePause, Clock, Layers, ShieldCheck, Users } from "lucide-react";
import type { ScionIssue } from "@/api/scionRooms";
import { SCION_PAGE_SIZE_STORAGE_KEY } from "@/shared/storage/keys";
import { readScionPageSize, writeWorkspacePreference } from "@/shared/storage/workspacePreferences";
import { ScionPagination } from "./ScionPagination";
import type { TranslateFn } from "@/models/conversations";
import { stateLabel, type IssueState } from "@/models/scionIssues";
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

export function ScionIssueList({
  groups,
  epicTitles,
  group,
  t,
  onSelect,
  onReference,
}: {
  groups: Map<string, ScionIssue[]>;
  epicTitles: ReadonlyMap<string, string>;
  group: "state" | "agent" | "epic" | "none";
  t: TranslateFn;
  onSelect: (issue: ScionIssue, trigger: HTMLButtonElement) => void;
  onReference?: (issue: Pick<ScionIssue, "number" | "title">) => void;
}) {
  // Follow the displayed group order. An issue assigned to multiple agents
  // occupies one slot and stays on the same page under all of its owners.
  const issues = [...new Set([...groups.values()].flat())];
  const actions = useContext(ScionContext);
  const list = useRef<HTMLDivElement>(null);
  const position = useRef<{ trigger: HTMLButtonElement; top: number; number: number } | null>(null);
  const [currentRow, setCurrentRow] = useState<{ group: string; number: number }>();
  const pendingFocus = useRef<number | null>(null);
  const [pageSize, setPageSize] = useState(readScionPageSize);
  const count = Math.ceil(issues.length / pageSize);
  const [page, setPage] = useState(1);
  const number = actions?.listIssueNumber;
  const publish = actions?.setIssueNavigation;
  const index = number == null ? -1 : issues.findIndex((item) => item.number === number);
  const current = index >= 0 ? Math.floor(index / pageSize) + 1 : Math.min(page, Math.max(count, 1));
  if (page !== current) setPage(current);

  // Publish just the two neighbors from the live, filtered list, including across page boundaries.
  const previousNumber = issues[index - 1]?.number;
  const previousTitle = issues[index - 1]?.title;
  const nextNumber = index >= 0 ? issues[index + 1]?.number : undefined;
  const nextTitle = issues[index + 1]?.title;
  useLayoutEffect(() => {
    if (number == null || !publish) return;
    publish({
      number,
      index,
      total: issues.length,
      previous: previousNumber == null ? undefined : { number: previousNumber, title: previousTitle ?? "" },
      next: nextNumber == null ? undefined : { number: nextNumber, title: nextTitle ?? "" },
    });
    return () => publish(undefined);
  }, [number, index, issues.length, previousNumber, previousTitle, nextNumber, nextTitle, publish]);

  function select(issue: ScionIssue, trigger: HTMLButtonElement) {
    if (!list.current || !actions?.openIssue) return onSelect(issue, trigger);
    position.current = { trigger, top: list.current.scrollTop, number: issue.number };
    onSelect(issue, trigger);
  }

  // On dismissal, restore the last issue read, even after stepping across pages.
  useLayoutEffect(() => {
    const saved = position.current;
    if (number != null) {
      if (saved) saved.number = number;
      return;
    }
    const container = list.current;
    if (!container || actions?.detail) return;
    const target = pendingFocus.current ?? saved?.number;
    if (target == null) return;
    if (saved && container.contains(saved.trigger)) container.scrollTop = saved.top;
    const selector = 'button[data-issue-number="' + target + '"]';
    const row =
      saved?.trigger.matches(selector) && container.contains(saved.trigger)
        ? saved.trigger
        : container.querySelector<HTMLButtonElement>(selector);
    (row ?? container).focus({ preventScroll: true });
    if (row) {
      const bounds = container.getBoundingClientRect();
      const rect = row.getBoundingClientRect();
      if (rect.top < bounds.top || rect.bottom > bounds.bottom) row.scrollIntoView({ block: "nearest" });
    }
    position.current = null;
    pendingFocus.current = null;
  }, [number, actions?.detail, current]);

  function moveFocus(event: React.KeyboardEvent<HTMLDivElement>) {
    if (
      event.defaultPrevented ||
      event.nativeEvent.isComposing ||
      event.metaKey ||
      event.ctrlKey ||
      event.altKey ||
      event.shiftKey
    )
      return;
    if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return;
    const row = event.target;
    if (!(row instanceof HTMLButtonElement) || !row.dataset.issueNumber) return;
    const at = issues.findIndex((item) => item.number === Number(row.dataset.issueNumber));
    if (at < 0) return;
    event.preventDefault();
    const destination = at + (event.key === "ArrowDown" ? 1 : -1);
    const issue = issues[destination];
    if (!issue) return;
    const destinationPage = Math.floor(destination / pageSize) + 1;
    if (destinationPage === current) {
      list.current?.querySelector<HTMLButtonElement>('button[data-issue-number="' + issue.number + '"]')?.focus();
    } else {
      pendingFocus.current = issue.number;
      setPage(destinationPage);
    }
  }
  const visible = new Set(issues.slice((current - 1) * pageSize, current * pageSize));
  return (
    <>
      <div
        ref={list}
        tabIndex={-1}
        role="group"
        aria-label={t("scionIssueList")}
        onKeyDown={moveFocus}
        className={styles.issueList}
        key={pageSize + "-" + current}
      >
        {[...groups].map(([key, items]) => {
          const rows = items.filter((issue) => visible.has(issue));
          if (!rows.length) return null;
          const Icon = group === "state" ? icons[key as IssueState] : group === "agent" ? Users : Layers;
          const epicTitle = epicTitles.get(key);
          const label = group === "state" ? t(stateLabel[key as IssueState]) : epicTitle || key;
          return (
            <section className={styles.issueGroup} key={key} data-lane={group === "state" ? key : undefined}>
              {group !== "none" && (
                <h3>
                  <Icon size={15} aria-hidden="true" />
                  {epicTitle && <span className="shrink-0">{key}</span>}{" "}
                  {group === "epic" ? (
                    <span className={styles.epicTitle} title={label}>
                      {label}
                    </span>
                  ) : (
                    label
                  )}{" "}
                  <span>{items.length}</span>
                  {group === "epic" && /^#\d+$/.test(key) && onReference && (
                    <button
                      type="button"
                      aria-label={t("scionReferenceIssueToComposer", { number: key })}
                      onClick={() => onReference({ number: Number(key.slice(1)), title: epicTitle || key })}
                    >
                      #
                    </button>
                  )}
                </h3>
              )}
              {rows.map((issue) => (
                <ScionIssueRow
                  key={issue.number}
                  issue={issue}
                  current={currentRow?.group === key && currentRow.number === issue.number}
                  onFocus={() => setCurrentRow({ group: key, number: issue.number })}
                  showState={group !== "state"}
                  t={t}
                  onSelect={select}
                  onReference={onReference}
                />
              ))}
            </section>
          );
        })}
      </div>
      <ScionPagination
        page={current}
        total={issues.length}
        pageSize={pageSize}
        t={t}
        onPage={setPage}
        onSize={(size) => {
          setPage(1);
          setPageSize(size);
          writeWorkspacePreference(SCION_PAGE_SIZE_STORAGE_KEY, String(size));
        }}
      />
    </>
  );
}
