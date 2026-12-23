import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { runInNewContext } from "node:vm";
import type { NativeBrowserManager } from "./nativeBrowser";

type FakeSession = EventEmitter & {
  partition: string;
  proxyConfigs: Array<Record<string, unknown>>;
  cleared: { storage: number; cache: number; auth: number };
  beforeRequestHandler: ((details: { url: string }, cb: (res: { cancel: boolean }) => void) => void) | null;
  webRequest: {
    onBeforeRequest: (handler: ((details: { url: string }, cb: (res: { cancel: boolean }) => void) => void) | null) => void;
  };
  setPermissionRequestHandler: () => void;
  setPermissionCheckHandler: () => void;
  setDevicePermissionHandler: () => void;
  setDisplayMediaRequestHandler: () => void;
  setProxy: (config: Record<string, unknown>) => Promise<void>;
  clearStorageData: () => Promise<void>;
  clearCache: () => Promise<void>;
  clearAuthCache: () => Promise<void>;
};

type FakeView = {
  options: { webPreferences: Record<string, unknown> };
  bounds: { x: number; y: number; width: number; height: number };
  visible: boolean;
  webContents: EventEmitter & {
    id: number;
    session: FakeSession;
    url: string;
    destroyed: boolean;
    reloaded: number;
    webrtcPolicy: string;
    cdpCalls: Array<{ method: string; params: Record<string, unknown> }>;
    debugger: {
      attached: boolean;
      attach: (version: string) => void;
      detach: () => void;
      isAttached: () => boolean;
      sendCommand: (method: string, params?: Record<string, unknown>) => Promise<unknown>;
    };
    navigationHistory: {
      entries: Array<{ url: string }>;
      activeIndex: number;
      getActiveIndex: () => number;
      length: () => number;
      goToIndex: () => void;
      getEntryAtIndex: (index: number) => { url: string } | undefined;
      removeEntryAtIndex: (index: number) => boolean;
    };
    isDestroyed: () => boolean;
    isLoading: () => boolean;
    getURL: () => string;
    loadURL: (url: string) => Promise<void>;
    reload: () => void;
    capturePage: () => Promise<{ toPNG: () => Buffer }>;
    setAudioMuted: () => void;
    windowOpenHandler: ((details: { url: string }) => { action: "allow" | "deny" }) | null;
    setWindowOpenHandler: (handler: (details: { url: string }) => { action: "allow" | "deny" }) => void;
    setWebRTCIPHandlingPolicy: (policy: string) => void;
    executeJavaScript: () => Promise<void>;
    send: () => void;
    close: () => void;
  };
  setVisible: (visible: boolean) => void;
  setBounds: (bounds: { x: number; y: number; width: number; height: number }) => void;
  getBounds: () => { x: number; y: number; width: number; height: number };
};

