import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test, { type TestContext } from "node:test";
import { ensureWindowsRootLauncher } from "./squirrelRootLauncher";
import {
  WINDOWS_ROOT_LAUNCHER_MARKER,
  WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
} from "../shared/windowsRootLauncher";

function fixture(
  t: TestContext,
  options: {
    rootBytes?: Buffer;
    bundled?: Buffer;
    versionDirectory?: string;
  } = {},
) {
  const installRoot = fs.mkdtempSync(
    path.join(os.tmpdir(), "csgclaw-root-launcher-"),
  );
  t.after(() => fs.rmSync(installRoot, { recursive: true, force: true }));
  const versionDirectory = path.join(
    installRoot,
    options.versionDirectory ?? "app-0.13.0-beta11",
  );
  const resourcesDirectory = path.join(versionDirectory, "resources");
  fs.mkdirSync(resourcesDirectory, { recursive: true });
  fs.writeFileSync(path.join(resourcesDirectory, "app.asar"), "asar");
  const executablePath = path.join(versionDirectory, "CSGClaw.exe");
  fs.writeFileSync(executablePath, "versioned-exe");
  fs.writeFileSync(path.join(installRoot, "Update.exe"), "update");
  const resourcesPath = path.join(versionDirectory, "resource-bundle");
  fs.mkdirSync(resourcesPath, { recursive: true });
  const bundled =
    options.bundled ??
    Buffer.concat([
      Buffer.from("MZ launcher "),
      Buffer.from(WINDOWS_ROOT_LAUNCHER_MARKER),
      Buffer.from(" payload"),
    ]);
  fs.writeFileSync(
    path.join(resourcesPath, WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME),
    bundled,
  );
  const target = path.join(installRoot, "CSGClaw.exe");
  if (options.rootBytes !== undefined) {
    fs.writeFileSync(target, options.rootBytes);
  }
  const logs: string[] = [];
  const errors: string[] = [];
  const callOptions = {
    platform: "win32" as NodeJS.Platform,
    windowsStore: false,
    packaged: true,
    executablePath,
    resourcesPath,
    argv: ["CSGClaw.exe"],
    onLog: (event: string) => logs.push(event),
    onError: (event: string) => errors.push(event),
    sleep: () => {},
    suffix: () => "test",
  };
  return { installRoot, target, bundled, logs, errors, callOptions };
}

test("repairs a stale Squirrel stub and leaves no temporary files", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
  assert.deepEqual(
    fs.readdirSync(f.installRoot).filter((name) => name.startsWith(".")),
    [],
  );
  assert.deepEqual(f.logs, ["windows-root-launcher-repaired"]);
  assert.deepEqual(f.errors, []);
});

test("restores a missing root launcher", (t) => {
  const f = fixture(t);
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
});

test("cleans stale launcher artifacts even when the root matches the bundled launcher", (t) => {
  const bundled = Buffer.concat([
    Buffer.from("MZ launcher "),
    Buffer.from(WINDOWS_ROOT_LAUNCHER_MARKER),
    Buffer.from(" payload"),
  ]);
  const f = fixture(t, { rootBytes: bundled });
  const staleOld = path.join(f.installRoot, ".csgclaw-launcher-1-stale.old");
  const staleTmp = path.join(f.installRoot, ".csgclaw-launcher-2-stale.tmp");
  fs.writeFileSync(staleOld, "old");
  fs.writeFileSync(staleTmp, "tmp");
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "current");
  assert.equal(fs.existsSync(staleOld), false);
  assert.equal(fs.existsSync(staleTmp), false);
  assert.deepEqual(f.errors, []);
});

test("keeps repair artifacts owned by another running instance", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  const child = spawn(process.execPath, ["-e", "setTimeout(() => {}, 30000)"], {
    stdio: "ignore",
  });
  t.after(() => child.kill());
  assert.ok(child.pid);
  const activeOld = `.csgclaw-launcher-${child.pid}-a1b2c3d4e5f6.old`;
  const activeTmp = `.csgclaw-launcher-${child.pid}-a1b2c3d4e5f6.tmp`;
  fs.writeFileSync(path.join(f.installRoot, activeOld), "active-old");
  fs.writeFileSync(path.join(f.installRoot, activeTmp), "active-tmp");

  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.equal(
    fs.readFileSync(path.join(f.installRoot, activeOld), "utf8"),
    "active-old",
  );
  assert.equal(
    fs.readFileSync(path.join(f.installRoot, activeTmp), "utf8"),
    "active-tmp",
  );
});

