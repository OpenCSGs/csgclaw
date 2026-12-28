export type BrowserBounds = { x: number; y: number; width: number; height: number };
export type DesktopBrowserRequest = { id: string } & (
  | { action: "sync"; url: string; visible: boolean; bounds: BrowserBounds; adoptOnly?: boolean }
  | { action: "navigate"; url: string }
  | { action: "previewHTML"; html: string; sourceKey: string }
  | { action: "releaseHTML" }
  | { action: "reload" | "back" | "forward" | "close" }
);
export type DesktopBrowserState = {
  id: string;
  url: string;
  loading: boolean;
  canGoBack: boolean;
  canGoForward: boolean;
  error?: string;
  popupURL?: string;
  shortcut?: "escape";
};

export type DesktopPlatform = "darwin" | "win32" | "linux";
export type DesktopOAuthPurpose = "opencsg-auth" | "github-connector" | "gitlab-connector" | "kling-connector";
export type DesktopThemeSource = "system" | "light" | "dark";
export type DesktopWindowChromeAppearance = "default" | "onboarding";
export type DesktopUpdateChannel = "release" | "beta";

export type DesktopRuntimeInfo = {
  platform: DesktopPlatform;
  arch: string;
  appVersion: string;
  backendVersion: string;
};

export type DesktopUpdateStorage = {
  currentBytes: number;
  versions: { version: string; bytes: number }[];
  cacheBytes: number;
  reservedBytes: number;
};

export type DesktopUpdateStatus = {
  state: "idle" | "checking" | "available" | "downloading" | "not-available" | "downloaded" | "error" | "unsupported";
  channel: DesktopUpdateChannel;
  currentVersion: string;
  availableVersion?: string;
  message?: string;
};

export type DesktopTurnNotification = { id: string; title: string; body: string; roomID: string; silent: boolean };

export type DesktopWindowState = { focused: boolean; fullscreen: boolean };

export type DesktopDrivePart =
  | { action: "write"; id: string; offset: number; bytes: ArrayBuffer }
  | { action: "publish"; id: string; filename: string; size: number; hashes: string[]; lengths?: number[] }
  | { action: "discard"; id: string };

export type DesktopBridge = {
  rememberDriveUpload?(file: File): Promise<string>;
  readDriveUpload?(id: string, offset: number): Promise<ArrayBuffer>;
  forgetDriveUpload?(id: string): Promise<void>;
  getFilePath?(file: File): string;
  getWindowState(): Promise<DesktopWindowState>;
  onWindowState(listener: (state: DesktopWindowState) => void): () => void;
  browserCommand(input: DesktopBrowserRequest): Promise<DesktopBrowserState | null>;
  onBrowserState(listener: (state: DesktopBrowserState) => void): () => void;
  driveDownloadPart?(request: DesktopDrivePart): Promise<{ id: string; filename: string } | "invalid" | void>;
  driveDownload?(
    request:
      | { action: "save"; url: string; filename: string }
      | { action: "cancel"; url: string }
      | { action: "reveal" | "forget"; id: string },
  ): Promise<{ id: string; filename: string } | void>;
  getRuntimeInfo(): Promise<DesktopRuntimeInfo>;
  openOAuth(input: { purpose: DesktopOAuthPurpose; url: string }): Promise<{ opened: boolean }>;
  // Optional so newer Web UIs remain compatible with older desktop shells.
  restoreFocusAfterDialog?(): Promise<void>;
  checkForUpdates(): Promise<DesktopUpdateStatus>;
  getUpdateStorage?(): Promise<DesktopUpdateStorage | null>;
  cleanUpdateStorage?(kind: "versions" | "cache"): Promise<void>;
  installDownloadedUpdate(keepPrevious?: boolean): Promise<void>;
  restartSidecar(): Promise<void>;
  notifyRendererReady?(): Promise<void>;
  showWindow(): Promise<void>;
  showTurnNotification(input: DesktopTurnNotification): Promise<void>;
  onTurnNotificationClick(listener: (roomID: string) => void): () => void;
  setUpdateChannel(channel: DesktopUpdateChannel): Promise<DesktopUpdateStatus>;
  setThemeSource(theme: DesktopThemeSource): Promise<void>;
  // Optional so newer Web UIs remain compatible with older desktop shells.
  setLocale?(locale: "zh" | "en"): Promise<void>;
  // Optional so newer Web UIs remain compatible with older desktop shells.
  setWindowChromeAppearance?(appearance: DesktopWindowChromeAppearance): Promise<void>;
  onUpdateStatus(listener: (status: DesktopUpdateStatus) => void): () => void;
};

declare global {
  interface Window {
    csgclawDesktop?: DesktopBridge;
  }
}

export function getDesktopBridge(): DesktopBridge | null {
  if (typeof window === "undefined") {
    return null;
  }
  const bridge = window.csgclawDesktop;
  return bridge &&
    typeof bridge.getWindowState === "function" &&
    typeof bridge.onWindowState === "function" &&
    typeof bridge.browserCommand === "function" &&
    typeof bridge.onBrowserState === "function" &&
    typeof bridge.getRuntimeInfo === "function" &&
    typeof bridge.openOAuth === "function" &&
    typeof bridge.checkForUpdates === "function" &&
    typeof bridge.installDownloadedUpdate === "function" &&
    typeof bridge.restartSidecar === "function" &&
    typeof bridge.showWindow === "function" &&
    typeof bridge.showTurnNotification === "function" &&
    typeof bridge.onTurnNotificationClick === "function" &&
    typeof bridge.setUpdateChannel === "function" &&
    typeof bridge.setThemeSource === "function" &&
    typeof bridge.onUpdateStatus === "function"
    ? bridge
    : null;
}
