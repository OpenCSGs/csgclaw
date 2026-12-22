import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test, { type TestContext } from "node:test";
import { runInNewContext } from "node:vm";
import type { DesktopUpdater } from "./updater";
import { WindowsUpdateStorage } from "./windowsUpdateStorage";

function fixture(t: TestContext) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "desktop-versions-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const user = path.join(root, "profile");
  function write(file: string, data = "test") {
    const target = path.join(root, file);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, data);
    return target;
  }
  function add(version: string) {
    write("app-" + version + "/resources/app.asar");
    return write("app-" + version + "/CSGClaw.exe");
  }
  const previous = add("0.10.0");
  const current = add("0.11.0");
  const staged = add("0.12.0");
  const active = "csgclaw_desktop-0.11.0-full.nupkg";
  const index = write(
    "packages/RELEASES",
    "a".repeat(40) + " " + active + " 4",
  );
  const required = write("packages/" + active);
  const installer = write(
    "profile/desktop-updates/CSGClaw-release-0.11.0-x64.exe",
  );
  const store = (version = "0.11.0", check = async (_paths: string[]) => {}) =>
    new WindowsUpdateStorage(root, user, version, check);
  return {
    root,
    store,
    current,
    previous,
    staged,
    write,
    add,
    index,
    required,
    installer,
  };
}

for (const keep of [true, false]) {
  test(`ready upgrade prunes obsolete versions and packages (keep previous: ${keep})`, async (t) => {
    const f = fixture(t);
    const obsolete = [
      f.add("0.7.0"),
      f.add("0.9.0"),
      f.add("0.10.1"),
      f.write("packages/csgclaw_desktop-0.9.0-full.nupkg"),
      f.write("packages/csgclaw_desktop-0.10.0-delta.nupkg"),
      f.write("profile/desktop-updates/CSGClaw-beta-0.10.0-beta.4-x64.exe"),
    ];
    const indexed = "csgclaw_desktop-0.8.0-full.nupkg";
    fs.appendFileSync(f.index, "\n" + "a".repeat(40) + " " + indexed + " 4");
    const protectedFiles = [
      f.current,
      f.staged,
      f.required,
      f.index,
      f.installer,
      f.write("packages/" + indexed),
      f.write("packages/csgclaw_desktop-0.12.0-full.nupkg"),
      f.write("profile/desktop-updates/CSGClaw-release-0.12.0-arm64.exe"),
      f.write("profile/desktop-updates/CSGClaw-release-0.8.0-x64.exe.part"),
      f.write("profile/desktop-updates/CSGClaw-release-custom-x64.exe"),
      f.write("app-0.6.0/notes.txt"),
    ];
    await f.store("0.10.0").schedule("v0.11.0", keep);
    for (const file of [f.previous, ...obsolete])
      assert.ok(fs.existsSync(file));
    await f.store().afterStartup();
    assert.equal(fs.existsSync(f.previous), keep);
    for (const file of obsolete) assert.equal(fs.existsSync(file), false, file);
    for (const file of protectedFiles) assert.ok(fs.existsSync(file), file);
    const later = f.add("0.8.1");
    await f.store().afterStartup();
    assert.ok(fs.existsSync(later), "a successful request is consumed once");
  });
}

test("cancelled, mismatched and downgrade launches leave old files alone", async (t) => {
  const f = fixture(t);
  const old = f.store("0.10.0");
  const historical = f.add("0.8.0");
  const cache = f.write("packages/csgclaw_desktop-0.8.0-full.nupkg");
  await old.schedule("0.11.0", false);
  await old.cancelCleanup();
  await f.store().afterStartup();
  await old.schedule("0.11.0", false);
  await old.afterStartup();
  await f.store().afterStartup();
  await f.store("0.12.0").schedule("0.11.0", true);
  await f.store().afterStartup();
  for (const file of [historical, cache, f.previous])
    assert.ok(fs.existsSync(file));
});

test("one busy version does not block other removals, and the retry keeps the original choice", async (t) => {
  const f = fixture(t);
  const busy = f.add("0.8.0");
  const unused = f.add("0.9.0");
  const cache = f.write("packages/csgclaw_desktop-0.9.0-full.nupkg");
  await f.store("0.10.0").schedule("0.11.0", true);
  const running = f.store(undefined, async (paths) => {
    if (paths.includes(path.dirname(busy))) throw new Error("busy");
  });
  await assert.rejects(running.afterStartup(), /busy/);
  assert.ok(fs.existsSync(busy));
  assert.ok(fs.existsSync(f.previous));
  assert.equal(fs.existsSync(unused), false);
  assert.equal(fs.existsSync(cache), false);
  await f.store().afterStartup();
  assert.equal(fs.existsSync(busy), false);
  assert.ok(fs.existsSync(f.previous));
});

