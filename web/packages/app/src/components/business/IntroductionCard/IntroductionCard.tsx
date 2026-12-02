import { useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ChevronDown, ChevronUp, Sparkles } from "lucide-react";
import { Button } from "@/components/ui";
import { classNames } from "@/shared/lib/classNames";
import DOMPurify from "dompurify";
import { Marked } from "marked";
import styles from "./IntroductionCard.module.css";

const introductionMarkdown = new Marked({ breaks: true, gfm: true });

function renderIntroductionMarkdown(text: string) {
  const html = introductionMarkdown.parse(text, { async: false });
  const content = DOMPurify.sanitize(html, {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS: [
      "a",
      "blockquote",
      "br",
      "code",
      "del",
      "em",
      "h1",
      "h2",
      "h3",
      "h4",
      "h5",
      "h6",
      "hr",
      "li",
      "ol",
      "p",
      "pre",
      "strong",
      "table",
      "tbody",
      "td",
      "th",
      "thead",
      "tr",
      "ul",
    ],
    ALLOWED_ATTR: ["href", "title", "start"],
    ALLOW_ARIA_ATTR: false,
    ALLOW_DATA_ATTR: false,
  });
  for (const link of content.querySelectorAll("a[href]")) {
    link.setAttribute("target", "_blank");
    link.setAttribute("rel", "noopener noreferrer");
  }
  const template = document.createElement("template");
  const lead = content.firstElementChild?.textContent?.trim() || content.textContent?.trim() || "";
  const summary = lead.slice(0, 240).trim();
  template.content.append(content);
  return { html: template.innerHTML, summary: summary.length < lead.length ? summary + "…" : summary };
}

export function IntroductionMarkdown({
  text,
  empty,
  toggleLabels,
}: {
  text?: string | null;
  empty?: string;
  toggleLabels?: { expand: string; collapse: string };
}) {
  const markdown = useMemo(() => (text?.trim() ? renderIntroductionMarkdown(text) : null), [text]);
  const id = useId();
  const viewportRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const scrollOnCollapse = useRef(false);
  const [expandedMarkdown, setExpandedMarkdown] = useState<typeof markdown>(null);
  const [overflows, setOverflows] = useState(false);
  const expandable = Boolean(toggleLabels && markdown);
  const expanded = expandable && markdown === expandedMarkdown;
  const collapsed = expandable && !expanded && overflows;

  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    const content = contentRef.current;
    if (!expandable || expanded || !viewport || !content) return;
    const measure = () => setOverflows(viewport.scrollHeight > viewport.clientHeight + 1);
    measure();
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(measure);
    observer?.observe(viewport);
    observer?.observe(content);
    return () => observer?.disconnect();
  }, [expandable, expanded, markdown]);

  useLayoutEffect(() => {
    if (expanded || !scrollOnCollapse.current) return;
    scrollOnCollapse.current = false;
    viewportRef.current?.closest("section")?.scrollIntoView?.({ block: "start", inline: "nearest" });
  }, [expanded]);

  if (!markdown) return <p className={styles.introductionCopy}>{empty}</p>;

  const Icon = expanded ? ChevronUp : ChevronDown;
  return (
    <div className={styles.introductionCopy}>
      <div
        id={id}
        ref={viewportRef}
        className={styles.markdownViewport}
        data-limit-height={expandable && !expanded ? true : undefined}
        data-collapsed={collapsed || undefined}
      >
        {collapsed && markdown.summary ? <span className="sr-only">{markdown.summary}</span> : null}
        <div
          ref={contentRef}
          className={styles.markdown}
          inert={collapsed || undefined}
          aria-hidden={collapsed || undefined}
          dangerouslySetInnerHTML={{ __html: markdown.html }}
        />
      </div>
      {toggleLabels && (overflows || expanded) ? (
        <Button
          variant="tertiaryGray"
          size="sm"
          className={styles.markdownToggle}
          aria-controls={id}
          aria-expanded={expanded}
          onClick={() => {
            scrollOnCollapse.current = expanded;
            setExpandedMarkdown(expanded ? null : markdown);
          }}
        >
          <span>{expanded ? toggleLabels.collapse : toggleLabels.expand}</span>
          <Icon size={14} aria-hidden="true" />
        </Button>
      ) : null}
    </div>
  );
}

export function IntroductionCard({
  title,
  className,
  hint,
  actions,
  children,
}: {
  title: string;
  className?: string;
  hint?: string;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className={classNames(styles.introduction, className)} aria-label={title}>
      <div className={styles.introductionHeader}>
        <h2>
          <span className={styles.introductionIcon}>
            <Sparkles size={15} aria-hidden="true" />
          </span>
          {title}
        </h2>
        {actions ? <div className={styles.introductionActions}>{actions}</div> : null}
      </div>
      {hint ? <p className={styles.introductionHint}>{hint}</p> : null}
      {children}
    </section>
  );
}
