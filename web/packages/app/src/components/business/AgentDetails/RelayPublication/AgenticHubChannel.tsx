import { skipToken, useQuery } from "@tanstack/react-query";
import { Bell, Link2, LogIn, Unlink2 } from "lucide-react";
import { useId, useState, type ComponentProps } from "react";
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
  const site = publication?.site?.replace(/^https?:\/\//i, "").replace(/\/$/, "");
  const account = auth?.user_id
    ? auth.name && auth.name !== auth.user_id
      ? `${auth.name} (@${auth.user_id})`
      : `@${auth.user_id}`
    : auth?.name;
  const needsLogin = !auth?.authenticated;
  const unavailable = status.isError || Boolean(publication?.error);
  const canConnect =
    !needsLogin && publication?.configured && !unavailable && !publication.pending && !publication.publishing;
  const statusText = unavailable ? t("relayAutoRetry") : status.isPending ? t("agenticHubChannelLoading") : label;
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
      <div className={`${styles["agent-channel-row"]} ${styles["agentichub-channel-row"]}`}>
        <span className={styles["agent-channel-icon"]} aria-hidden="true">
          <img className={dialogStyles.logo} src={agenticHubLogo} alt="" width={34} height={34} />
        </span>
        <span className={styles["agent-channel-main"]}>
          <span className={styles["agent-channel-name"]}>AgenticHub</span>
          <span
            className={`${styles["agent-channel-status"]}${online && !unavailable ? " connected" : ""}`}
            role="status"
          >
            {statusText}
          </span>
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
          {unavailable ? refresh : null}
          {!status.isError ? (
            <Button
              variant={hasRegistration ? "secondaryGray" : "primary"}
              size="sm"
              disabled={busy || status.isPending}
              onClick={() => open("manage")}
            >
              <Link2 aria-hidden="true" size={15} />
              {t(hasRegistration ? "agenticHubManageConnection" : "agenticHubConnect")}
            </Button>
          ) : null}
          {hasRegistration && !status.isError ? (
            <Button variant="outlineDanger" size="sm" disabled={busy} onClick={() => open("disconnect")}>
              <Unlink2 aria-hidden="true" size={15} />
              {t("agenticHubDisconnect")}
            </Button>
          ) : null}
        </span>
      </div>
      <DialogRoot open={dialog !== null} onOpenChange={(value) => !value && !busy && setDialog(null)}>
        <DialogContent className={dialog === "manage" ? dialogStyles.dialog : undefined} scrollBody>
          <DialogHeader>
            <DialogTitle className={dialogStyles.title}>
              {dialog === "disconnect" ? (
                t("agenticHubDisconnect")
              ) : (
                <>
                  <img className={dialogStyles.logo} src={agenticHubLogo} alt="" width={28} height={28} />
                  AgenticHub
                </>
              )}
            </DialogTitle>
            <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" iconSize={16} disabled={busy} />
          </DialogHeader>
          <DialogBody className={dialogStyles.body}>
            {dialog === "disconnect" ? (
              <DialogDescription>{t("agenticHubDisconnectDescription")}</DialogDescription>
            ) : (
              <>
                <DialogDescription className={dialogStyles.subject}>
                  <strong>{agentName}</strong>
                  <span className={styles["agent-channel-status"]} role="status">
                    {statusText}
                  </span>
                </DialogDescription>
                <section className={dialogStyles.section}>
                  <div className={dialogStyles.sectionHead}>
                    <h3>{t("agenticHubRegistrationSite")}</h3>
                  </div>
                  <div className={dialogStyles.siteRow}>
                    <img className={dialogStyles.logo} src={agenticHubLogo} alt="" width={32} height={32} />
                    <div className={dialogStyles.siteCopy}>
                      <strong>{site || t(needsLogin ? "relay_login_required" : "relaySiteMissing")}</strong>
                      {auth?.authenticated && account ? (
                        <span>
                          {t("agenticHubSiteBound")} · {account}
                        </span>
                      ) : null}
                      {!needsLogin && !publication?.configured && site ? <span>{t("relaySiteMissing")}</span> : null}
                    </div>
                  </div>
                </section>
                {!hasRegistration || personal ? (
                  <>
                    <fieldset className={dialogStyles.options}>
                      <legend>{t("agenticHubAudience")}</legend>
                      <ConnectionOption label={t("agenticHubOnlyMyAccount")} checked readOnly />
                      <ConnectionOption label={t("agenticHubOrganizationUnavailable")} disabled />
                    </fieldset>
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
                      <span className={dialogStyles.keepAwakeIcon}>
                        <Bell size={15} aria-hidden="true" />
                      </span>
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
            {error ? <p role="alert">{localizeAPIErrorWithDiagnostics(error, t)}</p> : null}
            {unavailable && dialog === "manage" ? <div>{refresh}</div> : null}
          </DialogBody>
          <DialogFooter>
            <Button variant="secondaryGray" size="sm" disabled={busy} onClick={() => setDialog(null)}>
              {t("cancel")}
            </Button>
            {dialog === "manage" && needsLogin && !status.isError ? (
              <Button size="sm" variant="primary" onClick={onLogin} disabled={busy}>
                <LogIn size={15} aria-hidden="true" />
                {t("relayLoginAction")}
              </Button>
            ) : dialog === "disconnect" || !hasRegistration ? (
              <Button
                variant={dialog === "disconnect" ? "danger" : "primary"}
                size="sm"
                loading={busy}
                loadingLabel={t(dialog === "disconnect" ? "agenticHubDisconnect" : "agenticHubConnecting")}
                disabled={busy || (dialog !== "disconnect" && !canConnect)}
                onClick={() => {
                  const operation = dialog === "disconnect" ? unpublish.mutateAsync() : publish.mutateAsync(settings);
                  void operation.then(() => setDialog(null)).catch(() => {});
                }}
              >
                {dialog === "disconnect" ? null : <Link2 size={15} aria-hidden="true" />}
                {t(dialog === "disconnect" ? "agenticHubDisconnect" : "agenticHubConnectAction")}
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </>
  );
}