function createHarness(options: { windowVisible?: boolean } = {}) {
  const sessions = new Map<string, FakeSession>();
  const views: FakeView[] = [];
  const published: Array<Record<string, unknown>> = [];
  let nextContentsID = 1;

  function makeSession(partition: string): FakeSession {
    const existing = sessions.get(partition);
    if (existing) return existing;
    const emitter = new EventEmitter() as FakeSession;
    emitter.partition = partition;
    emitter.proxyConfigs = [];
    emitter.cleared = { storage: 0, cache: 0, auth: 0 };
    emitter.beforeRequestHandler = null;
    emitter.webRequest = {
      onBeforeRequest: (handler) => {
        emitter.beforeRequestHandler = handler;
      },
    };
    emitter.setPermissionRequestHandler = () => {};
    emitter.setPermissionCheckHandler = () => {};
    emitter.setDevicePermissionHandler = () => {};
    emitter.setDisplayMediaRequestHandler = () => {};
    emitter.setProxy = async (config) => {
      emitter.proxyConfigs.push({ ...config });
    };
    emitter.clearStorageData = async () => {
      emitter.cleared.storage += 1;
    };
    emitter.clearCache = async () => {
      emitter.cleared.cache += 1;
    };
    emitter.clearAuthCache = async () => {
      emitter.cleared.auth += 1;
    };
    sessions.set(partition, emitter);
    return emitter;
  }

  class TestWebContentsView implements FakeView {
    bounds = { x: 0, y: 0, width: 0, height: 0 };
    visible = false;
    readonly webContents: FakeView["webContents"];

    constructor(readonly options: { webPreferences: Record<string, unknown> }) {
      const contents = new EventEmitter() as FakeView["webContents"];
      contents.id = nextContentsID++;
      contents.session = options.webPreferences.session as FakeSession;
      contents.url = "";
      contents.destroyed = false;
      contents.reloaded = 0;
      contents.webrtcPolicy = "";
      contents.cdpCalls = [];
      contents.debugger = {
        attached: false,
        attach: () => {
          contents.debugger.attached = true;
        },
        detach: () => {
          contents.debugger.attached = false;
        },
        isAttached: () => contents.debugger.attached,
        sendCommand: async (method, params = {}) => {
          contents.cdpCalls.push({ method, params });
          return {};
        },
      };
      contents.navigationHistory = {
        entries: [{ url: "about:blank" }, { url: "https://example.org/" }],
        activeIndex: 1,
        getActiveIndex: () => contents.navigationHistory.activeIndex,
        length: () => contents.navigationHistory.entries.length,
        goToIndex: () => {},
        getEntryAtIndex: (index: number) => contents.navigationHistory.entries[index],
        removeEntryAtIndex: (index: number) => {
          if (index < 0 || index >= contents.navigationHistory.entries.length) return false;
          contents.navigationHistory.entries.splice(index, 1);
          if (contents.navigationHistory.activeIndex >= index) {
            contents.navigationHistory.activeIndex = Math.max(0, contents.navigationHistory.activeIndex - 1);
          }
          return true;
        },
      };
      contents.isDestroyed = () => contents.destroyed;
      contents.isLoading = () => false;
      contents.getURL = () => contents.url;
      contents.loadURL = async (url: string) => {
        contents.url = url;
      };
      contents.reload = () => {
        contents.reloaded += 1;
      };
      contents.capturePage = async () => ({ toPNG: () => Buffer.from([0x89, 0x50, 0x4e, 0x47]) });
      contents.setAudioMuted = () => {};
      contents.windowOpenHandler = null;
      contents.setWindowOpenHandler = (handler) => {
        contents.windowOpenHandler = handler;
      };
      contents.setWebRTCIPHandlingPolicy = (policy: string) => {
        contents.webrtcPolicy = policy;
      };
      contents.executeJavaScript = async () => {};
      contents.send = () => {};
      contents.close = () => {
        contents.destroyed = true;
      };
      this.webContents = contents;
      views.push(this);
    }

    setVisible(visible: boolean) {
      this.visible = visible;
    }
    setBounds(bounds: { x: number; y: number; width: number; height: number }) {
      this.bounds = { ...bounds };
    }
    getBounds() {
      return { ...this.bounds };
    }
  }

  const win = Object.assign(new EventEmitter(), {
    visible: options.windowVisible ?? true,
    destroyed: false,
    webContents: Object.assign(new EventEmitter(), {
      mainFrame: { url: "http://127.0.0.1:18080/" },
      isDestroyed: () => false,
      getZoomFactor: () => 1,
      send: (_channel: string, payload: Record<string, unknown>) => {
        published.push(payload);
      },
      focus: () => {},
    }),
    contentView: {
      children: [] as FakeView[],
      addChildView(view: FakeView) {
        this.children.push(view);
      },
      removeChildView(view: FakeView) {
        this.children = this.children.filter((v) => v !== view);
      },
    },
    isDestroyed() {
      return this.destroyed;
    },
    isVisible() {
      return this.visible;
    },
    getContentSize: () => [1280, 800],
  });

  const ipcMain = {
    handle: () => {},
    removeHandler: () => {},
    on: () => {},
    removeListener: () => {},
  };

  const stubs: Record<string, unknown> = {
    electron: {
      ipcMain,
      session: { fromPartition: makeSession },
      WebContentsView: TestWebContentsView,
    },
    "./desktopLogger": {
      logDesktopError: () => {},
      logDesktopInfo: () => {},
    },
  };

  const loaded = {
    exports: {} as { NativeBrowserManager: typeof NativeBrowserManager },
  };
  const filename = path.join(__dirname, "nativeBrowser.js");
  runInNewContext(
    fs.readFileSync(filename, "utf8"),
    {
      exports: loaded.exports,
      module: loaded,
      require: (id: string) => stubs[id] ?? require(id),
      __dirname,
      process,
      URL,
      setTimeout,
      clearTimeout,
    },
    { filename },
  );

  const manager = new loaded.exports.NativeBrowserManager(
    win as never,
    () => "http://127.0.0.1:18080",
  );
  return { manager, sessions, views, published, win };
}

