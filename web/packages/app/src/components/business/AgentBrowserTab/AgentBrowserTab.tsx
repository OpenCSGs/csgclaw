import type { BrowserSession } from "@/api/browser";
import type { TranslateFn } from "@/models/conversations";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";
import { AgentBrowserNativeTab } from "./AgentBrowserNativeTab";
import { AgentBrowserStreamTab } from "./AgentBrowserStreamTab";

/**
 * 桌面环境下 host=desktop 且存在桌面桥时使用 Electron 原生 WebContentsView；
 * 其余情况（服务端会话、旧版桌面客户端、浏览器）保持原有流式截图面板。
 */
export function AgentBrowserTab({
  roomID,
  session,
  active,
  t,
  initialToken,
  onInitialTokenConsumed,
}: {
  roomID: string;
  session: BrowserSession;
  active: boolean;
  t: TranslateFn;
  initialToken?: string;
  onInitialTokenConsumed?: () => void;
}) {
  if (session.host === "desktop" && getDesktopBridge()) {
    return <AgentBrowserNativeTab roomID={roomID} session={session} active={active} t={t} />;
  }
  return (
    <AgentBrowserStreamTab
      roomID={roomID}
      session={session}
      active={active}
      t={t}
      initialToken={initialToken}
      onInitialTokenConsumed={onInitialTokenConsumed}
      desktopUnavailable={session.host === "desktop"}
    />
  );
}
