import type { TranslateFn } from "@/models/conversations";
import styles from "./ScheduledTasks.module.css";

export function ScheduledRunStatusBadge({ status, t }: { status: string; t: TranslateFn }) {
  const failed = status === "failed";

  return (
    <span className={styles.scheduledTaskStatus} data-status={failed ? "failed" : "triggered"}>
      {t(failed ? "scheduledTaskRunFailedStatus" : "scheduledTaskRunTriggeredStatus")}
    </span>
  );
}
