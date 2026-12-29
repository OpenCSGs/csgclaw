import { skipToken, useQuery, useQueryClient } from "@tanstack/react-query";
import { LockKeyhole, Link2, LogIn, LogOut, RefreshCw, Unlink2 } from "lucide-react";
import { useEffect, useId, useState, type ComponentProps } from "react";
import type { AgenticHubConnectionSettings } from "@/api/relay";
import {
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  Switch,
  InlineError,
  StatusBadge,
} from "@/components/ui";
import type { RelayPublicationController } from "@/hooks/workspace/useRelayPublication";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { AuthStatus } from "@/models/auth";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIErrorWithDiagnostics } from "@/shared/i18n";
import { relayLoginKey, saveRelayLogin, type RelayLoginDraft } from "@/shared/storage/relayLogin";
import { ScionPublication } from "./ScionPublication";
import agenticHubLogo from "./agentichub.svg";
import dialogStyles from "./AgenticHubChannel.module.css";
import styles from "../AgentDetailPane/AgentChannels.module.css";

function ConnectionOption({
  label,
  description,
  ...inputProps
}: Omit<ComponentProps<"input">, "type"> & { label: string; description?: string }) {
  const labelId = useId();
  const descriptionId = useId();
  return (
    <label className={dialogStyles.option}>
      <input
        {...inputProps}
        data-csg-control
        type="radio"
        aria-labelledby={labelId}
        aria-describedby={description ? descriptionId : undefined}
      />
      <span className={dialogStyles.optionCopy}>
        <strong id={labelId}>{label}</strong>
        {description ? <span id={descriptionId}>{description}</span> : null}
      </span>
    </label>
  );
}

