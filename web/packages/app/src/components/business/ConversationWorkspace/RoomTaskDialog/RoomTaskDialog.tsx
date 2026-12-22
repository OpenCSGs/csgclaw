import { ScionPlan } from "../RoomTaskPanel/ScionPlan";
import type { IMConversation } from "@/models/conversations";
import { ListTodo, CheckCircle2, Circle, Eye } from "lucide-react";
import { useState } from "react";
import {
  Button,
  DialogRoot,
  DialogContent,
  DialogTitle,
  DialogDescription,
  DialogCloseButton,
  Tooltip,
} from "@/components/ui";
import { localIdentitiesMatch, type IMMessage, type TranslateFn } from "@/models/conversations";
import type { WorkspaceTask } from "@/models/tasks";
import { roomTaskExecutionEnded, roomTaskGroups, roomTaskParent, roomTaskState } from "@/models/roomTasks";
import { parseTurnProgress, turnProgressFailed } from "@/models/turnProgress";
import { TurnFailure } from "@/components/business/TurnProgress";
import { localizeAPIError } from "@/shared/i18n";
import styles from "./RoomTaskDialog.module.css";

type Shared = { tasks: readonly WorkspaceTask[]; t: TranslateFn };
function taskNumber(id: string): string {
  return `#${id.replace(/^task-/, "")}`;
}
function Status({ task, tasks, t }: Shared & { task: WorkspaceTask }) {
  const state = roomTaskState(task, tasks);
  return (
    <span className={styles.status} data-state={state}>
      {t("roomTaskStates." + state)}
    </span>
  );
}
export function RoomTaskReference({
  task,
  tasks,
  t,
  onOpen,
  compact = false,
  taskID = task?.id ?? "",
}: Shared & { compact?: boolean; taskID?: string; task?: WorkspaceTask; onOpen: (anchor: HTMLElement) => void }) {
  const children = tasks.filter((child) => child.parent_id === task?.id);
  if (compact) {
    const label = `${t("roomTaskView")} · ${task?.title || taskID}`;
    return (
      <Tooltip content={label} contentProps={{ side: "top" }}>
        <button
          type="button"
          className={styles.compactReference}
          aria-label={label}
          onClick={(event) => onOpen(event.currentTarget)}
        >
          <Eye size={16} aria-hidden="true" />
          <span>{taskID ? taskNumber(taskID) : t("roomTaskView")}</span>
        </button>
      </Tooltip>
    );
  }
  return (
    <Button
      variant="tertiaryGray"
      size="sm"
      className={styles.reference}
      onClick={(event) => onOpen(event.currentTarget)}
    >
      <ListTodo size={16} aria-hidden="true" />
      <span>{t("roomTaskView")}</span>
      {task ? (
        <>
          <span className={styles.title}>{task.title}</span>
          {children.length ? (
            <span>
              {children.filter((child) => child.status === "completed").length}/{children.length}
            </span>
          ) : null}
          <Status task={task} tasks={tasks} t={t} />
        </>
      ) : null}
    </Button>
  );
}
type Props = Shared & {
  scionRoom?: IMConversation;
  messages?: readonly IMMessage[];
  onStop?: (parentID: string) => Promise<void>;
  roomID: string;
  roomTitle: string;
  taskID: string;
  loading: boolean;
  error: string;
  onClose: () => void;
  onRestoreFocus: () => void;
};

function StopTask({ task, onStop, t }: Pick<Props, "onStop" | "t"> & { task: WorkspaceTask }) {
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  if (!onStop || roomTaskExecutionEnded(task)) return null;
  const stop = async () => {
    setSending(true);
    setError("");
    try {
      await onStop(task.id);
    } catch (cause) {
      setError(localizeAPIError(cause, t, t("roomTaskStopFailed")));
    } finally {
      setSending(false);
    }
  };
  return (
    <>
      <Button size="sm" variant="secondaryGray" disabled={sending} onClick={() => void stop()}>
        {t(sending ? "conversationWorkingStopping" : task.status === "stopping" ? "roomTaskStopRetry" : "roomTaskStop")}
      </Button>
      {error ? <p role="alert">{error}</p> : null}
    </>
  );
}

