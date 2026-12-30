import { useLayoutEffect, useRef } from "react";
import { Layers, BookOpen, CircleDot, GitPullRequest, LoaderCircle, Workflow } from "lucide-react";
import type { ScionReference } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { Button } from "@/components/ui";
import { reviewStatus } from "@/models/scion";
import styles from "./MentionPicker.module.css";

const referenceTypes = {
  issue: { Icon: CircleDot, label: "scionReferenceIssue" },
  review: { Icon: GitPullRequest, label: "scionReferenceReview" },
  pipeline: { Icon: Workflow, label: "scionReferencePipeline" },
};

function referenceText(reference: ScionReference, t: TranslateFn) {
  const { label, object_id: id, object_type: type, state } = reference;
  if (type === "issue" && reference.title)
    return {
      title: reference.title,
      metadata: [t(reference.kind === "epic" ? "scionKind_epic" : "scionReferenceIssue"), "#" + id].join(" · "),
    };
  const [kind, number, ...parts] = label.split(" · ");
  const metadata = [t(referenceTypes[type].label), `#${id}`];
  if (number !== `#${id}` || !kind) return { title: label, metadata: metadata.join(" · ") };
  const status = type !== "issue" && state && parts.at(-1) === state ? parts.pop() : undefined;
  if (type === "review" && reference.revision && parts.length > 1) {
    const version = parts[0];
    if (version === reference.revision || version === `v${reference.revision}`) {
      metadata.push(/^\d+$/.test(version) ? `v${version}` : version);
      parts.shift();
    }
  }
  if (type === "review" && (status === "open" || status === "landed" || status === "closed")) {
    metadata.push(reviewStatus({ state: status }, t));
  } else if (status) {
    metadata.push(status);
  }
  return { title: parts.join(" · ") || metadata.join(" · "), metadata: parts.length ? metadata.join(" · ") : "" };
}

export function ScionReferencePicker({
  t,
  className = "",
  repository,
  repositories,
  references,
  loading,
  error,
  activeIndex,
  onSelect,
  onSelectRepository,
  onSwitchRepository,
}: {
  t: TranslateFn;
  className?: string;
  repository?: string;
  repositories?: string[];
  references: ScionReference[];
  loading: boolean;
  error?: string;
  activeIndex: number;
  onSelect?: (reference: ScionReference) => void;
  onSelectRepository?: (repository: string) => void;
  onSwitchRepository?: () => void;
}) {
  const activeOption = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    // Keep keyboard navigation local to the results, including in the start-task popover.
    const option = activeOption.current;
    const list = option?.parentElement;
    if (!option || !list) return;
    if (option === list.firstElementChild) {
      list.scrollTop = 0;
      return;
    }
    if (option === list.lastElementChild) {
      list.scrollTop = list.scrollHeight;
      return;
    }
    const row = option.getBoundingClientRect();
    const viewport = list.getBoundingClientRect();
    if (row.top < viewport.top) list.scrollTop -= viewport.top - row.top;
    else if (row.bottom > viewport.bottom) list.scrollTop += row.bottom - viewport.bottom;
  }, [activeIndex, references, repositories]);

  const currentRepository = repository || references[0]?.repository;
  return (
    <div
      className={`mention-picker ${styles["mention-picker"]} ${styles.scionPicker} ${className}`}
      role="listbox"
      aria-label={t("scionReferencePickerLabel")}
      aria-busy={loading}
    >
      {currentRepository && (
        <div className={styles.scionHeader}>
          <div className={styles.scionRepository}>
            <BookOpen size={14} aria-hidden="true" />
            <span title={currentRepository}>{currentRepository}</span>
            {onSwitchRepository && (
              <Button
                size="sm"
                variant="linkColor"
                className={styles.switchRepository}
                onMouseDown={(event) => event.preventDefault()}
                onClick={onSwitchRepository}
              >
                {t("scionReferenceSwitchRepository")}
              </Button>
            )}
          </div>
          <div className={styles.scionHint}>{t("scionReferenceSearchHint")}</div>
        </div>
      )}
      <div className={styles.scionResults} role="presentation">
        {loading && !references.length ? (
          <div className={styles.scionStatus} role="status">
            <LoaderCircle size={16} className="motion-safe:animate-spin" aria-hidden="true" />
            {t("scionReferenceSearching")}
          </div>
        ) : error ? (
          <div className={styles.scionStatus} role="alert">
            {error}
          </div>
        ) : (
          <>
            {repositories?.map((repo, index) => (
              <button
                key={repo}
                ref={index === activeIndex ? activeOption : null}
                type="button"
                role="option"
                aria-selected={index === activeIndex}
                className={styles.scionOption}
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => onSelectRepository?.(repo)}
              >
                <span className={styles.scionIcon} aria-hidden="true">
                  <BookOpen size={16} />
                </span>
                <span className={styles.scionTitle} title={repo}>
                  {repo}
                </span>
              </button>
            ))}
            {references.map((reference, index) => {
              const Icon = reference.kind === "epic" ? Layers : referenceTypes[reference.object_type].Icon;
              const { title, metadata } = referenceText(reference, t);
              return (
                <button
                  key={`${reference.repository}:${reference.object_type}:${reference.object_id}:${reference.revision ?? ""}`}
                  ref={index === activeIndex ? activeOption : null}
                  type="button"
                  role="option"
                  aria-selected={index === activeIndex}
                  disabled={loading}
                  aria-label={metadata ? `${title} ${metadata}` : title}
                  className={styles.scionOption}
                  data-type={reference.kind === "epic" ? "epic" : reference.object_type}
                  title={reference.label}
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => onSelect?.(reference)}
                >
                  <span className={styles.scionIcon} aria-hidden="true">
                    <Icon size={16} />
                  </span>
                  <span className={styles.scionText}>
                    <span className={styles.scionTitle}>{title}</span>
                    {metadata && <span className={styles.scionMetadata}>{metadata}</span>}
                  </span>
                </button>
              );
            })}
            {!repositories?.length && !references.length && (
              <div className={styles.scionStatus} role="status">
                {t("scionReferenceEmpty")}
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
