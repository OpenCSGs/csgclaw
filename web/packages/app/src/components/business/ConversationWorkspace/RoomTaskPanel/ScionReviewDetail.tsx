import { useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, GitBranch, RefreshCw } from "lucide-react";
import {
  postScionReviewComment,
  scionReview,
  type ScionReviewDetail as Review,
  type ScionReviewSummary,
} from "@/api/scionRooms";
import { MessageContent } from "@/components/business/MessageContent";
import {
  Button,
  StatusBadge,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  IconButton,
  LinkButton,
  SegmentedControl,
} from "@/components/ui";
import type { IMConversation, IMUser, TranslateFn } from "@/models/conversations";
import { scionActorName, scionURL, reviewStatus } from "@/models/scion";
import { ScionCommentForm } from "./ScionCommentForm";
import { ScionDiscussion } from "./ScionDiscussion";
import { ScionReviewFiles } from "./ScionReviewFiles";
import { MissingScionComment } from "./ScionCommentTarget";
import { useScionCommentEditor } from "./useScionCommentEditor";
import { IssueDate } from "./ScionIssueMetadata";
import styles from "./ScionPlan.module.css";
import reviewStyles from "./ScionReviewDetail.module.css";

const checkLabels: Record<string, string> = {
  pending: "scionReviewCheckPending",
  running: "scionReviewCheckRunning",
  success: "scionReviewCheckSuccess",
  failure: "scionReviewCheckFailure",
  error: "scionReviewCheckFailure",
  skipped: "scionReviewCheckSkipped",
  canceled: "scionReviewCheckCanceled",
};

export function ScionReviewStatus({ review, t }: { review: ScionReviewSummary; t: TranslateFn }) {
  const tone =
    review.state === "landed"
      ? "positive"
      : review.state === "closed" || review.draft
        ? "neutral"
        : review.approved
          ? "positive"
          : "primary";
  return (
    <StatusBadge className={reviewStyles.status} kind="compact" tone={tone}>
      {review.state === "open" && !review.draft && !review.approved ? t("scionReviewReady") : reviewStatus(review, t)}
    </StatusBadge>
  );
}

