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
  browserURL,
  clipBrowserBounds,
  parseBrowserRequest,
  htmlPreviewPartition,
} from "./browserPolicy";
import { isTrustedMainFrame } from "./navigationPolicy";
import { HTMLPreviewServer } from "./htmlPreviewServer";

type Page = {
  view: WebContentsView;
  requestedURL: string;
  visible: boolean;
  error?: string;
  // Human input ownership for Agent-driven sessions.
  gate: BrowserInputGate;
  // Last value delivered to the page preload; the preload re-arms on every
  // document, so a navigation resets this to force a re-send.
  lastLockedSignal?: boolean;
};

// Agent-owned views are created over the control RPC before the renderer has
// laid them out. Park them off-screen and 1x1 until `sync` takes over.
const HIDDEN_BROWSER_BOUNDS = { x: -10_000, y: -10_000, width: 1, height: 1 };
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
      }),
    );
    window.on("show", () =>
      this.pages.forEach((page) => {
        page.view.setVisible(page.visible);
        page.view.webContents.setAudioMuted(!page.visible);
      }),
    );
    window.webContents.on(
      "did-start-navigation",
      (_event, _url, isInPlace, isMainFrame) => {
        if (isMainFrame && !isInPlace) this.closeAll();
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
      const url = browserURL(request.url, this.appOrigin());
      // A hidden sync must never resurrect a view the Go side already closed:
      // the panel's keep-alive hide can arrive after the session ended.
      if (!page && !request.visible) return null;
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
      if (page.visible && !visible) {
        void page.view.webContents
          .executeJavaScript(
            'document.querySelectorAll("video,audio").forEach(media => media.pause())',
          )
          .catch(() => {});
      }
      page.visible = visible;
      page.view.setBounds(bounds);
      page.view.setVisible(visible);
      page.view.webContents.setAudioMuted(!visible);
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

  private create(id: string, url: string): Page {
    const view = new WebContentsView({
      webPreferences: {
        session: this.sessionForURL(url),
        // Capture-phase gate for the fallback input lock. It only listens for
        // the lock value and never receives application IPC or Node access.
        preload: path.join(__dirname, "..", "preload", "browserGuard.js"),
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
    view.setVisible(false);
    view.setBounds(HIDDEN_BROWSER_BOUNDS);
    this.window.contentView.addChildView(view);
    const page: Page = {
      view,
      visible: false,
      requestedURL: "",
      gate: new BrowserInputGate(),
    };
    const contents = view.webContents;
    const publish = () => {
      if (this.pages.get(id) === page && !contents.isDestroyed())
        this.publish(this.state(id, page));
    };
    contents.on("will-frame-navigate", (event) => {
      if (!event.isMainFrame && !event.url.startsWith("file:")) return;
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
      publish();
    };
    contents.on("did-navigate", navigated);
    contents.on("did-navigate-in-page", navigated);
    contents.on("did-start-loading", publish);
    contents.on("did-stop-loading", publish);
    contents.on("did-finish-load", () => {
      if (this.pages.get(id) !== page) return;
      this.reapplyInputLock(page);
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
      if (!page.visible || this.pages.get(id) !== page)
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
        contents.reload();
      }
    });
    return page;
  }

  // Idempotently creates the view for an Agent-owned session. The renderer's
  // `sync` for the same id later takes over bounds and visibility, so this
  // never touches `page.visible`.
  async ensureView(id: string, url?: string): Promise<void> {
    const target = url ? browserURL(url, this.appOrigin()) : undefined;
    const existing = this.pages.get(id);
    // Preview documents use a per-source storage partition; switching between
    // preview and regular browsing keeps the same id but needs a new session.
    if (
      existing &&
      target &&
      existing.view.webContents.session !== this.sessionForURL(target)
    )
      this.close(id);
    const creating = !this.pages.has(id);
    const page = this.ensurePage(id, target);
    this.attachDebugger(page);
    // A brand new view still has to commit its first document; dispatching CDP
    // into that gap leaves the command pending, so let the load settle first.
    if (creating && target) await this.waitForFirstLoad(page, 10_000);
  }

  // Resolves once the view's initial navigation stops loading, or after the
  // timeout so a slow page delays the command instead of blocking it forever.
  private waitForFirstLoad(page: Page, timeoutMs: number): Promise<void> {
    const contents = page.view.webContents;
    if (contents.isDestroyed() || !contents.isLoading()) return Promise.resolve();
    return new Promise<void>((resolve) => {
      let finished = false;
      const finish = () => {
        if (finished) return;
        finished = true;
        clearTimeout(timer);
        contents.removeListener("did-stop-loading", finish);
        contents.removeListener("did-fail-load", finish);
        resolve();
      };
      const timer = setTimeout(finish, timeoutMs);
      contents.once("did-stop-loading", finish);
      contents.once("did-fail-load", finish);
    });
  }

  // Executes one CDP command on the view's main frame. `Input.*` commands and
  // the composite `CsgClaw.*` gestures are routed through the gate so they
  // reach a locked page while human input stays ignored.
  async execCDP(id: string, method: string, params?: unknown): Promise<unknown> {
    const page = this.pages.get(id) ?? this.ensurePage(id);
    this.attachDebugger(page);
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
      if (typeof x !== "number" || typeof y !== "number")
        throw new Error("CsgClaw.click requires numeric x and y.");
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
    if (method === "Page.captureScreenshot" && !page.visible)
      return this.captureHidden(page, params);
    return send(method, (params ?? {}) as Record<string, unknown>);
  }

  // A hidden view has no compositor surface, so its screenshot comes back
  // blank. Reveal it at its last laid-out size for the capture and hide it
  // again; the Agent keeps working while the chat panel is closed.
  private async captureHidden(page: Page, params?: unknown): Promise<unknown> {
    const bounds = page.view.getBounds();
    const [width, height] = this.window.getContentSize();
    const target =
      bounds.width > 1 && bounds.height > 1
        ? bounds
        : { x: 0, y: 0, width: width ?? 1280, height: height ?? 800 };
    page.view.setBounds(target);
    page.view.setVisible(true);
    try {
      // One compositor frame is enough for the surface to have content again.
      await new Promise((resolve) => setTimeout(resolve, 50));
      return await page.view.webContents.debugger.sendCommand(
        "Page.captureScreenshot",
        (params ?? {}) as Record<string, unknown>,
      );
    } finally {
      page.view.setBounds(bounds);
      page.view.setVisible(page.visible);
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
    this.close(id);
  }

  private ensurePage(id: string, url?: string): Page {
    const existing = this.pages.get(id);
    if (existing) return existing;
    const page = this.create(id, url ?? BLANK_BROWSER_URL);
    this.pages.set(id, page);
    if (url) {
      page.requestedURL = url;
      void page.view.webContents.loadURL(url).catch(() => {});
    }
    const intent = this.lockIntents.get(id);
    if (intent !== undefined) {
      this.lockIntents.delete(id);
      void page.gate
        .setLocked(intent, this.gateDependencies(page))
        .catch((error) => logDesktopError("browser-input-lock-failed", error));
    }
    return page;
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
    if (page.gate.degraded) {
      // The preload re-runs for every document: force a fresh gate signal.
      page.lastLockedSignal = undefined;
      void this.sendInputLockSignal(page, true).catch(() => {});
      return;
    }
    try {
      this.attachDebugger(page);
    } catch {
      return;
    }
    void this.setIgnoreInputEvents(page, true);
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
  private close(id: string): void {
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
  }
  private closeAll(): void {
    for (const id of this.pages.keys()) this.close(id);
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
