import { randomBytes } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import {
  squirrelInstallRoot,
  type Installation,
} from "./squirrelInstall";
import type { DesktopLogDetails } from "./desktopLogger";
import {
  WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
  windowsRootLauncherMarkerVersion,
} from "../shared/windowsRootLauncher";

export type RootLauncherRepairResult =
  | "repaired"
  | "current"
  | "skipped"
  | "failed";

export type RootLauncherOptions = Installation & {
  resourcesPath: string;
  argv?: readonly string[];
  onLog?: (event: string, details?: DesktopLogDetails) => void;
  onError?: (event: string, error: unknown) => void;
  attempts?: number;
  retryDelayMs?: number;
  sleep?: (delayMs: number) => void;
  rename?: (from: string, to: string) => void;
  remove?: (filePath: string) => void;
  suffix?: () => string;
};

const defaultAttempts = 3;
const defaultRetryDelayMs = 100;
const squirrelLifecycleFlags = new Set([
  "--squirrel-install",
  "--squirrel-updated",
  "--squirrel-uninstall",
  "--squirrel-obsolete",
  "--squirrel-firstrun",
]);
const launcherArtifactPattern =
  /^\.csgclaw-launcher-(\d+)-[0-9a-f]+\.(?:old|tmp)$/i;

function defaultSleep(delayMs: number) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, delayMs);
}

function defaultSuffix() {
  return `${process.pid}-${randomBytes(6).toString("hex")}`;
}

function isLiveProcess(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return (error as NodeJS.ErrnoException).code === "EPERM";
  }
}

function belongsToAnotherRunningInstance(fileName: string): boolean {
  const match = launcherArtifactPattern.exec(fileName);
  if (!match) return false;
  const pid = Number.parseInt(match[1]!, 10);
  if (!Number.isSafeInteger(pid) || pid <= 0 || pid === process.pid) {
    return false;
  }
  return isLiveProcess(pid);
}

function readOptionalFile(filePath: string): Buffer | undefined {
  try {
    return fs.readFileSync(filePath);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return undefined;
    throw error;
  }
}

function needsRepair(
  existing: Buffer | undefined,
  bundled: Buffer,
  bundledVersion: number,
): boolean {
  if (!existing) return true;
  const version = windowsRootLauncherMarkerVersion(existing);
  if (version === undefined || version < bundledVersion) return true;
  if (version > bundledVersion) return false;
  // Same marker version is not proof of a complete launcher: an earlier
  // raw Go stub or a damaged copy can carry the marker without the packaged
  // resources and signature. Restore the exact stamped bundle in that case.
  return !existing.equals(bundled);
}

export function ensureWindowsRootLauncher(
  options: RootLauncherOptions,
): RootLauncherRepairResult {
  const argv = options.argv ?? process.argv;
  // Squirrel lifecycle events are handled while Update.exe owns the install
  // tree; do not rewrite the root executable during install, update or uninstall.
  if (
    argv.some((argument) =>
      squirrelLifecycleFlags.has(argument.toLowerCase()),
    )
  ) {
    return "skipped";
  }
  const installRoot = squirrelInstallRoot(options);
  if (!installRoot) return "skipped";

  const remove =
    options.remove ?? ((filePath: string) => fs.rmSync(filePath, { force: true }));
  const cleanup = (filePath: string | undefined) => {
    if (!filePath) return;
    try {
      remove(filePath);
    } catch (error) {
      options.onError?.("windows-root-launcher-cleanup-failed", error);
    }
  };
  const target = path.join(installRoot, "CSGClaw.exe");
  const targetExists = fs.existsSync(target);
  // A previous repair can leave `.old`/`.tmp` siblings when the old stub is
  // still mapped. Sweep stale siblings, but keep backups while the target is
  // missing and leave artifacts owned by another live instance alone.
  try {
    for (const entry of fs.readdirSync(installRoot, { withFileTypes: true })) {
      if (
        entry.isFile() &&
        entry.name.startsWith(".csgclaw-launcher-") &&
        (entry.name.endsWith(".old") || entry.name.endsWith(".tmp"))
      ) {
        if (entry.name.endsWith(".old") && !targetExists) continue;
        if (belongsToAnotherRunningInstance(entry.name)) continue;
        cleanup(path.join(installRoot, entry.name));
      }
    }
  } catch (error) {
    options.onError?.("windows-root-launcher-cleanup-failed", error);
  }

  let bundled: Buffer;
  try {
    bundled = fs.readFileSync(
      path.join(options.resourcesPath, WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME),
    );
  } catch (error) {
    options.onError?.("windows-root-launcher-resource-missing", error);
    return "failed";
  }
  const bundledVersion = windowsRootLauncherMarkerVersion(bundled);
  if (bundledVersion === undefined) {
    options.onError?.(
      "windows-root-launcher-resource-invalid",
      new Error("Bundled Windows root launcher is missing its version marker"),
    );
    return "failed";
  }

  let existing: Buffer | undefined;
  try {
    existing = readOptionalFile(target);
  } catch (error) {
    options.onError?.("windows-root-launcher-read-failed", error);
    return "failed";
  }
  if (!needsRepair(existing, bundled, bundledVersion)) {
    options.onLog?.("windows-root-launcher-current", {
      version: windowsRootLauncherMarkerVersion(existing!),
    });
    return "current";
  }

  const attempts = Math.max(1, options.attempts ?? defaultAttempts);
  const sleep = options.sleep ?? defaultSleep;
  const rename =
    options.rename ?? ((from: string, to: string) => fs.renameSync(from, to));
  const suffix = options.suffix ?? defaultSuffix;
  let lastError: unknown;
  let pendingBackup: string | undefined;

  for (let attempt = 1; attempt <= attempts; attempt += 1) {
    let temporary: string | undefined;
    let backup: string | undefined;
    try {
      const id = suffix();
      temporary = path.join(
        installRoot,
        `.csgclaw-launcher-${id}.tmp`,
      );
      backup = path.join(
        installRoot,
        `.csgclaw-launcher-${id}.old`,
      );
      fs.writeFileSync(temporary, bundled, { flag: "wx" });
      const hasTarget = fs.existsSync(target);
      if (hasTarget) {
        rename(target, backup);
      }
      try {
        rename(temporary, target);
        temporary = undefined;
      } catch (error) {
        if (hasTarget && !fs.existsSync(target)) {
          try {
            rename(backup, target);
            backup = undefined;
          } catch (restoreError) {
            options.onError?.(
              "windows-root-launcher-restore-failed",
              restoreError,
            );
            pendingBackup = backup;
            backup = undefined;
          }
        }
        throw error;
      }
      if (backup) cleanup(backup);
      if (pendingBackup) {
        cleanup(pendingBackup);
        pendingBackup = undefined;
      }
      options.onLog?.("windows-root-launcher-repaired", { attempt });
      return "repaired";
    } catch (error) {
      lastError = error;
      cleanup(temporary);
      if (backup && fs.existsSync(target)) cleanup(backup);
      if (attempt < attempts) sleep(options.retryDelayMs ?? defaultRetryDelayMs);
    }
  }

  if (pendingBackup && !fs.existsSync(target)) {
    try {
      rename(pendingBackup, target);
      pendingBackup = undefined;
    } catch (error) {
      options.onError?.("windows-root-launcher-restore-failed", error);
    }
  }
  if (pendingBackup && fs.existsSync(target)) {
    cleanup(pendingBackup);
    pendingBackup = undefined;
  }
  options.onError?.("windows-root-launcher-repair-failed", lastError);
  return "failed";
}
