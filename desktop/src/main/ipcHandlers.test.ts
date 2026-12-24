import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { DesktopIPC } from "../shared/desktopBridge.types";
import { driveUploadSource } from "./driveUploadSources";
import type { registerIPCHandlers } from "./ipcHandlers";

function createHarness(response = 0, downloads = "") {
  const handlers = new Map<string, (...args: unknown[]) => unknown>();
  const opened: string[] = [];
  const cleanup: string[] = [];
  const retention: boolean[] = [];
  const locales: string[] = [];
  let rendererReadyCalls = 0;
  const confirmations: unknown[] = [];
  const origin = "http://127.0.0.1:18080";
  const frame = { url: origin + "/" };
  const contents = {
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
    app: { getPath: (key: string) => { assert.equal(key, "downloads"); return downloads; } },
    ipcMain: {
      handle: (channel: string, handler: (...args: unknown[]) => unknown) =>
        handlers.set(channel, handler),
      removeHandler: (channel: string) => handlers.delete(channel),
    },
    shell: {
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
  return { invoke, invokeChannel, cleanup, retention, opened, confirmations, locales, contents, rendererReadyCalls: () => rendererReadyCalls };
}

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
  const { invokeChannel, contents } = createHarness(0, folder);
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
  await first;
  assert.equal(fs.readFileSync(path.join(folder, filename), "utf8"), "original");
  assert.equal(fs.readFileSync(path.join(folder, "notes (1).md"), "utf8"), "new");
  const second = save();
  await invokeChannel(DesktopIPC.driveDownload, { action: "cancel", url });
  await assert.rejects(second, /cancelled/);
  assert.equal(contents.session.listenerCount("will-download"), 0);
  assert.deepEqual(fs.readdirSync(folder).sort(), ["notes (1).md", filename]);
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
  for (const purpose of ["github-connector", "gitlab-connector"]) {
    await assert.rejects(
      invoke({ purpose, url: "http://github.com/login" }),
      /HTTPS URL/,
    );
  }
  await assert.rejects(
    invoke({ purpose: "github-connector", url: "https://other.example/login" }),
    /must use github.com/,
  );
  await invoke({
    purpose: "github-connector",
    url: "https://github.com/login/oauth/authorize",
  });
  assert.deepEqual(opened, ["https://github.com/login/oauth/authorize"]);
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
  assert.equal(fs.readFileSync(file,"utf8"), "changed");
  const { invokeChannel } = createHarness();
  await assert.rejects(invokeChannel(DesktopIPC.driveUploadSource, range, {}), /sender was rejected/);
});
