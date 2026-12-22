// Desktop-shell copy for surfaces the Web UI cannot reach: the tray menu, the
// macOS application menu, and the native dialogs shown before/without a window.
// The renderer language selection arrives through DesktopIPC.setLocale; until it
// does, the system locale decides, so startup never shows an empty label.

export type DesktopLocale = "zh" | "en";

export type DesktopMessageKey =
  | "trayOpen"
  | "trayQuit"
  | "appMenuQuit"
  | "appMenuEdit"
  | "appMenuView"
  | "appMenuReload"
  | "appMenuWindow"
  | "appMenuOpen"
  | "recoveryRetry"
  | "recoveryOpenLogs"
  | "recoveryQuit"
  | "sidecarRecoveryTitle"
  | "sidecarRecoveryUnexpectedStop"
  | "windowRecoveryTitle"
  | "windowRecoveryReload"
  | "windowRecoveryDetail"
  | "startupFailureTitle"
  | "oauthGitLabTitle"
  | "oauthGenericTitle"
  | "oauthOpenButton"
  | "oauthCancelButton"
  | "oauthMessage"
  | "oauthGitLabDetail"
  | "oauthGenericDetail"
  | "updateCleanupUnavailable"
  | "quitTitle"
  | "quitMessage"
  | "quitConfirm"
  | "quitCancel";

export type DesktopMessageParams = Readonly<Record<string, string>>;

const zh: Readonly<Record<DesktopMessageKey, string>> = {
  trayOpen: "打开 CSGClaw",
  trayQuit: "退出",
  appMenuQuit: "退出 CSGClaw",
  appMenuEdit: "编辑",
  appMenuView: "视图",
  appMenuReload: "重新加载",
  appMenuWindow: "窗口",
  appMenuOpen: "打开 CSGClaw",
  recoveryRetry: "重试",
  recoveryOpenLogs: "打开日志目录",
  recoveryQuit: "退出",
  sidecarRecoveryTitle: "CSGClaw 启动失败",
  sidecarRecoveryUnexpectedStop: "本地 CSGClaw 服务意外停止。",
  windowRecoveryTitle: "CSGClaw 窗口已停止",
  windowRecoveryReload: "重新加载窗口",
  windowRecoveryDetail: "本地服务仍在运行。重新加载仅重建桌面窗口。",
  startupFailureTitle: "CSGClaw 启动失败",
  oauthGitLabTitle: "打开 GitLab 认证页面？",
  oauthGenericTitle: "打开认证页面？",
  oauthOpenButton: "在浏览器中打开",
  oauthCancelButton: "取消",
  oauthMessage: "CSGClaw 希望在浏览器中打开 {hostname}。",
  oauthGitLabDetail: "仅当你确认这是自己配置的 GitLab 实例时才继续。",
  oauthGenericDetail: "仅当你确认这是你选择的 OpenCSG 环境时才继续。",
  updateCleanupUnavailable: "更新将继续。无法安排自动清理，重启后可在设置的“版本与更新”中手动清理。",
  quitTitle: "退出 CSGClaw？",
  quitMessage: "退出后，本地 CSGClaw 服务和所有正在运行的智能体都会停止。",
  quitConfirm: "退出 CSGClaw",
  quitCancel: "继续运行",
};

const en: Readonly<Record<DesktopMessageKey, string>> = {
  trayOpen: "Open CSGClaw",
  trayQuit: "Quit",
  appMenuQuit: "Quit CSGClaw",
  appMenuEdit: "Edit",
  appMenuView: "View",
  appMenuReload: "Reload",
  appMenuWindow: "Window",
  appMenuOpen: "Open CSGClaw",
  recoveryRetry: "Retry",
  recoveryOpenLogs: "Open Logs",
  recoveryQuit: "Quit",
  sidecarRecoveryTitle: "CSGClaw could not start",
  sidecarRecoveryUnexpectedStop: "The local CSGClaw service stopped unexpectedly.",
  windowRecoveryTitle: "CSGClaw window stopped",
  windowRecoveryReload: "Reload Window",
  windowRecoveryDetail: "The local service is still running. Reloading only recreates the desktop window.",
  startupFailureTitle: "CSGClaw failed to start",
  oauthGitLabTitle: "Open GitLab authentication site?",
  oauthGenericTitle: "Open authentication site?",
  oauthOpenButton: "Open in Browser",
  oauthCancelButton: "Cancel",
  oauthMessage: "CSGClaw wants to open {hostname} in your browser.",
  oauthGitLabDetail: "Only continue if this is the GitLab instance you configured.",
  oauthGenericDetail: "Only continue if this is the OpenCSG environment you selected.",
  updateCleanupUnavailable:
    "The update will continue without automatic cleanup. After restarting, open Version & updates in Settings to clean up manually.",
  quitTitle: "Quit CSGClaw?",
  quitMessage: "Quitting stops the local CSGClaw service and any running agents.",
  quitConfirm: "Quit CSGClaw",
  quitCancel: "Keep Running",
};

const catalogs: Readonly<Record<DesktopLocale, Readonly<Record<DesktopMessageKey, string>>>> = {
  zh,
  en,
};

// An explicit in-app choice always wins; otherwise Chinese locales map to zh and
// everything else (including invalid input) falls back to English.
export function resolveDesktopLocale(
  preferred: DesktopLocale | undefined,
  systemLocale: string,
): DesktopLocale {
  if (preferred === "zh" || preferred === "en") {
    return preferred;
  }
  return /^zh(?:[-_]|$)/i.test(systemLocale) ? "zh" : "en";
}

export function desktopMessages(locale: DesktopLocale): Readonly<Record<DesktopMessageKey, string>> {
  return catalogs[locale];
}

export function translateDesktopMessage(
  locale: DesktopLocale,
  key: DesktopMessageKey,
  params?: DesktopMessageParams,
): string {
  const template = desktopMessages(locale)[key];
  if (!params) {
    return template;
  }
  return template.replace(/\{(\w+)\}/g, (match, name: string) => {
    const value = params[name];
    return value === undefined ? match : value;
  });
}
