import { useRef, useState } from "react";
import { ChevronRight, Cloud, Folder } from "lucide-react";
import { Button, DialogBody, DialogFooter, DialogHeader, DialogRoot, DialogTitle, TextInput } from "@/components/ui";
import { useQuery } from "@tanstack/react-query";
import { getDriveChildFolderCounts, listDriveFiles } from "@/api/driveFiles";
import { DriveBreadcrumb, DriveDialogContent } from "@/components/business/CloudDrive";
import type { TranslateFn } from "@/models/conversations";
import type { PersonalDrive } from "@/api/driveWorkspace";
import { personalDriveFilesKey, type usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import { useWorkspaceDialogs } from "@/hooks/workspace";
import { isAuthenticated, type AuthStatus } from "@/models/auth";
import { cloudTaskDirectory, relativeDriveFolder, type CloudTaskDirectory } from "@/shared/storage/taskDirectories";
import { localizeAPIError } from "@/shared/i18n";
import styles from "./TaskConfigurationToolbar.module.css";

export type TaskCloudDriveChoice = {
  personal: ReturnType<typeof usePersonalDrive>;
  id?: string;
  account?: AuthStatus;
  onSelect: (choice: CloudTaskDirectory) => Promise<void>;
};

type PickerProps = TaskCloudDriveChoice & {
  value: string;
  onClose: () => void;
  onCloseAutoFocus: (event: Event) => void;
  t: TranslateFn;
};

export function TaskCloudDrivePicker(props: PickerProps) {
  const { personal, account, onClose, t } = props;
  const drive = personal.data;
  const { openSettings } = useWorkspaceDialogs();
  const signedIn = isAuthenticated(account);
  const openingSettings = useRef(false);
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DriveDialogContent
        scrollBody
        onCloseAutoFocus={(event) => (openingSettings.current ? event.preventDefault() : props.onCloseAutoFocus(event))}
      >
        <DialogHeader>
          <DialogTitle>{t("driveChooseDirectory")}</DialogTitle>
        </DialogHeader>
        {signedIn && drive ? (
          <DriveFolders key={drive.drive_id} {...props} drive={drive} />
        ) : (
          <>
            <DialogBody>
              {signedIn && personal.isPending ? (
                <p className={styles.folderMessage} role="status">
                  {t("driveLoading")}
                </p>
              ) : signedIn && personal.error ? (
                <p className={styles.folderMessage} role="alert">
                  {localizeAPIError(personal.error, t)}{" "}
                  {!personal.unavailable && (
                    <Button size="sm" onClick={() => void personal.refetch()}>
                      {t("driveRetry")}
                    </Button>
                  )}
                </p>
              ) : (
                <>
                  <Button
                    onClick={() => {
                      openingSettings.current = true;
                      onClose();
                      openSettings("account");
                    }}
                  >
                    {t("errors.drive_login_required")}
                  </Button>
                </>
              )}
            </DialogBody>
            <DialogFooter className={styles.cloudFooter}>
              <Button size="sm" onClick={onClose}>
                {t("cancel")}
              </Button>
            </DialogFooter>
          </>
        )}
      </DriveDialogContent>
    </DialogRoot>
  );
}

function DriveFolders({ id, value, drive, onSelect, onClose, t }: PickerProps & { drive: PersonalDrive }) {
  const driveLabel = drive.user_id;
  const [path, setPath] = useState(
    () => (id === drive.drive_id && relativeDriveFolder(drive.mount_point, value)) || "",
  );
  const [search, setSearch] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>();
  const key = [...personalDriveFilesKey(drive), "workspace", path];
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => listDriveFiles(drive.drive_id, path, signal, true),
    refetchOnMount: "always",
    staleTime: 0,
    retry: false,
  });
  const counts = useQuery({
    queryKey: [...key, "folder-counts"],
    queryFn: ({ signal }) => getDriveChildFolderCounts(drive.drive_id, path, signal),
    enabled: query.isSuccess && !query.isFetching && Boolean(query.data?.some((entry) => entry.is_dir)),
    retry: false,
    staleTime: 30_000,
  });
  const loadError = query.error ?? counts.error;
  const parts = path ? path.split("/") : [];
  const folders = (query.data ?? [])
    .filter((f) => f.is_dir && f.name.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))
    .sort((a, b) => a.name.localeCompare(b.name));
  function navigate(next: string) {
    if (saving) return;
    setPath(next);
    setSearch("");
    setError(undefined);
  }
  async function select() {
    setSaving(true);
    setError(undefined);
    try {
      await onSelect(cloudTaskDirectory(drive, path));
      onClose();
    } catch (cause) {
      setError(cause);
    } finally {
      setSaving(false);
    }
  }
  return (
    <>
      <DialogBody className={styles.cloudFolders}>
        <TextInput
          autoFocus
          aria-label={t("driveSearchFolders")}
          placeholder={t("driveSearchFolders")}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <DriveBreadcrumb parts={parts} onNavigate={navigate} t={t} />
        <div className={styles.folderList}>
          {query.isPending || query.isFetching ? (
            <p className={styles.folderMessage} role="status">
              {t("driveLoading")}
            </p>
          ) : loadError ? (
            <p className={styles.folderMessage} role="alert">
              {localizeAPIError(loadError, t)}{" "}
              <Button size="sm" onClick={() => void (query.error ? query.refetch() : counts.refetch())}>
                {t("driveRetry")}
              </Button>
            </p>
          ) : folders.length ? (
            folders.map((folder) => {
              const count = counts.data && Object.hasOwn(counts.data, folder.name) ? counts.data[folder.name] : 0;
              const description =
                count > 0 ? t(count === 1 ? "driveOneSubfolder" : "driveSubfolderCount", { count }) : undefined;
              return (
                <button
                  className={styles.folderRow}
                  key={folder.name}
                  type="button"
                  title={folder.name}
                  aria-label={folder.name}
                  aria-description={description}
                  disabled={saving}
                  onClick={() => navigate(folder.path)}
                >
                  <Folder size={16} aria-hidden="true" />
                  <span className={styles.folderName}>{folder.name}</span>
                  {description && <span className={styles.folderCount}>{description}</span>}
                  {(!counts.data || count > 0) && <ChevronRight size={14} aria-hidden="true" />}
                </button>
              );
            })
          ) : (
            <p className={styles.folderMessage}>{t(search.trim() ? "driveNoMatchingFolders" : "driveNoSubfolders")}</p>
          )}
        </div>
        {error != null && (
          <p className={styles.folderMessage} role="alert">
            {localizeAPIError(error, t)}
          </p>
        )}
      </DialogBody>
      <DialogFooter className={styles.cloudFooter}>
        <span className={styles.cloudCurrent} title={[driveLabel, ...parts].join("/")}>
          <Cloud size={13} />
          <span>{parts.at(-1) ?? driveLabel}</span>
        </span>
        <Button size="sm" onClick={onClose} disabled={saving}>
          {t("cancel")}
        </Button>
        <Button
          size="sm"
          disabled={saving || query.isFetching || !query.isSuccess || Boolean(loadError)}
          onClick={() => void select()}
        >
          {t("driveUseFolder")}
        </Button>
      </DialogFooter>
    </>
  );
}
