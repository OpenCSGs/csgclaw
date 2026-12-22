import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import path from "node:path";
import { setImmediate } from "node:timers/promises";
import test from "node:test";
import { runInNewContext } from "node:vm";
import type { WindowManager } from "./windowManager";

function createHarness(loadError?: Error) {
  const windows: TestWindow[] = [];
  const failures: Error[] = [];

  class TestWindow extends EventEmitter {
    readonly webContents = new EventEmitter();
    destroyed = false;
    minimized = false;
    visible = false;
    focused = false;
    url = "";

    constructor() {
      super();
      windows.push(this);
    }

    isDestroyed() {
      return this.destroyed;
    }
    isMinimized() {
      return this.minimized;
    }
    restore() {
      this.minimized = false;
    }
    show() {
      this.visible = true;
    }
    hide() {
      this.visible = false;
    }
    focus() {
      this.focused = true;
    }
    destroy() {
      this.destroyed = true;
      this.emit("closed");
    }
    async loadURL(url: string) {
      if (loadError) throw loadError;
      this.url = url;
      this.emit("ready-to-show");
    }
  }

  const stubs: Record<string, unknown> = {
    electron: {
      BrowserWindow: TestWindow,
      nativeTheme: { shouldUseDarkColors: false },
      session: {
        fromPartition: () => ({
          webRequest: { onBeforeSendHeaders() {} },
          setPermissionRequestHandler() {},
          setPermissionCheckHandler() {},
        }),
      },
    },
    "./platform": {
      isWindowsDesktop: true,
      windowsAppIconPath: () => "csgclaw.ico",
    },
    "./windowChrome": {
      installWindowChrome() {},
      windowChromeOptions: () => ({}),
    },
    "./nativeBrowser": { NativeBrowserManager: class {} },
    "./navigationPolicy": { installNavigationPolicy() {} },
  };
  const loaded = { exports: {} as { WindowManager: typeof WindowManager } };
  const filename = path.join(__dirname, "windowManager.js");
  runInNewContext(
    fs.readFileSync(filename, "utf8"),
    {
      exports: loaded.exports,
      module: loaded,
      require: (id: string) => stubs[id] ?? require(id),
      __dirname,
      process: { platform: "win32", env: {} },
      URL,
    },
    { filename },
  );
  const manager = new loaded.exports.WindowManager({
    shouldQuit: () => false,
    onLoadFailure: (error) => failures.push(error),
  });
  return { manager, windows, failures };
}

test("activation during startup focuses one local loading view until the backend connects", async () => {
  const { manager, windows, failures } = createHarness();

  manager.showStartup("zh-CN");
  manager.showStartup("zh-CN");
  assert.equal(manager.browser, null);
  manager.showAndFocus();
  manager.showAndFocus();
  await setImmediate();

  assert.deepEqual(failures, []);
  assert.equal(windows.length, 1);
  assert.equal(windows[0]?.focused, true);
  assert.match(decodeURIComponent(windows[0]!.url), /正在启动 CSGClaw/);
  assert.doesNotMatch(windows[0]!.url, /test-session-token/);

  manager.setConnection("http://127.0.0.1:18080", "test-session-token");
  await manager.open();

  assert.equal(windows.length, 1);
  assert.ok(manager.browser);
  assert.equal(windows[0]?.url, "http://127.0.0.1:18080/");
  assert.equal(windows[0]?.visible, true);
  assert.deepEqual(failures, []);
});

test("activation restores the window and reopens it after destruction", async () => {
  const { manager, windows, failures } = createHarness();
  manager.setConnection("http://127.0.0.1:18080", "test-session-token");
  await manager.open();
  const window = windows[0]!;
  window.minimized = true;
  window.hide();

  manager.showAndFocus();
  assert.equal(windows.length, 1);
  assert.equal(window.minimized, false);
  assert.equal(window.visible, true);
  assert.equal(window.focused, true);

  manager.destroy();
  manager.showAndFocus();
  await setImmediate();
  assert.equal(windows.length, 2);
  assert.equal(windows[1]?.visible, true);
  assert.deepEqual(failures, []);
});

test("opening a window still requires a backend connection", async () => {
  const { manager } = createHarness();
  await assert.rejects(manager.open(), {
    message: "Desktop backend connection is not configured.",
  });
});

test("window load failures reach the recovery handler after connection", async () => {
  const loadError = new Error("backend page failed to load");
  const { manager, failures } = createHarness(loadError);
  manager.setConnection("http://127.0.0.1:18080", "test-session-token");

  manager.showAndFocus();
  await setImmediate();

  assert.deepEqual(failures, [loadError]);
});

test("startup renderer failures do not trigger backend recovery", async () => {
  for (const event of ["render-process-gone", "did-fail-load"]) {
    const { manager, windows, failures } = createHarness();
    manager.showStartup("en");
    const startup = windows[0]!;
    if (event === "render-process-gone") {
      startup.webContents.emit(event, {}, { reason: "crashed", exitCode: 1 });
    } else {
      startup.webContents.emit(event, {}, -2, "failed", startup.url, true);
    }
    assert.deepEqual(failures, []);
    assert.equal(manager.browser, null);
    manager.setConnection("http://127.0.0.1:18080", "token");
    await manager.open();
    assert.equal(windows.at(-1)?.url, "http://127.0.0.1:18080/");
    assert.ok(manager.browser);
    if (event === "render-process-gone") assert.equal(windows.length, 2);
    windows.at(-1)!.webContents.emit("render-process-gone", {}, { reason: "crashed", exitCode: 2 });
    assert.equal(failures.length, 1);
  }
});
