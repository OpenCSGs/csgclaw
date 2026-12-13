import { randomUUID } from "node:crypto";
import fs from "node:fs";
import path from "node:path";

const DEFAULT_MAX_LOG_BYTES = 2 * 1024 * 1024;

export type DesktopLogDetails = Record<string, boolean | number | string | null | undefined>;

let logPath = "";
let previousLogPath = "";
let maxLogBytes = DEFAULT_MAX_LOG_BYTES;
let runId = "";
const timeline: { timestamp: string; event: string; durationMs?: number }[] = [];
const milestones = new Set([
  "process-start", "lifecycle-start", "desktop-shell-ready", "startup-view-ready",
  "sidecar-ready", "window-opened", "renderer-ready", "renderer-unresponsive",
  "renderer-responsive", "renderer-exited", "sidecar-restart-started",
  "sidecar-restart-succeeded", "sidecar-recovery-succeeded", "renderer-recovery-succeeded",
]);

// Keep the support export independent of raw logs, paths, credentials and chat content.
export function desktopTimeline() {
  return timeline.slice();
}

export function initializeDesktopLogger(
  logDirectory: string,
  maximumLogBytes = DEFAULT_MAX_LOG_BYTES,
): string {
  logPath = path.join(logDirectory, "main.log");
  previousLogPath = path.join(logDirectory, "main.previous.log");
  maxLogBytes = maximumLogBytes;
  runId = randomUUID();
  timeline.length = 0;
  return logPath;
}

export function logDesktopInfo(event: string, details: DesktopLogDetails = {}): void {
  writeDesktopLog("INFO", event, details);
}

export function logDesktopError(
  event: string,
  error: unknown,
  details: DesktopLogDetails = {},
): void {
  writeDesktopLog("ERROR", event, { ...details, ...describeError(error) });
}

function writeDesktopLog(
  level: "ERROR" | "INFO",
  event: string,
  details: DesktopLogDetails,
): void {
  if (!logPath) {
    return;
  }
  const timestamp = new Date().toISOString();
  if (milestones.has(event)) {
    const durationMs = typeof details.durationMs === "number" ? details.durationMs : undefined;
    timeline.push({ timestamp, event, durationMs });
    if (timeline.length > 150) timeline.shift();
  }
  try {
    fs.mkdirSync(path.dirname(logPath), { recursive: true, mode: 0o700 });
    rotateDesktopLogIfNeeded();
    fs.appendFileSync(
      logPath,
      `${JSON.stringify({
        timestamp,
        level,
        event,
        ...details,
        pid: process.pid,
        runId,
      })}\n`,
      { encoding: "utf8", mode: 0o600 },
    );
  } catch {
    // Diagnostics must never become a new startup failure.
  }
}

function rotateDesktopLogIfNeeded(): void {
  rotateLogFileIfNeeded(logPath, previousLogPath, maxLogBytes);
}

// Keeps one previous generation so a log file cannot grow without bound.
export function rotateLogFileIfNeeded(currentPath: string, previousPath: string, maximumBytes: number): void {
  try {
    if (fs.statSync(currentPath).size < maximumBytes) {
      return;
    }
    fs.rmSync(previousPath, { force: true });
    fs.renameSync(currentPath, previousPath);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT") {
      throw error;
    }
  }
}

// Appends to a log file and rotates it whenever a write would exceed the limit,
// so a long-running process cannot grow its log without bound. Writes run from
// child output handlers, so failures are reported and never thrown.
export class RotatingLogWriter {
  private stream: fs.WriteStream | null = null;
  private size = 0;
  // True while the active stream's file has been renamed to previousPath.
  private writingPrevious = false;
  private readonly closing: Promise<void>[] = [];

  constructor(
    private readonly currentPath: string,
    private readonly previousPath: string,
    private readonly maximumBytes: number,
    private readonly onError: (error: unknown) => void,
  ) {
    try {
      rotateLogFileIfNeeded(currentPath, previousPath, maximumBytes);
    } catch (error) {
      onError(error);
    }
    try {
      this.size = fs.statSync(currentPath).size;
    } catch {
      this.size = 0;
    }
    try {
      this.stream = this.open();
    } catch (error) {
      onError(error);
    }
  }

  write(text: string): void {
    if (!this.stream) {
      return;
    }
    const bytes = Buffer.byteLength(text);
    if (this.size > 0 && this.size + bytes > this.maximumBytes) {
      this.rotate(this.stream);
    }
    this.stream.write(text);
    this.size += bytes;
  }

  async end(): Promise<void> {
    await Promise.all([...this.closing, ...(this.stream ? [closeStream(this.stream)] : [])]);
  }

  private rotate(current: fs.WriteStream): void {
    // The open handle follows the renamed file on every platform, so pending
    // writes land in the previous generation before the new file is opened.
    // If an earlier rollback failed, the active file already is the previous
    // generation and must be kept; only the new file still needs opening.
    if (!this.writingPrevious) {
      try {
        fs.rmSync(this.previousPath, { force: true });
        fs.renameSync(this.currentPath, this.previousPath);
      } catch (error) {
        // Keep appending and retry after another full generation of output.
        this.size = 0;
        this.onError(error);
        return;
      }
      this.writingPrevious = true;
    }
    let replacement: fs.WriteStream;
    try {
      replacement = this.open();
    } catch (error) {
      // Keep the current handle so no output is lost, and restore its name when possible.
      try {
        fs.renameSync(this.previousPath, this.currentPath);
        this.writingPrevious = false;
      } catch {
        // The output stays in the previous generation until the next rotation.
      }
      this.size = 0;
      this.onError(error);
      return;
    }
    this.closing.push(closeStream(current));
    this.stream = replacement;
    this.writingPrevious = false;
    this.size = 0;
  }

  private open(): fs.WriteStream {
    // Open synchronously so the file exists before a later rotation renames it.
    const fd = fs.openSync(this.currentPath, "a", 0o600);
    const stream = fs.createWriteStream(this.currentPath, { fd });
    stream.on("error", this.onError);
    return stream;
  }
}

function closeStream(stream: fs.WriteStream): Promise<void> {
  return new Promise((resolve) => stream.end(resolve));
}

export function describeError(error: unknown): DesktopLogDetails {
  if (error instanceof Error) {
    return {
      errorName: error.name,
      errorMessage: redactSensitiveText(error.message),
      errorStack: error.stack ? redactSensitiveText(error.stack) : undefined,
    };
  }
  return { errorMessage: redactSensitiveText(String(error)) };
}

export function diagnosticLaunchFlags(argv: readonly string[]): string {
  return [
    ...new Set(
      argv
        .filter((argument) => argument.startsWith("--"))
        .map((argument) => {
          const separator = argument.indexOf("=");
          return separator >= 0 ? argument.slice(0, separator) : argument;
        }),
    ),
  ].join(",");
}

function redactSensitiveText(value: string): string {
  return value
    .replace(/\bBearer\s+\S+/gi, "Bearer [redacted]")
    .replace(/\b(api[_-]?key|authorization|password|session[_-]?token|token)=([^\s&]+)/gi, "$1=[redacted]");
}
