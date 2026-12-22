import { writeFile } from "node:fs/promises";
import path from "node:path";
import {
  app,
  dialog,
  Menu,
  nativeImage,
  nativeTheme,
  Notification,
  shell,
  Tray,
} from "electron";
import {
  DesktopIPC,
  type DesktopThemeSource,
  type DesktopUpdateStatus,
} from "../shared/desktopBridge.types";
import { DesktopPlatform } from "../shared/desktopEnvironment";
import { shouldUseDarkThemeIcon } from "../shared/desktopTheme";
import { BrowserControlEnvironment } from "../shared/browserControl";
import { BrowserControlServer } from "./browserControlServer";
import { DeferredRelaunch } from "./deferredRelaunch";
import {
  translateDesktopMessage,
  resolveDesktopLocale,
  type DesktopLocale,
  type DesktopMessageKey,
} from "./desktopMessages";
import { desktopTimeline, logDesktopError, logDesktopInfo } from "./desktopLogger";
import {
  readDesktopThemeSourcePreference,
  writeDesktopThemeSourcePreference,
} from "./desktopThemePreference";
import { registerIPCHandlers } from "./ipcHandlers";
import { desktopIconResourcePath, isMacOSDesktop, windowsAppIconPath } from "./platform";
import { SidecarSupervisor } from "./sidecar/SidecarSupervisor";
import { DesktopUpdater } from "./updater";
import { windowsThemeIconName, WindowsTaskbarRefreshScheduler } from "./windowsThemeIcon";
import { WindowManager } from "./windowManager";

const desktopThemePreferenceWriteDelayMs = 150;
const windowsTrayIconSettleDelayMs = 16;

export class AppLifecycle {
  private locale: DesktopLocale | undefined;
  private cleanupIPC: (() => void) | null = null;
  private cleanupThemeIcons: (() => void) | null = null;
  private desktopThemePreferenceWriteTimer: ReturnType<typeof setTimeout> | null = null;
  private desktopThemeSource: DesktopThemeSource = "dark";
  private readonly deferredRelaunch = new DeferredRelaunch();
  private quitting = false;
  private recoveryActive = false;
  private rendererOrigin = "";
  private rendererReady = false;
  private restartActive: Promise<void> | null = null;
  private shutdownComplete = false;
  private supervisor: SidecarSupervisor | null = null;
  private tray: Tray | null = null;
  private browserControlServer: BrowserControlServer | null = null;
  private updater: DesktopUpdater | null = null;
  private windowManager: WindowManager | null = null;
  private lastThemeIconName: string | null = null;
  private pendingDesktopThemeSource: DesktopThemeSource | null = null;
  private readonly windowsTaskbarRefreshScheduler = new WindowsTaskbarRefreshScheduler();
  private windowsTrayIconRefreshTimer: ReturnType<typeof setTimeout> | null = null;
  private windowsThemeIconRevision = 0;

