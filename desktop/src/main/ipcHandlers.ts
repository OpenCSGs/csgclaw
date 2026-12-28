import {
  app,
  dialog,
  ipcMain,
  shell,
  type BrowserWindow,
  type IpcMainInvokeEvent,
} from "electron";
import {
  DesktopIPC,
  type DesktopOAuthInput,
  type OAuthPurpose,
  type DesktopThemeSource,
  type DesktopUpdateChannel,
} from "../shared/desktopBridge.types";
import { parseDesktopThemeSource } from "../shared/desktopTheme";
import { translateDesktopMessage, type DesktopLocale } from "./desktopMessages";
import {
  isSafeHTTPSURL,
  isSafeWebURL,
  isTrustedMainFrame,
} from "./navigationPolicy";
import type { SidecarSupervisor } from "./sidecar/SidecarSupervisor";
import type { DesktopUpdater } from "./updater";
import { TurnNotifications } from "./turnNotifications";
import { restoreWindowFocusAfterDialog } from "./focusRecovery";
import { driveDownloadDirectory, DriveDownloads } from "./driveDownloads";
import { driveUploadSource } from "./driveUploadSources";

const confirmedCustomOAuthHosts = new Set<string>();

export function registerIPCHandlers(
  getWindow: () => BrowserWindow | null,
  getAllowedOrigin: () => string,
  supervisor: SidecarSupervisor,
  updater: DesktopUpdater,
  restartSidecar: () => Promise<void>,
  showWindow: () => void,
  setThemeSource: (theme: DesktopThemeSource) => void,
  setLocale: (locale: "zh" | "en") => void,
  getLocale: () => DesktopLocale,
  notifyRendererReady: () => void,
): () => void {
  const driveDownloads = new DriveDownloads((target) => shell.showItemInFolder(target));
  const notifications = new TurnNotifications((roomID) => {
    showWindow();
    getWindow()?.webContents.send(DesktopIPC.turnNotificationClick, roomID);
  });
  const assertSender = (event: IpcMainInvokeEvent) => {
    const window = getWindow();
    const origin = getAllowedOrigin();
    if (
      !window ||
      event.sender !== window.webContents ||
      event.senderFrame !== event.sender.mainFrame ||
      !isTrustedMainFrame(event.sender, event.senderFrame.url, origin)
    ) {
      throw new Error("Desktop IPC sender was rejected.");
    }
  };

  ipcMain.handle(DesktopIPC.driveUploadSource, (event, request) => {
    assertSender(event);
    return driveUploadSource(app.getPath("userData"), request);
  });
  ipcMain.handle(DesktopIPC.driveDownload, (event, request) => {
    assertSender(event);
    const directory = driveDownloadDirectory(app.getPath("downloads"));
    if (request?.action === "write" || request?.action === "discard" || request?.action === "publish") {
      return driveDownloads.part(event.sender, app.getPath("userData"), directory, request);
    }
    return driveDownloads.handle(event.sender, getAllowedOrigin(), directory, request);
  });
  ipcMain.handle(DesktopIPC.getRuntimeInfo, (event) => {
    assertSender(event);
    return {
      platform: process.platform,
      arch: process.arch,
      appVersion: app.getVersion(),
      backendVersion: supervisor.connection.ready.version,
    };
  });
  ipcMain.handle(DesktopIPC.openOAuth, async (event, input: unknown) => {
    assertSender(event);
    const parsed = parseOAuthInput(input);
    const window = getWindow();
    if (!window) {
      throw new Error("Desktop window is unavailable.");
    }
    if (!(await authorizeOAuthHost(window, parsed.purpose, parsed.url, getLocale()))) {
      return { opened: false };
    }
    await shell.openExternal(parsed.url, { activate: true });
    return { opened: true };
  });
  ipcMain.handle(DesktopIPC.restoreFocusAfterDialog, (event) => {
    assertSender(event);
    const window = getWindow();
    if (window) {
      restoreWindowFocusAfterDialog(window);
    }
  });
  ipcMain.handle(DesktopIPC.checkForUpdates, async (event) => {
    assertSender(event);
    await updater.checkForUpdates();
    return updater.currentStatus();
  });
  ipcMain.handle(DesktopIPC.getUpdateStorage, (event) => {
    assertSender(event);
    return updater.getUpdateStorage();
  });
  ipcMain.handle(DesktopIPC.cleanUpdateStorage, async (event, kind: unknown) => {
    assertSender(event);
    if (kind !== "versions" && kind !== "cache") {
      throw new Error("Unknown desktop cleanup category.");
    }
    await updater.cleanUpdateStorage(kind);
  });
  ipcMain.handle(DesktopIPC.installDownloadedUpdate, async (event, keepPrevious: unknown) => {
    assertSender(event);
    await updater.installDownloadedUpdate(keepPrevious !== false);
  });
  ipcMain.handle(DesktopIPC.restartSidecar, async (event) => {
    assertSender(event);
    await restartSidecar();
  });
  ipcMain.handle(DesktopIPC.notifyRendererReady, (event) => {
    assertSender(event);
    notifyRendererReady();
  });
  ipcMain.handle(DesktopIPC.showWindow, (event) => {
    assertSender(event);
    showWindow();
  });
  ipcMain.handle(DesktopIPC.showTurnNotification, (event, input: unknown) => {
    assertSender(event);
    return notifications.show(input);
  });
  ipcMain.handle(DesktopIPC.setThemeSource, (event, input: unknown) => {
    assertSender(event);
    setThemeSource(parseDesktopThemeSource(input));
  });
  ipcMain.handle(DesktopIPC.setLocale, (event, input: unknown) => {
    assertSender(event);
    if (input !== "zh" && input !== "en") {
      throw new Error("Unsupported desktop locale.");
    }
    setLocale(input);
  });
  ipcMain.handle(DesktopIPC.setUpdateChannel, async (event, input: unknown) => {
    assertSender(event);
    await updater.setChannel(parseUpdateChannel(input));
    return updater.currentStatus();
  });

  return () => {
    driveDownloads.dispose();
    ipcMain.removeHandler(DesktopIPC.driveUploadSource);
    ipcMain.removeHandler(DesktopIPC.driveDownload);
    notifications.dispose();
    ipcMain.removeHandler(DesktopIPC.showTurnNotification);
    ipcMain.removeHandler(DesktopIPC.getRuntimeInfo);
    ipcMain.removeHandler(DesktopIPC.openOAuth);
    ipcMain.removeHandler(DesktopIPC.restoreFocusAfterDialog);
    ipcMain.removeHandler(DesktopIPC.checkForUpdates);
    ipcMain.removeHandler(DesktopIPC.getUpdateStorage);
    ipcMain.removeHandler(DesktopIPC.cleanUpdateStorage);
    ipcMain.removeHandler(DesktopIPC.installDownloadedUpdate);
    ipcMain.removeHandler(DesktopIPC.restartSidecar);
    ipcMain.removeHandler(DesktopIPC.notifyRendererReady);
    ipcMain.removeHandler(DesktopIPC.showWindow);
    ipcMain.removeHandler(DesktopIPC.setThemeSource);
    ipcMain.removeHandler(DesktopIPC.setLocale);
    ipcMain.removeHandler(DesktopIPC.setUpdateChannel);
  };
}