test("Agent sessions get isolated ephemeral partitions with egress proxy and clean up on destroy", async () => {
  const { manager, sessions, views } = createHarness();
  await manager.ensureView("room-a-session", { proxyURL: "http://127.0.0.1:41001" });
  await manager.ensureView("room-b-session", { proxyURL: "http://127.0.0.1:41001" });

  assert.equal(views.length, 2);
  const sesA = views[0]!.webContents.session;
  const sesB = views[1]!.webContents.session;
  assert.equal(sesA.partition.startsWith("persist:"), false);
  assert.equal(sesB.partition.startsWith("persist:"), false);
  assert.notEqual(sesA.partition, "persist:csgclaw-browser");
  assert.notEqual(sesA.partition, sesB.partition);
  assert.deepEqual(sesA.proxyConfigs, [
    {
      mode: "fixed_servers",
      proxyRules: "http://127.0.0.1:41001",
      proxyBypassRules: "<-loopback>",
    },
  ]);
  assert.equal(views[0]!.webContents.webrtcPolicy, "disable_non_proxied_udp");
  // Ordinary Mode-1 browser session stays clean and unproxied.
  assert.deepEqual(sessions.get("persist:csgclaw-browser")?.proxyConfigs, []);

  // Closing and reopening the same id clears the old partition and allocates a fresh one.
  await manager.destroyView("room-a-session");
  assert.equal(sesA.cleared.storage, 1);
  assert.equal(sesA.cleared.cache, 1);
  assert.equal(sesA.cleared.auth, 1);
  assert.equal(sesA.beforeRequestHandler, null);

  await manager.ensureView("room-a-session", { proxyURL: "http://127.0.0.1:41001" });
  const sesReopened = views[2]!.webContents.session;
  assert.notEqual(sesReopened.partition, sesA.partition);
  manager.dispose();
});

test("Agent views reject direct renderer navigation IPC and block Ctrl/Cmd+R while locked", async () => {
  const { manager, views } = createHarness();
  await manager.ensureView("agent-1", { proxyURL: "http://127.0.0.1:41001" });
  await manager.setInputLock("agent-1", true);

  for (const request of [
    { id: "agent-1", action: "navigate" as const, url: "https://example.org/" },
    { id: "agent-1", action: "reload" as const },
    { id: "agent-1", action: "back" as const },
    { id: "agent-1", action: "forward" as const },
  ]) {
    await assert.rejects(
      manager.command(request),
      /Agent browser navigation requires active control/,
    );
  }

  const contents = views[0]!.webContents;
  let prevented = false;
  contents.emit(
    "before-input-event",
    { preventDefault: () => { prevented = true; } },
    { type: "keyDown", control: true, meta: false, key: "r" },
  );
  assert.equal(prevented, true);
  assert.equal(contents.reloaded, 0);

  // Unlocking (user takeover) allows Ctrl/Cmd+R inside the view again.
  await manager.setInputLock("agent-1", false);
  contents.emit(
    "before-input-event",
    { preventDefault: () => {} },
    { type: "keyDown", control: true, meta: false, key: "r" },
  );
  assert.equal(contents.reloaded, 1);
  manager.dispose();
});

