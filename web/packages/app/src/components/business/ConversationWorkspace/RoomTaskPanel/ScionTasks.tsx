import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { GitBranch } from "lucide-react";
import { Button, SegmentedControl } from "@/components/ui";
import { scionBrowse, scionGraph, scionIssue, type ScionIssue } from "@/api/scionRooms";
import { scionURL } from "@/models/scion";
import type { TranslateFn, IMConversation } from "@/models/conversations";
import type { WorkspaceTask } from "@/models/tasks";
import { ScionPlan } from "./ScionPlan";
import styles from "./ScionPlan.module.css";
import panel from "./RoomTaskPanel.module.css";

function Checkpoint({ room, issue, t, url }: { room: string; issue: ScionIssue; t: TranslateFn; url: string }) {
  const [open, setOpen] = useState(false);
  const [path, setPath] = useState("");
  const details = useQuery({
    queryKey: ["scion-issue", room, issue.number],
    queryFn: ({ signal }) => scionIssue(room, issue.number, signal),
    enabled: open,
    retry: false,
  });
  const point = details.data?.progress?.find((p) => p.commit && p.branch);
  const commit = point?.commit || "";
  const paths = (details.data?.scope_paths || []).filter((p) => !p.endsWith("/") && !p.includes("*"));
  const data = useQuery({
    queryKey: ["scion-browse", room, commit, path, "read"],
    queryFn: ({ signal }) => scionBrowse(room, commit, path, "read", signal),
    enabled: !!(open && commit && path && paths.includes(path)),
    retry: false,
    gcTime: 0,
  });
  return (
    <>
      <div>
        <Button
          variant="tertiaryColor"
          size="sm"
          aria-expanded={open}
          onClick={() => {
            setOpen(!open);
            setPath("");
          }}
        >
          {t(open ? "scionCollapse" : "scionCheckpoint")}
        </Button>
      </div>
      {open &&
        (details.isLoading ? (
          <p role="status">{t("scionWorking")}</p>
        ) : details.isError ? (
          <p role="alert">{t("scionFailed")}</p>
        ) : !point ? (
          <p>{t("scionNoCheckpoint")}</p>
        ) : (
          <>
            <div className={styles.path}>
              <GitBranch size={14} />
              {point.branch}
              <a
                target="_blank"
                rel="noreferrer"
                className={styles.hash}
                href={url + "/commit/" + encodeURIComponent(commit)}
              >
                {commit.slice(0, 8)}
              </a>
            </div>
            {point.agent_name && <div className={styles.meta}>{point.agent_name}</div>}
            {point.progress && <p>{point.progress}</p>}
            {paths.map((file) => (
              <div key={file}>
                <Button
                  size="sm"
                  variant="secondaryGray"
                  aria-pressed={file === path}
                  onClick={() => setPath(file === path ? "" : file)}
                >
                  {file}
                </Button>
              </div>
            ))}
            {path &&
              (data.isError ? (
                <p role="alert">{t("scionFailed")}</p>
              ) : data.isLoading ? (
                <p role="status">{t("scionWorking")}</p>
              ) : data.data?.binary || data.data?.content == null ? (
                <p>{t("scionBinary")}</p>
              ) : (
                <>
                  {data.data.truncated && <p>{t("scionTruncated")}</p>}
                  <pre>{data.data.content}</pre>
                </>
              ))}
          </>
        ))}
    </>
  );
}

type Props = {
  room: IMConversation;
  tasks: readonly WorkspaceTask[];
  t: TranslateFn;
  onRefresh: () => void;
  loading: boolean;
  refreshing: boolean;
  error: string;
};
export function ScionTasks({ room, tasks, t, onRefresh, loading, refreshing, error }: Props) {
  const [repoView, setRepoView] = useState(false);
  const client = useQueryClient();
  const graph = useQuery({
    queryKey: ["scion-graph", room.id],
    queryFn: ({ signal }) => scionGraph(room.id, signal),
    enabled: repoView,
    retry: false,
    refetchInterval: 30000,
  });
  const nodes = graph.data?.nodes ?? [];
  const layers = [...new Set(nodes.map((node) => node.layer))].sort((a, b) => a - b);
  const url = scionURL(room.scion_repository ?? "");
  return (
    <>
      <header className={styles.switcher}>
        <SegmentedControl
          size="sm"
          label={t("scionTasks")}
          value={repoView ? "repo" : "plan"}
          onChange={(v) => setRepoView(v === "repo")}
          options={[
            { value: "plan", label: t("scionRoomPlan") },
            { value: "repo", label: t("scionIssues") },
          ]}
        />
        <Button
          size="sm"
          variant="secondaryGray"
          disabled={repoView ? graph.isFetching : loading || refreshing}
          aria-label={t("tasksRefresh")}
          onClick={() => {
            if (repoView) {
              void graph.refetch();
              void client.invalidateQueries({ queryKey: ["scion-issue", room.id] });
            } else {
              onRefresh();
              void client.invalidateQueries({ queryKey: ["scion-board", room.id] });
            }
          }}
        >
          {t("tasksRefreshShort")}
        </Button>
      </header>
      {repoView ? (
        <div className={styles.plan}>
          <a href={url + "/issues"} target="_blank" rel="noreferrer">
            {room.scion_repository}
          </a>
          {graph.isError ? (
            <p role="alert">{t("scionFailed")}</p>
          ) : graph.isLoading ? (
            <p role="status">{t("scionWorking")}</p>
          ) : !nodes.length ? (
            <p>{t("scionNoIssues")}</p>
          ) : null}
          {graph.data?.truncated && <p>{t("scionPartial")}</p>}
          {layers.map((layer) => (
            <section className={styles.group} key={layer}>
              {layers.length > 1 && <div className={styles.label}>{t("scionStage", { n: layer + 1 })}</div>}
              {nodes
                .filter((node) => node.layer === layer)
                .map((issue) => {
                  const blocked = issue.relations
                    ?.filter((dep) => dep.kind === "blocked_by")
                    .map((dep) => "#" + dep.number)
                    .join(" · ");
                  return (
                    <article key={issue.number} className={styles.node}>
                      <div className={styles.row}>
                        <strong>
                          <a target="_blank" rel="noreferrer" href={url + "/issues/" + issue.number}>
                            #{issue.number} {issue.title}
                          </a>
                        </strong>
                        <span className={styles.status}>
                          {t(
                            issue.state === "closed"
                              ? "scionClosed"
                              : issue.claim
                                ? "scionClaimed"
                                : issue.board_lane === "ready"
                                  ? "scionReady"
                                  : issue.board_lane === "blocked"
                                    ? "scionBlocked"
                                    : "scionOpen",
                          )}
                        </span>
                      </div>
                      {issue.claim?.agent_name && (
                        <div className={styles.meta}>{t("scionRemoteOwner", { name: issue.claim.agent_name })}</div>
                      )}
                      {blocked && <div className={styles.meta}>{t("scionDepends", { items: blocked })}</div>}
                      {issue.critical && <div className={styles.meta}>{t("scionCritical")}</div>}
                      <Checkpoint room={room.id} issue={issue} url={url} t={t} />
                    </article>
                  );
                })}
            </section>
          ))}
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
