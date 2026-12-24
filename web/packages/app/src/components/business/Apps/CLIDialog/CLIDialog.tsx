import { createUUID } from "@/shared/lib/uuid";
import { useEffect, useRef, useState } from "react";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import { Check, Copy, CircleAlert, Info, LoaderCircle } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import {
  createAppResource,
  beginScionLogin,
  disconnectScionAccount,
  disconnectAgentApp,
  type AppDefinition,
  fetchAppResource,
  startCLIOperation,
  cancelCLIOperation,
  type AppInstallation,
  type CLIAction,
} from "@/api/apps";
import {
  Button,
  LinkButton,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogBody,
  DialogFooter,
  DialogCloseButton,
  DismissibleAlert,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";
import { prepareOAuthNavigation } from "@/shared/platform/externalNavigation";
import { errorMessage } from "@/api/client";
import { appDescription, appName, connectorDisplayName } from "../appForm";
import { appStatus, appConnectionError, appAuthorizationSummary, cliIdentityAuthorized } from "../appStatus";
import styles from "../AgentAppsPanel.module.css";
import stepPending from "./assets/step-pending.svg";
import stepCurrent from "./assets/step-current.svg";
import stepCompleted from "./assets/step-completed.svg";

function GitHubDeviceCode({ code, t }: { code: string; t: TranslateFn }) {
  const [copied, setCopied] = useState<boolean>();
  useEffect(() => {
    if (copied === undefined) return;
    const timer = window.setTimeout(() => setCopied(undefined), 2500);
    return () => window.clearTimeout(timer);
  }, [copied]);

  return (
    <div className="flex flex-wrap items-center gap-3">
      <code className="select-all text-xl font-semibold tracking-widest">{code}</code>
      <Button size="sm" variant="secondaryGray" onClick={async () => setCopied(await writeTextToClipboard(code))}>
        {copied ? <Check size={16} aria-hidden="true" /> : <Copy size={16} aria-hidden="true" />}
        {t(copied ? "copiedToClipboard" : "copyToClipboard")}
      </Button>
      {copied === false ? <span role="alert">{t("copyTextFailed")}</span> : null}
    </div>
  );
}

type Props = {
  definition: AppDefinition;
  existing: AppInstallation | null;
  t: TranslateFn;
  onClose: () => void;
  onChanged: () => Promise<unknown>;
  onManualSetup?: () => void;
  onScionConnected?: () => Promise<unknown>;
};

export function CLIDialog({ definition, existing, t, onClose, onChanged, onScionConnected, onManualSetup }: Props) {
  const github = definition.app_id === "github";
  const feishu = definition.app_id === "feishu";
  const scion = definition.app_id === "scion";
  const [resource, setResource] = useState(existing);
  const [busy, setBusy] = useState(false);
  const [cancellingSession, setCancellingSession] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [showQRCode, setShowQRCode] = useState(false);
  const retry = useRef<{ action: CLIAction; id: string; revision: number | undefined } | null>(null);
  const resourceID = resource?.installation_id;
  const migrationWorkers = resource?.migration?.workers ?? [];
  useEffect(() => {
    if (!resourceID) return;
    const abort = new AbortController();
    let pending = false;
    const refresh = async () => {
      if (pending) return;
      pending = true;
      try {
        const value = await fetchAppResource(resourceID, abort.signal);
        if (!abort.signal.aborted) {
          setResource(value);
          if (scion && value.enabled && value.authorized && !value.disconnected && onScionConnected) {
            await onScionConnected();
          }
          if (
            cancellingSession &&
            (value.operation?.session_id !== cancellingSession ||
              (value.operation.status !== "running" && value.operation.status !== "pending"))
          ) {
            setCancellingSession(null);
            await onChanged();
          }
        }
      } catch (failure) {
        if (!abort.signal.aborted) {
          setError(failure);
          setCancellingSession(null);
        }
      } finally {
        pending = false;
      }
    };
    void refresh();
    const timer = window.setInterval(
      () => {
        if (!document.hidden) void refresh();
      },
      cancellingSession ? 100 : 1500,
    );
    const refreshOnReturn = () => {
      if (!document.hidden) void refresh();
    };
    window.addEventListener("focus", refreshOnReturn);
    document.addEventListener("visibilitychange", refreshOnReturn);
    return () => {
      abort.abort();
      window.clearInterval(timer);
      window.removeEventListener("focus", refreshOnReturn);
      document.removeEventListener("visibilitychange", refreshOnReturn);
    };
  }, [resourceID, cancellingSession, onChanged, onScionConnected, scion]);
  async function run(action: CLIAction) {
    const scionLogin = scion && (action === "connect" || action === "login");
    const navigation = scionLogin
      ? prepareOAuthNavigation("opencsg-auth", { newTab: Boolean(onScionConnected) })
      : null;
    setBusy(true);
    setError(null);
    try {
      const current =
        resource ??
        (await createAppResource({
          app_id: definition.app_id,
          kind: "cli",
          name: connectorDisplayName(definition),
          config: {},
          credentials: {},
          connect: false,
        }));
      setResource(current);
      if (navigation) {
        const target = new URL(window.location.href);
        if (!onScionConnected) target.hash = `/connectors/${encodeURIComponent(current.installation_id)}`;
        const { login_url } = onScionConnected
          ? await beginScionLogin(current.installation_id, target.href, { completeInNewTab: true })
          : await beginScionLogin(current.installation_id, target.href);
        if (!login_url || !(await navigation.open(login_url))) {
          throw new Error(t("csghubLoginFailed"));
        }
        await onChanged();
        return;
      }
      if (scion && action === "disconnect" && cleanupPending) {
        // The global Scion resource can show a failed Agent binding, but its
        // CLI operation endpoint cannot act on that binding. Retry cleanup
        // through the Agent-scoped disconnect endpoint instead.
        const failedBindings = current.bindings?.filter((binding) => binding.status === "error") ?? [];
        if (failedBindings.length === 0) {
          throw new Error(t("cliCleanupRequired"));
        }
        await Promise.all(failedBindings.map((binding) => disconnectAgentApp(binding.agent_id, binding.installation_id)));
        setResource(await fetchAppResource(current.installation_id));
        await onChanged();
        return;
      }
      if (scion && action === "disconnect") {
        await disconnectScionAccount(current.installation_id);
        setResource(await fetchAppResource(current.installation_id));
        await onChanged();
        return;
      }
      if (retry.current?.action !== action || retry.current.revision !== current.revision) {
        retry.current = {
          action,
          id: createUUID(),
          revision: current.revision,
        };
      }
      const operation = await startCLIOperation(current, action, retry.current.id);
      retry.current = null;
      setResource({ ...current, operation });
      await onChanged();
    } catch (failure) {
      navigation?.close();
      setError(failure);
    } finally {
      setBusy(false);
    }
  }
  async function cancel() {
    if (!resource?.operation) return;
    setBusy(true);
    try {
      const operation = await cancelCLIOperation(resource.installation_id, resource.operation.session_id);
      setResource({ ...resource, operation });
      setCancellingSession(resource.operation.session_id);
    } catch (failure) {
      setError(failure);
    } finally {
      setBusy(false);
    }
  }
  const operation = resource?.operation;
  const actionPending = busy || cancellingSession !== null;
  const active = operation?.status === "running" || operation?.status === "pending";
  const ready = Boolean(resource?.authorized && !resource.disconnected);
  const cleanupPending = Boolean(
    (resource?.migration && resource.migration.status !== "completed") ||
    resource?.last_error_code === "cleanup_pending" ||
    (operation?.action === "disconnect" && operation.status === "failed"),
  );
  const canDisconnect = ready || cleanupPending;
  const activeIdentity =
    operation?.stage === "app_authorization" ? "bot" : operation?.stage === "user_authorization" ? "user" : undefined;
  const stages: Record<string, string> = {
    authorization: scion ? "scionCLIVerifyingToken" : "cliAuthorization",
    checking_authorization: "cliCheckingAuthorization",
    pending: feishu ? "feishuCLIPreparing" : "cliPreparing",
    checking_environment: feishu ? "feishuCLIPreparing" : "cliPreparing",
    downloading_cli: feishu ? "feishuCLIInstalling" : "cliInstalling",
    downloading_skills: feishu ? "feishuCLIInstalling" : "cliInstalling",
    installing_skills: feishu ? "feishuCLIInstalling" : "cliInstalling",
    verifying: feishu ? "feishuCLIInstalling" : "cliInstalling",
    verifying_installation: feishu ? "feishuCLIInstalling" : "cliInstalling",
    app_authorization: "feishuCLIAppAuthorization",
    user_authorization: "feishuCLIUserAuthorization",
    applying: feishu ? "feishuCLIApplying" : "cliApplying",
    completed: feishu ? "feishuCLICompleted" : "cliApplying",
    stopping_workers: "cliStoppingWorkers",
    revoking_authorization: "cliRevokingAuthorization",
    removing_configuration: "cliRemovingConfiguration",
  };
  const requestError = error ? localizeAPIError(error, t) || errorMessage(error) : "";
  const storedError = resource && !active ? appConnectionError(resource, t) : "";
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className={scion ? styles.scionDialog : styles.settingsDialog} scrollBody={scion}>
        <DialogHeader>
          <div>
            <DialogTitle>{appName(definition.app_id, t, definition.name)}</DialogTitle>
            <DialogDescription>{feishu ? t("feishuCLIIntro") : appDescription(definition, t)}</DialogDescription>
          </div>
          <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" iconOnly />
        </DialogHeader>
        <DialogBody className={`${styles.settingsBody} ${styles.scrollableSettingsBody}`}>
          <div className={styles.cliStatus}>
            {requestError || storedError ? (
              <DismissibleAlert
                className={`${styles.cliError} ${styles.resourceError}`}
                messageKey={requestError || `${resource?.last_error_code}:${storedError}`}
                closeLabel={t("close")}
              >
                <CircleAlert size={16} aria-hidden="true" />
                <span role="alert">{requestError || storedError}</span>
              </DismissibleAlert>
            ) : null}
            {active || cleanupPending || !(requestError || storedError) ? (
              <p className={styles.cliNotice} role="status" aria-live="polite">
                {active ? (
                  <LoaderCircle className="motion-safe:animate-spin" size={16} aria-hidden="true" />
                ) : (
                  <Info size={16} aria-hidden="true" />
                )}
                <span>
                  {active
                    ? t(stages[operation?.stage ?? ""] ?? (feishu ? "feishuCLIPreparing" : "cliPreparing"))
                    : cleanupPending
                      ? t("cliCleanupRequired")
                      : resource
                        ? appAuthorizationSummary(resource, t) || appStatus(resource, t)
                        : t("appStatusNeedsConfiguration")}
                </span>
              </p>
            ) : null}
          </div>
          {cleanupPending && !active && operation?.failure_stage && stages[operation.failure_stage] ? (
            <p className={styles.hint}>{t("cliCleanupFailedStage", { stage: t(stages[operation.failure_stage]) })}</p>
          ) : null}
          {github && !active && !cleanupPending ? (
            <div className="flex flex-col items-start gap-3">
              <p className={styles.hint}>{t(ready ? "appGitHubDisconnectHint" : "appGitHubLoginHint")}</p>
              {onManualSetup ? (
                <Button variant="linkGray" size="sm" disabled={actionPending} onClick={onManualSetup}>
                  {t("appGitHubManual")}
                </Button>
              ) : null}
            </div>
          ) : null}
          {scion && !active ? <p className={styles.hint}>{t("scionCLILoginHint")}</p> : null}
          {feishu && !cleanupPending ? (
            <section className={styles.authorizationSteps} aria-label={t("feishuCLIAuthorizationSteps")}>
              <div className={styles.authorizationStepsHeader}>
                <strong>{t("feishuCLIAuthorizationSteps")}</strong>
                <p>{t("feishuCLIAuthorizationStepsHint")}</p>
              </div>
              {(["bot", "user"] as const).map((identity) => {
                const info = resource?.auth_status?.identities[identity];
                const completed = cliIdentityAuthorized(info);
                const current = active && !completed && activeIdentity === identity;
                const state = completed ? "completed" : current ? "current" : "pending";
                const label = t(identity === "bot" ? "feishuCLIBot" : "feishuCLIUser");
                return (
                  <div key={identity} className={styles.authorizationStep} data-state={state}>
                    <span className={styles.authorizationStepNumber} aria-hidden="true">
                      <img src={completed ? stepCompleted : current ? stepCurrent : stepPending} alt="" />
                    </span>
                    <span className={styles.authorizationStepCopy}>
                      <strong>
                        {label}
                        <span className={styles.authorizationStepState}>
                          {t(
                            completed
                              ? "feishuCLIStepCompleted"
                              : current
                                ? "feishuCLIStepCurrent"
                                : "feishuCLIStepPending",
                          )}
                        </span>
                      </strong>
                      <span>
                        {info?.appName ||
                          info?.userName ||
                          t(identity === "bot" ? "feishuCLIBotHint" : "feishuCLIUserHint")}
                      </span>
                    </span>
                    {current && operation?.authorization_url ? (
                      <span className={styles.authorizationStepActions}>
                        {feishu ? (
                          <Button
                            variant="linkGray"
                            size="sm"
                            aria-expanded={showQRCode}
                            onClick={() => setShowQRCode((visible) => !visible)}
                          >
                            {t(showQRCode ? "feishuCLIHideQRCode" : "feishuCLIShowQRCode")}
                          </Button>
                        ) : null}
                        <LinkButton
                          href={operation.authorization_url}
                          target="_blank"
                          rel="noopener noreferrer"
                          variant="primary"
                          size="sm"
                        >
                          {t(identity === "bot" ? "feishuCLIAuthorizeBot" : "feishuCLIAuthorizeUser")}
                        </LinkButton>
                      </span>
                    ) : null}
                  </div>
                );
              })}
            </section>
          ) : null}
          {github && active && !cancellingSession && operation?.user_code ? (
            <section className={styles.authorizationSteps} role="status">
              <p>{t("appGitHubDeviceHint")}</p>
              <GitHubDeviceCode key={operation.session_id} code={operation.user_code} t={t} />
            </section>
          ) : null}
          {!github && operation?.authorization_url && active ? (
            <div className="flex flex-col items-start gap-3">
              {(!feishu || showQRCode) && (
                <QRCodeSVG
                  value={operation.authorization_url}
                  size={168}
                  marginSize={2}
                  title={t(feishu ? "feishuCLIAuthorize" : "cliAuthorize")}
                />
              )}
              <p className={styles.hint}>{t(feishu ? "feishuCLIWaitHint" : "cliWaitHint")}</p>
            </div>
          ) : null}
          {resource?.migration && migrationWorkers.length > 0 ? (
            <div>
              <p>
                {t(
                  resource.migration.status === "completed"
                    ? "feishuCLIMigrationCompleted"
                    : "feishuCLIMigrationPending",
                )}
              </p>
              <ul>
                {migrationWorkers.map((worker) => (
                  <li key={worker.agent_id}>
                    {worker.agent_id} ·{" "}
                    {t(
                      worker.error_code
                        ? "errors.migration_failed"
                        : worker.verification_pending
                          ? "feishuCLIVerificationPending"
                          : worker.phase === "completed"
                            ? "feishuCLICompleted"
                            : "feishuCLIMigrationPending",
                    )}
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
          {resource?.checked_at && !resource.checked_at.startsWith("0001") ? (
            <p className={styles.hint}>
              {t("feishuCLICheckedAt", { time: new Date(resource.checked_at).toLocaleString() })}
            </p>
          ) : null}
          {resource?.package_version ? (
            <p className={styles.hint}>{t("feishuCLIVersion", { version: resource.package_version })}</p>
          ) : null}
          <p className={styles.hint}>{t("appResourceUsers", { count: resource?.bindings?.length ?? 0 })}</p>
          <ul className={styles.bindingList}>
            {resource?.bindings?.map((binding) => (
              <li key={binding.installation_id}>
                <a
                  href={`#/agents/${encodeURIComponent(binding.agent_id)}?tab=connectors&connector=${encodeURIComponent(binding.installation_id)}`}
                >
                  {binding.agent_name || binding.agent_id}
                </a>
                <span>
                  {appStatus({ ...resource, enabled: binding.enabled, status: binding.status, disconnected: false }, t)}
                  {binding.runtime_status === "configured"
                    ? ` · ${t("feishuCLIConfiguredRuntime")}`
                    : binding.runtime_status === "loaded"
                      ? ` · ${t("feishuCLILoadedRuntime")}`
                      : ""}
                </span>
              </li>
            ))}
          </ul>
        </DialogBody>
        <DialogFooter className={styles.cliFooter}>
          {active ? (
            <>
              <Button disabled={actionPending} onClick={() => void cancel()}>
                {t("cancel")}
              </Button>
              {!feishu && operation?.authorization_url && (!github || (operation.user_code && !cancellingSession)) ? (
                <div className={styles.cliFooterActions}>
                  <LinkButton
                    variant="primary"
                    href={operation.authorization_url}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {t(github ? "appGitHubAuthorize" : "cliAuthorize")}
                  </LinkButton>
                </div>
              ) : null}
            </>
          ) : (
            <>
              {canDisconnect ? (
                <div className={styles.cliFooterActions}>
                  {ready &&
                  !cleanupPending &&
                  feishu &&
                  !cliIdentityAuthorized(resource?.auth_status?.identities.user) ? (
                    <Button disabled={actionPending} onClick={() => void run("login")}>
                      {t("feishuCLILogin")}
                    </Button>
                  ) : null}
                  <Button variant="danger" disabled={actionPending} onClick={() => void run("disconnect")}>
                    {t(cleanupPending ? "cliRetryCleanup" : "appDisconnect")}
                  </Button>
                </div>
              ) : null}
              {!canDisconnect ? (
                <Button
                  className={styles.cliConnectAction}
                  variant="primary"
                  disabled={actionPending}
                  onClick={() => void run("connect")}
                >
                  {t(
                    feishu ? "feishuCLIConnect" : scion ? "scionCLIConnect" : github ? "appGitHubLogin" : "appConnect",
                  )}
                </Button>
              ) : null}
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
