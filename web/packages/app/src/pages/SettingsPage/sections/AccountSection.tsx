import { useState } from "react";
import {
  OpenCSGConnectionDialog,
  OpenCSGLogoutDialog,
  OpenCSGSwitchDialog,
} from "@/components/business/OpenCSGConnectionDialog";
import { Button } from "@/components/ui";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { isAuthenticated } from "@/models/auth";
import {
  authEnvironmentDisplayLabel,
  authEnvironmentDraftFromStatus,
  defaultAuthEnvironmentDraft,
  type AuthEnvironmentDraft,
} from "@/models/authEnvironment";
import { SettingsRow } from "./SettingsRow";
import { useAuthLoginDialog } from "@/hooks/workspace/useAuthLoginDialog";
import styles from "../SettingsPage.module.css";
import accountSectionStyles from "./AccountSection.module.css";

export function AccountSection() {
  const controller = useWorkspaceControllerContext();
  const sidebar = controller.sidebarProps;
  const [logoutOpen, setLogoutOpen] = useState(false);
  const [switchOpen, setSwitchOpen] = useState(false);
  const [switchTarget, setSwitchTarget] = useState<AuthEnvironmentDraft | null>(null);
  const { loginDialog, openLoginDialog } = useAuthLoginDialog();

  if (!sidebar) {
    return null;
  }

  const t = sidebar.t;
  const signedIn = isAuthenticated(sidebar.authStatus);
  const accountName =
    sidebar.authStatus.name || sidebar.authStatus.user_id || sidebar.authStatus.user_uuid || t("csghubSignedIn");
  const activeAuthEnvironmentDraft = authEnvironmentDraftFromStatus(
    sidebar.authStatus,
    sidebar.authEnvironment ?? defaultAuthEnvironmentDraft(),
  );
  const authEnvironmentLabel = authEnvironmentDisplayLabel(activeAuthEnvironmentDraft, t("csghubEnvCustom"));

  // Clear the current identity before authenticating against another site.
  async function handleSwitchEnvironment() {
    if (!sidebar || !switchTarget || !(await sidebar.onLogout())) return;
    setSwitchTarget(null);
    void sidebar.onLogin(switchTarget);
  }

  return (
    <>
      <SettingsRow title={t("settingsOpenCSGAccount")} description={t("settingsOpenCSGDescription")}>
        <div className={`${styles.formGrid} ${styles.accountFormGrid}`}>
          <div className={styles.formItem}>
            <span>{t("currentAccount")}</span>
            <strong className={accountSectionStyles.fieldValue}>
              {signedIn ? accountName : t("csghubNotSignedIn")}
            </strong>
          </div>
          <div className={styles.formItem}>
            <span>{t("settingsEnvironmentLabel")}</span>
            <strong className={accountSectionStyles.fieldValue}>{signedIn ? authEnvironmentLabel : "-"}</strong>
          </div>
          <div className={`${styles.formActions} ${styles.spanAll}`}>
            {sidebar.authExpired ? (
              <Button
                variant="primary"
                size="md"
                disabled={sidebar.authBusy}
                onClick={() => openLoginDialog(activeAuthEnvironmentDraft)}
              >
                {t("csghubReauthorize")}
              </Button>
            ) : null}
            {signedIn ? (
              <>
                <Button
                  variant="secondaryGray"
                  size="md"
                  disabled={sidebar.authBusy}
                  onClick={() => setSwitchOpen(true)}
                >
                  {t("csghubSwitchEnvironment")}
                </Button>
                <Button
                  variant="secondaryGray"
                  size="md"
                  disabled={sidebar.authBusy}
                  loading={sidebar.authLoggingOut}
                  loadingLabel={t("csghubSigningOut")}
                  onClick={() => setLogoutOpen(true)}
                >
                  {t("csghubSignOut")}
                </Button>
              </>
            ) : (
              <Button
                variant="primary"
                size="md"
                disabled={sidebar.authBusy}
                loading={sidebar.authBusy}
                loadingLabel={sidebar.authLoggingOut ? t("csghubSigningOut") : t("csghubSigningIn")}
                onClick={() => openLoginDialog()}
              >
                {sidebar.authLoggingOut
                  ? t("csghubSigningOut")
                  : sidebar.authPending
                    ? t("csghubReauthorize")
                    : t("settingsAccountLogin")}
              </Button>
            )}
          </div>
          {sidebar.authPending ? (
            <p className={accountSectionStyles.statusHint}>{t("csghubLoginPendingDetail")}</p>
          ) : null}
          {sidebar.authError ? <p className={accountSectionStyles.inlineError}>{sidebar.authError}</p> : null}
        </div>
      </SettingsRow>

      {loginDialog}
      <OpenCSGLogoutDialog
        busy={sidebar.authBusy}
        error={sidebar.authError}
        open={logoutOpen && signedIn}
        t={t}
        onConfirm={async () => {
          if (await sidebar.onLogout()) setLogoutOpen(false);
        }}
        onOpenChange={setLogoutOpen}
      />
      <OpenCSGConnectionDialog
        busy={sidebar.authBusy}
        environment={activeAuthEnvironmentDraft}
        locale={sidebar.locale}
        open={switchOpen}
        t={t}
        variant="switch-site"
        onConnect={(target) => {
          setSwitchOpen(false);
          setSwitchTarget(target);
        }}
        onOpenChange={setSwitchOpen}
      />
      <OpenCSGSwitchDialog
        accountName={accountName}
        busy={sidebar.authBusy}
        environmentLabel={authEnvironmentLabel}
        targetLabel={switchTarget ? authEnvironmentDisplayLabel(switchTarget, t("csghubEnvCustom")) : ""}
        error={sidebar.authError}
        open={Boolean(switchTarget)}
        t={t}
        onConfirm={() => void handleSwitchEnvironment()}
        onOpenChange={(open) => {
          if (!open) setSwitchTarget(null);
        }}
      />
    </>
  );
}