  async start(): Promise<void> {
    logDesktopInfo("lifecycle-start");
    this.supervisor = new SidecarSupervisor();
    this.supervisor.on("state", (state: string) => {
      logDesktopInfo("sidecar-state", { state });
    });
    this.supervisor.on("crashed", (error: Error) => {
      logDesktopError("sidecar-crashed", error);
      if (!this.quitting) {
        void this.recoverSidecar(error);
      }
    });

    this.windowManager = new WindowManager({
      shouldQuit: () => this.quitting,
      onLoadFailure: (error) => {
        logDesktopError("renderer-load-failed", error);
        if (!this.quitting) {
          void this.recoverRenderer(error);
        }
      },
    });
    this.updater = new DesktopUpdater(
      (status) => this.publishUpdateStatus(status),
      async () => {
        logDesktopInfo("update-install-quit-requested");
        this.quitting = true;
        this.cleanup();
        await this.supervisor?.stop("install-update");
        this.shutdownComplete = true;
        logDesktopInfo("update-install-shutdown-complete");
      },
      () => {
        if (Notification.isSupported()) {
          new Notification({
            title: app.getName(),
            body: this.message("updateCleanupUnavailable"),
          }).show();
        }
      },
    );
    this.updater.startBackgroundChecks();
    this.cleanupIPC = registerIPCHandlers(
      () => this.windowManager?.window ?? null,
      () => this.rendererOrigin,
      this.supervisor,
      this.updater,
      () => this.restartSidecar(),
      () => this.show(),
      (theme) => this.setThemeSource(theme),
      (locale) => {
        this.applyLocale(locale);
      },
      () => this.resolveLocale(),
      () => {
        if (!this.rendererReady) {
          this.rendererReady = true;
          logDesktopInfo("renderer-ready");
          this.supervisor?.notifyRendererReady();
          this.updater?.onRendererReady();
        }
      },
    );

    this.configureThemeIcons();
    this.createApplicationMenu();
    this.createTray();
    logDesktopInfo("desktop-shell-ready");
    // The sidecar inherits process.env at spawn time, so the control endpoint
    // must be published before the first supervisor start.
    await this.startBrowserControl();
    try {
      this.windowManager.showStartup(this.locale ?? app.getLocale());
      const connection = await this.supervisor.startWithRetry();
      if (this.quitting) return;
      logDesktopInfo("sidecar-ready", {
        distribution: connection.ready.distribution,
        sidecarPid: connection.ready.pid,
        version: connection.ready.version,
      });
      this.setConnection(connection.ready.base_url, connection.sessionToken);
      await this.windowManager.open();
      logDesktopInfo("window-opened");
    } catch (error) {
      logDesktopError("lifecycle-start-failed", error);
      await this.recoverSidecar(asError(error));
    }
  }

  handleSecondInstance(): void {
    this.show();
  }

  show(): void {
    if (this.quitting) {
      if (this.deferredRelaunch.request()) {
        logDesktopInfo("quit-relaunch-requested");
      }
      return;
    }
    this.windowManager?.showAndFocus();
  }

  handleBeforeQuit(event: Electron.Event): void {
    if (this.shutdownComplete) {
      return;
    }
    event.preventDefault();
    void this.requestQuit(true);
  }

  async requestQuit(confirm: boolean): Promise<void> {
    if (this.quitting) {
      return;
    }
    logDesktopInfo("quit-requested", { confirm });
    if (confirm && !(await this.confirmQuit())) {
      logDesktopInfo("quit-cancelled");
      return;
    }
    this.quitting = true;
    this.cleanup();
    this.windowManager?.destroy();
    this.tray?.destroy();
    this.tray = null;
    await this.supervisor?.stop("app-quit");
    if (this.deferredRelaunch.scheduleIfRequested(() => app.relaunch())) {
      logDesktopInfo("quit-relaunch-scheduled");
    }
    this.shutdownComplete = true;
    logDesktopInfo("shutdown-complete");
    app.quit();
  }

  private async recoverSidecar(error: Error): Promise<void> {
    if (this.recoveryActive || this.quitting || !this.supervisor || !this.windowManager) {
      return;
    }
    logDesktopError("sidecar-recovery-started", error);
    this.rendererReady = false;
    this.recoveryActive = true;
    this.windowManager.destroy();
    try {
      while (!this.quitting) {
        const locale = this.resolveLocale();
        const result = await dialog.showMessageBox({
          type: "error",
          buttons: [
            translateDesktopMessage(locale, "recoveryRetry"),
            translateDesktopMessage(locale, "recoveryOpenLogs"),
            translateDesktopMessage(locale, "recoveryQuit"),
          ],
          defaultId: 0,
          cancelId: 2,
          noLink: true,
          title: translateDesktopMessage(locale, "sidecarRecoveryTitle"),
          message: error.message || translateDesktopMessage(locale, "sidecarRecoveryUnexpectedStop"),
          detail: this.supervisor.failureSummary,
        });
        if (result.response === 1) {
          logDesktopInfo("sidecar-recovery-open-logs");
          await shell.openPath(app.getPath("logs"));
          continue;
        }
        if (result.response === 2) {
          logDesktopInfo("sidecar-recovery-quit");
          await this.requestQuit(false);
          return;
        }
        logDesktopInfo("sidecar-recovery-retry");
        try {
          const connection = await this.supervisor.startWithRetry();
          this.setConnection(connection.ready.base_url, connection.sessionToken);
          await this.windowManager.open();
          logDesktopInfo("sidecar-recovery-succeeded");
          return;
        } catch (retryError) {
          error = asError(retryError);
          logDesktopError("sidecar-recovery-failed", error);
        }
      }
    } finally {
      this.recoveryActive = false;
    }
  }

