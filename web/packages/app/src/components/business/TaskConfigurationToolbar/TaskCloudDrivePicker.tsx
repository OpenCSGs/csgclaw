import { useRef, useState } from "react";
import { ChevronRight, Cloud, Folder, Plus } from "lucide-react";
import {
  Button,
  DialogBody,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  SegmentedControl,
  TextInput,
} from "@/components/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getDriveChildFolderCounts, listDriveFiles } from "@/api/driveFiles";
import { CreateDriveDirectoryDialog, DriveBreadcrumb, DriveDialogContent } from "@/components/business/CloudDrive";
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
  const [createDriveID, setCreateDriveID] = useState("");
  const creating = signedIn && drive?.drive_id === createDriveID;
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open && !creating) onClose();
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
          <DriveFolders
            key={drive.drive_id}
            {...props}
            drive={drive}
            creating={creating}
            setCreating={(open) => setCreateDriveID(open ? drive.drive_id : "")}
          />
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

function DriveFolders({
  id,
  value,
  drive,
  onSelect,
  onClose,
  t,
  creating,
  setCreating,
}: PickerProps & { drive: PersonalDrive; creating: boolean; setCreating: (open: boolean) => void }) {
  const queries = useQueryClient();
  const createButton = useRef<HTMLButtonElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const [path, setPath] = useState(
    () => (id === drive.drive_id && relativeDriveFolder(drive.mount_point, value)) || "",
  );
  const [scope, setScope] = useState<"all" | "directory">(() =>
    id === drive.drive_id && value === drive.mount_point ? "all" : "directory",
  );
  const all = scope === "all";
  const queryPath = all ? "" : path;
  const [search, setSearch] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>();
  const key = [...personalDriveFilesKey(drive), "workspace", queryPath];
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => listDriveFiles(drive.drive_id, queryPath, signal, true),
    refetchOnMount: "always",
    staleTime: 0,
    retry: false,
  });
  const counts = useQuery({
    queryKey: [...key, "folder-counts"],
    queryFn: ({ signal }) => getDriveChildFolderCounts(drive.drive_id, queryPath, signal),
    enabled: !all && query.isSuccess && !query.isFetching && Boolean(query.data?.some((entry) => entry.is_dir)),
    retry: false,
    staleTime: 30_000,
  });
  const parts = path ? path.split("/") : [];
  const createTitle = t(path ? "driveNewFolder" : "driveNewProject");
  const searching = Boolean(search.trim());
  const ready = query.isSuccess && !query.isFetching;
  const folders = (query.data ?? [])
    .filter((f) => f.is_dir && f.name.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))
    .sort((a, b) => a.name.localeCompare(b.name));
  function navigate(next: string) {
    if (saving) return;
    setPath(next);
    setSearch("");
    setError(undefined);
  }
  async function select(directory: string) {
    setSaving(true);
    setError(undefined);
    try {
      await onSelect(cloudTaskDirectory(drive, directory));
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
        <div
          className={styles.mountStatus}
          role="status"
          data-state={ready ? "ready" : query.isError && !query.isFetching ? "error" : "pending"}
        >
          <Cloud size={16} aria-hidden="true" />
          <span>
            {t(
              ready
                ? "driveMountReady"
                : query.isError && !query.isFetching
                  ? "driveMountUnavailable"
                  : "driveMountChecking",
            )}
          </span>
        </div>
        <SegmentedControl
          label={t("driveMountScope")}
          className={styles.mountScope}
          value={scope}
          options={[
            { value: "all", label: t("driveMountAll"), disabled: saving },
            { value: "directory", label: t("driveMountDirectory"), disabled: saving },
          ]}
          onChange={(next) => {
            setScope(next);
            setError(undefined);
          }}
        />
        <p className={styles.mountHint}>{t(all ? "driveMountAllHint" : "driveMountDirectoryHint")}</p>
        {all ? (
          <div className={styles.mountRoot}>
            <Cloud size={20} aria-hidden="true" />
            <div>
              <strong>{t("driveAllProjects")}</strong>
              <span title={drive.mount_point}>{drive.mount_point}</span>
            </div>
          </div>
        ) : (
          <>
            <TextInput
              ref={searchInput}
              autoFocus
              aria-label={t("driveSearchFolders")}
              placeholder={t("driveSearchFolders")}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
            {!searching && <DriveBreadcrumb parts={parts} onNavigate={navigate} t={t} />}
            <div className={styles.folderList}>
              {!searching && (
                <button
                  type="button"
                  ref={createButton}
                  data-csg-control="button"
                  className={styles.createFolderRow}
                  disabled={saving || !ready}
                  onClick={() => setCreating(true)}
                >
                  <Plus size={16} aria-hidden="true" />
                  {createTitle}
                </button>
              )}
              {!ready ? null : folders.length ? (
                folders.map((folder) => {
                  const count =
                    counts.isSuccess && Object.hasOwn(counts.data, folder.name) ? counts.data[folder.name] : undefined;
                  const description =
                    count !== undefined && count > 0
                      ? t(count === 1 ? "driveOneSubfolder" : "driveSubfolderCount", { count })
                      : undefined;
                  return (
                    <div key={folder.name} className={styles.folderItem}>
                      <button
                        data-csg-control="button"
                        className={styles.folderRow}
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
                        <ChevronRight size={14} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        data-csg-control="button"
                        className={styles.useFolder}
                        disabled={saving || !ready}
                        aria-label={t("driveUseNamedFolder", { name: folder.name })}
                        onClick={() => void select(folder.path)}
                      >
                        {t("driveUseShort")}
                      </button>
                    </div>
                  );
                })
              ) : (
                <p className={styles.folderMessage}>
                  {t(searching ? "driveNoMatchingFolders" : path ? "driveNoSubfolders" : "driveNoProjects")}
                </p>
              )}
            </div>
          </>
        )}
        {query.isError && !query.isFetching && (
          <div className={styles.mountError} role="alert">
            <span>{localizeAPIError(query.error, t)}</span>
            <Button size="sm" variant="secondaryGray" onClick={() => void query.refetch()}>
              {t("driveRetry")}
            </Button>
          </div>
        )}
        {error != null && (
          <p className={styles.folderMessage} role="alert">
            {localizeAPIError(error, t)}
          </p>
        )}
      </DialogBody>
      <DialogFooter className={styles.cloudFooter}>
        <span
          className={styles.cloudCurrent}
          title={all ? t("driveAllProjects") : [t("driveAllProjects"), ...parts].join("/")}
        >
          <Cloud size={13} />
          <span>{all ? t("driveAllProjects") : (parts.at(-1) ?? t("driveAllProjects"))}</span>
        </span>
        <Button size="sm" onClick={onClose} disabled={saving}>
          {t("cancel")}
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={saving}
          disabled={saving || !ready || (!all && (!path || searching))}
          onClick={() => void select(queryPath)}
        >
          {t(all ? "driveUseAll" : "driveUseFolder")}
        </Button>
      </DialogFooter>
      {creating && !all && (
        <CreateDriveDirectoryDialog
          kind={path ? "folder" : "project"}
          parent={path}
          driveID={drive.drive_id}
          requireMount
          initialName={createTitle}
          t={t}
          onClose={() => setCreating(false)}
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            const button = createButton.current;
            if (button && !button.disabled) button.focus();
            else searchInput.current?.focus();
          }}
          onCreated={(directory) => {
            setCreating(false);
            navigate(directory);
            void queries.invalidateQueries({ queryKey: personalDriveFilesKey(drive) });
            if (path) void select(directory);
          }}
        />
      )}
    </>
  );
}
