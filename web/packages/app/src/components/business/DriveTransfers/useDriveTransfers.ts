import { createContext, useEffectEvent, useEffect, useContext, useLayoutEffect, useRef, useState } from "react";
import { apiErrorCode } from "@/api/client";
import {
  downloadDriveEntries,
  ensureDriveDirectory,
  uploadDriveFile,
  type DriveSelectionEntry,
  type UploadConflictAction,
} from "@/api/driveFiles";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";

import {
  createDownload,
  disposeDownload,
  downloadProgress,
  pauseDownload,
  persistDownload,
  receiveDownload,
  restoreDownloads,
  retryDownloadCleanup,
  type DownloadCheckpoint,
} from "./downloadRecovery";
import { relativeFile, type UploadItem } from "./folderSelection";

const maxConcurrentUploads = 10;

export function uploadConflict(error: unknown) {
  const code = apiErrorCode(error);
  if (code === "drive_file_exists") return "file";
  if (code === "drive_upload_folder_exists") return "folder";
}

type Upload = {
  direction: "upload";
  files: UploadItem[];
  failures: { file: UploadItem; error: unknown }[];
  skipped: number;
  actions?: Map<UploadItem, UploadConflictAction>;
  uploaded: number;
  bytes: number;
  total: number;
};
type Download = { direction: "download"; checkpoint?: DownloadCheckpoint };
type Task = DriveSelectionEntry & { directory: string } & (Upload | Download);
type Source = { driveID: string; refreshAfterWrite: () => void };
type QueuedTask = Task & Source;
type Direction = Task["direction"];

