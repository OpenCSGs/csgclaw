import type { ReactNode } from "react";
import styles from "./ResourceListCard.module.css";

export function ResourceList({ children }: { children: ReactNode }) {
  return <div className={styles.grid}>{children}</div>;
}

export function ResourceListCard({
  disabled,
  error,
  title,
  description,
  icon,
  badge,
  titleBadge,
  titleMetadata,
  actions,
  active,
  onOpen,
}: {
  disabled?: boolean;
  error?: boolean;
  title: string;
  description?: string;
  icon: ReactNode;
  badge?: ReactNode;
  titleBadge?: ReactNode;
  titleMetadata?: string;
  actions?: ReactNode;
  active?: boolean;
  onOpen: () => void;
}) {
  return (
    <article
      className={`${styles.card} ${active ? styles.active : ""} ${titleMetadata ? styles.withTitleMetadata : ""} ${error ? styles.error : ""}`}
      data-csg-error={error ? "true" : undefined}
    >
      <button
        type="button"
        data-csg-control="resource-card"
        disabled={disabled}
        className={styles.content}
        onClick={onOpen}
      >
        <span className={styles.icon} aria-hidden="true">
          {icon}
        </span>
        <span className={styles.copy}>
          <span className={styles.titleRow}>
            <span className={styles.title} title={title}>
              {title}
            </span>
            {titleBadge}
            {titleMetadata ? (
              <span className={styles.titleMetadata} title={titleMetadata}>
                {titleMetadata}
              </span>
            ) : null}
          </span>
          <span className={styles.description}>{description || title}</span>
          {badge}
        </span>
      </button>
      {actions ? <div className={styles.actions}>{actions}</div> : null}
    </article>
  );
}
