import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { DesktopIPC } from "../shared/desktopBridge.types";
import { driveDownloadDirectory } from "./driveDownloads";
import { driveUploadSource } from "./driveUploadSources";
import type { registerIPCHandlers } from "./ipcHandlers";

function createHarness(response = 0, downloads = "") {
  const handlers = new Map<string, (...args: unknown[]) => unknown>();
  const opened: string[] = [];
  const revealed: string[] = [];
  const cleanup: string[] = [];
  const retention: boolean[] = [];
  const locales: string[] = [];
  let rendererReadyCalls = 0;
  const confirmations: unknown[] = [];
  const origin = "http://127.0.0.1:18080";
  const frame = { url: origin + "/" };
  const contents = {
    id: 1,
    mainFrame: frame,
    isDestroyed: () => false,
    session: new EventEmitter(),
    downloadURL: (_url: string) => {},
  };
  const window = {
    webContents: contents,
    isDestroyed: () => false,
    blur: () => {},
    focus: () => {},
  };
  const electron = {
    app: { getPath: (key: string) => { assert.ok(key === "downloads" || key === "userData"); return downloads; } },
    ipcMain: {
      handle: (channel: string, handler: (...args: unknown[]) => unknown) =>
        handlers.set(channel, handler),
      removeHandler: (channel: string) => handlers.delete(channel),
    },
    shell: {
      showItemInFolder: (target: string) => revealed.push(target),
      openExternal: async (url: string) => {
        opened.push(url);
      },
    },
    dialog: {
      showMessageBox: async (_window: unknown, options: unknown) => {
        confirmations.push(options);
        return { response };
      },
    },
  };
  // Load the production handler with only the native Electron APIs replaced.
  const loaded = {
    exports: {} as { registerIPCHandlers: typeof registerIPCHandlers },
  };
  const filename = path.join(__dirname, "ipcHandlers.js");
  runInNewContext(
    fs.readFileSync(filename, "utf8"),
    {
      exports: loaded.exports,
      module: loaded,
      require: (id: string) => (id === "electron" ? electron : require(id)),
      URL,
    },
    { filename },
  );
  loaded.exports.registerIPCHandlers(
    () => window as never,
    () => origin,
    {} as never,
    {
      cleanUpdateStorage: async (kind: string) => { cleanup.push(kind); },
      installDownloadedUpdate: async (keep: boolean) => { retention.push(keep); },
    } as never,
    async () => {},
    () => {},
    () => {},
    (locale) => locales.push(locale),
    () => "en",
    () => { rendererReadyCalls++; },
  );
  const event = { sender: contents, senderFrame: frame };
  const invokeChannel = async (
    channel: string,
    input?: unknown,
    sender: unknown = event,
  ) => handlers.get(channel)!(sender, input);
  const invoke = async (input: unknown, sender: unknown = event) =>
    invokeChannel(DesktopIPC.openOAuth, input, sender);
  return { invoke, invokeChannel, cleanup, retention, opened, revealed, confirmations, locales, contents, rendererReadyCalls: () => rendererReadyCalls };
}

test("Drive honors the system Downloads path when an isolated macOS profile redirects the default", (t) => {
  const previous = process.env.CFFIXED_USER_HOME;
  t.after(() => {
    if (previous === undefined) delete process.env.CFFIXED_USER_HOME;
    else process.env.CFFIXED_USER_HOME = previous;
  });
  const profile = path.join(os.tmpdir(), "isolated-home");
  const downloads = path.join(profile, "Downloads");
  const custom = path.join(profile, "custom");
  delete process.env.CFFIXED_USER_HOME;
  assert.equal(driveDownloadDirectory(downloads), downloads);
  process.env.CFFIXED_USER_HOME = profile;
  assert.equal(driveDownloadDirectory(custom), custom);
  assert.equal(driveDownloadDirectory(downloads),
    process.platform === "darwin" ? path.join(os.userInfo().homedir, "Downloads") : downloads);
});

test("Drive saves are restricted to the trusted window's blobs and plain filenames", async () => {
  const { invokeChannel } = createHarness();
  const url = "blob:http://127.0.0.1:18080/01234567-1234-1234-1234-012345678901";
  const input = { action: "save", url, filename: "notes.md" };
  const channel = DesktopIPC.driveDownload;
  await assert.rejects(invokeChannel(channel, input, {}), /sender was rejected/);
  await assert.rejects(invokeChannel(channel, { ...input, url: url.replace("18080", "80") }), /URL/);
  for (const filename of ["../notes.md", "..\\notes.md", "C:notes", ".", ""]) {
    await assert.rejects(invokeChannel(channel, { ...input, filename }), /filename/);
  }
});

