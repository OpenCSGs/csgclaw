import { useEffect, useRef, useState } from "react";
import { ChevronRight, Folder, Plus, Search } from "lucide-react";
import { Button, DialogBody, DialogFooter, DialogHeader, DialogRoot, DialogTitle, TextInput } from "@/components/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getMissingDriveDirectories } from "@/api/driveWorkspace";
import { getDriveChildFolderCounts, listDriveFiles } from "@/api/driveFiles";
import { CreateDriveDirectoryDialog, DriveBreadcrumb, DriveDialogContent } from "@/components/business/CloudDrive";
import type { TranslateFn } from "@/models/conversations";
import type { PersonalDrive } from "@/api/driveWorkspace";
import { personalDriveFilesKey, type usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import { useWorkspaceDialogs } from "@/hooks/workspace";
import { useDriveVisibility } from "@/hooks/workspace/useDriveVisibility";
import { workspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { driveConnectionKey, isHiddenPath } from "@/models/drive";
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
  const savingSelection = useRef(false);
  const connection = drive && driveConnectionKey(drive);
  const [creatingIn, setCreatingIn] = useState("");
  const creating = signedIn && connection === creatingIn;
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open && !creating && !savingSelection.current) onClose();
      }}
    >
      <DriveDialogContent
        scrollBody
        onCloseAutoFocus={(event) => (openingSettings.current ? event.preventDefault() : props.onCloseAutoFocus(event))}
      >
        {signedIn && drive ? (
          <DriveFolders
            key={connection}
            {...props}
            drive={drive}
            creating={creating}
            savingSelection={savingSelection}
            setCreating={(open) => setCreatingIn(open && connection ? connection : "")}
          />
        ) : (
          <>
            <DialogHeader>
              <DialogTitle>{t("driveChooseDirectory")}</DialogTitle>
            </DialogHeader>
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
  account,
  id,
  value,
  personal,
  drive,
  onSelect,
  onClose,
  t,
  creating,
  setCreating,
  savingSelection,
}: PickerProps & {
  drive: PersonalDrive;
  creating: boolean;
  setCreating: (open: boolean) => void;
  savingSelection: { current: boolean };
}) {
  const queries = useQueryClient();
  const { showHidden, setShowHidden } = useDriveVisibility(workspaceAccess(account).accountKey);
  const createButton = useRef<HTMLButtonElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const [current, setPath] = useState(
    () => (id === drive.drive_id && relativeDriveFolder(drive.mount_point, value)) || "",
  );
  const path = showHidden || !isHiddenPath(current) ? current : "";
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
  const refreshPersonal = personal.refetch;
  const mountCheckedAt = Math.max(query.dataUpdatedAt, query.errorUpdatedAt);
  useEffect(() => {
    if (mountCheckedAt) void refreshPersonal();
  }, [mountCheckedAt, refreshPersonal]);
  const counts = useQuery({
    queryKey: [...key, "folder-counts", showHidden],
    queryFn: ({ signal }) => getDriveChildFolderCounts(drive.drive_id, path, signal, !showHidden),
    enabled: query.isSuccess && !query.isFetching && Boolean(query.data?.some((entry) => entry.is_dir)),
    retry: false,
    staleTime: 30_000,
  });
  const parts = path ? path.split("/") : [];
  const createTitle = t(path ? "driveNewFolder" : "driveNewProject");
  const searching = Boolean(search.trim());
  const ready = query.isSuccess && !query.isFetching;
  const folderEntries = (query.data ?? []).filter((entry) => entry.is_dir);
  const folders = folderEntries
    .filter(
      (f) =>
        (showHidden || !isHiddenPath(f.path)) && f.name.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()),
    )
    .sort((a, b) => a.name.localeCompare(b.name));
  function navigate(next: string) {
    if (saving) return;
    setPath(next);
    searchInput.current?.focus();
    setSearch("");
    setError(undefined);
  }
  async function select() {
    if (savingSelection.current || !ready || searching) return;
    savingSelection.current = true;
    setSaving(true);
    setError(undefined);
    try {
      if (path) {
        const missing = await getMissingDriveDirectories(drive.drive_id, [path], new AbortController().signal);
        if (missing.includes(path)) {
          throw { code: "drive_file_missing", filePath: path };
        }
      }
      await onSelect(cloudTaskDirectory(drive, path));
      onClose();
    } catch (cause) {
      setError(cause);
    } finally {
      savingSelection.current = false;
      setSaving(false);
    }
  }
  return (
    <>
      <DialogHeader className={styles.cloudHeader}>
        <DialogTitle>{t("driveChooseDirectory")}</DialogTitle>
        <label className={styles.folderSearch}>
          <Search size={15} aria-hidden="true" />
          <TextInput
            ref={searchInput}
            autoFocus
            type="search"
            size="sm"
            variant="plain"
            aria-label={t("driveSearchFolders")}
            placeholder={t("driveSearchFolders")}
            value={search}
            disabled={saving}
            onChange={(event) => setSearch(event.target.value)}
          />
        </label>
      </DialogHeader>
      <DialogBody className={styles.cloudFolders}>
        <div className={styles.folderToolbar}>
          <DriveBreadcrumb parts={parts} onNavigate={navigate} wrap t={t} />
          <Button
            ref={createButton}
            size="sm"
            variant="linkColor"
            disabled={saving || !ready}
            onClick={() => setCreating(true)}
          >
            <Plus size={16} aria-hidden="true" />
            {createTitle}
          </Button>
        </div>
        <div className={styles.folderList} key={path}>
          {query.isPending ? (
            <p className={styles.folderMessage} role="status">
              {t("driveMountChecking")}
            </p>
          ) : query.isError ? (
            <div className={styles.mountError} role="alert">
              <span>{localizeAPIError(query.error, t)}</span>
              {path && (
                <Button size="sm" onClick={() => navigate("")}>
                  {t("driveBackToRoot")}
                </Button>
              )}
              <Button size="sm" disabled={query.isFetching} onClick={() => void query.refetch()}>
                {t("driveRetry")}
              </Button>
            </div>
          ) : folders.length ? (
            folders.map((folder) => {
              const count =
                counts.isSuccess && Object.hasOwn(counts.data, folder.name) ? counts.data[folder.name] : undefined;
              const description =
                count !== undefined && count > 0
                  ? t(count === 1 ? "driveOneSubfolder" : "driveSubfolderCount", { count })
                  : undefined;
              return (
                <button
                  key={folder.path}
                  data-csg-control="button"
                  data-hidden-item={isHiddenPath(folder.path)}
                  className={styles.folderRow}
                  type="button"
                  title={folder.name}
                  aria-label={folder.name}
                  aria-description={description}
                  disabled={saving}
                  onClick={() => navigate(folder.path)}
                >
                  <Folder size={17} aria-hidden="true" />
                  <span className={styles.folderName}>{folder.name}</span>
                  {description && <span className={styles.folderCount}>{description}</span>}
                  <ChevronRight size={15} aria-hidden="true" />
                </button>
              );
            })
          ) : !searching && !showHidden && folderEntries.length ? (
            <Button size="sm" variant="linkColor" onClick={() => setShowHidden(true)}>
              {t("driveShowHidden")}
            </Button>
          ) : (
            <p className={styles.folderMessage}>
              {t(searching ? "driveNoMatchingFolders" : path ? "driveNoSubfolders" : "driveNoProjects")}
            </p>
          )}
        </div>
        {error != null && (
          <p className={styles.folderMessage} role="alert">
            {localizeAPIError(error, t)}
          </p>
        )}
      </DialogBody>
      <DialogFooter className={styles.cloudFooter}>
        <p className={styles.mountHint}>{t("driveMountDirectoryHint")}</p>
        <Button size="sm" onClick={onClose} disabled={saving}>
          {t("cancel")}
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={saving}
          disabled={!ready || searching || saving}
          onClick={() => void select()}
        >
          {t(path ? "driveUseFolder" : "driveUseAll")}
        </Button>
      </DialogFooter>
      {creating && (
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
            if (isHiddenPath(directory)) setShowHidden(true);
            navigate(directory);
            void queries.invalidateQueries({ queryKey: personalDriveFilesKey(drive) });
          }}
        />
      )}
    </>
  );
}