test("Hidden Agent views emulate usable layout and clear emulation on visible sync", async () => {
  const { manager, views } = createHarness({ windowVisible: true });
  await manager.ensureView("agent-layout", { proxyURL: "http://127.0.0.1:41001" });
  const contents = views[0]!.webContents;

  // Before panel mounts, background emulation provides 1280x800 layout and focus.
  assert.ok(
    contents.cdpCalls.some(
      (call) =>
        call.method === "Emulation.setDeviceMetricsOverride" &&
        call.params.width === 1280 &&
        call.params.height === 800,
    ),
  );
  assert.ok(
    contents.cdpCalls.some(
      (call) =>
        call.method === "Emulation.setFocusEmulationEnabled" &&
        call.params.enabled === true,
    ),
  );

  // Negative click coordinates are rejected explicitly instead of succeeding silently.
  await assert.rejects(
    manager.execCDP("agent-layout", "CsgClaw.click", { x: -5, y: 10 }),
    /non-negative finite/,
  );

  // Visible sync clears background emulation so real panel dimensions take over.
  contents.cdpCalls.length = 0;
  await manager.command({
    id: "agent-layout",
    action: "sync",
    url: "https://example.org/",
    visible: true,
    bounds: { x: 400, y: 100, width: 850, height: 610 },
  });
  assert.ok(
    contents.cdpCalls.some(
      (call) => call.method === "Emulation.clearDeviceMetricsOverride",
    ),
  );
  assert.ok(
    contents.cdpCalls.some(
      (call) =>
        call.method === "Emulation.setFocusEmulationEnabled" &&
        call.params.enabled === false,
    ),
  );

  // Hiding the panel preserves 850x610 (never collapsing to 0x0) and re-arms emulation.
  contents.cdpCalls.length = 0;
  await manager.command({
    id: "agent-layout",
    action: "sync",
    url: "https://example.org/",
    visible: false,
    bounds: { x: 0, y: 0, width: 0, height: 0 },
  });
  assert.ok(
    contents.cdpCalls.some(
      (call) =>
        call.method === "Emulation.setDeviceMetricsOverride" &&
        call.params.width === 850 &&
        call.params.height === 610,
    ),
  );
  manager.dispose();
});

test("adoptOnly sync never creates a Mode-1 persistent view and host reload preserves Agent views", async () => {
  const { manager, views, win } = createHarness({ windowVisible: true });

  // Adopt-only sync for an unknown/closed Agent id must return null without
  // creating a Mode-1 persist:csgclaw-browser view.
  const missing = await manager.command({
    id: "closed-agent",
    action: "sync",
    url: "https://example.org/",
    visible: true,
    adoptOnly: true,
    bounds: { x: 0, y: 0, width: 800, height: 600 },
  });
  assert.equal(missing, null);
  assert.equal(views.length, 0);

  // Create one Mode-1 view and one Agent view, then simulate main-window reload.
  await manager.command({ id: "mode1-tab", action: "navigate", url: "https://example.org/user" });
  await manager.ensureView("agent-live", { proxyURL: "http://127.0.0.1:41001" });
  await manager.command({
    id: "agent-live",
    action: "sync",
    url: "https://example.org/agent",
    visible: true,
    adoptOnly: true,
    bounds: { x: 0, y: 0, width: 800, height: 600 },
  });
  assert.equal(views.length, 2);
  const mode1View = views[0]!;
  const agentView = views[1]!;

  win.webContents.emit("did-start-navigation", {}, "http://127.0.0.1:18080/", false, true);
  assert.equal(mode1View.webContents.destroyed, true);
  assert.equal(agentView.webContents.destroyed, false);
  assert.equal(agentView.visible, false);

  // First real navigation prunes the synthetic bootstrap about:blank entry.
  agentView.webContents.url = "https://example.org/agent";
  agentView.webContents.emit("did-navigate");
  assert.equal(agentView.webContents.navigationHistory.getActiveIndex(), 0);
  assert.deepEqual(agentView.webContents.navigationHistory.entries, [{ url: "https://example.org/" }]);

  manager.dispose();
});

