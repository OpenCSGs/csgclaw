import {
  Fragment,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentProps,
  type CSSProperties,
  type ReactNode,
  type RefObject,
} from "react";
import { TextArea } from "@/components/ui";
import { matchComposerCommand } from "@/models/slashCommands";
import styles from "../StartTaskPage.module.css";

type TaskPromptEditorProps = Omit<ComponentProps<typeof TextArea>, "ref" | "value" | "onScroll"> & {
  ref: RefObject<HTMLTextAreaElement | null>;
  value: string;
  leading?: ReactNode;
  mentionRanges: readonly { start: number; end: number }[];
};

export function TaskPromptEditor({ ref, value, leading, mentionRanges, ...props }: TaskPromptEditorProps) {
  const prefix = useRef<HTMLDivElement>(null);
  const mirror = useRef<HTMLDivElement>(null);
  const [indent, setIndent] = useState(0);
  const hasLeading = Boolean(leading);
  const command = matchComposerCommand(value);
  const commandRanges = command
    ? [{ start: command[1].length, end: command[0].length, className: styles.slashCommand }]
    : [];
  const ranges = [...commandRanges, ...mentionRanges.map((range) => ({ ...range, className: styles.fileMention }))];
  const highlighted = ranges.length > 0;

  useLayoutEffect(() => {
    const editor = ref.current;
    const badgeRow = prefix.current;
    if (!editor || !badgeRow) {
      setIndent(0);
      return;
    }
    const measure = () => {
      const width = badgeRow.offsetWidth;
      setIndent(width + 64 <= editor.clientWidth ? width : 0);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(editor);
    observer.observe(badgeRow);
    return () => observer.disconnect();
  }, [hasLeading, ref]);

  useLayoutEffect(() => {
    if (mirror.current && ref.current) mirror.current.scrollTop = ref.current.scrollTop;
    if (prefix.current && ref.current) prefix.current.style.translate = indent ? `0 -${ref.current.scrollTop}px` : "";
  }, [ref, value, highlighted, indent]);

  return (
    <div
      className={styles.promptEditor}
      data-highlighted={highlighted || undefined}
      data-inline-leading={indent > 0 || undefined}
      style={{ "--prompt-first-line-indent": `${indent}px` } as CSSProperties}
    >
      {hasLeading && (
        <div
          className={styles.promptLeadingViewport}
          onFocus={() => {
            if (indent && ref.current) ref.current.scrollTop = 0;
          }}
        >
          <div ref={prefix} className={styles.promptLeading}>
            {leading}
          </div>
        </div>
      )}
      <div className={styles.promptText}>
        {highlighted && (
          <div aria-hidden="true" ref={mirror} className={`${styles.input} ${styles.promptMirror}`}>
            {ranges.map(({ start, end, className }, index) => (
              <Fragment key={start}>
                {value.slice(ranges[index - 1]?.end ?? 0, start)}
                <span className={className}>{value.slice(start, end)}</span>
              </Fragment>
            ))}
            {value.slice(ranges.at(-1)?.end)}
            {"\u200b"}
          </div>
        )}
        <TextArea
          {...props}
          ref={ref}
          value={value}
          className={styles.input}
          onScroll={(event) => {
            const { scrollTop } = event.currentTarget;
            if (mirror.current) mirror.current.scrollTop = scrollTop;
            if (indent && prefix.current) prefix.current.style.translate = `0 -${scrollTop}px`;
          }}
        />
      </div>
    </div>
  );
}