  private async recoverRenderer(error: Error): Promise<void> {
    if (this.recoveryActive || this.quitting || !this.windowManager) {
      return;
    }
    logDesktopError("renderer-recovery-started", error);
    this.rendererReady = false;
    this.recoveryActive = true;
    this.windowManager.destroy();
    try {
      const locale = this.resolveLocale();
      const result = await dialog.showMessageBox({
        type: "error",
        buttons: [
          translateDesktopMessage(locale, "windowRecoveryReload"),
          translateDesktopMessage(locale, "recoveryOpenLogs"),
          translateDesktopMessage(locale, "recoveryQuit"),
        ],
        defaultId: 0,
        cancelId: 2,
        noLink: true,
        title: translateDesktopMessage(locale, "windowRecoveryTitle"),
        message: error.message,
        detail: translateDesktopMessage(locale, "windowRecoveryDetail"),
      });
      if (result.response === 1) {
        logDesktopInfo("renderer-recovery-open-logs");
        await shell.openPath(app.getPath("logs"));
        await this.windowManager.open();
        return;
      }
      if (result.response === 2) {
        logDesktopInfo("renderer-recovery-quit");
        await this.requestQuit(false);
        return;
      }
      await this.windowManager.open();
      logDesktopInfo("renderer-recovery-succeeded");
    } catch (reloadError) {
      logDesktopError("renderer-recovery-failed", reloadError);
      this.recoveryActive = false;
      await this.recoverSidecar(asError(reloadError));
      return;
    } finally {
      this.recoveryActive = false;
    }
  }

  private async restartSidecar(): Promise<void> {
    if (this.quitting) {
      throw new Error("CSGClaw is quitting.");
    }
    if (!this.supervisor || !this.windowManager) {
      throw new Error("Desktop backend is unavailable.");
    }
    if (this.restartActive) {
      return this.restartActive;
    }

    const task = (async () => {
      try {
        logDesktopInfo("sidecar-restart-started");
        const connection = await this.supervisor!.restart("settings-change");
        this.setConnection(connection.ready.base_url, connection.sessionToken);
        logDesktopInfo("sidecar-restart-succeeded");
      } catch (error) {
        logDesktopError("sidecar-restart-failed", error);
        void this.recoverSidecar(asError(error));
        throw error;
      }
    })();
    this.restartActive = task;
    try {
      await task;
    } finally {
      if (this.restartActive === task) {
        this.restartActive = null;
      }
    }
  }

  private setConnection(baseURL: string, sessionToken: string): void {
    this.rendererOrigin = new URL(baseURL).origin;
    this.windowManager?.setConnection(baseURL, sessionToken);
    if (this.rendererReady) {
      this.supervisor?.notifyRendererReady();
    }
  }

  // The renderer owns the language preference; until it reports one, the system
  // locale decides so the tray and pre-window dialogs are never blank.
  private resolveLocale(): DesktopLocale {
    return resolveDesktopLocale(this.locale, app.getLocale());
  }

  private message(key: DesktopMessageKey): string {
    return translateDesktopMessage(this.resolveLocale(), key);
  }

  private applyLocale(locale: DesktopLocale): void {
    const previous = this.resolveLocale();
    this.locale = locale;
    if (previous === locale) {
      return;
    }
    logDesktopInfo("desktop-locale-applied", { locale });
    this.createApplicationMenu();
    this.refreshTrayMenu();
  }

  private async exportDesktopDiagnostics(zh: boolean): Promise<void> {
    try {
      const { canceled, filePath } = await dialog.showSaveDialog({
        defaultPath: "csgclaw-desktop.json",
        filters: [{ name: "JSON", extensions: ["json"] }],
      });
      if (canceled || !filePath) return;
      const report = {
        collectedAt: new Date().toISOString(),
        version: app.getVersion(),
        platform: process.platform,
        arch: process.arch,
        events: desktopTimeline(),
        electronProcesses: app.getAppMetrics().map(({ type, cpu, memory }) => ({
          type,
          cpuPercent: cpu.percentCPUUsage,
          workingSetKiB: memory.workingSetSize,
        })),
      };
      await writeFile(filePath, JSON.stringify(report, null, 2), { mode: 0o600 });
      shell.showItemInFolder(filePath);
    } catch (error) {
      logDesktopError("diagnostic-export-failed", error);
      dialog.showErrorBox("CSGClaw", zh ? "导出失败，请检查保存位置。" : "Export failed. Check the save location.");
    }
  }

