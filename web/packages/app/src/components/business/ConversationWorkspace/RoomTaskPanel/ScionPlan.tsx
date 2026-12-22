import { useState } from "react";
import { GitBranch, FileText, CheckCircle2, ArrowDown } from "lucide-react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { approveScion, scionArtifact, scionBoard, type ScionIssue } from "@/api/scionRooms";
import { Button } from "@/components/ui";
import { roomTaskExecutionEnded, roomTaskGroups, roomTaskState } from "@/models/roomTasks";
import type { IMConversation, TranslateFn } from "@/models/conversations";
import type { WorkspaceTask } from "@/models/tasks";
import { ScionReview } from "./ScionReview";
import { scionActorName, scionURL } from "@/models/scion";
import styles from "./ScionPlan.module.css";

type Props = { room: IMConversation; tasks: readonly WorkspaceTask[]; parent?: string; t: TranslateFn };
function stages(tasks: WorkspaceTask[]) {
  const placed = new Set<string>();
  const result: WorkspaceTask[][] = [];
  while (placed.size < tasks.length) {
    const next = tasks.filter((task) => !placed.has(task.id) && task.depends_on.every((id) => placed.has(id)));
    if (!next.length) {
      result.push(tasks.filter((task) => !placed.has(task.id)));
      break;
    }
    result.push(next);
    next.forEach((task) => placed.add(task.id));
  }
  return result;
}

function Artifact({ task, url, t }: { task: WorkspaceTask; url: string; t: TranslateFn }) {
  const [view, setView] = useState<"file" | "diff" | null>(null);
  const commit = task.scion_commit ?? "";
  const file = useQuery({
    queryKey: ["scion-file", task.room_id, task.id, commit, view],
    queryFn: ({ signal }) => scionArtifact(task.room_id, task.id, commit, view === "diff", signal),
    enabled: Boolean(view && commit),
    retry: false,
  });
  if (!commit) return null;
  return (
    <>
      <div className={styles.actions}>
        <span className={styles.verified}>
          <CheckCircle2 size={14} />
          {t("scionVerified")} · {commit.slice(0, 8)}
        </span>
        <Button
          size="sm"
          variant="tertiaryGray"
          aria-pressed={view === "file"}
          onClick={() => setView(view === "file" ? null : "file")}
        >
          {t("scionFile")}
        </Button>
        <Button
          size="sm"
          variant="tertiaryGray"
          aria-pressed={view === "diff"}
          onClick={() => setView(view === "diff" ? null : "diff")}
        >
          {t("scionDiff")}
        </Button>
        <a
          href={url + "/blob/" + commit + "/" + task.scion_path?.split("/").map(encodeURIComponent).join("/")}
          target="_blank"
          rel="noreferrer"
        >
          {t("scionSource")}
        </a>
      </div>
      {view &&
        (file.isError ? (
          <p role="alert">{t("scionFailed")}</p>
        ) : file.isLoading ? (
          <p role="status">{t("scionWorking")}</p>
        ) : (
          <pre>{file.data?.content || t("scionEmptyDiff")}</pre>
        ))}
    </>
  );
}

function ScionCard({
  task,
  siblings,
  remote,
  url,
  t,
}: {
  task: WorkspaceTask;
  siblings: WorkspaceTask[];
  remote?: ScionIssue;
  url: string;
  t: TranslateFn;
}) {
  const state = roomTaskState(task, siblings);
  const deps = task.depends_on
    .map((id) => siblings.find((sibling) => sibling.id === id))
    .map((item) => (item?.scion_issue ? "#" + item.scion_issue : item?.title))
    .join(" · ");
  return (
    <article
      className={styles.node}
      data-lane={
        state === "completed"
          ? "Done"
          : state === "blocked" || state === "failed"
            ? "Blocked"
            : state === "in_progress"
              ? "Active"
              : "Ready"
      }
    >
      <div className={styles.row}>
        <strong>
          {task.scion_issue ? (
            <a href={url + "/issues/" + task.scion_issue} target="_blank" rel="noreferrer">
              #{task.scion_issue}{" "}
            </a>
          ) : null}
          {task.title}
        </strong>
        <span className={styles.status} data-state={state}>
          {t(
            !task.scion_approved
              ? "scionCheck"
              : state === "pending"
                ? !remote
                  ? "roomTaskStates.pending"
                  : remote.board_lane === "ready"
                    ? "scionReady"
                    : "scionNotReady"
                : "roomTaskStates." + state,
          )}
        </span>
      </div>
      <div className={styles.meta}>
        {task.assigned_to_agent_name || task.assigned_to}
        {remote && (
          <span>
            {task.assigned_to_agent_name || task.assigned_to ? " · " : ""}{" "}
            {t(remote.state === "closed" ? "scionClosed" : "scionOpen")}
          </span>
        )}
        {remote?.claim && (
          <span>
            {" "}
            ·{" "}
            {t("scionRemoteOwner", {
              name: scionActorName(remote.actor_display_names, remote.claim.agent_id, remote.claim.agent_name),
            })}
          </span>
        )}
      </div>
      {deps && <div className={styles.meta}>{t("scionDepends", { items: deps })}</div>}
      {task.body && !task.scion_approved && <p className={styles.meta}>{task.body}</p>}
      {remote?.relations
        ?.filter((relation) => relation.kind === "blocked_by" && relation.state === "open")
        .map((relation) => (
          <p key={relation.number}>{t("scionRemoteBlock", { number: relation.number })}</p>
        ))}
      {remote?.claim?.last_progress && <p>{remote.claim.last_progress}</p>}
      {task.error && <p role="alert">{task.error}</p>}
      <div className={styles.path}>
        <FileText size={14} />
        <code>{task.scion_path}</code>
      </div>
      {task.scion_branch && (
        <div className={styles.path}>
          <GitBranch size={14} />
          {task.attempt ? (
            <a target="_blank" rel="noreferrer" href={url + "/tree/" + encodeURIComponent(task.scion_branch)}>
              {task.scion_branch}
            </a>
          ) : (
            <code>{task.scion_branch}</code>
          )}
        </div>
      )}
      <Artifact task={task} url={url} t={t} />
      {task.status === "completed" && task.scion_commit && task.scion_branch && (
        <ScionReview key={task.id + task.scion_commit} task={task} url={url} t={t} />
      )}
    </article>
  );
}

