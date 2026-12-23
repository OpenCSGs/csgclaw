import path from "node:path";
import {
  ipcMain,
  session,
  WebContentsView,
  type BrowserWindow,
  type IpcMainEvent,
  type Session,
  type WebContents,
} from "electron";
import { DesktopIPC } from "../shared/desktopBridge.types";
import { BrowserInputChannel, BrowserControlMethod } from "../shared/browserControl";
import { logDesktopError, logDesktopInfo } from "./desktopLogger";
import {
  BrowserInputGate,
  type BrowserInputGateDependencies,
} from "./browserInputGate";
import type {
  DesktopBrowserRequest,
  DesktopBrowserState,
} from "../shared/desktopBrowser.types";
import {
  agentBrowserPartition,
  browserURL,
  clipBrowserBounds,
  parseBrowserRequest,
  htmlPreviewPartition,
} from "./browserPolicy";
import type { EnsureViewOptions } from "./browserControlServer";
import { isTrustedMainFrame } from "./navigationPolicy";
import { HTMLPreviewServer } from "./htmlPreviewServer";

type Page = {
  view: WebContentsView;
  requestedURL: string;
  visible: boolean;
  error?: string;
  // Distinguishes Agent-owned views (ephemeral per-session partition, egress
  // proxy, Go-validated navigation) from ordinary Mode-1 user tabs.
  agentOwned: boolean;
  // Last usable non-zero layout size for this view. Preserved when hidden so
  // background Agent actions never collapse to a 0x0 viewport.
  layoutSize: { width: number; height: number };
  // Whether CDP device-metrics + focus emulation is currently active while
  // the view is hidden from the user.
  backgroundEmulated: boolean;
  // Monotonic counter incremented on every background-layout transition so an
  // in-flight enable never leaves a visible view stuck in emulated metrics.
  layoutRevision: number;
  // True when ensureAgentPage loaded a synthetic about:blank document so the
  // first real HTTP(S) navigation can prune it from navigationHistory.
  hasBootstrapBlank: boolean;
  // Human input ownership for Agent-driven sessions.
  gate: BrowserInputGate;
  // Last value delivered to the page preload; the preload re-arms on every
  // document, so a navigation resets this to force a re-send.
  lastLockedSignal?: boolean;
};

type AgentSessionEntry = {
  partition: string;
  session: Session;
  proxyURL?: string;
};

// Agent-owned views are created over the control RPC before the renderer has
// laid them out. Park the OS view off-screen while hidden, and use CDP
// emulation at DEFAULT_AGENT_VIEW_SIZE so layout and click hit-testing remain
// active without flashing over the application window.
const HIDDEN_BROWSER_BOUNDS = { x: -10_000, y: -10_000, width: 1, height: 1 };
const DEFAULT_AGENT_VIEW_SIZE = { width: 1280, height: 800 };
const BLANK_BROWSER_URL = "about:blank";
// The preload acknowledges the fallback gate so Agent CDP input cannot
// overtake the gate application. The wait is best-effort and short: a page
// that is still loading must not stall the RPC.
const INPUT_LOCK_ACK_TIMEOUT_MS = 250;

// Remote pages are top-level Chromium documents in an independent session. They
// have no preload, Node access, application authorization headers or desktop IPC.
export class NativeBrowserManager {
  private readonly pages = new Map<string, Page>();
  private readonly htmlPreviews = new HTMLPreviewServer();
  private readonly browserSession: Session;
  private readonly previewSessions = new Map<string, Session>();
  private readonly agentSessions = new Map<string, AgentSessionEntry>();
  private agentSessionCounter = 0;
  // Locks requested before the view existed (Agent session start). Applied
  // when the view is created so a pre-load lock cannot be lost.
  private readonly lockIntents = new Map<string, boolean>();
  private readonly lockAckWaiters = new Map<number, () => void>();
  constructor(
    private readonly window: BrowserWindow,
    private readonly appOrigin: () => string,
  ) {
    this.browserSession = this.createSession("persist:csgclaw-browser");
    ipcMain.handle(DesktopIPC.browserCommand, (event, input: unknown) => {
      if (
        event.sender !== window.webContents ||
        event.senderFrame !== window.webContents.mainFrame ||
        !isTrustedMainFrame(
          event.sender,
          event.senderFrame.url,
          this.appOrigin(),
        )
      )
        throw new Error("Desktop browser sender was rejected.");
      return this.command(parseBrowserRequest(input));
    });
    ipcMain.on(BrowserInputChannel.lockAck, this.handleInputLockAck);
    window.on("hide", () =>
      this.pages.forEach((page) => {
        page.view.setVisible(false);
        page.view.webContents.setAudioMuted(true);
        void page.view.webContents
          .executeJavaScript(
            'document.querySelectorAll("video,audio").forEach(media => media.pause())',
          )
          .catch(() => {});
        if (page.agentOwned) void this.enableBackgroundLayout(page);
      }),
    );
    window.on("show", () =>
      this.pages.forEach((page) => {
        page.view.setVisible(page.visible);
        page.view.webContents.setAudioMuted(!page.visible);
        if (page.agentOwned) {
          if (page.visible) void this.disableBackgroundLayout(page);
          else void this.enableBackgroundLayout(page);
        }
      }),
    );
    window.webContents.on(
      "did-start-navigation",
      (_event, _url, isInPlace, isMainFrame) => {
        if (isMainFrame && !isInPlace) this.handleHostNavigation();
      },
    );
    window.once("closed", () => this.dispose());
  }

