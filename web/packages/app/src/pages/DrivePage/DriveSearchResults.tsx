import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@/components/ui";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { searchDriveFiles, type DriveSearchEntry } from "@/api/driveFiles";
import type { TranslateFn } from "@/models/conversations";
import styles from "./DrivePage.module.css";

export default function DriveSearchResults({
  resource,
  query,
  calculatedAt,
  t,
  onOpen,
}: {
  resource: string;
  query: string;
  calculatedAt?: string;
  t: TranslateFn;
  onOpen: (entry: DriveSearchEntry) => void;
}) {
  const [enabled, setEnabled] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setEnabled(true), 200);
    return () => clearTimeout(timer);
  }, []);
  const [cursors, setCursors] = useState([0]);
  const cursor = cursors[cursors.length - 1];
  const search = useQuery({
    queryKey: ["drive-search", resource, query, cursor, calculatedAt],
    queryFn: ({ signal }) => searchDriveFiles(resource, query, cursor, signal),
    enabled,
    refetchInterval: (q) => (q.state.data?.status === "calculating" ? 1500 : false),
    retry: false,
  });
  const entries = search.data?.entries ?? [];
  const unavailable = search.isError || search.data?.status === "unavailable";
  const pending = search.isPending || search.data?.status === "calculating";
  return (
    <section aria-label={t("driveSearchResults")} className={styles.searchResults}>
      <h2>{t("driveSearchResults")}</h2>
      {unavailable && <p role="alert">{t("driveSearchUnavailable")}</p>}
      {!entries.length && !unavailable && <p role="status">{t(pending ? "driveSearching" : "driveNoSearchResults")}</p>}
      <ul>
        {entries.map((entry) => (
          <li key={(entry.isDir ? "d:" : "f:") + entry.path}>
            <button type="button" onClick={() => onOpen(entry)}>
              <FileTypeIcon name={entry.path} isFolder={entry.isDir} />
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
