import { apiErrorCode } from "@/api/client";
import { useEffect, useMemo, useRef, useState, type ChangeEvent } from "react";
import { useSearchParams } from "react-router-dom";
import {
  ArrowDown,
  ArrowDownWideNarrow,
  ArrowUp,
  ChevronDown,
  ChevronRight,
  MoreHorizontal,
  Cloud,
  Download,
  Folder,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Plus,
  Search,
  Trash2,
  Upload,
} from "lucide-react";
import {
  Checkbox,
  Button,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuItem,
  DropdownMenuRoot,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui";
import { useWorkspaceControllerContext, useWorkspaceDialogs } from "@/hooks/workspace";
import { usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import type { PersonalDrive } from "@/api/driveWorkspace";
import {
  downloadDriveEntries,
  driveFileContentURL,
  openDriveEntry,
  uploadDriveFile,
  type DriveFile,
  type DriveSelectionEntry,
} from "@/api/driveFiles";
import { DriveBreadcrumb, CreateDriveDirectoryDialog } from "@/components/business/CloudDrive";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { documentPreviewKind, syntaxLanguageForFile } from "@/components/business/DocumentPreviewPanel";
import type { TranslateFn } from "@/models/conversations";
import { formatFileSize } from "@/shared/lib/fileSize";
import { isAuthenticated } from "@/models/auth";
import { localizeAPIError } from "@/shared/i18n";
import DriveSearchResults from "./DriveSearchResults";
import { DriveFilePreviewDrawer } from "./components/DriveFilePreviewDrawer";
import { useDriveBrowserData } from "./useDriveBrowserData";
import DeleteDriveEntriesDialog from "./DeleteDriveEntriesDialog";
import styles from "./DrivePage.module.css";

const join = (dir: string, name: string) => (dir ? dir + "/" + name : name);
function fileTypeLabel(entry: DriveFile, t: TranslateFn) {
  if (entry.is_dir) return t("driveFolder");
  const language = syntaxLanguageForFile(entry.name, entry.mime_type);
  if (language === "csv") return t("driveTypeSpreadsheet");
  if (language === "markdown" || language === "log") return t("driveTypeDocument");
  if (language) return t("driveTypeCode");
  const kind = documentPreviewKind({ name: entry.name, mediaType: entry.mime_type });
  switch (kind) {
    case "image":
      return t("driveTypeImage");
    case "video":
      return t("driveTypeVideo");
    case "audio":
      return t("driveTypeAudio");
    case "spreadsheet":
      return t("driveTypeSpreadsheet");
    case "powerpoint":
      return t("driveTypePresentation");
    case "unsupported":
      return t("driveFile");
    default:
      return t("driveTypeDocument");
  }
}

type SortKey = "name" | "size" | "modTime";
export default function DrivePage() {
  const { sidebarProps: sidebar } = useWorkspaceControllerContext();
  const { openSettings } = useWorkspaceDialogs();
  const [params, setParams] = useSearchParams();
  const personal = usePersonalDrive(sidebar?.authStatus);
  if (!sidebar) return null;
  const { t, authStatus } = sidebar;
  if (!isAuthenticated(authStatus))
    return (
      <section className={styles.login}>
        <Cloud size={32} />
        <h1>{t("driveCloudDrive")}</h1>
        <Button variant="primary" onClick={() => openSettings("account")}>
          {t("errors.drive_login_required")}
        </Button>
      </section>
    );
  if (!personal.data || personal.isError)
    return (
      <section className={styles.login}>
        {personal.error ? (
          <p role="alert">
            {localizeAPIError(personal.error, t)}{" "}
            {!personal.unavailable && <Button onClick={() => void personal.refetch()}>{t("driveRetry")}</Button>}
          </p>
        ) : (
          <p role="status">{t("driveLoading")}</p>
        )}
      </section>
    );
  function navigate(dir: string) {
    const next = new URLSearchParams(params);
    next.delete("drive");
    if (dir) next.set("dir", dir);
    else next.delete("dir");
    setParams(next);
  }
  return (
    <DriveBrowser
      key={personal.data.drive_id}
      drive={personal.data}
      dir={!params.has("drive") || params.get("drive") === personal.data.drive_id ? params.get("dir") || "" : ""}
      navigate={navigate}
    />
  );
}

type UploadBatch = { files: File[]; directory: string; next: number; uploaded: number };

function DriveBrowser({
  drive,
  dir: currentDir,
  navigate,
}: {
  drive: PersonalDrive;
  dir: string;
  navigate: (dir: string) => void;
}) {
  const { sidebarProps } = useWorkspaceControllerContext();
  const { t, locale } = sidebarProps!;
  const driveID = drive.drive_id;
  const modifiedTime = useMemo(
    () =>
      new Intl.DateTimeFormat(locale === "zh" ? "sv-SE" : locale, {
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      }),
    [locale],
  );
  const [menuEntry, setMenuEntry] = useState("");
  const { root, current, usage, refreshDirectories, refreshAfterWrite } = useDriveBrowserData(drive, currentDir);
  const [search, setSearch] = useState("");
  const [preview, setPreview] = useState<{ dir: string; path: string; file?: DriveFile } | null>(null);
  const previewTrigger = useRef<HTMLElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  useEffect(() => {
    setPreview((open) => (open?.dir === currentDir ? open : null));
  }, [currentDir]);
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "modTime", desc: true });
  const [dialog, setDialog] = useState<"project" | "folder" | null>(null);
  const [deletion, setDeletion] = useState<{
    directory: string;
    entries: (DriveSelectionEntry & { path: string })[];
  } | null>(null);
  const [pending, setPending] = useState("");
  const [error, setError] = useState("");
  const [checked, setChecked] = useState<{ dir: string; entries: DriveSelectionEntry[] }>({ dir: "", entries: [] });
  const [downloadError, setDownloadError] = useState<{
    selection: typeof checked;
    message: string;
  } | null>(null);
  const [interrupted, setInterrupted] = useState<{ batch: UploadBatch; message: string; conflict: boolean } | null>(
    null,
  );
  const activeUpload = useRef<AbortController | null>(null);
  const activeDownload = useRef<AbortController | null>(null);
  useEffect(
    () => () => {
      activeUpload.current?.abort();
      activeDownload.current?.abort();
    },
    [],
  );
  const fileInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const query = search.trim();
  const searching = query.length > 0;
  const revealPath = useRef("");
  const directorySizes = usage.data?.directory_bytes;
  const quota = usage.data?.quota_bytes;
  const used = usage.data?.used_bytes;
  const usageLabel =
    used != null
      ? formatFileSize(used, "binary")
      : !usage.isError && (usage.isPending || usage.data?.status === "calculating")
        ? t("driveUsageCalculating")
        : t("driveUsageUnavailable");
  const projects = (root.data ?? []).filter((f) => f.is_dir);
  const entries = useMemo(() => {
    if (searching) return [];
    const rows = (current.data ?? []).map((entry) => {
      const size = entry.is_dir ? directorySizes?.[entry.name] : entry.size_bytes;
      return { ...entry, size: typeof size === "number" ? size : -1 };
    });
    return rows.sort((a, b) => {
      if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
      if (sort.key === "size" && a.size < 0 !== b.size < 0) return a.size < 0 ? 1 : -1;
      const by =
        sort.key === "size"
          ? a.size - b.size
          : sort.key === "modTime"
            ? Date.parse(a.modified_at) - Date.parse(b.modified_at)
            : a.name.localeCompare(b.name, locale, { numeric: true });
      return (sort.desc ? -by : by) || a.name.localeCompare(b.name, locale);
    });
  }, [current.data, searching, sort, locale, directorySizes]);
  const selectedEntries = checked.dir === currentDir ? checked.entries : [];
  const checkedNames = new Set(selectedEntries.map((entry) => entry.name));
  const busy = !!pending;
  const parts = currentDir ? currentDir.split("/") : [];
  function openDir(path: string) {
    setPreview(null);
    revealPath.current = "";
    setSearch("");
    setError("");
    setChecked({ dir: path, entries: [] });
    navigate(path);
  }
  function showCreate(kind: "project" | "folder") {
    setDialog(kind);
    setError("");
  }
  function changeSort(key: SortKey) {
    setSort((old) => ({ key, desc: old.key === key ? !old.desc : key !== "name" }));
  }
  function uploadSelection(event: ChangeEvent<HTMLInputElement>) {
    const input = event.currentTarget;
    void upload({ files: Array.from(input.files ?? []), directory: currentDir, next: 0, uploaded: 0 });
    input.value = "";
  }
  async function upload(batch: UploadBatch) {
    if (!batch.files.length || busy || activeUpload.current) return;
    const controller = new AbortController();
    activeUpload.current = controller;
    setInterrupted(null);
    setError("");
    let { next, uploaded } = batch;
    try {
      for (; next < batch.files.length; next++) {
        controller.signal.throwIfAborted();
        const file = batch.files[next];
        setPending(t("driveUploading", { name: file.name, index: next + 1, count: batch.files.length }));
        await uploadDriveFile(
          driveID,
          join(batch.directory, file.webkitRelativePath || file.name),
          file,
          controller.signal,
        );
        uploaded++;
      }
    } catch (err) {
      if (!controller.signal.aborted)
        setInterrupted({
          batch: { ...batch, next, uploaded },
          message: t("driveUploadError", {
            name: batch.files[next].webkitRelativePath || batch.files[next].name,
            count: uploaded,
            error: localizeAPIError(err, t),
          }),
          conflict: apiErrorCode(err) === "drive_file_exists",
        });
    } finally {
      if (!controller.signal.aborted) {
        await refreshAfterWrite();
        setPending("");
      }
      activeUpload.current = null;
    }
  }
  async function downloadSelection() {
    if (busy || activeDownload.current || !selectedEntries.length) return;
    const controller = new AbortController();
    activeDownload.current = controller;
    setDownloadError(null);
    setPending(t("driveDownloading"));
    setError("");
    try {
      const { blob, filename } = await downloadDriveEntries(driveID, currentDir, selectedEntries, controller.signal);
      if (controller.signal.aborted) return;
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = filename;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) {
      if (!controller.signal.aborted) {
        const code = apiErrorCode(err);
        const reselect = code === "drive_download_type_changed" || code === "drive_file_missing";
        const selection = reselect ? { dir: currentDir, entries: [] } : checked;
        if (reselect) {
          setChecked((previous) => (previous === checked ? selection : previous));
          void refreshDirectories();
        }
        setDownloadError({ selection, message: localizeAPIError(err, t) });
      }
    } finally {
      activeDownload.current = null;
      if (!controller.signal.aborted) setPending("");
    }
  }
  async function openLocally(path: string) {
    if (busy) return;
    setPending(t("driveOpeningLocally"));
    setError("");
    try {
      await openDriveEntry(driveID, path);
    } catch (err) {
      setError(localizeAPIError(err, t));
    } finally {
      setPending("");
    }
  }
  return (
    <section className={styles.page}>
      <header className={styles.header}>
        <div className={styles.driveHeading}>
          <h1>{t("driveCloudDrive")}</h1>
          <span className={styles.capacity} role="status">
            <HardDrive size={16} strokeWidth={1.75} aria-hidden="true" />
            {t("driveCapacity", {
              used: usageLabel,
              quota:
                quota == null
                  ? t("driveUsageUnavailable")
                  : quota === 0
                    ? t("driveQuotaUnlimited")
                    : formatFileSize(quota, "binary"),
            })}
            {(usage.isError || usage.data?.status === "unavailable") &&
              usage.data?.calculated_at &&
              " · " + t("driveUsageAsOf", { time: modifiedTime.format(new Date(usage.data.calculated_at)) })}
          </span>
        </div>
        <label className={styles.search}>
          <Search size={15} />
          <input
            ref={searchInput}
            aria-label={t("driveSearchProjects")}
            placeholder={t("driveSearchProjects")}
            type="search"
            onKeyDown={(event) => {
              if (event.key === "Escape") setSearch("");
            }}
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setChecked({ dir: "", entries: [] });
              setError("");
            }}
          />
        </label>
      </header>
      <div className={styles.layout}>
        <aside className={styles.projects} aria-label={t("driveAllProjects")}>
          <button
            className={styles.newProject}
            disabled={busy || !root.isSuccess}
            onClick={() => showCreate("project")}
          >
            <Plus size={16} />
            {t("driveNewProject")}
          </button>
          <nav className={styles.projectList} aria-label={t("driveAllProjects")}>
            {projects.map((p) => (
              <button
                key={p.name}
                disabled={busy}
                aria-current={parts[0] === p.name ? "page" : undefined}
                onClick={() => openDir(p.name)}
              >
                <Folder size={16} />
                <span title={p.name}>{p.name}</span>
              </button>
            ))}
          </nav>
        </aside>
        {searching && (
          <DriveSearchResults
            key={query}
            driveID={driveID}
            query={query}
            t={t}
            onOpen={({ path, is_dir }) => {
              if (is_dir) {
                openDir(path);
                return;
              }
              const separator = path.lastIndexOf("/");
              const parent = separator < 0 ? "" : path.slice(0, separator);
              openDir(parent);
              revealPath.current = path;
              previewTrigger.current = null;
              setPreview({ dir: parent, path });
              setChecked({ dir: parent, entries: [{ name: path.slice(separator + 1), is_dir }] });
            }}
          />
        )}
        <div className={styles.files} hidden={searching}>
          <div className={styles.actions}>
            <DriveBreadcrumb parts={parts} onNavigate={openDir} t={t} />
            <div className={styles.tools}>
              <DropdownMenuRoot>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    className={styles.sortButton}
                    aria-label={t("driveSort")}
                    title={t("driveSort")}
                  >
                    <ArrowDownWideNarrow size={16} />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuLabel>{t("driveSort")}</DropdownMenuLabel>
                  {(["name", "size", "modTime"] as const).map((key) => (
                    <DropdownMenuCheckboxItem
                      key={key}
                      checked={sort.key === key}
                      onSelect={() => setSort({ ...sort, key })}
                    >
                      {t("driveColumn_" + key)}
                    </DropdownMenuCheckboxItem>
                  ))}
                  <DropdownMenuSeparator />
                  {[true, false].map((desc) => (
                    <DropdownMenuCheckboxItem
                      key={String(desc)}
                      checked={sort.desc === desc}
                      onSelect={() => setSort({ ...sort, desc })}
                    >
                      {t(desc ? "driveSortDescending" : "driveSortAscending")}
                    </DropdownMenuCheckboxItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenuRoot>
              <Button size="sm" disabled={busy || !current.isSuccess} onClick={() => showCreate("folder")}>
                <FolderPlus size={16} />
                {t("driveNewFolder")}
              </Button>
              <DropdownMenuRoot>
                <DropdownMenuTrigger asChild>
                  <Button size="sm" variant="primary" disabled={busy || !!interrupted || !current.isSuccess}>
                    <Upload size={14} />
                    {t("driveUpload")}
                    <ChevronDown size={13} />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuItem onSelect={() => fileInput.current?.click()}>
                    <Upload size={16} aria-hidden="true" />
                    {t("driveUploadFiles")}
                  </DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => folderInput.current?.click()}>
                    <FolderPlus size={16} aria-hidden="true" />
                    {t("driveUploadFolder")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenuRoot>
              <input hidden multiple type="file" ref={fileInput} onChange={uploadSelection} />
              <input
                hidden
                multiple
                type="file"
                ref={(node) => {
                  folderInput.current = node;
                  node?.setAttribute("webkitdirectory", "");
                }}
                onChange={uploadSelection}
              />
            </div>
          </div>
          {selectedEntries.length > 0 && (
            <div className={styles.selectionBar}>
              <strong>{t("driveSelectedCount", { count: selectedEntries.length })}</strong>
              <Button size="sm" variant="tertiaryGray" disabled={busy} onClick={() => void downloadSelection()}>
                {t("driveDownload")}
              </Button>
              <Button
                size="sm"
                variant="tertiaryDanger"
                disabled={busy}
                onClick={() =>
                  setDeletion({
                    directory: currentDir,
                    entries: selectedEntries.map((entry) => ({ ...entry, path: join(currentDir, entry.name) })),
                  })
                }
              >
                {t("delete")}
              </Button>
              <Button size="sm" variant="linkGray" onClick={() => setChecked({ dir: currentDir, entries: [] })}>
                {t("driveClearSelection")}
              </Button>
            </div>
          )}
          {downloadError?.selection === checked && checked.dir === currentDir && (
            <p role="alert" className={styles.notice}>
              {downloadError.message}{" "}
              {selectedEntries.length > 0 && (
                <Button size="sm" disabled={busy} onClick={() => void downloadSelection()}>
                  {t("driveRetry")}
                </Button>
              )}
            </p>
          )}
          {pending && (
            <p role="status" className={styles.notice}>
              {pending}
            </p>
          )}
          {interrupted && (
            <div role="alert" className={styles.notice}>
              {interrupted.message}{" "}
              <Button size="sm" disabled={busy} onClick={() => void upload(interrupted.batch)}>
                {t("driveRetry")}
              </Button>
              {interrupted.conflict && (
                <Button
                  size="sm"
                  disabled={busy}
                  onClick={() => void upload({ ...interrupted.batch, next: interrupted.batch.next + 1 })}
                >
                  {t("driveSkipFile")}
                </Button>
              )}
              <Button size="sm" disabled={busy} onClick={() => setInterrupted(null)}>
                {t("cancel")}
              </Button>
            </div>
          )}
          {(current.error || root.error || (!dialog && error)) && (
            <p role="alert" className={styles.notice}>
              {error || localizeAPIError(current.error ?? root.error, t)}{" "}
              <Button
                size="sm"
                onClick={() => {
                  setError("");
                  void refreshDirectories();
                }}
              >
                {t("driveRetry")}
              </Button>
            </p>
          )}
          <div className={styles.scroll}>
            <table className={styles.table}>
              <colgroup>
                <col className={styles.selectionColumn} />
                <col />
                <col className={styles.typeColumn} />
                <col className={styles.sizeColumn} />
                <col className={styles.timeColumn} />
                <col className={styles.actionsColumn} />
              </colgroup>
              <thead>
                <tr>
                  <th>
                    <Checkbox
                      aria-label={t("driveSelectAll")}
                      checked={
                        selectedEntries.length > 0 &&
                        ((entries.length > 0 && entries.every((entry) => checkedNames.has(entry.name))) ||
                          "indeterminate")
                      }
                      onCheckedChange={(checked) =>
                        setChecked({
                          dir: currentDir,
                          entries: checked === true ? entries.map(({ name, is_dir }) => ({ name, is_dir })) : [],
                        })
                      }
                    />
                  </th>
                  {(["name", "type", "size", "modTime"] as const).map((k) => (
                    <th key={k} aria-sort={sort.key === k ? (sort.desc ? "descending" : "ascending") : undefined}>
                      {k === "type" ? (
                        t("driveColumn_type")
                      ) : (
                        <button className={styles.sortHeader} onClick={() => changeSort(k)}>
                          {t("driveColumn_" + k)}
                          {sort.key === k && (sort.desc ? <ArrowDown size={12} /> : <ArrowUp size={12} />)}
                        </button>
                      )}
                    </th>
                  ))}
                  <th scope="col" aria-label={t("iaMoreActions")} />
                </tr>
              </thead>
              <tbody>
                {entries.map((f) => (
                  <tr
                    key={f.name}
                    data-selected={checkedNames.has(f.name)}
                    onContextMenu={(event) => {
                      if (!busy) {
                        event.preventDefault();
                        setMenuEntry(f.path);
                      }
                    }}
                  >
                    <td>
                      <Checkbox
                        aria-label={t("driveSelectEntry", { name: f.name })}
                        checked={checkedNames.has(f.name)}
                        onCheckedChange={(checked) =>
                          setChecked({
                            dir: currentDir,
                            entries:
                              checked === true
                                ? [...selectedEntries, { name: f.name, is_dir: f.is_dir }]
                                : selectedEntries.filter((entry) => entry.name !== f.name),
                          })
                        }
                      />
                    </td>
                    <td>
                      <button
                        type="button"
                        className={styles.fileName}
                        title={f.name}
                        aria-haspopup={f.is_dir ? undefined : "dialog"}
                        ref={(button) => {
                          if (button && revealPath.current === f.path) {
                            revealPath.current = "";
                            previewTrigger.current = button;
                            setPreview((open) => (open?.path === f.path ? { ...open, file: f } : open));
                            button.scrollIntoView?.({ block: "nearest" });
                          }
                        }}
                        onClick={(event) => {
                          if (f.is_dir) openDir(f.path);
                          else {
                            previewTrigger.current = event.currentTarget;
                            setPreview({ dir: currentDir, path: f.path, file: f });
                          }
                        }}
                      >
                        {f.is_dir ? (
                          <FolderOpen size={16} />
                        ) : (
                          <span className={styles.fileIcon}>
                            <FileTypeIcon name={f.name} mediaType={f.mime_type} />
                          </span>
                        )}
                        <span className={styles.nameText}>{f.name}</span>
                      </button>
                    </td>
                    <td>{fileTypeLabel(f, t)}</td>
                    <td>{f.size < 0 ? "—" : formatFileSize(f.size, "binary")}</td>
                    <td>
                      <time dateTime={f.modified_at}>
                        {Number.isFinite(Date.parse(f.modified_at))
                          ? modifiedTime.format(new Date(f.modified_at))
                          : "—"}
                      </time>
                    </td>
                    <td>
                      <div className={styles.rowActions} data-open={menuEntry === f.path}>
                        <DropdownMenuRoot
                          open={menuEntry === f.path}
                          onOpenChange={(open) => setMenuEntry(open ? f.path : "")}
                        >
                          <DropdownMenuTrigger asChild>
                            <button
                              type="button"
                              title={t("iaMoreActions")}
                              disabled={busy}
                              aria-label={t("driveEntryActions", { name: f.name })}
                            >
                              <MoreHorizontal size={16} />
                            </button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end" sticky="always" collisionPadding={8}>
                            {drive.can_open_locally && (
                              <DropdownMenuSub>
                                <DropdownMenuSubTrigger>
                                  <FolderOpen size={16} />
                                  {t("driveOpenLocally")}
                                  <ChevronRight size={14} />
                                </DropdownMenuSubTrigger>
                                <DropdownMenuSubContent collisionPadding={8}>
                                  <DropdownMenuItem onSelect={() => void openLocally(f.path)}>
                                    {t(f.is_dir ? "driveOpenDirectory" : "driveRevealFile")}
                                  </DropdownMenuItem>
                                </DropdownMenuSubContent>
                              </DropdownMenuSub>
                            )}
                            {!f.is_dir && (
                              <DropdownMenuItem asChild className="no-underline">
                                <a href={driveFileContentURL(driveID, f.path)} download={f.name}>
                                  <Download size={16} aria-hidden="true" />
                                  {t("driveDownload")}
                                </a>
                              </DropdownMenuItem>
                            )}
                            <DropdownMenuItem
                              danger
                              onSelect={() => setDeletion({ directory: currentDir, entries: [f] })}
                            >
                              <Trash2 size={16} aria-hidden="true" />
                              {t("delete")}
                            </DropdownMenuItem>
                          </DropdownMenuContent>
                        </DropdownMenuRoot>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
            {!entries.length && !current.isError && (
              <p role="status" className={styles.empty}>
                {t(current.isPending ? "driveRefreshing" : "driveEmptyDirectory")}
              </p>
            )}
          </div>
        </div>
      </div>
      {preview && preview.dir === currentDir && (
        <DriveFilePreviewDrawer
          driveID={driveID}
          path={preview.path}
          file={preview.file ?? current.data?.find((entry) => entry.path === preview.path)}
          loading={!preview.file && current.isPending}
          trigger={previewTrigger}
          fallbackFocus={searchInput}
          onClose={() => setPreview(null)}
          t={t}
        />
      )}
      {deletion && (
        <DeleteDriveEntriesDialog
          driveID={driveID}
          entries={deletion.entries}
          t={t}
          onDeleted={(deleted) => {
            const removed = new Set(deleted);
            setChecked((previous) =>
              previous.dir === deletion.directory
                ? { ...previous, entries: previous.entries.filter((entry) => !removed.has(entry.name)) }
                : previous,
            );
            void refreshAfterWrite();
          }}
          onClose={() => setDeletion(null)}
        />
      )}
      {dialog && (
        <CreateDriveDirectoryDialog
          kind={dialog}
          parent={dialog === "project" ? "" : currentDir}
          driveID={driveID}
          t={t}
          onClose={() => setDialog(null)}
          onCreated={(path) => {
            setDialog(null);
            if (dialog === "project") openDir(path);
            void refreshAfterWrite();
          }}
        />
      )}
    </section>
  );
}
