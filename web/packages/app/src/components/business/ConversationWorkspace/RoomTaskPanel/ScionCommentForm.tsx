import type { ReactNode } from "react";
import { MentionPicker } from "@/components/business/ConversationPane/MentionPicker";
import { Button, Field, InlineError, SegmentedControl, TextArea } from "@/components/ui";
import { MessageContent } from "@/components/business/MessageContent";
import type { IMUser, TranslateFn } from "@/models/conversations";
import { scionActorName } from "@/models/scion";
import { quoteScionComment } from "@/models/scionCommentThreads";
import { localizeAPIError } from "@/shared/i18n";
import type { useScionCommentEditor } from "./useScionCommentEditor";
import styles from "./ScionPlan.module.css";

const maxCommentBytes = 64 * 1024;

export function ScionCommentForm({
  composer,
  agents,
  actorNames,
  disabled,
  review = false,
  t,
  actions,
  error,
}: {
  composer: ReturnType<typeof useScionCommentEditor>;
  agents: IMUser[];
  actorNames?: Record<string, string>;
  disabled: boolean;
  review?: boolean;
  t: TranslateFn;
  actions?: ReactNode;
  error?: ReactNode;
}) {
  const {
    send,
    mode,
    setMode,
    draft,
    setDraft,
    reply,
    cancelReply,
    editor,
    setMention,
    candidates,
    active,
    chooseAgent,
    syncMention,
    editorKeys,
    submit,
  } = composer;
  const body = (reply?.quote ? quoteScionComment(reply) : "") + draft.trim();
  const tooLong = new TextEncoder().encode(body).length > maxCommentBytes;
  const canPost = !!draft.trim() && !tooLong && !disabled && !send.isPending;
  return (
    <form
      className={reply ? styles.inlineReply : styles.commentForm}
      onSubmit={(event) => {
        event.preventDefault();
        if (canPost) submit(body);
      }}
    >
      {!reply && <h3 className={styles.commentHeading}>{t("scionAddComment")}</h3>}
      <div className={styles.commentCard}>
        <div className={styles.commentHeader}>
          <SegmentedControl
            className={styles.commentTabs}
            variant="text"
            size="sm"
            label={t("scionWriteComment")}
            value={mode}
            onChange={(next) => {
              setMention(undefined);
              setMode(next === "preview" ? "preview" : "write");
            }}
            options={[
              { value: "write", label: t("scionCommentWriteTab") },
              { value: "preview", label: t("workspacePreviewPreviewTab") },
            ]}
          />
        </div>
        {reply && (
          <div className={styles.replyPreview}>
            <div>
              <strong>
                {t(review && !reply.quote ? "scionReviewReply" : "scionReplyingTo", {
                  name: scionActorName(actorNames, reply.author),
                })}
              </strong>
              <span> #{reply.id}</span>
              <p>{reply.body}</p>
            </div>
          </div>
        )}
        <div className={styles.issueComposer} hidden={mode !== "write"}>
          {candidates.length > 0 && (
            <MentionPicker
              users={candidates}
              activeIndex={active}
              onSelect={chooseAgent}
              t={t}
              className={styles.issueMentionList}
            />
          )}
          <Field
            error={tooLong ? t("scionCommentTooLong") : undefined}
            hint={agents.length ? t("scionCommentMentionHint") : undefined}
          >
            <TextArea
              ref={editor}
              className={styles.commentInput}
              rows={reply ? 3 : 4}
              aria-label={t("scionWriteComment")}
              placeholder={t("scionCommentPlaceholder")}
              value={draft}
              readOnly={send.isPending}
              onSelect={(event) => syncMention(event.currentTarget)}
              onKeyDown={editorKeys}
              onChange={(event) => {
                setDraft(event.currentTarget.value);
                syncMention(event.currentTarget);
                if (send.isSuccess || send.isError) send.reset();
              }}
            />
          </Field>
        </div>
        {mode === "preview" && (
          <div className={styles.commentPreview}>
            {draft.trim() ? <MessageContent content={body} t={t} /> : <p>{t("scionCommentPreviewEmpty")}</p>}
          </div>
        )}
      </div>
      <div className={styles.commentActions}>
        {reply ? (
          <Button type="button" size="sm" variant="tertiaryGray" disabled={send.isPending} onClick={cancelReply}>
            {t("cancel")}
          </Button>
        ) : (
          actions
        )}
        <Button
          type="submit"
          size="sm"
          variant="primary"
          className={styles.postComment}
          disabled={!canPost}
          loading={send.isPending}
        >
          {t(send.isPending ? "scionPostingComment" : "scionPostComment")}
        </Button>
      </div>
      {send.isError && (
        <InlineError role="alert">{localizeAPIError(send.error, t, t("scionCommentFailed"))}</InlineError>
      )}
      {!reply && error}
    </form>
  );
}
