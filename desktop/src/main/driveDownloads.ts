import { randomUUID } from "node:crypto";
import fs from "node:fs/promises";
import path from "node:path";
import type { DownloadItem, WebContents } from "electron";
import type { DesktopDriveDownload } from "../shared/desktopBridge.types";

// Use Chromium's download manager for the renderer's blob, without a modal
// Save As sheet for each file or a second copy of its bytes over IPC.
function saveBlob(contents: WebContents, url: string, target: string, signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    const session = contents.session;
    const timeout = setTimeout(() => {
      cleanup();
      reject(new Error("Drive download did not start."));
    }, 15_000);
    function cleanup() {
      clearTimeout(timeout);
      session.removeListener("will-download", onDownload);
    }
    function onDownload(event: Electron.Event, item: DownloadItem, sender: WebContents) {
      if (sender !== contents || item.getURL() !== url) return;
      cleanup();
      if (signal.aborted) {
        event.preventDefault();
        reject(signal.reason);
        return;
      }
      try {
        item.setSavePath(target);
      } catch (error) {
        event.preventDefault();
        reject(error);
        return;
      }
      const cancel = () => item.cancel();
      signal.addEventListener("abort", cancel, { once: true });
      item.once("done", (_event, state) => {
        signal.removeEventListener("abort", cancel);
        if (state === "completed") resolve();
        else reject(new Error("Drive download " + state));
      });
    }
    session.on("will-download", onDownload);
    try {
      contents.downloadURL(url);
    } catch (error) {
      cleanup();
      reject(error);
    }
  });
}

// Publish the finished file exclusively, including when another process
// creates a file with the same name while the download is in progress.
async function publishDownload(source: string, filename: string, signal: AbortSignal) {
  const { name, ext } = path.parse(filename);
  for (let index = 0; ; index++) {
    signal.throwIfAborted();
    const target = path.join(path.dirname(source), index ? `${name} (${index})${ext}` : filename);
    try {
      await fs.link(source, target).catch((error: NodeJS.ErrnoException) => {
        if (error.code !== "ENOTSUP" && error.code !== "EPERM") throw error;
        return fs.copyFile(source, target, fs.constants.COPYFILE_EXCL);
      });
      if (signal.aborted) {
        await fs.unlink(target);
        signal.throwIfAborted();
      }
      return;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
    }
  }
}

export class DriveDownloads {
  private readonly pending = new Map<string, AbortController>();

  async handle(contents: WebContents, origin: string, directory: string, request: DesktopDriveDownload) {
    const url = request?.url;
    const prefix = `blob:${origin}/`;
    if (typeof url !== "string" || !url.startsWith(prefix) ||
        !/^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/.test(url.slice(prefix.length))) {
      throw new Error("Invalid Drive download URL.");
    }
    if (request.action === "cancel") {
      this.pending.get(url)?.abort();
      return;
    }
    if (request.action !== "save" || this.pending.has(url)) {
      throw new Error("Invalid Drive download request.");
    }
    const { filename } = request;
    if (typeof filename !== "string" || !filename || filename === "." || filename === ".." ||
        /[/\\:\x00-\x1f]/.test(filename)) {
      throw new Error("Invalid Drive filename.");
    }
    const controller = new AbortController();
    this.pending.set(url, controller);
    const partial = path.join(directory, `.csgclaw-${randomUUID()}.download`);
    try {
      await saveBlob(contents, url, partial, controller.signal);
      await publishDownload(partial, filename, controller.signal);
    } finally {
      this.pending.delete(url);
      await fs.rm(partial, { force: true }).catch(() => {});
    }
  }

  dispose() {
    for (const controller of this.pending.values()) controller.abort();
    this.pending.clear();
  }
}
