import { DesktopPermissionHelp } from "@/components/business/DesktopPermissionHelp/DesktopPermissionHelp";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AppWindow, Square, Monitor, RefreshCw } from "lucide-react";
import {
  Button,
  Checkbox,
  Combobox,
  DialogBody,
  DialogClose,
  DialogFooter,
  DialogCloseButton,
  Field,
  DialogRoot,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui";
import {
  desktopAvailable,
  desktopAgentView,
  type AgentPreview,
  desktopCommand,
  type DesktopCommand,
  type DesktopWindow,
  type DesktopState,
} from "@/api/computerUse";
import type { TranslateFn } from "@/models/conversations";
import styles from "./ComputerUseDialog.module.css";

const desktopErrors = new Set([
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

type Props = { room: string; t: TranslateFn };
const shareKey = (room: string) => ["computer-use-available", room];
function sharingLabel(state: DesktopState | undefined, t: TranslateFn) {
  if (!state?.shared || !state.share_id) return t("computerUse.title");
  if (state.idle_warning) return t("computerUse.idleWarning");
  if (state.window_id && state.app)
    return t(state.operating ? "computerUse.operatingApp" : "computerUse.sharingApp", { app: state.app });
  if (state.operating) return t("computerUse.running");
  return t(state.window_id ? "computerUse.sharingWindow" : "computerUse.sharing");
}

export function ComputerUseDialog({ room, t }: Props) {
  const [open, setOpen] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [stopError, setStopError] = useState("");
  const client = useQueryClient();
  const available = useQuery({
    queryKey: shareKey(room),
    queryFn: ({ signal }) => desktopAvailable(room, signal),
    enabled: Boolean(room),
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.enabled ? (query.state.data.state?.operating ? 2000 : 30000) : false,
  });
  if (!available.data?.enabled) return null;
  const state = available.data.state;
  const id = state?.shared ? state.share_id : undefined;
  async function stop() {
    if (!id || stopping) return;
    setStopping(true);
    setStopError("");
    try {
      const next = await desktopCommand(room, { action: "stop" }, id);
      await client.cancelQueries({ queryKey: shareKey(room) });
      client.setQueryData<Awaited<ReturnType<typeof desktopAvailable>>>(shareKey(room), (prev) => ({
        ...prev,
        enabled: true,
        state: next,
      }));
    } catch (err) {
      setStopError(desktopErrorCode(err) === "desktop_share_changed" ? "desktop_share_changed" : "stopFailed");
      setOpen(true);
      void available.refetch();
    } finally {
      setStopping(false);
    }
  }
  const label = sharingLabel(state, t);
  return (
    <DialogRoot
      open={open}
      onOpenChange={(value) => {
        setOpen(value);
        setStopError("");
        if (value) void available.refetch();
      }}
    >
      <div className={styles.tools}>
        <DialogTrigger asChild>
          <Button iconOnly={!id} size="lg" variant="secondaryGray" aria-label={label} title={label}>
            <Monitor size={19} aria-hidden="true" />
            {id ? (
              <span role="status" className={styles.sharing} data-warning={state?.idle_warning || undefined}>
                {label}
              </span>
            ) : null}
          </Button>
        </DialogTrigger>
        {id && !open ? (
          <Button
            iconOnly
            size="lg"
            variant="outlineDanger"
            disabled={stopping}
            title={t("computerUse.stop")}
            aria-label={t("computerUse.stop")}
            onClick={() => void stop()}
          >
            <Square size={14} fill="currentColor" aria-hidden="true" />
          </Button>
        ) : null}
      </div>
      {open ? (
        <Desktop
          key={id ?? "setup"}
          room={room}
          t={t}
          state={state}
          stopping={stopping}
          stopError={stopError}
          stop={stop}
        />
      ) : null}
    </DialogRoot>
  );
}

export function WindowApproval({
  room,
  t,
  requestID,
  disabled,
  app,
  expired,
  approvalTiming,
  onExpiredClose,
}: Props & {
  requestID: string;
  disabled: boolean;
  app?: string;
  expired?: boolean;
  approvalTiming?: ReactNode;
  onExpiredClose?: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <DialogRoot open={open} onOpenChange={setOpen}>
      {!expired || open ? (
        <DialogTrigger asChild>
          <Button disabled={disabled || expired} variant="secondaryGray">
            {t("computerUse.chooseWindow")}
          </Button>
        </DialogTrigger>
      ) : null}
      {open ? (
        <Desktop
          room={room}
          t={t}
          requestID={requestID}
          app={app}
          approvalExpired={expired}
          approvalTiming={approvalTiming}
          onExpiredClose={onExpiredClose}
          onShared={() => setOpen(false)}
        />
      ) : null}
    </DialogRoot>
  );
}

function formatTime(timestamp: number) {
  return new Date(timestamp).toLocaleTimeString(undefined, { hour12: false });
}

function Desktop({
  room,
  t,
  state,
  stop,
  stopping,
  stopError,
  requestID,
  app,
  approvalExpired,
  approvalTiming,
  onExpiredClose,
  onShared,
}: Props & {
  state?: DesktopState;
  stop?: () => Promise<void>;
  stopping?: boolean;
  stopError?: string;
  requestID?: string;
  app?: string;
  approvalExpired?: boolean;
  approvalTiming?: ReactNode;
  onExpiredClose?: () => void;
  onShared?: () => void;
}) {
  const client = useQueryClient();
  const shareId = state?.shared ? (state.share_id ?? "") : "";
  const sharedWindow = state?.window_id;
  const [frame, setFrame] = useState("");
  const [preview, setPreview] = useState<AgentPreview | null>(null);
  const [size, setSize] = useState<{ url: string; width: number; height: number } | null>(null);

  const shared = Boolean(shareId);
  const scopeName = useId();
  const [scope, setScope] = useState<"desktop" | "window" | null>(requestID ? "window" : null);
  const [windows, setWindows] = useState<DesktopWindow[] | null>(null);
  const [permission, setPermission] = useState<"once" | "single" | "match">("once");
  const remember = permission !== "once";
  const capabilities = useQuery({
    queryKey: shareKey(room),
    queryFn: ({ signal }) => desktopAvailable(room, signal),
    enabled: Boolean(requestID),
    retry: false,
  });
  const [selectedWindow, setSelectedWindow] = useState(0);

  const [busy, setBusy] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [error, setError] = useState("");
  const active = useRef(true);
  const pending = useRef(false);
  useEffect(() => {
    if (!requestID) return;
    let current = true;
    setBusy(true);
    desktopCommand<DesktopWindow[]>(room, { action: "list_windows" })
      .then(
        (rows) => {
          if (current) setWindows(rows);
        },
        (err) => {
          if (current) setError(desktopErrors.has(desktopErrorCode(err)) ? desktopErrorCode(err) : "operationFailed");
        },
      )
      .finally(() => {
        if (current) setBusy(false);
      });
    return () => {
      current = false;
    };
  }, [requestID, room]);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);

  useEffect(() => {
    if (!shareId) return;
    const controller = new AbortController();
    let url = "";
    let since = 0;
    let timer: ReturnType<typeof setTimeout>;
    let delay = 600;
    function clearFrame() {
      if (url) URL.revokeObjectURL(url);
      url = "";
      since = 0;
      setFrame("");
      setSize(null);
      setPreview(null);
    }
    async function poll() {
      try {
        const { preview, image } = await desktopAgentView(room, shareId, since, controller.signal);
        if (controller.signal.aborted) return;
        if (image || !preview.revision) {
          clearFrame();
          if (image) {
            url = URL.createObjectURL(image);
            setFrame(url);
          }
        }
        since = preview.revision;
        setPreview(preview);
        setReconnecting(false);
        delay = 600;
      } catch (err) {
        if (controller.signal.aborted) return;
        clearFrame();
        const code = desktopErrorCode(err);
        if (!isDesktopTransportFailure(err) && code !== "desktop_handoff") {
          setReconnecting(false);
          void client.invalidateQueries({ queryKey: shareKey(room) });
          setError(desktopErrors.has(code) ? code : code === "desktop_inactive" ? "inactive" : "frameFailed");
          return;
        }
        setReconnecting(true);
        delay = Math.min(4000, delay * 2);
      }
      timer = setTimeout(() => void poll(), delay);
    }
    void poll();
    return () => {
      controller.abort();
      clearTimeout(timer);
      if (url) URL.revokeObjectURL(url);
    };
  }, [room, shareId, client]);

  async function run(command: DesktopCommand) {
    if (pending.current) return;
    pending.current = true;
    setBusy(true);
    setError("");
    try {
      if (command.action === "recheck_input") {
        const result = await desktopCommand(room, command, shareId);
        await client.invalidateQueries({ queryKey: shareKey(room) });
        if (active.current && result.share_id === shareId && result.input_allowed === false)
          setError("desktop_input_permission");
      } else if (command.action === "list_windows") {
        const result = await desktopCommand<DesktopWindow[]>(room, command);
        if (!active.current) return;
        setWindows(result);
        setPermission("once");
        setSelectedWindow(0);
      } else {
        const result = await desktopCommand(room, requestID ? { ...command, approval_id: requestID } : command);
        await client.cancelQueries({ queryKey: shareKey(room) });
        client.setQueryData<Awaited<ReturnType<typeof desktopAvailable>>>(shareKey(room), (prev) => ({
          ...prev,
          enabled: true,
          state: result,
        }));
        if (active.current && result.shared) onShared?.();
      }
    } catch (err) {
      if (active.current) {
        const status = typeof err === "object" && err !== null && "status" in err ? err.status : undefined;
        const code = desktopErrorCode(err);
        if (code === "desktop_window_selection_changed") setWindows(null);

        setError(
          desktopErrors.has(code)
            ? code
            : code === "desktop_approval_invalid"
              ? "approvalExpired"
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

  const last = preview?.actions?.at(-1);
  const history = preview?.actions ?? [];
  const inputMissing = shared && state?.input_allowed === false;
  const notice = stopError || error || (inputMissing ? "desktop_input_permission" : "");
  const marker = preview?.marker ?? (last?.point ? last : undefined);
  const point = marker?.point;
  const choices = app ? windows?.filter((window) => window.app === app) : windows;
  const selection = choices?.find((window) => window.id === selectedWindow);
  const tr = (label: string) => t(`computerUse.${label}`);
  return (
    <DialogContent
      scrollBody
      className={shared ? styles.dialog : undefined}
      onCloseAutoFocus={(event) => {
        if (approvalExpired && onExpiredClose) {
          event.preventDefault();
          onExpiredClose();
        }
      }}
    >
      <DialogHeader>
        <div>
          <DialogTitle>{tr("title")}</DialogTitle>
          <DialogDescription>{shared ? tr("watchHelp") : tr("description")}</DialogDescription>
        </div>
        <DialogCloseButton label={t("close")} variant="tertiaryGray" iconOnly size="sm" />
      </DialogHeader>
      <DialogBody className={styles.body}>
        {approvalExpired ? <p role="status">{tr("approvalExpired")}</p> : approvalTiming}
        {!shared ? (
          <>
            {!requestID ? (
              <fieldset className={styles.scopes} disabled={busy}>
                <legend>{tr("scope")}</legend>
                {(["window", "desktop"] as const).map((value) => {
                  const Icon = value === "desktop" ? Monitor : AppWindow;
                  const label = tr(value === "desktop" ? "entireDesktop" : "singleWindow");
                  return (
                    <label key={value} className={styles.choice}>
                      <Icon size={20} aria-hidden="true" />
                      <input
                        type="radio"
                        name={scopeName}
                        value={value}
                        aria-label={label}
                        checked={scope === value}
                        onChange={() => {
                          setPermission("once");
                          setScope(value);
                          setError("");
                          setWindows(null);
                          setSelectedWindow(0);
                          if (value === "window") void run({ action: "list_windows" });
                        }}
                      />
                      <strong>{label}</strong>
                      <span>{tr(value === "desktop" ? "desktopHint" : "windowHint")}</span>
                    </label>
                  );
                })}
              </fieldset>
            ) : null}
            {scope === "window" ? (
              <Field
                as="div"
                label={tr("window")}
                labelAction={
                  <Button
                    size="sm"
                    variant="tertiaryGray"
                    disabled={busy || approvalExpired}
                    onClick={() => void run({ action: "list_windows" })}
                  >
                    <RefreshCw size={14} aria-hidden="true" />
                    {tr("refreshWindows")}
                  </Button>
                }
              >
                <Combobox
                  value={selection ? String(selection.id) : ""}
                  onValueChange={(value) => {
                    setPermission("once");
                    setSelectedWindow(Number(value));
                    setError("");
                  }}
                  disabled={busy || approvalExpired || !choices?.length}
                  placeholder={
                    busy && !windows
                      ? tr("loadingWindows")
                      : choices?.length === 0
                        ? tr("noWindows")
                        : tr("chooseWindow")
                  }
                  searchPlaceholder={tr("searchWindows")}
                  emptyLabel={tr("noMatch")}
                  options={(choices ?? []).map((w) => ({
                    value: String(w.id),
                    label:
                      ([w.app, w.title !== w.app ? w.title : ""].filter(Boolean).join(" · ") || tr("untitledWindow")) +
                      " (" +
                      w.id +
                      ")",
                    disabled: !w.selection,
                  }))}
                />
              </Field>
            ) : null}
            {requestID && scope === "window" && selection?.app && capabilities.data?.can_remember ? (
              <>
                <label className="flex items-start gap-2 text-sm break-words">
                  <Checkbox
                    checked={remember}
                    disabled={busy || approvalExpired}
                    onCheckedChange={(value) => setPermission(value === true ? "single" : "once")}
                  />
                  <span className="min-w-0 break-all">{t("computerUse.remember", { app: selection.app })}</span>
                </label>
                {remember && (
                  <label className="flex items-start gap-2 text-sm">
                    <Checkbox
                      disabled={busy || approvalExpired}
                      checked={permission === "match"}
                      onCheckedChange={(value) => setPermission(value === true ? "match" : "single")}
                    />
                    <span>{tr("matchWindows")}</span>
                  </label>
                )}
              </>
            ) : null}
          </>
        ) : (
          <>
            <div className={styles.observation}>
              <strong>
                {sharedWindow
                  ? state?.app
                    ? t("computerUse.sharedApp", { app: state.app })
                    : t("computerUse.sharedWindow", { id: sharedWindow })
                  : tr("entireDesktop")}
              </strong>
              {state?.agent_name ? <span>{t("computerUse.operator", { agent: state.agent_name })}</span> : null}
              <span>{tr(state?.saved_permission ? "savedAccess" : "onceAccess")}</span>
              {state?.idle_warning ? (
                <strong className={styles.warning} role="status">
                  {tr("idleWarning")}
                </strong>
              ) : null}
              {last?.at ? (
                <span>
                  {tr("lastAction")} {formatTime(last.at)}
                </span>
              ) : null}
              {!sharedWindow && preview?.windowID && preview.app ? (
                <span>{t("computerUse.observedApp", { app: preview.app })}</span>
              ) : null}
              {preview?.capturedAt && preview.capturedAt !== last?.at ? (
                <span>
                  {tr("lastCapture")} {formatTime(preview.capturedAt)}
                </span>
              ) : null}
            </div>
            {state?.input_allowed !== undefined ? (
              <div role="status">
                {tr(inputMissing ? "inputMissing" : "inputReady")}
                {inputMissing ? (
                  <Button
                    size="sm"
                    variant="tertiaryGray"
                    disabled={busy}
                    onClick={() => void run({ action: "recheck_input" })}
                  >
                    {tr("checkInput")}
                  </Button>
                ) : null}
              </div>
            ) : null}
            {frame ? (
              <div className={styles.viewport}>
                <img
                  src={frame}
                  alt={tr("screen")}
                  draggable={false}
                  onLoad={({ currentTarget }) =>
                    setSize({ url: frame, width: currentTarget.naturalWidth, height: currentTarget.naturalHeight })
                  }
                />
                {point && size?.url === frame && size.width > 0 && size.height > 0 ? (
                  <span
                    aria-hidden="true"
                    key={marker?.at}
                    className={styles.marker}
                    style={{ left: (point[0] / size.width) * 100 + "%", top: (point[1] / size.height) * 100 + "%" }}
                  />
                ) : null}
              </div>
            ) : !preview?.running && !last?.failure ? (
              <p role="status">{tr(reconnecting ? "reconnecting" : preview ? "waitingCapture" : "loading")}</p>
            ) : null}
            {preview?.running ? (
              <p role="status">
                {tr("running")} · {tr("activity." + preview.running.action)}
              </p>
            ) : null}
            {preview?.warning ? (
              <p role="status">{tr(preview.warning === "screen" ? "unchanged" : "repeatClick")}</p>
            ) : null}
            {history.length ? (
              <ol aria-label={tr("recentAction")} className={styles.history}>
                {history
                  .slice(-3)
                  .reverse()
                  .map((item, i) => (
                    <li key={item.at + "-" + i}>
                      <time>{formatTime(item.at)}</time>
                      <span>
                        {tr("activity." + item.action)}
                        {!sharedWindow && item.windowID ? " · " + tr("window") + " " + item.windowID : ""}
                      </span>
                      {item.failure ? <strong>{tr("failure." + item.failure)}</strong> : null}
                    </li>
                  ))}
              </ol>
            ) : null}
          </>
        )}
        {notice === "desktop_screen_permission" || notice === "desktop_input_permission" ? (
          <DesktopPermissionHelp key={room + ":" + notice} room={room} code={notice} t={t} />
        ) : notice ? (
          <p className={styles.failure} role="alert">
            {tr(notice)}
          </p>
        ) : null}
      </DialogBody>
      {shared ? (
        <DialogFooter>
          <Button variant="outlineDanger" loading={stopping} onClick={() => void stop?.()}>
            {tr("stop")}
          </Button>
        </DialogFooter>
      ) : (
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="secondaryGray" disabled={busy}>
              {t("cancel")}
            </Button>
          </DialogClose>
          <Button
            variant="primary"
            loading={busy}
            disabled={busy || approvalExpired || (scope !== "desktop" && !selection?.selection)}
            onClick={() => {
              if (scope === "desktop") void run({ action: "share" });
              else if (scope === "window" && selection?.selection)
                void run({
                  action: "share",
                  window_id: selection.id,
                  window_selection: selection.selection,
                  ...(remember && requestID && selection.app && capabilities.data?.can_remember
                    ? { remember: true, ...(permission === "match" ? { match_windows: true } : {}) }
                    : {}),
                });
            }}
          >
            {tr(scope === "window" ? "shareWindow" : scope === "desktop" ? "share" : "startSharing")}
          </Button>
        </DialogFooter>
      )}
    </DialogContent>
  );
}