  private readonly handleInputLockAck = (event: IpcMainEvent): void => {
    // Keyed by sender: this handler only observes, it never grants capability.
    this.lockAckWaiters.get(event.sender.id)?.();
  };

  private readonly handleDownload = (
    event: Electron.Event,
    item: Electron.DownloadItem,
  ) => {
    if (!item.hasUserGesture()) {
      event.preventDefault();
      return;
    }
    item.setSaveDialogOptions({});
  };

  async command(request: DesktopBrowserRequest): Promise<DesktopBrowserState | null> {
    if (request.action === "previewHTML") {
      const url = await this.htmlPreviews.publish(request.id, request.html, request.sourceKey);
      return { id: request.id, url, loading: false, canGoBack: false, canGoForward: false };
    }
    if (request.action === "releaseHTML") {
      this.htmlPreviews.release(request.id);
      return null;
    }
    if (request.action === "close") {
      this.close(request.id);
      return null;
    }
    let page = this.pages.get(request.id);
    // Agent-owned views enforce takeover leases on the Go side; the renderer
    // may only sync their bounds/visibility, never mutate their navigation
    // directly over Electron IPC.
    if (
      page?.agentOwned &&
      (request.action === "navigate" ||
        request.action === "reload" ||
        request.action === "back" ||
        request.action === "forward")
    ) {
      throw new Error("Agent browser navigation requires active control.");
    }
    if (request.action === "navigate") {
      const url = browserURL(request.url, this.appOrigin());
      if (page && page.view.webContents.session !== this.sessionForURL(url)) {
        this.close(request.id);
        page = undefined;
      }
      if (!page) {
        page = this.create(request.id, url);
        this.pages.set(request.id, page);
      }
      page.requestedURL = url;
      page.error = undefined;
      void page.view.webContents.loadURL(url).catch(() => {});
    } else if (request.action === "sync") {
      // A hidden sync or an Agent-tab adopt-only sync must never create a
      // Mode-1 persistent view (which would leak shared cookies and bypass the
      // Agent's isolated partition and egress proxy).
      if (!page && (!request.visible || request.adoptOnly)) return null;
      const url = !page || request.url ? browserURL(request.url, this.appOrigin()) : "";
      if (!page) {
        page = this.create(request.id, url);
        this.pages.set(request.id, page);
        page.requestedURL = url;
        void page.view.webContents.loadURL(url).catch(() => {});
      }
      const [width, height] = this.window.getContentSize();
      const zoom = this.window.webContents.getZoomFactor();
      const bounds = clipBrowserBounds(
        {
          x: request.bounds.x * zoom,
          y: request.bounds.y * zoom,
          width: request.bounds.width * zoom,
          height: request.bounds.height * zoom,
        },
        width ?? 0,
        height ?? 0,
      );
      const visible = request.visible && bounds.width > 0 && bounds.height > 0;
      if (bounds.width > 1 && bounds.height > 1) {
        page.layoutSize = { width: bounds.width, height: bounds.height };
      }
      if (page.visible && !visible) {
        void page.view.webContents
          .executeJavaScript(
            'document.querySelectorAll("video,audio").forEach(media => media.pause())',
          )
          .catch(() => {});
      }
      page.visible = visible;
      page.view.setBounds(
        visible || (bounds.width > 0 && bounds.height > 0)
          ? bounds
          : HIDDEN_BROWSER_BOUNDS,
      );
      page.view.setVisible(visible);
      page.view.webContents.setAudioMuted(!visible);
      if (page.agentOwned) {
        if (this.isEffectivelyVisible(page)) {
          await this.disableBackgroundLayout(page);
        } else {
          await this.enableBackgroundLayout(page);
        }
      }
    } else if (page) {
      page.error = undefined;
      const contents = page.view.webContents;
      if (request.action === "reload") contents.reload();
      if (
        request.action === "back" &&
        contents.navigationHistory.getActiveIndex() > 0
      )
        contents.navigationHistory.goToIndex(
          contents.navigationHistory.getActiveIndex() - 1,
        );
      if (
        request.action === "forward" &&
        contents.navigationHistory.getActiveIndex() + 1 <
          contents.navigationHistory.length()
      )
        contents.navigationHistory.goToIndex(
          contents.navigationHistory.getActiveIndex() + 1,
        );
    }
    return page ? this.state(request.id, page) : null;
  }

