import { skipToken, useQuery } from "@tanstack/react-query";
import { LockKeyhole, Link2, LogIn, Unlink2 } from "lucide-react";
import { useId, useState, type ComponentProps } from "react";
import { checkRelaySite, type AgenticHubConnectionSettings } from "@/api/relay";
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
  const { status, publish, unpublish } = controller;
  const { data: auth } = useQuery<AuthStatus>({ queryKey: workspaceQueryKeys.authStatus(), queryFn: skipToken });
  const [dialog, setDialog] = useState<"manage" | "disconnect" | null>(null);
  const modeGroup = useId();
  const keepAwakeHintId = useId();
  const [settings, setSettings] = useState<AgenticHubConnectionSettings>({
    execution_mode: "standard",
    keep_awake: false,
  });
  const publication = status.data;
  const connected = Boolean(publication?.published && !publication.removing);
  const hasRegistration = connected || Boolean(publication?.can_unpublish);
  const online = publication?.agent?.status === "online";
  const personal = publication?.personal;
  const busy = publish.isPending || unpublish.isPending;
  const error = publish.error || unpublish.error || status.error;
  const label = t(
    connected
      ? online
        ? "relayConnectedOnline"
        : "relayConnectedOffline"
      : hasRegistration || publication?.pending || publication?.publishing
        ? "agenticHubConnectionPending"
        : "agenticHubDisconnected",
  );
  const loginSite = auth?.opencsg_base_url || auth?.base_url || publication?.site;
  const mismatch = Boolean(auth?.authenticated && publication?.binding_mismatch);
  const otherSite = mismatch && auth?.base_url && publication?.site !== auth.base_url;
  const shouldCheck =
    dialog === "manage" &&
    !!auth?.authenticated &&
    !!publication?.configured &&
    !hasRegistration &&
    !status.isError &&
    !mismatch;
  const check = useQuery({
    queryKey: ["relay-site-check", auth?.base_url, auth?.user_uuid, auth?.logged_in_at],
    queryFn: ({ signal }) => checkRelaySite(signal),
    enabled: shouldCheck,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const result = !shouldCheck
    ? null
    : check.isFetching
      ? "checking"
      : check.isError || !check.data?.result
        ? "unknown"
        : check.data.site && auth?.base_url && check.data.site !== auth.base_url
          ? "changed"
          : check.data.result;
  const checkMessages = {
    checking: "agenticHubChecking",
    available: "agenticHubAvailable",
    unknown: "agenticHubUnverified",
    missing: "agenticHubMissing",
    login: "agenticHubLoginExpired",
    denied: "agenticHubDenied",
    changed: "agenticHubChanged",
  } as const;
  const blocked = result && result !== "available" && result !== "unknown";
  const account = auth?.user_id
    ? auth.name && auth.name !== auth.user_id
      ? `${auth.name} (@${auth.user_id})`
      : `@${auth.user_id}`
    : auth?.name;
  const needsLogin = !auth?.authenticated;
  const unavailable = status.isError || Boolean(publication?.error);
  const canConnect =
    !mismatch &&
    !blocked &&
    !needsLogin &&
    publication?.configured &&
    !unavailable &&
    !publication.pending &&
    !publication.publishing;
  const statusText = mismatch
    ? t(otherSite ? "agenticHubWrongSite" : "agenticHubWrongAccount")
    : unavailable
      ? t("relayAutoRetry")
      : status.isPending
        ? t("agenticHubChannelLoading")
        : label;
  const statusView =
    mismatch || unavailable || status.isPending ? (
      <span role="status" className={styles["agent-channel-detail"]}>
        {statusText}
      </span>
    ) : (
      <StatusBadge
        role="status"
        className={styles["agent-channel-status"]}
        tone={connected && online ? "positive" : hasRegistration ? "warning" : "neutral"}
      >
        {statusText}
      </StatusBadge>
    );
  const refresh = (
    <Button
      size="sm"
      variant="secondaryGray"
      loading={status.isFetching}
      disabled={status.isFetching || busy}
      onClick={() => void status.refetch({ cancelRefetch: false })}
    >
      {t("relayRefresh")}
    </Button>
  );
  const open = (mode: "manage" | "disconnect") => {
    publish.reset();
    unpublish.reset();
    setSettings(
      personal ?? {
        execution_mode: "standard",
        keep_awake: Boolean(publication?.keep_awake_supported),
      },
    );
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
          {connected && personal ? (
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
          {unavailable || mismatch ? refresh : null}
          {!status.isError ? (
            <Button
              variant={hasRegistration ? "secondaryGray" : "primary"}
              size="sm"
              disabled={busy || status.isPending}
              onClick={() => open("manage")}
            >
              <Link2 aria-hidden="true" size="var(--space-4)" />
              {t(hasRegistration ? "agenticHubManageConnection" : "agenticHubConnect")}
            </Button>
          ) : null}
          {hasRegistration && !status.isError ? (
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
      <DialogRoot open={dialog !== null} onOpenChange={(value) => !value && !busy && setDialog(null)}>
        <DialogContent className={dialogStyles.dialog} scrollBody>
          <DialogHeader className={dialogStyles.header}>
            <DialogTitle className={dialogStyles.title}>
              {dialog === "disconnect" ? (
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
            {dialog === "disconnect" ? (
              <DialogDescription>{t("agenticHubDisconnectDescription")}</DialogDescription>
            ) : (
              <>
                <div className={dialogStyles.summary}>
                  <DialogDescription className={dialogStyles.subject}>
                    <strong>{agentName}</strong>
                    {statusView}
                  </DialogDescription>
                  <dl className={dialogStyles.details}>
                    {!needsLogin && loginSite && (
                      <>
                        <dt>{t("agenticHubLoginSite")}</dt>
                        <dd>{loginSite.replace(/^https?:\/\//i, "").replace(/\/$/, "")}</dd>
                      </>
                    )}
                    <dt>{t("agenticHubSiteBound")}</dt>
                    <dd>{needsLogin ? t("csghubNotSignedIn") : account || auth?.user_uuid || t("csghubSignedIn")}</dd>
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
                    !publication?.configured && <InlineError role="alert">{t("relaySiteMissing")}</InlineError>
                  )}
                  {result && (
                    <div className={dialogStyles.check} role="status">
                      <span>{t(checkMessages[result])}</span>
                      {result !== "checking" && result !== "available" && (
                        <Button variant="secondaryGray" size="sm" disabled={busy} onClick={() => void check.refetch()}>
                          {t("agenticHubRecheck")}
                        </Button>
                      )}
                    </div>
                  )}
                </div>
                {!hasRegistration || personal ? (
                  <>
                    <fieldset className={dialogStyles.options} disabled={busy || hasRegistration}>
                      <legend>{t("agenticHubExecutionMode")}</legend>
                      <ConnectionOption
                        name={modeGroup}
                        label={t("agenticHubStandardMode")}
                        description={t("agenticHubStandardHint")}
                        checked={settings.execution_mode === "standard"}
                        onChange={() => setSettings({ ...settings, execution_mode: "standard" })}
                      />
                      <ConnectionOption
                        name={modeGroup}
                        label={t("agenticHubReadOnlyMode")}
                        description={t(
                          readOnlySupported ? "agenticHubReadOnlyHint" : "relay_execution_mode_unsupported",
                        )}
                        checked={settings.execution_mode === "read_only"}
                        disabled={!readOnlySupported}
                        onChange={() => setSettings({ ...settings, execution_mode: "read_only" })}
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
                        checked={settings.keep_awake}
                        disabled={busy || hasRegistration || !publication?.keep_awake_supported}
                        onCheckedChange={(keep_awake) => setSettings({ ...settings, keep_awake })}
                      />
                    </label>
                  </>
                ) : null}
                {connected && personal ? <p>{t("agenticHubPersonalUsage")}</p> : null}
              </>
            )}
            {error ? <InlineError role="alert">{localizeAPIErrorWithDiagnostics(error, t)}</InlineError> : null}
            {dialog === "disconnect" && (mismatch || needsLogin) && (
              <InlineError role="alert">{t("agenticHubRestoreBinding")}</InlineError>
            )}
            {(unavailable || mismatch) && dialog === "manage" ? <div>{refresh}</div> : null}
          </DialogBody>
          <DialogFooter className={dialogStyles.footer}>
            <Button variant="secondaryGray" size="sm" disabled={busy} onClick={() => setDialog(null)}>
              {t(dialog === "manage" && hasRegistration ? "done" : "cancel")}
            </Button>
            {dialog === "manage" && needsLogin && !status.isError ? (
              <Button size="sm" variant="primary" onClick={onLogin} disabled={busy}>
                <LogIn size="var(--space-4)" aria-hidden="true" />
                {t("relayLoginAction")}
              </Button>
            ) : dialog === "disconnect" || !hasRegistration ? (
              <Button
                variant={dialog === "disconnect" ? "danger" : "primary"}
                size="sm"
                loading={busy}
                loadingLabel={t(dialog === "disconnect" ? "agenticHubDisconnect" : "agenticHubConnecting")}
                disabled={busy || needsLogin || mismatch || (dialog !== "disconnect" && !canConnect)}
                onClick={() => {
                  const operation = dialog === "disconnect" ? unpublish.mutateAsync() : publish.mutateAsync(settings);
                  void operation.then(() => setDialog(null)).catch(() => {});
                }}
              >
                {dialog === "disconnect" ? null : <Link2 size="var(--space-4)" aria-hidden="true" />}
                {t(dialog === "disconnect" ? "agenticHubDisconnect" : "agenticHubConnectAction")}
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </>
  );
}
