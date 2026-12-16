import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ExternalLink, ListChecks, RefreshCw } from "lucide-react";
import { Button, IconButton, LinkButton, Tooltip } from "@/components/ui";
import { scionGraph, type ScionIssue } from "@/api/scionRooms";
import { type IMConversation, type TranslateFn, type UsersById, userDisplayName } from "@/models/conversations";
import { scionURL, scionMentionableAgents } from "@/models/scion";
import { issueOwners, stateLabel } from "@/models/scionIssues";
import { roomProgress, scionFailure } from "@/models/scionProgress";
import { ScionIssueDetail } from "../RoomTaskPanel";
import styles from "./ScionProgress.module.css";

type Props = {
  room: IMConversation;
  t: TranslateFn;
  users: UsersById;
  currentUserID: string;
  prepareRetry?: (sender: string) => void;
  activity: (sender: string, turn?: string, request?: string, id?: string) => void;
};
export function ScionProgress({ room, t, users, currentUserID, activity, prepareRetry }: Props) {
  const [selection, select] = useState<{ issue: ScionIssue; trigger: HTMLButtonElement }>();
  const repo = room.scion_repository ?? "";
  const url = scionURL(repo);
  const graph = useQuery({
    queryKey: ["scion-graph", room.id, true],
    queryFn: ({ signal }) => scionGraph(room.id, signal),
    retry: false,
    refetchInterval: room.archived ? false : 15000,
  });
  const { refetch } = graph;
  const lastEvent = room.messages.reduce<string | undefined>(
    (id, m) => (m.event?.key === "scion_issue_changed" ? m.id : id),
    undefined,
  );
  useEffect(() => {
    if (lastEvent) void refetch({ cancelRefetch: false });
  }, [lastEvent, refetch]);
  const rows = useMemo(() => roomProgress(graph.data?.nodes ?? [], graph.data?.edges, repo), [graph.data, repo]);
  const failure = useMemo(() => scionFailure(room.messages), [room.messages]);
  const blocked = rows.filter((r) => r.state === "Blocked").length;
  const claimed = rows.filter((r) => r.issue.claim).length;
  const versions = rows.filter((r) => r.revision).length;
  const summary = graph.isError
    ? t("scionFailed")
    : graph.isPending
      ? t("scionWorking")
      : graph.data?.truncated
        ? t("scionPartialGraph")
        : !rows.length
          ? t("scionNoLinked")
          : t("scionProgressCount", { total: rows.length, claimed, blocked, versions });
  return (
    <section className={styles.card} aria-label={t("scionProgress")}>
      <div className={styles.bar}>
        <details className={styles.details}>
          <summary>
            <ListChecks size={16} aria-hidden />
            <strong>{t("scionProgress")}</strong>
            <span role="status">{summary}</span>
            <ChevronDown size={14} aria-hidden />
          </summary>
          <div className={styles.rows}>
            {rows.map(({ issue, state, pending, revision, linked }) => {
              const owner = issueOwners(issue).join(", ");
              const file = revision && issue.scope_paths?.length === 1 ? issue.scope_paths[0] : "";
              const assignment = issue.claim
                ? t("scionClaimOwner", { name: owner })
                : state === "Done"
                  ? owner
                  : owner
                    ? t("scionAssignedPending", { name: owner })
                    : t("scionUnclaimed");
              return (
                <div key={issue.number} className={styles.row}>
                  <Button
                    size="sm"
                    variant="secondaryColor"
                    aria-haspopup="dialog"
                    onClick={(event) => select({ issue, trigger: event.currentTarget })}
                  >
                    #{issue.number}
                  </Button>
                  <div className="min-w-0 flex-1">
                    <strong>{issue.title}</strong>
                    <div className={styles.meta}>
                      {[
                        !linked && t("scionRelated"),
                        assignment,
                        pending.length ? t("scionDepends", { items: pending.map((n) => "#" + n).join(", ") }) : null,
                        t("scionCommentCountLabel", { n: issue.comments ?? 0 }),
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    </div>
                  </div>
                  <div className={styles.state}>
                    <span className={state === "Blocked" ? styles.blocked : undefined}>
                      {state === "Done"
                        ? t(issue.close_reason === "not_planned" ? "scionIssueNotPlanned" : "scionClosed")
                        : t(stateLabel[state])}
                    </span>
                    {revision ? (
                      <>
                        {file &&
                          file
                            .split("/")
                            .every(
                              (segment) => segment && segment !== "." && segment !== ".." && !/[?*]/.test(segment),
                            ) && (
                            <LinkButton
                              size="sm"
                              variant="tertiaryGray"
                              target="_blank"
                              rel="noreferrer"
                              href={url + "/blob/" + revision + "/" + file.split("/").map(encodeURIComponent).join("/")}
                            >
                              {t("scionFile")}
                            </LinkButton>
                          )}
                        <LinkButton
                          size="sm"
                          variant="tertiaryGray"
                          href={url + "/commit/" + revision}
                          target="_blank"
                          rel="noreferrer"
                        >
                          {revision.slice(0, 8)}
                        </LinkButton>
                      </>
                    ) : (
                      issue.close_reason !== "not_planned" && <small>{t("scionNoRevision")}</small>
                    )}
                  </div>
                </div>
              );
            })}
            {rows.length > 0 && <p className={styles.meta}>{t("scionVersionHint")}</p>}
            <LinkButton size="sm" variant="tertiaryGray" href={url + "/issues"} target="_blank" rel="noreferrer">
              <span className="inline-flex min-w-0 items-center gap-1.5">
                <span className="truncate">{repo}</span>
                <ExternalLink size={14} aria-hidden="true" className="shrink-0" />
              </span>
            </LinkButton>
          </div>
        </details>
        <Tooltip content={t("scionRefreshProgress")} contentProps={{ side: "bottom" }}>
          <IconButton
            label={t("scionRefreshProgress")}
            icon={<RefreshCw />}
            iconSize={16}
            size="sm"
            variant="tertiaryGray"
            disabled={graph.isFetching}
            onClick={() => void refetch()}
          />
        </Tooltip>
      </div>
      {failure && (
        <div role="alert" className={styles.failure}>
          {t(failure.key, { name: userDisplayName(failure.sender, users) })}
          <Button
            size="sm"
            variant="tertiaryGray"
            onClick={() => activity(failure.sender, undefined, undefined, failure.id)}
          >
            {t("scionFailureDetail")}
          </Button>
          {prepareRetry && failure.key === "scionRatePause" && (
            <Button size="sm" variant="secondaryGray" onClick={() => prepareRetry(failure.sender)}>
              {t("scionRetryDraft")}
            </Button>
          )}
        </div>
      )}
      {selection && (
        <ScionIssueDetail
          key={selection.issue.number}
          room={room.id}
          repository={repo}
          trigger={selection.trigger}
          issue={selection.issue}
          flow={room.flow}
          url={url}
          agents={scionMentionableAgents(room, users, currentUserID)}
          canComment={!room.archived}
          t={t}
          onClose={() => select(undefined)}
        />
      )}
    </section>
  );
}
