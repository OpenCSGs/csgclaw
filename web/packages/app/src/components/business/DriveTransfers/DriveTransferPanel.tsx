import { useState } from "react";
import { ArrowDownUp, ChevronDown, ChevronUp, X } from "lucide-react";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { Button, IconButton, SegmentedControl } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";
import { formatFileSize } from "@/shared/lib/fileSize";
import { uploadConflict, type DriveTransfer, type useDriveTransferQueue } from "./useDriveTransfers";
import styles from "./DriveTransferPanel.module.css";

type Props = {
  transfers: ReturnType<typeof useDriveTransferQueue>;
  t: TranslateFn;
};

const statusLabels = {
  queued: "driveTransferQueued",
  completed: "driveTransferCompleted",
  canceled: "driveTransferCanceled",
  failed: "driveTransferFailed",
  skipped: "driveTransferSkipped",
};

function transferStatus(row: DriveTransfer, percent: number, t: TranslateFn) {
  if (row.status === "skipped" && row.is_dir) {
    return t("driveTransferSkippedCount", { count: (row.fileCount ?? 0) - (row.finished ?? 0) });
  }
  if (row.status !== "running") return t(statusLabels[row.status]);
  if (row.total === undefined) return t(row.is_dir && !row.loaded ? "driveTransferPacking" : "driveDownloading");
  if (row.loaded === row.total) return t("driveTransferProcessing");
  return percent + "%";
}

function isActive({ status }: DriveTransfer) {
  return status === "queued" || status === "running";
}

function TransferRow({ row, transfers, t }: Props & { row: DriveTransfer }) {
  const { id, name, direction, status, failure, loaded, total } = row;
  const complete = status === "completed";
  const percent =
    complete || (status === "skipped" && loaded > 0)
      ? 100
      : total
        ? Math.min(99, Math.floor((loaded / total) * 100))
        : 0;
  const unknown = status === "running" && total === undefined;
  const action = t(isActive(row) ? "driveTransferCancel" : "driveTransferRemove", { name });
  const conflict = direction === "upload" && uploadConflict(failure?.error);
  const [bulk, setBulk] = useState(false);
  const group = conflict
    ? transfers.rows.filter((r) => r.batch === row.batch && uploadConflict(r.failure?.error) === conflict)
    : [];
  const count = group.reduce((n, r) => n + (r.conflicts?.length ?? 1), 0);
  const multiple = bulk && count > 1;
  function decide(choice: "skip" | "overwrite" | "rename") {
    if (
      multiple &&
      choice === "overwrite" &&
      !window.confirm(t("driveUXConfirm", { dir: row.directory || "/", count }))
    )
      return;
    setBulk(false);
    for (const item of multiple ? group : [row]) transfers.retry(item.id, choice, multiple);
  }
  const fileName = failure?.path?.split("/").pop() || name;
  const ext = fileName.lastIndexOf(".");
  const split = ext > 0 ? ext : fileName.length;
  const statusText = conflict ? t("driveAwaitingChoice") : transferStatus(row, percent, t);
  return (
    <li className={styles.row} data-status={status}>
      <div className={styles.summary}>
        <span className={styles.fileIcon}>
          <FileTypeIcon name={name} isFolder={row.is_dir} />
        </span>
        <span className={styles.name} title={name}>
          {name}
        </span>
        <span className={styles.status}>{statusText}</span>
        <button
          type="button"
          className={styles.dismiss}
          aria-label={action}
          title={action}
          onClick={() => transfers.cancel(row)}
        >
          <X size={16} aria-hidden="true" />
        </button>
      </div>
      <div
        className={styles.track}
        role="progressbar"
        aria-label={name}
        aria-valuenow={unknown ? undefined : percent}
        aria-valuetext={statusText}
      >
        <div className={styles.fill} style={{ width: unknown ? undefined : percent + "%" }} />
      </div>
      <div className={styles.details}>
        <span>
          {formatFileSize(loaded, "binary")}
          {!complete && total !== undefined && " / " + formatFileSize(total, "binary")}
        </span>
        {row.is_dir && direction === "upload" && (
          <span>
            {row.finished}/{row.fileCount}
          </span>
        )}
      </div>
      {failure && conflict && (
        <div role="alert" className={styles.conflict}>
          {t(conflict === "folder" ? "driveUploadFolderConflict" : "driveUploadConflict", {
            name: [row.directory, failure.path || name].filter(Boolean).join("/"),
          })}
          <span className={styles.details}>
            {t("driveUXCopyName", { name: fileName.slice(0, split) + " (1)" + fileName.slice(split) })}
          </span>
          {count > 1 && (
            <label className={styles.choice}>
              <input type="checkbox" checked={multiple} onChange={(e) => setBulk(e.target.checked)} />
              {t("driveUXBatch", { count })}
            </label>
          )}
          {row.conflicts && row.conflicts.length > 1 && (
            <details>
              <summary>{t("driveUXPending", { count: row.conflicts.length })}</summary>
              {row.conflicts.map((path, i) => (
                <div key={i}>{path}</div>
              ))}
            </details>
          )}
          <div className={styles.actions}>
            {conflict === "file" && (
              <Button size="sm" variant="outlineDanger" onClick={() => decide("overwrite")}>
                {t("driveOverwriteFile")}
              </Button>
            )}
            <Button size="sm" variant="secondaryColor" onClick={() => decide("rename")}>
              {t("driveAutoRename")}
            </Button>
            <Button size="sm" variant="secondaryGray" onClick={() => decide("skip")}>
              {t("driveSkipFile")}
            </Button>
          </div>
        </div>
      )}
      {failure && !conflict && (
        <div role="alert" className={styles.failure}>
          {failure.path
            ? t("driveUploadError", {
                name: failure.path,
                count: failure.uploaded ?? 0,
                error: localizeAPIError(failure.error, t),
              })
            : localizeAPIError(failure.error, t)}
          {failure.retryable && (
            <div>
              <Button size="sm" variant="linkColor" onClick={() => transfers.retry(id)}>
                {t("driveRetry")}
              </Button>
            </div>
          )}
        </div>
      )}
    </li>
  );
}

