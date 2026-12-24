import { useEffect, useState, type ReactNode } from "react";
import { Button } from "@/components/ui";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import type { PersonalDrive } from "@/api/driveWorkspace";
import type { DriveEntryRef } from "@/api/driveFiles";
import type { TranslateFn } from "@/models/conversations";
import { useDriveSearch } from "./useDriveBrowserData";
import { isHiddenPath } from "@/models/drive";
import styles from "./DrivePage.module.css";

export default function DriveSearchResults({
  drive,
  showHidden,
  options,
  query,
  t,
  onOpen,
}: {
  drive: PersonalDrive;
  showHidden: boolean;
  options: ReactNode;
  query: string;
  t: TranslateFn;
  onOpen: (entry: DriveEntryRef) => void;
}) {
  const [enabled, setEnabled] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setEnabled(true), 200);
    return () => clearTimeout(timer);
  }, []);
  const [cursors, setCursors] = useState([0]);
  const cursor = cursors[cursors.length - 1];
  const search = useDriveSearch(drive, query, cursor, enabled, showHidden);
  const entries = (search.data?.entries ?? []).filter((e) => showHidden || !isHiddenPath(e.path));
  const { unavailable } = search;
  const pending = search.isPending || (search.data?.status === "calculating" && !search.data.calculated_at);
  return (
    <section aria-label={t("driveSearchResults")} className={styles.searchResults}>
      <div className={styles.searchHeading}>
        <h2>{t("driveSearchResults")}</h2>
        {options}
      </div>
      {unavailable && <p role="alert">{t("driveSearchUnavailable")}</p>}
      {!entries.length && !unavailable && <p role="status">{t(pending ? "driveSearching" : "driveNoSearchResults")}</p>}
      <ul>
        {entries.map((entry) => (
          <li data-hidden-item={isHiddenPath(entry.path)} key={(entry.is_dir ? "d:" : "f:") + entry.path}>
            <button type="button" onClick={() => onOpen(entry)}>
              <FileTypeIcon name={entry.path} isFolder={entry.is_dir} />
              <span className={styles.searchResultPath}>{entry.path}</span>
            </button>
          </li>
        ))}
      </ul>
      {(cursor > 0 || search.data?.next_cursor != null) && (
        <nav aria-label={t("driveSearchResults")}>
          <Button size="sm" disabled={!cursor} onClick={() => setCursors(cursors.slice(0, -1))}>
            {t("drivePreviousResults")}
          </Button>
          <Button
            size="sm"
            disabled={!search.data?.next_cursor}
            onClick={() => {
              if (search.data?.next_cursor) setCursors([...cursors, search.data.next_cursor]);
            }}
          >
            {t("driveNextResults")}
          </Button>
        </nav>
      )}
    </section>
  );
}
