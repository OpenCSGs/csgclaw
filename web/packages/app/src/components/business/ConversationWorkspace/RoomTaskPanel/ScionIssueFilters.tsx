import { useMemo } from "react";
import { Search, SlidersHorizontal, X } from "lucide-react";
import type { ScionIssue } from "@/api/scionRooms";
import {
  Button,
  Combobox,
  IconButton,
  PopoverClose,
  PopoverContent,
  PopoverRoot,
  PopoverTrigger,
  Select,
  Switch,
  TextInput,
  Tooltip,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { issueFilterOptions, type IssueFilters } from "@/models/scionIssueFilters";
import styles from "./ScionPlan.module.css";

export function ScionIssueFilters({
  nodes,
  filters,
  onChange,
  search,
  onSearch,
  t,
}: {
  nodes: ScionIssue[];
  filters: IssueFilters;
  onChange: (filters: IssueFilters) => void;
  search: string;
  onSearch: (search: string) => void;
  t: TranslateFn;
}) {
  const fields = useMemo(() => issueFilterOptions(nodes, t), [nodes, t]);
  const active = fields.flatMap<{ key: keyof IssueFilters; text: string }>(({ field, label, items }) => {
    const value = filters[field];
    if (value === undefined) return [];
    const name = items.find((item) => item.value === value)?.label ?? value;
    return [{ key: field, text: label + " · " + name }];
  });
  if (filters.handoffs) active.push({ key: "handoffs", text: t("scionHandoffsOnly") });
  const clear = (
    <Button size="sm" variant="linkGray" disabled={!active.length} onClick={() => onChange({})}>
      {t("agentActivityClearFilters")}
    </Button>
  );
  return (
    <>
      <div className={styles.issueSearch}>
        <div className={styles.searchField}>
          <Search size={15} aria-hidden="true" />
          <TextInput
            size="sm"
            value={search}
            aria-label={t("scionIssueSearch")}
            placeholder={t("scionIssueSearch")}
            onChange={(event) => onSearch(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Escape" && search && !event.nativeEvent.isComposing) {
                event.stopPropagation();
                onSearch("");
              }
            }}
          />
          {search && (
            <IconButton
              variant="tertiaryGray"
              size="sm"
              label={t("scionClearSearch")}
              icon={<X size={14} />}
              onClick={() => onSearch("")}
            />
          )}
        </div>
        <PopoverRoot>
          <PopoverTrigger asChild>
            <Button size="sm" variant={active.length ? "secondaryColor" : "secondaryGray"}>
              <SlidersHorizontal size={15} aria-hidden="true" />
              {t("agentActivityFilter")}
              {active.length > 0 && <span>{active.length}</span>}
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" aria-label={t("scionIssueFilters")} className={styles.filterPanel}>
            <div className={styles.filterHeading}>
              <strong>{t("scionIssueFilters")}</strong>
              <PopoverClose asChild>
                <IconButton size="sm" variant="tertiaryGray" label={t("close")} icon={<X size={16} />} />
              </PopoverClose>
            </div>
            <div className={styles.filterGrid}>
              {fields.map(({ field, label, items }) => {
                // Prefix actual IDs so a tag named "all" stays selectable.
                const selected = filters[field];
                const props = {
                  size: "sm" as const,
                  value: selected === undefined ? "all" : "=" + selected,
                  triggerProps: { "aria-label": label, title: items.find((item) => item.value === selected)?.label },
                  options: [
                    { value: "all", label: t("scionAll") },
                    ...items.map((item) => ({ ...item, value: "=" + item.value })),
                  ],
                  onValueChange: (value: string) =>
                    onChange({ ...filters, [field]: value === "all" ? undefined : value.slice(1) }),
                };
                return (
                  <div key={field}>
                    <span>{label}</span>
                    {items.length > 8 ? (
                      <Combobox {...props} searchPlaceholder={label} emptyLabel={t("scionNoOptions")} />
                    ) : (
                      <Select {...props} />
                    )}
                  </div>
                );
              })}
            </div>
            <div className={styles.filterFooter}>
              <label>
                <Switch
                  size="sm"
                  checked={!!filters.handoffs}
                  onCheckedChange={(handoffs) => onChange({ ...filters, handoffs })}
                />
                {t("scionHandoffsOnly")}
              </label>
              {clear}
            </div>
          </PopoverContent>
        </PopoverRoot>
      </div>
      {active.length > 0 && (
        <div className={styles.filterSummary}>
          <div>
            {active.map(({ key, text }) => (
              <Tooltip key={key} content={text}>
                <Button
                  size="sm"
                  variant="secondaryColor"
                  aria-label={t("scionRemoveFilter", { filter: text })}
                  onClick={() => onChange({ ...filters, [key]: undefined })}
                >
                  <span className={styles.chipText}>{text}</span>
                  <X size={12} aria-hidden="true" />
                </Button>
              </Tooltip>
            ))}
          </div>
          {clear}
        </div>
      )}
    </>
  );
}
