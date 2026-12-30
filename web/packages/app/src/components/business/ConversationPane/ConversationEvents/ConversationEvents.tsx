import { useId, useState } from "react";
import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { ScionIssueDetail, ScionReviewDetail } from "@/components/business/ConversationWorkspace/RoomTaskPanel";
import { Button } from "@/components/ui";
import {
  formatEventMessage,
  formatMessageTimestampParts,
  type IMConversation,
  type IMMessage,
  type LocaleCode,
  type TranslateFn,
  type UsersById,
} from "@/models/conversations";
import { scionMentionableAgents, scionURL } from "@/models/scion";
import styles from "./ConversationEvents.module.css";
import { collaborationEvent } from "./eventPresentation";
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
    const item = collaborationEvent(message, usersById, t);
    const link = item?.link;
    const number = link?.number;
    const time = formatMessageTimestampParts(message.created_at, locale, t);
    const text = item?.summary || formatEventMessage(message, usersById, locale);
    const tooltip = [item && time.tooltip, item?.tooltip || text].filter(Boolean).join(" · ");
    return (
      <div key={message.id || index} className={`message-event-row ${grouped || item ? styles.ruled : ""}`}>
        <div className={styles.text} data-addressed={!!message.event?.target_ids?.length}>
          {(grouped || inThread || item) && time.dateTime && (
            <time dateTime={time.dateTime} title={time.tooltip}>
              {inThread ? time.label : time.shortLabel} ·
            </time>
          )}
          <span className={styles.sentence} title={tooltip}>
            <span className={styles.summary}>{text}</span>
            {item?.preview && (
              <span className={styles.quote}>
                {t("collaboration.openQuote")}
                <span>{item.preview}</span>
                {t("collaboration.closeQuote")}
              </span>
            )}
          </span>
          {scionRoom?.scion_repository && link && number !== undefined && (
            <>
              <span aria-hidden>·</span>
              <Button
                variant="linkColor"
                size="sm"
                aria-haspopup="dialog"
                aria-label={
                  link.commentID
                    ? t("scionViewCommentFor", { object: link.object, number, comment: link.commentID })
                    : t("collaboration.view", { object: link.object, number })
                }
                onClick={(event) => setSelection({ ...link, number, trigger: event.currentTarget })}
              >
                {t("taskEntryView")}
              </Button>
            </>
          )}
          {item && renderThreadAction?.(message)}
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

  if (!events.length) return null;
  if (!grouped)
    return (
      <>
        {renderEvent(events[0], 0)}
        {detail}
      </>
    );

  const count = events.length;
  const collaboration = events.some((message) => message.event?.key?.startsWith("scion_"));
  const preview = !expanded && collaborationEvent(events[count - 1], usersById, t)?.summary;
  const total = collaboration
    ? t("collaboration.count", { count })
    : t("eventUpdates.total", { count }) +
      countEventSources(events)
        .map(([source, count]) => t(`eventUpdates.${source}`, { count }))
        .join(t("eventUpdates.separator"));
  const summary = preview ? total + " · " + preview : total;
  return (
    <div className={styles.group}>
      <Button
        variant="linkGray"
        size="sm"
        className={`${styles.ruled} ${styles.toggle}`}
        data-scroll-anchor-toggle
        title={summary}
        aria-expanded={expanded}
        aria-controls={detailsId}
        onClick={() => setExpanded((value) => !value)}
      >
        <span className={styles.summary}>{summary}</span>
        <ChevronDown aria-hidden size={14} />
      </Button>
      <div id={detailsId} hidden={!expanded} className={styles.details}>
        {expanded && events.map(renderEvent)}
      </div>
      {detail}
    </div>
  );
}
