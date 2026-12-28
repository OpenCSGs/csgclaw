import type {
  DesktopBrowserRequest,
  DesktopBrowserState,
} from "../shared/desktopBrowser.types";
import { contextBridge, ipcRenderer, webUtils } from "electron";
import type {
  DesktopBridge,
  DesktopDriveDownload,
  DesktopDrivePart,
  DesktopTurnNotification,
  DesktopWindowState,
  DesktopOAuthInput,
  DesktopThemeSource,
  DesktopWindowChromeAppearance,
  DesktopUpdateChannel,
  DesktopUpdateStatus,
} from "../shared/desktopBridge.types";

// Sandboxed preload scripts cannot require local CommonJS modules at runtime.
// Keep these channels inlined so the compiled preload remains a single file.
const DesktopIPC = {
  getWindowState: "csgclaw:desktop:get-window-state",
  windowState: "csgclaw:desktop:window-state",
  browserCommand: "csgclaw:desktop:browser-command",
  browserState: "csgclaw:desktop:browser-state",
  driveDownload: "csgclaw:desktop:drive-download",
  driveUploadSource: "csgclaw:desktop:drive-upload-source",
  checkForUpdates: "csgclaw:desktop:check-for-updates",
  getRuntimeInfo: "csgclaw:desktop:get-runtime-info",
  getUpdateStorage: "csgclaw:desktop:get-update-storage",
  cleanUpdateStorage: "csgclaw:desktop:clean-update-storage",
  installDownloadedUpdate: "csgclaw:desktop:install-downloaded-update",
  openOAuth: "csgclaw:desktop:open-oauth",
  restoreFocusAfterDialog: "csgclaw:desktop:restore-focus-after-dialog",
  restartSidecar: "csgclaw:desktop:restart-sidecar",
  notifyRendererReady: "csgclaw:desktop:notify-renderer-ready",
  showWindow: "csgclaw:desktop:show-window",
  showTurnNotification: "csgclaw:desktop:show-turn-notification",
  turnNotificationClick: "csgclaw:desktop:turn-notification-click",
  setThemeSource: "csgclaw:desktop:set-theme-source",
  setLocale: "csgclaw:desktop:set-locale",
  setWindowChromeAppearance: "csgclaw:desktop:set-window-chrome-appearance",
  setUpdateChannel: "csgclaw:desktop:set-update-channel",
  updateStatus: "csgclaw:desktop:update-status",
} as const;

const bridge: DesktopBridge = Object.freeze({
  getFilePath: (file: File) => webUtils.getPathForFile(file),
  rememberDriveUpload: (file: File) =>
    ipcRenderer.invoke(DesktopIPC.driveUploadSource, {
      action: "remember", path: webUtils.getPathForFile(file), size: file.size, modified: file.lastModified,
    }),
  readDriveUpload: (id: string, offset: number) =>
    ipcRenderer.invoke(DesktopIPC.driveUploadSource, { action: "read", id, offset }),
  forgetDriveUpload: (id: string) =>
    ipcRenderer.invoke(DesktopIPC.driveUploadSource, { action: "forget", id }),
  getWindowState: () => ipcRenderer.invoke(DesktopIPC.getWindowState),
  onWindowState: (listener: (state: DesktopWindowState) => void) => {
    const handler = (
      _event: Electron.IpcRendererEvent,
      state: DesktopWindowState,
    ) => listener(state);
    ipcRenderer.on(DesktopIPC.windowState, handler);
    return () => ipcRenderer.removeListener(DesktopIPC.windowState, handler);
  },
  browserCommand: (input: DesktopBrowserRequest) =>
    ipcRenderer.invoke(DesktopIPC.browserCommand, input),
  driveDownloadPart: (request: DesktopDrivePart) => ipcRenderer.invoke(DesktopIPC.driveDownload, request),
  driveDownload: (request: DesktopDriveDownload) =>
    ipcRenderer.invoke(DesktopIPC.driveDownload, request),
  onBrowserState: (listener: (state: DesktopBrowserState) => void) => {
    const handler = (
      _event: Electron.IpcRendererEvent,
      state: DesktopBrowserState,
    ) => listener(state);
    ipcRenderer.on(DesktopIPC.browserState, handler);
    return () => ipcRenderer.removeListener(DesktopIPC.browserState, handler);
  },
  getRuntimeInfo: () => ipcRenderer.invoke(DesktopIPC.getRuntimeInfo),
  openOAuth: (input: DesktopOAuthInput) =>
    ipcRenderer.invoke(DesktopIPC.openOAuth, input),
  restoreFocusAfterDialog: () =>
    ipcRenderer.invoke(DesktopIPC.restoreFocusAfterDialog),
  checkForUpdates: () => ipcRenderer.invoke(DesktopIPC.checkForUpdates),
  getUpdateStorage: () => ipcRenderer.invoke(DesktopIPC.getUpdateStorage),
  cleanUpdateStorage: (kind: "versions" | "cache") =>
    ipcRenderer.invoke(DesktopIPC.cleanUpdateStorage, kind),
  installDownloadedUpdate: (keepPrevious = true) =>
    ipcRenderer.invoke(DesktopIPC.installDownloadedUpdate, keepPrevious),
  restartSidecar: () => ipcRenderer.invoke(DesktopIPC.restartSidecar),
  notifyRendererReady: () => ipcRenderer.invoke(DesktopIPC.notifyRendererReady),
  showWindow: () => ipcRenderer.invoke(DesktopIPC.showWindow),
  showTurnNotification: (input: DesktopTurnNotification) =>
    ipcRenderer.invoke(DesktopIPC.showTurnNotification, input),
  onTurnNotificationClick: (listener: (roomID: string) => void) => {
    const handler = (_event: Electron.IpcRendererEvent, roomID: string) =>
      listener(roomID);
    ipcRenderer.on(DesktopIPC.turnNotificationClick, handler);
    return () =>
      ipcRenderer.removeListener(DesktopIPC.turnNotificationClick, handler);
  },
  setLocale: (locale: "zh" | "en") => ipcRenderer.invoke(DesktopIPC.setLocale, locale),
  setThemeSource: (theme: DesktopThemeSource) =>
    ipcRenderer.invoke(DesktopIPC.setThemeSource, theme),
  setWindowChromeAppearance: (appearance: DesktopWindowChromeAppearance) =>
    ipcRenderer.invoke(DesktopIPC.setWindowChromeAppearance, appearance),
  setUpdateChannel: (channel: DesktopUpdateChannel) =>
    ipcRenderer.invoke(DesktopIPC.setUpdateChannel, channel),
  onUpdateStatus: (listener: (status: DesktopUpdateStatus) => void) => {
    const handler = (
      _event: Electron.IpcRendererEvent,
      status: DesktopUpdateStatus,
    ) => {
      listener(status);
    };
    ipcRenderer.on(DesktopIPC.updateStatus, handler);
    return () => {
      ipcRenderer.removeListener(DesktopIPC.updateStatus, handler);
    };
  },
});

contextBridge.exposeInMainWorld("csgclawDesktop", bridge);
