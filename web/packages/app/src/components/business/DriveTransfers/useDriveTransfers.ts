import { createContext, useEffectEvent, useEffect, useContext, useLayoutEffect, useRef, useState } from "react";
import { apiErrorCode } from "@/api/client";
import {
  downloadDriveEntries,
  ensureDriveDirectory,
  uploadDriveFile,
  type DriveSelectionEntry,
  type UploadConflictAction,
} from "@/api/driveFiles";
import { uploadPartSize } from "@/api/driveUploads";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";

import { relativeFile, type UploadItem } from "./folderSelection";
import {
  confirmedBytes,
  discardUpload,
  finishEntry,
  needsSelection,
  persistUpload,
  rememberUpload,
  resetParts,
  retryReleases,
  restoredUploads,
  selectSources,
  sourceFile,
  uploadParts,
  type Upload,
  type UploadEntry,
} from "./uploadRecovery";

const maxConcurrentUploads = 10;

export function uploadConflict(error: unknown) {
  const code = apiErrorCode(error);
  if (code === "drive_file_exists") return "file";
  if (code === "drive_upload_folder_exists") return "folder";
}

type Download = { direction: "download" };
type Task = DriveSelectionEntry & { directory: string } & (Upload | Download);
type Source = { driveID: string; refreshAfterWrite: () => void };
type QueuedTask = Task & Source;
type Direction = Task["direction"];

export type DriveTransfer = DriveSelectionEntry & {
  id: number;
  direction: Direction;
  directory: string;
  status: "queued" | "paused" | "offline" | "running" | "completed" | "canceled" | "skipped" | "failed";
  loaded: number;
  saving?: boolean;
  needsSource?: boolean;
  sourceChanged?: boolean;
  total?: number;
  batch?: number;
  skipped?: number;
  conflicts?: string[];
  fileCount?: number;
  includesFolders?: boolean;
  finished?: number;
  failure?: { error: unknown; path?: string; uploaded?: number; retryable: boolean };
};

export function uploadTasks(directory: string, files: UploadItem[]) {
  const tasks: Task[] = [];
  const folders = new Map<string, Upload>();
  for (const file of files) {
    const folder = file.webkitRelativePath?.split("/")[0];
    let task = folder ? folders.get(folder) : undefined;
    if (!task) {
      const upload: Task = {
        direction: "upload",
        directory,
        name: folder || file.name,
        is_dir: !!folder,
        files: [],
        pending: new Map(),
        failures: [],
        skipped: 0,
        uploaded: 0,
        bytes: 0,
        total: 0,
      };
      tasks.push(upload);
      if (folder) folders.set(folder, upload);
      task = upload;
    }
    task.files.push(file);
    task.total += file.size;
  }
  return tasks;
}

function isOfflineError(error: unknown) {
  const status = error && typeof error === "object" && "status" in error ? error.status : undefined;
  return (
    error instanceof TypeError ||
    status === 0 ||
    status === 408 ||
    status === 429 ||
    (typeof status === "number" && status >= 500)
  );
}

function prepareResume(task: Upload) {
  task.failures = task.failures.filter(({ error }) => uploadConflict(error));
  const conflicts = new Set(task.failures.map(({ file }) => file));
  task.files = Array.from(task.pending.keys()).filter((file) => !conflicts.has(file));
}

