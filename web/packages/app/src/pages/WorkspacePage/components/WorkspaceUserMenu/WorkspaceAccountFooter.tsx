import { useRef, useState } from "react";
import { OpenCSGLogoutDialog } from "@/components/business/OpenCSGConnectionDialog";
import { useWorkspaceDialogs } from "@/hooks/workspace";
import type { WorkspaceSidebarProps } from "@/hooks/workspace/contracts/sidebar";
import { latestSidebarUpdateVersion } from "@/models/upgradeStatus";
import { SidebarUpgradeButton } from "../SidebarUpgradeButton";
import { WorkspaceUserMenu } from "./WorkspaceUserMenu";
import styles from "./WorkspaceUserMenu.module.css";

type FooterProps = Pick<
  WorkspaceSidebarProps,
  | "authStatus"
  | "authExpired"
  | "authBusy"
  | "authError"
  | "theme"
  | "locale"
  | "onThemeChange"
  | "onLocaleChange"
  | "onLogout"
  | "onOpenSettings"
  | "showUpgradeControls"
  | "appVersion"
  | "upgradeStatus"
  | "upgradePhase"
  | "currentUserID"
  | "usersById"
  | "isSidebarCollapsed"
  | "t"
> & { onSelectDestination?: (action: () => void) => void };

export function WorkspaceAccountFooter({ onSelectDestination = (action) => action(), ...props }: FooterProps) {
  const { openProfile, openSettings, setFeedbackOpen } = useWorkspaceDialogs();
  const [updateNoticeDismissed, setUpdateNoticeDismissed] = useState(false);
  const [logoutOpen, setLogoutOpen] = useState(false);
  const accountTrigger = useRef<HTMLButtonElement>(null);
  const { t, isSidebarCollapsed } = props;
  const updateVersion = latestSidebarUpdateVersion(props);

  return (
    <div className={styles.footer}>
      {updateVersion && !updateNoticeDismissed ? (
        <SidebarUpgradeButton
          collapsed={isSidebarCollapsed}
          version={updateVersion}
          t={t}
          onClick={() => onSelectDestination(() => openSettings("version", true))}
          onDismiss={() => {
            setUpdateNoticeDismissed(true);
            accountTrigger.current?.focus({ preventScroll: true });
          }}
        />
      ) : null}
      <WorkspaceUserMenu
        triggerRef={accountTrigger}
        currentUser={props.usersById.get(props.currentUserID)}
        openCSG={{
          authenticated: props.authStatus.authenticated === true,
          expired: props.authExpired,
          baseURL: props.authStatus.base_url,
        }}
        theme={props.theme}
        locale={props.locale}
        t={t}
        presentation={isSidebarCollapsed ? "icon" : "row"}
        onThemeChange={props.onThemeChange}
        onLocaleChange={props.onLocaleChange}
        onOpenSettings={() => onSelectDestination(props.onOpenSettings)}
        onOpenProfile={() => onSelectDestination(() => openProfile(props.currentUserID))}
        onOpenCSGLogin={() => onSelectDestination(() => openSettings("account"))}
        onOpenCSGLogout={() => setLogoutOpen(true)}
        onOpenFeedback={(trigger) => onSelectDestination(() => setFeedbackOpen(true, trigger))}
      />
      <OpenCSGLogoutDialog
        busy={props.authBusy}
        error={props.authError}
        open={logoutOpen && props.authStatus.authenticated === true}
        t={t}
        onConfirm={async () => {
          if (await props.onLogout()) setLogoutOpen(false);
        }}
        onOpenChange={setLogoutOpen}
      />
    </div>
  );
}