export type DriveTransfer = DriveSelectionEntry & {
  id: number;
  direction: Direction;
  directory: string;
  status: "queued" | "running" | "paused" | "offline" | "completed" | "canceled" | "skipped" | "failed";
  loaded: number;
  total?: number;
  downloadId?: string;
  resumable?: boolean;
  saving?: boolean;
  preparing?: boolean;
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
    let paused = false;
    const retryTogether: UploadItem[] = [];

    async function worker() {
      while (!signal.aborted && !paused && next < task.files.length) {
        if (next === 0) report({ status: "running" });
        const file = task.files[next++];
        const action = task.actions?.get(file);
        task.actions?.delete(file);
        const relative = file.webkitRelativePath || file.name;
        const path = task.directory ? task.directory + "/" + relative : relative;
        let sent = 0;
        try {
          const savedName =
            "directory" in file
              ? await ensureDriveDirectory(task.driveID, path, signal)
              : await send(
                  task.driveID,
                  path,
                  file,
                  signal,
                  (loaded) => {
                    if (signal.aborted) return;
                    inFlight += loaded - sent;
                    sent = loaded;
                    report({ loaded: task.bytes + inFlight });
                  },
                  action,
                );
          if (signal.aborted) return;
          if (savedName && !task.is_dir) report({ name: savedName });
          task.bytes += file.size;
          task.uploaded++;
        } catch (error) {
          // Keep each name conflict for a separate choice. Other failures can retry together.
          if (!paused || uploadConflict(error)) task.failures.push({ file, error });
          else retryTogether.push(file);
          if (!uploadConflict(error)) paused = true;
        }
        inFlight -= sent;
        if (!signal.aborted) report({ loaded: task.bytes + inFlight, finished: task.uploaded });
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
      return await driveDownload({ action: "save", url, filename });
    } catch {
      throw { code: "drive_download_save_failed" };
    } finally {
      signal.removeEventListener("abort", cancel);
      URL.revokeObjectURL(url);
    }
  }
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function forgetDownloads(saved: Set<string>, ids: Iterable<string> = saved) {
  for (const id of ids) {
    saved.delete(id);
    void getDesktopBridge()
      ?.driveDownload?.({ action: "forget", id })
      .catch(() => {});
  }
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
  const view = useRef<DriveView | null>(null);
  const nextID = useRef(0);
  const activeAccount = useRef<{ key: string; signal: AbortSignal } | null>(null);
  const tasks = useRef(new Map<number, { task: QueuedTask; controller?: AbortController }>());
  const saved = useRef(new Set<string>());
  const queues = useRef({ upload: createUploadQueue(send), download: Promise.resolve() });

  const recoverDownloads = useEffectEvent((ids: number[]) => ids.forEach(resume));
  useLayoutEffect(() => {
    // The picker can outlive this session, including a sign-out and return to the same account.
    const selection = new AbortController();
    activeAccount.current = { key: accountKey, signal: selection.signal };
    const pending = tasks.current;
    const downloads = saved.current;
    const cleanup = () => retryDownloadCleanup(accountKey);
    cleanup();
    window.addEventListener("online", cleanup, { signal: selection.signal });
    const interrupted: number[] = [];
    const restored = restoreDownloads(accountKey).map((checkpoint): DriveTransfer => {
      const id = ++nextID.current;
      const { directory, name, is_dir, driveID } = checkpoint;
      pending.set(id, {
        task: { direction: "download", directory, name, is_dir, driveID, checkpoint, refreshAfterWrite: () => {} },
      });
      if (!checkpoint.paused) interrupted.push(id);
      return {
        id,
        directory,
        name,
        is_dir,
        direction: "download",
        status: "paused",
        resumable: true,
        ...downloadProgress(checkpoint),
      };
    });
    if (restored.length) {
      setRows(restored);
      setPanel({ direction: "download", open: false });
      recoverDownloads(interrupted);
    }
    return () => {
      activeAccount.current = null;
      selection.abort();
      for (const { controller } of pending.values()) controller?.abort();
      pending.clear();
      forgetDownloads(downloads);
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

  function schedule(id: number, task: QueuedTask, attempt = 0) {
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
          let result;
          if (task.checkpoint) {
            const state = task.checkpoint;
            result = await receiveDownload(state, signal, () => {
              if (!signal.aborted) update(id, downloadProgress(state));
            });
          } else {
            const { blob, filename } = await downloadDriveEntries(
              driveID,
              directory,
              [{ name, is_dir: task.is_dir }],
              signal,
              progress,
            );
            if (signal.aborted) return;
            update(id, { loaded: blob.size, total: blob.size });
            result = await saveDownload(blob, filename, signal);
          }
          if (result) {
            if (signal.aborted) return forgetDownloads(saved.current, [result.id]);
            saved.current.add(result.id);
            update(id, { name: result.filename, downloadId: result.id });
          }
          if (signal.aborted) return;
        }
        tasks.current.delete(id);
        update(id, {
          saving: false,
          status: task.direction === "upload" && task.skipped ? "skipped" : "completed",
        });
      } catch (error) {
        const code = apiErrorCode(error);
        if (signal.aborted) {
          // A pause may have started a final write. Report a failed save only
          // while this same paused task still owns the row.
          const item = tasks.current.get(id);
          if (
            signal.reason !== pauseDownload ||
            item?.task !== task ||
            item.controller ||
            (code !== "drive_download_save_failed" && code !== "drive_download_partial_invalid")
          )
            return;
        }
        const stale =
          direction === "download" && (code === "drive_download_type_changed" || code === "drive_file_missing");
        if (task.direction === "download" && task.checkpoint) {
          const checkpoint = task.checkpoint;
          const status = typeof error === "object" && error && "status" in error ? error.status : undefined;
          const transient =
            error instanceof TypeError ||
            [0, 408, 429, 500, 502, 503, 504].includes(Number(status)) ||
            code === "drive_download_expired";
          if (transient && (attempt < 4 || !navigator.onLine)) {
            update(id, { status: "offline", ...downloadProgress(checkpoint) });
            const reconnect = () => {
              clearTimeout(timer);
              window.removeEventListener("online", reconnect);
              if (signal.aborted) return;
              if (!navigator.onLine) {
                window.addEventListener("online", reconnect, { signal });
                return;
              }
              update(id, { status: "queued" });
              schedule(id, task, attempt + 1);
            };
            const timer = setTimeout(reconnect, Math.min(30000, 1500 * 2 ** attempt));
            window.addEventListener("online", reconnect, { signal });
            signal.addEventListener("abort", () => clearTimeout(timer), { once: true });
            return;
          }
          if (stale) disposeDownload(checkpoint);
          else {
            checkpoint.paused = true;
            persistDownload(checkpoint);
          }
        }
        if (stale) {
          tasks.current.delete(id);
          view.current?.onStaleEntry(directory, name);
        } else {
          tasks.current.set(id, { task });
        }
        const file = task.direction === "upload" ? task.failures[0]?.file : undefined;
        update(id, {
          status: "failed",
          ...(task.direction === "download" && task.checkpoint ? downloadProgress(task.checkpoint) : {}),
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
        (controller || direction === "upload" || (task.direction === "download" && task.checkpoint?.paused))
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
        if (task.direction === "download") task.checkpoint = createDownload(accountKey, { ...task, ...source });
        schedule(id, { ...task, ...source });
        return {
          id,
          batch: batchID,
          resumable: task.direction === "download" && !!task.checkpoint,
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
        ? task.files.map((file) => {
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
  function pause(id: number) {
    const item = tasks.current.get(id);
    if (!item?.controller || item.task.direction !== "download" || !item.task.checkpoint || item.task.checkpoint.saving)
      return;
    const state = item.task.checkpoint;
    item.controller.abort(pauseDownload);
    tasks.current.set(id, { task: item.task });
    state.paused = true;
    persistDownload(state);
    update(id, { status: "paused", ...downloadProgress(state) });
  }

  function resume(id: number) {
    const item = tasks.current.get(id);
    if (!item || item.controller || item.task.direction !== "download" || !item.task.checkpoint) return;
    const state = item.task.checkpoint;
    state.paused = false;
    persistDownload(state);
    update(id, { status: "queued", failure: undefined, ...downloadProgress(state) });
    schedule(id, item.task);
  }

  function retry(id: number, action?: UploadConflictAction | "skip", all = false) {
    const item = tasks.current.get(id);
    if (!item || item.controller) return;
    const { task } = item;
    if (task.direction === "download" && task.checkpoint) {
      const code = apiErrorCode(rows.find((row) => row.id === id)?.failure?.error);
      if (code === "drive_download_changed" || code === "drive_download_partial_invalid") {
        disposeDownload(task.checkpoint);
        task.checkpoint = createDownload(accountKey, task);
      }
      if (task.checkpoint) return resume(id);
    }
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
          task.total -= f.file.size;
          task.skipped++;
        }
      } else {
        task.files.unshift(...chosen.map((f) => f.file));
        if (action) task.actions = new Map(chosen.map((f) => [f.file, action]));
      }
    }
    update(id, {
      status: "queued",
      failure: undefined,
      conflicts: undefined,
      skipped: task.direction === "upload" ? task.skipped : 0,
      loaded: task.direction === "upload" ? task.bytes : 0,
      total: task.direction === "upload" ? task.total : undefined,
      finished: task.direction === "upload" ? task.uploaded : undefined,
    });
    schedule(id, task);
  }

  function cancel(row: DriveTransfer) {
    const item = tasks.current.get(row.id);
    if (item?.task.direction === "download" && item.task.checkpoint?.saving) return;
    item?.controller?.abort();
    if (item?.task.direction === "download" && item.task.checkpoint) disposeDownload(item.task.checkpoint);
    tasks.current.delete(row.id);
    if (["running", "queued", "paused", "offline"].includes(row.status)) {
      update(row.id, { status: "canceled" });
      if (row.direction === "upload" && row.status === "running") item?.task.refreshAfterWrite();
    } else {
      if (row.downloadId) forgetDownloads(saved.current, [row.downloadId]);
      setRows((previous) => previous.filter((item) => item.id !== row.id));
    }
  }

  function close() {
    setPanel((previous) => ({ ...previous, open: false }));
  }
  function clearFinished() {
    if (panel.direction === "download") forgetDownloads(saved.current);
    setRows((old) =>
      old.filter(
        (row) => row.direction !== panel.direction || !["completed", "skipped", "canceled"].includes(row.status),
      ),
    );
  }
  function clearDownloads() {
    if (panel.direction !== "download" || rows.some((row) => row.direction === "download" && row.saving)) return;
    setPanel({ direction: "upload", open: false });
    for (const [id, { task, controller }] of tasks.current) {
      if (task.direction !== "download") continue;
      controller?.abort();
      if (task.checkpoint) disposeDownload(task.checkpoint);
      tasks.current.delete(id);
    }
    queues.current.download = Promise.resolve();
    forgetDownloads(saved.current);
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
    pause,
    resume,
    cancel,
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
    activeView.current = view;
    return () => {
      activeView.current = null;
    };
  }, [activeView, view]);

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