test("Drive saves wait for completion, preserve existing files and discard canceled data", async (t) => {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), "drive-download-"));
  t.after(() => fs.rmSync(folder, { recursive: true, force: true }));
  const { invokeChannel, contents, revealed } = createHarness(0, folder);
  const url = "blob:http://127.0.0.1:18080/01234567-1234-1234-1234-012345678901";
  const filename = "notes.md";
  const save = () => invokeChannel(DesktopIPC.driveDownload, { action: "save", url, filename });
  const item = Object.assign(new EventEmitter(), {
    getURL: () => url,
    setSavePath: (target: string) => fs.writeFileSync(target, "new"),
    cancel: () => item.emit("done", {}, "cancelled"),
  });
  contents.downloadURL = (requested) => {
    assert.equal(requested, url);
    contents.session.emit("will-download", {}, item, contents);
  };
  fs.writeFileSync(path.join(folder, filename), "original");
  const first = save();
  assert.equal(fs.existsSync(path.join(folder, "notes (1).md")), false);
  item.emit("done", {}, "completed");
  const saved = await first;
  assert.ok(saved && typeof saved === "object" && "id" in saved);
  assert.deepEqual(saved, { id: saved.id, filename: "notes (1).md" });
  const reveal = { action: "reveal", id: saved.id };
  const channel = DesktopIPC.driveDownload;
  await assert.rejects(invokeChannel(channel, reveal, {}), /sender was rejected/);
  await assert.rejects(invokeChannel(channel, { ...reveal, id: path.join(folder, filename) }), /Unknown/);
  await invokeChannel(channel, reveal);
  assert.deepEqual(revealed, [path.join(folder, "notes (1).md")]);
  await invokeChannel(channel, { action: "forget", id: saved.id });
  await assert.rejects(invokeChannel(channel, reveal), /Unknown/);
  assert.equal(fs.readFileSync(path.join(folder, filename), "utf8"), "original");
  assert.equal(fs.readFileSync(path.join(folder, "notes (1).md"), "utf8"), "new");
  const second = save();
  await invokeChannel(DesktopIPC.driveDownload, { action: "cancel", url });
  await assert.rejects(second, /cancelled/);
  assert.equal(contents.session.listenerCount("will-download"), 0);
  assert.deepEqual(fs.readdirSync(folder).sort(), ["notes (1).md", filename]);
});

test("Drive reveals a completed ZIP only while the saved file is present", async (t) => {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), "drive-archive-"));
  t.after(() => fs.rmSync(folder, { recursive: true, force: true }));
  const { invokeChannel, contents, revealed } = createHarness(0, folder);
  const url = "blob:http://127.0.0.1:18080/01234567-1234-1234-1234-012345678901";
  const filename = "Project.zip";
  const target = path.join(folder, filename);
  contents.downloadURL = () => {
    const item = Object.assign(new EventEmitter(), {
      getURL: () => url,
      setSavePath: (partial: string) => fs.writeFileSync(partial, "archive"),
    });
    contents.session.emit("will-download", {}, item, contents);
    item.emit("done", {}, "completed");
  };
  const channel = DesktopIPC.driveDownload;
  const saved = await invokeChannel(channel, { action: "save", url, filename });
  assert.ok(saved && typeof saved === "object" && "id" in saved);
  const reveal = { action: "reveal", id: saved.id };
  contents.id++;
  await assert.rejects(invokeChannel(channel, reveal), /Unknown/);
  contents.id--;
  await invokeChannel(channel, reveal);
  fs.unlinkSync(target);
  await assert.rejects(invokeChannel(channel, reveal), /unavailable/);
  fs.mkdirSync(target);
  await assert.rejects(invokeChannel(channel, reveal), /unavailable/);
  assert.deepEqual(revealed, [target]);
});

test("locale IPC accepts supported locales only from the trusted main frame", async () => {
  const { invokeChannel, locales } = createHarness();

  await invokeChannel(DesktopIPC.setLocale, "zh");
  await invokeChannel(DesktopIPC.setLocale, "en");
  await assert.rejects(invokeChannel(DesktopIPC.setLocale, "fr"), /Unsupported desktop locale/);
  await assert.rejects(invokeChannel(DesktopIPC.setLocale, "zh", {}), /sender was rejected/);
  assert.deepEqual(locales, ["zh", "en"]);
});

test("focus recovery IPC accepts only the trusted main frame", async () => {
  const { invokeChannel } = createHarness();

  await assert.doesNotReject(invokeChannel(DesktopIPC.restoreFocusAfterDialog));
  await assert.rejects(
    invokeChannel(DesktopIPC.restoreFocusAfterDialog, undefined, {}),
    /sender was rejected/,
  );
});

