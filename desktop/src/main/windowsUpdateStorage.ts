import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import nodeFs from "node:fs/promises";
import path from "node:path";
import { promisify } from "node:util";
import type { DesktopUpdateStorage } from "../shared/desktopBridge.types";
import {
  compareDesktopReleaseVersions,
  normalizeDesktopReleaseVersion,
} from "../shared/releaseVersion";
import { WINDOWS_UPDATE_HELPER_RESOURCE_NAME } from "../shared/windowsUpdateCoordinator";
import { squirrelVersion } from "./squirrelInstall";

// Electron virtualizes app.asar as a directory. Use physical files both
// for byte counts and when deleting an installed application's archive.
const fs: typeof nodeFs = process.versions.electron
  ? require("original-fs").promises
  : nodeFs;

// A same-volume rename preserves the deletion target across partial rm and
// crashes, even if the executable and app.asar are already gone. Keep it out
// of the app-* namespace so Squirrel cannot relaunch the retired version.
const pendingRemoval = /^\.csgclaw-removing-[a-f0-9]{32}-(.+)$/;

type InstalledVersion = {
  version: string;
  directory: string;
  pending: boolean;
};

// Squirrel flattens beta.10 to beta10 in directory and package names.
function semanticVersion(version: string): string {
  return version.replace(/-beta(\d+)$/, "-beta.$1");
}

async function entries(directory: string) {
  const stat = await fs
    .lstat(directory)
    .catch((error: NodeJS.ErrnoException) => {
      if (error.code !== "ENOENT") throw error;
    });
  if (!stat?.isDirectory()) return [];
  return fs.readdir(directory, { withFileTypes: true });
}

async function directorySize(directory: string): Promise<number> {
  let bytes = 0;
  for (const entry of await entries(directory)) {
    const file = path.join(directory, entry.name);
    if (entry.isDirectory()) bytes += await directorySize(file);
    if (entry.isFile()) bytes += (await fs.lstat(file)).size;
  }
  return bytes;
}

async function assertUnused(directories: string[]) {
  // Check the whole tree before recursive removal. A locked executable alone
  // would only stop rm after it had already removed some of its resources.
  await promisify(execFile)(
    path.join(process.resourcesPath, WINDOWS_UPDATE_HELPER_RESOURCE_NAME),
    ["--check-unused", ...directories],
    { windowsHide: true, timeout: 60_000 },
  );
}

export class WindowsUpdateStorage {
  private readonly marker: string;
  readonly current: string;

  constructor(
    private readonly root: string,
    private readonly userData: string,
    private readonly version: string,
    private readonly checkUnused = assertUnused,
  ) {
    this.marker = path.join(userData, "desktop-update-cleanup.json");
    this.current = version.replace(/-.+$/, (suffix) =>
      suffix.replaceAll(".", ""),
    );
  }

  async inspect(): Promise<DesktopUpdateStorage> {
    const { versions, cache, reservedBytes } = await this.inventory(false);
    return {
      currentBytes: await directorySize(
        path.join(this.root, "app-" + this.current),
      ),
      versions: await Promise.all(
        versions.map(async ({ version, directory }) => ({
          version: semanticVersion(version),
          bytes: await directorySize(directory),
        })),
      ),
      cacheBytes: cache.reduce((sum, file) => sum + file.bytes, 0),
      reservedBytes,
    };
  }

  async clean(scope: "versions" | "cache" | { keepVersion: string | null }) {
    const { versions, cache } = await this.inventory(true);
    const failures: unknown[] = [];
    // One running sidecar or locked package must not block unrelated items.
    if (scope !== "cache") {
      for (const { directory, version, pending } of versions) {
        if (typeof scope === "object" && version === scope.keepVersion)
          continue;
        try {
          await this.checkUnused([directory]);
          let target = directory;
          if (!pending) {
            const id = randomBytes(16).toString("hex");
            target = path.join(this.root, `.csgclaw-removing-${id}-${version}`);
            await fs.rename(directory, target);
          }
          await fs.rm(target, { recursive: true });
        } catch (error) {
          failures.push(error);
        }
      }
    }
    if (scope !== "versions") {
      for (const file of cache) {
        if (scope !== "cache" && !file.obsolete) continue;
        try {
          await fs.unlink(file.path);
        } catch (error) {
          failures.push(error);
        }
      }
    }
    if (failures.length) throw failures[0];
  }

  async cancelCleanup() {
    await fs.rm(this.marker, { force: true });
  }

