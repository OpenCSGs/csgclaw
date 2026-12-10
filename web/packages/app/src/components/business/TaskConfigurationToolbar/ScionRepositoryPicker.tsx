import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, BookMarked, RefreshCw } from "lucide-react";
import { scionRepositories } from "@/api/scionRooms";
import { Button, Combobox, TextInput } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import styles from "./TaskConfigurationToolbar.module.css";

export function ScionRepositoryPicker({
  value,
  onChange,
  onBack,
  onCancel,
  disabled,
  t,
}: {
  value: string;
  onCancel: () => void;
  onBack: () => void;
  onChange: (value: string) => void;
  disabled: boolean;
  t: TranslateFn;
}) {
  const [open, setOpen] = useState(!value);
  const [prefix, setPrefix] = useState("");
  const [filter, setFilter] = useState("");
  const repos = useQuery({
    queryKey: ["scion-repositories", filter],
    queryFn: ({ signal }) => scionRepositories(signal, filter),
    enabled: open,
    retry: false,
    gcTime: 0,
  });
  const label = value ? "Scion · " + value : t("scionChoose");
  return (
    <div className={styles.root}>
      <Combobox
        open={open}
        onOpenChange={(next) => {
          setOpen(next);
          if (!next && !value) onCancel();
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
        contentProps={{ side: "top", align: "start" }}
        contentClassName={styles.directoryMenu}
        searchPlaceholder={t("scionSearch")}
        loading={repos.isLoading}
        loadingLabel={t("scionWorking")}
        emptyLabel={repos.isError ? <span role="alert">{t("scionConnect")}</span> : t("scionNoRepos")}
        options={(repos.data?.repos ?? []).map((repo) => ({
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
                disabled={repos.isFetching}
                onClick={() => void repos.refetch()}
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