test("OpenCSG HTTP login reaches the browser after custom-site confirmation", async () => {
  const { invoke, opened, confirmations } = createHarness();
  const url =
    "http://aihub.isse.cast/login?return_to=http%3A%2F%2F127.0.0.1%3A18080";
  assert.equal(
    ((await invoke({ purpose: "opencsg-auth", url })) as { opened: boolean })
      .opened,
    true,
  );
  assert.deepEqual(opened, [url]);
  assert.equal(confirmations.length, 1);
});

test("OpenCSG HTTPS login remains supported", async () => {
  const { invoke, opened, confirmations } = createHarness();
  const url = "https://opencsg.com/login";
  await invoke({ purpose: "opencsg-auth", url });
  assert.deepEqual(opened, [url]);
  assert.equal(confirmations.length, 0);
});

test("canceling the HTTP custom-site confirmation does not open a browser", async () => {
  const { invoke, opened, confirmations } = createHarness(1);
  assert.equal(
    (
      (await invoke({
        purpose: "opencsg-auth",
        url: "http://private.example/login",
      })) as { opened: boolean }
    ).opened,
    false,
  );
  assert.equal(confirmations.length, 1);
  assert.deepEqual(opened, []);
});

test("OpenCSG rejects credentials, non-web URLs and untrusted IPC senders", async () => {
  const { invoke, opened, confirmations } = createHarness();
  for (const url of [
    "http://user:password@aihub.isse.cast/login",
    "https://user:password@opencsg.com/login",
    "javascript:alert(1)",
    "file:///etc/passwd",
    "csgclaw-cli://run",
    "/login",
  ]) {
    await assert.rejects(
      invoke({ purpose: "opencsg-auth", url }),
      /OAuth URL must/,
    );
  }
  await assert.rejects(
    invoke(
      { purpose: "opencsg-auth", url: "http://aihub.isse.cast/login" },
      {},
    ),
    /sender was rejected/,
  );
  assert.deepEqual(opened, []);
  assert.equal(confirmations.length, 0);
});

test("connector OAuth retains its HTTPS requirement and GitHub host validation", async () => {
  const { invoke, opened } = createHarness();
  for (const purpose of ["github-connector", "gitlab-connector", "kling-connector"]) {
    await assert.rejects(
      invoke({ purpose, url: "http://github.com/login" }),
      /HTTPS URL/,
    );
  }
  await assert.rejects(
    invoke({ purpose: "github-connector", url: "https://other.example/login" }),
    /must use github.com/,
  );
  await assert.rejects(
    invoke({ purpose: "kling-connector", url: "https://kling.ai/login" }),
    /must use klingai.com/,
  );
  await assert.rejects(
    invoke({ purpose: "kling-connector", url: "https://sub.klingai.com/login" }),
    /must use klingai.com/,
  );
  await invoke({
    purpose: "github-connector",
    url: "https://github.com/login/oauth/authorize",
  });
  await invoke({
    purpose: "kling-connector",
    url: "https://klingai.com/auth/authorize?client_id=example",
  });
  assert.deepEqual(opened, [
    "https://github.com/login/oauth/authorize",
    "https://klingai.com/auth/authorize?client_id=example",
  ]);
});

test("renderer readiness is accepted only from the trusted main frame", async () => {
  const { invokeChannel, rendererReadyCalls } = createHarness();

  await assert.rejects(invokeChannel(DesktopIPC.notifyRendererReady, undefined, {}), /sender was rejected/);
  assert.equal(rendererReadyCalls(), 0);
  await invokeChannel(DesktopIPC.notifyRendererReady);
  assert.equal(rendererReadyCalls(), 1);
});

test("only trusted update commands can opt out or clean fixed categories", async () => {
  const { invokeChannel, cleanup, retention } = createHarness();
  await assert.rejects(invokeChannel(DesktopIPC.cleanUpdateStorage, "versions", {}), /sender was rejected/);
  await assert.rejects(invokeChannel(DesktopIPC.cleanUpdateStorage, "../app-0.11.0"), /category/);
  await invokeChannel(DesktopIPC.cleanUpdateStorage, "cache");
  assert.deepEqual(cleanup, ["cache"]);
  for (const choice of [undefined, "false", true, false]) {
    await invokeChannel(DesktopIPC.installDownloadedUpdate, choice);
  }
  assert.deepEqual(retention, [true, true, true, false]);
});

