import { installWindowChrome, windowChromeOptions } from "./windowChrome";
import { NativeBrowserManager } from "./nativeBrowser";
import path from "node:path";
import {
  app,
  BrowserWindow,
  session,
  nativeTheme,
  shell,
  type NativeImage,
  type Session,
} from "electron";
import { installNavigationPolicy, isAllowedInternalURL } from "./navigationPolicy";
import { isWindowsDesktop, windowsAppIconPath } from "./platform";
import { installPermissionPolicy } from "./permissionPolicy";
import { WindowsTaskbarIcon } from "./windowsTaskbar";
import { syncWindowsShortcutIcon } from "./windowsShortcuts";
import { logDesktopError, logDesktopInfo } from "./desktopLogger";

export type WindowManagerOptions = {
  onLoadFailure: (error: Error) => void;
  shouldQuit: () => boolean;
};

export class WindowManager {
  private allowedOrigin = "";
  private authToken = "";
  private starting = false;
  private mainWindow: BrowserWindow | null = null;
  private nativeBrowser: NativeBrowserManager | null = null;
  private readonly windowsTaskbarIcon = new WindowsTaskbarIcon(
    process.platform,
    process.windowsStore,
    (iconPath) =>
      syncWindowsShortcutIcon({
        platform: process.platform,
        windowsStore: process.windowsStore,
        packaged: app.isPackaged,
        executablePath: process.execPath,
        appData: app.getPath("appData"),
        userData: app.getPath("userData"),
        desktop: app.getPath("desktop"),
        iconPath,
        shell,
        onError: (error) =>
          logDesktopError("windows-shortcut-icon-failed", error),
      }),
  );
  private readonly desktopSession: Session;

  constructor(private readonly options: WindowManagerOptions) {
    this.desktopSession = session.fromPartition("persist:csgclaw-desktop", {
      cache: true,
    });
    this.installRequestAuthentication();
  }

  setConnection(baseURL: string, sessionToken: string): void {
    this.allowedOrigin = new URL(baseURL).origin;
    this.authToken = sessionToken;
    installPermissionPolicy(this.desktopSession, this.allowedOrigin);
  }

  // The control RPC can use the host only after the authenticated page loads.
  get browser(): NativeBrowserManager | null {
    return this.nativeBrowser;
  }