function WorkerFailure({ task, messages, t }: { task: WorkspaceTask; messages: readonly IMMessage[]; t: TranslateFn }) {
  if (task.status !== "failed" || !task.attempt) return null;
  let progress;
  for (let i = messages.length - 1; i >= 0; i--) {
    const item = messages[i];
    if (
      item.metadata?.task_id !== task.id ||
      item.metadata?.task_attempt !== task.attempt ||
      !localIdentitiesMatch(item.sender_id, task.assigned_to)
    )
      continue;
    progress = parseTurnProgress(item);
    if (progress) break;
  }
  if (!progress || !turnProgressFailed(progress)) return null;
  return (
    <div className={styles.workerFailure}>
      <TurnFailure progress={progress} t={t} />
    </div>
  );
}

export function RoomTaskDialog({
  scionRoom,
  messages = [],
  onStop,
  roomID,
  roomTitle,
  taskID,
  tasks,
  loading,
  error,
  onClose,
  onRestoreFocus,
  t,
}: Props) {
  const groups = roomTaskGroups(tasks, roomID);
  const scoped = groups.flatMap((group) => [group.task, ...group.children]);
  const parent = roomTaskParent(scoped, taskID);
  const visibleGroups = taskID === "list" ? groups : groups.filter((group) => group.task.id === parent?.id);
  return (
    <DialogRoot
      open={Boolean(taskID)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent
        className={styles.dialog}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          onRestoreFocus();
        }}
      >
        <div className={styles.header}>
          <div className={styles.heading}>
            <div className={styles.headingRow}>
              <DialogTitle>{parent?.title ?? t("roomTasksOpen")}</DialogTitle>
              {parent ? <Status task={parent} tasks={scoped} t={t} /> : null}
            </div>
            <DialogDescription className={styles.description}>
              {parent ? (
                <span className={styles.taskNumber} title={parent.id}>
                  {taskNumber(parent.id)}
                </span>
              ) : null}
              <span>{roomTitle}</span>
            </DialogDescription>
          </div>
          <DialogCloseButton label={t("close")} size="sm" variant="tertiaryGray" iconOnly />
        </div>
        <div className={styles.body}>
          {loading ? <p role="status">{t("roomPlanLoading")}</p> : null}
          {error ? (
            <p role="alert">
              {t("roomPlanLoadFailed")} {error}
            </p>
          ) : null}
          {!loading && !visibleGroups.length ? (
            <p>{t(taskID === "list" ? "roomPlanEmpty" : "roomTaskNotFound")}</p>
          ) : null}
          {scionRoom && visibleGroups.length ? (
            <ScionPlan room={scionRoom} tasks={scoped} parent={parent?.id} t={t} />
          ) : (
            visibleGroups.map((group) => (
              <section key={group.task.id} className={styles.group} aria-label={group.task.title}>
                {group.task.status === "stopping" ? (
                  <p role="status">
                    {t(
                      group.children.some((task) => task.status === "in_progress" || task.recovery_required)
                        ? "roomTaskWaitingForStop"
                        : "roomTaskWaitingForReport",
                    )}
                  </p>
                ) : null}
                {taskID === "list" ? (
                  <div className={styles.headingRow}>
                    <span className={styles.taskNumber} title={group.task.id}>
                      {taskNumber(group.task.id)}
                    </span>
                    <h3>{group.task.title}</h3>
                    <Status task={group.task} tasks={scoped} t={t} />
                  </div>
                ) : null}
                {group.children.length ? (
                  <ol className={styles.children} aria-label={t("roomTaskChildren")}>
                    {group.children.map((child) => (
                      <li key={child.id} className={styles.row}>
                        {child.status === "completed" ? (
                          <CheckCircle2 className={styles.completedIcon} size={18} aria-hidden="true" />
                        ) : (
                          <Circle className={styles.pendingIcon} size={16} aria-hidden="true" />
                        )}
                        <span className={styles.taskNumber} title={child.id}>
                          {taskNumber(child.id)}
                        </span>
                        <strong>{child.title}</strong>
                        <span className={styles.assignee}>
                          {child.assigned_to_agent_name || child.assigned_to || t("taskAssigneeUnassigned")}
                        </span>
                        <Status task={child} tasks={scoped} t={t} />
                        <WorkerFailure task={child} messages={messages} t={t} />
                      </li>
                    ))}
                  </ol>
                ) : (
                  <p>{t("roomPlanWaiting")}</p>
                )}
                {group.task.status !== "stopping" || group.children.some((child) => child.status === "in_progress") ? (
                  <StopTask task={group.task} onStop={onStop} t={t} />
                ) : null}
              </section>
            ))
          )}
        </div>
      </DialogContent>
    </DialogRoot>
  );
}
