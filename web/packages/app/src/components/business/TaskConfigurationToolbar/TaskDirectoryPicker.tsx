import { useRef, useState } from "react";
import { Cloud, Folder, House, Pencil } from "lucide-react";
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
import { pickLocalDirectoryPath } from "@/components/business/ProfileControls/runtimeOptionDirectoryPicker";
import {
  readTaskDirectories,
  rememberTaskDirectory,
  readCloudTaskDirectories,
  rememberCloudTaskDirectory,
  type CloudTaskDirectory,
} from "@/shared/storage/taskDirectories";
import type { TranslateFn } from "@/models/conversations";
import { TaskCloudDrivePicker, type TaskCloudDriveChoice } from "./TaskCloudDrivePicker";
import styles from "./TaskConfigurationToolbar.module.css";

const localOptionValue = (path: string) => (path ? JSON.stringify([path]) : "");
const cloudOptionValue = (id: string, path: string) => JSON.stringify([id, path]);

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
  defaultDirectory,
  defaultLabel,
  defaultHint,
  cloudDrive,
  locked,
  disabled,
  onChoose,
  t,
}: {
  value: string;
  defaultDirectory: string;
  defaultLabel?: string;
  defaultHint?: string;
  cloudDrive?: TaskCloudDriveChoice;
  locked: boolean;
  disabled: boolean;
  onChoose: (path: string) => Promise<void>;
  t: TranslateFn;
}) {
  const account = cloudDrive?.account;
  const historyKey = account?.authenticated
    ? "csgclaw.taskEntry.cloudDirectories." + JSON.stringify([account.base_url, account.user_uuid, account.user_id])
    : "";
  const cloudHistory = historyKey
    ? readCloudTaskDirectories(historyKey).filter((choice) => choice.id === cloudDrive?.personal.data?.id)
    : [];
  async function chooseCloud(choice: CloudTaskDirectory) {
    if (!cloudDrive || !historyKey) return;
    await cloudDrive.onSelect(choice);
    rememberCloudTaskDirectory(historyKey, choice);
    setOpen(false);
  }
  const trigger = useRef<HTMLButtonElement>(null);
  const openingDialog = useRef(false);
  const [paths, setPaths] = useState(readTaskDirectories);
  const [open, setOpen] = useState(false);
  const [picking, setPicking] = useState(false);
  const [error, setError] = useState("");
  const [cloudOpen, setCloudOpen] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);
  const [draft, setDraft] = useState("");
  const [applying, setApplying] = useState(false);
  const effective = value || defaultDirectory;
  const automaticLabel = defaultLabel ?? t("iaWorkdirDefault");
  const automaticHint = defaultHint ?? t("iaWorkdirDefaultHint");
  const selectedCloud = cloudHistory.find((item) => item.id === cloudDrive?.id && item.directory === value);
  function cloudFolderName(choice: CloudTaskDirectory) {
    return choice.path === "" && cloudDrive?.personal.data
      ? cloudDrive.personal.data.user_id
      : directoryName(choice.directory);
  }
  const folderName = cloudDrive?.id
    ? cloudDrive.personal.data?.mount_point === value
      ? cloudDrive.personal.data.user_id
      : selectedCloud
        ? cloudFolderName(selectedCloud)
        : directoryName(value)
    : effective
      ? directoryName(effective)
      : automaticLabel;
  const selectionLabel = cloudDrive?.id ? `${t("driveCloudDrive")} · ${folderName}` : folderName;
  const directoryDescription = cloudDrive?.id
    ? `${t("driveCloudDrive")} · ${selectedCloud?.path || folderName}`
    : effective || automaticHint;
  const label = (
    <>
      {cloudDrive?.id ? <Cloud size={16} aria-hidden="true" /> : <Folder size={16} aria-hidden="true" />}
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
      setError(cause instanceof Error ? cause.message : t("sendFailed"));
      if (!manualOpen) setOpen(true);
      return false;
    }
  }
  async function pickLocal() {
    setPicking(true);
    setError("");
    try {
      const path = await pickLocalDirectoryPath();
      if (path) await choose(path);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t("sendFailed"));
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
      setDraft(effective);
      setManualOpen(true);
    }
  }
  function restoreTriggerFocus(event: Event) {
    event.preventDefault();
    trigger.current?.focus();
  }
  if (locked)
    return (
      <Tooltip content={`${effective || automaticLabel} · ${t("iaWorkdirLocked")}`} contentProps={{ side: "top" }}>
        <span className={styles.lockedDirectory} aria-label={t("iaWorkdirTitle")} tabIndex={0}>
          {label}
        </span>
      </Tooltip>
    );
  const directories = [...new Set([cloudDrive?.id ? "" : value, defaultDirectory, ...paths].filter(Boolean))];
  return (
    <>
      <Combobox
        value={cloudDrive?.id ? cloudOptionValue(cloudDrive.id, value) : localOptionValue(value)}
        triggerRef={trigger}
        open={open}
        onOpenChange={(next) => {
          setOpen(next);
          setError("");
          if (next) setPaths(readTaskDirectories());
        }}
        disabled={disabled || picking}
        size="sm"
        selectedLabel={<span className={styles.directoryLabel}>{label}</span>}
        triggerClassName={styles.directoryTrigger}
        triggerProps={{ "aria-label": t("iaWorkdirTitle"), "aria-description": directoryDescription }}
        triggerTooltip={directoryDescription}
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
          ...cloudHistory.map((choice) => ({
            value: cloudOptionValue(choice.id, choice.directory),
            group: t("driveRecentDirectories"),
            textValue: choice.directory,
            label: (
              <span className={styles.directoryRow} title={choice.path || cloudFolderName(choice)}>
                <Folder size={16} aria-hidden="true" />
                <span>{cloudFolderName(choice)}</span>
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
          ...(cloudDrive
            ? [
                { value: "cloud", textValue: t("driveBrowseDirectories"), icon: Cloud },
                { value: "local", textValue: t("driveChooseLocalFolder"), icon: Folder },
                { value: "manual", textValue: t("driveEnterPath"), icon: Pencil },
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
              }))
            : []),
        ]}
        onValueChange={(option) => {
          if (option === "cloud" || option === "manual") return openDirectoryDialog(option);
          if (option === "local") return void pickLocal();
          const recent = cloudHistory.find((item) => cloudOptionValue(item.id, item.directory) === option);
          if (recent) {
            void chooseCloud(recent).catch((cause) => {
              setError(cause instanceof Error ? cause.message : t("sendFailed"));
              setOpen(true);
            });
          } else {
            void choose(directories.find((path) => localOptionValue(path) === option) ?? "");
          }
        }}
        footer={
          (error || !cloudDrive) && (
            <div className={styles.menuFooter}>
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
                    {t(picking ? "iaWorkdirAdding" : "iaWorkdirAdd")}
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
              try {
                if (await choose(draft.trim())) setManualOpen(false);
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
                onChange={(event) => setDraft(event.target.value)}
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