export function ScionReviewDetail({
  room,
  review,
  commentID,
  trigger,
  agents,
  t,
  onClose,
}: {
  room: IMConversation;
  review: Pick<ScionReviewSummary, "number" | "title">;
  commentID?: number;
  trigger: HTMLButtonElement;
  agents: IMUser[];
  t: TranslateFn;
  onClose: () => void;
}) {
  const [tab, setTab] = useState("discussion");
  const heading = useRef<HTMLHeadingElement>(null);
  const client = useQueryClient();
  const repo = room.scion_repository ?? "";
  const queryKey = ["scion-review", room.id, repo, review.number];
  const details = useQuery({
    queryKey,
    queryFn: ({ signal }) => scionReview(room.id, review.number, signal),
    retry: false,
    refetchInterval: 15000,
  });
  const data = details.data;
  const comments = data?.comments ?? [];
  const actorNames = data?.actor_display_names;
  const canComment = !room.archived && !data?.locked;
  const composer = useScionCommentEditor({
    agents,
    post: ({ body, ids, replyTo }) => postScionReviewComment(room.id, review.number, body, ids, replyTo),
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    onSuccess: (comment, input) => {
      client.setQueryData<Review>(queryKey, (current) => {
        if (!current || current.comments?.some(({ id }) => id === comment.id)) return current;
        return { ...current, comments: [...(current.comments ?? []), { ...comment, parent: input.replyTo }] };
      });
      void client.invalidateQueries({ queryKey: ["scion-reviews", room.id] });
    },
    onError: () => void details.refetch(),
  });
  const busy = composer.send.isPending;
  const checks = data?.checks_state && Object.hasOwn(checkLabels, data.checks_state) && checkLabels[data.checks_state];
  const url = scionURL(repo) + "/reviews/" + review.number;
  return (
    <DialogRoot open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent
        scrollBody
        className={tab === "files" ? styles.issueModal + " " + reviewStyles.filesModal : styles.issueModal}
        overlayClassName={styles.issueOverlay}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          heading.current?.focus({ preventScroll: true });
        }}
        onCloseAutoFocus={(event) => {
          if (trigger.isConnected) {
            event.preventDefault();
            trigger.focus({ preventScroll: true });
          }
        }}
        onEscapeKeyDown={composer.onEscapeKeyDown}
      >
        <DialogHeader className={styles.issueModalHeader}>
          <div className={styles.issueDetailHeading}>
            <DialogTitle ref={heading} tabIndex={-1}>
              {data?.title ?? review.title}{" "}
              <span aria-hidden="true" className={styles.titleNumber}>
                #{review.number}
              </span>
            </DialogTitle>
            <DialogDescription className={styles.issueTitleMeta}>
              {data && <ScionReviewStatus review={data} t={t} />}
              <span>{repo}</span>
              {data && (
                <span>
                  {t("scionReviewVersion", { n: data.revision })} · {data.head.slice(0, 8)}
                </span>
              )}
            </DialogDescription>
          </div>
          <div className={reviewStyles.dialogActions}>
            <IconButton
              size="sm"
              variant="tertiaryGray"
              icon={<RefreshCw size={16} />}
              label={t("scionRefresh")}
              disabled={busy || details.isFetching}
              onClick={() => void details.refetch()}
            />
            <LinkButton
              href={url}
              target="_blank"
              rel="noreferrer"
              size="sm"
              variant="tertiaryGray"
              aria-label={t("scionOpenMenu")}
              title={t("scionOpenMenu")}
            >
              <ExternalLink size={16} aria-hidden="true" />
            </LinkButton>
            <DialogCloseButton
              variant="tertiaryGray"
              size="sm"
              iconOnly
              iconSize={16}
              label={t("close")}
              disabled={busy}
            />
          </div>
        </DialogHeader>
        <DialogBody className={styles.issueModalBody}>
          {tab === "discussion" &&
            commentID &&
            data &&
            !details.isFetching &&
            !details.isError &&
            !comments.some(({ id }) => id === commentID) && (
              <MissingScionComment id={commentID} retry={() => void details.refetch()} t={t} />
            )}
          {details.isError && <ReviewError retry={() => void details.refetch()} t={t} />}
          {details.isLoading && <p role="status">{t("scionWorking")}</p>}
          {data && (
            <div className={reviewStyles.content} data-files={tab === "files"}>
              <div className={reviewStyles.overview}>
                <div className={reviewStyles.branches}>
                  <GitBranch size={16} aria-hidden="true" />
                  <span>
                    {data.source_repo && data.source_repo + " · "}
                    {data.source_branch || data.head.slice(0, 8)}
                  </span>
                  <span>→</span>
                  <span>{data.target}</span>
                </div>
                <div className={styles.issueMeta}>
                  <span>{scionActorName(actorNames, data.author)}</span>
                  <IssueDate value={data.updated_at_ms} />
                  {checks && (
                    <span>
                      {t("scionReviewChecks")} · {t(checks)}
                    </span>
                  )}
                  {!!data.requested_reviewers?.length && (
                    <span>
                      {t("scionReviewReviewers")} ·{" "}
                      {data.requested_reviewers.map((name) => scionActorName(actorNames, name)).join(", ")}
                    </span>
                  )}
                </div>
              </div>
              <SegmentedControl
                size="sm"
                label={t("scionReviews")}
                value={tab}
                onChange={setTab}
                options={[
                  { value: "discussion", label: t("scionReviewComments") + " (" + comments.length + ")" },
                  { value: "files", label: t("scionReviewFiles") },
                ]}
              />
              {tab === "files" ? (
                <ScionReviewFiles
                  key={data.revision}
                  room={room.id}
                  review={data}
                  onComment={(id) => {
                    composer.showComment(id);
                    setTab("discussion");
                  }}
                  t={t}
                />
              ) : (
                <>
                  {data.description && (
                    <article className={reviewStyles.description}>
                      <MessageContent content={data.description} t={t} />
                    </article>
                  )}
                  <ScionDiscussion
                    review
                    comments={comments}
                    names={actorNames}
                    target={commentID}
                    composer={composer}
                    disabled={busy || details.isError}
                    t={t}
                    form={
                      canComment && (
                        <ScionCommentForm
                          review
                          composer={composer}
                          agents={agents}
                          actorNames={actorNames}
                          disabled={busy || details.isError}
                          t={t}
                        />
                      )
                    }
                  />
                  {data.locked && <p className={styles.note}>{t("scionReviewLocked")}</p>}
                </>
              )}
            </div>
          )}
        </DialogBody>
      </DialogContent>
    </DialogRoot>
  );
}

function ReviewError({ retry, t }: { retry: () => void; t: TranslateFn }) {
  return (
    <div className={styles.actions} role="alert">
      {t("scionReviewLoadFailed")}
      <Button size="sm" variant="secondaryGray" onClick={retry}>
        {t("retry")}
      </Button>
    </div>
  );
}
