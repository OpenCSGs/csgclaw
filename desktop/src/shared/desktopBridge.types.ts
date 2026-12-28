import type {
  DesktopBrowserRequest,
  DesktopBrowserState,
} from "./desktopBrowser.types";
import { DesktopPlatform } from "./desktopEnvironment";

export { DesktopPlatform } from "./desktopEnvironment";

export const DesktopIPC = {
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

export type OAuthPurpose =
  | "opencsg-auth"
  | "github-connector"
  | "gitlab-connector"
  | "kling-connector";
export type DesktopThemeSource = "system" | "light" | "dark";
export type DesktopWindowChromeAppearance = "default" | "onboarding";
export type DesktopUpdateChannel = "release" | "beta";

export type DesktopRuntimeInfo = {
  platform: DesktopPlatform;
  arch: string;
  appVersion: string;
  backendVersion: string;
};

export type DesktopOAuthInput = {
  purpose: OAuthPurpose;
  url: string;
};

export type DesktopUpdateState =
  | "idle"
  | "checking"
  | "available"
  | "downloading"
  | "not-available"
  | "downloaded"
  | "error"
  | "unsupported";

export type DesktopUpdateStorage = {
  currentBytes: number;
  versions: { version: string; bytes: number }[];
  cacheBytes: number;
  reservedBytes: number;
};

export type DesktopUpdateStatus = {
  state: DesktopUpdateState;
  /** Installed channel derived from currentVersion, never a pending switch target. */
  channel: DesktopUpdateChannel;
  currentVersion: string;
  availableVersion?: string;
  message?: string;
};

export type DesktopTurnNotification = {
  silent: boolean;
  id: string;
  title: string;
  body: string;
  roomID: string;
};

export type DesktopWindowState = { focused: boolean; fullscreen: boolean };

export type DesktopDrivePart =
  | { action: "write"; id: string; offset: number; bytes: ArrayBuffer }
  | { action: "publish"; id: string; filename: string; size: number; hashes: string[]; lengths?: number[] }
  | { action: "discard"; id: string };

export type DesktopDriveDownload =
  | { action: "save"; url: string; filename: string }
  | { action: "cancel"; url: string }
  | { action: "reveal"; id: string }
  | { action: "forget"; id: string };

export type DesktopSavedDownload = { id: string; filename: string };

export type DesktopBridge = {
  rememberDriveUpload?(file: File): Promise<string>;
  readDriveUpload?(id: string, offset: number): Promise<ArrayBuffer>;
  forgetDriveUpload?(id: string): Promise<void>;
  getFilePath(file: File): string;
  getWindowState(): Promise<DesktopWindowState>;
  onWindowState(listener: (state: DesktopWindowState) => void): () => void;
  browserCommand(
    input: DesktopBrowserRequest,
  ): Promise<DesktopBrowserState | null>;
  onBrowserState(listener: (state: DesktopBrowserState) => void): () => void;
  driveDownloadPart(request: DesktopDrivePart): Promise<DesktopSavedDownload | "invalid" | void>;
  driveDownload(request: DesktopDriveDownload): Promise<DesktopSavedDownload | void>;
  getRuntimeInfo(): Promise<DesktopRuntimeInfo>;
  openOAuth(input: DesktopOAuthInput): Promise<{ opened: boolean }>;
  restoreFocusAfterDialog(): Promise<void>;
  checkForUpdates(): Promise<DesktopUpdateStatus>;
  getUpdateStorage(): Promise<DesktopUpdateStorage | null>;
  cleanUpdateStorage(kind: "versions" | "cache"): Promise<void>;
  installDownloadedUpdate(keepPrevious?: boolean): Promise<void>;
  restartSidecar(): Promise<void>;
  notifyRendererReady(): Promise<void>;
  showWindow(): Promise<void>;
  showTurnNotification(input: DesktopTurnNotification): Promise<void>;
  onTurnNotificationClick(listener: (roomID: string) => void): () => void;
  setThemeSource(theme: DesktopThemeSource): Promise<void>;
  setLocale(locale: "zh" | "en"): Promise<void>;
  setWindowChromeAppearance?(
    appearance: DesktopWindowChromeAppearance,
  ): Promise<void>;
  setUpdateChannel(channel: DesktopUpdateChannel): Promise<DesktopUpdateStatus>;
  onUpdateStatus(listener: (status: DesktopUpdateStatus) => void): () => void;
};