  private createTray(): void {
    this.tray = new Tray(this.loadTrayIcon());
    this.tray.setToolTip("CSGClaw");
    this.refreshTrayMenu();
    this.tray.on("double-click", () => this.show());
  }

  private refreshTrayMenu(): void {
    if (!this.tray) {
      return;
    }
    const zh = this.resolveLocale() === "zh";
    this.tray.setContextMenu(
      Menu.buildFromTemplate([
        { label: this.message("trayOpen"), click: () => this.show() },
        {
          label: zh ? "诊断" : "Diagnostics",
          submenu: [
            { label: zh ? "导出本次启动和窗口诊断…" : "Export startup and window diagnostics…", click: () => void this.exportDesktopDiagnostics(zh) },
            { label: zh ? "打开桌面日志" : "Open desktop logs", click: () => void shell.openPath(app.getPath("logs")) },
            { label: zh ? "打开运行数据目录" : "Open runtime data folder", click: () => void shell.openPath(path.join(app.getPath("home"), ".csgclaw")) },
          ],
        },
        { type: "separator" },
        { label: this.message("trayQuit"), click: () => void this.requestQuit(true) },
      ]),
    );
  }

  private loadTrayIcon(): Electron.NativeImage {
    switch (process.platform) {
      case DesktopPlatform.Windows:
        return this.loadWindowsIcon().icon;
      case DesktopPlatform.MacOS:
        return this.loadMacOSTrayIcon();
      default:
        return this.createTemplateTrayIcon();
    }
  }

  private configureThemeIcons(): void {
    this.desktopThemeSource = readDesktopThemeSourcePreference(app.getPath("userData"), (error) =>
      logDesktopError("desktop-theme-source-read-failed", error),
    );
    nativeTheme.on("updated", this.handleNativeThemeUpdated);
    this.cleanupThemeIcons = () =>
      nativeTheme.removeListener("updated", this.handleNativeThemeUpdated);
    this.updateThemeIcons();
  }

  private readonly handleNativeThemeUpdated = (): void => {
    this.updateThemeIcons();
  };

  private updateThemeIcons(): void {
    const iconName = windowsThemeIconName(
      this.desktopThemeSource,
      nativeTheme.shouldUseDarkColors,
    );
    if (iconName === this.lastThemeIconName) {
      return;
    }
    const revision = ++this.windowsThemeIconRevision;
    this.updateDockThemeIcon();
    this.updateWindowsTaskbarIcon();
    this.updateWindowsTrayIcon();
    this.lastThemeIconName = iconName;
    this.scheduleWindowsTrayIconRefresh(revision);
    this.scheduleWindowsTaskbarIconRefresh();
  }

  private updateDockThemeIcon(): void {
    if (!isMacOSDesktop || !app.dock) {
      return;
    }
    const useDarkColors = shouldUseDarkThemeIcon(
      this.desktopThemeSource,
      nativeTheme.shouldUseDarkColors,
    );
    const iconDirectory = app.isPackaged
      ? process.resourcesPath
      : path.resolve(__dirname, "..", "..", "resources", "icons");
    const iconName = useDarkColors
      ? "csgclaw-dock-dark.png"
      : "csgclaw-dock-light.png";
    const icon = nativeImage.createFromPath(path.join(iconDirectory, iconName));
    if (!icon.isEmpty()) {
      app.dock.setIcon(icon);
    }
  }

  private setThemeSource(theme: DesktopThemeSource): void {
    if (theme === this.desktopThemeSource && nativeTheme.themeSource === theme) {
      return;
    }
    this.desktopThemeSource = theme;
    if (nativeTheme.themeSource !== theme) {
      nativeTheme.themeSource = theme;
    }
    logDesktopInfo("desktop-theme-source-changed", { theme });
    this.updateThemeIcons();
    this.scheduleDesktopThemeSourcePreferenceWrite(theme);
  }