  private createSession(partition: string, sourceKey?: string): Session {
    const browserSession = session.fromPartition(partition);
    browserSession.setPermissionRequestHandler((_contents, _permission, callback) => callback(false));
    browserSession.setPermissionCheckHandler(() => false);
    browserSession.setDevicePermissionHandler(() => false);
    browserSession.setDisplayMediaRequestHandler((_request, callback) => callback({}));
    browserSession.on("will-download", this.handleDownload);
    browserSession.webRequest.onBeforeRequest((details, callback) => {
      // A preview cannot load another source file in its storage partition,
      // including through frames, redirects, workers, or background requests.
      let cancel = false;
      try {
        cancel = new URL(details.url).origin === this.appOrigin() || !this.htmlPreviews.allowsRequest(details.url, sourceKey);
      } catch {
        cancel = true;
      }
      callback({ cancel });
    });
    return browserSession;
  }

  private sessionForURL(url: string): Session {
    const sourceKey = this.htmlPreviews.sourceForURL(url);
    if (sourceKey === undefined) return this.browserSession;
    const partition = htmlPreviewPartition(this.appOrigin(), sourceKey);
    let browserSession = this.previewSessions.get(partition);
    if (!browserSession) {
      browserSession = this.createSession(partition, sourceKey);
      this.previewSessions.set(partition, browserSession);
    }
    return browserSession;
  }

  private async ensureAgentSession(
    id: string,
    proxyURL?: string,
  ): Promise<Session> {
    let entry = this.agentSessions.get(id);
    if (!entry) {
      const partition = agentBrowserPartition(id, ++this.agentSessionCounter);
      const browserSession = this.createSession(partition);
      entry = { partition, session: browserSession };
      this.agentSessions.set(id, entry);
    }
    if (proxyURL && entry.proxyURL !== proxyURL) {
      await entry.session.setProxy({
        mode: "fixed_servers",
        proxyRules: proxyURL,
        // Force loopback traffic through Go's egressProxy too so private/
        // link-local/loopback policy matches the server Rod path identically.
        proxyBypassRules: "<-loopback>",
      });
      entry.proxyURL = proxyURL;
    }
    return entry.session;
  }

  private cleanupAgentSession(id: string): Promise<void> {
    const entry = this.agentSessions.get(id);
    if (!entry) return Promise.resolve();
    this.agentSessions.delete(id);
    entry.session.removeListener("will-download", this.handleDownload);
    entry.session.webRequest.onBeforeRequest(null);
    return Promise.allSettled([
      entry.session.clearStorageData(),
      entry.session.clearCache(),
      entry.session.clearAuthCache(),
    ]).then(() => undefined);
  }

