import { useRef, useState } from "react";
import { ArrowDownUp, Check, Pause, Play, X } from "lucide-react";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { Button, IconButton, SegmentedControl, PopoverRoot, PopoverTrigger, PopoverContent } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { apiErrorCode } from "@/api/client";
import { localizeAPIError } from "@/shared/i18n";
import { formatFileSize } from "@/shared/lib/fileSize";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";
import { uploadConflict, type DriveTransfer, type useDriveTransferQueue } from "./useDriveTransfers";
import styles from "./DriveTransferPanel.module.css";

type Props = {
  transfers: ReturnType<typeof useDriveTransferQueue>;
  t: TranslateFn;
};

const statusLabels = {
  paused: "driveTransferPaused",
  offline: "driveTransferReconnecting",
  queued: "driveTransferQueued",
  completed: "driveTransferCompleted",
  canceled: "driveTransferCanceled",
  failed: "driveTransferFailed",
  skipped: "driveTransferSkipped",
};

function transferStatus(row: DriveTransfer, t: TranslateFn) {
  if (row.status === "skipped" && row.is_dir) {
    return t("driveTransferSkippedCount", { count: row.skipped ?? 0 });
  }
  if (row.saving) return t("driveTransferSaving");
  if (row.status !== "running") return t(statusLabels[row.status]);
  if (row.preparing) return t("driveTransferPacking");
  if (row.total === undefined) return t(row.is_dir && !row.loaded ? "driveTransferPacking" : "driveDownloading");
  if (row.loaded === row.total) return t("driveTransferProcessing");
  return t(row.direction === "upload" ? "driveUploading" : "driveDownloading");
}

function isActive({ status }: DriveTransfer) {
  return status === "queued" || status === "running";
}

function canPause(row: DriveTransfer) {
  return (row.direction === "upload" || row.resumable) && !row.saving && (isActive(row) || row.status === "offline");
}
function needsRestart(row: DriveTransfer) {
  return ["drive_download_changed", "drive_download_partial_invalid"].includes(apiErrorCode(row.failure?.error));
}

function processed(row: DriveTransfer) {
  if (row.status === "canceled") return row.fileCount ?? 1;
  return (row.finished ?? 0) + (row.skipped ?? 0);
}

function canceledCount(row: DriveTransfer) {
  return row.status === "canceled" ? processed(row) - (row.finished ?? 0) - (row.skipped ?? 0) : 0;
}

