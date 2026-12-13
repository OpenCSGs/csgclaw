import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import {
  diagnosticLaunchFlags,
  desktopTimeline,
  initializeDesktopLogger,
  logDesktopError,
  logDesktopInfo,
  rotateLogFileIfNeeded,
  RotatingLogWriter,
} from "./desktopLogger";

test("the diagnostic timeline includes only bounded startup and stall data", () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    initializeDesktopLogger(directory);
    logDesktopInfo("process-start", { logPath: "private-path" });
    logDesktopInfo("other-private-event");
    logDesktopInfo("renderer-responsive", { durationMs: 1250, reason: "private text" });
    const snapshot = desktopTimeline();
    assert.deepEqual(snapshot.map((item) => item.event), ["process-start", "renderer-responsive"]);
    assert.equal(snapshot[1]?.durationMs, 1250);
    assert.equal(JSON.stringify(snapshot).includes("private"), false);
    for (let i = 0; i < 155; i++) logDesktopInfo("renderer-unresponsive");
    assert.equal(desktopTimeline().length, 150);
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("writes structured startup diagnostics without exposing secrets", () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const logPath = initializeDesktopLogger(directory);
    logDesktopInfo("process-start", { platform: "darwin" });
    logDesktopError("startup-failed", new Error("token=secret Bearer hidden"));

    const records = fs
      .readFileSync(logPath, "utf8")
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line) as Record<string, unknown>);
    assert.equal(records[0]?.event, "process-start");
    assert.equal(records[0]?.platform, "darwin");
    assert.equal(records[0]?.runId, records[1]?.runId);
    assert.equal(records[0]?.pid, process.pid);
    assert.equal(records[1]?.errorMessage, "token=[redacted] Bearer [redacted]");
    assert.doesNotMatch(fs.readFileSync(logPath, "utf8"), /secret|hidden/);
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("rotates the main process log", () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const logPath = initializeDesktopLogger(directory, 1);
    logDesktopInfo("first");
    logDesktopInfo("second");

    assert.match(fs.readFileSync(path.join(directory, "main.previous.log"), "utf8"), /"event":"first"/);
    assert.match(fs.readFileSync(logPath, "utf8"), /"event":"second"/);
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("rotates a log file only after it reaches the size limit", () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const current = path.join(directory, "backend.log");
    const previous = path.join(directory, "backend.previous.log");
    rotateLogFileIfNeeded(current, previous, 8);
    fs.writeFileSync(current, "small");
    fs.writeFileSync(previous, "old");
    rotateLogFileIfNeeded(current, previous, 8);
    assert.equal(fs.readFileSync(current, "utf8"), "small");

    fs.appendFileSync(current, " and large");
    rotateLogFileIfNeeded(current, previous, 8);
    assert.equal(fs.existsSync(current), false);
    assert.equal(fs.readFileSync(previous, "utf8"), "small and large");
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("rotates a running log writer when output crosses the size limit", async () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const current = path.join(directory, "backend.log");
    const previous = path.join(directory, "backend.previous.log");
    const errors: unknown[] = [];
    const writer = new RotatingLogWriter(current, previous, 16, (error) => errors.push(error));
    writer.write("first-line\n");
    writer.write("second-line\n");
    writer.write("third-line\n");
    await writer.end();

    assert.deepEqual(errors, []);
    assert.equal(fs.readFileSync(previous, "utf8"), "second-line\n");
    assert.equal(fs.readFileSync(current, "utf8"), "third-line\n");
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("keeps writing when the log cannot be reopened during rotation", async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const current = path.join(directory, "backend.log");
    const previous = path.join(directory, "backend.previous.log");
    const errors: unknown[] = [];
    const writer = new RotatingLogWriter(current, previous, 16, (error) => errors.push(error));
    writer.write("first-line\n");
    const failure = Object.assign(new Error("EMFILE: too many open files"), { code: "EMFILE" });
    const openSync = t.mock.method(fs, "openSync", () => {
      throw failure;
    });
    assert.doesNotThrow(() => writer.write("second-line\n"));
    openSync.mock.restore();
    await writer.end();

    assert.deepEqual(errors, [failure]);
    assert.equal(fs.readFileSync(current, "utf8"), "first-line\nsecond-line\n");
    assert.equal(fs.existsSync(previous), false);
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("keeps the active previous log when a failed rollback is followed by another rotation", async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const current = path.join(directory, "backend.log");
    const previous = path.join(directory, "backend.previous.log");
    const errors: unknown[] = [];
    const writer = new RotatingLogWriter(current, previous, 16, (error) => errors.push(error));
    writer.write("first-line\n");
    const openFailure = new Error("EMFILE: too many open files");
    const rollbackFailure = new Error("EBUSY: resource busy");
    const openSync = t.mock.method(fs, "openSync", () => {
      throw openFailure;
    });
    const renameSync = fs.renameSync;
    const rename = t.mock.method(fs, "renameSync", (from: fs.PathLike, to: fs.PathLike) => {
      if (from === previous) {
        throw rollbackFailure;
      }
      renameSync(from, to);
    });
    writer.write("second-line\n");
    openSync.mock.restore();
    rename.mock.restore();
    writer.write("third-line-longer\n");
    await writer.end();

    assert.deepEqual(errors, [openFailure]);
    assert.equal(fs.readFileSync(previous, "utf8"), "first-line\nsecond-line\n");
    assert.equal(fs.readFileSync(current, "utf8"), "third-line-longer\n");
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("reports an initial open failure without throwing", async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "csgclaw-desktop-log-"));
  try {
    const errors: unknown[] = [];
    const failure = new Error("EACCES: permission denied");
    t.mock.method(fs, "openSync", () => {
      throw failure;
    });
    const writer = new RotatingLogWriter(
      path.join(directory, "backend.log"),
      path.join(directory, "backend.previous.log"),
      16,
      (error) => errors.push(error),
    );
    assert.doesNotThrow(() => writer.write("dropped\n"));
    await writer.end();

    assert.deepEqual(errors, [failure]);
  } finally {
    fs.rmSync(directory, { force: true, recursive: true });
  }
});

test("records only command-line flag names", () => {
  assert.equal(
    diagnosticLaunchFlags(["CSGClaw", "--squirrel-firstrun", "--token=secret", "document.txt"]),
    "--squirrel-firstrun,--token",
  );
});
