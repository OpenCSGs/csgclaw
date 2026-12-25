import { useState } from "react";
import { Settings, ArrowRight, ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight } from "lucide-react";
import {
  Button,
  IconButton,
  PopoverRoot,
  PopoverContent,
  PopoverTrigger,
  SegmentedControl,
  TextInput,
  Tooltip,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionPageSizes } from "@/shared/storage/workspacePreferences";
import styles from "./ScionPlan.module.css";

function pageNumbers(page: number, count: number) {
  if (count <= 7) return Array.from({ length: count }, (_, i) => i + 1);
  if (page <= 4) return [1, 2, 3, 4, 5, null, count];
  if (page >= count - 3) return [1, null, count - 4, count - 3, count - 2, count - 1, count];
  return [1, null, page - 1, page, page + 1, null, count];
}

export function ScionPagination({
  page,
  pageSize,
  total,
  onPage,
  onSize,
  t,
  showSinglePage = false,
  label = t("scionIssuePagination"),
}: {
  page: number;
  pageSize: number;
  total: number;
  onPage: (page: number) => void;
  onSize: (size: number) => void;
  t: TranslateFn;
  showSinglePage?: boolean;
  label?: string;
}) {
  const [open, setOpen] = useState(false);
  const count = Math.ceil(total / pageSize);
  if (!total || (!showSinglePage && total <= scionPageSizes[0])) return null;
  const previous = t("activityPreviousPage");
  const next = t("activityNextPage");
  const range = t("scionPageRange", { start: (page - 1) * pageSize + 1, end: Math.min(page * pageSize, total), total });
  return (
    <footer className={styles.issuePages}>
      <span className={count > 1 ? "sr-only" : undefined} aria-live="polite" aria-atomic="true">
        {range}
      </span>
      {count > 1 && (
        <nav className={styles.pageNumbers} aria-label={label}>
          <Tooltip content={previous}>
            <IconButton
              size="sm"
              variant="tertiaryGray"
              icon={<ChevronLeft size={16} />}
              label={previous}
              disabled={page === 1}
              onClick={() => onPage(page - 1)}
            />
          </Tooltip>
          {pageNumbers(page, count).map((n, i) => {
            if (n === null) {
              const target = i === 1 ? Math.max(1, page - 5) : Math.min(count, page + 5);
              const Jump = i === 1 ? ChevronsLeft : ChevronsRight;
              const label = t("scionJumpTo", { page: target });
              return (
                <Tooltip key={i === 1 ? "back" : "forward"} content={label}>
                  <Button
                    iconOnly
                    size="sm"
                    variant="tertiaryGray"
                    className={styles.pageGap}
                    aria-label={label}
                    onClick={() => onPage(target)}
                  >
                    <span className={styles.dots} aria-hidden="true">
                      …
                    </span>
                    <Jump size={15} aria-hidden="true" />
                  </Button>
                </Tooltip>
              );
            }
            return (
              <Button
                key={n}
                iconOnly
                size="sm"
                variant={page === n ? "secondaryColor" : "tertiaryGray"}
                aria-label={t("attachmentPreviewPageNamed", { page: n })}
                aria-current={page === n ? "page" : undefined}
                data-distant={Math.abs(n - page) > 1 || undefined}
                onClick={() => onPage(n)}
              >
                {n}
              </Button>
            );
          })}
          <Tooltip content={next}>
            <IconButton
              size="sm"
              variant="tertiaryGray"
              icon={<ChevronRight size={16} />}
              label={next}
              disabled={page === count}
              onClick={() => onPage(page + 1)}
            />
          </Tooltip>
        </nav>
      )}
      <PopoverRoot open={open} onOpenChange={setOpen}>
        <Tooltip
          content={[t("scionPageOptions"), t("scionPerPage", { size: pageSize }), range].join(" · ")}
          contentProps={{ side: "top" }}
        >
          <PopoverTrigger asChild>
            <IconButton size="sm" variant="tertiaryGray" icon={<Settings size={15} />} label={t("scionPageOptions")} />
          </PopoverTrigger>
        </Tooltip>
        <PopoverContent side="top" align="end" className={styles.pagePanel} aria-label={t("scionPageOptions")}>
          <div className={styles.pageSummary}>
            <strong>{t("scionPageSize")}</strong>
            <span>{range}</span>
          </div>
          <SegmentedControl
            size="sm"
            label={t("scionPageSize")}
            value={String(pageSize)}
            options={scionPageSizes.map((size) => ({
              value: String(size),
              label: String(size),
            }))}
            onChange={(value) => {
              onSize(Number(value));
              setOpen(false);
            }}
          />
          {count > 1 && (
            <form
              className={styles.pageJump}
              onSubmit={(event) => {
                event.preventDefault();
                const target = Number(new FormData(event.currentTarget).get("page"));
                if (Number.isInteger(target) && target >= 1 && target <= count) {
                  onPage(target);
                  setOpen(false);
                }
              }}
            >
              <label>
                {t("scionJump")}
                <TextInput
                  size="sm"
                  type="number"
                  name="page"
                  min={1}
                  max={count}
                  required
                  inputMode="numeric"
                  placeholder={String(page)}
                  aria-label={t("scionPageInput", { count })}
                />
                <span>/ {count}</span>
              </label>
              <IconButton
                type="submit"
                size="sm"
                variant="tertiaryGray"
                icon={<ArrowRight size={15} />}
                label={t("scionJump")}
              />
            </form>
          )}
        </PopoverContent>
      </PopoverRoot>
    </footer>
  );
}