  private scheduleDesktopThemeSourcePreferenceWrite(theme: DesktopThemeSource): void {
    this.pendingDesktopThemeSource = theme;
    if (this.desktopThemePreferenceWriteTimer) {
      clearTimeout(this.desktopThemePreferenceWriteTimer);
    }
    this.desktopThemePreferenceWriteTimer = setTimeout(() => {
      this.desktopThemePreferenceWriteTimer = null;
      this.flushDesktopThemeSourcePreference();
    }, desktopThemePreferenceWriteDelayMs);
  }

  private flushDesktopThemeSourcePreference(): void {
    const theme = this.pendingDesktopThemeSource;
    if (!theme) {
      return;
    }
    this.pendingDesktopThemeSource = null;
    try {
      writeDesktopThemeSourcePreference(app.getPath("userData"), theme);
    } catch (error) {
      logDesktopError("desktop-theme-source-write-failed", error);
    }
  }

  private updateWindowsTrayIcon(): void {
    if (process.platform !== DesktopPlatform.Windows || !this.tray) {
      return;
    }
    this.applyWindowsTrayIcon("immediate");
  }

  private applyWindowsTrayIcon(reason: "immediate" | "settled"): void {
    if (process.platform !== DesktopPlatform.Windows || !this.tray) {
      return;
    }
    const selected = this.loadWindowsIcon();
    this.tray.setImage(selected.icon);
    logDesktopInfo("windows-tray-icon-updated", {
      iconName: selected.iconName,
      reason,
      theme: this.desktopThemeSource,
    });
  }

  private scheduleWindowsTrayIconRefresh(revision: number): void {
    if (process.platform !== DesktopPlatform.Windows) {
      return;
    }
    if (this.windowsTrayIconRefreshTimer) {
      clearTimeout(this.windowsTrayIconRefreshTimer);
    }
    this.windowsTrayIconRefreshTimer = setTimeout(() => {
      this.windowsTrayIconRefreshTimer = null;
      if (revision !== this.windowsThemeIconRevision) {
        return;
      }
      this.applyWindowsTrayIcon("settled");
    }, windowsTrayIconSettleDelayMs);
  }

  private scheduleWindowsTaskbarIconRefresh(): void {
    if (process.platform !== DesktopPlatform.Windows) {
      return;
    }
    this.windowsTaskbarRefreshScheduler.request(async () => {
      await this.windowManager?.refreshWindowsIcon();
    });
  }

  private updateWindowsTaskbarIcon(): void {
    if (process.platform !== DesktopPlatform.Windows) {
      return;
    }
    const iconName = windowsThemeIconName(this.desktopThemeSource, nativeTheme.shouldUseDarkColors);
    const iconPath = desktopIconResourcePath(iconName);
    const icon = nativeImage.createFromPath(iconPath);
    if (!icon.isEmpty()) {
      this.windowManager?.setWindowsIcon(icon, iconPath);
    }
  }

  private loadMacOSTrayIcon(): Electron.NativeImage {
    return nativeImage
      .createFromPath(desktopIconResourcePath("csgclaw-dock-light.png"))
      .resize({ width: 16, height: 16 });
  }

  private createTemplateTrayIcon(): Electron.NativeImage {
    const svg = [
      '<svg xmlns="http://www.w3.org/2000/svg" width="22" height="22" viewBox="0 0 22 22">',
      '<path fill="none" stroke="black" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"',
      ' d="M7 5 4 8v7l3 3h8l3-3V8l-3-3-2 3H9L7 5Zm1 8h.01M14 13h.01"/>',
      "</svg>",
    ].join("");
    return nativeImage.createFromDataURL(
      `data:image/svg+xml;base64,${Buffer.from(svg).toString("base64")}`,
    );
  }

  private loadWindowsIcon(): { icon: Electron.NativeImage; iconName: string } {
    const iconName = windowsThemeIconName(this.desktopThemeSource, nativeTheme.shouldUseDarkColors);
    const themedIcon = nativeImage.createFromPath(desktopIconResourcePath(iconName));
    if (!themedIcon.isEmpty()) {
      return {
        icon: themedIcon.resize({ width: 22, height: 22, quality: "best" }),
        iconName,
      };
    }
    const icon = nativeImage.createFromPath(windowsAppIconPath());
    if (!icon.isEmpty()) {
      return { icon, iconName: "csgclaw.ico" };
    }
    return { icon: this.createTemplateTrayIcon(), iconName: "template" };
  }

