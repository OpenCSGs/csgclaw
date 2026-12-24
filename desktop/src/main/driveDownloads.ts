import { createHash, randomUUID } from "node:crypto";
import fs from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import type { DownloadItem, WebContents } from "electron";
import type { DesktopDriveDownload, DesktopDrivePart } from "../shared/desktopBridge.types";

export function driveDownloadDirectory(directory: string) {
  // A separate macOS profile can redirect Cocoa's default Downloads folder
  // into its temporary home. Preserve any explicitly configured location.
  const profile = process.env.CFFIXED_USER_HOME;
  if (process.platform === "darwin" && profile && path.resolve(profile, "Downloads") === path.resolve(directory)) {
    return path.join(os.userInfo().homedir, "Downloads");
  }
  return directory;
}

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
async function publishDownload(source: string, filename: string, signal: AbortSignal, directory = path.dirname(source)) {
  const { name, ext } = path.parse(filename);
  for (let index = 0; ; index++) {
    signal.throwIfAborted();
    const target = path.join(directory, index ? `${name} (${index})${ext}` : filename);
    try {
      await fs.link(source, target).catch((error: NodeJS.ErrnoException) => {
        if (error.code !== "ENOTSUP" && error.code !== "EPERM" && error.code !== "EXDEV") throw error;
        return fs.copyFile(source, target, fs.constants.COPYFILE_EXCL);
      });
      if (signal.aborted) {
        await fs.unlink(target);
        signal.throwIfAborted();
      }
      return target;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
    }
  }
}

const chunkSize = 8 * 1024 * 1024;

function validFilename(filename: string) {
  return typeof filename === "string" && filename && filename !== "." && filename !== ".." &&
    !(/[/\\:\x00-\x1f]/.test(filename));
}

async function verifyPartial(file: fs.FileHandle, size: number, hashes: string[], lengths?: number[]) {
  const stat = await file.stat();
  if (!stat.isFile() || stat.size !== size) return false;
  if (lengths !== undefined && (!Array.isArray(lengths) || lengths.length !== hashes.length)) return false;
  const buffer = Buffer.alloc(Math.min(size, chunkSize));
  let offset = 0;
  for (let i = 0; i < hashes.length; i++) {
    const length = lengths ? lengths[i] : Math.min(chunkSize, size - offset);
    if (length === undefined || !Number.isSafeInteger(length) || length <= 0 || length > buffer.length || length > size - offset) return false;
    const { bytesRead } = await file.read(buffer, 0, length, offset);
    if (bytesRead !== length || createHash("sha256").update(buffer.subarray(0, length)).digest("hex") !== hashes[i]) return false;
    offset += length;
  }
  return offset === size;
}

export class DriveDownloads {
  private readonly pending = new Map<string, AbortController>();
  private readonly saved = new Map<string, { target: string; owner: number }>();

  constructor(private readonly showItemInFolder: (target: string) => void) {}

  // Serialize writes and cancellation even when the renderer aborts
  // immediately after dispatching an IPC request.
  private readonly writes = new Map<string, Promise<unknown>>();

  async part(contents: WebContents, profile: string, directory: string, request: DesktopDrivePart) {
    const { id } = request;
    if (typeof id !== "string" || !/^[a-f0-9]{32}$/.test(id)) throw new Error("Invalid Drive transfer.");
    const pending = (this.writes.get(id) ?? Promise.resolve()).catch(() => {}).then(async () => {
      const dir = path.join(profile, "drive-downloads");
      const partial = path.join(dir, id + ".part");
      if (request.action === "discard") {
        await fs.rm(partial, { force: true });
        return;
      }
      await fs.mkdir(dir, { recursive: true, mode: 0o700 });
      const { O_CREAT, O_RDWR, O_NOFOLLOW } = fs.constants;
      const file = await fs.open(partial, O_CREAT | O_RDWR | O_NOFOLLOW, 0o600);
      try {
        const stat = await file.stat();
        if (!stat.isFile() || stat.nlink !== 1) throw new Error("Invalid Drive partial file.");
        if (request.action === "write") {
          const { offset, bytes } = request;
          if (!Number.isSafeInteger(offset) || offset < 0 ||
              !(bytes instanceof ArrayBuffer) || !bytes.byteLength || bytes.byteLength > chunkSize) {
            throw new Error("Invalid Drive download range.");
          }
          if (stat.size < offset) return "invalid" as const;
          if (stat.size > offset) await file.truncate(offset);
          const data = Buffer.from(bytes);
          const { bytesWritten } = await file.write(data, 0, data.length, offset);
          if (bytesWritten !== data.length) throw new Error("Incomplete Drive download write.");
          await file.sync();
          return;
        }
        if (request.action !== "publish" || !validFilename(request.filename) ||
            !Number.isSafeInteger(request.size) || request.size < 0 || !Array.isArray(request.hashes)) {
          throw new Error("Invalid Drive download.");
        }
        if (!await verifyPartial(file, request.size, request.hashes, request.lengths)) return "invalid" as const;
      } finally {
        await file.close();
      }
      const target = await publishDownload(partial, request.filename, new AbortController().signal, directory);
      await fs.rm(partial, { force: true }).catch(() => {});
      const receipt = randomUUID();
      this.saved.set(receipt, { target, owner: contents.id });
      return { id: receipt, filename: path.basename(target) };
    });
    this.writes.set(id, pending);
    try {
      return await pending;
    } finally {
      if (this.writes.get(id) === pending) this.writes.delete(id);
    }
  }

  async handle(contents: WebContents, origin: string, directory: string, request: DesktopDriveDownload) {
    if (request?.action === "reveal" || request?.action === "forget") {
      const item = this.saved.get(request.id);
      if (!item || item.owner !== contents.id) throw new Error("Unknown Drive download.");
      if (request.action === "forget") {
        this.saved.delete(request.id);
        return;
      }
      const stat = await fs.lstat(item.target).catch(() => undefined);
      if (!stat?.isFile() || !this.saved.has(request.id)) throw new Error("Drive download unavailable.");
      this.showItemInFolder(item.target);
      return;
    }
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
    if (!validFilename(filename)) {
      throw new Error("Invalid Drive filename.");
    }
    const controller = new AbortController();
    this.pending.set(url, controller);
    const partial = path.join(directory, `.csgclaw-${randomUUID()}.download`);
    try {
      await saveBlob(contents, url, partial, controller.signal);
      const target = await publishDownload(partial, filename, controller.signal);
      const id = randomUUID();
      this.saved.set(id, { target, owner: contents.id });
      return { id, filename: path.basename(target) };
    } finally {
      this.pending.delete(url);
      await fs.rm(partial, { force: true }).catch(() => {});
    }
  }

  dispose() {
    for (const controller of this.pending.values()) controller.abort();
    this.pending.clear();
    this.saved.clear();
  }
}
