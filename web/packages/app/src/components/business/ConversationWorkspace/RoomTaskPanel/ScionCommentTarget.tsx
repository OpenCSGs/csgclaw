import { useLayoutEffect, useRef, type ReactNode } from "react";
import { Button } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { focusScionComment } from "./useScionCommentEditor";
import styles from "./ScionPlan.module.css";

export function ScionCommentItem({ id, target, children }: { id: number; target?: number; children: ReactNode }) {
  const ref = useRef<HTMLElement>(null);
  const selected = id === target;
  useLayoutEffect(() => {
    if (!selected) return;
    const item = ref.current;
    if (!item) return;
    const frame = requestAnimationFrame(() => focusScionComment(item));
    return () => cancelAnimationFrame(frame);
  }, [selected]);
  return (
    <article ref={ref} data-scion-comment-id={id} tabIndex={-1} className={styles.commentBody}>
      {children}
    </article>
  );
}

export function MissingScionComment({ id, retry, t }: { id: number; retry: () => void; t: TranslateFn }) {
  return (
    <div className={styles.note} role="status">
      {t("scionCommentMissing", { comment: id })}
      <Button variant="linkColor" size="sm" onClick={retry}>
        {t("retry")}
      </Button>
    </div>
  );
}