function createUploadQueue(send: typeof uploadDriveFile) {
  let available = maxConcurrentUploads;
  const waiting: (() => void)[] = [];

  async function withSlot(worker: () => Promise<void>) {
    if (available > 0) available--;
    else await new Promise<void>((resolve) => waiting.push(resolve));
    try {
      await worker();
    } finally {
      const next = waiting.shift();
      if (next) next();
      else available++;
    }
  }

  return async (task: QueuedTask & Upload, signal: AbortSignal, report: (changes: Partial<DriveTransfer>) => void) => {
    let next = 0;
    let inFlight = 0;
    let failed = false;
    const retryTogether: UploadEntry[] = [];
    const files = task.files;
    function progress() {
      if (!signal.aborted)
        report({ loaded: confirmedBytes(task) + inFlight, finished: task.uploaded, saving: task.saving });
    }
    async function worker() {
      while (!signal.aborted && !failed && next < files.length) {
        if (next === 0) report({ status: "running" });
        const file = files[next++];
        const state = task.pending.get(file);
        if (!state) continue;
        const relative = file.webkitRelativePath || file.name;
        const path = task.directory ? task.directory + "/" + relative : relative;
        let sent = 0;
        try {
          let savedName: string | void;
          if ("directory" in file) savedName = await ensureDriveDirectory(task.driveID, path, signal);
          else if (file.size >= uploadPartSize)
            savedName = await uploadParts(task, path, file, state, signal, progress);
          else {
            const source = state.selected ?? (file instanceof File ? file : await sourceFile(file, state));
            signal.throwIfAborted();
            savedName = await send(
              task.driveID,
              path,
              source,
              signal,
              (loaded) => {
                if (signal.aborted) return;
                inFlight += loaded - sent;
                sent = loaded;
                progress();
              },
              state.conflict,
            );
          }
          if (signal.aborted) return;
          if (savedName && !task.is_dir) report({ name: savedName });
          task.bytes += file.size;
          task.uploaded++;
          finishEntry(task, file);
          persistUpload(task);
        } catch (error) {
          if (signal.aborted) return;
          if (apiErrorCode(error) === "drive_upload_expired") resetParts(task, state);
          if (!failed || uploadConflict(error)) task.failures.push({ file, error });
          else retryTogether.push(file);
          if (!uploadConflict(error)) failed = true;
        }
        inFlight -= sent;
        progress();
      }
    }

    const count = Math.min(maxConcurrentUploads, task.files.length);
    await Promise.all(Array.from({ length: count }, () => withSlot(worker)));
    if (task.failures.length && !signal.aborted) {
      task.files = retryTogether.concat(task.files.slice(next));
      throw task.failures[0].error;
    }
  };
}