  async schedule(target: string, keepPrevious: boolean) {
    await fs.writeFile(
      this.marker,
      JSON.stringify({
        root: this.root,
        previous: this.current,
        target: target.replace(/^v/, ""),
        keepPrevious,
      }),
    );
  }

  async afterStartup() {
    const data = await fs
      .readFile(this.marker, "utf8")
      .catch((error: NodeJS.ErrnoException) => {
        if (error.code !== "ENOENT") throw error;
      });
    if (!data) return;
    const request = JSON.parse(data);
    if (
      request?.root === this.root &&
      request.target === this.version &&
      typeof request.keepPrevious === "boolean" &&
      typeof request.previous === "string" &&
      squirrelVersion("app-" + request.previous) &&
      compareDesktopReleaseVersions(
        semanticVersion(request.previous),
        this.version,
      ) < 0
    ) {
      // The recorded source can differ from the newest directory on disk.
      // Leave the request in place on failure so the next ready launch retries.
      await this.clean({
        keepVersion: request.keepPrevious ? request.previous : null,
      });
    }
    await this.cancelCleanup();
  }

  private async inventory(forCleanup: boolean) {
    const packages = path.join(this.root, "packages");
    const packageFiles = await entries(packages);
    const versions: InstalledVersion[] = [];
    const cache: { path: string; bytes: number; obsolete: boolean }[] = [];
    let reservedBytes = 0;
    const older = (version: string) =>
      compareDesktopReleaseVersions(semanticVersion(version), this.version) < 0;
    // RELEASES is the updater's local index. Never remove indexed packages,
    // current or staged full packages, or files from an unrecognized layout.
    if (
      !packageFiles.some((file) => file.isFile() && file.name === "RELEASES")
    ) {
      throw new Error("Missing Squirrel release index");
    }
    const index = (await fs.readFile(path.join(packages, "RELEASES"), "utf8"))
      .trim()
      .toLowerCase();
    const currentPackage =
      "csgclaw_desktop-" + this.current.toLowerCase() + "-full.nupkg";
    // After a background download Squirrel may already have advanced RELEASES
    // to the staged version. Still show the running app's size in the dialog.
    if (
      forCleanup &&
      (!index.includes(currentPackage) ||
        !packageFiles.some(
          (file) => file.isFile() && file.name.toLowerCase() === currentPackage,
        ))
    ) {
      throw new Error("Squirrel release changed during update");
    }
    for (const entry of await entries(this.root)) {
      const pending = pendingRemoval.exec(entry.name);
      const version = squirrelVersion(
        pending ? "app-" + pending[1] : entry.name,
      );
      if (
        !entry.isDirectory() ||
        !version ||
        version === this.current ||
        !older(version)
      )
        continue;
      const directory = path.join(this.root, entry.name);
      if (pending) {
        versions.push({ version, directory, pending: true });
        continue;
      }
      const files = await entries(directory);
      if (
        files.some((file) => file.isFile() && file.name === "CSGClaw.exe") &&
        files.some((file) => file.isDirectory() && file.name === "resources") &&
        (await entries(path.join(directory, "resources"))).some(
          (file) => file.name === "app.asar" && file.isFile(),
        )
      ) {
        versions.push({ version, directory, pending: false });
      }
    }
    for (const file of packageFiles) {
      if (!file.isFile()) continue;
      const match = /^csgclaw_desktop-(.+)-(full|delta)\.nupkg$/i.exec(
        file.name,
      );
      const version = match && squirrelVersion("app-" + match[1]);
      if (!version) continue;
      const filename = path.join(packages, file.name);
      const bytes = (await fs.lstat(filename)).size;
      if (older(version) && !index.includes(file.name.toLowerCase())) {
        cache.push({ path: filename, bytes, obsolete: true });
      } else reservedBytes += bytes;
    }
    const installers = path.join(this.userData, "desktop-updates");
    for (const file of await entries(installers)) {
      if (!file.isFile()) continue;
      const version =
        /^CSGClaw-(?:release|beta)-v?(.+)-(?:x64|arm64)\.exe$/i.exec(
          file.name,
        )?.[1];
      if (!version || normalizeDesktopReleaseVersion(version) !== version)
        continue;
      const filename = path.join(installers, file.name);
      // Explicit cache cleanup may discard a completed installer for reuse.
      // Automatic cleanup only expires installers older than the running app.
      cache.push({
        path: filename,
        bytes: (await fs.lstat(filename)).size,
        obsolete: older(version),
      });
    }
    return { versions, cache, reservedBytes };
  }
}
