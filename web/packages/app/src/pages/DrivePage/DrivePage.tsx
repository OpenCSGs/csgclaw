import { apiErrorCode } from "@/api/client";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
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
  Plus,
  RefreshCw,
  Search,
  Upload,
} from "lucide-react";
import {
  Checkbox,
  Button,
  DialogBody,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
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
  Field,
  TextInput,
} from "@/components/ui";
import { useWorkspaceControllerContext, useWorkspaceDialogs } from "@/hooks/workspace";
import { usePersonalDrive, usePersonalDriveDirectory, personalDriveFilesKey } from "@/hooks/workspace/usePersonalDrive";
import type { PersonalDrive } from "@/api/driveWorkspace";
import {
  createDriveDirectory,
  openDriveEntry,
  readDriveContent,
  uploadDriveFile,
  type DriveFile,
} from "@/api/driveFiles";
import { DriveBreadcrumb, DriveDialogContent } from "@/components/business/CloudDrive";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { documentPreviewKind, syntaxLanguageForFile } from "@/components/business/DocumentPreviewPanel";
import type { TranslateFn } from "@/models/conversations";
import { formatFileSize } from "@/shared/lib/fileSize";
import { isAuthenticated } from "@/models/auth";
import { localizeAPIError } from "@/shared/i18n";
import styles from "./DrivePage.module.css";

const join = (dir: string, name: string) => (dir ? dir + "/" + name : name);
function fileTypeLabel(entry: DriveFile, t: TranslateFn) {
  if (entry.isDir) return t("driveFolder");
  const language = syntaxLanguageForFile(entry.name, entry.mimeType);
  if (language === "csv") return t("driveTypeSpreadsheet");
  if (language === "markdown" || language === "log") return t("driveTypeDocument");
  if (language) return t("driveTypeCode");
  const kind = documentPreviewKind({ name: entry.name, mediaType: entry.mimeType });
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
      key={personal.data.id}
      drive={personal.data}
      dir={!params.has("drive") || params.get("drive") === personal.data.id ? params.get("dir") || "" : ""}
      navigate={navigate}
    />
  );
}

type UploadBatch = { files: File[]; directory: string; next: number; uploaded: number };

