import chatSidePanelStyles from "./ChatSidePanel.module.css";
import { useNativeBrowser } from "./useNativeBrowser";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, ExternalLink, RefreshCw } from "lucide-react";
import { Button, EmptyState, LinkButton, TextInput, Tooltip } from "@/components/ui";
import { normalizeBrowserURL } from "@/models/fileReferences";
import type { TranslateFn } from "@/models/conversations";

export function BrowserTab({
  url,
  html,
  active,
  onNavigate,
  onPopup,
  onOpenAddress,
  onReload,
  scionPage = false,
  t,
}: {
  url: string;
  html?: string;
  active: boolean;
  onNavigate: (url: string) => void;
  onPopup: (url: string) => void;
  onOpenAddress?: (url: string) => void;
  onReload?: () => void;
  scionPage?: boolean;
  t: TranslateFn;
}) {
  const [address, setAddress] = useState(url);
  const [reload, setReload] = useState(0);
  const [invalid, setInvalid] = useState(false);
  const [history, setHistory] = useState(() => ({ urls: url ? [url] : [], index: url ? 0 : -1 }));
  const previousURL = useRef(url);
  const frameRef = useRef<HTMLIFrameElement>(null);
  useLayoutEffect(() => {
    if (html === undefined) return;
    let sent = false;
    const receive = (event: MessageEvent) => {
      const frame = frameRef.current?.contentWindow;
      if (sent || !frame || event.source !== frame || event.data?.type !== "csgclaw:html-preview-ready") return;
      sent = true;
      // The sandbox has an opaque origin, so only the checked frame receives content.
      frame.postMessage({ type: "csgclaw:html-preview", html }, "*");
    };
    window.addEventListener("message", receive);
    return () => window.removeEventListener("message", receive);
  }, [html, url, reload]);
  useEffect(() => {
    const previous = previousURL.current;
    previousURL.current = url;
    setAddress((current) => (current === previous ? url : current));
  }, [url]);
  const native = useNativeBrowser({ url, active, onNavigate, onPopup });
  useEffect(() => {
    if (!native.available && url) {
      setHistory((current) =>
        current.urls[current.index] === url
          ? current
          : { urls: [...current.urls.slice(0, current.index + 1), url], index: current.index + 1 },
      );
    }
  }, [native.available, url]);
  const externalURL = html === undefined ? normalizeBrowserURL(address) || normalizeBrowserURL(url) : "";
  if (url && !native.available && scionPage) {
    return (
      <section className={chatSidePanelStyles["chat-browser-tab"]} aria-label={t("chatBrowser")}>
        <EmptyState
          className={chatSidePanelStyles["chat-browser-empty"]}
          icon={<ExternalLink size={22} />}
          title={t("scionPageExternalTitle")}
          description={t("scionPageExternalDescription")}
          actions={
            externalURL && (
              <LinkButton href={externalURL} target="_blank" rel="noopener noreferrer" size="sm">
                {t("scionOpenMenu")}
              </LinkButton>
            )
          }
        />
      </section>
    );
  }
  return (
    <section data-chat-browser-tab className={chatSidePanelStyles["chat-browser-tab"]} aria-label={t("chatBrowser")}>
      <form
        className={chatSidePanelStyles["chat-browser-toolbar"]}
        onSubmit={(event) => {
          event.preventDefault();
          const next = normalizeBrowserURL(address);
          setInvalid(!next);
          if (next) {
            if (onOpenAddress && next !== url) {
              onOpenAddress(next);
              setAddress(url);
              return;
            }
            if (!native.available && next !== url) {
              setHistory((current) => ({
                urls: [...current.urls.slice(0, current.index + 1), next],
                index: current.index + 1,
              }));
            }
            onNavigate(next);
            setAddress(next);
            if (native.available && next === url) void native.command("reload");
            else setReload((value) => value + 1);
          }
        }}
      >
        <Tooltip content={t("chatBrowserBack")} contentProps={{ side: "bottom" }}>
          <span className="inline-flex">
            <Button
              type="button"
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t("chatBrowserBack")}
              disabled={native.available ? !native.state?.canGoBack : history.index <= 0}
              onClick={() => {
                if (native.available) void native.command("back");
                else {
                  const next = history.index - 1;
                  setHistory((current) => ({ ...current, index: next }));
                  onNavigate(history.urls[next]);
                }
              }}
            >
              <ArrowLeft size={16} />
            </Button>
          </span>
        </Tooltip>
        <Tooltip content={t("chatBrowserForward")} contentProps={{ side: "bottom" }}>
          <span className="inline-flex">
            <Button
              type="button"
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t("chatBrowserForward")}
              disabled={native.available ? !native.state?.canGoForward : history.index >= history.urls.length - 1}
              onClick={() => {
                if (native.available) void native.command("forward");
                else {
                  const next = history.index + 1;
                  setHistory((current) => ({ ...current, index: next }));
                  onNavigate(history.urls[next]);
                }
              }}
            >
              <ArrowRight size={16} />
            </Button>
          </span>
        </Tooltip>
        <Tooltip content={t("chatRefresh")} contentProps={{ side: "bottom" }}>
          <span className="inline-flex">
            <Button
              type="button"
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t("chatRefresh")}
              disabled={!url}
              onClick={() => {
                if (onReload) onReload();
                else if (native.available) void native.command("reload");
                else setReload((value) => value + 1);
              }}
            >
              <RefreshCw size={16} />
            </Button>
          </span>
        </Tooltip>
        <TextInput
          className={chatSidePanelStyles["chat-browser-address"]}
          size="sm"
          aria-label={t("chatBrowserAddress")}
          placeholder={t("chatBrowserAddressPlaceholder")}
          autoFocus={!url}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          value={address}
          onChange={(event) => {
            setAddress(event.target.value);
            setInvalid(false);
          }}
          aria-invalid={invalid}
        />
        {externalURL ? (
          <Tooltip content={t("chatBrowserSystem")} contentProps={{ side: "bottom" }}>
            <a
              className={chatSidePanelStyles["chat-browser-external"]}
              href={externalURL}
              target="_blank"
              rel="noopener noreferrer"
              aria-label={t("chatBrowserSystem")}
            >
              <ExternalLink size={16} />
            </a>
          </Tooltip>
        ) : null}
      </form>
      {invalid ? (
        <div className={chatSidePanelStyles["chat-browser-hint"]} role="alert">
          {t("chatBrowserInvalid")}
        </div>
      ) : null}
      {native.available && url ? (
        <div data-native-browser className={chatSidePanelStyles["chat-browser-native"]} ref={native.hostRef}>
          {native.failed ? (
            <div className={chatSidePanelStyles["chat-side-status"]} role="alert">
              <span>{t("chatBrowserLoadFailed")}</span>
              <Button size="sm" variant="secondaryGray" onClick={() => void native.command("reload")}>
                {t("chatBrowserRetry")}
              </Button>
            </div>
          ) : null}
        </div>
      ) : url ? (
        <>
          <div
            className={`${chatSidePanelStyles["chat-browser-hint"]} ${chatSidePanelStyles["chat-browser-embed-hint"]}`}
          >
            <span>{t("chatBrowserEmbedHint")}</span>
            {externalURL ? (
              <LinkButton href={externalURL} target="_blank" rel="noopener noreferrer" size="sm" variant="linkColor">
                <ExternalLink size={14} />
                {t("chatBrowserSystem")}
              </LinkButton>
            ) : null}
          </div>
          <iframe
            ref={frameRef}
            key={`${url}:${reload}`}
            src={url}
            title={t("chatBrowser")}
            sandbox="allow-scripts allow-forms"
            referrerPolicy="no-referrer"
          />
        </>
      ) : (
        <EmptyState
          className={chatSidePanelStyles["chat-browser-empty"]}
          title={t("chatBrowserEmptyTitle")}
          description={t("chatBrowserEmptyDescription")}
        />
      )}
    </section>
  );
}
