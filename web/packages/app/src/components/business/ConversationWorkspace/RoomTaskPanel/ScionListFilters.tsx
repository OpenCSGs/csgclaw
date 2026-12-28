import { Search, SlidersHorizontal, X } from "lucide-react";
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
import styles from "./ScionPlan.module.css";

export function ScionListFilters<Field extends string>({
  fields,
  title,
  placeholder,
  maxLength,
  toggle,
  filters,
  onChange,
  search,
  onSearch,
  t,
}: {
  fields: { field: Field; label: string; items: { value: string; label: string }[] }[];
  title: string;
  placeholder: string;
  maxLength?: number;
  toggle?: { label: string; checked: boolean; onChange: (checked: boolean) => void };
  filters: Partial<Record<Field, string>>;
  onChange: (filters: Partial<Record<Field, string>>) => void;
  search: string;
  onSearch: (search: string) => void;
  t: TranslateFn;
}) {
  const active = fields.flatMap<{ key: Field; text: string; remove: () => void }>(({ field, label, items }) => {
    const value = filters[field];
    if (value === undefined) return [];
    const name = items.find((item) => item.value === value)?.label ?? value;
    return [{ key: field, text: label + " · " + name, remove: () => onChange({ ...filters, [field]: undefined }) }];
  });
  const count = active.length + Number(!!toggle?.checked);
  const clear = (
    <Button size="sm" variant="linkGray" disabled={!count} onClick={() => onChange({})}>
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
            aria-label={placeholder}
            placeholder={placeholder}
            maxLength={maxLength}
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
            <Button size="sm" variant={count ? "secondaryColor" : "secondaryGray"}>
              <SlidersHorizontal size={15} aria-hidden="true" />
              {t("agentActivityFilter")}
              {count > 0 && <span>{count}</span>}
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" aria-label={title} className={styles.filterPanel}>
            <div className={styles.filterHeading}>
              <strong>{title}</strong>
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
              {toggle && (
                <label>
                  <Switch size="sm" checked={toggle.checked} onCheckedChange={toggle.onChange} />
                  {toggle.label}
                </label>
              )}
              {clear}
            </div>
          </PopoverContent>
        </PopoverRoot>
      </div>
      {count > 0 && (
        <div className={styles.filterSummary}>
          <div>
            {[
              ...active,
              ...(toggle?.checked ? [{ key: "toggle", text: toggle.label, remove: () => toggle.onChange(false) }] : []),
            ].map(({ key, text, remove }) => (
              <Tooltip key={key} content={text}>
                <Button
                  size="sm"
                  variant="secondaryColor"
                  aria-label={t("scionRemoveFilter", { filter: text })}
                  onClick={remove}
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