test("Drive download ranges survive a desktop restart, verify every part and preserve duplicate files", async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "drive-parts-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const id = "0123456789abcdef".repeat(2);
  const channel = DesktopIPC.driveDownload;
  const first = new Uint8Array(8 * 1024 * 1024).fill(7);
  const last = new Uint8Array([9, 4]);
  const write = { action: "write", id, offset: 0, bytes: first.buffer };
  const one = createHarness(0, dir);
  await assert.rejects(one.invokeChannel(channel, { ...write, id: "../file" }));
  await assert.rejects(one.invokeChannel(channel, { ...write, offset: -1 }));
  await one.invokeChannel(channel, write);
  const next = createHarness(0, dir);
  const invoke = (request: unknown) => next.invokeChannel(channel, request);
  const target = path.join(dir, "demo.bin");
  fs.writeFileSync(target, "original");
  const partial = path.join(dir, "drive-downloads", id + ".part");
  fs.appendFileSync(partial, "unconfirmed bytes");
  await invoke({ action: "write", id, offset: first.length, bytes: last.buffer });
  const hashes = [first, last].map(bytes => createHash("sha256").update(bytes).digest("hex"));
  const publish = { action: "publish", id, size: first.length + last.length, filename: "demo.bin", hashes };
  await assert.rejects(invoke({ ...publish, filename: "../outside" }));
  assert.equal(await invoke({ ...publish, hashes: [hashes[0], "bad"] }), "invalid");
  const receipt = await invoke(publish) as { id: string; filename: string };
  assert.equal(receipt.filename, "demo (1).bin");
  const saved = path.join(dir, receipt.filename);
  assert.deepEqual(fs.readFileSync(saved), Buffer.concat([first, last]));
  assert.equal(fs.readFileSync(target, "utf8"), "original");
  assert.equal(fs.existsSync(partial), false);
  await invoke({ action: "reveal", id: receipt.id });
  assert.deepEqual(next.revealed, [saved]);
  await invoke({ ...write, bytes: last.buffer });
  await invoke({ action: "discard", id });
  assert.equal(fs.existsSync(partial), false);
  assert.equal(fs.existsSync(saved), true);
});

test("Drive resumes a paused range at the exact prefix and checks the stored part lengths", async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "drive-prefix-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const id = "0123456789abcdef".repeat(2);
  const first = new Uint8Array(65536).fill(8);
  const tail = new Uint8Array([1, 2, 3]);
  const channel = DesktopIPC.driveDownload;
  await createHarness(0, dir).invokeChannel(channel, { action: "write", id, offset: 0, bytes: first.buffer });
  const next = createHarness(0, dir);
  const invoke = (request: unknown) => next.invokeChannel(channel, request);
  await invoke({ action: "write", id, offset: first.length, bytes: tail.buffer });
  const hashes = [first, tail].map(bytes => createHash("sha256").update(bytes).digest("hex"));
  const publish = { action: "publish", id, size: first.length + tail.length, filename: "range.bin", hashes };
  for (const lengths of [[first.length], [0, 3], [first.length, 2], [first.length, 4], [65535, 4]]) {
    assert.equal(await invoke({ ...publish, lengths }), "invalid");
  }
  await invoke({ ...publish, lengths: [first.length, tail.length] });
  assert.deepEqual(fs.readFileSync(path.join(dir, publish.filename)), Buffer.concat([first, tail]));
});

test("Drive restores only a selected, unchanged file and forgets it on completion", async (t) => {
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), "drive-source-"));
  t.after(() => fs.rmSync(profile, { recursive: true, force: true }));
  const file = path.join(profile, "demo.bin");
  const offset = 8 * 1024 * 1024;
  fs.writeFileSync(file, Buffer.concat([Buffer.alloc(offset), Buffer.from("end")]));
  const stat = fs.statSync(file);
  const remember = { action: "remember" as const, path: file, size: stat.size, modified: Math.trunc(stat.mtimeMs) };
  const id = await driveUploadSource(profile, remember);
  assert.ok(typeof id === "string" && !id.includes(file));
  const range = { action: "read" as const, id, offset };
  const bytes = await driveUploadSource(profile, range);
  assert.ok(bytes instanceof ArrayBuffer);
  assert.equal(Buffer.from(bytes).toString(), "end");
  await assert.rejects(driveUploadSource(profile, { ...range, id: "../demo.bin" }));
  await assert.rejects(driveUploadSource(profile, { ...range, offset: -1 }));
  await assert.rejects(driveUploadSource(profile, { ...remember, modified: 0 }));
  fs.writeFileSync(file, "changed");
  await assert.rejects(driveUploadSource(profile, range), /changed/);
  await driveUploadSource(profile, { action: "forget", id });
  await assert.rejects(driveUploadSource(profile, range));
  assert.equal(fs.readFileSync(file, "utf8"), "changed");
  const { invokeChannel } = createHarness();
  await assert.rejects(invokeChannel(DesktopIPC.driveUploadSource, range, {}), /sender was rejected/);
});