test("cleans packages separately while preserving the local feed, partial files and newer releases", async (t) => {
  const f = fixture(t);
  const unused = f.write("packages/csgclaw_desktop-0.10.0-full.nupkg");
  const future = f.write("packages/csgclaw_desktop-0.12.0-full.nupkg");
  const partial = f.write(
    "profile/desktop-updates/CSGClaw-beta-0.12.0-beta.2-x64.exe.part",
  );
  const unknown = f.write("packages/other.nupkg");
  const storage = f.store();
  assert.deepEqual(await storage.inspect(), {
    currentBytes: 8,
    versions: [{ version: "0.10.0", bytes: 8 }],
    cacheBytes: 8,
    reservedBytes: 8,
  });
  await storage.clean("cache");
  assert.equal(fs.existsSync(unused), false);
  assert.equal(fs.existsSync(f.installer), false);
  for (const file of [
    f.previous,
    f.current,
    f.index,
    f.required,
    unknown,
    partial,
    future,
  ])
    assert.ok(fs.existsSync(file));
});

test("skips junctions and unrelated content, fails closed on a locked version or missing index, and allows retry", async (t) => {
  const f = fixture(t);
  const data = f.write("app-0.8.0/user.txt");
  fs.symlinkSync(
    path.dirname(f.current),
    path.join(f.root, "app-0.9.0"),
    "junction",
  );
  await assert.rejects(
    f
      .store(undefined, async () => {
        throw new Error("busy");
      })
      .clean("versions"),
    /busy/,
  );
  assert.ok(fs.existsSync(f.previous));
  await f.store().clean("versions");
  assert.equal(fs.existsSync(f.previous), false);
  for (const file of [f.current, f.staged, data, f.installer])
    assert.ok(fs.existsSync(file));
  fs.unlinkSync(f.index);
  await assert.rejects(f.store().clean("cache"), /index/);
  assert.ok(fs.existsSync(f.installer));
});

test("estimates the running version after staging but refuses to clean against a changed index", async (t) => {
  const f = fixture(t);
  fs.writeFileSync(
    f.index,
    "a".repeat(40) + " csgclaw_desktop-0.12.0-full.nupkg 4",
  );
  assert.equal((await f.store().inspect()).currentBytes, 8);
  await assert.rejects(f.store().clean("versions"), /changed/);
  assert.ok(fs.existsSync(f.previous));
});

test("orders Squirrel beta suffixes numerically and keeps indexed older packages", async (t) => {
  const f = fixture(t);
  const oldBeta = f.add("0.11.0-beta9");
  const newBeta = f.add("0.11.0-beta11");
  const running = f.add("0.11.0-beta10");
  const pkg = "csgclaw_desktop-0.11.0-beta10-full.nupkg";
  const previous = "csgclaw_desktop-0.10.0-full.nupkg";
  f.write("packages/" + pkg);
  const required = f.write("packages/" + previous);
  fs.writeFileSync(
    f.index,
    [pkg, previous]
      .map((file) => "a".repeat(40) + " " + file + " 4")
      .join("\n"),
  );
  const storage = f.store("0.11.0-beta.10");
  await storage.clean("versions");
  await storage.clean("cache");
  assert.equal(fs.existsSync(oldBeta), false);
  for (const file of [running, newBeta, required, f.current])
    assert.ok(fs.existsSync(file));
});

test("retries an opted-out version after the previous process exits", async (t) => {
  const f = fixture(t);
  await f.store("0.10.0").schedule("0.11.0", false);
  const active = f.store(undefined, async () => {
    throw new Error("busy");
  });
  await assert.rejects(active.afterStartup(), /busy/);
  assert.ok(fs.existsSync(f.previous));
  await f.store().afterStartup();
  assert.equal(fs.existsSync(f.previous), false);
  assert.ok(fs.existsSync(f.current));
});