  private create(
    id: string,
    url: string,
    options?: { agentOwned?: boolean; browserSession?: Session },
  ): Page {
    const agentOwned = Boolean(options?.agentOwned);
    const view = new WebContentsView({
      webPreferences: {
        session: options?.browserSession ?? this.sessionForURL(url),
        // Capture-phase gate for the fallback input lock. It only listens for
        // the lock value and never receives application IPC or Node access.
        preload: path.join(__dirname, "..", "preload", "browserGuard.js"),
        backgroundThrottling: !agentOwned,
        contextIsolation: true,
        sandbox: true,
        nodeIntegration: false,
        nodeIntegrationInWorker: false,
        nodeIntegrationInSubFrames: false,
        webSecurity: true,
        allowRunningInsecureContent: false,
        webviewTag: false,
      },
    });
    if (agentOwned) {
      view.webContents.setWebRTCIPHandlingPolicy("disable_non_proxied_udp");
    }
    view.setVisible(false);
    view.setBounds(HIDDEN_BROWSER_BOUNDS);
    this.window.contentView.addChildView(view);
    const page: Page = {
      view,
      visible: false,
      requestedURL: "",
      agentOwned,
      layoutSize: { ...DEFAULT_AGENT_VIEW_SIZE },
      backgroundEmulated: false,
      layoutRevision: 0,
      hasBootstrapBlank: false,
      gate: new BrowserInputGate(),
    };
    const contents = view.webContents;
    const publish = () => {
      if (this.pages.get(id) === page && !contents.isDestroyed())
        this.publish(this.state(id, page));
    };
    contents.on("will-frame-navigate", (event) => {
      if (!event.isMainFrame && !event.url.startsWith("file:")) return;
      if (agentOwned && !page.requestedURL && event.url === BLANK_BROWSER_URL)
        return;
      try {
        browserURL(event.url, this.appOrigin());
      } catch {
        event.preventDefault();
        page.error = "navigation_blocked";
        publish();
      }
    });
    contents.on("will-redirect", (event, url, _inPlace, isMainFrame) => {
      if (!isMainFrame) return;
      try {
        browserURL(url, this.appOrigin());
      } catch {
        event.preventDefault();
        page.error = "navigation_blocked";
        publish();
      }
    });
    const navigated = () => {
      if (this.pages.get(id) !== page || contents.isDestroyed()) return;
      const url = contents.getURL();
      try {
        page.requestedURL = browserURL(url, this.appOrigin());
        page.error = undefined;
      } catch {
        return;
      }
      if (page.agentOwned && page.hasBootstrapBlank) {
        page.hasBootstrapBlank = false;
        const history = contents.navigationHistory;
        if (
          history.getActiveIndex() > 0 &&
          history.getEntryAtIndex?.(0)?.url === BLANK_BROWSER_URL
        ) {
          history.removeEntryAtIndex?.(0);
        }
      }
      publish();
    };
    contents.on("did-navigate", navigated);
    contents.on("did-navigate-in-page", navigated);
    contents.on("did-start-loading", publish);
    contents.on("did-stop-loading", publish);
    contents.on("did-finish-load", () => {
      if (this.pages.get(id) !== page) return;
      this.reapplyInputLock(page);
      if (page.agentOwned && !this.isEffectivelyVisible(page)) {
        void this.enableBackgroundLayout(page);
      }
    });
    contents.on(
      "did-fail-load",
      (_event, code, _description, _url, mainFrame) => {
        if (mainFrame && code !== -3) {
          page.error = `load_${code}`;
          publish();
        }
      },
    );
    contents.on("render-process-gone", () => {
      page.error = "renderer_gone";
      publish();
    });
    contents.setWindowOpenHandler(({ url }) => {
      // Agent-owned views run in isolated in-memory partitions behind Go's
      // egress proxy and lease gate; deny popups and never forward popupURL to
      // the renderer, where opening a plain tab would reuse Mode-1's persistent
      // session and bypass egress controls.
      if (page.agentOwned || !page.visible || this.pages.get(id) !== page)
        return { action: "deny" };
      try {
        this.publish({
          ...this.state(id, page),
          popupURL: browserURL(url, this.appOrigin()),
        });
      } catch {
        /* Privileged protocols stay blocked. */
      }
      return { action: "deny" };
    });
    contents.on("before-input-event", (event, input) => {
      if (input.type !== "keyDown") return;
      if (input.key === "Escape") {
        event.preventDefault();
        this.window.webContents.focus();
        this.publish({ ...this.state(id, page), shortcut: "escape" });
      } else if (
        (input.control || input.meta) &&
        input.key.toLowerCase() === "r"
      ) {
        event.preventDefault();
        if (!page.agentOwned || !page.gate.locked) {
          contents.reload();
        }
      }
    });
    return page;
  }