test("hidden window full-page capture uses metrics override + capturePage without stalling CDP", async () => {
  const { manager, views } = createHarness({ windowVisible: false });
  await manager.ensureView("agent-hidden-full", { proxyURL: "http://127.0.0.1:41001" });
  const contents = views[0]!.webContents;
  contents.cdpCalls.length = 0;

  const result = (await manager.execCDP("agent-hidden-full", "Page.captureScreenshot", {
    format: "png",
    fromSurface: true,
    captureBeyondViewport: true,
    clip: { x: 0, y: 0, width: 1280, height: 2400, scale: 1 },
  })) as { data: string };

  assert.ok(result.data.length > 0);
  assert.ok(
    contents.cdpCalls.some(
      (call) =>
        call.method === "Emulation.setDeviceMetricsOverride" &&
        call.params.width === 1280 &&
        call.params.height === 2400,
    ),
  );
  // Restores default background layout after capture.
  const lastOverride = contents.cdpCalls
    .filter((call) => call.method === "Emulation.setDeviceMetricsOverride")
    .at(-1)?.params;
  assert.deepEqual(
    { ...lastOverride },
    { width: 1280, height: 800, deviceScaleFactor: 1, mobile: false },
  );
  assert.equal(
    contents.cdpCalls.some((call) => call.method === "Page.captureScreenshot"),
    false,
  );
  manager.dispose();
});

test("Agent views deny popups without forwarding popupURL while Mode-1 tabs preserve popup forwarding", async () => {
  const { manager, views, published } = createHarness({ windowVisible: true });

  // Visible Agent view (both locked and unlocked) must deny window.open and
  // never forward popupURL to the renderer.
  await manager.ensureView("agent-popup", { proxyURL: "http://127.0.0.1:41001" });
  await manager.setInputLock("agent-popup", true);
  await manager.command({
    id: "agent-popup",
    action: "sync",
    url: "https://example.org/agent",
    visible: true,
    adoptOnly: true,
    bounds: { x: 0, y: 0, width: 900, height: 600 },
  });
  const agentView = views[0]!;
  assert.ok(agentView.webContents.windowOpenHandler);

  published.length = 0;
  assert.equal(
    agentView.webContents.windowOpenHandler({ url: "https://example.org/escaped" }).action,
    "deny",
  );
  // Even after user takeover (unlocked), Agent views must not spawn Mode-1 tabs.
  await manager.setInputLock("agent-popup", false);
  assert.equal(
    agentView.webContents.windowOpenHandler({ url: "https://example.org/escaped-unlocked" }).action,
    "deny",
  );
  assert.deepEqual(
    published.filter((state) => typeof state.popupURL === "string"),
    [],
  );

  // Ordinary Mode-1 manual tab retains its existing popup forwarding behavior.
  await manager.command({ id: "mode1-popup", action: "navigate", url: "https://example.org/manual" });
  await manager.command({
    id: "mode1-popup",
    action: "sync",
    url: "https://example.org/manual",
    visible: true,
    bounds: { x: 0, y: 0, width: 900, height: 600 },
  });
  const mode1View = views[1]!;
  assert.ok(mode1View.webContents.windowOpenHandler);

  published.length = 0;
  assert.equal(
    mode1View.webContents.windowOpenHandler({ url: "https://example.org/manual-child" }).action,
    "deny",
  );
  // Privileged URLs remain blocked on Mode-1 as well.
  assert.equal(
    mode1View.webContents.windowOpenHandler({ url: "javascript:alert(1)" }).action,
    "deny",
  );
  const forwarded = published.filter((state) => typeof state.popupURL === "string");
  assert.equal(forwarded.length, 1);
  assert.equal(forwarded[0]?.id, "mode1-popup");
  assert.equal(forwarded[0]?.popupURL, "https://example.org/manual-child");
  manager.dispose();
});