export function ScionPlan({ room, tasks, parent, t }: Props) {
  const groups = roomTaskGroups(tasks, room.id).filter((group) => !parent || group.task.id === parent);
  const url = scionURL(room.scion_repository ?? "");
  const client = useQueryClient();
  const board = useQuery({
    queryKey: ["scion-board", room.id],
    queryFn: ({ signal }) => scionBoard(room.id, signal),
    enabled: tasks.some((item) => item.scion_issue),
    refetchInterval: 15000,
    retry: false,
  });
  const action = useMutation({
    mutationFn: ({ root, ids }: { root: string; ids: string[] }) => approveScion(room.id, root, ids),
    onSettled: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["workspace", "room-tasks", room.id] }),
        client.invalidateQueries({ queryKey: ["scion-board", room.id] }),
      ]);
    },
  });
  return (
    <div className={styles.plan}>
      {(parent || room.scion_branch) && (
        <div className={styles.binding}>
          <GitBranch size={16} />
          <a
            href={room.scion_branch ? url + "/tree/" + encodeURIComponent(room.scion_branch) : url}
            target="_blank"
            rel="noreferrer"
          >
            {room.scion_repository}
            {room.scion_branch && " · " + room.scion_branch}
          </a>
        </div>
      )}
      {board.isError && <p role="alert">{t("scionFailed")}</p>}
      {!groups.length && <p>{t("scionWaiting")}</p>}
      {groups.map(({ task, children }) => {
        const levels = stages(children);
        const completed = children.filter((child) => child.status === "completed").length;
        const current = levels.findIndex((level) => level.some((child) => child.status !== "completed"));
        const draft = children.some((child) => !child.scion_approved);
        const waiting = children.some(
          (child) =>
            roomTaskState(child, children) === "pending" ||
            (child.status === "completed" &&
              board.data?.some((issue) => issue.number === child.scion_issue && issue.state === "open")),
        );
        return (
          <section className={styles.group} key={task.id}>
            {!parent && <h3>{task.title}</h3>}
            {children.length > 0 && (
              <div className={styles.summary}>
                <div className={styles.row}>
                  <strong>{t("scionWorkspaceProgress", { count: completed, total: children.length })}</strong>
                  <span className={styles.meta}>
                    {draft
                      ? t("scionCheck")
                      : current < 0
                        ? t("roomTaskStates.completed")
                        : t("scionCurrent", { n: current + 1 })}
                  </span>
                </div>
                <progress className={styles.progress} max={children.length} value={completed} aria-label={task.title} />
              </div>
            )}
            {!children.length && <p>{t("scionWaiting")}</p>}
            {task.plan_summary && <p>{task.plan_summary}</p>}
            {task.report && <p>{task.report}</p>}
            {levels.map((stage, index) => (
              <div key={index} className={styles.stage}>
                <div className={styles.label}>
                  {index > 0 && <ArrowDown size={14} />}
                  {t("scionStage", { n: index + 1 })}
                </div>
                <div className={styles.nodes}>
                  {stage.map((item) => (
                    <ScionCard
                      key={item.id}
                      task={item}
                      siblings={children}
                      url={url}
                      remote={board.data?.find((i) => i.number === item.scion_issue)}
                      t={t}
                    />
                  ))}
                </div>
              </div>
            ))}
            {!roomTaskExecutionEnded(task) &&
              task.status !== "stopping" &&
              (draft || waiting || (action.isError && action.variables.root === task.id)) && (
                <div className={styles.approve}>
                  {draft && (
                    <p>
                      {room.scion_branch ? (
                        <>
                          {t("scionConsent")} <strong>{room.scion_branch}</strong>
                        </>
                      ) : (
                        t("scionIndependentConsent")
                      )}
                    </p>
                  )}
                  <Button
                    size="sm"
                    variant={draft ? "primary" : "secondaryGray"}
                    disabled={action.isPending}
                    onClick={() => action.mutate({ root: task.id, ids: children.map((child) => child.id) })}
                  >
                    {t(
                      action.isPending && action.variables.root === task.id
                        ? "scionWorking"
                        : draft
                          ? "scionApprove"
                          : "scionRecover",
                    )}
                  </Button>
                  {action.isError && action.variables.root === task.id && <p role="alert">{t("scionFailed")}</p>}
                </div>
              )}
          </section>
        );
      })}
    </div>
  );
}