function DriveBrowser({
  drive,
  dir,
  navigate,
}: {
  drive: PersonalDrive;
  dir: string;
  navigate: (dir: string) => void;
}) {
  const { sidebarProps } = useWorkspaceControllerContext();
  const { t, locale } = sidebarProps!;
  const resource = drive.id;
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
  const queries = useQueryClient();
  const key = personalDriveFilesKey(drive);
  const root = usePersonalDriveDirectory(drive, "");
  const folder = usePersonalDriveDirectory(drive, dir, !!dir);
  const [search, setSearch] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "modTime", desc: true });
  const [dialog, setDialog] = useState<"project" | "folder" | null>(null);
  const [newName, setNewName] = useState("");
  const [pending, setPending] = useState("");
  const [error, setError] = useState("");
  const [checked, setChecked] = useState<{ dir: string; names: string[] }>({ dir: "", names: [] });
  const [interrupted, setInterrupted] = useState<{ batch: UploadBatch; message: string; conflict: boolean } | null>(
    null,
  );
  const activeUpload = useRef<AbortController | null>(null);
  useEffect(() => () => activeUpload.current?.abort(), []);
  const fileInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const query = search.trim().toLocaleLowerCase();
  const currentDir = query ? "" : dir;
  const current = currentDir ? folder : root;
  const projects = (root.data ?? []).filter((f) => f.isDir && f.name.toLocaleLowerCase().includes(query));
  const entries = useMemo(() => {
    const rows = (current.data ?? []).filter((f) => !query || (f.isDir && f.name.toLocaleLowerCase().includes(query)));
    return rows.sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      const by =
        sort.key === "size"
          ? a.size - b.size
          : sort.key === "modTime"
            ? Date.parse(a.modTime) - Date.parse(b.modTime)
            : a.name.localeCompare(b.name, locale, { numeric: true });
      return (sort.desc ? -by : by) || a.name.localeCompare(b.name, locale);
    });
  }, [current.data, query, sort, locale]);
  const names = checked.dir === currentDir ? checked.names.filter((n) => entries.some((e) => e.name === n)) : [];
  const busy = !!pending;
  const parts = currentDir ? currentDir.split("/") : [];
  function openDir(path: string) {
    setSearch("");
    setError("");
    setChecked({ dir: path, names: [] });
    navigate(path);
  }
  function showCreate(kind: "project" | "folder") {
    setDialog(kind);
    setNewName("");
    setError("");
  }
  function changeSort(key: SortKey) {
    setSort((old) => ({ key, desc: old.key === key ? !old.desc : key !== "name" }));
  }
  async function refresh() {
    await queries.invalidateQueries({ queryKey: key });
  }
  async function create(event: FormEvent) {
    event.preventDefault();
    const name = newName.trim();
    if (!name || busy) return;
    if (name === "." || name === ".." || /[\\/]/.test(name)) {
      setError(t("errors.drive_file_invalid_path"));
      return;
    }
    const path = join(dialog === "project" ? "" : currentDir, name);
    setPending(t("driveWriting"));
    setError("");
    try {
      await createDriveDirectory(resource, path);
      setDialog(null);
      if (dialog === "project") openDir(path);
      await refresh();
    } catch (err) {
      setError(localizeAPIError(err, t));
    } finally {
      setPending("");
    }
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
          resource,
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
        await refresh();
        setPending("");
      }
      activeUpload.current = null;
    }
  }
  async function download(selected = names) {
    if (!selected.length || busy) return;
    setPending(t("drivePreparingDownload"));
    setError("");
    try {
      const single = selected.length === 1 && entries.some((e) => e.name === selected[0] && !e.isDir);
      const blob = await readDriveContent(
        resource,
        single ? join(currentDir, selected[0]) : currentDir,
        single ? undefined : selected,
      );
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = single ? selected[0] : "drive.zip";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 60000);
    } catch (err) {
      setError(localizeAPIError(err, t));
    } finally {
      setPending("");
    }
  }
  async function openLocally(path: string) {
    if (busy) return;
    setPending(t("driveOpeningLocally"));
    setError("");
    try {
      await openDriveEntry(resource, path);
    } catch (err) {
      setError(localizeAPIError(err, t));
    } finally {
      setPending("");
    }
  }
  return (
    <section className={styles.page}>
      <header className={styles.header}>
        <h1>{t("driveCloudDrive")}</h1>
        <Button size="sm" disabled={busy || root.isFetching || current.isFetching} onClick={() => void refresh()}>
          <RefreshCw size={15} aria-hidden="true" />
          {t("driveSync")}
        </Button>
        <label className={styles.search}>
          <Search size={15} />
          <input
            aria-label={t("driveSearchProjects")}
            placeholder={t("driveSearchProjects")}
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setChecked({ dir: "", names: [] });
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
        <div className={styles.files}>
          <div className={styles.actions}>
            <DriveBreadcrumb parts={parts} onNavigate={openDir} t={t} />
            <div className={styles.tools}>
              {names.length > 0 && (
                <Button size="sm" disabled={busy} onClick={() => void download()}>
                  <Download size={15} />
                  {t("driveDownloadSelected", { count: names.length })}
                </Button>
              )}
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
              <input
                hidden
                multiple
                type="file"
                ref={fileInput}
                onChange={(e) => {
                  void upload({ files: Array.from(e.target.files ?? []), directory: currentDir, next: 0, uploaded: 0 });
                  e.target.value = "";
                }}
              />
              <input
                hidden
                multiple
                type="file"
                ref={(node) => {
                  folderInput.current = node;
                  node?.setAttribute("webkitdirectory", "");
                }}
                onChange={(e) => {
                  void upload({ files: Array.from(e.target.files ?? []), directory: currentDir, next: 0, uploaded: 0 });
                  e.target.value = "";
                }}
              />
            </div>
          </div>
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
                  void refresh();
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
                      checked={names.length > 0 && (names.length === entries.length || "indeterminate")}
                      onCheckedChange={(checked) =>
                        setChecked({ dir: currentDir, names: checked === true ? entries.map((f) => f.name) : [] })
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
                    data-selected={names.includes(f.name)}
                    onContextMenu={(event) => {
                      if (!busy) {
                        event.preventDefault();
                        setMenuEntry(join(currentDir, f.name));
                      }
                    }}
                  >
                    <td>
                      <Checkbox
                        aria-label={t("driveSelectEntry", { name: f.name })}
                        checked={names.includes(f.name)}
                        onCheckedChange={(checked) =>
                          setChecked({
                            dir: currentDir,
                            names: checked === true ? [...names, f.name] : names.filter((n) => n !== f.name),
                          })
                        }
                      />
                    </td>
                    <td>
                      {f.isDir ? (
                        <button
                          type="button"
                          className={styles.fileName}
                          title={f.name}
                          onClick={() => openDir(join(currentDir, f.name))}
                        >
                          <FolderOpen size={16} />
                          <span className={styles.nameText}>{f.name}</span>
                        </button>
                      ) : (
                        <span className={styles.fileName} title={f.name}>
                          <span className={styles.fileIcon}>
                            <FileTypeIcon name={f.name} mediaType={f.mimeType} />
                          </span>
                          <span className={styles.nameText}>{f.name}</span>
                        </span>
                      )}
                    </td>
                    <td>{fileTypeLabel(f, t)}</td>
                    <td>{f.isDir ? "—" : formatFileSize(f.size)}</td>
                    <td>
                      <time dateTime={f.modTime}>
                        {Number.isFinite(Date.parse(f.modTime)) ? modifiedTime.format(new Date(f.modTime)) : "—"}
                      </time>
                    </td>
                    <td>
                      <div className={styles.rowActions} data-open={menuEntry === join(currentDir, f.name)}>
                        {!f.isDir && (
                          <button
                            type="button"
                            disabled={busy}
                            aria-label={t("driveDownloadNamed", { name: f.name })}
                            title={t("driveDownloadEntry")}
                            onClick={() => void download([f.name])}
                          >
                            <Download size={15} />
                          </button>
                        )}
                        <DropdownMenuRoot
                          open={menuEntry === join(currentDir, f.name)}
                          onOpenChange={(open) => setMenuEntry(open ? join(currentDir, f.name) : "")}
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
                          <DropdownMenuContent align="end">
                            <DropdownMenuItem onSelect={() => void download([f.name])}>
                              <Download size={16} />
                              {t("driveDownloadEntry")}
                            </DropdownMenuItem>
                            {drive.can_open_locally && (
                              <DropdownMenuSub>
                                <DropdownMenuSubTrigger>
                                  <FolderOpen size={16} />
                                  {t("driveOpenLocally")}
                                  <ChevronRight size={14} />
                                </DropdownMenuSubTrigger>
                                <DropdownMenuSubContent collisionPadding={8}>
                                  <DropdownMenuItem onSelect={() => void openLocally(join(currentDir, f.name))}>
                                    {t(f.isDir ? "driveOpenDirectory" : "driveRevealFile")}
                                  </DropdownMenuItem>
                                </DropdownMenuSubContent>
                              </DropdownMenuSub>
                            )}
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
                {t(current.isPending ? "driveRefreshing" : query ? "driveNoProjects" : "driveEmptyDirectory")}
              </p>
            )}
          </div>
        </div>
      </div>
      <DialogRoot
        open={!!dialog}
        onOpenChange={(v) => {
          if (!v && !busy) {
            setDialog(null);
            setError("");
          }
        }}
      >
        <DriveDialogContent>
          <form onSubmit={create}>
            <DialogHeader>
              <DialogTitle>{t(dialog === "project" ? "driveNewProject" : "driveNewFolder")}</DialogTitle>
            </DialogHeader>
            <DialogBody>
              <Field
                as="div"
                className={styles.createField}
                label={t(dialog === "project" ? "driveProjectName" : "driveFolderName")}
                hint={t("driveCreateLocation", {
                  path: [t("driveAllProjects"), ...(dialog === "project" ? [] : parts)].join(" / "),
                })}
                error={error}
              >
                <TextInput autoFocus required value={newName} onChange={(e) => setNewName(e.target.value)} />
              </Field>
            </DialogBody>
            <DialogFooter>
              <Button
                type="button"
                size="sm"
                disabled={busy}
                onClick={() => {
                  setDialog(null);
                  setError("");
                }}
              >
                {t("cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy || !newName.trim()}>
                {t("create")}
              </Button>
            </DialogFooter>
          </form>
        </DriveDialogContent>
      </DialogRoot>
    </section>
  );
}
