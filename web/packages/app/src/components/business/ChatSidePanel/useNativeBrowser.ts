import { createUUID } from "@/shared/lib/uuid";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  getDesktopBridge,
  type DesktopBrowserRequest,
  type DesktopBrowserState,
} from "@/shared/platform/desktopBridge";

export function useNativeBrowser({
  url,
  active,
  onNavigate,
  onPopup,
  id: externalID,
  keepAlive = false,
  adoptExisting = false,
}: {
  url: string;
  active: boolean;
  onNavigate: (url: string) => void;
  onPopup: (url: string) => void;
  /** 复用外部指定的视图 id（例如 Go 会话 id），省略时生成随机 id。 */
  id?: string;
  /** 卸载时不关闭视图，只把视图隐藏，交给后端会话继续持有。 */
  keepAlive?: boolean;
  /**
   * 视图可能已由后端/上一次挂载创建并停在比 `url` 更新的页面：首次挂载只发 sync
   * （缺视图时才由 sync 按 url 创建），不要用 navigate 把页面拉回旧地址。
   */
  adoptExisting?: boolean;
}) {
  const bridge = getDesktopBridge();
  const [generatedID] = useState(() => createUUID());
  const id = externalID || generatedID;
  const hostRef = useRef<HTMLDivElement>(null);
  const [state, setState] = useState<DesktopBrowserState | null>(null);
  const currentPageURL = useRef("");
  const [failure, setFailure] = useState(false);
  const lastSync = useRef<Extract<DesktopBrowserRequest, { action: "sync" }> | null>(null);
  // Whether the view is managed externally (Go control RPC / CDP) so this hook
  // only syncs layout/visibility and never issues renderer-initiated navigations.
  const callbacks = useRef({ url, onNavigate, onPopup });
  useLayoutEffect(() => {
    callbacks.current = { url, onNavigate, onPopup };
  }, [url, onNavigate, onPopup]);
  useEffect(() => {
    if (!bridge) return;
    const unsubscribe = bridge.onBrowserState((next) => {
      if (next.id !== id) return;
      if (next.shortcut === "escape") {
        hostRef.current
          ?.closest("[data-chat-browser-tab]")
          ?.querySelector<HTMLInputElement>("input")
          ?.focus({ preventScroll: true });
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
        return;
      }
      if (next.popupURL) {
        callbacks.current.onPopup(next.popupURL);
        return;
      }
      currentPageURL.current = next.url;
      setState(next);
      if (next.url && next.url !== callbacks.current.url && !next.error) callbacks.current.onNavigate(next.url);
    });
    return () => {
      unsubscribe();
      if (keepAlive) {
        const last = lastSync.current;
        void bridge
          .browserCommand(
            last
              ? { ...last, id, visible: false, ...(adoptExisting ? { adoptOnly: true } : {}) }
              : {
                  id,
                  action: "sync",
                  url: "",
                  visible: false,
                  bounds: { x: 0, y: 0, width: 0, height: 0 },
                  ...(adoptExisting ? { adoptOnly: true } : {}),
                },
          )
          .catch(() => {});
      } else {
        void bridge.browserCommand({ id, action: "close" }).catch(() => {});
      }
    };
  }, [bridge, id, keepAlive, adoptExisting]);
  useEffect(() => {
    if (!bridge || !url || url === currentPageURL.current || adoptExisting) return;
    currentPageURL.current = url;
    setFailure(false);
    void bridge.browserCommand({ id, action: "navigate", url }).catch(() => setFailure(true));
  }, [bridge, id, url, adoptExisting]);
  const failed = failure || Boolean(state?.error);
  useEffect(() => {
    if (!bridge || !url) return;
    let alive = true;
    let frame = 0;
    let lastLayout = "";
    const sync = () => {
      frame = 0;
      const host = hostRef.current;
      if (!host) return;
      const rect = host.getBoundingClientRect();
      const covered = Array.from(
        document.querySelectorAll<HTMLElement>(
          '[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], .header-popover, [data-radix-popper-content-wrapper]',
        ),
      ).some((node) => {
        if (node.contains(host)) return false;
        if (
          node.hasAttribute("data-radix-popper-content-wrapper") &&
          !node.querySelector('[data-state="open"]:not([role="tooltip"])')
        )
          return false;
        const style = getComputedStyle(node),
          box = node.getBoundingClientRect();
        return (
          style.display !== "none" &&
          style.visibility !== "hidden" &&
          style.opacity !== "0" &&
          box.width > 0 &&
          box.height > 0 &&
          box.left < rect.right &&
          box.right > rect.left &&
          box.top < rect.bottom &&
          box.bottom > rect.top
        );
      });
      const request = {
        id,
        action: "sync" as const,
        url,
        visible: active && !failed && !covered && document.visibilityState !== "hidden",
        bounds: { x: rect.x, y: rect.y, width: rect.width, height: rect.height },
        ...(adoptExisting ? { adoptOnly: true } : {}),
      };
      const signature = JSON.stringify(request);
      if (signature === lastLayout) return;
      lastLayout = signature;
      lastSync.current = request;
      void bridge
        .browserCommand(request)
        .then((next) => {
          if (alive && next) setState(next);
        })
        .catch(() => {
          if (alive) setFailure(true);
        });
    };
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(sync);
    };
    const resize = new ResizeObserver(schedule);
    if (hostRef.current) resize.observe(hostRef.current);
    const overlays = new MutationObserver(schedule);
    overlays.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ["data-state", "hidden", "open", "style", "class"],
    });
    window.addEventListener("resize", schedule);
    const dialog = hostRef.current?.closest('[role="dialog"]');
    dialog?.addEventListener("animationend", schedule);
    document.addEventListener("visibilitychange", schedule);
    schedule();
    return () => {
      alive = false;
      cancelAnimationFrame(frame);
      resize.disconnect();
      overlays.disconnect();
      window.removeEventListener("resize", schedule);
      dialog?.removeEventListener("animationend", schedule);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [bridge, id, url, active, failed, adoptExisting]);
  async function command(action: "reload" | "back" | "forward") {
    if (!bridge) return;
    setFailure(false);
    try {
      const next = await bridge.browserCommand({ id, action });
      if (next) setState(next);
    } catch {
      setFailure(true);
    }
  }
  return { available: Boolean(bridge), hostRef, state, failed, command };
}