export function AgenticHubChannel({
  onLogin,
  agentName,
  controller,
  readOnlySupported,
  t,
}: {
  onLogin: () => boolean;
  agentName: string;
  controller: RelayPublicationController;
  readOnlySupported: boolean;
  t: TranslateFn;
}) {
  const { agentID, onLogout, status, publish, unpublish, update } = controller;
  const client = useQueryClient();
  const { data: draft } = useQuery<RelayLoginDraft | null>({ queryKey: relayLoginKey, queryFn: skipToken });
  const [signedIn, setSignedIn] = useState(false);
  const { data: auth } = useQuery<AuthStatus>({ queryKey: workspaceQueryKeys.authStatus(), queryFn: skipToken });
  const [dialog, setDialog] = useState<"manage" | "disconnect" | "logout" | null>(null);
  const modeGroup = useId();
  const keepAwakeHintId = useId();
  const [edits, setSettings] = useState<Partial<AgenticHubConnectionSettings>>({});
  const publication = status.data;
  const pendingConnection = publication?.pending || publication?.publishing;
  const connected = Boolean(publication?.published && !publication.removing && !pendingConnection);
  const hasRegistration = connected || Boolean(publication?.can_unpublish);
  const online = publication?.agent?.status === "online";
  const personal = publication?.personal;
  const settings: AgenticHubConnectionSettings = {
    execution_mode: "standard",
    keep_awake: Boolean(publication?.keep_awake_supported),
    ...personal,
    ...edits,
  };
  const [loggingOut, setLoggingOut] = useState(false);
  const [logoutFailed, setLogoutFailed] = useState(false);
  const busy = update.isPending || publish.isPending || unpublish.isPending || loggingOut;
  const disconnecting = dialog === "disconnect";
  const confirmLogout = async () => {
    if (!onLogout) return;
    setLoggingOut(true);
    setLogoutFailed(false);
    try {
      if (await onLogout()) {
        client.setQueryData(relayLoginKey, null);
        saveRelayLogin(null);
        setSignedIn(false);
        setDialog("manage");
      } else setLogoutFailed(true);
    } finally {
      setLoggingOut(false);
    }
  };
  const error = status.error || (!hasRegistration && !pendingConnection && publish.error) || unpublish.error;
  const label = t(
    connected
      ? online
        ? "relayConnectedOnline"
        : "relayConnectedOffline"
      : hasRegistration || pendingConnection
        ? "agenticHubConnectionPending"
        : "agenticHubDisconnected",
  );
  const loginSite = auth?.opencsg_base_url || auth?.base_url || publication?.site;
  const mismatch = Boolean(auth?.authenticated && publication?.binding_mismatch);
  const otherSite = mismatch && auth?.base_url && publication?.site !== auth.base_url;
  const account = auth?.user_id
    ? auth.name && auth.name !== auth.user_id
      ? `${auth.name} (@${auth.user_id})`
      : `@${auth.user_id}`
    : auth?.name;
  const needsLogin = !auth?.authenticated;
  useEffect(() => {
    if (!draft || draft.agentID !== agentID || needsLogin || status.isPending) return;
    client.setQueryData(relayLoginKey, null);
    saveRelayLogin(null);
    setSettings(
      personal
        ? {}
        : { ...draft.settings, keep_awake: draft.settings.keep_awake && !!publication?.keep_awake_supported },
    );
    setSignedIn(true);
    setDialog("manage");
  }, [agentID, client, draft, needsLogin, status.isPending, personal, publication?.keep_awake_supported]);
  const close = () => {
    if (draft?.agentID === agentID) client.setQueryData(relayLoginKey, null);
    setSignedIn(false);
    setDialog(null);
  };
  const reconnectRequired =
    publication?.reconnect_required ?? publication?.error === "relay executor stopped; unpublish and publish again";
  const editable = !reconnectRequired && connected && !!personal && !needsLogin && !mismatch;
  const modeChanged = editable && settings.execution_mode !== personal.execution_mode;
  const locked = busy || (hasRegistration && !editable);
  const unavailable = reconnectRequired || status.isError || Boolean(publication?.error && !pendingConnection);
  const canRefreshStatus =
    !needsLogin &&
    !mismatch &&
    !reconnectRequired &&
    (pendingConnection || status.isError || publication?.error === "relay status unavailable");
  const canConnect =
    !mismatch &&
    !needsLogin &&
    publication?.configured &&
    !unavailable &&
    !publication.pending &&
    !publication.publishing;
  const statusText =
    needsLogin && hasRegistration
      ? t("agenticHubSignedOut")
      : mismatch
        ? t(otherSite ? "agenticHubWrongSite" : "agenticHubWrongAccount")
        : reconnectRequired
          ? t("agenticHubReconnectRequired")
          : unavailable
            ? t("relayStatusError")
            : status.isPending
              ? t("agenticHubChannelLoading")
              : label;
  const statusView =
    (needsLogin && hasRegistration) || mismatch || unavailable || status.isPending ? (
      <span role="status" className={styles["agent-channel-detail"]}>
        {statusText}
      </span>
    ) : (
      <StatusBadge
        role="status"
        className={styles["agent-channel-status"]}
        tone={connected ? (online ? "positive" : "neutral") : hasRegistration ? "warning" : "neutral"}
      >
        {connected && <span aria-hidden="true" className={dialogStyles.dot} />}
        {statusText}
      </StatusBadge>
    );
  const open = (mode: "manage" | "disconnect") => {
    setLogoutFailed(false);
    update.reset();
    publish.reset();
    unpublish.reset();
    setSettings({});
    if (mode === "manage" && !needsLogin && (hasRegistration || unavailable || pendingConnection)) {
      void status.refetch({ cancelRefetch: false });
    }
    setDialog(mode);
  };

  return (
    <>
      <div className={styles["agent-channel-row"]}>
        <span className={styles["agent-channel-icon"]} aria-hidden="true">
          <img className={dialogStyles.logo} src={agenticHubLogo} alt="" />
        </span>
        <span className={styles["agent-channel-main"]}>
          <span className={styles["agent-channel-name"]}>AgenticHub</span>
          {statusView}
          {!needsLogin && connected && personal ? (
            <span className={styles["agent-channel-detail"]}>
              {t("agenticHubOnlyMyAccount")} ·{" "}
              {t(personal.execution_mode === "read_only" ? "agenticHubReadOnlyMode" : "agenticHubStandardMode")}
              {personal.keep_awake
                ? ` · ${t(publication?.keep_awake_active ? "agenticHubKeepAwake" : "agenticHubKeepAwakeInactive")}`
                : ""}
            </span>
          ) : null}
        </span>
        <span className={styles["agent-channel-actions"]}>
          <Button
            variant={hasRegistration || pendingConnection || unavailable ? "secondaryGray" : "primary"}
            size="sm"
            disabled={busy}
            onClick={() => open("manage")}
          >
            <Link2 aria-hidden="true" size="var(--space-4)" />
            {t(
              hasRegistration || pendingConnection || unavailable ? "agenticHubManageConnection" : "agenticHubConnect",
            )}
          </Button>
          {hasRegistration ? (
            <Button
              variant="outlineDanger"
              size="sm"
              disabled={busy || mismatch || needsLogin}
              onClick={() => open("disconnect")}
            >
              <Unlink2 aria-hidden="true" size="var(--space-4)" />
              {t("agenticHubDisconnect")}
            </Button>
          ) : null}
        </span>
      </div>
      <div className={styles["agent-channel-row"]}>
        <span className={styles["agent-channel-icon"]}>
          <img src="icons/csgscion.svg" alt="" width={20} height={20} />
        </span>
        <span className={styles["agent-channel-main"]}>
          <span className={styles["agent-channel-name"]}>CSGScion</span>
        </span>
        <span className={styles["agent-channel-actions"]}>
          <ScionPublication agentID={agentID} agentName={agentName} supported={readOnlySupported} t={t} />
        </span>
      </div>
      <DialogRoot open={dialog !== null} onOpenChange={(value) => !value && !busy && close()}>
        <DialogContent className={dialogStyles.dialog} scrollBody>
          <DialogHeader className={dialogStyles.header}>
            <DialogTitle className={dialogStyles.title}>
              {dialog === "logout" ? (
                t("agenticHubLogout")
              ) : disconnecting ? (
                t("agenticHubDisconnect")
              ) : (
                <>
                  <img className={dialogStyles.logo} src={agenticHubLogo} alt="" />
                  {t(hasRegistration ? "agenticHubManageTitle" : "agenticHubConnect")}
                </>
              )}
            </DialogTitle>
            <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" disabled={busy} />
          </DialogHeader>
          <DialogBody className={dialogStyles.body}>
            {dialog === "logout" ? (
              <>
                <DialogDescription>{t("agenticHubLogoutHint")}</DialogDescription>
                {logoutFailed && <InlineError role="alert">{t("csghubLogoutFailed")}</InlineError>}
              </>
            ) : disconnecting ? (
              <DialogDescription>{t("agenticHubDisconnectDescription")}</DialogDescription>
            ) : (
              <>
                {signedIn && !needsLogin && !hasRegistration && !mismatch && (
                  <div role="status" className={dialogStyles.signedIn}>
                    {t("agenticHubLoginSuccess")}
                  </div>
                )}
                <div className={dialogStyles.summary}>
                  <DialogDescription className={dialogStyles.subject}>
                    <strong>{agentName}</strong>
                    {statusView}
                    {dialog === "manage" && canRefreshStatus && (
                      <Button
                        size="sm"
                        variant="secondaryGray"
                        disabled={busy || status.isFetching}
                        loading={status.isFetching}
                        onClick={() => void status.refetch({ cancelRefetch: false })}
                      >
                        <RefreshCw aria-hidden="true" size="var(--space-4)" />
                        {t("agenticHubRefreshStatus")}
                      </Button>
                    )}
                  </DialogDescription>
                  <dl className={dialogStyles.details}>
                    {!needsLogin && loginSite && (
                      <>
                        <dt>{t("agenticHubLoginSite")}</dt>
                        <dd>{loginSite.replace(/^https?:\/\//i, "").replace(/\/$/, "")}</dd>
                      </>
                    )}
                    <dt>{t("agenticHubSiteBound")}</dt>
                    <dd className={dialogStyles.account}>
                      <span>
                        {needsLogin ? t("csghubNotSignedIn") : account || auth?.user_uuid || t("csghubSignedIn")}
                      </span>
                      {!needsLogin && onLogout && (
                        <Button
                          variant="secondaryGray"
                          size="sm"
                          disabled={busy}
                          onClick={() => {
                            setLogoutFailed(false);
                            setDialog("logout");
                          }}
                        >
                          <LogOut aria-hidden="true" size="var(--space-4)" /> {t("agenticHubLogout")}
                        </Button>
                      )}
                    </dd>
                    {publication?.site &&
                      (mismatch || needsLogin || (hasRegistration && loginSite !== publication.site)) && (
                        <>
                          <dt>{t("agenticHubRegistrationSite")}</dt>
                          <dd>{publication.site}</dd>
                        </>
                      )}
                    {(!hasRegistration || personal) && (
                      <>
                        <dt>{t("agenticHubAudience")}</dt>
                        <dd className={dialogStyles.audience}>
                          <LockKeyhole aria-hidden="true" size="var(--space-3)" />
                          {t("agenticHubOnlyMyAccount")}
                        </dd>
                      </>
                    )}
                  </dl>
                  {mismatch ? (
                    <InlineError role="alert">{t("agenticHubRestoreBinding")}</InlineError>
                  ) : (
                    !needsLogin &&
                    publication &&
                    !publication.configured && <InlineError role="alert">{t("relaySiteMissing")}</InlineError>
                  )}
                </div>
                {!hasRegistration || personal ? (
                  <>
                    <fieldset className={dialogStyles.options} disabled={locked}>
                      <legend>{t("agenticHubExecutionMode")}</legend>
                      <ConnectionOption
                        name={modeGroup}
                        label={t("agenticHubStandardMode")}
                        description={t("agenticHubStandardHint")}
                        checked={settings.execution_mode === "standard"}
                        onChange={() => {
                          update.reset();
                          setSettings({ ...edits, execution_mode: "standard" });
                        }}
                      />
                      <ConnectionOption
                        name={modeGroup}
                        label={t("agenticHubReadOnlyMode")}
                        description={t(
                          readOnlySupported ? "agenticHubReadOnlyHint" : "relay_execution_mode_unsupported",
                        )}
                        checked={settings.execution_mode === "read_only"}
                        disabled={!readOnlySupported}
                        onChange={() => {
                          update.reset();
                          setSettings({ ...edits, execution_mode: "read_only" });
                        }}
                      />
                    </fieldset>
                    <label className={dialogStyles.keepAwakeRow}>
                      <span className={dialogStyles.optionCopy}>
                        <strong>{t("agenticHubKeepAwake")}</strong>
                        <span id={keepAwakeHintId}>
                          {t(
                            publication?.keep_awake_supported
                              ? "agenticHubKeepAwakeHint"
                              : "relay_keep_awake_unavailable",
                          )}
                        </span>
                      </span>
                      <Switch
                        size="sm"
                        aria-label={t("agenticHubKeepAwake")}
                        aria-describedby={keepAwakeHintId}
                        checked={
                          update.isPending ? (update.variables.keep_awake ?? settings.keep_awake) : settings.keep_awake
                        }
                        disabled={locked || (!publication?.keep_awake_supported && !settings.keep_awake)}
                        onCheckedChange={(keep_awake) => {
                          if (!editable) {
                            setSettings({ ...edits, keep_awake });
                            return;
                          }
                          update.mutate({ keep_awake });
                        }}
                      />
                    </label>
                  </>
                ) : null}
                {!needsLogin && connected && personal ? <p>{t("agenticHubPersonalUsage")}</p> : null}
              </>
            )}
            {dialog === "manage" && update.isError && (
              <InlineError role="alert">{t("agenticHubSaveFailed")}</InlineError>
            )}
            {dialog === "manage" && update.isSuccess && (
              <div role="status" className={dialogStyles.signedIn}>
                {t(update.variables.keep_awake !== undefined ? "agenticHubWakeUpdated" : "agenticHubSettingsUpdated")}
              </div>
            )}
            {dialog !== "logout" && error ? (
              <InlineError role="alert">{localizeAPIErrorWithDiagnostics(error, t)}</InlineError>
            ) : null}
            {disconnecting && (mismatch || needsLogin) && (
              <InlineError role="alert">{t("agenticHubRestoreBinding")}</InlineError>
            )}
          </DialogBody>
          <DialogFooter className={dialogStyles.footer}>
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={busy}
              onClick={() => {
                if (dialog === "logout") {
                  unpublish.reset();
                  setDialog("manage");
                } else close();
              }}
            >
              {t(dialog === "manage" && hasRegistration && !modeChanged ? "done" : "cancel")}
            </Button>
            {dialog === "logout" ? (
              <Button
                variant="danger"
                size="sm"
                disabled={busy || needsLogin}
                loading={loggingOut}
                onClick={() => void confirmLogout()}
              >
                {t("agenticHubLogout")}
              </Button>
            ) : dialog === "manage" && needsLogin ? (
              <Button
                size="sm"
                variant="primary"
                onClick={() => {
                  client.setQueryData(relayLoginKey, { agentID, settings });
                  onLogin();
                }}
                disabled={busy}
              >
                <LogIn size="var(--space-4)" aria-hidden="true" />
                {t("relayLoginAction")}
              </Button>
            ) : dialog === "manage" && editable ? (
              <Button
                size="sm"
                variant="primary"
                disabled={busy || !modeChanged}
                loading={update.isPending && !!update.variables.execution_mode}
                onClick={() => update.mutate({ execution_mode: settings.execution_mode })}
              >
                {t("agenticHubSave")}
              </Button>
            ) : disconnecting || !hasRegistration ? (
              <Button
                variant={disconnecting ? "danger" : "primary"}
                size="sm"
                loading={busy}
                loadingLabel={t(disconnecting ? "agenticHubDisconnect" : "agenticHubConnecting")}
                disabled={busy || needsLogin || mismatch || (disconnecting ? !hasRegistration : !canConnect)}
                onClick={() => {
                  const operation = disconnecting ? unpublish.mutateAsync() : publish.mutateAsync(settings);
                  void operation.then(close).catch(() => {});
                }}
              >
                {disconnecting ? null : <Link2 size="var(--space-4)" aria-hidden="true" />}
                {t(disconnecting ? "agenticHubDisconnect" : "agenticHubConnectAction")}
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </>
  );
}
