import { randomUUID } from "node:crypto";
import fs from "node:fs/promises";
import path from "node:path";

type SourceRequest =
  | { action: "remember"; path: string; size: number; modified: number }
  | { action: "read"; id: string; offset: number }
  | { action: "forget"; id: string };

const partSize = 8 * 1024 * 1024;

// The preload supplies paths only for files selected by the user. A restored
// transfer can read one range of the same file using its opaque receipt.
export async function driveUploadSource(profile: string, request: SourceRequest) {
  const dir = path.join(profile, "drive-upload-sources");
  if (request.action === "remember") {
    if (!path.isAbsolute(request.path)) throw new Error("Missing upload source.");
    const stat = await fs.lstat(request.path);
    if (!stat.isFile() || stat.size !== request.size || Math.trunc(stat.mtimeMs) !== request.modified) {
      throw new Error("Upload source changed.");
    }
    const id = randomUUID();
    await fs.mkdir(dir, { recursive: true, mode: 0o700 });
    const info = { path: request.path, size: stat.size, mtime: stat.mtimeMs, dev: stat.dev, ino: stat.ino };
    await fs.writeFile(path.join(dir, id), JSON.stringify(info), { mode: 0o600, flag: "wx" });
    return id;
  }
  if (typeof request.id !== "string" || !/^[a-f0-9-]{36}$/.test(request.id)) {
    throw new Error("Invalid upload source.");
  }
  const receipt = path.join(dir, request.id);
  if (request.action === "forget") {
    await fs.rm(receipt, { force: true });
    return;
  }
  if (request.action !== "read" || !Number.isSafeInteger(request.offset) || request.offset < 0) {
    throw new Error("Invalid upload offset.");
  }
  const info = JSON.parse(await fs.readFile(receipt, "utf8"));
  const file = await fs.open(info.path, "r");
  try {
    const stat = await file.stat();
    if (!stat.isFile() || info.dev !== stat.dev || info.ino !== stat.ino ||
        info.size !== stat.size || info.mtime !== stat.mtimeMs || request.offset > stat.size) {
      throw new Error("Upload source changed.");
    }
    const bytes = new Uint8Array(Math.min(partSize, stat.size - request.offset));
    const { bytesRead } = await file.read(bytes, 0, bytes.length, request.offset);
    if (bytesRead !== bytes.length) throw new Error("Incomplete upload source.");
    return bytes.buffer;
  } finally {
    await file.close();
  }
}
