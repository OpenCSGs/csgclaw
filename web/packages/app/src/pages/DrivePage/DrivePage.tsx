import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ChangeEvent } from "react";
import { useSearchParams } from "react-router-dom";
import {
  ArrowDown,
  ArrowDownWideNarrow,
  ArrowUp,
  ChevronDown,
  ChevronRight,
  MessageCircle,
  MoreHorizontal,
  Cloud,
  Download,
  Folder,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Plus,
  Search,
  Settings2,
  Trash2,
  Upload,
} from "lucide-react";
import {
  Checkbox,
  IconButton,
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
import type { PersonalDrive } from "@/api/driveWorkspace";
import { listDriveFiles, openDriveEntry, type DriveFile, type DriveSelectionEntry } from "@/api/driveFiles";
import { pickUploadFolder, useDriveTransfers } from "@/components/business/DriveTransfers";
import { DriveBreadcrumb, CreateDriveDirectoryDialog } from "@/components/business/CloudDrive";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { documentPreviewKind, syntaxLanguageForFile } from "@/components/business/DocumentPreviewPanel";
import type { TranslateFn } from "@/models/conversations";
import { formatFileSize } from "@/shared/lib/fileSize";
import { isAuthenticated } from "@/models/auth";
import { localizeAPIError } from "@/shared/i18n";
import DriveSearchResults from "./DriveSearchResults";
import { DriveFilePreviewDrawer } from "./components/DriveFilePreviewDrawer";
import { useDriveBrowserData, useDrivePageAccount } from "./useDriveBrowserData";
import DeleteDriveEntriesDialog from "./DeleteDriveEntriesDialog";
import { workspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { isHiddenPath } from "@/models/drive";
import { useDrivePageVisibility } from "./useDriveVisibility";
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
  const personal = useDrivePageAccount(sidebar?.authStatus);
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
  if (!personal.data)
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
  function navigate(dir: string, replace = false) {
    const next = new URLSearchParams(params);
    next.delete("drive");
    if (dir) next.set("dir", dir);
    else next.delete("dir");
    setParams(next, { replace });
  }
  return (
    <DriveBrowser
      key={JSON.stringify([workspaceAccess(authStatus).accountKey, personal.data.drive_id])}
      drive={personal.data}
      accountError={personal.error}
      retryAccount={personal.refetch}
      dir={!params.has("drive") || params.get("drive") === personal.data.drive_id ? params.get("dir") || "" : ""}
      navigate={navigate}
      refreshMount={() => personal.refetch()}
    />
  );
}

function DriveBrowser({
  drive,
  accountError,
  retryAccount,
  dir,
  navigate,
  refreshMount,
}: {
  drive: PersonalDrive;
  accountError: Error | null;
  retryAccount: () => void;
  dir: string;
  navigate: (dir: string, replace?: boolean) => void;
  refreshMount: () => Promise<unknown>;
}) {
  const { sidebarProps, floatingChatProps } = useWorkspaceControllerContext();
  const { t, locale } = sidebarProps!;
  const { showHidden, setShowHidden } = useDrivePageVisibility(workspaceAccess(sidebarProps?.authStatus).accountKey);
  const scroll = useRef<HTMLDivElement>(null);
  const atBottom = useRef(false);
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
  const {
    root,
    projects,
    directory: currentDir,
    current,
    usage,
    refreshDirectories,
    refreshAfterWrite,
    updateProject,
  } = useDriveBrowserData(drive, dir, showHidden);
  useEffect(() => {
    if (root.isSuccess && dir !== currentDir) navigate(currentDir, true);
  }, [root.isSuccess, dir, currentDir, navigate]);
  const [search, setSearch] = useState("");
  const [dialog, setDialog] = useState<{ kind: "project" | "folder"; parent: string } | null>(null);
  const [preview, setPreview] = useState<{ dir: string; path: string; file?: DriveFile } | null>(null);
  const previewTrigger = useRef<HTMLElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  useEffect(() => {
    setPreview((open) => (open?.dir === currentDir ? open : null));
    setDialog((open) => (open?.kind === "folder" && open.parent !== currentDir ? null : open));
  }, [currentDir]);
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "modTime", desc: true });
  const [deletion, setDeletion] = useState<{
    directory: string;
    entries: (DriveSelectionEntry & { path: string })[];
  } | null>(null);
  const [pending, setPending] = useState("");
  const [mounting, setMounting] = useState(false);
  const [mountError, setMountError] = useState("");
  const [error, setError] = useState("");
  const [checked, setChecked] = useState<{ dir: string; entries: DriveSelectionEntry[] }>({ dir: "", entries: [] });
  const transfers = useDriveTransfers(
    { driveID, refreshAfterWrite },
    {
      onStaleEntry(directory, name) {
        setChecked((previous) =>
          previous.dir === directory
            ? { ...previous, entries: previous.entries.filter((entry) => entry.name !== name) }
            : previous,
        );
        void refreshDirectories();
      },
    },
  );
  const fileInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const query = search.trim();
  const searching = query.length > 0;
  const mountFailed = Boolean(mountError) && drive.mount_status !== "mounted";
  const directoryErrorMessage = current.error || root.error ? localizeAPIError(current.error ?? root.error, t) : "";
  const showMountError = mountFailed && (searching || (error || directoryErrorMessage) !== mountError);
  const revealPath = useRef("");
  const directorySizes = usage.data?.directory_bytes;
  const quota = usage.data?.quota_bytes;
  const used = usage.data?.used_bytes;
  const usageLabel =
    used != null
      ? formatFileSize(used, "binary")
      : !usage.unavailable && (usage.isPending || usage.data?.status === "calculating")
        ? t("driveUsageCalculating")
        : t("driveUsageUnavailable");
  const capacity = t("driveCapacity", {
    used: usageLabel,
    quota:
      quota == null
        ? t("driveUsageUnavailable")
        : quota === 0
          ? t("driveQuotaUnlimited")
          : formatFileSize(quota, "binary"),
  });
  const capacityLabel =
    usage.unavailable && usage.data?.calculated_at
      ? capacity + " · " + t("driveUsageAsOf", { time: modifiedTime.format(new Date(usage.data.calculated_at)) })
      : capacity;
  const showError = Boolean(current.error || root.error || accountError || (!dialog && error));
  useLayoutEffect(() => {
    const el = scroll.current;
    if (el && showError && atBottom.current) el.scrollTop = el.scrollHeight;
  }, [showError]);
  const entries = useMemo(() => {
    if (!currentDir) return [];
    const rows = (current.data ?? [])
      .filter((f) => showHidden || !isHiddenPath(join(currentDir, f.name)))
      .map((entry) => {
        const size = entry.is_dir ? directorySizes?.[entry.name] : entry.size_bytes;
        const time = Date.parse(entry.modified_at ?? "");
        return { ...entry, size: typeof size === "number" ? size : -1, modified: Number.isFinite(time) ? time : null };
      });
    return rows.sort((a, b) => {
      if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
      if (sort.key === "size" && a.size < 0 !== b.size < 0) return a.size < 0 ? 1 : -1;
      if (sort.key === "modTime" && (a.modified === null) !== (b.modified === null))
        return a.modified === null ? 1 : -1;
      const by =
        sort.key === "size"
          ? a.size - b.size
          : sort.key === "modTime"
            ? (a.modified ?? 0) - (b.modified ?? 0)
            : a.name.localeCompare(b.name, locale, { numeric: true });
      return (sort.desc ? -by : by) || a.name.localeCompare(b.name, locale);
    });
  }, [current.data, currentDir, showHidden, sort, locale, directorySizes]);
  const entryTypes = useMemo(() => new Map(entries.map((entry) => [entry.name, entry.is_dir])), [entries]);
  // A search can select a path before its parent directory has loaded.
  useLayoutEffect(() => {
    if (checked.dir !== currentDir || !checked.entries.length) return;
    const valid = checked.entries.filter((entry) =>
      current.data
        ? entryTypes.get(entry.name) === entry.is_dir
        : showHidden || !isHiddenPath(join(currentDir, entry.name)),
    );
    if (valid.length !== checked.entries.length) setChecked({ dir: currentDir, entries: valid });
  }, [entryTypes, checked, currentDir, current.data, showHidden]);
  const selectedEntries = checked.dir === currentDir && current.data ? checked.entries : [];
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
    setDialog({ kind, parent: kind === "project" ? "" : currentDir });
    setError("");
  }
  function changeSort(key: SortKey) {
    setSort((old) => ({ key, desc: old.key === key ? !old.desc : key !== "name" }));
  }
  function uploadSelection(event: ChangeEvent<HTMLInputElement>) {
    const input = event.currentTarget;
    if (currentDir) transfers.upload(currentDir, Array.from(input.files ?? []));
    input.value = "";
  }
  async function uploadFolder() {
    if (!currentDir) return;
    const signal = transfers.selectionSignal();
    if (!signal) return;
    try {
      const items = await pickUploadFolder(signal);
      if (signal.aborted) return;
      if (items) transfers.upload(currentDir, items);
      else {
        setError(t("driveFolderFilesOnly"));
        folderInput.current?.click();
      }
    } catch (err) {
      if (signal.aborted || (err instanceof DOMException && err.name === "AbortError")) return;
      setError(t("driveFolderReadError"));
    }
  }
  async function mountDrive() {
    if (mounting) return;
    setMounting(true);
    setMountError("");
    try {
      await listDriveFiles(driveID, "", undefined, true);
      await Promise.all([refreshMount(), refreshDirectories()]);
    } catch (err) {
      setMountError(localizeAPIError(err, t));
      await refreshMount();
    } finally {
      setMounting(false);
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
  const menuLabel = t(searching ? "driveDisplayOptions" : "driveSortDisplay");
  const sortMenu = (
    <DropdownMenuRoot>
      <DropdownMenuTrigger asChild>
        <button type="button" className={styles.sortButton} aria-label={menuLabel} title={menuLabel}>
          {searching ? <Settings2 size={16} /> : <ArrowDownWideNarrow size={16} />}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className={styles.sortMenu}>
        {!searching && (
          <>
            <DropdownMenuLabel>{t("driveSort")}</DropdownMenuLabel>
            {(["name", "size", "modTime"] as const).map((key) => (
              <DropdownMenuCheckboxItem key={key} checked={sort.key === key} onSelect={() => setSort({ ...sort, key })}>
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
            <DropdownMenuSeparator />
          </>
        )}
        <DropdownMenuLabel>{t("driveDisplayOptions")}</DropdownMenuLabel>
        <DropdownMenuCheckboxItem checked={showHidden} onCheckedChange={setShowHidden}>
          {t("driveShowHidden")}
        </DropdownMenuCheckboxItem>
      </DropdownMenuContent>
    </DropdownMenuRoot>
  );
  const hasRootFiles = root.data?.some((entry) => !entry.is_dir && (showHidden || !isHiddenPath(entry.name)));
  const errorNotice = showError && (
    <p role="alert" className={styles.notice}>
      {error || localizeAPIError(current.error ?? root.error ?? accountError, t)}{" "}
      <Button
        size="sm"
        onClick={() => {
          setError("");
          if (accountError) retryAccount();
          void refreshDirectories();
        }}
      >
        {t("driveRetry")}
      </Button>
    </p>
  );
  const searchResults = searching && (
    <DriveSearchResults
      key={JSON.stringify([query, showHidden])}
      showHidden={showHidden}
      options={sortMenu}
      drive={drive}
      query={query}
      t={t}
      onOpen={({ path, is_dir }) => {
        if (is_dir) {
          openDir(path);
          return;
        }
        const separator = path.lastIndexOf("/");
        if (separator < 0) {
          previewTrigger.current = null;
          setPreview({ dir: currentDir, path, file: root.data?.find((f) => f.path === path) });
          return;
        }
        const parent = path.slice(0, separator);
        openDir(parent);
        revealPath.current = path;
        previewTrigger.current = null;
        setPreview({ dir: parent, path });
        setChecked({ dir: parent, entries: [{ name: path.slice(separator + 1), is_dir }] });
      }}
    />
  );
  function renderBrowser() {
    if (!currentDir) {
      if (searchResults) return searchResults;
      const onlyHidden = root.data?.some((entry) => entry.is_dir);
      return (
        <div className={styles.firstProject}>
          {errorNotice ||
            (root.isPending ? (
              <p role="status">{t("driveRefreshing")}</p>
            ) : (
              <>
                <FolderPlus size={60} strokeWidth={1.25} aria-hidden="true" />
                {onlyHidden ? (
                  <>
                    <h2>{t("driveOnlyHidden")}</h2>
                    <Button size="sm" variant="linkColor" onClick={() => setShowHidden(true)}>
                      {t("driveShowHidden")}
                    </Button>
                  </>
                ) : (
                  <>
                    <h2>{t("driveFirstProject")}</h2>
                    <p>{t("driveFirstProjectHint")}</p>
                  </>
                )}
                <Button size="sm" variant="primary" onClick={() => showCreate("project")}>
                  <Plus size={16} aria-hidden="true" />
                  {t("driveNewProject")}
                </Button>
              </>
            ))}
        </div>
      );
    }
    return (
      <div className={styles.layout}>
        <aside className={styles.projects} aria-label={t("driveAllProjects")}>
          <div className={styles.projectTools}>
            <button
              className={styles.newProject}
              disabled={busy || !root.isSuccess}
              onClick={() => showCreate("project")}
            >
              <Plus size={16} />
              {t("driveNewProject")}
            </button>
            {floatingChatProps && (
              <IconButton
                size="sm"
                variant="secondaryGray"
                label={t("floatingChatOpen")}
                title={t("floatingChatOpen")}
                icon={<MessageCircle size={16} />}
                onClick={() => floatingChatProps.onOpenChange(!floatingChatProps.open)}
              />
            )}
          </div>
          <span className={styles.projectCount}>{t("driveProjectCount", { count: projects.length })}</span>
          <nav className={styles.projectList} aria-label={t("driveAllProjects")}>
            {projects.map((p) => (
              <div key={p.name} className={styles.projectRow} data-hidden-item={isHiddenPath(p.name)}>
                <button
                  disabled={busy}
                  aria-current={parts[0] === p.name ? "page" : undefined}
                  onClick={() => openDir(p.name)}
                >
                  <Folder size={16} />
                  <span title={p.name}>{p.name}</span>
                </button>
                <DropdownMenuRoot>
                  <DropdownMenuTrigger asChild>
                    <IconButton
                      size="sm"
                      variant="tertiaryGray"
                      className={styles.projectActions}
                      label={t("driveProjectActions", { name: p.name })}
                      title={t("driveProjectActions", { name: p.name })}
                      icon={<MoreHorizontal size={16} />}
                      disabled={busy}
                    />
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" sticky="always" collisionPadding={8}>
                    <DropdownMenuItem disabled={!drive.can_open_locally} onSelect={() => void openLocally(p.name)}>
                      <FolderOpen size={16} aria-hidden="true" />
                      {t("driveOpenLocally")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => transfers.download("", [p])}>
                      <Download size={16} aria-hidden="true" />
                      {t("driveDownloadProject")}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem danger onSelect={() => setDeletion({ directory: "", entries: [p] })}>
                      <Trash2 size={16} aria-hidden="true" />
                      {t("driveDeleteProject")}
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenuRoot>
              </div>
            ))}
          </nav>
        </aside>
        {searchResults}
        <div className={styles.files} hidden={searching}>
          <div className={styles.actions}>
            <DriveBreadcrumb parts={parts} includeRoot={false} onNavigate={openDir} t={t} />
            <div className={styles.tools}>
              {!searching && sortMenu}
              <Button size="sm" disabled={busy || !current.isSuccess} onClick={() => showCreate("folder")}>
                <FolderPlus size={16} />
                {t("driveNewFolder")}
              </Button>
              <DropdownMenuRoot>
                <DropdownMenuTrigger asChild>
                  <Button size="sm" variant="primary" disabled={busy || !current.isSuccess}>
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
                  <DropdownMenuItem onSelect={() => void uploadFolder()}>
                    <FolderPlus size={16} aria-hidden="true" />
                    {t("driveUploadFolder")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenuRoot>
              <input
                key={"file:" + currentDir}
                hidden
                multiple
                type="file"
                ref={fileInput}
                onChange={uploadSelection}
              />
              <input
                key={"folder:" + currentDir}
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
              <Button
                size="sm"
                variant="tertiaryGray"
                disabled={busy}
                onClick={() => transfers.download(currentDir, selectedEntries)}
              >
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
          {pending && (
            <p role="status" className={styles.notice}>
              {pending}
            </p>
          )}
          <div
            ref={scroll}
            className={styles.scroll}
            onScroll={(event) => {
              const el = event.currentTarget;
              atBottom.current =
                el.scrollHeight > el.clientHeight && el.scrollHeight - el.scrollTop - el.clientHeight <= 1;
            }}
          >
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
                    data-hidden-item={isHiddenPath(f.path) || isHiddenPath(currentDir)}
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
                      {f.modified === null ? (
                        "—"
                      ) : (
                        <time dateTime={f.modified_at}>{modifiedTime.format(f.modified)}</time>
                      )}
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
                              <DropdownMenuItem onSelect={() => transfers.download(currentDir, [f])}>
                                <Download size={16} aria-hidden="true" />
                                {t("driveDownload")}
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
                {!showHidden && current.data?.length ? (
                  <>
                    {t("driveOnlyHidden")}{" "}
                    <Button size="sm" variant="linkColor" onClick={() => setShowHidden(true)}>
                      {t("driveShowHidden")}
                    </Button>
                  </>
                ) : (
                  t(current.isPending ? "driveRefreshing" : "driveEmptyDirectory")
                )}
              </p>
            )}
          </div>
          {errorNotice}
        </div>
      </div>
    );
  }

  return (
    <section className={styles.page}>
      <header className={styles.header}>
        <div className={styles.driveHeading}>
          <h1>{t("driveCloudDrive")}</h1>
          <span className={styles.capacity} role="status">
            <HardDrive size={16} strokeWidth={1.75} aria-hidden="true" />
            <span title={capacityLabel}>{capacityLabel}</span>
          </span>
          {drive.mount_status && (
            <div className={styles.mountControls}>
              <span
                className={styles.mountState}
                data-state={mounting ? "pending" : mountFailed ? "error" : drive.mount_status}
                role="status"
                title={drive.mount_status === "mounted" ? drive.mount_point : undefined}
              >
                <Cloud size={15} aria-hidden="true" />
                {t(
                  mounting
                    ? "driveMountChecking"
                    : mountFailed
                      ? "driveMountFailed"
                      : drive.mount_status === "mounted"
                        ? "driveMountReady"
                        : drive.mount_status === "not_mounted"
                          ? "driveMountNotMounted"
                          : "driveMountUnavailable",
                )}
              </span>
              {drive.mount_status !== "mounted" && (
                <Button
                  size="sm"
                  variant="secondaryGray"
                  loading={mounting}
                  disabled={mounting}
                  onClick={() => void mountDrive()}
                >
                  {t(mountError ? "driveRetryMount" : "driveMountAction")}
                </Button>
              )}
            </div>
          )}
        </div>
        <div ref={transfers.setAnchor} className={styles.transferAnchor} />
        {(currentDir || hasRootFiles || searching) && (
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
        )}
      </header>
      {showMountError && (
        <div className={styles.mountFailure} role="alert">
          {mountError}
        </div>
      )}
      {renderBrowser()}
      {searching && errorNotice}
      {preview && preview.dir === currentDir && (
        <DriveFilePreviewDrawer
          driveID={driveID}
          path={preview.path}
          file={preview.file ?? current.data?.find((entry) => entry.path === preview.path)}
          loading={!preview.file && current.isPending}
          trigger={previewTrigger}
          fallbackFocus={searchInput}
          onClose={() => setPreview(null)}
          onDownload={(name) =>
            transfers.download(preview.path.includes("/") ? currentDir : "", [{ name, is_dir: false }])
          }
          panelHost={transfers.setPreview}
          t={t}
        />
      )}
      {deletion && (
        <DeleteDriveEntriesDialog
          driveID={driveID}
          entries={deletion.entries}
          entryTypes={
            deletion.directory === ""
              ? new Map(projects.map((p) => [p.name, true]))
              : deletion.directory === currentDir
                ? entryTypes
                : null
          }
          t={t}
          onDeleted={(deleted) => {
            const removed = new Set(deleted);
            if (!deletion.directory) {
              for (const name of deleted) updateProject(name, "deleted");
              if (removed.has(parts[0])) {
                setSearch("");
                setChecked({ dir: "", entries: [] });
              }
            } else {
              setChecked((previous) =>
                previous.dir === deletion.directory
                  ? { ...previous, entries: previous.entries.filter((entry) => !removed.has(entry.name)) }
                  : previous,
              );
            }
            void refreshAfterWrite();
          }}
          onClose={() => setDeletion(null)}
        />
      )}
      {dialog && (!dialog.parent || dialog.parent === currentDir) && (
        <CreateDriveDirectoryDialog
          kind={dialog.kind}
          parent={dialog.parent}
          driveID={driveID}
          t={t}
          onClose={() => setDialog(null)}
          onCreated={(path) => {
            setDialog(null);
            if (dialog.kind === "project") {
              updateProject(path, "created");
              if (showHidden || !isHiddenPath(path)) openDir(path);
            }
            void refreshAfterWrite();
          }}
        />
      )}
    </section>
  );
}
