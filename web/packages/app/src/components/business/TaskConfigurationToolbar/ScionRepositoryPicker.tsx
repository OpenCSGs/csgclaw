import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, BookMarked, RefreshCw, X } from "lucide-react";
import { fetchAppDefinitions, fetchAppResources } from "@/api/apps";
import { apiErrorCode } from "@/api/client";
import { CLIDialog } from "@/components/business/Apps";
import { Button, Combobox, IconButton, TextInput } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionRepositoryChoices } from "@/models/scion";
import { formatTaskUpdatedRelative } from "@/models/tasks";
import { readRecentScionRepositories, rememberScionRepository } from "@/shared/storage/taskDirectories";
import { useScionRepositories } from "./useScionRepositories";
import styles from "./TaskConfigurationToolbar.module.css";

const noConnectorChanges = async () => {};

export function ScionRepositoryPicker({
  onEscape,
  value,
  initiallyOpen,
  onChange,
  onBack,
  onCancel,
  compact = false,
  disabled,
  t,
}: {
  onEscape?: () => void;
  value: string;
  initiallyOpen?: boolean;
  onCancel?: () => void;
  compact?: boolean;
  onBack: () => void;
  onChange: (value: string) => void;
  disabled: boolean;
  t: TranslateFn;
}) {
  const restoreEntryFocus = useRef(false);
  const [open, setOpen] = useState(initiallyOpen ?? (!compact && !value));
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);
  const [prefix, setPrefix] = useState("");
  const [filter, setFilter] = useState("");
  const repos = useScionRepositories({ enabled: open, filter });
  const needsConnection = apiErrorCode(repos.error) === "scion_account_required";
  const connector = useQuery({
    queryKey: ["scion-workspace-connector"],
    queryFn: async ({ signal }) => {
      const [definitions, resources] = await Promise.all([fetchAppDefinitions(signal), fetchAppResources(signal)]);
      return {
        definition: definitions.find((item) => item.app_id === "scion" && item.kind === "cli"),
        resource: resources.find((item) => item.app_id === "scion" && item.kind === "cli") ?? null,
      };
    },
    enabled: open && needsConnection,
    refetchOnWindowFocus: false,
    retry: false,
    gcTime: 0,
  });
  if (open && needsConnection && !connector.isFetching && connector.data?.definition) {
    return (
      <CLIDialog
        definition={connector.data.definition}
        existing={connector.data.resource}
        t={t}
        onClose={() => {
          setOpen(false);
          if (!value && !compact) onBack();
        }}
        onChanged={noConnectorChanges}
        onScionConnected={repos.refetch}
      />
    );
  }
  const label = value ? "Scion · " + value : t("scionChoose");
  const available = repos.isError ? [] : (repos.data?.repos ?? []);
  const recent = readRecentScionRepositories(repos.data?.owner);
  const choices = scionRepositoryChoices(available, repos.data?.last_activity_ms, recent, query, showAll);
  const canExpand = !query.trim() && (showAll || choices.length < available.length);
  function changeOpen(next: boolean) {
    setOpen(next);
    setQuery("");
    setShowAll(false);
    if (!next) onCancel?.();
  }

  return (
    <div className={compact ? styles.compactRepository : styles.root}>
      <Combobox
        open={open}
        onOpenChange={changeOpen}
        onSearchChange={setQuery}
        disabled={disabled}
        size="sm"
        value={value}
        selectedLabel={
          <span className={styles.directoryLabel}>
            <img src="icons/csgscion.svg" width={16} height={16} alt="" />
            <span>{compact ? value.split("/").at(-1) || t("scionRepo") : label}</span>
          </span>
        }
        triggerClassName={styles.directoryTrigger}
        triggerProps={{ "aria-label": t("scionRepo") }}
        triggerTooltip={label}
        contentProps={{
          side: compact ? "bottom" : "top",
          align: compact ? "end" : "start",
          onEscapeKeyDown: () => {
            restoreEntryFocus.current = !value && !compact;
          },
          onCloseAutoFocus: (event) => {
            if (!restoreEntryFocus.current || !onEscape) return;
            restoreEntryFocus.current = false;
            event.preventDefault();
            onEscape();
          },
        }}
        contentClassName={styles.directoryMenu}
        searchPlaceholder={t("scionSearch")}
        loading={repos.isFetching || (needsConnection && connector.isFetching)}
        loadingLabel={t("scionWorking")}
        emptyLabel={
          repos.isError ? (
            <span role="alert">{t(needsConnection ? "scionConnectorLoadFailed" : "scionRepositoryLoadFailed")}</span>
          ) : (
            t("scionNoRepos")
          )
        }
        options={choices.map(({ repo, name, namespace, group, activity }) => ({
          value: repo,
          textValue: repo,
          group: group && t(group),
          tooltip: repo,
          label: (
            <span className={styles.repositoryOption}>
              <span className="sr-only">{repo}</span>
              <BookMarked size={16} aria-hidden="true" />
              <span aria-hidden="true">
                <span>{name}</span>
                <small>{namespace}</small>
              </span>
              {group === "scionRecentlyActive" && activity > 0 && (
                <small aria-hidden="true">
                  {formatTaskUpdatedRelative(new Date(activity).toISOString(), document.documentElement.lang)}
                </small>
              )}
            </span>
          ),
        }))}
        onValueChange={(repo) => {
          rememberScionRepository(repos.data?.owner, repo);
          onChange(repo);
        }}
        footer={
          <div className={styles.menuFooter}>
            {(repos.data?.truncated || filter) && (
              <div className="flex items-center gap-2">
                <TextInput
                  placeholder={t("scionPrefix")}
                  aria-label={t("scionPrefix")}
                  value={prefix}
                  onChange={(e) => setPrefix(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      e.stopPropagation();
                      setFilter(prefix.trim());
                    }
                  }}
                />
                <Button variant="secondaryGray" size="sm" onClick={() => setFilter(prefix.trim())}>
                  {t("scionFilter")}
                </Button>
              </div>
            )}
            <div className="flex items-center justify-between gap-2">
              <Button
                size="sm"
                variant="tertiaryGray"
                onClick={() => {
                  changeOpen(false);
                  if (!compact || value) onBack();
                }}
              >
                {compact && value ? <X size={14} /> : <ArrowLeft size={14} />}
                {t(compact ? (value ? "scionRemoveRepository" : "cancel") : "scionLocal")}
              </Button>
              {canExpand && (
                <Button size="sm" variant="tertiaryColor" onClick={() => setShowAll(!showAll)}>
                  {t(showAll ? "scionRecentRepositories" : "scionAllRepositories")}
                </Button>
              )}
              <IconButton
                variant="tertiaryGray"
                size="sm"
                label={t("scionRefresh")}
                icon={<RefreshCw size={14} />}
                disabled={repos.isFetching || (needsConnection && connector.isFetching)}
                onClick={() => void (needsConnection ? connector.refetch() : repos.refetch())}
              />
            </div>
          </div>
        }
        tabIntoFooter
      />
    </div>
  );
}
