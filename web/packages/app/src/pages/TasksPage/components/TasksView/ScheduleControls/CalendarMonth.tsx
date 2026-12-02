import { ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import type { TranslateFn } from "@/models/conversations";
import { SCHEDULED_TASK_WEEKDAY_ORDER } from "@/models/scheduledTasks";
import { localDateISO, monthCells, monthLabel, parseISODate, shiftMonthView, weekdayShort } from "./calendarUtils";
import type { MonthView } from "./calendarUtils";
import styles from "./ScheduleControls.module.css";

type CalendarMonthProps = {
  value: string;

  rangeEnd?: string;
  onSelect: (iso: string) => void;
  t: TranslateFn;
};

export function CalendarMonth({ value, rangeEnd, onSelect, t }: CalendarMonthProps) {
  const selected = parseISODate(value);
  const [view, setView] = useState<MonthView>(() =>
    selected
      ? { year: selected.year, month: selected.month - 1 }
      : { year: new Date().getFullYear(), month: new Date().getMonth() },
  );

  useEffect(() => {
    const next = parseISODate(value);
    if (next) {
      setView((current) =>
        current.year === next.year && current.month === next.month - 1
          ? current
          : { year: next.year, month: next.month - 1 },
      );
    }
  }, [value]);

  const [focusedDate, setFocusedDate] = useState("");
  const gridRef = useRef<HTMLDivElement>(null);
  const pendingFocus = useRef<{ date: string; monthChanged: boolean } | null>(null);
  const cells = monthCells(view);
  const today = localDateISO(new Date());
  const tabStop =
    [focusedDate, value, today].map((iso) => cells.find((cell) => cell.iso === iso && cell.inMonth)).find(Boolean)
      ?.iso ?? cells.find((cell) => cell.inMonth)?.iso;

  useLayoutEffect(() => {
    if (!pendingFocus.current) return;
    const { date, monthChanged } = pendingFocus.current;
    pendingFocus.current = null;
    const focusCell = () => gridRef.current?.querySelector<HTMLButtonElement>(`[aria-label="${date}"]`)?.focus();
    if (!monthChanged) {
      focusCell();
      return;
    }
    // A month change removes the focused cell. Wait for the enclosing dialog's
    // focus scope to handle that removal before focusing the new cell.
    const frame = requestAnimationFrame(focusCell);
    return () => cancelAnimationFrame(frame);
  }, [focusedDate, view]);

  function moveFocus(event: KeyboardEvent<HTMLButtonElement>, iso: string, weekday: number) {
    const column = (weekday + 6) % 7;
    const offset = {
      ArrowLeft: -1,
      ArrowRight: 1,
      ArrowUp: -7,
      ArrowDown: 7,
      Home: -column,
      End: 6 - column,
    }[event.key];
    if (offset === undefined) return;
    event.preventDefault();
    if (offset === 0) return;
    const date = parseISODate(iso);
    if (!date) return;
    const next = new Date(date.year, date.month - 1, date.day + offset);
    const nextISO = localDateISO(next);
    const monthChanged = view.month !== next.getMonth() || view.year !== next.getFullYear();
    pendingFocus.current = { date: nextISO, monthChanged };
    setFocusedDate(nextISO);
    if (monthChanged) {
      setView({ year: next.getFullYear(), month: next.getMonth() });
    }
  }

  return (
    <div className={styles.calendar}>
      <div className={styles.calendarHeader}>
        <button
          type="button"
          className={styles.calendarNav}
          aria-label={t("scheduledTaskPreviousYear")}
          onClick={() => setView((current) => shiftMonthView(current, -12))}
        >
          <ChevronsLeft size={15} aria-hidden="true" />
        </button>
        <button
          type="button"
          className={styles.calendarNav}
          aria-label={t("scheduledTaskPreviousMonth")}
          onClick={() => setView((current) => shiftMonthView(current, -1))}
        >
          <ChevronLeft size={15} aria-hidden="true" />
        </button>
        <strong aria-live="polite">{monthLabel(view)}</strong>
        <button
          type="button"
          className={styles.calendarNav}
          aria-label={t("scheduledTaskNextMonth")}
          onClick={() => setView((current) => shiftMonthView(current, 1))}
        >
          <ChevronRight size={15} aria-hidden="true" />
        </button>
        <button
          type="button"
          className={styles.calendarNav}
          aria-label={t("scheduledTaskNextYear")}
          onClick={() => setView((current) => shiftMonthView(current, 12))}
        >
          <ChevronsRight size={15} aria-hidden="true" />
        </button>
      </div>
      <div className={styles.calendarWeekdays} aria-hidden="true">
        {SCHEDULED_TASK_WEEKDAY_ORDER.map((weekday) => (
          <span key={weekday}>{weekdayShort(weekday, t)}</span>
        ))}
      </div>
      <div className={styles.calendarGrid} role="grid" aria-label={monthLabel(view)} ref={gridRef}>
        {Array.from({ length: cells.length / 7 }, (_, week) => (
          <div className={styles.calendarWeek} role="row" key={cells[week * 7].iso}>
            {cells.slice(week * 7, (week + 1) * 7).map((cell) => {
              const isStart = cell.iso === value;
              const isEnd = Boolean(rangeEnd) && cell.iso === rangeEnd;
              const inRange = Boolean(rangeEnd) && cell.iso > value && cell.iso < rangeEnd!;
              return (
                <button
                  key={cell.iso}
                  type="button"
                  role="gridcell"
                  className={styles.calendarDay}
                  data-outside={cell.inMonth ? undefined : "true"}
                  data-weekend={cell.weekday === 0 || cell.weekday === 6 ? "true" : undefined}
                  data-selected={isStart || isEnd ? "true" : undefined}
                  data-in-range={inRange ? "true" : undefined}
                  aria-selected={isStart || isEnd || inRange}
                  aria-current={cell.iso === today ? "date" : undefined}
                  aria-label={cell.iso}
                  tabIndex={cell.iso === tabStop ? 0 : -1}
                  onFocus={() => setFocusedDate(cell.iso)}
                  onKeyDown={(event) => moveFocus(event, cell.iso, cell.weekday)}
                  onClick={() => onSelect(cell.iso)}
                >
                  {cell.day}
                </button>
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
}
