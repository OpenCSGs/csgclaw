import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, BookMarked, RefreshCw } from "lucide-react";
import { fetchAppDefinitions, fetchAppResources } from "@/api/apps";
import { apiErrorCode } from "@/api/client";
import { CLIDialog } from "@/components/business/Apps";
import { Button, Combobox, TextInput } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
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
  disabled,
  t,
}: {
  onEscape: () => void;
  value: string;
  initiallyOpen?: boolean;
  onCancel: () => void;
  onBack: () => void;
  onChange: (value: string) => void;
  disabled: boolean;
  t: TranslateFn;
}) {
  const restoreEntryFocus = useRef(false);
  const [open, setOpen] = useState(initiallyOpen || !value);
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
          if (!value) onBack();
        }}
        onChanged={noConnectorChanges}
        onScionConnected={repos.refetch}
      />
    );
  }
  const label = value ? "Scion · " + value : t("scionChoose");
  return (
    <div className={styles.root}>
      <Combobox
        open={open}
        onOpenChange={(next) => {
          setOpen(next);
          if (!next) onCancel();
        }}
        disabled={disabled}
        size="sm"
        value={value}
        selectedLabel={
          <span className={styles.directoryLabel}>
            <BookMarked size={16} aria-hidden="true" />
            <span>{label}</span>
          </span>
        }
        triggerClassName={styles.directoryTrigger}
        triggerProps={{ "aria-label": t("scionRepo") }}
        triggerTooltip={label}
        contentProps={{
          side: "top",
          align: "start",
          onEscapeKeyDown: () => {
            restoreEntryFocus.current = !value;
          },
          onCloseAutoFocus: (event) => {
            if (!restoreEntryFocus.current) return;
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
        options={(repos.isError ? [] : (repos.data?.repos ?? [])).map((repo) => ({
          value: repo,
          textValue: repo,
          label: (
            <span className={styles.directoryLabel}>
              <BookMarked size={16} aria-hidden="true" />
              <span title={repo}>{repo}</span>
            </span>
          ),
        }))}
        onValueChange={(repo) => {
          onChange(repo);
          setOpen(false);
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
              <Button size="sm" variant="tertiaryGray" onClick={onBack}>
                <ArrowLeft size={14} />
                {t("scionLocal")}
              </Button>
              <Button
                variant="tertiaryColor"
                size="sm"
                disabled={repos.isFetching || (needsConnection && connector.isFetching)}
                onClick={() => void (needsConnection ? connector.refetch() : repos.refetch())}
              >
                <RefreshCw size={14} />
                {t("scionRefresh")}
              </Button>
            </div>
          </div>
        }
        tabIntoFooter
      />
    </div>
  );
}
