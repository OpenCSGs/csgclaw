import { useId, useRef, type ReactNode } from "react";
import { CornerDownRight, MessageCircle } from "lucide-react";
import { QuoteIcon } from "@/components/business/Icons";
import type { ScionIssue, ScionReviewComment } from "@/api/scionRooms";
import { MessageContent } from "@/components/business/MessageContent";
import { Button } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionActorName } from "@/models/scion";
import { scionCommentThreads } from "@/models/scionCommentThreads";
import { ScionCommentItem } from "./ScionCommentTarget";
import { IssueDate, IssueEvent } from "./ScionIssueMetadata";
import { focusScionComment, type useScionCommentEditor } from "./useScionCommentEditor";
import styles from "./ScionPlan.module.css";
import reviewStyles from "./ScionReviewDetail.module.css";

export function ScionDiscussion({
  comments,
  timeline,
  names,
  target,
  review = false,
  composer,
  form,
  disabled,
  t,
}: {
  comments: ScionReviewComment[];
  timeline?: ScionIssue["timeline"];
  names?: Record<string, string>;
  target?: number;
  review?: boolean;
  composer: ReturnType<typeof useScionCommentEditor>;
  form?: ReactNode;
  disabled: boolean;
  t: TranslateFn;
}) {
  const headingID = useId();
  const list = useRef<HTMLOListElement>(null);
  const { threads, items } = scionCommentThreads(comments);
  const activity = [
    ...(timeline ?? [])
      .filter(({ kind }) => kind !== "created" && kind !== "comment")
      .map((event) => ({ type: "event" as const, at: event.created_at_ms ?? 0, event })),
    ...threads.map((thread) => ({ type: "thread" as const, at: thread[0].created_at_ms ?? 0, thread })),
  ].sort((a, b) => a.at - b.at);
  const activeThread = threads.find((thread) => thread.some(({ id }) => id === composer.reply?.id));

  function jumpTo(id: number) {
    const item = list.current?.querySelector<HTMLElement>(`[data-scion-comment-id="${id}"]`);
    if (item) focusScionComment(item);
  }

  return (
    <>
      <section
        aria-labelledby={review ? undefined : headingID}
        aria-label={review ? t("scionReviewComments") : undefined}
        className={styles.issueComments}
      >
        {!review && <h3 id={headingID}>{t("scionComments")}</h3>}
        {activity.length ? (
          <ol ref={list}>
            {activity.map((item, index) => {
              if (item.type === "event") {
                return (
                  <li key={`event-${item.at}-${index}`} className={styles.issueEvent}>
                    <IssueEvent event={item.event} names={names} t={t} />
                  </li>
                );
              }
              const { thread } = item;
              const root = thread[0];
              return (
                <li key={root.id} className={styles.commentThread}>
                  <ol>
                    {thread.map((comment) => {
                      const author = scionActorName(names, comment.author);
                      const hidden = comment.deleted || comment.minimized;
                      const parent = comment.parentID ? items.get(comment.parentID) : undefined;
                      const excerpt = parent && !parent.deleted && !parent.minimized && (comment.quote || parent.body);
                      const replyTo = review ? root.parent || root.id : comment.id;
                      return (
                        <li key={comment.id}>
                          <span className={styles.commentAvatar} aria-hidden="true">
                            {Array.from(author)[0]?.toUpperCase() || "·"}
                          </span>
                          <ScionCommentItem id={comment.id} target={composer.postedID ?? target}>
                            <div className={styles.commentByline}>
                              <strong>{author}</strong>
                              <span>#{comment.id}</span>
                              <IssueDate value={comment.created_at_ms} />
                              {comment.resolved && <span className={styles.verified}>{t("scionReviewResolved")}</span>}
                              {form && !hidden && (
                                <div className={styles.commentTools}>
                                  {review && (
                                    <Button
                                      size="sm"
                                      variant="tertiaryGray"
                                      aria-label={t("scionReviewReply", { name: author })}
                                      disabled={disabled}
                                      onClick={(event) =>
                                        composer.startReply({ ...comment, replyTo, quote: false }, event.currentTarget)
                                      }
                                    >
                                      <MessageCircle size={14} aria-hidden="true" />
                                      {t("scionReplyAction")}
                                    </Button>
                                  )}
                                  <Button
                                    size="sm"
                                    variant="tertiaryGray"
                                    aria-label={t("scionQuoteReply", { name: author })}
                                    disabled={disabled}
                                    onClick={(event) =>
                                      composer.startReply({ ...comment, replyTo, quote: review }, event.currentTarget)
                                    }
                                  >
                                    <QuoteIcon size={14} aria-hidden="true" />
                                    {t(review ? "scionQuoteAction" : "scionQuoteReplyAction")}
                                  </Button>
                                </div>
                              )}
                            </div>
                            {comment.path && (
                              <div className={reviewStyles.location}>
                                {comment.path}
                                {comment.line ? ":" + comment.line : ""}{" "}
                                {!!comment.revision && " · " + t("scionReviewVersion", { n: comment.revision })}
                              </div>
                            )}
                            {parent && !hidden && (
                              <Button
                                variant="linkGray"
                                size="sm"
                                className={styles.commentReference}
                                onClick={() => jumpTo(parent.id)}
                              >
                                <CornerDownRight size={14} aria-hidden="true" />
                                <span>
                                  {t("scionReviewReply", { name: scionActorName(names, parent.author) })} #{parent.id}
                                </span>
                                {excerpt && <span className={styles.commentExcerpt}>{excerpt}</span>}
                              </Button>
                            )}
                            {!parent && !!comment.parentID && (
                              <span className={styles.meta}>{t("scionReviewThread", { n: comment.parentID })}</span>
                            )}
                            {hidden ? (
                              <span className={styles.meta}>
                                {t(comment.deleted ? "scionReviewDeleted" : "scionReviewHidden")}
                              </span>
                            ) : (
                              <MessageContent content={comment.body} t={t} />
                            )}
                          </ScionCommentItem>
                        </li>
                      );
                    })}
                  </ol>
                  {thread === activeThread && form}
                </li>
              );
            })}
          </ol>
        ) : (
          <p className={styles.meta}>{t("scionNoComments")}</p>
        )}
      </section>
      {!activeThread && form}
      {composer.send.isSuccess && (
        <p role="status">{t(composer.send.data.notice_failed ? "scionCommentNoticeFailed" : "scionCommentPosted")}</p>
      )}
    </>
  );
}
