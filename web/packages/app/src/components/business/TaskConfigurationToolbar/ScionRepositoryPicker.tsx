import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, BookMarked, Plus, RefreshCw } from "lucide-react";
import { fetchAppDefinitions, fetchAppResources } from "@/api/apps";
import { apiErrorCode } from "@/api/client";
import { CLIDialog } from "@/components/business/Apps";
import { Button, Combobox, LinkButton, TextInput } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionOrigin, scionRepositoryChoices } from "@/models/scion";
import { formatTaskUpdatedRelative } from "@/models/tasks";
import { readRecentScionRepositories, rememberScionRepository } from "@/shared/storage/taskDirectories";
import { useScionRepositories } from "./useScionRepositories";
import styles from "./TaskConfigurationToolbar.module.css";

const noConnectorChanges = async () => {};

export function ScionRepositoryPicker({
  onEscape,
  openRequest,
  value,
  onChange,
  onBack,
  onCancel,
  agentID,
  disabled,
  t,
}: {
  onEscape?: () => void;
  openRequest?: { trigger: HTMLButtonElement; revision: number };
  value: string;
  onCancel?: () => void;
  agentID?: string;
  onBack?: () => void;
  onChange: (value: string) => void;
  disabled: boolean;
  t: TranslateFn;
}) {
  const restoreEntryFocus = useRef(false);
  const [open, setOpen] = useState(Boolean(onBack));
  const previousRequest = useRef(openRequest);
  const entryTrigger = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    if (openRequest && previousRequest.current !== openRequest) {
      previousRequest.current = openRequest;
      entryTrigger.current = openRequest.trigger;
      setOpen(true);
    }
  }, [openRequest]);
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);
  const [prefix, setPrefix] = useState("");
  const [filter, setFilter] = useState("");
  const repos = useScionRepositories({ enabled: open, filter, agentID });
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
          if (!value) onBack?.();
        }}
        onChanged={noConnectorChanges}
        onScionConnected={repos.refetch}
      />
    );
  }
  const label = value ? "Scion · " + value : t("scionChoose");
  const available = repos.isError ? [] : (repos.data?.repos ?? []);
  const recent = readRecentScionRepositories(repos.data?.owner);
  const mode = !onBack ? "recentFirst" : showAll ? "all" : "recent";
  const choices = scionRepositoryChoices(available, repos.data?.last_activity_ms, recent, query, mode);
  const selected = value.split("/").at(-1);
  const canExpand = onBack && !query.trim() && (showAll || choices.length < available.length);
  function changeOpen(next: boolean) {
    if (next) entryTrigger.current = null;
    setOpen(next);
    setQuery("");
    setShowAll(false);
    if (!next) onCancel?.();
  }

  return (
    <div className={styles.root}>
      <Combobox
        open={open}
        onOpenChange={changeOpen}
        onSearchChange={setQuery}
        disabled={disabled}
        size="sm"
        value={value}
        selectedLabel={
          <span className={styles.directoryLabel}>
            <BookMarked size={16} aria-hidden="true" />
            {value && !onBack ? (
              <span className={styles.repositoryTriggerText}>
                <span>Scion · </span>
                <span>{selected}</span>
              </span>
            ) : (
              <span>{label}</span>
            )}
          </span>
        }
        triggerClassName={styles.directoryTrigger}
        triggerProps={{ "aria-label": t("scionRepo"), "aria-description": label }}
        triggerTooltip={label}
        contentProps={{
          side: "top",
          align: "start",
          onEscapeKeyDown: () => {
            restoreEntryFocus.current = true;
          },
          onCloseAutoFocus: (event) => {
            if (!restoreEntryFocus.current) return;
            restoreEntryFocus.current = false;
            if (!onEscape && !entryTrigger.current) return;
            event.preventDefault();
            if (onEscape) onEscape();
            else entryTrigger.current?.focus();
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
              <BookMarked size={16} aria-hidden="true" />
              <span>
                {namespace && <span className={styles.repositoryNamespace}>{namespace}/</span>}
                <span>{name}</span>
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
            <div className="flex items-center justify-end gap-1">
              {onBack && (
                <Button
                  className="mr-auto"
                  size="sm"
                  variant="tertiaryGray"
                  onClick={() => {
                    changeOpen(false);
                    onBack();
                  }}
                >
                  <ArrowLeft size={14} />
                  {t("scionLocal")}
                </Button>
              )}
              {canExpand && (
                <Button size="sm" variant="tertiaryColor" onClick={() => setShowAll(!showAll)}>
                  {t(showAll ? "scionRecentRepositories" : "scionAllRepositories")}
                </Button>
              )}
              <Button
                variant="tertiaryColor"
                size="sm"
                disabled={repos.isFetching || (needsConnection && connector.isFetching)}
                onClick={() => void (needsConnection ? connector.refetch() : repos.refetch())}
              >
                <RefreshCw size={14} />
                {t("scionRefresh")}
              </Button>
              <LinkButton href={scionOrigin + "/"} target="_blank" rel="noreferrer" variant="tertiaryColor" size="sm">
                <Plus size={14} />
                {t("scionNewRepository")}
              </LinkButton>
            </div>
          </div>
        }
        tabIntoFooter
      />
    </div>
  );
}
