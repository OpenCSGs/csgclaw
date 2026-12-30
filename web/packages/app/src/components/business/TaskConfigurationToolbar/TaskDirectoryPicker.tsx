import { useEffect, useEffectEvent, useRef, useState } from "react";
import { BookMarked, Cloud, Folder, House, Pencil } from "lucide-react";
import { ScionRepositoryPicker } from "./ScionRepositoryPicker";
import { useScionRepositories } from "./useScionRepositories";
import {
  Button,
  Combobox,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogBody,
  DialogFooter,
  TextInput,
  Tooltip,
} from "@/components/ui";
import { getMissingDriveDirectories } from "@/api/driveWorkspace";
import { listServerDirectories } from "@/api/agents";
import { apiErrorCode } from "@/api/client";
import { localizeAPIError } from "@/shared/i18n";
import { ServerDirectoryPicker } from "@/components/business/ServerDirectoryPicker";
import {
  pickLocalDirectoryPath,
  nativeDirectoryPickerAvailable,
} from "@/components/business/ProfileControls/runtimeOptionDirectoryPicker";
import {
  readTaskDirectories,
  rememberTaskDirectory,
  readCloudTaskDirectories,
  relativeDriveFolder,
  forgetCloudTaskDirectories,
  rememberCloudTaskDirectory,
  type CloudTaskDirectory,
} from "@/shared/storage/taskDirectories";
import { useDriveVisibility } from "@/hooks/workspace/useDriveVisibility";
import { workspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { driveConnectionKey, isHiddenPath } from "@/models/drive";
import { matchesTaskDrive } from "@/models/taskConfiguration";
import type { TranslateFn } from "@/models/conversations";
import { TaskCloudDrivePicker, type TaskCloudDriveChoice } from "./TaskCloudDrivePicker";
import { TaskScionIcon, TaskScionPicker, type TaskScionChoice } from "./TaskScionPicker";
import styles from "./TaskConfigurationToolbar.module.css";

const localOptionValue = (path: string) => (path ? JSON.stringify([path]) : "");
const cloudOptionValue = (id: string, path: string) => JSON.stringify([id, path]);

function localizeManualDirectoryError(cause: unknown, t: TranslateFn): string {
  if (apiErrorCode(cause) === "server_directory_unavailable") {
    return t("errors.working_directory_unavailable");
  }
  return localizeAPIError(cause, t, t("errors.working_directory_check_failed"));
}

function AddDirectoryIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <path
        d="M13 7L11.8845 4.76892C11.5634 4.1268 11.4029 3.80573 11.1634 3.57116C10.9516 3.36373 10.6963 3.20597 10.4161 3.10931C10.0992 3 9.74021 3 9.02229 3H5.2C4.0799 3 3.51984 3 3.09202 3.21799C2.71569 3.40973 2.40973 3.71569 2.21799 4.09202C2 4.51984 2 5.0799 2 6.2V7M2 7H17.2C18.8802 7 19.7202 7 20.362 7.32698C20.9265 7.6146 21.3854 8.07354 21.673 8.63803C22 9.27976 22 10.1198 22 11.8V16.2C22 17.8802 22 18.7202 21.673 19.362C21.3854 19.9265 20.9265 20.3854 20.362 20.673C19.7202 21 18.8802 21 17.2 21H6.8C5.11984 21 4.27976 21 3.63803 20.673C3.07354 20.3854 2.6146 19.9265 2.32698 19.362C2 18.7202 2 17.8802 2 16.2V7ZM12 17V11M9 14H15"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function directoryName(path: string): string {
  return (
    path
      .replace(/[\\/]+$/, "")
      .split(/[\\/]/)
      .at(-1) || path
  );
}

export function TaskDirectoryPicker({
  value,
  savedDriveID,
  repository,
  onRepositoryChange,
  openScionRequest,
  showTeamRepository = false,
  defaultDirectory,
  defaultLabel,
  defaultHint,
  cloudDrive,
  scion,
  locked,
  disabled,
  onChoose,
  t,
}: {
  value: string;
  savedDriveID?: string;
  repository?: string;
  openScionRequest?: { trigger: HTMLButtonElement; revision: number };
  showTeamRepository?: boolean;
  onRepositoryChange?: (repo: string) => void;
  defaultDirectory: string;
  defaultLabel?: string;
  defaultHint?: string;
  cloudDrive?: TaskCloudDriveChoice;
  scion?: TaskScionChoice;
  locked: boolean;
  disabled: boolean;
  onChoose: (path: string) => Promise<void>;
  t: TranslateFn;
}) {
  const [browseRepos, setBrowseRepos] = useState<"team" | "directory" | "quick" | null>(null);
  const teamTrigger = useRef<HTMLButtonElement>(null);
  const previousRequest = useRef(openScionRequest);
  useEffect(() => {
    if (previousRequest.current !== openScionRequest) {
      previousRequest.current = openScionRequest;
      setBrowseRepos("quick");
    }
  }, [openScionRequest]);
  const drive = cloudDrive?.account?.authenticated ? cloudDrive.personal.data : undefined;
  const connection = drive && driveConnectionKey(drive);
  const { showHidden } = useDriveVisibility(workspaceAccess(cloudDrive?.account).accountKey);
  const storedHistory = drive ? readCloudTaskDirectories(drive, showHidden) : [];
  async function chooseCloud(choice: CloudTaskDirectory) {
    if (!cloudDrive?.account?.authenticated || connection !== choice.connection) return;
    await cloudDrive.onSelect(choice);
    rememberCloudTaskDirectory(choice);
    setOpen(false);
  }
  const trigger = useRef<HTMLButtonElement>(null);
  const openingDialog = useRef(false);
  const [paths, setPaths] = useState(readTaskDirectories);
  const [open, setOpen] = useState(false);
  const [picking, setPicking] = useState(false);
  const [error, setError] = useState("");
  const [scionOpen, setScionOpen] = useState(false);
  const [cloudOpen, setCloudOpen] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);
  const [serverOpen, setServerOpen] = useState(false);
  const useNativePicker = nativeDirectoryPickerAvailable();
  const [draft, setDraft] = useState("");
  const [applying, setApplying] = useState(false);
  const [recent, setRecent] = useState<{ connection: string; choices: CloudTaskDirectory[]; error?: unknown }>();
  const [attempt, setAttempt] = useState(0);
  const canChooseWorkspaceRepo = Boolean(onRepositoryChange && !locked);
  useScionRepositories({ subscribed: canChooseWorkspaceRepo, enabled: open && !disabled });
  const clearMissingSelection = useEffectEvent(async (removed: CloudTaskDirectory[]) => {
    if (!locked && removed.some((item) => item.id === cloudDrive?.id && item.directory === value)) {
      await onChoose("");
      setError(t("driveRecentMissingReset"));
    }
  });
  useEffect(() => {
    if (!open || !drive || !connection || locked) return;
    const history = readCloudTaskDirectories(drive, showHidden);
    if (!history.length) return;
    const controller = new AbortController();
    async function checkDirectories(id: string, connection: string) {
      try {
        const missing = await getMissingDriveDirectories(
          id,
          history.map((item) => item.path),
          controller.signal,
        );
        if (controller.signal.aborted) return;
        forgetCloudTaskDirectories(connection, missing);
        setRecent({ connection, choices: history.filter((item) => !missing.includes(item.path)) });
        await clearMissingSelection(history.filter((item) => missing.includes(item.path)));
      } catch (error) {
        if (!controller.signal.aborted) setRecent({ connection, choices: [], error });
      }
    }
    void checkDirectories(drive.drive_id, connection);
    return () => controller.abort();
  }, [open, drive, connection, locked, attempt, showHidden]);
  const checked = recent?.connection === connection ? recent : undefined;
  const cloudHistory = checked?.choices.filter((item) => showHidden || !isHiddenPath(item.path)) ?? [];
  const checking = storedHistory.length > 0 && !checked;
  const effective = value || defaultDirectory;
  const automaticLabel = defaultLabel ?? t("iaWorkdirDefault");
  const automaticHint = defaultHint ?? t("iaWorkdirDefaultHint");
  const selectedDriveID = savedDriveID || cloudDrive?.id;
  const selectedDrive = drive && selectedDriveID && matchesTaskDrive(drive, selectedDriveID) ? drive : undefined;
  const selectedPath = selectedDrive && relativeDriveFolder(selectedDrive.mount_point, value);
  function cloudFolderName(choice: CloudTaskDirectory) {
    return choice.path === "" ? t("driveMountAll") : directoryName(choice.directory);
  }
  const folderName = selectedDriveID
    ? selectedPath === ""
      ? t("driveMountAll")
      : directoryName(value)
    : effective
      ? directoryName(effective)
      : automaticLabel;
  const selectionLabel = selectedDriveID ? `${t("driveCloudDrive")} · ${folderName}` : folderName;
  const directoryDescription = selectedDriveID
    ? `${t("driveCloudDrive")} · ${selectedPath === "" ? folderName : selectedPath || value}`
    : effective || automaticHint;
  const label = repository ? (
    <>
      <BookMarked size={16} aria-hidden="true" />
      <span>Scion · {repository}</span>
    </>
  ) : (
    <>
      {selectedDriveID ? <Cloud size={16} aria-hidden="true" /> : <Folder size={16} aria-hidden="true" />}
      <span>{selectionLabel}</span>
    </>
  );
  async function choose(path: string) {
    setError("");
    try {
      await onChoose(path);
      if (path) setPaths(rememberTaskDirectory(path));
      setOpen(false);
      return true;
    } catch (cause) {
      setError(localizeAPIError(cause, t, t("errors.unknown_api_error")));
      if (!manualOpen && !serverOpen) setOpen(true);
      return false;
    }
  }
  function openServerDirectoryPicker() {
    openingDialog.current = true;
    setError("");
    setOpen(false);
    setServerOpen(true);
  }
  async function pickLocal() {
    if (!useNativePicker) {
      openServerDirectoryPicker();
      return;
    }
    setPicking(true);
    setError("");
    try {
      const path = await pickLocalDirectoryPath();
      if (path === undefined) openServerDirectoryPicker();
      else if (path) await choose(path);
    } catch (cause) {
      setError(localizeAPIError(cause, t, t("errors.unknown_api_error")));
      setOpen(true);
    } finally {
      setPicking(false);
    }
  }
  function openDirectoryDialog(kind: "cloud" | "manual") {
    openingDialog.current = true;
    setError("");
    setOpen(false);
    if (kind === "cloud") setCloudOpen(true);
    else {
      setDraft(cloudDrive?.id ? defaultDirectory : effective);
      setManualOpen(true);
    }
  }
  function restoreTriggerFocus(event: Event) {
    event.preventDefault();
    trigger.current?.focus();
  }
  if (locked) {
    const location = repository ? [repository, value].filter(Boolean).join(" · ") : directoryDescription;
    return (
      <Tooltip content={`${location} · ${t("iaWorkdirLocked")}`} contentProps={{ side: "top" }}>
        <span className={styles.lockedDirectory} aria-label={t("iaWorkdirTitle")} tabIndex={0}>
          {label}
        </span>
      </Tooltip>
    );
  }
  if (onRepositoryChange && (browseRepos || repository))
    return (
      <ScionRepositoryPicker
        key={openScionRequest?.revision}
        initiallyOpen={Boolean(browseRepos)}
        onEscape={() => {
          if (browseRepos === "quick") openScionRequest?.trigger.focus();
          else (browseRepos === "team" ? teamTrigger : trigger).current?.focus();
        }}
        onCancel={() => setBrowseRepos(null)}
        value={repository || ""}
        t={t}
        disabled={disabled}
        onBack={() => {
          if (repository) onRepositoryChange("");
          setBrowseRepos(null);
          setOpen(true);
        }}
        onChange={(repo) => {
          setBrowseRepos(null);
          onRepositoryChange(repo);
        }}
      />
    );
  const scionName = scion?.repository?.replace(/^https:\/\/scion\.opencsg\.com\//, "");
  const directories = [...new Set([cloudDrive?.id ? "" : value, defaultDirectory, ...paths].filter(Boolean))];
  return (
    <>
      {canChooseWorkspaceRepo && showTeamRepository && (
        <Button
          size="sm"
          variant="secondaryColor"
          ref={teamTrigger}
          aria-label={t("scionTeamEntry")}
          disabled={disabled}
          aria-haspopup="listbox"
          onClick={() => {
            setOpen(false);
            setBrowseRepos("team");
          }}
        >
          <TaskScionIcon />
          <span className={styles.teamEntryLabel}>{t("scionTeamEntry")}</span>
          <span className={styles.teamEntryShort}>{t("scionTeamEntryShort")}</span>
        </Button>
      )}
      <Combobox
        value={
          scionName
            ? "scion-current"
            : cloudDrive?.id
              ? cloudOptionValue(cloudDrive.id, value)
              : localOptionValue(value)
        }
        triggerRef={trigger}
        open={open}
        onOpenChange={(next) => {
          setOpen(next);
          setError("");
          if (next) {
            setPaths(readTaskDirectories());
            setRecent(undefined);
          }
        }}
        disabled={disabled || picking}
        size="sm"
        selectedLabel={
          <span className={styles.directoryLabel}>
            {scionName ? (
              <>
                <TaskScionIcon />
                <span>{scionName}</span>
              </>
            ) : (
              label
            )}
          </span>
        }
        triggerClassName={styles.directoryTrigger}
        triggerProps={{
          "aria-label": t("iaWorkdirTitle"),
          "aria-description": scion?.repository || directoryDescription,
        }}
        triggerTooltip={scion?.repository || directoryDescription}
        contentClassName={cloudDrive ? `${styles.directoryMenu} ${styles.cloudDirectoryMenu}` : styles.directoryMenu}
        contentProps={{
          side: "top",
          align: "start",
          onCloseAutoFocus: (event) => {
            if (openingDialog.current) event.preventDefault();
            openingDialog.current = false;
          },
        }}
        searchPlaceholder={t("iaWorkdirSearch")}
        emptyLabel={t("iaWorkdirEmpty")}
        tabIntoFooter={checked?.error != null}
        options={[
          {
            value: "",
            alwaysVisible: true,
            textValue: automaticLabel,
            label: (
              <span
                className={cloudDrive ? styles.directoryRow : styles.directoryLabel}
                title={defaultDirectory || automaticHint}
              >
                <House size={16} aria-hidden="true" />
                <span>
                  {automaticLabel}
                  {!cloudDrive && (
                    <small className={styles.pathTail}>
                      <bdi dir="auto">{defaultDirectory || automaticHint}</bdi>
                    </small>
                  )}
                </span>
              </span>
            ),
          },
          ...(scionName
            ? [
                {
                  value: "scion-current",
                  group: t("driveRecentDirectories"),
                  textValue: scionName,
                  label: (
                    <span className={styles.directoryRow} title={scion?.repository}>
                      <TaskScionIcon />
                      <span>{scionName}</span>
                    </span>
                  ),
                },
              ]
            : []),
          ...cloudHistory.map((choice) => ({
            value: cloudOptionValue(choice.id, choice.directory),
            group: t("driveRecentDirectories"),
            textValue: choice.directory,
            label: (
              <span className={styles.directoryRow} title={choice.path || cloudFolderName(choice)}>
                <Folder size={16} aria-hidden="true" />
                <span>
                  {cloudFolderName(choice)}
                  {choice.path.includes("/") && <small className={styles.recentCloudPath}>{choice.path}</small>}
                </span>
                <Cloud size={13} aria-label={t("driveCloudDrive")} />
              </span>
            ),
          })),
          ...directories.map((path) => ({
            value: localOptionValue(path),
            group: t(cloudDrive ? "driveRecentDirectories" : "iaWorkdirAdded"),
            textValue: path,
            label: (
              <span className={cloudDrive ? styles.directoryRow : styles.directoryLabel} title={path}>
                <Folder size={16} aria-hidden="true" />
                <span>
                  {directoryName(path)}
                  {!cloudDrive && (
                    <small className={styles.pathTail}>
                      <bdi dir="auto">{path}</bdi>
                    </small>
                  )}
                </span>
              </span>
            ),
          })),
          ...[
            ...(cloudDrive ? [{ value: "cloud", textValue: t("driveBrowseDirectories"), icon: Cloud }] : []),
            ...(scion || onRepositoryChange
              ? [{ value: "scion", textValue: t("iaWorkdirCsgScionEntry"), icon: TaskScionIcon }]
              : []),
            ...(cloudDrive
              ? [
                  {
                    value: "local",
                    textValue: t(useNativePicker ? "driveChooseLocalFolder" : "serverDirectoryChoose"),
                    icon: Folder,
                  },
                  { value: "manual", textValue: t("driveEnterPath"), icon: Pencil },
                ]
              : []),
          ].map(({ value, textValue, icon: Icon }) => ({
            value,
            textValue,
            alwaysVisible: true,
            label: (
              <span className={styles.directoryRow}>
                <Icon size={16} aria-hidden="true" />
                <span>{textValue}</span>
              </span>
            ),
          })),
        ]}
        onValueChange={(option) => {
          if (option === "scion" || option === "scion-current") {
            setOpen(false);
            if (canChooseWorkspaceRepo) {
              setBrowseRepos("directory");
            } else {
              openingDialog.current = true;
              setScionOpen(true);
            }
            return;
          }
          if (option === "cloud" || option === "manual") return openDirectoryDialog(option);
          if (option === "local") return void pickLocal();
          const recent = cloudHistory.find((item) => cloudOptionValue(item.id, item.directory) === option);
          if (recent) {
            void chooseCloud(recent).catch((cause) => {
              setError(localizeAPIError(cause, t, t("errors.unknown_api_error")));
              setOpen(true);
            });
          } else {
            void choose(directories.find((path) => localOptionValue(path) === option) ?? "");
          }
        }}
        footer={
          (checking || checked?.error != null || error || !cloudDrive) && (
            <div className={styles.menuFooter}>
              {checking && <p role="status">{t("driveLoading")}</p>}
              {checked?.error != null && (
                <p role="alert" className={styles.error}>
                  {localizeAPIError(checked.error, t)}{" "}
                  <Button
                    size="sm"
                    onClick={() => {
                      setRecent(undefined);
                      setAttempt((current) => current + 1);
                    }}
                  >
                    {t("driveRetry")}
                  </Button>
                </p>
              )}
              {error && (
                <p role="alert" className={styles.error}>
                  {error}
                </p>
              )}
              {!cloudDrive && (
                <div className="flex items-center justify-between gap-2">
                  <Button
                    variant="tertiaryColor"
                    size="sm"
                    disabled={disabled || picking}
                    onClick={() => void pickLocal()}
                  >
                    <AddDirectoryIcon />
                    {t(picking ? "iaWorkdirAdding" : useNativePicker ? "iaWorkdirAdd" : "serverDirectoryChoose")}
                  </Button>
                  <Button
                    variant="tertiaryColor"
                    size="sm"
                    disabled={disabled || picking}
                    onClick={() => openDirectoryDialog("manual")}
                  >
                    <Pencil size={16} />
                    {t("iaWorkdirManual")}
                  </Button>
                </div>
              )}
            </div>
          )
        }
      />
      {scion && !canChooseWorkspaceRepo && (open || scionOpen) && (
        <TaskScionPicker
          key={scion.agentID}
          {...scion}
          open={scionOpen}
          disabled={disabled}
          t={t}
          onClose={() => setScionOpen(false)}
          onCloseAutoFocus={restoreTriggerFocus}
        />
      )}
      {cloudDrive && cloudOpen && (
        <TaskCloudDrivePicker
          {...cloudDrive}
          value={value}
          onSelect={chooseCloud}
          t={t}
          onClose={() => setCloudOpen(false)}
          onCloseAutoFocus={restoreTriggerFocus}
        />
      )}
      {serverOpen && (
        <ServerDirectoryPicker
          initialPath={cloudDrive?.id ? defaultDirectory : effective}
          error={error}
          onChoose={choose}
          onClose={() => setServerOpen(false)}
          onCloseAutoFocus={restoreTriggerFocus}
          t={t}
        />
      )}
      <DialogRoot
        open={manualOpen}
        onOpenChange={(next) => {
          if (!applying) {
            setManualOpen(next);
            setError("");
          }
        }}
      >
        <DialogContent onCloseAutoFocus={restoreTriggerFocus}>
          <form
            onSubmit={async (event) => {
              event.preventDefault();
              if (!draft.trim() || applying || disabled) return;
              setApplying(true);
              setError("");
              try {
                const path = draft.trim();
                // Probe so missing/unreadable manual paths are rejected in the dialog;
                // room creation and PATCH still revalidate the saved directory server-side.
                try {
                  await listServerDirectories(path);
                } catch (cause) {
                  setError(localizeManualDirectoryError(cause, t));
                  return;
                }
                if (await choose(path)) setManualOpen(false);
              } finally {
                setApplying(false);
              }
            }}
          >
            <DialogHeader>
              <DialogTitle>{t("taskConfigurationDirectoryPath")}</DialogTitle>
            </DialogHeader>
            <DialogBody>
              <TextInput
                aria-label={t("taskConfigurationDirectoryPath")}
                placeholder="/path/to/workspace"
                value={draft}
                disabled={applying}
                onChange={(event) => {
                  setDraft(event.target.value);
                  setError("");
                }}
              />
              {error ? (
                <p role="alert" className={styles.error}>
                  {error}
                </p>
              ) : null}
            </DialogBody>
            <DialogFooter>
              <Button type="submit" disabled={disabled || applying || !draft.trim()}>
                {t("taskConfigurationApply")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </DialogRoot>
    </>
  );
}
