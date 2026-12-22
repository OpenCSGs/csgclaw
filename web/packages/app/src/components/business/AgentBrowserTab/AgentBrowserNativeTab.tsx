import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ArrowLeft, ArrowRight, Camera, ExternalLink, RefreshCw } from "lucide-react";
import { Button, TextInput, Tooltip } from "@/components/ui";
import {
  browserScreenshotURL,
  releaseBrowserControl,
  renewBrowserControl,
  takeBrowserControl,
  type BrowserSession,
} from "@/api/browser";
import { normalizeBrowserURL } from "@/models/fileReferences";
import type { TranslateFn } from "@/models/conversations";
import { useNativeBrowser } from "../ChatSidePanel/useNativeBrowser";
import styles from "./AgentBrowserTab.module.css";

/**
 * 桌面原生分支：页面由 Electron WebContentsView 承载，地址栏与导航按钮直接驱动原生
 * 视图（bridge），只有接管/交还控制权仍经过 Go API。不轮询截图，不渲染辅助输入条。
 */
export function AgentBrowserNativeTab({
  roomID,
  session,
  active,
  t,
  onPopup,
}: {
  roomID: string;
  session: BrowserSession;
  active: boolean;
  t: TranslateFn;
  onPopup?: (url: string) => void;
}) {
  const [address, setAddress] = useState(session.url);
  const [viewURL, setViewURL] = useState(session.url);
  const [controlToken, setControlToken] = useState("");
  const [expired, setExpired] = useState(false);
  const [settling, setSettling] = useState(false);
  const [changing, setChanging] = useState(false);
  const changingRef = useRef(false);
  const [error, setError] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const mounted = useRef(true);
  const controlEpoch = useRef(0);
  const confirmed = useRef(false);
  const native = useNativeBrowser({
    id: session.id,
    keepAlive: true,
    adoptExisting: true,
    url: viewURL,
    active,
    onNavigate: (url) => {
      setViewURL(url);
      setAddress(url);
    },
    onPopup: (url) => {
      if (onPopup) onPopup(url);
      else window.open(url, "_blank", "noopener,noreferrer");
    },
  });
  useLayoutEffect(() => {
    const epoch = ++controlEpoch.current;
    return () => {
      controlEpoch.current = epoch + 1;
    };
  }, [roomID, session.id, active]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  useEffect(() => {
    if (!controlToken || !active) return;
    return () => {
      void releaseBrowserControl(roomID, session.id, controlToken).catch(() => {});
    };
  }, [roomID, session.id, active, controlToken]);
  // 原生模式下用户的操作不经过 Go，控制租约只能靠心跳续期；续期失败说明 Go 已把
  // 页面交还 Agent，这里同步收起接管态。
  useEffect(() => {
    if (!controlToken || !active) return;
    let alive = true;
    const timer = window.setInterval(() => {
      void renewBrowserControl(roomID, session.id, controlToken).catch((cause) => {
        if (!alive || (cause as { status?: number } | null)?.status !== 409) return;
        confirmed.current = false;
        setControlToken("");
        setExpired(true);
        setError(false);
      });
    }, 10000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [roomID, session.id, controlToken, active]);
  useEffect(() => {
    if (!active) {
      setControlToken("");
      setExpired(false);
      setSettling(false);
      confirmed.current = false;
    }
  }, [active]);
  // 会话初始 url 为空时，等后端（Go 轮询）补上地址后再交给原生视图。
  useEffect(() => {
    if (!viewURL && session.url) {
      setViewURL(session.url);
      setAddress(session.url);
    }
  }, [session.url, viewURL]);
  // 原生模式下用户操作不经过 Go，控制租约没有请求来续期。父级每 2s 轮询会话，
  // 用 user_controlled 的 true → false 变化识别租约到期或已被收回。
  useEffect(() => {
    if (!controlToken) {
      confirmed.current = false;
      return;
    }
    if (!active) return;
    if (session.user_controlled) {
      confirmed.current = true;
      return;
    }
    if (confirmed.current) {
      confirmed.current = false;
      setControlToken("");
      setExpired(true);
      setError(false);
    }
  }, [controlToken, session.user_controlled, active]);
  useEffect(() => {
    if (settling && !session.user_controlled) setSettling(false);
  }, [settling, session.user_controlled]);
  async function toggleControl() {
    if (changingRef.current) return;
    const epoch = controlEpoch.current;
    const releasing = Boolean(controlToken);
    changingRef.current = true;
    setChanging(true);
    setError(false);
    try {
      if (releasing) {
        await releaseBrowserControl(roomID, session.id, controlToken);
        if (!mounted.current) return;
        setControlToken("");
        setExpired(false);
        setSettling(true);
        confirmed.current = false;
      } else {
        const control = await takeBrowserControl(roomID, session.id);
        if (!mounted.current || !active || epoch !== controlEpoch.current) {
          await releaseBrowserControl(roomID, session.id, control.token);
          return;
        }
        confirmed.current = false;
        setExpired(false);
        setSettling(false);
        setControlToken(control.token);
      }
    } catch (cause) {
      if (mounted.current) {
        const api = cause as { status?: number; code?: string } | null;
        if (releasing && (api?.status === 409 || api?.code === "browser_control_required")) {
          setControlToken("");
          setExpired(true);
          confirmed.current = false;
        } else {
          setError(true);
        }
      }
    } finally {
      changingRef.current = false;
      if (mounted.current) setChanging(false);
    }
  }
  const otherControlled = Boolean(session.user_controlled) && !controlToken && !settling && !expired;
  const hint = expired
    ? t("chatAgentBrowserControlExpired")
    : controlToken
      ? t("chatAgentBrowserDesktopControlled")
      : otherControlled
        ? t("chatAgentBrowserOtherControl")
        : t("chatAgentBrowserDesktopAgent");
  const canGoBack = native.state?.canGoBack ?? session.can_go_back;
  const canGoForward = native.state?.canGoForward ?? session.can_go_forward;
  const pageURL = native.state?.url || viewURL || session.url;
  const toolbarButton = (
    label: string,
    icon: ReactNode,
    action: "reload" | "back" | "forward",
    disabled = false,
  ) => (
    <Tooltip content={label}>
      <span className="inline-flex">
        <Button
          iconOnly
          size="sm"
          variant="tertiaryGray"
          aria-label={label}
          disabled={disabled || !native.available}
          onClick={() => void native.command(action)}
        >
          {icon}
        </Button>
      </span>
    </Tooltip>
  );
  return (
    <section className={styles.root} aria-label={t("chatAgentBrowser")} aria-busy={changing}>
      <form
        className={styles.toolbar}
        onSubmit={(event) => {
          event.preventDefault();
          if (!native.available) return;
          const url = normalizeBrowserURL(address);
          setInvalid(!url);
          if (!url) return;
          setAddress(url);
          if (url === viewURL) void native.command("reload");
          else setViewURL(url);
        }}
      >
        {toolbarButton(t("chatBrowserBack"), <ArrowLeft size={16} />, "back", !canGoBack)}
        {toolbarButton(t("chatBrowserForward"), <ArrowRight size={16} />, "forward", !canGoForward)}
        {toolbarButton(t("chatRefresh"), <RefreshCw size={16} />, "reload")}
        <TextInput
          className={styles.address}
          size="sm"
          aria-label={t("chatBrowserAddress")}
          value={address}
          disabled={!native.available}
          aria-invalid={invalid}
          onChange={(event) => {
            setAddress(event.target.value);
            setInvalid(false);
          }}
          autoCapitalize="none"
          spellCheck={false}
        />
        <Tooltip content={t("chatBrowserScreenshot")}>
          <a
            className={styles.link}
            href={`${browserScreenshotURL(roomID, session.id)}?full_page=true`}
            download="browser.png"
            aria-label={t("chatBrowserScreenshot")}
          >
            <Camera size={16} />
          </a>
        </Tooltip>
        <Tooltip content={t("chatBrowserSystem")}>
          {pageURL ? (
            <a
              className={styles.link}
              href={pageURL}
              target="_blank"
              rel="noopener noreferrer"
              aria-label={t("chatBrowserSystem")}
            >
              <ExternalLink size={16} />
            </a>
          ) : (
            <span className={styles.link} aria-hidden="true">
              <ExternalLink size={16} />
            </span>
          )}
        </Tooltip>
      </form>
      <div className={styles.control}>
        <p className={styles.hint}>{hint}</p>
        <Button
          size="sm"
          variant="secondaryGray"
          disabled={changing || otherControlled}
          onClick={() => void toggleControl()}
        >
          {t(
            changing
              ? "chatAgentBrowserControlPending"
              : controlToken
                ? "chatAgentBrowserReleaseControl"
                : "chatAgentBrowserTakeControl",
          )}
        </Button>
      </div>
      {invalid ? (
        <div role="alert" className={styles.status}>
          {t("chatBrowserInvalid")}
        </div>
      ) : null}
      {error ? (
        <div className={styles.status} role="alert">
          <span>{t("chatAgentBrowserFailed")}</span>
          <Button size="sm" variant="secondaryGray" onClick={() => void toggleControl()}>
            {t("chatBrowserRetry")}
          </Button>
        </div>
      ) : null}
      {native.failed ? (
        <div className={styles.status} role="alert">
          <span>{t("chatBrowserLoadFailed")}</span>
          <Button size="sm" variant="secondaryGray" onClick={() => void native.command("reload")}>
            {t("chatBrowserRetry")}
          </Button>
        </div>
      ) : null}
      <div className={styles.native} ref={native.hostRef} data-chat-browser-tab>
        {!native.state?.url && !native.failed ? (
          <div className={styles.status} role="status">
            {t("chatAgentBrowserLoading")}
          </div>
        ) : null}
      </div>
    </section>
  );
}
