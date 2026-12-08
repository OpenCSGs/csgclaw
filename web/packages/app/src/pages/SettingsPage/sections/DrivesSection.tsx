import { useState } from "react";
import { Button } from "@/components/ui";
import {
  cloudDriveLabel,
  saveCloudDrive,
  removeCloudDrive,
  type DriveWorkspace,
  type SavedDrive,
} from "@/api/driveWorkspace";
import { useWorkspaceControllerContext, useWorkspaceDialogs } from "@/hooks/workspace";
import { useCloudDrives } from "@/hooks/workspace/useCloudDrives";
import { isAuthenticated } from "@/models/auth";
import { localizeAPIError } from "@/shared/i18n";
import { SettingsRow } from "./SettingsRow";
import { DriveWorkspaceFields } from "./DriveWorkspaceFields";
import styles from "../SettingsPage.module.css";

export function DrivesSection() {
  const { sidebarProps: sidebar } = useWorkspaceControllerContext();
  if (!sidebar) return null;
  return (
    <AccountDrives
      key={JSON.stringify([sidebar.authStatus?.base_url, sidebar.authStatus?.user_uuid, sidebar.authStatus?.user_id])}
    />
  );
}

function AccountDrives() {
  const { sidebarProps: sidebar, agentViewProps } = useWorkspaceControllerContext();
  const { openSettings } = useWorkspaceDialogs();
  const query = useCloudDrives(sidebar?.authStatus);
  const [edit, setEdit] = useState<{ id: string; drive: DriveWorkspace; point: string }>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  if (!sidebar) return null;
  const { t, locale } = sidebar;
  const authenticated = isAuthenticated(sidebar.authStatus);
  function start(item?: SavedDrive) {
    setError(undefined);
    setEdit({
      id: item?.id ?? "",
      drive: item ?? { user_id: "", bucket: "", prefix: "" },
      point: item?.mount_point ?? "",
    });
  }
  async function update(action: () => Promise<unknown>) {
    setBusy(true);
    setError(undefined);
    try {
      await action();
      setEdit(undefined);
      await query.refetch();
    } catch (cause) {
      setError(cause);
    } finally {
      setBusy(false);
    }
  }
  return (
    <SettingsRow title={t("driveCloudDrive")} description={t("driveSettingsHint")}>
      {!authenticated ? (
        <Button onClick={() => openSettings("account")}>{t("errors.drive_login_required")}</Button>
      ) : (
        <>
          {query.isLoading && <p role="status">{t("driveLoading")}</p>}
          {query.data?.map((item) => (
            <div key={item.id} className={styles.formActions}>
              <strong>{cloudDriveLabel(item)}</strong>
              <span>{item.mount_point}</span>
              <Button disabled={busy} onClick={() => start(item)}>
                {t("edit")}
              </Button>
              <Button disabled={busy} onClick={() => void update(() => removeCloudDrive(item.id))}>
                {t("delete")}
              </Button>
            </div>
          ))}
          {edit ? (
            <fieldset disabled={busy} className={styles.driveForm}>
              <div className={styles.formGrid}>
                <DriveWorkspaceFields
                  key={edit.id}
                  authenticated
                  locale={locale}
                  canPick={agentViewProps?.directoryPickerAvailable !== false}
                  value={edit.drive}
                  point={edit.point}
                  onChange={(drive, point) =>
                    setEdit({ ...edit, drive: { ...drive, use_server_modtime: edit.drive.use_server_modtime }, point })
                  }
                />
                <div className={styles.formActions}>
                  <Button
                    variant="primary"
                    disabled={busy || !edit.drive.bucket || !edit.drive.user_id || !edit.point.trim()}
                    onClick={() => void update(() => saveCloudDrive(edit.id, edit.drive, edit.point.trim()))}
                  >
                    {t("save")}
                  </Button>
                  <Button onClick={() => setEdit(undefined)}>{t("cancel")}</Button>
                </div>
              </div>
            </fieldset>
          ) : (
            <Button onClick={() => start()}>{t("driveAdd")}</Button>
          )}
          {error || query.error ? (
            <p role="alert">
              {localizeAPIError(error ?? query.error, t)}{" "}
              {query.error && <Button onClick={() => void query.refetch()}>{t("driveRetry")}</Button>}
            </p>
          ) : null}
        </>
      )}
    </SettingsRow>
  );
}