test("preserves an orphaned backup until a missing root is repaired", (t) => {
  const f = fixture(t);
  const orphan = path.join(f.installRoot, ".csgclaw-launcher-1-stale.old");
  fs.writeFileSync(orphan, "old");

  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.equal(fs.existsSync(orphan), true);
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "current");
  assert.equal(fs.existsSync(orphan), false);
});

test("logs cleanup failures and sweeps the leftover on the next start", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  let failCleanup = true;
  const result = ensureWindowsRootLauncher({
    ...f.callOptions,
    remove: (filePath) => {
      if (failCleanup) {
        failCleanup = false;
        throw new Error("old launcher is still mapped");
      }
      fs.rmSync(filePath, { force: true });
    },
  });
  assert.equal(result, "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
  assert.deepEqual(f.errors, ["windows-root-launcher-cleanup-failed"]);
  const leftover = fs
    .readdirSync(f.installRoot)
    .filter((name) => name.startsWith(".csgclaw-launcher-") && name.endsWith(".old"));
  assert.equal(leftover.length, 1);

  const logs: string[] = [];
  const errors: string[] = [];
  assert.equal(
    ensureWindowsRootLauncher({
      ...f.callOptions,
      onLog: (event) => logs.push(event),
      onError: (event) => errors.push(event),
    }),
    "current",
  );
  assert.deepEqual(
    fs.readdirSync(f.installRoot).filter((name) => name.startsWith(".")),
    [],
  );
  assert.deepEqual(errors, []);
});

test("keeps an identical bundled launcher and does not overwrite newer markers", (t) => {
  const current = fixture(t);
  fs.writeFileSync(current.target, current.bundled);
  assert.equal(ensureWindowsRootLauncher(current.callOptions), "current");

  const newer = fixture(t, {
    rootBytes: Buffer.from("csgclaw-windows-launcher/v2"),
  });
  assert.equal(ensureWindowsRootLauncher(newer.callOptions), "current");
  assert.deepEqual(fs.readFileSync(newer.target), Buffer.from("csgclaw-windows-launcher/v2"));
});

test("repairs a same-version root launcher that differs from the stamped bundle", (t) => {
  const f = fixture(t, {
    rootBytes: Buffer.from(`prefix ${WINDOWS_ROOT_LAUNCHER_MARKER} suffix`),
  });
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
});

test("replaces an older launcher marker", (t) => {
  const f = fixture(t, {
    rootBytes: Buffer.from("csgclaw-windows-launcher/v0"),
  });
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
});

test("skips dev, Store, non-Windows and non-Squirrel installs", (t) => {
  const f = fixture(t);
  for (const override of [
    { platform: "darwin" as NodeJS.Platform },
    { windowsStore: true },
    { packaged: false },
  ]) {
    assert.equal(
      ensureWindowsRootLauncher({ ...f.callOptions, ...override }),
      "skipped",
    );
  }
  fs.rmSync(path.join(f.installRoot, "Update.exe"));
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "skipped");
});

test("skips Squirrel lifecycle invocations", (t) => {
  for (const flag of [
    "--squirrel-install",
    "--squirrel-updated",
    "--squirrel-uninstall",
    "--squirrel-obsolete",
    "--squirrel-firstrun",
    "--Squirrel-Updated",
  ]) {
    const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
    assert.equal(
      ensureWindowsRootLauncher({
        ...f.callOptions,
        argv: ["CSGClaw.exe", flag, "0.13.0-beta9"],
      }),
      "skipped",
    );
    assert.deepEqual(fs.readFileSync(f.target), Buffer.from("squirrel-stub"));
    assert.deepEqual(f.logs, []);
    assert.deepEqual(f.errors, []);
  }
});

