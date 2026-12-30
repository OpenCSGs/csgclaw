import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ChevronDown, ChevronUp } from "lucide-react";
import { Button } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { MESSAGE_LIST_NAVIGATE_EVENT } from "@/shared/constants/workspace";
import styles from "./MessageContent.module.css";

const previewLines = 8;
const maxPreviewHeight = 200;

// Measure the unclipped child. Only clip its parent so resizing, fonts and
// asynchronous diagrams can change the natural height without replacing text nodes.
export function LongMessageCollapse({ children, t }: { children: ReactNode; t: TranslateFn }) {
  const id = useId();
  const viewport = useRef<HTMLDivElement>(null);
  const pendingFocus = useRef<HTMLElement | null>(null);
  const [limit, setLimit] = useState<number>();
  const [expanded, setExpanded] = useState(false);

  useLayoutEffect(() => {
    const content = viewport.current?.firstElementChild;
    if (!(content instanceof HTMLElement)) return;
    const measure = () => {
      const text = content.querySelector("p, [data-report-line]") ?? content;
      const lineHeight = Number.parseFloat(getComputedStyle(text).lineHeight);
      const height = Math.min(maxPreviewHeight, Math.ceil((lineHeight || 24) * previewLines));
      const fold = content.scrollHeight > height + 1 && !content.querySelector("img, picture, video");
      setLimit(fold ? height : undefined);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(content);
    return () => observer.disconnect();
  }, [children]);

  useLayoutEffect(() => {
    const target = pendingFocus.current;
    pendingFocus.current = null;
    if (!expanded || !target || target !== document.activeElement) return;
    const list = target.closest(".messages, .thread-panel-body");
    list?.dispatchEvent(new Event(MESSAGE_LIST_NAVIGATE_EVENT));
    const bounds = list?.getBoundingClientRect();
    const rect = target.getBoundingClientRect();
    if (rect.top < (bounds?.top ?? 0) || rect.bottom > (bounds?.bottom ?? window.innerHeight)) {
      target.scrollIntoView({ block: "nearest" });
    }
  }, [expanded]);

  const collapsed = !!limit && !expanded;
  const Icon = expanded ? ChevronUp : ChevronDown;
  return (
    <div
      className={limit ? styles.fold : undefined}
      data-collapsed={collapsed || undefined}
      data-scroll-anchor={collapsed || undefined}
    >
      <div
        id={id}
        ref={viewport}
        className={styles.viewport}
        style={{ maxHeight: collapsed ? limit : undefined }}
        onFocusCapture={(event) => {
          if (
            collapsed &&
            event.target.getBoundingClientRect().bottom > event.currentTarget.getBoundingClientRect().bottom
          ) {
            pendingFocus.current = event.target;
            setExpanded(true);
          }
        }}
      >
        {children}
      </div>
      {limit ? (
        <Button
          className={styles.toggle}
          type="button"
          size="sm"
          variant="secondaryGray"
          aria-controls={id}
          aria-expanded={expanded}
          data-scroll-anchor-toggle
          onClick={() => setExpanded(!expanded)}
        >
          <Icon size={24} strokeWidth={1.5} aria-hidden="true" />
          <span>{t(expanded ? "messageLongCollapse" : "messageLongExpand")}</span>
        </Button>
      ) : null}
    </div>
  );
}
