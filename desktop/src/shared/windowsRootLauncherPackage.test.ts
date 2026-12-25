import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test, { type TestContext } from "node:test";
import {
  buildWindowsRootLauncherInvocation,
  prepareWindowsRootLauncher,
} from "./windowsRootLauncherPackage";
import {
  WINDOWS_ROOT_LAUNCHER_MARKER,
  WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
} from "./windowsRootLauncher";

function fixture(t: TestContext, launcherBytes = Buffer.from(`MZ ${WINDOWS_ROOT_LAUNCHER_MARKER} payload`)) {
  const appDirectory = fs.mkdtempSync(
    path.join(os.tmpdir(), "csgclaw-launcher-package-"),
  );
  t.after(() => fs.rmSync(appDirectory, { recursive: true, force: true }));
  fs.writeFileSync(path.join(appDirectory, "CSGClaw.exe"), "app-exe");
  const resourcesDirectory = path.join(appDirectory, "resources");
  fs.mkdirSync(resourcesDirectory, { recursive: true });
  const launcherPath = path.join(
    resourcesDirectory,
    WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
  );
  fs.writeFileSync(launcherPath, launcherBytes);
  const resourceToolPath = path.join(appDirectory, "WriteZipToSetup.exe");
  fs.writeFileSync(resourceToolPath, "tool");
  return { appDirectory, launcherPath, resourceToolPath };
}

test("builds the native resource tool invocation for Windows and Wine hosts", () => {
  const resourceToolPath = "/repo with spaces/WriteZipToSetup.exe";
  const args = [
    "--copy-stub-resources",
    "/repo with spaces/CSGClaw.exe",
    "/repo with spaces/resources/csgclaw-launcher.exe",
  ];

  assert.deepEqual(
    buildWindowsRootLauncherInvocation(resourceToolPath, args, "win32", "x64"),
    {
      command: resourceToolPath,
      args: [...args],
    },
  );
  for (const [platform, arch] of [
    ["linux", "x64"],
    ["darwin", "arm64"],
  ] as const) {
    assert.deepEqual(
      buildWindowsRootLauncherInvocation(resourceToolPath, args, platform, arch),
      {
        command: "wine64",
        args: [resourceToolPath, ...args],
        fallbackCommand: "wine",
      },
    );
  }
  assert.deepEqual(
    buildWindowsRootLauncherInvocation(resourceToolPath, args, "linux", "ia32"),
    {
      command: "wine",
      args: [resourceToolPath, ...args],
    },
  );
});

test("stamps the bundled launcher before signing it", async (t) => {
  const f = fixture(t);
  const calls: string[] = [];
  const result = await prepareWindowsRootLauncher({
    appDirectory: f.appDirectory,
    resourceToolPath: f.resourceToolPath,
    run(command, args) {
      calls.push(`stamp:${path.basename(command)}:${args.join("|")}`);
      assert.deepEqual(args, [
        "--copy-stub-resources",
        path.join(f.appDirectory, "CSGClaw.exe"),
        f.launcherPath,
      ]);
      fs.writeFileSync(
        f.launcherPath,
        Buffer.concat([
          fs.readFileSync(f.launcherPath),
          Buffer.from(" stamped"),
        ]),
      );
      return { status: 0 };
    },
    async sign(launcherPath) {
      calls.push(`sign:${path.basename(launcherPath)}`);
      assert.ok(fs.readFileSync(launcherPath).includes(" stamped"));
      fs.writeFileSync(
        launcherPath,
        Buffer.concat([fs.readFileSync(launcherPath), Buffer.from(" signed")]),
      );
    },
  });

  assert.equal(result, f.launcherPath);
  assert.deepEqual(calls, [
    `stamp:WriteZipToSetup.exe:--copy-stub-resources|${path.join(f.appDirectory, "CSGClaw.exe")}|${f.launcherPath}`,
    `sign:${WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME}`,
  ]);
  assert.ok(fs.readFileSync(f.launcherPath).includes(" signed"));
});

test("allows local builds without release signing credentials", async (t) => {
  const f = fixture(t);
  let ran = false;
  const result = await prepareWindowsRootLauncher({
    appDirectory: f.appDirectory,
    resourceToolPath: f.resourceToolPath,
    run: () => {
      ran = true;
      return { status: 0 };
    },
  });
  assert.equal(result, f.launcherPath);
  assert.equal(ran, true);
});

test("rejects a missing app executable or unmarked launcher before stamping", async (t) => {
  const f = fixture(t);
  let ran = false;
  await assert.rejects(
    () =>
      prepareWindowsRootLauncher({
        appDirectory: path.join(f.appDirectory, "missing"),
        resourceToolPath: f.resourceToolPath,
        run: () => {
          ran = true;
          return { status: 0 };
        },
      }),
    /Packaged application executable is missing/,
  );

  const unmarked = fixture(t, Buffer.from("MZ raw Go launcher"));
  await assert.rejects(
    () =>
      prepareWindowsRootLauncher({
        appDirectory: unmarked.appDirectory,
        resourceToolPath: unmarked.resourceToolPath,
        run: () => {
          ran = true;
          return { status: 0 };
        },
      }),
    /missing its Windows root launcher version marker/,
  );
  assert.equal(ran, false);
});

test("fails when resource stamping fails or strips the launcher marker", async (t) => {
  const f = fixture(t);
  await assert.rejects(
    () =>
      prepareWindowsRootLauncher({
        appDirectory: f.appDirectory,
        resourceToolPath: f.resourceToolPath,
        run: () => ({ status: 1, stderr: "Failed to update resource\n" }),
      }),
    /exit 1\): Failed to update resource/,
  );

  await assert.rejects(
    () =>
      prepareWindowsRootLauncher({
        appDirectory: f.appDirectory,
        resourceToolPath: f.resourceToolPath,
        run() {
          fs.writeFileSync(f.launcherPath, "MZ resources only");
          return { status: 0 };
        },
      }),
    /Resource-stamped Windows root launcher is missing its Windows root launcher version marker/,
  );
});

test("propagates signing failures", async (t) => {
  const f = fixture(t);
  await assert.rejects(
    () =>
      prepareWindowsRootLauncher({
        appDirectory: f.appDirectory,
        resourceToolPath: f.resourceToolPath,
        run: () => ({ status: 0 }),
        async sign() {
          throw new Error("signing failed");
        },
      }),
    /signing failed/,
  );
});
