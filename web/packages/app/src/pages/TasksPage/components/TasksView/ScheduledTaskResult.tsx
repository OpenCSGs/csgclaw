import { useMemo, useRef, useState } from "react";
import { CitationSources, renderMarkdownWithCitations } from "@/components/business/MessageContent";
import type { TranslateFn } from "@/models/conversations";
import { classNames } from "@/shared/lib/classNames";
import styles from "./ScheduledTasks.module.css";

export function ScheduledTaskResult({ result, t }: { result: string; t: TranslateFn }) {
  const [activeCitationID, setActiveCitationID] = useState<string | null>(null);
  const citationTrigger = useRef<HTMLButtonElement | null>(null);
  const rendered = useMemo(
    () => renderMarkdownWithCitations(result, (title) => t("citationLinkLabel", { title })),
    [result, t],
  );
  const markup = useMemo(() => ({ __html: rendered.html }), [rendered.html]);

  return (
    <>
      <div
        className={classNames("message-content", styles.scheduledTaskResult)}
        dangerouslySetInnerHTML={markup}
        onClick={(event) => {
          if (!(event.target instanceof Element)) return;
          const button = event.target.closest<HTMLButtonElement>("button[data-citation-id]");
          const id = button?.dataset.citationId;
          if (!button || !id || !rendered.byID.has(id)) return;
          citationTrigger.current = button;
          setActiveCitationID(id);
        }}
      />
      {rendered.cited.length > 0 && (
        <CitationSources
          activeID={activeCitationID}
          cited={rendered.cited}
          onActiveChange={setActiveCitationID}
          onCloseAutoFocus={(event) => {
            if (!citationTrigger.current?.isConnected) return;
            event.preventDefault();
            citationTrigger.current.focus();
          }}
          t={t}
        />
      )}
    </>
  );
}
