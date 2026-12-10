import { useQueryClient } from "@tanstack/react-query";
import { Globe, Link2, Unlink2 } from "lucide-react";
import { useId, useState } from "react";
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
import styles from "../AgentDetailPane/AgentChannels.module.css";

export function AgenticHubChannel({
  agentName,
  controller,
  readOnlySupported,
  t,
}: {
  agentName: string;
  controller: RelayPublicationController;
  readOnlySupported: boolean;
  t: TranslateFn;
}) {
  const { status, publish, unpublish } = controller;
  const auth = useQueryClient().getQueryData<AuthStatus>(workspaceQueryKeys.authStatus());
  const [dialog, setDialog] = useState<"manage" | "disconnect" | null>(null);
  const modeGroup = useId();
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
        ? "relayOnline"
        : "relayOffline"
      : hasRegistration
        ? "agenticHubConnectionPending"
        : "agenticHubDisconnected",
  );
  const site = publication?.site;
  const account = auth?.user_id
    ? auth.name && auth.name !== auth.user_id
      ? `${auth.name} (@${auth.user_id})`
      : `@${auth.user_id}`
    : auth?.name;
  const canConnect = Boolean(auth?.authenticated && publication?.configured);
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
          <Globe size={20} />
        </span>
        <span className={styles["agent-channel-main"]}>
          <span className={styles["agent-channel-name"]}>AgenticHub</span>
          <span className={`${styles["agent-channel-status"]}${online ? " connected" : ""}`} role="status">
            {status.isError ? t("relayStatusError") : status.isPending ? t("agenticHubChannelLoading") : label}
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
          <Button
            variant={hasRegistration ? "secondaryGray" : "primary"}
            size="sm"
            disabled={busy || status.isPending || status.isError}
            onClick={() => open("manage")}
          >
            <Link2 aria-hidden="true" size={15} />
            {t(hasRegistration ? "agenticHubManageConnection" : "agenticHubConnect")}
          </Button>
          {hasRegistration ? (
            <Button variant="outlineDanger" size="sm" disabled={busy} onClick={() => open("disconnect")}>
              <Unlink2 aria-hidden="true" size={15} />
              {t("agenticHubDisconnect")}
            </Button>
          ) : null}
        </span>
      </div>
      <DialogRoot open={dialog !== null} onOpenChange={(value) => !value && !busy && setDialog(null)}>
        <DialogContent className="agent-publish-dialog">
          <DialogHeader>
            <div>
              <DialogTitle>{dialog === "disconnect" ? t("agenticHubDisconnect") : "AgenticHub"}</DialogTitle>
              <DialogDescription>
                {dialog === "disconnect" ? t("agenticHubDisconnectDescription") : agentName}
              </DialogDescription>
            </div>
            <DialogCloseButton label={t("close")} disabled={busy} />
          </DialogHeader>
          <DialogBody>
            {dialog === "manage" ? (
              <>
                <p>
                  <strong>{t("agenticHubRegistrationSite")}</strong>
                </p>
                <p>{site || t("relay_login_required")}</p>
                {canConnect && account ? <p>{account}</p> : null}
                {!hasRegistration || personal ? (
                  <fieldset className={styles["agent-channel-options"]}>
                    <legend>{t("agenticHubAudience")}</legend>
                    <label>
                      <input type="radio" checked readOnly /> {t("agenticHubOnlyMyAccount")}
                    </label>
                    <label>
                      <input type="radio" disabled /> {t("agenticHubOrganizationUnavailable")}
                    </label>
                  </fieldset>
                ) : null}
                {!hasRegistration || personal ? (
                  <>
                    <fieldset className={styles["agent-channel-options"]} disabled={busy || hasRegistration}>
                      <legend>{t("agenticHubExecutionMode")}</legend>
                      <label>
                        <input
                          type="radio"
                          name={modeGroup}
                          checked={settings.execution_mode === "standard"}
                          onChange={() => setSettings({ ...settings, execution_mode: "standard" })}
                        />{" "}
                        {t("agenticHubStandardMode")}
                      </label>
                      <label>
                        <input
                          type="radio"
                          name={modeGroup}
                          checked={settings.execution_mode === "read_only"}
                          disabled={!readOnlySupported}
                          onChange={() => setSettings({ ...settings, execution_mode: "read_only" })}
                        />{" "}
                        {t("agenticHubReadOnlyMode")}
                      </label>
                      <p>{t(readOnlySupported ? "agenticHubReadOnlyHint" : "relay_execution_mode_unsupported")}</p>
                    </fieldset>
                    <label className={styles["agent-channel-switch"]}>
                      <span>{t("agenticHubKeepAwake")}</span>
                      <Switch
                        aria-label={t("agenticHubKeepAwake")}
                        checked={settings.keep_awake}
                        disabled={busy || hasRegistration || !publication?.keep_awake_supported}
                        onCheckedChange={(keep_awake) => setSettings({ ...settings, keep_awake })}
                      />
                    </label>
                    <p>
                      {t(
                        publication?.keep_awake_supported ? "agenticHubKeepAwakeHint" : "relay_keep_awake_unavailable",
                      )}
                    </p>
                  </>
                ) : null}
                {connected && personal ? <p>{t("agenticHubPersonalUsage")}</p> : null}
                {!hasRegistration && !canConnect ? <p>{t("relay_login_required")}</p> : null}
              </>
            ) : null}
            {error ? <p role="alert">{localizeAPIErrorWithDiagnostics(error, t)}</p> : null}
            {publication?.error ? <p role="alert">{t("relayStatusError")}</p> : null}
          </DialogBody>
          <DialogFooter>
            <Button variant="secondaryGray" size="md" disabled={busy} onClick={() => setDialog(null)}>
              {t("cancel")}
            </Button>
            {dialog === "disconnect" || !hasRegistration ? (
              <Button
                variant={dialog === "disconnect" ? "danger" : "primary"}
                size="md"
                loading={busy}
                disabled={busy || (dialog !== "disconnect" && !canConnect)}
                onClick={() => {
                  const operation = dialog === "disconnect" ? unpublish.mutateAsync() : publish.mutateAsync(settings);
                  void operation.then(() => setDialog(null)).catch(() => {});
                }}
              >
                {t(dialog === "disconnect" ? "agenticHubDisconnect" : "save")}
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </>
  );
}