test("accepts dotted prerelease version directories", (t) => {
  const f = fixture(t, {
    rootBytes: Buffer.from("squirrel-stub"),
    versionDirectory: "app-0.13.0-beta.9",
  });
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
});

test("missing bundled resource logs an error without touching the root stub", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  fs.rmSync(path.join(f.callOptions.resourcesPath, WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME));
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "failed");
  assert.deepEqual(fs.readFileSync(f.target), Buffer.from("squirrel-stub"));
  assert.deepEqual(f.errors, ["windows-root-launcher-resource-missing"]);
});

test("rejects a bundled launcher marker without a numeric version", (t) => {
  const f = fixture(t, {
    rootBytes: Buffer.from("squirrel-stub"),
    bundled: Buffer.from("MZ csgclaw-windows-launcher/v prefix"),
  });
  assert.equal(ensureWindowsRootLauncher(f.callOptions), "failed");
  assert.deepEqual(fs.readFileSync(f.target), Buffer.from("squirrel-stub"));
  assert.deepEqual(f.errors, ["windows-root-launcher-resource-invalid"]);
});

test("cleans up a preserved backup after a later repair attempt succeeds", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  let replaceAttempts = 0;
  const result = ensureWindowsRootLauncher({
    ...f.callOptions,
    attempts: 2,
    rename: (from, to) => {
      if (to === f.target && from.endsWith(".old")) {
        throw new Error("restore failed");
      }
      if (to === f.target && from.endsWith(".tmp")) {
        replaceAttempts += 1;
        if (replaceAttempts === 1) throw new Error("locked");
      }
      fs.renameSync(from, to);
    },
  });
  assert.equal(result, "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
  assert.deepEqual(
    fs.readdirSync(f.installRoot).filter((name) => name.startsWith(".")),
    [],
  );
  assert.deepEqual(f.errors, ["windows-root-launcher-restore-failed"]);
});

test("retries a locked root executable and restores the original on failure", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  let attempts = 0;
  const result = ensureWindowsRootLauncher({
    ...f.callOptions,
    attempts: 2,
    rename: (from, to) => {
      attempts += 1;
      if (to === f.target && from.endsWith(".tmp") && attempts === 2) {
        throw new Error("locked");
      }
      fs.renameSync(from, to);
    },
  });
  assert.equal(result, "repaired");
  assert.deepEqual(fs.readFileSync(f.target), f.bundled);
  assert.deepEqual(f.errors, []);

  const failed = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  let calls = 0;
  const outcome = ensureWindowsRootLauncher({
    ...failed.callOptions,
    attempts: 2,
    rename: (from, to) => {
      calls += 1;
      if (to === failed.target && from.endsWith(".tmp")) {
        throw new Error("locked");
      }
      fs.renameSync(from, to);
    },
  });
  assert.equal(outcome, "failed");
  assert.ok(calls >= 4);
  assert.deepEqual(fs.readFileSync(failed.target), Buffer.from("squirrel-stub"));
  assert.deepEqual(failed.errors, ["windows-root-launcher-repair-failed"]);
});

test("restores the pending backup after retries are exhausted", (t) => {
  const f = fixture(t, { rootBytes: Buffer.from("squirrel-stub") });
  let restoreAttempts = 0;
  const result = ensureWindowsRootLauncher({
    ...f.callOptions,
    attempts: 2,
    rename: (from, to) => {
      if (to === f.target && from.endsWith(".tmp")) {
        throw new Error("locked");
      }
      if (to === f.target && from.endsWith(".old")) {
        restoreAttempts += 1;
        if (restoreAttempts === 1) throw new Error("restore failed");
      }
      fs.renameSync(from, to);
    },
  });
  assert.equal(result, "failed");
  assert.equal(restoreAttempts, 2);
  assert.deepEqual(fs.readFileSync(f.target), Buffer.from("squirrel-stub"));
  assert.deepEqual(
    fs.readdirSync(f.installRoot).filter((name) => name.startsWith(".")),
    [],
  );
  assert.deepEqual(f.errors, [
    "windows-root-launcher-restore-failed",
    "windows-root-launcher-repair-failed",
  ]);
});
