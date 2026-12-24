import { useEffect, useRef, useState } from "react";
import { Check, ChevronRight, Cloud, Folder, Plus } from "lucide-react";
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
        <DialogHeader>
          <DialogTitle>{t("driveChooseDirectory")}</DialogTitle>
        </DialogHeader>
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
  const [selection, setCandidate] = useState(current);
  const path = showHidden || !isHiddenPath(current) ? current : "";
  const candidate = showHidden || !isHiddenPath(selection) ? selection : "";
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
  const refreshPersonal = personal.refetch;
  const mountCheckedAt = Math.max(query.dataUpdatedAt, query.errorUpdatedAt);
  useEffect(() => {
    if (mountCheckedAt) void refreshPersonal();
  }, [mountCheckedAt, refreshPersonal]);
  const counts = useQuery({
    queryKey: [...key, "folder-counts", showHidden],
    queryFn: ({ signal }) => getDriveChildFolderCounts(drive.drive_id, queryPath, signal, !showHidden),
    enabled: !all && query.isSuccess && !query.isFetching && Boolean(query.data?.some((entry) => entry.is_dir)),
    retry: false,
    staleTime: 30_000,
  });
  const parts = path ? path.split("/") : [];
  const createTitle = t(path ? "driveNewFolder" : "driveNewProject");
  const searching = Boolean(search.trim());
  const missingFolder =
    query.isError &&
    typeof query.error === "object" &&
    query.error !== null &&
    "code" in query.error &&
    query.error.code === "drive_file_missing";
  const selectedPath = all ? "" : candidate;
  const selectionLabel = [t("driveAllProjects"), ...selectedPath.split("/").filter(Boolean)].join(" / ");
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
    setCandidate(next);
    setSearch("");
    setError(undefined);
  }
  async function select(directory: string) {
    if (savingSelection.current) return;
    savingSelection.current = true;
    setSaving(true);
    setError(undefined);
    try {
      if (directory) {
        const missing = await getMissingDriveDirectories(drive.drive_id, [directory], new AbortController().signal);
        if (missing.includes(directory)) {
          throw { code: "drive_file_missing", filePath: directory };
        }
      }
      await onSelect(cloudTaskDirectory(drive, directory));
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
      <DialogBody className={styles.cloudFolders}>
        <div
          className={styles.mountStatus}
          role="status"
          data-state={ready || missingFolder ? "ready" : query.isError && !query.isFetching ? "error" : "pending"}
        >
          <Cloud size={16} aria-hidden="true" />
          <span>
            {t(
              ready || missingFolder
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
              disabled={saving}
              onChange={(e) => setSearch(e.target.value)}
            />
            <DriveBreadcrumb parts={parts} onNavigate={navigate} t={t} />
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
                    <div
                      key={folder.name}
                      className={styles.folderItem}
                      data-selected={candidate === folder.path}
                      data-hidden-item={isHiddenPath(folder.path)}
                    >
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
                      <Button
                        size="sm"
                        variant="secondaryGray"
                        className={styles.useFolder}
                        disabled={saving || !ready}
                        aria-pressed={candidate === folder.path}
                        aria-label={t("driveSelectNamedFolder", { name: folder.name })}
                        onClick={() => {
                          setCandidate(folder.path);
                          setError(undefined);
                        }}
                      >
                        {candidate === folder.path && <Check size={13} aria-hidden="true" />}
                        {t(candidate === folder.path ? "driveFolderSelected" : "driveSelectFolder")}
                      </Button>
                    </div>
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
          </>
        )}
        {query.isError && !query.isFetching && (
          <div className={styles.mountError} role="alert">
            <span>{localizeAPIError(query.error, t)}</span>
            {!all && path && (
              <Button size="sm" variant="secondaryGray" onClick={() => navigate("")}>
                {t("driveBackToRoot")}
              </Button>
            )}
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
        <div className={styles.cloudCurrent} role="group" aria-label={t("driveSelectedPath")}>
          <Cloud size={16} aria-hidden="true" />
          <div>
            <span>{t("driveSelectedPath")}</span>
            <strong aria-live="polite">{all || candidate ? selectionLabel : t("driveNoFolderSelected")}</strong>
          </div>
        </div>
      </DialogBody>
      <DialogFooter className={styles.cloudFooter}>
        <Button size="sm" onClick={onClose} disabled={saving}>
          {t("cancel")}
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={saving}
          disabled={saving || !ready || (!all && !candidate)}
          onClick={() => void select(selectedPath)}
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
            if (isHiddenPath(directory)) setShowHidden(true);
            navigate(directory);
            void queries.invalidateQueries({ queryKey: personalDriveFilesKey(drive) });
          }}
        />
      )}
    </>
  );
}