test("an unwritable cleanup marker does not block installing a downloaded update", async (t) => {
  const f = fixture(t);
  f.write("Update.exe");
  const steps: string[] = [];
  const diagnostics: string[] = [];
  const autoUpdater = Object.assign(new EventEmitter(), {
    setFeedURL() {},
    checkForUpdates() {
      autoUpdater.emit("update-downloaded");
    },
    quitAndInstall() {
      steps.push("install");
    },
  });
  const electron = {
    app: {
      isPackaged: true,
      getVersion: () => "0.11.0",
      getPath: () => path.join(f.root, "profile"),
    },
    autoUpdater,
    net: {
      fetch: async () => ({
        ok: true,
        json: async () => ({
          schema_version: 1,
          channel: "release",
          latest: "0.12.0",
          versions: { "0.12.0": {} },
        }),
      }),
    },
  };
  const loaded = { exports: {} as { DesktopUpdater: typeof DesktopUpdater } };
  const filename = path.join(__dirname, "updater.js");
  runInNewContext(
    fs.readFileSync(filename, "utf8"),
    {
      exports: loaded.exports,
      module: loaded,
      require(id: string) {
        if (id === "electron") return electron;
        if (id === "./desktopLogger")
          return {
            logDesktopInfo() {},
            logDesktopError(event: string) {
              diagnostics.push(event);
            },
          };
        return require(id);
      },
      process: {
        platform: "win32",
        arch: "x64",
        execPath: f.current,
        argv: [],
        env: {},
      },
      URL,
    },
    { filename },
  );
  const updater = new loaded.exports.DesktopUpdater(
    () => {},
    async () => {
      steps.push("shutdown");
    },
    () => {
      steps.push("notify");
      throw new Error("notifications unavailable");
    },
  );
  await updater.checkForUpdates();
  assert.equal(updater.currentStatus().state, "downloaded");
  fs.mkdirSync(path.join(f.root, "profile", "desktop-update-cleanup.json"));
  await updater.installDownloadedUpdate(false);
  assert.deepEqual(steps, ["notify", "shutdown", "install"]);
  assert.equal(updater.currentStatus().state, "downloaded");
  assert.deepEqual(diagnostics, [
    "desktop-update-cleanup-schedule-failed",
    "desktop-update-cleanup-notice-failed",
  ]);
});

test("a partial removal remains visible and retries without touching an unrelated replacement", async (t) => {
  const f = fixture(t);
  f.write("app-0.10.0/locked.dll", "locked");
  await f.store("0.10.0").schedule("0.11.0", false);
  let retired = "";
  const remove = t.mock.method(
    fs.promises,
    "rm",
    async (file: string, options?: { recursive?: boolean }) => {
      if (!options?.recursive) throw new Error("unexpected removal");
      retired = file;
      fs.unlinkSync(path.join(file, "CSGClaw.exe"));
      fs.unlinkSync(path.join(file, "resources", "app.asar"));
      throw new Error("locked file");
    },
  );
  await assert.rejects(f.store().afterStartup(), /locked file/);
  remove.mock.restore();
  assert.ok(fs.existsSync(path.join(retired, "locked.dll")));
  const replacement = f.write("app-0.10.0/notes.txt", "unrelated");
  assert.deepEqual((await f.store().inspect()).versions, [
    { version: "0.10.0", bytes: 6 },
  ]);
  await f.store().afterStartup();
  assert.deepEqual((await f.store().inspect()).versions, []);
  assert.equal(fs.existsSync(retired), false);
  assert.ok(fs.existsSync(replacement));
  assert.ok(fs.existsSync(f.current));
  assert.ok(fs.existsSync(f.staged));
});

test("manual cleanup ignores lookalikes, junctions and current or newer pending directories", async (t) => {
  const f = fixture(t);
  const prefix = ".csgclaw-removing-" + "a".repeat(32) + "-";
  const protectedFiles = [
    f.write(".csgclaw-removing-other-0.8.0/notes.txt"),
    f.write(prefix + "invalid/notes.txt"),
    f.write(prefix + "0.11.0/current.dll"),
    f.write(prefix + "0.12.0/new.dll"),
  ];
  const link = path.join(f.root, prefix + "0.9.0");
  fs.symlinkSync(path.dirname(f.current), link, "junction");
  const pending = f.write(prefix + "0.8.0/old.dll");
  await f.store().clean("versions");
  assert.equal(fs.existsSync(pending), false);
  for (const file of [link, f.current, ...protectedFiles])
    assert.ok(fs.existsSync(file));
});
