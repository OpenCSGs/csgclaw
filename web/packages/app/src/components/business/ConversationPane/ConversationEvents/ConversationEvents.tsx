import { useId, useState } from "react";
import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { ScionIssueDetail, ScionReviewDetail } from "@/components/business/ConversationWorkspace/RoomTaskPanel";
import { Button } from "@/components/ui";
import {
  formatEventMessage,
  formatMessageTimestampParts,
  scionCommentEvent,
  type IMConversation,
  type IMMessage,
  type LocaleCode,
  type TranslateFn,
  type UsersById,
} from "@/models/conversations";
import { scionMentionableAgents, scionURL } from "@/models/scion";
import styles from "./ConversationEvents.module.css";
import { countEventSources } from "./eventRows";

type ConversationEventsProps = {
  events: readonly IMMessage[];
  locale: LocaleCode;
  t: TranslateFn;
  usersById: UsersById;
  scionRoom?: IMConversation;
  currentUserID?: string;
  renderThreadAction?: (message: IMMessage) => ReactNode;
  inThread?: boolean;
};

export function ConversationEvents({
  events,
  locale,
  t,
  usersById,
  scionRoom,
  currentUserID,
  renderThreadAction,
  inThread,
}: ConversationEventsProps) {
  const [expanded, setExpanded] = useState(false);
  const [selection, setSelection] = useState<{
    number: number;
    title: string;
    trigger: HTMLButtonElement;
    review: boolean;
    commentID?: number;
  }>();
  const detailsId = useId();
  const grouped = events.length > 1;

  function renderEvent(message: IMMessage, index: number) {
    const issueChange = message.event?.key === "scion_issue_changed";
    const comment = scionCommentEvent(message);
    const review = !!comment?.review;
    const reference = issueChange || comment ? message.event?.title : "";
    const number = reference && /^#[1-9]\d*$/.test(reference) ? Number(reference.slice(1)) : undefined;
    const time = formatMessageTimestampParts(message.created_at, locale, t);
    const text = formatEventMessage(message, usersById, locale);
    return (
      <div key={message.id || index} className={`message-event-row ${grouped ? styles.ruled : ""}`}>
        <div className={styles.text}>
          <span className={styles.eventSummary} title={text}>
            {(grouped || inThread || issueChange || comment?.commentID) && time.dateTime && (
              <time dateTime={time.dateTime} title={time.tooltip}>
                {inThread ? time.label : time.shortLabel} ·{" "}
              </time>
            )}
            {text}
          </span>
          {scionRoom?.scion_repository && number !== undefined && Number.isSafeInteger(number) && (
            <span className={styles.link}>
              {" · "}
              <Button
                variant="linkColor"
                size="sm"
                aria-haspopup="dialog"
                aria-label={
                  comment?.commentID
                    ? t("scionViewCommentFor", {
                        object: t(review ? "scionReviews" : "scionIssues"),
                        number,
                        comment: comment.commentID,
                      })
                    : t("taskEntryView") + " #" + number
                }
                onClick={(event) =>
                  setSelection({
                    number,
                    review,
                    commentID: comment?.commentID,
                    title:
                      typeof message.metadata?.issue_title === "string"
                        ? message.metadata.issue_title
                        : t(review ? "scionReviews" : "scionIssues"),
                    trigger: event.currentTarget,
                  })
                }
              >
                {t(comment?.commentID ? "scionViewComment" : "taskEntryView")}
              </Button>
              {renderThreadAction?.(message)}
            </span>
          )}
        </div>
      </div>
    );
  }

  const detail =
    selection &&
    scionRoom?.scion_repository &&
    (selection.review ? (
      <ScionReviewDetail
        commentID={selection.commentID}
        room={scionRoom}
        trigger={selection.trigger}
        review={selection}
        agents={scionMentionableAgents(scionRoom, usersById, currentUserID)}
        t={t}
        onClose={() => setSelection(undefined)}
      />
    ) : (
      <ScionIssueDetail
        commentID={selection.commentID}
        room={scionRoom.id}
        repository={scionRoom.scion_repository}
        trigger={selection.trigger}
        issue={selection}
        flow={scionRoom.flow}
        url={scionURL(scionRoom.scion_repository)}
        agents={scionMentionableAgents(scionRoom, usersById, currentUserID)}
        canComment={!scionRoom.archived}
        t={t}
        onClose={() => setSelection(undefined)}
      />
    ));

  if (!grouped)
    return (
      <>
        {renderEvent(events[0], 0)}
        {detail}
      </>
    );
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
      {detail}
    </div>
  );
}