export function DriveTransferPanel(props: Props) {
  const { t, transfers } = props;
  const { rows, panel, setPanel, close } = transfers;
  if (!rows.length && !transfers.duplicates.length) return null;
  if (!panel) {
    return (
      <Button
        className={styles.reopen}
        size="sm"
        onClick={() =>
          setPanel({ direction: transfers.duplicates.length ? "upload" : rows[0].direction, collapsed: false })
        }
      >
        <ArrowDownUp size={16} aria-hidden="true" />
        <span>
          {t("driveTransfers")} ({rows.length})
        </span>
      </Button>
    );
  }
  const { direction, collapsed } = panel;
  const toggle = t(collapsed ? "driveTransfersExpand" : "driveTransfersCollapse");
  const options = (["upload", "download"] as const).map((value) => {
    const group = rows.filter((row) => row.direction === value);
    const completed = group.filter((row) => row.status === "completed").length;
    const label = t(value === "upload" ? "driveUpload" : "driveDownload");
    return { value, label: label + " " + completed + "/" + group.length };
  });
  const visible = rows.filter((row) => row.direction === direction);
  const closeLabel = t("driveUXHide");
  const duplicate = transfers.duplicates[0];
  const uploads = direction === "upload";
  const errors = visible.filter((r) => r.failure?.retryable && !uploadConflict(r.failure.error));
  const active = visible.some(isActive);
  const sum = (get: (r: DriveTransfer) => number) => visible.reduce((n, r) => n + get(r), 0);
  const total = sum((r) => r.total ?? 0),
    loaded = sum((r) => r.loaded);
  const files = sum((r) => r.fileCount ?? 1);
  const done = sum((r) => (r.status === "canceled" ? (r.fileCount ?? 1) : (r.finished ?? 0) + (r.skipped ?? 0)));
  const counts = [
    ["driveUXSuccess", sum((r) => r.finished ?? 0)],
    ["driveUXRunning", visible.filter((r) => r.status === "running").length],
    ["driveUXQueue", visible.filter((r) => r.status === "queued").length],
    ["driveUXPending", sum((r) => r.conflicts?.length ?? 0)],
    ["driveUXErrors", errors.length],
    ["driveUXSkipped", sum((r) => r.skipped ?? 0)],
    ["driveUXStopped", visible.filter((r) => r.status === "canceled").length],
  ] as const;
  return (
    <section className={styles.panel} aria-label={t("driveTransfers")}>
      <div className={styles.header}>
        <SegmentedControl
          variant="underline"
          label={t("driveTransfers")}
          value={direction}
          options={options}
          onChange={(value) => setPanel({ direction: value, collapsed: false })}
        />
        <IconButton
          size="sm"
          variant="tertiaryGray"
          label={toggle}
          title={toggle}
          aria-expanded={!collapsed}
          icon={collapsed ? <ChevronUp size={16} /> : <ChevronDown size={16} />}
          onClick={() => setPanel({ direction, collapsed: !collapsed })}
        />
        <IconButton
          size="sm"
          variant="tertiaryGray"
          label={closeLabel}
          title={closeLabel}
          icon={<X size={16} />}
          onClick={close}
        />
      </div>
      {(visible.length > 0 || (uploads && duplicate)) && (
        <div className={styles.overview}>
          {uploads && (
            <>
              <div className={styles.line}>
                <strong>{t("driveUXSummary", { done, count: files })}</strong>
                <span>
                  {formatFileSize(loaded, "binary")} / {formatFileSize(total, "binary")}
                </span>
              </div>
              <div className={styles.meter}>
                <div
                  className={styles.fill}
                  style={{ width: (total ? Math.min(100, (loaded * 100) / total) : done === files ? 100 : 0) + "%" }}
                />
              </div>
              <div className={styles.line}>
                {counts.map(([key, count]) => (count > 0 ? <span key={key}>{t(key, { count })}</span> : null))}
              </div>
              {!collapsed && active && <div>{t("driveUXWarning")}</div>}
            </>
          )}
          {!collapsed && (
            <div className={styles.actions}>
              {errors.length > 0 && (
                <Button size="sm" variant="linkColor" onClick={() => errors.forEach((r) => transfers.retry(r.id))}>
                  {t("driveUXRetryAll", { count: errors.length })}
                </Button>
              )}
              {uploads && visible.some((r) => !isActive(r) && !r.failure) && (
                <Button variant="linkGray" size="sm" onClick={transfers.clearFinished}>
                  {t("driveUXClear")}
                </Button>
              )}
            </div>
          )}
          {uploads && duplicate && !collapsed && (
            <div role="alert" className={styles.notice}>
              {t("driveUXDuplicate")} {duplicate.tasks.map((task) => task.name).join("、")}
              <div className={styles.actions}>
                <Button size="sm" variant="secondaryColor" onClick={() => transfers.resolveDuplicate(true)}>
                  {t("driveUXCopy")}
                </Button>
                <Button size="sm" variant="secondaryGray" onClick={() => transfers.resolveDuplicate(false)}>
                  {t("driveUXIgnore")}
                </Button>
              </div>
            </div>
          )}
          {!uploads && (
            <Button
              variant={active ? "linkDanger" : "linkGray"}
              size="sm"
              onClick={() => {
                if (!active || window.confirm(t("driveUXCancelCheck"))) transfers.clearDownloads();
              }}
            >
              {t(active ? "driveCancelAllDownloads" : "driveClearDownloadHistory")}
            </Button>
          )}
        </div>
      )}
      {!collapsed && (
        <ul key={direction} className={styles.list}>
          {visible.length ? (
            visible.map((row) => <TransferRow key={row.id} {...props} row={row} />)
          ) : (
            <li className={styles.empty}>
              {t(direction === "upload" ? "driveTransferUploadsEmpty" : "driveTransferDownloadsEmpty")}
            </li>
          )}
        </ul>
      )}
    </section>
  );
}
