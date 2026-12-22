import assert from "node:assert/strict";
import { spawn as spawnProcess } from "node:child_process";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { PassThrough } from "node:stream";
import { finished } from "node:stream/promises";
import { setImmediate } from "node:timers/promises";
import test, { type TestContext } from "node:test";
import { runInNewContext } from "node:vm";
import type { SidecarSupervisor } from "./SidecarSupervisor";

function harness(t: TestContext, missingFirstExecutable = false) {
  const root = fs.mkdtempSync(
    path.join(os.tmpdir(), "csgclaw-sidecar-startup-"),
  );
  const logs: fs.WriteStream[] = [];
  t.after(async () => {
    await Promise.all(
      logs.map((log) => {
        if (!log.writableEnded) log.end();
        return finished(log, { cleanup: true });
      }),
    );
    fs.rmSync(root, { recursive: true, force: true });
  });
  const createWriteStream = fs.createWriteStream;
  t.mock.method(fs, "createWriteStream", (...args: Parameters<typeof fs.createWriteStream>) => {
    const log = createWriteStream(...args);
    logs.push(log);
    return log;
  });
  let bootstrap = "";
  let attempts = 0;
  const signals: string[] = [];
  function spawnFixture() {
    bootstrap = "";
    const next = Object.assign(new EventEmitter(), {
      pid: 12344 + attempts,
      exitCode: null,
      signalCode: null,
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      kill: (signal: string) => signals.push(signal),
    });
    next.stdin.on("data", (chunk: Buffer) => {
      bootstrap += chunk.toString();
    });
    child = next;
    return next;
  }
  let child: ReturnType<typeof spawnFixture>;
  const stubs: Record<string, unknown> = {
    "node:child_process": {
      spawn() {
        attempts++;
        if (missingFirstExecutable && attempts === 1) {
          return spawnProcess(path.join(root, "missing-backend.exe"));
        }
        return spawnFixture();
      },
    },
    electron: {
      app: { getPath: () => root, getVersion: () => "dev", isPackaged: false },
    },
    "./childEnvironment": { resolveSidecarEnvironment: async () => ({}) },
    "./locateBundle": {
      locateBackendBundle: () => ({ root, executable: "fixture-backend" }),
    },
  };
  const loaded = {
    exports: {} as { SidecarSupervisor: typeof SidecarSupervisor },
  };
  const filename = path.join(__dirname, "SidecarSupervisor.js");
  runInNewContext(
    fs.readFileSync(filename, "utf8"),
    {
      exports: loaded.exports,
      module: loaded,
      require: (id: string) => stubs[id] ?? require(id),
      process: { env: {} },
      setTimeout,
      clearTimeout,
      Buffer,
    },
    { filename },
  );
  const supervisor = new loaded.exports.SidecarSupervisor();
  return {
    supervisor,
    get child() { return child; },
    get attempts() { return attempts; },
    signals,
    sentMessages: () => bootstrap.trim().split("\n").map((line) => JSON.parse(line)),
    ready() {
      const sent = JSON.parse(bootstrap.trim());
      child.stdout.write(
        JSON.stringify({
          type: "csgclaw.desktop.ready",
          protocol_version: 1,
          instance_id: sent.instance_id,
          pid: child.pid,
          distribution: "electron",
          version: "dev",
          base_url: "http://127.0.0.1:18080",
        }) + "\n",
      );
    },
  };
}

test("lets a cold backend finish beyond the former 30 second startup limit", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const h = harness(t);
  const outcome = h.supervisor.start().then(
    (value) => ({ value }),
    (error) => ({ error }),
  );
  await setImmediate();
  t.mock.timers.tick(120_000);
  h.ready();
  const result = await outcome;
  assert.ok(
    "value" in result,
    "a backend still initializing must not be killed after 30 seconds",
  );
  assert.equal(h.supervisor.state, "ready");
  h.child.emit("exit", 0, null);
});