  // Idempotently creates the view for an Agent-owned session inside an
  // isolated in-memory partition. The renderer's `sync` for the same id later
  // takes over bounds and visibility, so this never touches `page.visible`.
  async ensureView(id: string, options?: EnsureViewOptions): Promise<void> {
    const target = options?.url ? browserURL(options.url, this.appOrigin()) : undefined;
    const agentSession = await this.ensureAgentSession(id, options?.proxyURL);
    const existing = this.pages.get(id);
    if (existing && !existing.agentOwned) {
      this.close(id);
    }
    const creating = !this.pages.has(id);
    const { page, initialLoad } = this.ensureAgentPage(id, agentSession, target);
    // A brand new view still has to commit its initial document; dispatching CDP
    // into that gap leaves the command pending, so let the load settle first.
    if (creating && initialLoad) await this.waitForInitialLoad(initialLoad, 10_000);
    this.attachDebugger(page);
    await this.flushLockIntent(id, page);
    if (!this.isEffectivelyVisible(page)) {
      await this.enableBackgroundLayout(page);
    }
  }

  private isEffectivelyVisible(page: Page): boolean {
    return (
      page.visible &&
      !this.window.isDestroyed() &&
      this.window.isVisible()
    );
  }

  // Hidden WebContentsViews in Electron lay out at 0x0 and drop CDP mouse
  // events until their RenderWidgetHost is visible/focused. Emulating layout
  // dimensions and focus while hidden lets background Agent clicks, fills and
  // snapshots work before the side panel mounts, and is cleared on `sync`.
  private async enableBackgroundLayout(page: Page): Promise<void> {
    if (!page.agentOwned || this.isEffectivelyVisible(page)) return;
    const contents = page.view.webContents;
    if (contents.isDestroyed()) return;
    const revision = ++page.layoutRevision;
    try {
      this.attachDebugger(page);
      const { width, height } = page.layoutSize;
      await contents.debugger.sendCommand("Emulation.setDeviceMetricsOverride", {
        width,
        height,
        deviceScaleFactor: 1,
        mobile: false,
      });
      await contents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", {
        enabled: true,
      });
      if (revision !== page.layoutRevision || this.isEffectivelyVisible(page)) {
        // Visibility flipped while emulation was in flight: clear immediately so
        // the now-visible panel does not stay pinned to emulated dimensions.
        if (!contents.isDestroyed() && contents.debugger.isAttached()) {
          await contents.debugger.sendCommand("Emulation.clearDeviceMetricsOverride", {}).catch(() => {});
          await contents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: false }).catch(() => {});
        }
        page.backgroundEmulated = false;
        return;
      }
      page.backgroundEmulated = true;
    } catch (error) {
      logDesktopError("browser-background-layout-enable-failed", error);
    }
  }

  private async disableBackgroundLayout(page: Page): Promise<void> {
    page.layoutRevision += 1;
    const wasEmulated = page.backgroundEmulated;
    page.backgroundEmulated = false;
    const contents = page.view.webContents;
    if (!wasEmulated || contents.isDestroyed() || !contents.debugger.isAttached()) return;
    try {
      await contents.debugger.sendCommand("Emulation.clearDeviceMetricsOverride", {});
      await contents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", {
        enabled: false,
      });
    } catch (error) {
      logDesktopError("browser-background-layout-disable-failed", error);
    }
  }

  // Resolves once the view's initial load finishes, or after the timeout so a
  // slow page delays the command instead of blocking it forever.
  private waitForInitialLoad(
    load: Promise<void>,
    timeoutMs: number,
  ): Promise<void> {
    return new Promise<void>((resolve) => {
      let finished = false;
      const finish = () => {
        if (finished) return;
        finished = true;
        clearTimeout(timer);
        resolve();
      };
      const timer = setTimeout(finish, timeoutMs);
      timer.unref?.();
      void load.then(finish, finish);
    });
  }

  // Executes one CDP command on the view's main frame. `Input.*` commands and
  // the composite `CsgClaw.*` gestures are routed through the gate so they
  // reach a locked page while human input stays ignored.
  async execCDP(id: string, method: string, params?: unknown): Promise<unknown> {
    let page = this.pages.get(id);
    if (!page) {
      await this.ensureView(id);
      page = this.pages.get(id);
      if (!page) throw new Error("Browser view is unavailable.");
    }
    this.attachDebugger(page);
    if (page.agentOwned && !this.isEffectivelyVisible(page) && !page.backgroundEmulated) {
      await this.enableBackgroundLayout(page);
    }
    const dispatch = (): Promise<unknown> => this.dispatchCDP(page, method, params);
    const gated = method.startsWith("Input.") || method.startsWith("CsgClaw.");
    const run = gated
      ? () => page.gate.runAgentInput(this.gateDependencies(page), dispatch)
      : dispatch;
    try {
      return await run();
    } catch (error) {
      // A renderer swap detaches the cached session; re-attach once and retry.
      const contents = page.view.webContents;
      if (contents.isDestroyed() || contents.debugger.isAttached()) throw error;
      this.attachDebugger(page);
      if (page.agentOwned && !this.isEffectivelyVisible(page)) {
        await this.enableBackgroundLayout(page);
      }
      return await run();
    }
  }

  // One gate window per gesture: the composite operations below must not be
  // split by a human-input lock in between their CDP commands.
  private async dispatchCDP(
    page: Page,
    method: string,
    params?: unknown,
  ): Promise<unknown> {
    const send = (name: string, body: Record<string, unknown>) =>
      page.view.webContents.debugger.sendCommand(name, body);
    if (method === BrowserControlMethod.click) {
      const { x, y } = (params ?? {}) as { x?: number; y?: number };
      if (
        typeof x !== "number" ||
        typeof y !== "number" ||
        !Number.isFinite(x) ||
        !Number.isFinite(y) ||
        x < 0 ||
        y < 0
      )
        throw new Error("CsgClaw.click requires non-negative finite x and y.");
      await send("Input.dispatchMouseEvent", { type: "mouseMoved", x, y, button: "none" });
      await send("Input.dispatchMouseEvent", {
        type: "mousePressed",
        x,
        y,
        button: "left",
        buttons: 1,
        clickCount: 1,
      });
      await send("Input.dispatchMouseEvent", {
        type: "mouseReleased",
        x,
        y,
        button: "left",
        buttons: 0,
        clickCount: 1,
      });
      return {};
    }
    if (method === BrowserControlMethod.key) {
      const stroke = (params ?? {}) as Record<string, unknown>;
      await send("Input.dispatchKeyEvent", { ...stroke, type: "keyDown" });
      await send("Input.dispatchKeyEvent", { ...stroke, type: "keyUp" });
      return {};
    }
    if (method === "Page.captureScreenshot" && !this.isEffectivelyVisible(page))
      return this.captureHidden(page, params);
    return send(method, (params ?? {}) as Record<string, unknown>);
  }

  // A hidden view has no OS compositor surface, so `Page.captureScreenshot`
  // with `fromSurface: true` stalls waiting for a BeginFrame. For viewport
  // captures, Electron's `capturePage()` produces a real PNG while the view
  // stays hidden (no flashing over the main window, even when minimized).
  // Full-page captures still reveal the view briefly when a compositor surface
  // is needed for `captureBeyondViewport`.
  private async captureHidden(page: Page, params?: unknown): Promise<unknown> {
    if (page.agentOwned && !page.backgroundEmulated) {
      await this.enableBackgroundLayout(page);
    }
    const opts = (params ?? {}) as Record<string, unknown>;
    if (!opts.captureBeyondViewport) {
      const image = await page.view.webContents.capturePage();
      const png = image.toPNG();
      if (png.length > 0) {
        return { data: png.toString("base64") };
      }
    }
    // When the parent BrowserWindow itself is hidden (e.g. closed to tray),
    // revealing a child view still produces no compositor BeginFrame and CDP
    // Page.captureScreenshot stalls until timeout. Emulate the full clip size
    // and capture via capturePage() instead.
    if (opts.captureBeyondViewport && (this.window.isDestroyed() || !this.window.isVisible())) {
      const clip = (opts.clip ?? {}) as { width?: number; height?: number };
      const width = Math.max(
        1,
        Math.min(4096, Math.ceil(typeof clip.width === "number" && clip.width > 0 ? clip.width : page.layoutSize.width)),
      );
      const height = Math.max(
        1,
        Math.min(16384, Math.ceil(typeof clip.height === "number" && clip.height > 0 ? clip.height : page.layoutSize.height)),
      );
      try {
        this.attachDebugger(page);
        await page.view.webContents.debugger.sendCommand("Emulation.setDeviceMetricsOverride", {
          width,
          height,
          deviceScaleFactor: 1,
          mobile: false,
        });
        await new Promise((resolve) => setTimeout(resolve, 50));
        const image = await page.view.webContents.capturePage();
        const png = image.toPNG();
        if (png.length > 0) {
          return { data: png.toString("base64") };
        }
      } finally {
        if (page.agentOwned && !this.isEffectivelyVisible(page)) {
          await this.enableBackgroundLayout(page);
        }
      }
    }
    const bounds = page.view.getBounds();
    const target =
      bounds.width > 1 && bounds.height > 1
        ? bounds
        : {
            x: 0,
            y: 0,
            width: page.layoutSize.width,
            height: page.layoutSize.height,
          };
    page.view.setBounds(target);
    page.view.setVisible(true);
    try {
      await new Promise((resolve) => setTimeout(resolve, 50));
      return await page.view.webContents.debugger.sendCommand(
        "Page.captureScreenshot",
        opts,
      );
    } finally {
      page.view.setBounds(bounds);
      page.view.setVisible(page.visible);
      if (page.agentOwned && !this.isEffectivelyVisible(page)) {
        await this.enableBackgroundLayout(page);
      }
    }
  }

  async setInputLock(id: string, locked: boolean): Promise<void> {
    const page = this.pages.get(id);
    if (!page) {
      // No view yet: remember the intent so the gate is armed as soon as the
      // view is created.
      this.lockIntents.set(id, locked);
      return;
    }
    await page.gate.setLocked(locked, this.gateDependencies(page));
  }

  async destroyView(id: string): Promise<void> {
    this.lockIntents.delete(id);
    this.close(id, false);
    await this.cleanupAgentSession(id);
  }

  private ensureAgentPage(
    id: string,
    agentSession: Session,
    url?: string,
  ): { page: Page; initialLoad?: Promise<void> } {
    const existing = this.pages.get(id);
    if (existing) return { page: existing };
    const page = this.create(id, url ?? BLANK_BROWSER_URL, {
      agentOwned: true,
      browserSession: agentSession,
    });
    this.pages.set(id, page);
    const initialURL = url ?? BLANK_BROWSER_URL;
    if (url) page.requestedURL = url;
    else page.hasBootstrapBlank = true;
    const initialLoad = page.view.webContents
      .loadURL(initialURL)
      .then(() => undefined)
      .catch(() => undefined);
    return { page, initialLoad };
  }

  private async flushLockIntent(id: string, page: Page): Promise<void> {
    const intent = this.lockIntents.get(id);
    if (intent === undefined) return;
    this.lockIntents.delete(id);
    try {
      await page.gate.setLocked(intent, this.gateDependencies(page));
    } catch (error) {
      logDesktopError("browser-input-lock-failed", error);
    }
  }

  private attachDebugger(page: Page): void {
    const contents = page.view.webContents;
    if (contents.isDestroyed())
      throw new Error("Browser view was destroyed.");
    if (contents.debugger.isAttached()) return;
    try {
      contents.debugger.attach("1.3");
    } catch (error) {
      throw new Error(
        `Browser debugger attach failed: ${
          error instanceof Error ? error.message : "unknown error"
        }`,
      );
    }
  }

  private gateDependencies(page: Page): BrowserInputGateDependencies {
    return {
      setIgnoreInputEvents: (ignore) => this.setIgnoreInputEvents(page, ignore),
      notifyFallback: (locked) => this.sendInputLockSignal(page, locked),
      log: (message, detail) => {
        if (detail instanceof Error) logDesktopError(message, detail);
        else logDesktopInfo(message);
      },
    };
  }

  private async setIgnoreInputEvents(page: Page, ignore: boolean): Promise<boolean> {
    try {
      this.attachDebugger(page);
      await page.view.webContents.debugger.sendCommand(
        "Input.setIgnoreInputEvents",
        { ignore },
      );
      return true;
    } catch (error) {
      // Missing from this Electron build or a detached session: the gate
      // degrades to the preload barrier.
      logDesktopError("browser-input-ignore-failed", error, { ignore });
      return false;
    }
  }

  private async sendInputLockSignal(page: Page, locked: boolean): Promise<void> {
    if (page.lastLockedSignal === locked) return;
    const contents = page.view.webContents;
    if (contents.isDestroyed()) return;
    page.lastLockedSignal = locked;
    const acknowledged = this.waitForLockAck(contents);
    contents.send(BrowserInputChannel.lock, locked);
    await acknowledged;
  }

  private waitForLockAck(contents: WebContents): Promise<void> {
    return new Promise((resolve) => {
      const timer = setTimeout(() => {
        this.lockAckWaiters.delete(contents.id);
        resolve();
      }, INPUT_LOCK_ACK_TIMEOUT_MS);
      timer.unref?.();
      this.lockAckWaiters.set(contents.id, () => {
        clearTimeout(timer);
        this.lockAckWaiters.delete(contents.id);
        resolve();
      });
    });
  }

  private resolveLockAck(contents: WebContents): void {
    try {
      this.lockAckWaiters.get(contents.id)?.();
    } catch {
      // The view is already gone; pending waits expire on their timer.
    }
  }

  private reapplyInputLock(page: Page): void {
    if (!page.gate.locked) return;
    void page.gate
      .reapplyLocked(this.gateDependencies(page), () => {
        // The preload re-runs for every document: force a fresh gate signal.
        page.lastLockedSignal = undefined;
      })
      .catch((error) => logDesktopError("browser-input-lock-reapply-failed", error));
  }

  private state(id: string, page: Page): DesktopBrowserState {
    const contents = page.view.webContents;
    return {
      id,
      url: page.requestedURL,
      loading: contents.isLoading(),
      error: page.error,
      canGoBack: contents.navigationHistory.getActiveIndex() > 0,
      canGoForward:
        contents.navigationHistory.getActiveIndex() + 1 <
        contents.navigationHistory.length(),
    };
  }
  private publish(state: DesktopBrowserState): void {
    if (!this.window.isDestroyed() && !this.window.webContents.isDestroyed())
      this.window.webContents.send(DesktopIPC.browserState, state);
  }
  private close(id: string, cleanupSession = true): void {
    const page = this.pages.get(id);
    if (!page) return;
    this.pages.delete(id);
    page.gate.dispose();
    this.resolveLockAck(page.view.webContents);
    if (!page.view.webContents.isDestroyed()) {
      if (page.view.webContents.debugger.isAttached()) {
        try {
          page.view.webContents.debugger.detach();
        } catch {
          /* The debugger session is already gone. */
        }
      }
    }
    if (!this.window.isDestroyed())
      this.window.contentView.removeChildView(page.view);
    if (!page.view.webContents.isDestroyed())
      page.view.webContents.close({ waitForBeforeUnload: false });
    if (cleanupSession && page.agentOwned) void this.cleanupAgentSession(id);
  }
  // Renderer reloads tear down Mode-1 tabs and HTML previews, while Agent-owned
  // views belong to Go's live sessions: hide them instead of destroying them so
  // the reloaded UI re-attaches without losing isolated session state.
  private handleHostNavigation(): void {
    for (const [id, page] of [...this.pages.entries()]) {
      if (page.agentOwned) {
        page.visible = false;
        page.view.setVisible(false);
        page.view.setBounds(HIDDEN_BROWSER_BOUNDS);
        page.view.webContents.setAudioMuted(true);
        void page.view.webContents
          .executeJavaScript(
            'document.querySelectorAll("video,audio").forEach(media => media.pause())',
          )
          .catch(() => {});
        void this.enableBackgroundLayout(page);
      } else {
        this.close(id);
      }
    }
    this.htmlPreviews.clear();
  }
  private closeAll(): void {
    for (const id of [...this.pages.keys()]) this.close(id);
    for (const id of [...this.agentSessions.keys()]) void this.cleanupAgentSession(id);
    this.htmlPreviews.clear();
  }
  dispose(): void {
    this.browserSession.removeListener("will-download", this.handleDownload);
    this.previewSessions.forEach((browserSession) => browserSession.removeListener("will-download", this.handleDownload));
    this.previewSessions.clear();
    ipcMain.removeHandler(DesktopIPC.browserCommand);
    ipcMain.removeListener(BrowserInputChannel.lockAck, this.handleInputLockAck);
    this.lockIntents.clear();
    for (const resolve of [...this.lockAckWaiters.values()]) resolve();
    this.lockAckWaiters.clear();
    this.closeAll();
    this.htmlPreviews.dispose();
  }
}
