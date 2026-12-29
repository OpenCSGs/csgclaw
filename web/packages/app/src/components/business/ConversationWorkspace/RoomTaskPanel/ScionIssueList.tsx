import { useState } from "react";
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
  const [pageSize, setPageSize] = useState(readScionPageSize);
  const count = Math.ceil(issues.length / pageSize);
  const [page, setPage] = useState(1);
  const current = Math.min(page, Math.max(count, 1));
  if (page !== current) setPage(current);
  const visible = new Set(issues.slice((current - 1) * pageSize, current * pageSize));
  return (
    <>
      <div className={styles.issueList} key={pageSize + "-" + current}>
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
                  showState={group !== "state"}
                  t={t}
                  onSelect={onSelect}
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