test("still bounds a backend that never reports ready", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const h = harness(t);
  let settled = false;
  const outcome = h.supervisor.start().then(
    () => {
      settled = true;
    },
    (error) => {
      settled = true;
      return error;
    },
  );
  await setImmediate();
  t.mock.timers.tick(299_999);
  await setImmediate();
  assert.equal(settled, false);
  t.mock.timers.tick(1);
  assert.match(
    String(await outcome),
    /did not become ready within 300 seconds/,
  );
  h.child.emit("exit", 1, null);
});

test("the startup handshake opts in and sends renderer readiness after backend readiness", async (t) => {
  const h = harness(t);
  const connected = h.supervisor.start();
  await setImmediate();
  h.supervisor.notifyRendererReady();
  assert.equal(h.sentMessages().length, 1);
  assert.equal(h.sentMessages()[0].wait_for_renderer, true);
  assert.equal(h.sentMessages()[0].log_directory, path.dirname(h.supervisor.logPath));

  h.ready();
  await connected;
  h.supervisor.notifyRendererReady();
  assert.deepEqual(h.sentMessages()[1], { type: "csgclaw.desktop.renderer-ready" });
  h.child.emit("exit", 0, null);
});

function brokenPipe() {
  return Object.assign(new Error("write EPIPE"), { code: "EPIPE" });
}

test("a broken shutdown pipe during failed startup still allows a fresh handshake", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const h = harness(t);
  const connected = h.supervisor.startWithRetry();
  await setImmediate();
  const first = h.child;
  first.stdout.write("{invalid\n");
  await setImmediate();
  assert.equal(h.sentMessages()[1].reason, "startup-failed");
  first.stdin.emit("error", brokenPipe());
  first.emit("exit", 1, null);
  await setImmediate();
  assert.equal(h.supervisor.state, "retrying");
  t.mock.timers.tick(250);
  await setImmediate();
  assert.equal(h.attempts, 2);
  h.ready();
  assert.equal((await connected).ready.pid, h.child.pid);
  first.emit("close", 1, null);
  assert.equal(h.supervisor.state, "ready");
  h.child.emit("exit", 0, null);
});

test("a spawn error without exit releases the failed attempt for retry", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const h = harness(t, true);
  const connected = h.supervisor.startWithRetry();
  await setImmediate();
  assert.equal(h.supervisor.state, "retrying");
  t.mock.timers.tick(250);
  await setImmediate();
  assert.equal(h.attempts, 2);
  h.ready();
  await connected;
  assert.equal(h.supervisor.state, "ready");
  h.child.emit("exit", 0, null);
});

test("bootstrap pipe errors fail promptly", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const h = harness(t);
  const failed = assert.rejects(h.supervisor.start(), /write EPIPE/);
  await setImmediate();
  h.child.stdin.emit("error", brokenPipe());
  await failed;
  h.child.emit("exit", 1, null);
});

test("renderer pipe errors leave crash reporting to exit", async (t) => {
  const h = harness(t);
  const connected = h.supervisor.start();
  await setImmediate();
  h.ready();
  await connected;
  let crashes = 0;
  h.supervisor.on("crashed", () => crashes++);
  h.supervisor.notifyRendererReady();
  h.child.stdin.emit("error", brokenPipe());
  h.child.emit("exit", 1, null);
  assert.equal(crashes, 1);
  assert.equal(h.supervisor.state, "crashed");
});

test("keeps the startup error and process ownership when termination times out", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const h = harness(t);
  const failed = assert.rejects(h.supervisor.startWithRetry(), /invalid ready message/);
  await setImmediate();
  h.child.stdout.write("{invalid\n");
  for (const ms of [45_000, 2_000, 2_000]) {
    await setImmediate();
    t.mock.timers.tick(ms);
  }
  await setImmediate();
  assert.equal(h.supervisor.state, "failed");
  await failed;
  assert.deepEqual(h.signals, ["SIGTERM", "SIGKILL"]);
  assert.equal(h.attempts, 1);
  await assert.rejects(h.supervisor.start(), /Cannot start/);
  h.child.emit("exit", 1, null);

  const recovered = h.supervisor.startWithRetry();
  await setImmediate();
  h.ready();
  await recovered;
  assert.equal(h.attempts, 2);
  h.child.emit("exit", 0, null);
});
