import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ArrowLeft, ArrowRight, Camera, ExternalLink, RefreshCw } from "lucide-react";
import { Button, TextInput, Tooltip } from "@/components/ui";
import {
  browserCommand,
  takeBrowserControl,
  releaseBrowserControl,
  BrowserControlExpired,
  browserScreenshotURL,
  fetchBrowserFrame,
  watchBrowserFrames,
  type BrowserCommand,
  type BrowserSession,
} from "@/api/browser";
import { normalizeBrowserURL } from "@/models/fileReferences";
import type { TranslateFn } from "@/models/conversations";
import { useBrowserPointer } from "./useBrowserPointer";
import styles from "./AgentBrowserTab.module.css";

const viewActions = new Set(["resize", "scroll", "navigate", "back", "forward", "reload"]);

const keys = new Set([
  "Enter",
  "Space",
  "Tab",
  "Escape",
  "Backspace",
  "Delete",
  "ArrowDown",
  "ArrowUp",
  "ArrowLeft",
  "ArrowRight",
  "Home",
  "End",
  "PageDown",
  "PageUp",
]);

export function AgentBrowserStreamTab({
  roomID,
  session,
  active,
  t,
  desktopUnavailable = false,
  initialToken = "",
  onInitialTokenConsumed,
}: {
  roomID: string;
  session: BrowserSession;
  active: boolean;
  t: TranslateFn;
  /** 后端希望使用桌面原生视图，但当前没有桌面桥。 */
  desktopUnavailable?: boolean;
  initialToken?: string;
  onInitialTokenConsumed?: () => void;
}) {
  const [address, setAddress] = useState(session.url);
  const [frame, setFrame] = useState("");
  const [controlToken, setControlToken] = useState(initialToken);
  const [frameControl, setFrameControl] = useState("");
  const [frameRevision, setFrameRevision] = useState("");
  const [inputReady, setInputReady] = useState(false);
  const [capturedView, setCapturedView] = useState(0);
  const viewEpoch = useRef(0);
  const pendingViewChanges = useRef(0);
  const displayedRevision = useRef("");
  const [changing, setChanging] = useState(false);
  const changingRef = useRef(false);
  const controlled = Boolean(controlToken && frameControl === controlToken && frameRevision && inputReady);
  const [error, setError] = useState(false);
  const [busy, setBusy] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const [retry, setRetry] = useState(0);
  const image = useRef<HTMLImageElement>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const queue = useRef(Promise.resolve());
  const mounted = useRef(true);
  const initialTokenConsumed = useRef(false);
  const controlEpoch = useRef(0);
  useLayoutEffect(() => {
    const epoch = ++controlEpoch.current;
    return () => {
      controlEpoch.current = epoch + 1;
    };
  }, [roomID, session.id, active]);
  const revision = useRef(0);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  useEffect(() => {
    if (initialTokenConsumed.current) return;
    initialTokenConsumed.current = true;
    onInitialTokenConsumed?.();
  }, [onInitialTokenConsumed]);
  useEffect(() => {
    setAddress(session.url);
  }, [session.url]);
  const streamListener = useRef<{ frame: (revision: string, blob?: Blob) => void; offline: () => void } | null>(null);
  const refreshFrame = useRef<() => void>(() => {});
  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let objectURL = "";
    let streaming = false;
    let fetching = false;
    let baseline = "";
    let pending = false;
    let paint = 0;
    let latest: Blob | undefined;
    function display(blob: Blob, revision: string, epoch: number) {
      const next = URL.createObjectURL(blob);
      const previous = objectURL;
      objectURL = next;
      if (controlToken && revision !== displayedRevision.current) setInputReady(false);
      setFrame(next);
      setFrameControl(controlToken);
      setFrameRevision(revision);
      setCapturedView(epoch);
      if (previous) URL.revokeObjectURL(previous);
    }
    // A token-authenticated PNG anchors input after takeover, scroll or navigation.
    // Streaming JPEGs can update pixels but never authorize a different viewport.
    async function poll() {
      if (controller.signal.aborted) return;
      clearTimeout(timer);
      if (fetching) {
        pending = true;
        return;
      }
      fetching = true;
      try {
        const epoch = viewEpoch.current;
        const captured = await fetchBrowserFrame(roomID, session.id, controller.signal, controlToken);
        if (controller.signal.aborted || epoch !== viewEpoch.current || pendingViewChanges.current > 0) return;
        baseline = captured.revision;
        display(captured.blob, baseline, epoch);
      } catch (cause) {
        if (!controller.signal.aborted) {
          baseline = "";
          setError(true);
          setInputReady(false);
          if (cause instanceof BrowserControlExpired) setControlToken("");
        }
      } finally {
        fetching = false;
        if (!controller.signal.aborted && (pending || !streaming || !baseline || controlToken))
          timer = setTimeout(() => void poll(), pending ? 0 : streaming && baseline ? 10000 : 800);
        pending = false;
      }
    }
    refreshFrame.current = () => {
      baseline = "";
      void poll();
    };
    void poll();
    streamListener.current = {
      frame(revision, blob) {
        streaming = true;
        if (!controlToken && baseline) clearTimeout(timer);
        if (fetching || pendingViewChanges.current > 0) return;
        if (revision !== baseline) {
          setInputReady(false);
          baseline = "";
          void poll();
          return;
        }
        if (!blob) return;
        latest = blob;
        if (paint) return;
        const epoch = viewEpoch.current;
        paint = requestAnimationFrame(() => {
          paint = 0;
          if (
            latest &&
            revision === baseline &&
            epoch === viewEpoch.current &&
            !fetching &&
            !pendingViewChanges.current
          )
            display(latest, revision, epoch);
        });
      },
      offline() {
        streaming = false;
        void poll();
      },
    };
    return () => {
      controller.abort();
      streamListener.current = null;
      refreshFrame.current = () => {};
      if (paint) cancelAnimationFrame(paint);
      clearTimeout(timer);
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [roomID, session.id, session.host, active, retry, controlToken]);

  useEffect(() => {
    if (!active || session.host !== "server") return;
    return watchBrowserFrames(
      roomID,
      session.id,
      (revision, blob) => streamListener.current?.frame(revision, blob),
      () => streamListener.current?.offline(),
    );
  }, [roomID, session.id, session.host, active, retry]);

  useEffect(() => {
    if (!controlToken || !active) return;
    return () => {
      void releaseBrowserControl(roomID, session.id, controlToken).catch(() => {});
    };
  }, [roomID, session.id, active, controlToken]);
  useEffect(() => {
    if (!controlToken || !active || session.host !== "server") return;
    const leave = () => {
      void releaseBrowserControl(roomID, session.id, controlToken, true).catch(() => {});
      setControlToken("");
      setInputReady(false);
    };
    window.addEventListener("pagehide", leave);
    return () => {
      window.removeEventListener("pagehide", leave);
    };
  }, [roomID, session.id, session.host, active, controlToken]);
  useEffect(() => {
    if (!active) {
      setControlToken("");
      setInputReady(false);
      setFrame("");
    }
  }, [active]);
  async function toggleControl() {
    const epoch = controlEpoch.current;
    changingRef.current = true;
    setChanging(true);
    setError(false);
    try {
      await queue.current;
      if (!mounted.current || !active || epoch !== controlEpoch.current) return;
      if (controlToken) {
        await releaseBrowserControl(roomID, session.id, controlToken);
        if (mounted.current) setControlToken("");
      } else {
        const control = await takeBrowserControl(roomID, session.id);
        if (!mounted.current || !active || epoch !== controlEpoch.current) {
          await releaseBrowserControl(roomID, session.id, control.token);
          return;
        }
        setFrame("");
        setFrameControl("");
        setFrameRevision("");
        setInputReady(false);
        setControlToken(control.token);
      }
    } catch {
      if (mounted.current) setError(true);
    } finally {
      changingRef.current = false;
      if (mounted.current) setChanging(false);
    }
  }
  function command(value: BrowserCommand) {
    if (changingRef.current || (value.action !== "resize" && (!controlled || pendingViewChanges.current > 0)))
      return Promise.resolve(false);
    if (value.action === "resize" && session.user_controlled && !controlToken) return Promise.resolve(false);
    const changesView = viewActions.has(value.action);
    if (changesView) {
      pendingViewChanges.current++;
      viewEpoch.current++;
      setInputReady(false);
    }
    const current = ++revision.current;
    setBusy(true);
    setError(false);
    const pending = queue.current.then(async () => {
      try {
        if (!mounted.current) return false;
        const result = await browserCommand(roomID, session.id, value, controlToken, frameRevision);
        if (mounted.current && value.action === "navigate") setAddress(result.url);
        return true;
      } catch {
        if (mounted.current) setError(true);
        return false;
      } finally {
        if (changesView) {
          pendingViewChanges.current--;
          viewEpoch.current++;
          if (mounted.current) setInputReady(false);
          if (!pendingViewChanges.current && session.host === "server") refreshFrame.current();
        }
        if (mounted.current && current === revision.current) setBusy(false);
      }
    });
    queue.current = pending.then(() => {});
    return pending;
  }
  const { gesture, handlers: pointer } = useBrowserPointer(controlled && active, session.host === "server", command);
  const wheelReady = useRef(controlled);
  wheelReady.current = controlled;
  const send = useRef(command);
  send.current = command;
  useEffect(() => {
    const host = viewport.current;
    if (!active || !host || typeof ResizeObserver === "undefined") return;
    let timer: ReturnType<typeof setTimeout>;
    let previous = "";
    const observer = new ResizeObserver(() => {
      const width = Math.max(320, Math.min(1920, Math.round(host.clientWidth)));
      const height = Math.max(200, Math.min(1440, Math.round(host.clientHeight)));
      const size = `${width}:${height}`;
      if (size === previous) return;
      previous = size;
      clearTimeout(timer);
      // Resizing changes the input revision and would release a held button.
      function resize() {
        if (gesture.current) {
          timer = setTimeout(resize, 100);
          return;
        }
        void send.current({ action: "resize", width, height });
      }
      timer = setTimeout(resize, 180);
    });
    observer.observe(host);
    return () => {
      observer.disconnect();
      clearTimeout(timer);
    };
  }, [active, session.id, gesture]);
  useEffect(() => {
    const host = viewport.current;
    if (!host || !active || !controlToken) return;
    let lastWheel = 0;
    let dx = 0,
      dy = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    function flush() {
      timer = undefined;
      if (performance.now() - lastWheel > 400) {
        dx = dy = 0;
        return;
      }
      if (!wheelReady.current || pendingViewChanges.current) {
        timer = setTimeout(flush, 40);
        return;
      }
      void send.current({
        action: "scroll",
        x: Math.max(-10000, Math.min(10000, dx)),
        y: Math.max(-10000, Math.min(10000, dy)),
      });
      dx = dy = 0;
    }
    const wheel = (event: WheelEvent) => {
      if (!wheelReady.current && !pendingViewChanges.current && !timer) return;
      event.preventDefault();
      lastWheel = performance.now();
      const scale = event.deltaMode === 1 ? 20 : event.deltaMode === 2 ? host.clientHeight : 1;
      dx += event.deltaX * scale;
      dy += event.deltaY * scale;
      timer ??= setTimeout(flush, 40);
    };
    host.addEventListener("wheel", wheel, { passive: false });
    return () => {
      host.removeEventListener("wheel", wheel);
      clearTimeout(timer);
    };
  }, [active, controlToken, roomID, session.id]);
  const toolbarButton = (label: string, icon: ReactNode, action: BrowserCommand["action"], disabled = false) => (
    <Tooltip content={label}>
      <span className="inline-flex">
        <Button
          iconOnly
          size="sm"
          variant="tertiaryGray"
          aria-label={label}
          disabled={disabled || busy || !controlled}
          onClick={() => command({ action })}
        >
          {icon}
        </Button>
      </span>
    </Tooltip>
  );
  return (
    <section className={styles.root} aria-label={t("chatAgentBrowser")} aria-busy={busy}>
      <form
        className={styles.toolbar}
        onSubmit={(event) => {
          event.preventDefault();
          if (busy || !controlled) return;
          const url = normalizeBrowserURL(address);
          setInvalid(!url);
          if (!url) {
            return;
          }
          command({ action: "navigate", url });
        }}
      >
        {toolbarButton(t("chatBrowserBack"), <ArrowLeft size={16} />, "back", !session.can_go_back)}
        {toolbarButton(t("chatBrowserForward"), <ArrowRight size={16} />, "forward", !session.can_go_forward)}
        {toolbarButton(t("chatRefresh"), <RefreshCw size={16} />, "reload")}
        <TextInput
          className={styles.address}
          size="sm"
          aria-label={t("chatBrowserAddress")}
          value={address}
          disabled={!controlled || busy}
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
          <a
            className={styles.link}
            href={session.url}
            target="_blank"
            rel="noopener noreferrer"
            aria-label={t("chatBrowserSystem")}
          >
            <ExternalLink size={16} />
          </a>
        </Tooltip>
      </form>
      {desktopUnavailable ? (
        <div className={styles.status} role="status">
          {t("chatAgentBrowserDesktopFallback")}
        </div>
      ) : null}
      <div className={styles.control}>
        <p className={styles.hint}>
          {t(
            controlToken
              ? "chatAgentBrowserControlled"
              : session.user_controlled
                ? "chatAgentBrowserOtherControl"
                : "chatAgentBrowserHint",
          )}
        </p>
        <Button
          size="sm"
          variant="secondaryGray"
          disabled={busy || changing || (!controlToken && Boolean(session.user_controlled))}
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
          <Button
            size="sm"
            variant="secondaryGray"
            onClick={() => {
              setError(false);
              setRetry((value) => value + 1);
            }}
          >
            {t("chatBrowserRetry")}
          </Button>
        </div>
      ) : null}
      <div className={styles.viewport} ref={viewport}>
        {frame ? (
          <img
            ref={image}
            className={styles.frame}
            src={frame}
            alt={t("chatAgentBrowserPage")}
            tabIndex={active && controlled ? 0 : -1}
            aria-disabled={!controlled}
            onLoad={() => {
              if (
                controlToken &&
                frameControl === controlToken &&
                capturedView === viewEpoch.current &&
                pendingViewChanges.current === 0
              ) {
                displayedRevision.current = frameRevision;
                setInputReady(true);
              }
            }}
            draggable={false}
            {...pointer}
            onKeyDown={(event) => {
              if (event.nativeEvent.isComposing || event.ctrlKey || event.metaKey || event.altKey) return;
              if (event.key === "Tab" || event.key === "Escape") return;
              const key = event.key === " " ? "Space" : event.key;
              if (keys.has(key)) {
                event.preventDefault();
                command({ action: "key", key });
              } else if (event.key.length === 1) {
                event.preventDefault();
                command({ action: "type", text: event.key });
              }
            }}
            onPaste={(event) => {
              event.preventDefault();
              command({ action: "type", text: event.clipboardData.getData("text/plain") });
            }}
          />
        ) : (
          <div className={styles.status} role="status">
            {t("chatAgentBrowserLoading")}
          </div>
        )}
      </div>
    </section>
  );
}
