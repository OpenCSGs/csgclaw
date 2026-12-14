import { useId, useState } from "react";
import { ChevronDown } from "lucide-react";
import { Button } from "@/components/ui";
import {
  formatEventMessage,
  formatMessageTimestampParts,
  type IMMessage,
  type LocaleCode,
  type TranslateFn,
  type UsersById,
} from "@/models/conversations";
import { scionURL } from "@/models/scion";
import styles from "./ConversationEvents.module.css";
import { countEventSources } from "./eventRows";

type ConversationEventsProps = {
  events: readonly IMMessage[];
  locale: LocaleCode;
  t: TranslateFn;
  usersById: UsersById;
  scionRepository?: string;
  inThread?: boolean;
};

export function ConversationEvents({
  events,
  locale,
  t,
  usersById,
  scionRepository,
  inThread,
}: ConversationEventsProps) {
  const [expanded, setExpanded] = useState(false);
  const detailsId = useId();
  const grouped = events.length > 1;

  function renderEvent(message: IMMessage, index: number) {
    const issueChange = message.event?.key === "scion_issue_changed";
    const issue = issueChange || message.event?.key === "scion_issue_mentioned" ? message.event?.title : "";
    const issueURL =
      issue && /^#[1-9]\d*$/.test(issue) && scionRepository
        ? scionURL(scionRepository) + "/issues/" + issue.slice(1)
        : "";
    const time = formatMessageTimestampParts(message.created_at, locale, t);
    return (
      <div key={message.id || index} className={`message-event-row ${grouped ? styles.ruled : ""}`}>
        <div className={styles.text}>
          {(grouped || inThread || issueChange) && time.dateTime && (
            <time dateTime={time.dateTime} title={time.tooltip}>
              {inThread ? time.label : time.shortLabel} ·{" "}
            </time>
          )}
          {formatEventMessage(message, usersById, locale)}
          {issueURL && (
            <span className={styles.link}>
              {" · "}
              <a href={issueURL} target="_blank" rel="noreferrer">
                {t("scionOpenMenu")}
              </a>
            </span>
          )}
        </div>
      </div>
    );
  }

  if (!grouped) return renderEvent(events[0], 0);
  const total = t("eventUpdates.total", { count: events.length });
  const separator = t("eventUpdates.separator");
  const sources = countEventSources(events).map(([source, count]) => t(`eventUpdates.${source}`, { count }));
  return (
    <div className={styles.group}>
      <Button
        variant="linkGray"
        size="sm"
        className={`${styles.ruled} ${styles.toggle}`}
        data-scroll-anchor-toggle
        aria-label={total + sources.join(separator)}
        aria-expanded={expanded}
        aria-controls={detailsId}
        onClick={() => setExpanded((value) => !value)}
      >
        <span className={styles.summary}>
          <span>{total}</span>
          {sources.map((source, index) => (
            <span key={source}>
              {source}
              {index < sources.length - 1 && separator}
            </span>
          ))}
        </span>
        <ChevronDown aria-hidden size={14} />
      </Button>
      <div id={detailsId} hidden={!expanded} className={styles.details}>
        {expanded && events.map(renderEvent)}
      </div>
    </div>
  );
}
