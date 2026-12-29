import { useLayoutEffect, useRef } from "react";
import { BookOpen, CircleDot, GitPullRequest, LoaderCircle, Workflow } from "lucide-react";
import type { ScionReference } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { reviewStatus } from "@/models/scion";
import styles from "./MentionPicker.module.css";

const referenceTypes = {
  issue: { Icon: CircleDot, label: "scionReferenceIssue" },
  review: { Icon: GitPullRequest, label: "scionReferenceReview" },
  pipeline: { Icon: Workflow, label: "scionReferencePipeline" },
};

function referenceText(reference: ScionReference, t: TranslateFn) {
  const { label, object_id: id, object_type: type, state } = reference;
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
  repositories = [],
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
    activeOption.current?.scrollIntoView({ block: "nearest" });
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
              <button
                type="button"
                className={styles.switchRepository}
                onMouseDown={(event) => event.preventDefault()}
                onClick={onSwitchRepository}
              >
                {t("scionReferenceSwitchRepository")}
              </button>
            )}
          </div>
          <div className={styles.scionHint}>{t("scionReferenceSearchHint")}</div>
        </div>
      )}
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
          {repositories.map((repo, index) => (
            <button
              key={repo}
              ref={index === activeIndex ? activeOption : null}
              type="button"
              role="option"
              aria-selected={index === activeIndex}
              className={styles["mention-option"]}
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => onSelectRepository?.(repo)}
            >
              <span className={styles["mention-icon"]} aria-hidden="true">
                <BookOpen size={16} />
              </span>
              <span className={styles.scionTitle} title={repo}>
                {repo}
              </span>
            </button>
          ))}
          {references.map((reference, index) => {
            const { Icon } = referenceTypes[reference.object_type];
            const { title, metadata } = referenceText(reference, t);
            return (
              <button
                key={`${reference.repository}:${reference.object_type}:${reference.object_id}:${reference.revision ?? ""}`}
                ref={index === activeIndex ? activeOption : null}
                type="button"
                role="option"
                disabled={loading}
                aria-selected={index === activeIndex}
                aria-label={metadata ? `${title} ${metadata}` : title}
                className={styles["mention-option"]}
                title={reference.label}
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => onSelect?.(reference)}
              >
                <span className={styles["mention-icon"]} aria-hidden="true">
                  <Icon size={16} />
                </span>
                <span className={styles.scionText}>
                  <span className={styles.scionTitle}>{title}</span>
                  {metadata && <span className={styles.scionMetadata}>{metadata}</span>}
                </span>
              </button>
            );
          })}
          {!repositories.length && !references.length && (
            <div className={styles.scionStatus} role="status">
              {t("scionReferenceEmpty")}
            </div>
          )}
        </>
      )}
    </div>
  );
}
