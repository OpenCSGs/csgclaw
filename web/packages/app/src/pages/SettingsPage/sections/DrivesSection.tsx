import { Button } from "@/components/ui";
import { useWorkspaceControllerContext, useWorkspaceDialogs } from "@/hooks/workspace";
import { usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import { isAuthenticated } from "@/models/auth";
import { localizeAPIError } from "@/shared/i18n";
import { SettingsRow } from "./SettingsRow";

export function DrivesSection() {
  const { sidebarProps: sidebar } = useWorkspaceControllerContext();
  const { openSettings } = useWorkspaceDialogs();
  const personal = usePersonalDrive(sidebar?.authStatus);
  if (!sidebar) return null;
  const { t, authStatus } = sidebar;
  return (
    <SettingsRow title={t("driveCloudDrive")} description={t("driveSettingsHint")}>
      {!isAuthenticated(authStatus) ? (
        <Button onClick={() => openSettings("account")}>{t("errors.drive_login_required")}</Button>
      ) : personal.error ? (
        <p role="alert">{localizeAPIError(personal.error, t)}</p>
      ) : personal.data ? (
        <p>{personal.data.mount_point}</p>
      ) : (
        <p role="status">{t("driveLoading")}</p>
      )}
    </SettingsRow>
  );
}