function parseUpdateChannel(input: unknown): DesktopUpdateChannel {
  if (input === "release" || input === "beta") {
    return input;
  }
  throw new Error("Desktop update channel must be release or beta.");
}

function parseOAuthInput(input: unknown): DesktopOAuthInput {
  if (!input || typeof input !== "object" || Array.isArray(input)) {
    throw new Error("OAuth request is invalid.");
  }
  const source = input as Record<string, unknown>;
  if (
    source.purpose !== "opencsg-auth" &&
    source.purpose !== "github-connector" &&
    source.purpose !== "gitlab-connector" &&
    source.purpose !== "kling-connector"
  ) {
    throw new Error("OAuth purpose is invalid.");
  }
  const allowHTTP = source.purpose === "opencsg-auth";
  const isSafeURL = allowHTTP ? isSafeWebURL : isSafeHTTPSURL;
  if (typeof source.url !== "string" || !isSafeURL(source.url)) {
    throw new Error(
      `OAuth URL must be an ${allowHTTP ? "HTTP or HTTPS" : "HTTPS"} URL without embedded credentials.`,
    );
  }
  return { purpose: source.purpose, url: source.url };
}

async function authorizeOAuthHost(
  window: BrowserWindow,
  purpose: OAuthPurpose,
  rawURL: string,
  locale: DesktopLocale,
): Promise<boolean> {
  const hostname = new URL(rawURL).hostname.toLowerCase();
  if (purpose === "github-connector") {
    if (hostname !== "github.com") {
      throw new Error("GitHub OAuth must use github.com.");
    }
    return true;
  }
  if (purpose === "kling-connector") {
    if (hostname !== "klingai.com") {
      throw new Error("Kling OAuth must use klingai.com.");
    }
    return true;
  }
  if (purpose === "gitlab-connector") {
    if (confirmedCustomOAuthHosts.has(hostname)) {
      return true;
    }
    const result = await dialog.showMessageBox(window, {
      type: "question",
      buttons: [
        translateDesktopMessage(locale, "oauthOpenButton"),
        translateDesktopMessage(locale, "oauthCancelButton"),
      ],
      defaultId: 1,
      cancelId: 1,
      noLink: true,
      title: translateDesktopMessage(locale, "oauthGitLabTitle"),
      message: translateDesktopMessage(locale, "oauthMessage", { hostname }),
      detail: translateDesktopMessage(locale, "oauthGitLabDetail"),
    });
    if (result.response !== 0) return false;
    confirmedCustomOAuthHosts.add(hostname);
    return true;
  }
  if (isKnownOpenCSGHost(hostname) || confirmedCustomOAuthHosts.has(hostname)) {
    return true;
  }
  const result = await dialog.showMessageBox(window, {
    type: "question",
    buttons: [
      translateDesktopMessage(locale, "oauthOpenButton"),
      translateDesktopMessage(locale, "oauthCancelButton"),
    ],
    defaultId: 1,
    cancelId: 1,
    noLink: true,
    title: translateDesktopMessage(locale, "oauthGenericTitle"),
    message: translateDesktopMessage(locale, "oauthMessage", { hostname }),
    detail: translateDesktopMessage(locale, "oauthGenericDetail"),
  });
  if (result.response !== 0) {
    return false;
  }
  confirmedCustomOAuthHosts.add(hostname);
  return true;
}

function isKnownOpenCSGHost(hostname: string): boolean {
  return ["opencsg.com", "opencsg.cn", "csghub.com"].some(
    (domain) => hostname === domain || hostname.endsWith(`.${domain}`),
  );
}
