import { useCallback, useEffect, useId, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { Monitor } from "lucide-react";
import {
  Button,
  DialogRoot,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
  TextArea,
} from "@/components/ui";
import {
  desktopAvailable,
  desktopCommand,
  desktopFrame,
  type DesktopCommand,
  type DesktopWindow,
} from "@/api/computerUse";
import type { TranslateFn } from "@/models/conversations";
import styles from "./ComputerUseDialog.module.css";

const controlRenewInterval = 10_000;

const desktopErrors = new Set([
  "desktop_frame_stale",
  "desktop_clipboard_format",
  "desktop_clipboard_changed",
  "desktop_share_changed",
  "desktop_window_changed",
  "desktop_window_selection_changed",
  "desktop_window_focus",
  "desktop_window_gone",
  "desktop_window_unsupported",
  "desktop_screen_permission",
  "desktop_input_permission",
  "desktop_display_unavailable",
  "desktop_dependency_missing",
]);

function desktopErrorCode(error: unknown) {
  return typeof error === "object" && error !== null && "code" in error && typeof error.code === "string"
    ? error.code
    : "";
}

function isDesktopTransportFailure(error: unknown) {
  if (error instanceof TypeError || (error instanceof DOMException && error.name === "TimeoutError")) return true;
  const status = typeof error === "object" && error !== null && "status" in error ? error.status : undefined;
  return typeof status === "number" && (status === 408 || status === 429 || status >= 500);
}

const specialKeys: Record<string, string> = {
  Enter: "enter",
  Escape: "esc",
  Backspace: "backspace",
  Delete: "delete",
  Home: "home",
  End: "end",
  PageUp: "pageup",
  PageDown: "pagedown",
  ArrowUp: "up",
  ArrowDown: "down",
  ArrowLeft: "left",
  ArrowRight: "right",
  " ": "space",
};

function desktopPoint(event: PointerEvent<HTMLImageElement>) {
  const image = event.currentTarget;
  const bounds = image.getBoundingClientRect();
  const scale = (offset: number, shown: number, original: number) =>
    Math.max(0, Math.min(original - 1, Math.floor((offset * original) / shown)));
  return {
    x: scale(event.clientX - bounds.left, bounds.width, image.naturalWidth),
    y: scale(event.clientY - bounds.top, bounds.height, image.naturalHeight),
  };
}

function desktopKeys(event: KeyboardEvent) {
  const key = specialKeys[event.key] ?? (/^[!-~]$/.test(event.key) ? event.key.toLowerCase() : "");
  if (!key || event.nativeEvent.isComposing) return [];
  return [
    ...(event.ctrlKey ? ["ctrl"] : []),
    ...(event.altKey ? ["alt"] : []),
    ...(event.shiftKey && (event.key === " " || key.length > 1 || /^[a-z]$/.test(key)) ? ["shift"] : []),
    ...(event.metaKey ? ["win"] : []),
    key,
  ];
}

export function ComputerUseDialog({ room, t }: { room: string; t: TranslateFn }) {
  const [open, setOpen] = useState(false);
  const available = useQuery({
    queryKey: ["computer-use-available", room],
    queryFn: ({ signal }) => desktopAvailable(room, signal),
    enabled: Boolean(room),
    staleTime: 60_000,
    retry: false,
  });
  if (!available.data?.enabled) return null;
  return (
    <DialogRoot open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button
          iconOnly
          size="lg"
          variant="secondaryGray"
          aria-label={t("computerUse.title")}
          title={t("computerUse.title")}
        >
          <Monitor size={19} />
        </Button>
      </DialogTrigger>
      {open ? <Desktop room={room} t={t} /> : null}
    </DialogRoot>
  );
}

function Desktop({ room, t }: { room: string; t: TranslateFn }) {
  const [frame, setFrame] = useState<{ url: string; revision: number; owner: string } | null>(null);
  const [shareId, setShareId] = useState("");
  const activeShare = useRef("");
  const [shared, setShared] = useState(false);
  const windowPickerId = useId();
  const [windows, setWindows] = useState<DesktopWindow[] | null>(null);
  const [selectedWindow, setSelectedWindow] = useState(0);
  const [sharedWindow, setSharedWindow] = useState(0);
  const [token, setToken] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [frameUpdating, setFrameUpdating] = useState(false);
  const [userControlled, setUserControlled] = useState(false);
  const [error, setError] = useState("");
  const active = useRef(true);
  const pending = useRef(false);
  const inputQueue = useRef<Promise<void>>(Promise.resolve());
  const pointer = useRef<{ id: number; button: string; x: number; y: number; revision: number } | null>(null);
  const control = useRef("");
  const inputEpoch = useRef(0);
  const inputReady = useRef(false);
  const framePending = useRef(false);
  const frameInputPending = useRef(false);

  function invalidateFrame() {
    inputReady.current = false;
    setFrame((previous) => previous && { ...previous, revision: 0 });
  }

  const clearInput = useCallback(() => {
    inputEpoch.current++;
    inputReady.current = false;
    pointer.current = null;
    setFrameUpdating(false);
    setFrame(null);
  }, []);

  const reconnect = useCallback(() => {
    clearInput();
    setReconnecting(true);
  }, [clearInput]);

  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
      if (control.current) {
        void desktopCommand(room, { action: "release" }, control.current, activeShare.current).catch(() => {});
        control.current = "";
      }
    };
  }, [room]);

  useEffect(() => {
    if (!shared) return;
    const controller = new AbortController();
    let url = "";
    let timer: ReturnType<typeof setTimeout>;
    let retryDelay = 600;
    let polling = false;
    let slowFrame: ReturnType<typeof setTimeout>;
    let lastControlRenewal = Date.now();
    function next(delay: number) {
      if (!controller.signal.aborted) timer = setTimeout(() => void poll(), delay);
    }
    async function poll() {
      if (frameInputPending.current || (pointer.current && Date.now() - lastControlRenewal < controlRenewInterval)) {
        next(600);
        return;
      }
      polling = true;
      try {
        if (pointer.current) {
          await desktopCommand(room, { action: "renew_control" }, token, shareId);
          lastControlRenewal = Date.now();
          next(600);
          return;
        }
        framePending.current = true;
        if (token) slowFrame = setTimeout(() => setFrameUpdating(true), 250);
        const epoch = inputEpoch.current;
        const { blob, revision, userControlled } = await desktopFrame(room, token, shareId, controller.signal);
        if (controller.signal.aborted || control.current !== token || activeShare.current !== shareId) return;
        if (epoch !== inputEpoch.current) {
          next(0);
          return;
        }
        if (url) URL.revokeObjectURL(url);
        url = URL.createObjectURL(blob);
        setFrame({ url, revision, owner: token });
        inputReady.current = Boolean(token && revision > 0);
        if (token) lastControlRenewal = Date.now();
        setUserControlled(userControlled);
        setReconnecting(false);
        setError((previous) => (previous === "desktop_window_changed" ? "" : previous));
        retryDelay = 600;
        next(600);
      } catch (err) {
        if (controller.signal.aborted || control.current !== token || activeShare.current !== shareId) return;
        const code = desktopErrorCode(err);
        if (isDesktopTransportFailure(err) || code === "desktop_handoff") {
          reconnect();
          next(retryDelay);
          retryDelay = Math.min(4000, retryDelay * 2);
          return;
        }
        clearInput();
        setReconnecting(false);
        if (code === "desktop_window_changed") {
          setError(code);
          next(600);
          return;
        }
        if (token && code === "desktop_control_required") {
          control.current = "";
          setToken("");
          setError("controlLost");
          return;
        }
        control.current = "";
        setToken("");
        setSharedWindow(0);
        setUserControlled(false);
        setError(desktopErrors.has(code) ? code : code === "desktop_inactive" ? "inactive" : "frameFailed");
        activeShare.current = "";
        setShareId("");
        setShared(false);
      } finally {
        polling = false;
        clearTimeout(slowFrame);
        if (!controller.signal.aborted) framePending.current = false;
      }
    }
    function online() {
      retryDelay = 600;
      if (!polling) {
        clearTimeout(timer);
        void poll();
      }
    }
    window.addEventListener("offline", reconnect);
    window.addEventListener("online", online);
    void poll();
    return () => {
      window.removeEventListener("offline", reconnect);
      window.removeEventListener("online", online);
      controller.abort();
      framePending.current = false;
      clearTimeout(timer);
      clearTimeout(slowFrame);
      if (url) URL.revokeObjectURL(url);
    };
  }, [room, shared, token, shareId, clearInput, reconnect]);

  async function run(command: DesktopCommand) {
    if (pending.current) return;
    pending.current = true;
    setBusy(true);
    setError("");
    if (command.action === "release" || command.action === "stop") clearInput();
    try {
      if (command.action === "list_windows") {
        const result = await desktopCommand<DesktopWindow[]>(room, command);
        if (!active.current) return;
        setWindows(result);
        setSelectedWindow(result[0]?.id ?? 0);
      } else if (command.action === "takeover") {
        const result = await desktopCommand<{ token: string }>(room, command, "", shareId);
        if (!active.current) {
          await desktopCommand(room, { action: "release" }, result.token, shareId);
          return;
        }
        clearInput();
        control.current = result.token;
        setToken(result.token);
      } else if (command.action === "clipboard_read") {
        const result = await desktopCommand<{ text: string }>(room, command, token, shareId);
        if (active.current) setText(result.text);
      } else {
        const state = await desktopCommand(room, command, token, shareId);
        if (!active.current) return;
        activeShare.current = state.share_id ?? "";
        setShareId(activeShare.current);
        setShared(state.shared);
        setSharedWindow(state.window_id ?? 0);
        setUserControlled(state.controlled);
        if (command.action === "share") setWindows(null);
        if (!state.controlled || command.action === "release") {
          clearInput();
          control.current = "";
          setToken("");
        }
        if (command.action === "release" && state.shared) setError("controlReturned");
        if (command.action === "status" && !state.shared) setError("inactive");
        if (!state.shared) setReconnecting(false);
      }
    } catch (err) {
      if (active.current) {
        const status = typeof err === "object" && err !== null && "status" in err ? err.status : undefined;
        const code = desktopErrorCode(err);
        if (code === "desktop_window_selection_changed") setWindows(null);
        if (shared && isDesktopTransportFailure(err)) reconnect();
        setError(
          desktopErrors.has(code)
            ? code
            : isDesktopTransportFailure(err)
              ? "operationUnconfirmed"
              : status === 403
                ? "accessDenied"
                : status === 409
                  ? "conflict"
                  : "operationFailed",
        );
      }
    } finally {
      pending.current = false;
      if (active.current) setBusy(false);
    }
  }

  function sendInput(command: DesktopCommand) {
    if (pointer.current) return;
    const owner = token;
    const epoch = inputEpoch.current;
    const usesFrame =
      command.action === "click" || command.action === "drag" || (command.action === "key" && sharedWindow !== 0);
    if (usesFrame && (framePending.current || frameInputPending.current)) {
      setFrameUpdating(true);
      return;
    }
    if (usesFrame) frameInputPending.current = true;
    inputQueue.current = inputQueue.current.then(async () => {
      try {
        if (
          !active.current ||
          !owner ||
          control.current !== owner ||
          pending.current ||
          !inputReady.current ||
          inputEpoch.current !== epoch
        )
          return;
        await desktopCommand(room, command, owner, shareId);
        if (usesFrame && active.current && inputEpoch.current === epoch) invalidateFrame();
      } catch (err) {
        if (active.current && control.current === owner) {
          const code = desktopErrorCode(err);
          if (isDesktopTransportFailure(err)) {
            reconnect();
            setError("operationUnconfirmed");
          } else {
            if (usesFrame && inputEpoch.current === epoch) invalidateFrame();
            setError(desktopErrors.has(code) ? code : "operationFailed");
          }
        }
      } finally {
        if (usesFrame) frameInputPending.current = false;
      }
    });
  }

  const ready = Boolean(!reconnecting && token && frame?.owner === token && frame.revision > 0);
  const selection = windows?.find((window) => window.id === selectedWindow);
  const tr = (label: string) => t(`computerUse.${label}`);
  return (
    <DialogContent className={styles.dialog}>
      <DialogHeader>
        <DialogTitle>{tr("title")}</DialogTitle>
        <DialogDescription>{tr("description")}</DialogDescription>
      </DialogHeader>
      {!shared ? (
        <>
          <div className={styles.actions}>
            <Button disabled={busy} onClick={() => void run({ action: "status" })}>
              {tr("watch")}
            </Button>
            <Button disabled={busy} onClick={() => void run({ action: "share" })}>
              {tr("share")}
            </Button>
            <Button disabled={busy} onClick={() => void run({ action: "list_windows" })}>
              {tr("chooseWindow")}
            </Button>
          </div>
          {windows &&
            (windows.length ? (
              <div className={styles.actions}>
                <div className={`${styles.field} ${styles.windowPicker}`}>
                  <label htmlFor={windowPickerId}>{tr("window")}</label>
                  <select
                    id={windowPickerId}
                    value={selectedWindow}
                    disabled={busy}
                    onChange={(event) => setSelectedWindow(Number(event.target.value))}
                  >
                    {windows.map((window) => (
                      <option key={window.id} value={window.id}>
                        {window.title || tr("untitledWindow")} ({window.id})
                      </option>
                    ))}
                  </select>
                </div>
                <Button
                  disabled={!selection?.selection || busy}
                  onClick={() =>
                    selection &&
                    void run({ action: "share", window_id: selection.id, window_selection: selection.selection })
                  }
                >
                  {tr("shareWindow")}
                </Button>
              </div>
            ) : (
              <p role="status">{tr("noWindows")}</p>
            ))}
        </>
      ) : (
        <>
          <div className={styles.actions}>
            <Button
              disabled={busy || reconnecting || (!token && userControlled)}
              onClick={() => void run({ action: token ? "release" : "takeover" })}
            >
              {tr(token ? "release" : "takeover")}
            </Button>
            {token && sharedWindow ? (
              <Button disabled={busy || reconnecting} onClick={() => void run({ action: "activate_window" })}>
                {tr("activateWindow")}
              </Button>
            ) : null}
            <Button disabled={busy} onClick={() => void run({ action: "stop" })}>
              {tr("stop")}
            </Button>
          </div>
          <p role="status">
            {tr(
              reconnecting
                ? "reconnecting"
                : token
                  ? frameUpdating
                    ? "frameUpdating"
                    : "youControl"
                  : userControlled
                    ? "otherControls"
                    : "agentMayControl",
            )}
          </p>
          {sharedWindow ? <p>{t("computerUse.sharedWindow", { id: sharedWindow })}</p> : null}
          {frame ? (
            <div
              className={styles.viewport}
              role={token ? "application" : undefined}
              tabIndex={token ? 0 : undefined}
              aria-label={tr("screen")}
              aria-busy={frameUpdating}
              onKeyDown={(event) => {
                if (!ready) return;
                const keys = desktopKeys(event);
                if (
                  !keys.length ||
                  (sharedWindow && keys.some((key) => key === "ctrl" || key === "alt" || key === "win"))
                )
                  return;
                event.preventDefault();
                event.stopPropagation();
                sendInput({ action: "key", keys, frame_revision: frame.revision });
              }}
              onWheel={(event) => {
                if (ready && !sharedWindow && event.deltaY)
                  sendInput({ action: "scroll", y: event.deltaY > 0 ? -3 : 3 });
              }}
            >
              <img
                src={frame.url}
                alt={tr("screen")}
                draggable={false}
                onLoad={() => {
                  if (!framePending.current) setFrameUpdating(false);
                }}
                onContextMenu={(event) => event.preventDefault()}
                onPointerDown={(event) => {
                  if (!token || reconnecting || pointer.current) return;
                  if (
                    !ready ||
                    framePending.current ||
                    frameInputPending.current ||
                    !event.currentTarget.complete ||
                    !event.currentTarget.naturalWidth
                  ) {
                    setFrameUpdating(true);
                    return;
                  }
                  event.preventDefault();
                  event.currentTarget.parentElement?.focus();
                  event.currentTarget.setPointerCapture(event.pointerId);
                  pointer.current = {
                    ...desktopPoint(event),
                    id: event.pointerId,
                    revision: frame.revision,
                    button: ["left", "middle", "right"][event.button] ?? "left",
                  };
                }}
                onLostPointerCapture={(event) => {
                  if (pointer.current?.id === event.pointerId) pointer.current = null;
                }}
                onPointerCancel={(event) => {
                  if (pointer.current?.id === event.pointerId) pointer.current = null;
                }}
                onPointerUp={(event) => {
                  const start = pointer.current;
                  pointer.current = null;
                  if (!ready || start?.id !== event.pointerId || !event.currentTarget.complete) return;
                  const end = desktopPoint(event);
                  const { x, y, button } = start;
                  const dragged = Math.abs(x - end.x) + Math.abs(y - end.y) > 5;
                  sendInput(
                    dragged
                      ? { action: "drag", x, y, button, frame_revision: start.revision, to_x: end.x, to_y: end.y }
                      : { action: "click", x, y, button, frame_revision: start.revision },
                  );
                }}
              />
            </div>
          ) : (
            <p>{tr("loading")}</p>
          )}
          {token && !sharedWindow ? (
            <>
              <label className={styles.field}>
                {tr("text")}
                <TextArea value={text} maxLength={8192} onChange={(event) => setText(event.target.value)} />
              </label>
              <div className={styles.actions}>
                <Button disabled={busy || !ready} onClick={() => void run({ action: "type", text })}>
                  {tr("type")}
                </Button>
                <Button disabled={busy || !ready} onClick={() => void run({ action: "clipboard_read" })}>
                  {tr("readClipboard")}
                </Button>
                <Button disabled={busy || !ready} onClick={() => void run({ action: "clipboard_write", text })}>
                  {tr("writeClipboard")}
                </Button>
                <Button disabled={busy || !ready} onClick={() => void run({ action: "window_next" })}>
                  {tr("nextWindow")}
                </Button>
                <Button disabled={busy || !ready} onClick={() => void run({ action: "window_previous" })}>
                  {tr("previousWindow")}
                </Button>
              </div>
            </>
          ) : null}
        </>
      )}
      {error ? <p role={error === "controlReturned" ? "status" : "alert"}>{tr(error)}</p> : null}
    </DialogContent>
  );
}
