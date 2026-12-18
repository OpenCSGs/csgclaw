import { ArrowDownUp, ChevronDown, ChevronUp, CircleX, File, Folder, FolderOpen, X } from "lucide-react";
import { Button, IconButton, SegmentedControl } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";
import { formatFileSize } from "@/shared/lib/fileSize";
import { uploadConflict, type DriveTransfer, type useDriveTransferQueue } from "./useDriveTransfers";
import styles from "./DriveTransferPanel.module.css";

type Props = {
  transfers: ReturnType<typeof useDriveTransferQueue>;
  openDir: (directory: string) => void;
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

function TransferRow({ row, transfers, openDir, t }: Props & { row: DriveTransfer }) {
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
  const statusText = conflict ? t("driveAwaitingChoice") : transferStatus(row, percent, t);
  const Icon = row.is_dir ? Folder : File;
  return (
    <li className={styles.row} data-status={status}>
      <div className={styles.summary}>
        <Icon size={16} aria-hidden="true" />
        <span className={styles.name} title={name}>
          {name}
        </span>
        <span className={styles.status}>{statusText}</span>
        {complete && direction === "download" && (
          <Button
            size="sm"
            variant="linkGray"
            title={t("driveTransferLocation", { name })}
            onClick={() => openDir(row.directory)}
          >
            <FolderOpen size={15} aria-hidden="true" />
            {t("driveTransferFolder")}
          </Button>
        )}
        <IconButton
          size="sm"
          variant="tertiaryGray"
          label={action}
          title={action}
          icon={<CircleX size={17} />}
          onClick={() => transfers.cancel(row)}
        />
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
          <div className="flex flex-wrap gap-x-4 gap-y-1">
            {conflict === "file" && (
              <Button size="sm" variant="linkDanger" onClick={() => transfers.retry(id, "overwrite")}>
                {t("driveOverwriteFile")}
              </Button>
            )}
            <Button size="sm" variant="linkColor" onClick={() => transfers.retry(id, "rename")}>
              {t("driveAutoRename")}
            </Button>
            <Button size="sm" variant="linkGray" onClick={() => transfers.retry(id, "skip")}>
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
  if (!rows.length) return null;
  if (!panel) {
    return (
      <Button
        className={styles.reopen}
        size="sm"
        onClick={() => setPanel({ direction: rows[0].direction, collapsed: false })}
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
  const closeLabel =
    direction === "download" && visible.length
      ? t(visible.some(isActive) ? "driveCancelAllDownloads" : "driveClearDownloadHistory")
      : t("close");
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
