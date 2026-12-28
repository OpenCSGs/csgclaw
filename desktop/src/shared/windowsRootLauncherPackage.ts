import { spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import {
  WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
  windowsRootLauncherMarkerVersion,
} from "./windowsRootLauncher";

export type WindowsRootLauncherCommandResult = {
  status: number | null;
  signal?: NodeJS.Signals | null;
  error?: Error;
  stdout?: string | Buffer | null;
  stderr?: string | Buffer | null;
};

export type WindowsRootLauncherCommandRunner = (
  command: string,
  args: readonly string[],
) => WindowsRootLauncherCommandResult;

export type PrepareWindowsRootLauncherOptions = {
  appDirectory: string;
  appExecutableName?: string;
  resourceToolPath: string;
  sign?: (launcherPath: string) => Promise<void>;
  run?: WindowsRootLauncherCommandRunner;
};

export type WindowsRootLauncherInvocation = {
  command: string;
  args: string[];
  fallbackCommand?: string;
};

/**
 * `WriteZipToSetup.exe` is a native PE tool. On non-Windows hosts
 * electron-winstaller runs native helpers such as rcedit.exe through Wine
 * (wine64 on 64-bit Node, with a wine fallback); mirror that here so
 * cross-packaging does not try to execute the PE file directly.
 */
export function buildWindowsRootLauncherInvocation(
  command: string,
  args: readonly string[],
  platform: NodeJS.Platform = process.platform,
  arch: NodeJS.Architecture = process.arch,
): WindowsRootLauncherInvocation {
  if (platform === "win32") {
    return { command, args: [...args] };
  }
  const wineCommand = arch === "x64" || arch === "arm64" ? "wine64" : "wine";
  return {
    command: wineCommand,
    args: [command, ...args],
    ...(wineCommand === "wine" ? {} : { fallbackCommand: "wine" }),
  };
}

function defaultRun(
  command: string,
  args: readonly string[],
): WindowsRootLauncherCommandResult {
  const invocation = buildWindowsRootLauncherInvocation(command, args);
  const options = {
    encoding: "utf8" as const,
    windowsHide: true,
  };
  const result = spawnSync(invocation.command, invocation.args, options);
  if (
    invocation.fallbackCommand &&
    (result.error as NodeJS.ErrnoException | undefined)?.code === "ENOENT"
  ) {
    return spawnSync(invocation.fallbackCommand, invocation.args, options);
  }
  return result;
}

function assertMarkedLauncher(filePath: string, label: string): void {
  const bytes = fs.readFileSync(filePath);
  if (windowsRootLauncherMarkerVersion(bytes) === undefined) {
    throw new Error(`${label} is missing its Windows root launcher version marker`);
  }
}

function commandOutput(result: WindowsRootLauncherCommandResult): string {
  const parts = [result.stderr, result.stdout]
    .map((value) => (value == null ? "" : value.toString().trim()))
    .filter(Boolean);
  return parts.length > 0 ? `: ${parts.join("\n")}` : "";
}

/**
 * Copies the packaged application's icon and version resources onto the
 * self-heal launcher and signs it with the same release signing options.
 * Squirrel performs the same resource copy for the execution stub in the
 * nupkg; this function gives the bundled self-heal copy the same properties.
 */
export async function prepareWindowsRootLauncher(
  options: PrepareWindowsRootLauncherOptions,
): Promise<string> {
  const appExecutable = path.join(
    options.appDirectory,
    options.appExecutableName ?? "CSGClaw.exe",
  );
  const launcherPath = path.join(
    options.appDirectory,
    "resources",
    WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
  );
  for (const [label, filePath] of [
    ["Packaged application executable", appExecutable],
    ["Bundled Windows root launcher", launcherPath],
  ] as const) {
    if (!fs.existsSync(filePath) || !fs.statSync(filePath).isFile()) {
      throw new Error(`${label} is missing: ${filePath}`);
    }
  }
  assertMarkedLauncher(launcherPath, "Bundled Windows root launcher");

  if (!fs.existsSync(options.resourceToolPath)) {
    throw new Error(
      `Windows launcher resource tool is missing: ${options.resourceToolPath}`,
    );
  }
  const run = options.run ?? defaultRun;
  const result = run(options.resourceToolPath, [
    "--copy-stub-resources",
    appExecutable,
    launcherPath,
  ]);
  if (result.error) {
    throw new Error(
      `Failed to stamp Windows root launcher resources: ${result.error.message}`,
      { cause: result.error },
    );
  }
  if (result.status !== 0) {
    throw new Error(
      `Failed to stamp Windows root launcher resources (exit ${result.status ?? "unknown"})${commandOutput(result)}`,
    );
  }
  assertMarkedLauncher(launcherPath, "Resource-stamped Windows root launcher");

  if (options.sign) {
    await options.sign(launcherPath);
    assertMarkedLauncher(launcherPath, "Signed Windows root launcher");
  }
  return launcherPath;
}