  private createApplicationMenu(): void {
    if (!isMacOSDesktop) {
      Menu.setApplicationMenu(null);
      return;
    }
    const template: Electron.MenuItemConstructorOptions[] = [
      {
        label: app.name,
        submenu: [
          { role: "about" },
          { type: "separator" },
          { label: this.message("appMenuQuit"), accelerator: "Command+Q", click: () => void this.requestQuit(true) },
        ],
      },
      {
        label: this.message("appMenuEdit"),
        submenu: [
          { role: "undo" },
          { role: "redo" },
          { type: "separator" },
          { role: "cut" },
          { role: "copy" },
          { role: "paste" },
          { role: "selectAll" },
        ],
      },
      {
        label: this.message("appMenuView"),
        submenu: [
          {
            label: this.message("appMenuReload"),
            accelerator: "Command+R",
            click: () => this.windowManager?.window?.webContents.reload(),
          },
        ],
      },
      {
        label: this.message("appMenuWindow"),
        submenu: [
          { label: this.message("appMenuOpen"), accelerator: "CmdOrCtrl+Shift+O", click: () => this.show() },
          { role: "minimize" },
          { role: "close" },
        ],
      },
    ];
    Menu.setApplicationMenu(Menu.buildFromTemplate(template));
  }

  private async confirmQuit(): Promise<boolean> {
    const locale = this.resolveLocale();
    const options: Electron.MessageBoxOptions = {
      type: "warning",
      title: translateDesktopMessage(locale, "quitTitle"),
      message: translateDesktopMessage(locale, "quitMessage"),
      buttons: [
        translateDesktopMessage(locale, "quitConfirm"),
        translateDesktopMessage(locale, "quitCancel"),
      ],
      defaultId: 1,
      cancelId: 1,
      noLink: true,
    };
    const window = this.windowManager?.window;
    const result = window ? await dialog.showMessageBox(window, options) : await dialog.showMessageBox(options);
    return result.response === 0;
  }

  private publishUpdateStatus(status: DesktopUpdateStatus): void {
    const window = this.windowManager?.window;
    if (window && !window.isDestroyed()) {
      window.webContents.send(DesktopIPC.updateStatus, status);
    }
  }

  private async startBrowserControl(): Promise<void> {
    if (this.browserControlServer) return;
    const server = new BrowserControlServer({
      resolveHost: () => this.windowManager?.browser ?? null,
      log: (message, detail) => {
        if (detail instanceof Error) logDesktopError(message, detail);
        else logDesktopInfo(message);
      },
    });
    try {
      const endpoint = await server.start();
      process.env[BrowserControlEnvironment.rpc] = endpoint.origin;
      process.env[BrowserControlEnvironment.token] = endpoint.token;
      this.browserControlServer = server;
      logDesktopInfo("browser-control-ready", { origin: endpoint.origin });
    } catch (error) {
      // The desktop UI still works without Agent browser takeover.
      server.dispose();
      logDesktopError("browser-control-start-failed", error);
    }
  }

  private stopBrowserControl(): void {
    this.browserControlServer?.dispose();
    this.browserControlServer = null;
    delete process.env[BrowserControlEnvironment.rpc];
    delete process.env[BrowserControlEnvironment.token];
  }

  private cleanup(): void {
    this.updater?.stopBackgroundChecks();
    if (this.desktopThemePreferenceWriteTimer) {
      clearTimeout(this.desktopThemePreferenceWriteTimer);
      this.desktopThemePreferenceWriteTimer = null;
    }
    this.flushDesktopThemeSourcePreference();
    if (this.windowsTrayIconRefreshTimer) {
      clearTimeout(this.windowsTrayIconRefreshTimer);
      this.windowsTrayIconRefreshTimer = null;
    }
    this.windowsTaskbarRefreshScheduler.cancel();
    this.cleanupThemeIcons?.();
    this.cleanupThemeIcons = null;
    this.cleanupIPC?.();
    this.cleanupIPC = null;
    this.stopBrowserControl();
  }
}

function asError(error: unknown): Error {
  return error instanceof Error ? error : new Error(String(error));
}