async function saveDownload(blob: Blob, filename: string, signal: AbortSignal) {
  const url = URL.createObjectURL(blob);
  const driveDownload = getDesktopBridge()?.driveDownload;
  if (driveDownload) {
    const cancel = () => void driveDownload({ action: "cancel", url }).catch(() => {});
    signal.addEventListener("abort", cancel, { once: true });
    try {
      await driveDownload({ action: "save", url, filename });
    } catch {
      throw { code: "drive_download_save_failed" };
    } finally {
      signal.removeEventListener("abort", cancel);
      URL.revokeObjectURL(url);
    }
    return;
  }
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

type DriveView = {
  onStaleEntry: (directory: string, name: string) => void;
};

export function useDriveTransferQueue(accountKey: string, send = uploadDriveFile) {
  const [duplicates, setDuplicates] = useState<{ source: Source; tasks: Task[] }[]>([]);
  const [rows, setRows] = useState<DriveTransfer[]>([]);
  const [panel, setPanel] = useState<{ direction: Direction; open: boolean }>({ direction: "upload", open: false });
  const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
  const [preview, setPreview] = useState<HTMLDivElement | null>(null);
  const view = useRef<(DriveView & Source) | null>(null);
  const nextID = useRef(0);
  const activeAccount = useRef<{ key: string; signal: AbortSignal } | null>(null);
  const tasks = useRef(new Map<number, { task: QueuedTask; controller?: AbortController; paused?: boolean }>());
  const queues = useRef({ upload: createUploadQueue(send), download: Promise.resolve() });

  const continueInterrupted = useEffectEvent((ids: number[]) => ids.forEach((id) => resume(id)));

  useLayoutEffect(() => {
    // The picker can outlive this session, including a sign-out and return to the same account.
    const selection = new AbortController();
    activeAccount.current = { key: accountKey, signal: selection.signal };
    const pending = tasks.current;
    const clean = () => retryReleases(accountKey);
    clean();
    window.addEventListener("online", clean, { signal: selection.signal });
    const recover: number[] = [];
    const recovered = restoredUploads(accountKey).map((task): DriveTransfer => {
      const id = ++nextID.current;
      if (!task.paused && !needsSelection(task) && getDesktopBridge()?.readDriveUpload) recover.push(id);
      pending.set(id, {
        task: {
          ...task,
          refreshAfterWrite: () => {
            if (view.current?.driveID === task.driveID) view.current.refreshAfterWrite();
          },
        },
        paused: true,
      });
      return {
        id,
        name: task.name,
        directory: task.directory,
        is_dir: task.is_dir,
        direction: "upload",
        status: "paused",
        needsSource: needsSelection(task),
        loaded: confirmedBytes(task),
        total: task.total,
        skipped: task.skipped,
        finished: task.uploaded,
        fileCount: task.uploaded + task.skipped + task.pending.size,
        includesFolders: task.files.some((file) => "directory" in file),
      };
    });
    if (recovered.length) setRows(recovered);
    if (recover.length) continueInterrupted(recover);
    return () => {
      activeAccount.current = null;
      selection.abort();
      for (const { controller } of pending.values()) controller?.abort();
      pending.clear();
      queues.current = { upload: createUploadQueue(send), download: Promise.resolve() };
      setRows([]);
      setDuplicates([]);
      setPanel({ direction: "upload", open: false });
    };
  }, [accountKey, send]);

  const busy =
    rows.some((r) => r.direction === "upload" && ["running", "queued", "failed"].includes(r.status)) ||
    duplicates.length > 0;
  useEffect(() => {
    if (!busy) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [busy]);
  function update(id: number, changes: Partial<DriveTransfer>) {
    setRows((previous) => previous.map((row) => (row.id === id ? { ...row, ...changes } : row)));
  }

  function schedule(id: number, task: QueuedTask, attempts = 0) {
    const controller = new AbortController();
    const { signal } = controller;
    const { direction, directory, name, driveID } = task;
    tasks.current.set(id, { task, controller });
    const run = async () => {
      if (signal.aborted) return;
      try {
        if (task.direction === "upload") {
          await queues.current.upload(task, signal, (changes) => update(id, changes));
          if (signal.aborted) return;
        } else {
          update(id, { status: "running" });
          const progress = (loaded: number, total?: number) => {
            if (!signal.aborted) update(id, { loaded, total });
          };
          const { blob, filename } = await downloadDriveEntries(
            driveID,
            directory,
            [{ name, is_dir: task.is_dir }],
            signal,
            progress,
          );
          if (signal.aborted) return;
          update(id, { loaded: blob.size, total: blob.size });
          await saveDownload(blob, filename, signal);
          if (signal.aborted) return;
        }
        tasks.current.delete(id);
        update(id, {
          status: task.direction === "upload" && task.skipped ? "skipped" : "completed",
        });
      } catch (error) {
        if (signal.aborted) return;
        const code = apiErrorCode(error);
        if (task.direction === "upload") {
          if (code === "drive_upload_changed") {
            pause(id, true);
            return;
          }
          if (isOfflineError(error) && (attempts < 4 || !navigator.onLine)) {
            update(id, { status: "offline", saving: false, loaded: confirmedBytes(task) });
            const reconnect = () => {
              clearTimeout(timer);
              window.removeEventListener("online", reconnect);
              if (signal.aborted) return;
              if (!navigator.onLine) {
                window.addEventListener("online", reconnect, { signal });
                return;
              }
              update(id, { status: "queued" });
              prepareResume(task);
              schedule(id, task, attempts + 1);
            };
            const timer = setTimeout(reconnect, Math.min(30000, 1500 * 2 ** attempts));
            window.addEventListener("online", reconnect, { signal });
            signal.addEventListener("abort", () => clearTimeout(timer), { once: true });
            return;
          }
        }
        if (task.direction === "upload") {
          task.paused = true;
          persistUpload(task);
        }
        const stale =
          direction === "download" && (code === "drive_download_type_changed" || code === "drive_file_missing");
        if (stale) {
          tasks.current.delete(id);
          view.current?.onStaleEntry(directory, name);
        } else {
          tasks.current.set(id, { task });
        }
        const file = task.direction === "upload" ? task.failures[0]?.file : undefined;
        update(id, {
          status: "failed",
          saving: false,
          conflicts:
            task.direction === "upload"
              ? task.failures
                  .filter((f) => uploadConflict(f.error) === uploadConflict(error) && uploadConflict(error))
                  .map((f) => f.file.webkitRelativePath || f.file.name)
              : undefined,
          failure: {
            error,
            retryable: !stale,
            path: file?.webkitRelativePath || file?.name,
            uploaded: task.direction === "upload" ? task.uploaded : undefined,
          },
        });
      } finally {
        if (direction === "upload" && !signal.aborted) {
          const pending = Array.from(tasks.current.values()).some(
            (item) => item.controller && item.task.direction === "upload",
          );
          if (!pending) task.refreshAfterWrite();
        }
      }
    };
    if (direction === "upload") queueMicrotask(run);
    else queues.current.download = queues.current.download.then(run);
  }

  function start(source: Source, batch: Task[]) {
    if (!batch.length || activeAccount.current?.key !== accountKey) return;
    const { direction, directory } = batch[0];
    setPanel({ direction, open: true });
    // Two selections can arrive before React has rendered the first queue update.
    const pending = new Set<string>();
    for (const { task, controller } of tasks.current.values()) {
      if (
        task.driveID === source.driveID &&
        task.direction === direction &&
        task.directory === directory &&
        (controller || direction === "upload")
      )
        pending.add(task.name);
    }
    const batchID = nextID.current;
    const rejected: Task[] = [];
    const newRows = batch
      .filter((task) => {
        if (pending.has(task.name)) {
          if (direction === "upload") rejected.push(task);
          return false;
        }
        pending.add(task.name);
        return true;
      })
      .map((task): DriveTransfer => {
        const id = ++nextID.current;
        const queued = { ...task, ...source };
        if (queued.direction === "upload") rememberUpload(queued, accountKey);
        schedule(id, queued);
        return {
          id,
          batch: batchID,
          direction: task.direction,
          directory: task.directory,
          name: task.name,
          is_dir: task.is_dir,
          status: "queued",
          loaded: 0,
          ...(task.direction === "upload" && {
            total: task.total,
            fileCount: task.files.length,
            includesFolders: task.files.some((f) => "directory" in f),
            finished: 0,
          }),
        };
      });
    if (rejected.length) setDuplicates((old) => [...old, { source, tasks: rejected }]);
    setRows((previous) => [...newRows, ...previous]);
  }

  function resolveDuplicate(copy: boolean) {
    const group = duplicates[0];
    if (!group) return;
    setDuplicates((old) => old.slice(1));
    if (!copy) return;
    const files = group.tasks.flatMap((task) =>
      task.direction === "upload"
        ? task.files
            .filter((file): file is UploadItem => file instanceof File || "directory" in file)
            .map((file) => {
              const i = file.name.lastIndexOf(".");
              const pos = i > 0 ? i : file.name.length;
              let suffix = 1;
              let root: string;
              do {
                root = task.is_dir
                  ? task.name + " (" + suffix + ")"
                  : file.name.slice(0, pos) + " (" + suffix + ")" + file.name.slice(pos);
                suffix++;
              } while (
                Array.from(tasks.current.values()).some(
                  ({ task: t }) => t.directory === task.directory && t.name === root,
                )
              );
              if (task.is_dir) {
                const webkitRelativePath = root + file.webkitRelativePath.slice(task.name.length);
                return "directory" in file ? { ...file, webkitRelativePath } : relativeFile(file, webkitRelativePath);
              }
              if ("directory" in file) return file;
              return new File([file], root, {
                type: file.type,
                lastModified: file.lastModified,
              });
            })
        : [],
    );
    start(group.source, uploadTasks(group.tasks[0].directory, files));
  }
  function retry(id: number, action?: UploadConflictAction | "skip", all = false) {
    const item = tasks.current.get(id);
    if (!item || item.controller) return;
    const { task } = item;
    if (task.direction === "upload") {
      const first = task.failures[0];
      if (!first) return;
      const kind = uploadConflict(first.error);
      if (Boolean(action) !== Boolean(kind) || (kind === "folder" && action === "overwrite")) return;
      const chosen = all && kind ? task.failures.filter((f) => uploadConflict(f.error) === kind) : [first];
      const selected = new Set(chosen);
      task.failures = task.failures.filter((f) => !selected.has(f));
      if (action === "skip") {
        for (const f of chosen) {
          finishEntry(task, f.file);
          task.total -= f.file.size;
          task.skipped++;
        }
      } else {
        task.files.unshift(...chosen.map((f) => f.file));
        if (action)
          for (const { file } of chosen) {
            const state = task.pending.get(file);
            if (state) {
              resetParts(task, state);
              state.conflict = action;
            }
          }
      }
    }
    if (task.direction === "upload") {
      task.paused = false;
      persistUpload(task);
    }
    update(id, {
      status: "queued",
      failure: undefined,
      conflicts: undefined,
      skipped: task.direction === "upload" ? task.skipped : 0,
      loaded: task.direction === "upload" ? confirmedBytes(task) : 0,
      total: task.direction === "upload" ? task.total : undefined,
      finished: task.direction === "upload" ? task.uploaded : undefined,
    });
    schedule(id, task);
  }

  function pause(id: number, changed = false) {
    const item = tasks.current.get(id);
    if (!item?.controller || item.task.direction !== "upload" || item.task.saving) return;
    const task = item.task;
    item.controller.abort();
    tasks.current.set(id, { task, paused: true });
    task.paused = true;
    persistUpload(task);
    update(id, {
      status: "paused",
      loaded: confirmedBytes(task),
      finished: task.uploaded,
      saving: false,
      needsSource: changed || needsSelection(task),
      sourceChanged: changed,
    });
    if (task.uploaded) task.refreshAfterWrite();
  }
  function resume(id: number, selection?: UploadItem[]) {
    const item = tasks.current.get(id);
    if (!item?.paused || item.task.direction !== "upload") return;
    const task = item.task;
    if (selection && !selectSources(task, selection)) {
      update(id, { needsSource: true, sourceChanged: true });
      return;
    }
    if (needsSelection(task)) return;
    prepareResume(task);
    task.paused = false;
    persistUpload(task);
    update(id, { status: "queued", needsSource: false, sourceChanged: false });
    schedule(id, task);
  }
  function cancel(row: DriveTransfer) {
    const item = tasks.current.get(row.id);
    if (item?.task.direction === "upload" && item.task.saving) return;
    item?.controller?.abort();
    if (item?.task.direction === "upload") discardUpload(item.task);
    tasks.current.delete(row.id);
    if (["running", "queued", "paused", "offline"].includes(row.status)) {
      update(row.id, { status: "canceled" });
      if (row.direction === "upload" && row.status === "running") item?.task.refreshAfterWrite();
    } else {
      setRows((previous) => previous.filter((item) => item.id !== row.id));
    }
  }

  function close() {
    setPanel((previous) => ({ ...previous, open: false }));
  }
  function clearFinished() {
    setRows((old) =>
      old.filter(
        (row) => row.direction !== panel.direction || !["completed", "skipped", "canceled"].includes(row.status),
      ),
    );
  }
  function clearDownloads() {
    if (panel.direction !== "download") return;
    setPanel({ direction: "upload", open: false });
    for (const [id, { task, controller }] of tasks.current) {
      if (task.direction !== "download") continue;
      controller?.abort();
      tasks.current.delete(id);
    }
    queues.current.download = Promise.resolve();
    setRows((previous) => previous.filter((row) => row.direction !== "download"));
  }
  return {
    view,
    selectionSignal: () => activeAccount.current?.signal,
    preview,
    anchor,
    setAnchor,
    setPreview,
    start,
    rows,
    panel,
    setPanel,
    close,
    clearDownloads,
    clearFinished,
    duplicates,
    resolveDuplicate,
    cancel,
    pause,
    resume,
    retry,
  };
}

type TransferQueue = ReturnType<typeof useDriveTransferQueue>;
export const DriveTransfersContext = createContext<TransferQueue | null>(null);

export function useDriveTransfers(source: Source, view: DriveView) {
  const queue = useContext(DriveTransfersContext);
  if (!queue) throw new Error("Drive transfers require a workspace.");
  const { view: activeView, start, setPreview } = queue;
  useLayoutEffect(() => {
    activeView.current = { ...view, ...source };
    return () => {
      activeView.current = null;
    };
  }, [activeView, view, source]);

  return {
    setPreview,
    selectionSignal: queue.selectionSignal,
    setAnchor: queue.setAnchor,
    upload: (directory: string, files: UploadItem[]) => start(source, uploadTasks(directory, files)),
    download: (directory: string, entries: DriveSelectionEntry[]) =>
      start(
        source,
        entries.map(({ name, is_dir }) => ({ direction: "download", name, is_dir, directory })),
      ),
  };
}
