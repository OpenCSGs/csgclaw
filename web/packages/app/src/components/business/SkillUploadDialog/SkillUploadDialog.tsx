import { RecommendationBadge } from "@/components/business/RecommendationBadge";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import type { ChangeEvent, DragEvent, UIEvent } from "react";
import { AlertCircle, CloudDownload, FileCode2, RefreshCw, UploadCloud } from "lucide-react";
import {
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DismissibleAlert,
  TextInput,
  Tooltip,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { hasSkillName, remoteSkillInstallName, skillSourceBadgeName, SKILL_SOURCE_BUILTIN } from "@/models/skillhub";
import { classNames } from "@/shared/lib/classNames";
import styles from "./SkillUploadDialog.module.css";
import type { SkillSummary } from "@/models/skillhub";

type RemoteSkillInstallOptions = {
  replace?: boolean;
};

export type SkillUploadDialogProps = {
  zipOnly?: boolean;
  busy: boolean;
  error: string;
  installedSkills: readonly SkillSummary[];
  onInstallRemoteSkill?: (skill: SkillSummary, options?: RemoteSkillInstallOptions) => Promise<unknown>;
  onLoadMoreRemoteSkills?: () => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  onRefreshRemoteSkills?: () => Promise<unknown>;
  onRemoteSkillsSearchChange?: (value: string) => void;
  onRemoteVisibleChange?: (visible: boolean) => void;
  onSubmit: (file: File) => Promise<unknown>;
  open: boolean;
  remoteInstallBusy: string;
  remoteInstallError: string;
  remoteSkills: readonly SkillSummary[];
  remoteSkillsError: string;
  remoteSkillsHasMore: boolean;
  remoteSkillsLoading: boolean;
  remoteSkillsLoadingMore: boolean;
  remoteSkillsSearch: string;
  t: TranslateFn;
};

type SkillUploadMode = "zip" | "remote";

export function SkillUploadDialog({
  open,
  zipOnly = false,
  onOpenChange,
  onInstallRemoteSkill,
  onLoadMoreRemoteSkills,
  onRefreshRemoteSkills,
  onRemoteSkillsSearchChange,
  onRemoteVisibleChange,
  onSubmit,
  busy,
  error,
  installedSkills,
  remoteInstallBusy,
  remoteInstallError,
  remoteSkillsHasMore,
  remoteSkills,
  remoteSkillsError,
  remoteSkillsLoading,
  remoteSkillsLoadingMore,
  remoteSkillsSearch,
  t,
}: SkillUploadDialogProps) {
  const builtinSkills = installedSkills.filter((skill) => skillSourceBadgeName(skill) === SKILL_SOURCE_BUILTIN);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [localError, setLocalError] = useState("");
  const [dragOver, setDragOver] = useState(false);
  const tabsId = useId();
  const [selectedMode, setMode] = useState<SkillUploadMode>("zip");
  const mode = zipOnly ? "zip" : selectedMode;

  useEffect(() => {
    if (!open) {
      setSelectedFile(null);
      setLocalError("");
      setDragOver(false);
      setMode("zip");
    }
  }, [open]);

  useEffect(() => {
    onRemoteVisibleChange?.(open && mode === "remote");
  }, [mode, onRemoteVisibleChange, open]);

  const setFile = useCallback(
    (file: File | null | undefined) => {
      if (!file) {
        return;
      }
      if (
        !String(file.name || "")
          .toLowerCase()
          .endsWith(".zip")
      ) {
        setSelectedFile(null);
        setLocalError(t("resourcesSkillUploadDropHint"));
        return;
      }
      setSelectedFile(file);
      setLocalError("");
    },
    [t],
  );

  const handleFileChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      setFile(event.target.files?.[0] ?? null);
      event.target.value = "";
    },
    [setFile],
  );

  const handleDrop = useCallback(
    (event: DragEvent<HTMLButtonElement>) => {
      event.preventDefault();
      setDragOver(false);
      setFile(event.dataTransfer.files?.[0] ?? null);
    },
    [setFile],
  );

  const handleSubmit = useCallback(async () => {
    if (!selectedFile) {
      setLocalError(t("resourcesSkillUploadDropHint"));
      return;
    }
    const result = await onSubmit(selectedFile);
    if (result) {
      onOpenChange(false);
    }
  }, [onOpenChange, onSubmit, selectedFile, t]);

  const handleRemoteInstall = useCallback(
    async (skill: SkillSummary, options: RemoteSkillInstallOptions = {}) => {
      if (!onInstallRemoteSkill) {
        return;
      }
      const result = await onInstallRemoteSkill(skill, options);
      if (result) {
        onOpenChange(false);
      }
    },
    [onInstallRemoteSkill, onOpenChange],
  );

  const handleRemoteListScroll = useCallback(
    (event: UIEvent<HTMLDivElement>) => {
      if (!onLoadMoreRemoteSkills || remoteSkillsLoadingMore || !remoteSkillsHasMore) {
        return;
      }
      const target = event.currentTarget;
      const remaining = target.scrollHeight - target.scrollTop - target.clientHeight;
      if (remaining <= 80) {
        void onLoadMoreRemoteSkills();
      }
    },
    [onLoadMoreRemoteSkills, remoteSkillsHasMore, remoteSkillsLoadingMore],
  );

  return (
    <DialogRoot open={open} onOpenChange={onOpenChange}>
      <DialogContent scrollBody className={styles.dialog} overlayClassName={styles.backdrop}>
        <DialogHeader>
          <div>
            <DialogTitle>{t("resourcesSkillUpload")}</DialogTitle>
            <DialogDescription>
              {t(zipOnly ? "resourcesSkillUploadZipSubtitle" : "resourcesSkillUploadSubtitle")}
            </DialogDescription>
          </div>
          <DialogCloseButton label={t("close")} size="md" variant="tertiaryGray" />
        </DialogHeader>
        <DialogBody className={styles.body}>
          {!zipOnly ? (
            <div className={styles.mode} role="tablist" aria-label={t("resourcesSkillUpload")}>
              <button
                type="button"
                className={styles.modeTab}
                aria-selected={mode === "zip"}
                id={`${tabsId}-zip`}
                aria-controls={`${tabsId}-panel`}
                role="tab"
                onClick={() => setMode("zip")}
              >
                <UploadCloud size={15} strokeWidth={2} aria-hidden="true" />
                {t("resourcesSkillUploadZipTab")}
              </button>
              <button
                type="button"
                className={styles.modeTab}
                aria-selected={mode === "remote"}
                id={`${tabsId}-remote`}
                aria-controls={`${tabsId}-panel`}
                role="tab"
                onClick={() => {
                  if (mode === "remote") {
                    onRemoteVisibleChange?.(true);
                    return;
                  }
                  setMode("remote");
                }}
              >
                <CloudDownload size={15} strokeWidth={2} aria-hidden="true" />
                {t("resourcesSkillRemoteInstallTab")}
              </button>
            </div>
          ) : null}
          <input
            ref={inputRef}
            className={styles.fileInput}
            type="file"
            accept=".zip,application/zip"
            onChange={handleFileChange}
          />
          <div
            className={styles.body}
            role={zipOnly ? "group" : "tabpanel"}
            id={`${tabsId}-panel`}
            aria-labelledby={zipOnly ? undefined : `${tabsId}-${mode}`}
            aria-label={zipOnly ? t("resourcesSkillUploadZipTab") : undefined}
            tabIndex={0}
          >
            {mode === "zip" ? (
              <>
                <button
                  type="button"
                  className={classNames(
                    styles.dropzone,
                    dragOver && styles.dragOver,
                    (localError || error) && styles.dropzoneError,
                  )}
                  onClick={() => inputRef.current?.click()}
                  onDragEnter={(event) => {
                    event.preventDefault();
                    setDragOver(true);
                  }}
                  onDragLeave={(event) => {
                    event.preventDefault();
                    setDragOver(false);
                  }}
                  onDragOver={(event) => {
                    event.preventDefault();
                    setDragOver(true);
                  }}
                  onDrop={handleDrop}
                >
                  <span className={styles.uploadIcon} aria-hidden="true">
                    <UploadCloud size={20} strokeWidth={1.8} />
                  </span>
                  <span className={styles.uploadCopy}>
                    <strong>{t("resourcesSkillUploadDropTitle")}</strong>
                    <small>{selectedFile ? selectedFile.name : t("resourcesSkillUploadDropHint")}</small>
                  </span>
                </button>
                {localError || error ? (
                  <DismissibleAlert
                    className={styles.errorNotice}
                    messageKey={localError || error}
                    closeLabel={t("close")}
                  >
                    <AlertCircle size={16} aria-hidden="true" />
                    <span role="alert">{localError || error}</span>
                  </DismissibleAlert>
                ) : null}
              </>
            ) : (
              <div className={styles.remotePanel} role="tabpanel">
                <label className={styles.remoteSearch}>
                  <TextInput
                    type="search"
                    aria-label={t("resourcesSkillRemoteSearchPlaceholder")}
                    value={remoteSkillsSearch}
                    placeholder={t("resourcesSkillRemoteSearchPlaceholder")}
                    onChange={(event) => onRemoteSkillsSearchChange?.(event.currentTarget.value)}
                  />
                </label>
                {remoteSkillsError ? (
                  <div className={styles.remoteState}>
                    <span>{remoteSkillsError}</span>
                    {onRefreshRemoteSkills ? (
                      <Button size="sm" variant="secondaryGray" onClick={() => void onRefreshRemoteSkills()}>
                        <RefreshCw size={14} strokeWidth={2} aria-hidden="true" />
                        {t("resourcesSkillRemoteRefresh")}
                      </Button>
                    ) : null}
                  </div>
                ) : remoteSkillsLoading && !remoteSkills.length ? (
                  <div className={styles.remoteState}>{t("resourcesSkillRemoteSkillsLoading")}</div>
                ) : remoteSkills.length ? (
                  <>
                    <div className={styles.remoteList} onScroll={handleRemoteListScroll}>
                      {remoteSkills.map((item) => {
                        const installKey = item.remotePath || item.name;
                        const installName = remoteSkillInstallName(item);
                        const installed = hasSkillName(installedSkills, installName);
                        const builtin = hasSkillName(builtinSkills, installName);
                        const description = item.description || item.remotePath || item.name;
                        const rowContent = (
                          <>
                            <span className={styles.remoteIcon} aria-hidden="true">
                              <FileCode2 size={16} strokeWidth={2} />
                            </span>
                            <span className={styles.remoteMain}>
                              <span className={classNames(styles.remoteTitle, "truncate")}>
                                {item.name}
                                {item.recommended ? <RecommendationBadge label={t("resourceRecommended")} /> : null}
                              </span>
                              <span className={classNames(styles.remoteMeta, "truncate")}>{description}</span>
                            </span>
                          </>
                        );
                        return (
                          <Tooltip key={installKey} content={description}>
                            <div className={styles.remoteRow}>
                              {item.remoteURL ? (
                                <a
                                  className={styles.remoteLink}
                                  href={item.remoteURL}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                >
                                  {rowContent}
                                </a>
                              ) : (
                                <span className={styles.remoteLink}>{rowContent}</span>
                              )}
                              {!builtin ? (
                                <Button
                                  size="sm"
                                  variant="primary"
                                  loading={remoteInstallBusy === installKey}
                                  disabled={!onInstallRemoteSkill || Boolean(remoteInstallBusy)}
                                  onClick={() => void handleRemoteInstall(item, { replace: installed })}
                                >
                                  {remoteInstallBusy === installKey
                                    ? t("resourcesSkillRemoteInstalling")
                                    : installed
                                      ? t("resourcesSkillRemoteReplaceAction")
                                      : t("resourcesSkillRemoteInstallAction")}
                                </Button>
                              ) : null}
                            </div>
                          </Tooltip>
                        );
                      })}
                      {remoteSkillsLoadingMore ? (
                        <div className={styles.remoteListState}>{t("resourcesSkillRemoteSkillsLoading")}</div>
                      ) : null}
                    </div>
                    {remoteInstallError ? (
                      <DismissibleAlert
                        className={styles.errorNotice}
                        messageKey={remoteInstallError}
                        closeLabel={t("close")}
                      >
                        <AlertCircle size={16} aria-hidden="true" />
                        <span>{remoteInstallError}</span>
                      </DismissibleAlert>
                    ) : null}
                  </>
                ) : (
                  <div className={styles.remoteState}>{t("resourcesSkillRemoteSkillsEmpty")}</div>
                )}
              </div>
            )}
          </div>
          <div className={styles.actions}>
            <Button variant="secondaryGray" size="md" onClick={() => onOpenChange(false)} disabled={busy}>
              {t("close")}
            </Button>
            {mode === "zip" ? (
              <Button
                variant="primary"
                size="md"
                onClick={() => void handleSubmit()}
                loading={busy}
                loadingLabel={t("resourcesSkillUploadSubmitting")}
                disabled={busy || !selectedFile}
              >
                {t("resourcesSkillUploadSubmit")}
              </Button>
            ) : null}
          </div>
        </DialogBody>
      </DialogContent>
    </DialogRoot>
  );
}