function TransferRow({ row, transfers, t }: Props & { row: DriveTransfer }) {
  const { id, name, direction, status, failure, loaded, total } = row;
  const complete = status === "completed";
  const ratio = total ? (loaded / total) * 100 : 0;
  const live = direction === "download" && row.resumable;
  const percent =
    complete || status === "skipped"
      ? 100
      : live
        ? Math.min(99.9, Math.round(ratio * 10) / 10)
        : Math.min(99, Math.floor(ratio));
  const progressLabel = live && ratio > 0 && ratio < 0.1 && !complete ? "<0.1%" : percent + "%";
  const progress = live && !complete ? Math.min(99.9, ratio) : percent;
  const awaitingData = live && !row.preparing && loaded === 0 && !!total;
  const unknown = status === "running" && (total === undefined || awaitingData);
  const paused = status === "paused";
  const picker = useRef<HTMLInputElement>(null);
  const toggle =
    direction === "upload"
      ? t(paused ? "driveResumeUpload" : "drivePauseUpload", { name })
      : t(paused ? "driveResumeDownload" : "drivePauseDownload", { name });
  const action = t(isActive(row) || paused || status === "offline" ? "driveTransferCancel" : "driveTransferRemove", {
    name,
  });
  const conflict = direction === "upload" && uploadConflict(failure?.error);
  const [bulk, setBulk] = useState(false);
  const [revealFailed, setRevealFailed] = useState(false);
  async function revealDownload() {
    const driveDownload = getDesktopBridge()?.driveDownload;
    if (!row.downloadId || !driveDownload) return;
    try {
      await driveDownload({ action: "reveal", id: row.downloadId });
      setRevealFailed(false);
    } catch {
      setRevealFailed(true);
    }
  }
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
  const statusText = conflict ? t("driveAwaitingChoice") : transferStatus(row, t);
  return (
    <li className={styles.row} data-status={conflict ? "conflict" : status}>
      <div className={styles.summary}>
        <span className={styles.fileIcon}>
          <FileTypeIcon name={name} isFolder={row.is_dir && !row.downloadId} />
        </span>
        <span className={styles.name} title={name}>
          {name}
        </span>
        <span className={styles.status}>
          {complete && <Check size={15} aria-hidden="true" />}
          {(status === "running" || paused || status === "offline") && !unknown ? progressLabel : statusText}
        </span>
        {(canPause(row) || (paused && !row.needsSource)) && (
          <button
            type="button"
            className={styles.dismiss}
            title={toggle}
            aria-label={toggle}
            onClick={() => (paused ? transfers.resume(id) : transfers.pause(id))}
          >
            {paused ? <Play size={15} aria-hidden="true" /> : <Pause size={15} aria-hidden="true" />}
          </button>
        )}
        <button
          type="button"
          disabled={row.saving}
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
        aria-valuenow={unknown ? undefined : progress}
        aria-valuetext={unknown ? statusText : progressLabel + " " + statusText}
      >
        <div className={styles.fill} style={{ width: unknown ? undefined : progress + "%" }} />
      </div>
      {!conflict && (
        <div className={styles.details}>
          <span>
            {unknown && awaitingData ? (
              formatFileSize(total, "binary")
            ) : (
              <>
                {formatFileSize(loaded, "binary")}
                {!complete && status !== "skipped" && total !== undefined && " / " + formatFileSize(total, "binary")}
              </>
            )}
          </span>
          {row.is_dir && direction === "upload" && (
            <span>
              {t(row.includesFolders ? "driveItemsSummary" : "driveUXSummary", {
                done: processed(row),
                count: row.fileCount ?? 0,
              })}
            </span>
          )}
          {row.is_dir && direction === "upload" && canceledCount(row) > 0 && (
            <span>{t("driveUXCanceled", { count: canceledCount(row) })}</span>
          )}
          {(status === "running" || status === "offline") && !unknown && <span>{statusText}</span>}
          {complete && direction === "download" && row.downloadId && (
            <Button size="sm" variant="linkColor" onClick={revealDownload}>
              {t(navigator.platform.startsWith("Mac") ? "driveShowInFinder" : "driveRevealFile")}
            </Button>
          )}
        </div>
      )}
      {revealFailed && (
        <div role="alert" className={styles.failure}>
          {t("driveRevealDownloadFailed")}
        </div>
      )}
      {paused && row.needsSource && (
        <div className={styles.reselect}>
          {row.sourceChanged && (
            <span role="alert" className={styles.failure}>
              {t("driveSourceChanged")}
            </span>
          )}
          <input
            ref={(node) => {
              picker.current = node;
              if (row.is_dir) node?.setAttribute("webkitdirectory", "");
            }}
            type="file"
            hidden
            multiple={row.is_dir}
            onChange={(event) => {
              const selected = Array.from(event.currentTarget.files ?? []);
              event.currentTarget.value = "";
              if (selected.length) transfers.resume(id, selected);
            }}
          />
          <Button variant="linkColor" size="sm" onClick={() => picker.current?.click()}>
            {t(row.is_dir ? "driveSelectOriginalFolder" : "driveSelectOriginalFile")}
          </Button>
        </div>
      )}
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
            <Button size="sm" variant="secondaryColor" onClick={() => decide("rename")}>
              {t("driveAutoRename")}
            </Button>
            {conflict === "file" && (
              <Button size="sm" variant="outlineDanger" onClick={() => decide("overwrite")}>
                {t("driveOverwriteFile")}
              </Button>
            )}
            <Button size="sm" variant="secondaryGray" onClick={() => decide("skip")}>
              {t("driveSkipFile")}
            </Button>
          </div>
        </div>
      )}
      {failure && !conflict && (
        <div role="alert" className={styles.failure}>
          {failure.path
            ? t(row.includesFolders ? "driveUploadItemError" : "driveUploadError", {
                name: failure.path,
                count: failure.uploaded ?? 0,
                error: localizeAPIError(failure.error, t),
              })
            : localizeAPIError(failure.error, t)}
          {failure.retryable && (
            <div>
              <Button size="sm" variant="linkColor" onClick={() => transfers.retry(id)}>
                {t(needsRestart(row) ? "driveRestartDownload" : "driveRetry")}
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
  const { direction, open } = panel;
  const options = (["upload", "download"] as const).map((value) => {
    const group = rows.filter((row) => row.direction === value);
    const label = t(value === "upload" ? "driveUpload" : "driveDownload");
    return { value, label: label + " " + group.length };
  });
  const visible = rows.filter((row) => row.direction === direction);
  const closeLabel = t("driveUXHide");
  const duplicate = transfers.duplicates[0];
  const uploads = direction === "upload";
  const errors = visible.filter((r) => r.failure?.retryable && !uploadConflict(r.failure.error));
  const pausable = visible.filter(canPause);
  const resumable = visible.filter((row) => row.status === "paused" && !row.needsSource);
  const active = visible.some((row) => isActive(row) || row.status === "paused" || row.status === "offline");
  const indicator =
    duplicate || rows.some((row) => row.status === "failed") ? "attention" : rows.some(isActive) ? "busy" : undefined;
  const title = t("driveTransfers");
  const clearable = visible.some((row) => ["completed", "skipped", "canceled"].includes(row.status));
  const showSummary = uploads && visible.length > 1;
  const showBulk = uploads
    ? showSummary && pausable.length + resumable.length > 0
    : pausable.length + resumable.length > 1;
  const processedCount = visible.reduce((total, row) => total + processed(row), 0);
  const itemCount = visible.reduce((total, row) => total + (row.fileCount ?? 1), 0);
  const skipped = visible.reduce((total, row) => total + (row.skipped ?? 0), 0);
  const canceled = visible.reduce((total, row) => total + canceledCount(row), 0);
  return (
    <PopoverRoot open={open} onOpenChange={(next) => setPanel({ direction, open: next })}>
      <PopoverTrigger asChild>
        <button
          className={styles.trigger}
          type="button"
          aria-label={title}
          title={title}
          data-indicator={indicator}
          data-floating={!transfers.anchor || !!transfers.preview}
        >
          <ArrowDownUp size={18} aria-hidden="true" />
        </button>
      </PopoverTrigger>
      <PopoverContent
        className={styles.popover}
        aria-label={title}
        align="end"
        side="bottom"
        sideOffset={8}
        portalContainer={transfers.preview}
        onFocusOutside={(event) => {
          // Pickers and menus can restore focus just after starting a transfer.
          if (event.target instanceof HTMLElement && event.target.matches("input[type=file], [aria-haspopup=menu]"))
            event.preventDefault();
        }}
        onOpenAutoFocus={(event) => event.preventDefault()}
      >
        <section className={styles.panel} aria-label={title}>
          <div className={styles.header}>
            <strong>{title}</strong>
            <IconButton
              size="sm"
              variant="tertiaryGray"
              label={closeLabel}
              title={closeLabel}
              icon={<X size={16} />}
              onClick={close}
            />
          </div>
          <div className={styles.tabs}>
            <SegmentedControl
              variant="underline"
              label={title}
              value={direction}
              options={options}
              onChange={(value) => setPanel({ direction: value, open: true })}
            />
          </div>
          <div className={styles.scroll} key={direction}>
            {showSummary && (
              <div className={styles.overview}>
                {t(visible.some((row) => row.includesFolders) ? "driveItemsSummary" : "driveUXSummary", {
                  done: processedCount,
                  count: itemCount,
                })}
                {skipped > 0 && <span>{t("driveUXSkipped", { count: skipped })}</span>}
                {canceled > 0 && <span>{t("driveUXCanceled", { count: canceled })}</span>}
              </div>
            )}
            {uploads && duplicate && (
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
            <ul className={styles.list}>
              {visible.length ? (
                visible.map((row) => <TransferRow key={row.id} {...props} row={row} />)
              ) : (
                <li className={styles.empty}>
                  {t(uploads ? "driveTransferUploadsEmpty" : "driveTransferDownloadsEmpty")}
                </li>
              )}
            </ul>
          </div>
          <div className={styles.footer}>
            {showBulk && (
              <Button
                size="sm"
                variant="linkColor"
                className={styles.bulk}
                onClick={() =>
                  pausable.length
                    ? pausable.forEach((row) => transfers.pause(row.id))
                    : resumable.forEach((row) => transfers.resume(row.id))
                }
              >
                {t(pausable.length ? "drivePauseAll" : "driveResumeAll")}
              </Button>
            )}
            {errors.length > 0 && !errors.some(needsRestart) && (
              <Button size="sm" variant="linkColor" onClick={() => errors.forEach((row) => transfers.retry(row.id))}>
                {t("driveUXRetryAll", { count: errors.length })}
              </Button>
            )}
            {!uploads && active && (
              <Button
                variant="linkDanger"
                aria-label={t("driveCancelAllDownloads")}
                disabled={visible.some((row) => row.saving)}
                size="sm"
                onClick={() => {
                  if (window.confirm(t("driveUXCancelCheck"))) transfers.clearDownloads();
                }}
              >
                {t("driveCancelAllShort")}
              </Button>
            )}
            {!uploads && !active && visible.length > 0 ? (
              <Button variant="linkColor" size="sm" onClick={transfers.clearDownloads}>
                {t("driveClearDownloadHistory")}
              </Button>
            ) : (
              <Button variant="linkColor" size="sm" disabled={!clearable} onClick={transfers.clearFinished}>
                {t("driveUXClear")}
              </Button>
            )}
          </div>
        </section>
      </PopoverContent>
    </PopoverRoot>
  );
}