  showStartup(locale: string): void {
    if (this.window || this.options.shouldQuit()) return;
    this.starting = true;
    const window = this.createWindow();
    const zh = /^zh(?:[-_]|$)/i.test(locale);
    const label = zh ? "正在启动 CSGClaw…" : "Starting CSGClaw…";
    const html = `<!doctype html><html lang="${zh ? "zh" : "en"}">
      <meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
      <title>CSGClaw</title><style>
      body{margin:0;display:grid;place-items:center;height:100vh;color-scheme:light dark;
        background:Canvas;color:CanvasText;font:16px system-ui,sans-serif;-webkit-app-region:drag}
      main{text-align:center}progress{display:block;margin:16px auto;width:180px;accent-color:#6172f3}
      </style><main role="status">${label}<progress></progress></main></html>`;
    void window.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(html)}`).catch((error) => {
      if (this.starting && !window.isDestroyed()) logDesktopError("startup-view-failed", error);
    });
  }

  async open(): Promise<BrowserWindow> {
    if (!this.allowedOrigin || !this.authToken) {
      throw new Error("Desktop backend connection is not configured.");
    }
    if (this.window && !this.starting) {
      this.showAndFocus();
      return this.window;
    }
    const window = this.window ?? this.createWindow();
    if (this.starting) {
      // The startup data: URL may still commit before the workspace does.
      const { webContents } = window;
      const clearStartupHistory = (_event: Electron.Event, url: string) => {
        if (!isAllowedInternalURL(url, this.allowedOrigin)) return;
        webContents.off("did-navigate", clearStartupHistory);
        webContents.navigationHistory.clear();
      };
      webContents.on("did-navigate", clearStartupHistory);
      this.starting = false;
    }
    installNavigationPolicy(window, this.allowedOrigin);
    const browser = new NativeBrowserManager(window, () => this.allowedOrigin);
    await window.loadURL(`${this.allowedOrigin}/`);
    if (this.window === window) this.nativeBrowser = browser;
    return window;
  }

  private createWindow(): BrowserWindow {
    const window = new BrowserWindow({
      width: 1440,
      height: 920,
      minWidth: 980,
      minHeight: 680,
      show: false,
      title: "CSGClaw",
      ...windowChromeOptions(process.platform, nativeTheme.shouldUseDarkColors),
      ...(isWindowsDesktop
        ? {
            icon: this.windowsTaskbarIcon.image ?? windowsAppIconPath(),
          }
        : {}),
      webPreferences: {
        preload: path.join(__dirname, "..", "preload", "index.js"),
        partition: "persist:csgclaw-desktop",
        contextIsolation: true,
        sandbox: true,
        nodeIntegration: false,
        nodeIntegrationInWorker: false,
        nodeIntegrationInSubFrames: false,
        webSecurity: true,
        allowRunningInsecureContent: false,
        experimentalFeatures: false,
        webviewTag: false,
        devTools: process.env.CSGCLAW_DESKTOP_DEVTOOLS === "1",
      },
    });
    this.mainWindow = window;
    installWindowChrome(window, () => this.allowedOrigin);
    this.windowsTaskbarIcon.apply(window);
    // A hidden window has no live taskbar button. Restore the cached presentation
    // when it is shown, including after closing to the tray.
    window.on("show", () => this.windowsTaskbarIcon.apply(window, true));

    window.once("ready-to-show", () => {
      if (!window.isDestroyed()) {
        if (this.starting) logDesktopInfo("startup-view-ready");
        window.show();
      }
    });
    let stalledAt: number | undefined;
    window.on("unresponsive", () => {
      if (stalledAt !== undefined) return;
      stalledAt = Date.now();
      logDesktopInfo("renderer-unresponsive");
    });
    window.on("responsive", () => {
      if (stalledAt === undefined) return;
      logDesktopInfo("renderer-responsive", { durationMs: Date.now() - stalledAt });
      stalledAt = undefined;
    });
    window.on("close", (event) => {
      if (!this.options.shouldQuit()) {
        event.preventDefault();
        window.hide();
      }
    });
    window.on("closed", () => {
      if (this.mainWindow === window) {
        this.mainWindow = null;
        // NativeBrowserManager disposes itself on window close.
        this.nativeBrowser = null;
      }
    });
    window.webContents.on("render-process-gone", (_event, details) => {
      logDesktopInfo("renderer-exited", { reason: details.reason, exitCode: details.exitCode });
      if (this.mainWindow !== window || this.options.shouldQuit()) return;
      if (this.starting) {
        window.destroy();
        return;
      }
      this.options.onLoadFailure(
        new Error(`Renderer process exited: ${details.reason}`),
      );
    });
    window.webContents.on(
      "did-fail-load",
      (_event, errorCode, errorDescription, _url, isMainFrame) => {
        if (this.mainWindow !== window || this.starting) return;
        if (isMainFrame && errorCode !== -3 && !this.options.shouldQuit()) {
          this.options.onLoadFailure(
            new Error(
              `Renderer failed to load (${errorCode}): ${errorDescription}`,
            ),
          );
        }
      },
    );

    return window;
  }

  showAndFocus(): void {
    const window = this.mainWindow;
    if (!window || window.isDestroyed()) {
      if (!this.allowedOrigin || !this.authToken) return;
      void this.open().catch(this.options.onLoadFailure);
      return;
    }
    if (window.isMinimized()) {
      window.restore();
    }
    window.show();
    window.focus();
  }

  setWindowsIcon(icon: NativeImage, iconPath: string): void {
    this.windowsTaskbarIcon.select(icon, iconPath);
    const window = this.mainWindow;
    if (window) {
      this.windowsTaskbarIcon.apply(window);
    }
  }

  async refreshWindowsIcon(): Promise<void> {
    const window = this.mainWindow;
    if (window) {
      await this.windowsTaskbarIcon
        .refresh(window)
        .catch((error) =>
          logDesktopError("windows-taskbar-icon-refresh-failed", error),
        );
    }
  }

  destroy(): void {
    this.starting = false;
    if (this.mainWindow && !this.mainWindow.isDestroyed()) {
      this.mainWindow.destroy();
    }
    this.mainWindow = null;
  }

  get window(): BrowserWindow | null {
    return this.mainWindow && !this.mainWindow.isDestroyed()
      ? this.mainWindow
      : null;
  }

  private installRequestAuthentication(): void {
    this.desktopSession.webRequest.onBeforeSendHeaders((details, callback) => {
      const requestHeaders = { ...details.requestHeaders };
      try {
        if (
          this.allowedOrigin &&
          this.authToken &&
          new URL(details.url).origin === this.allowedOrigin
        ) {
          for (const name of Object.keys(requestHeaders)) {
            if (name.toLowerCase() === "authorization") {
              delete requestHeaders[name];
            }
          }
          requestHeaders.Authorization = `Bearer ${this.authToken}`;
        }
      } catch {
        // Invalid URLs are handled by Chromium and the navigation policy.
      }
      callback({ requestHeaders });
    });
  }
}
