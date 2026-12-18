import { createContext, useContext, useLayoutEffect, useRef, useState } from "react";
import { apiErrorCode } from "@/api/client";
import { downloadDriveEntries, uploadDriveFile, type DriveSelectionEntry } from "@/api/driveFiles";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";

type Upload = {
  direction: "upload";
  files: File[];
  next: number;
  uploaded: number;
  bytes: number;
  total: number;
};
type Download = { direction: "download" };
type Task = DriveSelectionEntry & { directory: string } & (Upload | Download);
type Source = { driveID: string; refreshAfterWrite: () => void };
type QueuedTask = Task & Source;
type Direction = Task["direction"];

export type DriveTransfer = DriveSelectionEntry & {
  id: number;
  direction: Direction;
  directory: string;
  status: "queued" | "running" | "completed" | "canceled" | "skipped" | "failed";
  loaded: number;
  total?: number;
  fileCount?: number;
  finished?: number;
  failure?: { error: unknown; path?: string; uploaded?: number; retryable: boolean };
};

export function uploadTasks(directory: string, files: File[]) {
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
        next: 0,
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
  openDir: (directory: string) => void;
  onStaleEntry: (directory: string, name: string) => void;
};

export function useDriveTransferQueue(accountKey: string) {
  const [rows, setRows] = useState<DriveTransfer[]>([]);
  const [panel, setPanel] = useState<{ direction: Direction; collapsed: boolean } | null>(null);
  const [preview, setPreview] = useState<HTMLDivElement | null>(null);
  const view = useRef<DriveView | null>(null);
  const nextID = useRef(0);
  const tasks = useRef(new Map<number, { task: QueuedTask; controller?: AbortController }>());
  const queues = useRef({ upload: Promise.resolve(), download: Promise.resolve() });

  useLayoutEffect(() => {
    const pending = tasks.current;
    return () => {
      for (const { controller } of pending.values()) controller?.abort();
      pending.clear();
      queues.current = { upload: Promise.resolve(), download: Promise.resolve() };
      setRows([]);
      setPanel(null);
    };
  }, [accountKey]);

  function update(id: number, changes: Partial<DriveTransfer>) {
    setRows((previous) => previous.map((row) => (row.id === id ? { ...row, ...changes } : row)));
  }

  function schedule(id: number, task: QueuedTask) {
    const controller = new AbortController();
    const { signal } = controller;
    const { direction, directory, name, driveID } = task;
    const path = (relative: string) => (directory ? directory + "/" + relative : relative);
    tasks.current.set(id, { task, controller });
    // Keep one request per direction active. Queued items can be canceled before they start.
    queues.current[direction] = queues.current[direction].then(async () => {
      if (signal.aborted) return;
      update(id, { status: "running" });
      try {
        if (task.direction === "upload") {
          for (; task.next < task.files.length; task.next++) {
            const file = task.files[task.next];
            await uploadDriveFile(driveID, path(file.webkitRelativePath || file.name), file, signal, (loaded) => {
              if (!signal.aborted) update(id, { loaded: task.bytes + loaded });
            });
            if (signal.aborted) return;
            task.bytes += file.size;
            task.uploaded++;
            update(id, { loaded: task.bytes, finished: task.uploaded });
          }
        } else {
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
          status: task.direction === "upload" && task.uploaded < task.files.length ? "skipped" : "completed",
        });
      } catch (error) {
        if (signal.aborted) return;
        const code = apiErrorCode(error);
        const stale =
          direction === "download" && (code === "drive_download_type_changed" || code === "drive_file_missing");
        if (stale) {
          tasks.current.delete(id);
          view.current?.onStaleEntry(directory, name);
        } else {
          tasks.current.set(id, { task });
        }
        const file = task.direction === "upload" ? task.files[task.next] : undefined;
        update(id, {
          status: "failed",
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
    });
  }

  function start(source: Source, batch: Task[]) {
    if (!batch.length) return;
    const { direction, directory } = batch[0];
    setPanel({ direction, collapsed: false });
    const pending = new Set(
      rows
        .filter(
          (row) =>
            row.direction === direction &&
            row.directory === directory &&
            (row.status === "queued" || row.status === "running"),
        )
        .map((row) => row.name),
    );
    const newRows = batch
      .filter((task) => !pending.has(task.name))
      .map((task): DriveTransfer => {
        const id = ++nextID.current;
        schedule(id, { ...task, ...source });
        return {
          id,
          direction: task.direction,
          directory: task.directory,
          name: task.name,
          is_dir: task.is_dir,
          status: "queued",
          loaded: 0,
          ...(task.direction === "upload" && { total: task.total, fileCount: task.files.length, finished: 0 }),
        };
      });
    setRows((previous) => [...newRows, ...previous]);
  }

  function retry(id: number, skip = false) {
    const item = tasks.current.get(id);
    if (!item || item.controller) return;
    const { task } = item;
    if (task.direction === "upload" && skip) {
      task.total -= task.files[task.next].size;
      task.next++;
    }
    update(id, {
      status: "queued",
      failure: undefined,
      loaded: task.direction === "upload" ? task.bytes : 0,
      total: task.direction === "upload" ? task.total : undefined,
      finished: task.direction === "upload" ? task.uploaded : undefined,
    });
    schedule(id, task);
  }

  function cancel(row: DriveTransfer) {
    const item = tasks.current.get(row.id);
    item?.controller?.abort();
    tasks.current.delete(row.id);
    if (row.status === "running" || row.status === "queued") {
      update(row.id, { status: "canceled" });
      if (row.direction === "upload" && row.status === "running") item?.task.refreshAfterWrite();
    } else {
      setRows((previous) => previous.filter((item) => item.id !== row.id));
    }
  }

  function close() {
    setPanel(null);
    if (panel?.direction === "download") {
      for (const [id, { task, controller }] of tasks.current) {
        if (task.direction !== "download") continue;
        controller?.abort();
        tasks.current.delete(id);
      }
      queues.current.download = Promise.resolve();
      setRows((previous) => previous.filter((row) => row.direction !== "download"));
      return;
    }
    setRows((previous) =>
      previous.filter((row) => row.status === "running" || row.status === "queued" || row.status === "failed"),
    );
  }

  return {
    view,
    preview,
    setPreview,
    start,
    rows,
    panel,
    setPanel,
    close,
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
    upload: (directory: string, files: File[]) => start(source, uploadTasks(directory, files)),
    download: (directory: string, entries: DriveSelectionEntry[]) =>
      start(
        source,
        entries.map(({ name, is_dir }) => ({ direction: "download", name, is_dir, directory })),
      ),
  };
}
