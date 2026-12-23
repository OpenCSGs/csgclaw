import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, CircleCheck, CircleSlash, ExternalLink, Pencil, Quote, X } from "lucide-react";
import {
  postScionIssueComment,
  scionIssue,
  updateScionIssue,
  type ScionCloseReason,
  type ScionComment,
  type ScionIssue,
  type ScionIssueUpdate,
} from "@/api/scionRooms";
import { resolveRequestPath } from "@/api/client";
import { MentionPicker } from "@/components/business/ConversationPane/MentionPicker";
import type { MentionPickerUser } from "@/components/business/ConversationPane/types";
import {
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  Field,
  IconButton,
  InlineError,
  LinkButton,
  SegmentedControl,
  TextArea,
  TextInput,
} from "@/components/ui";
import { MessageContent } from "@/components/business/MessageContent";
import {
  getMentionCandidates,
  indexComposerMentionNames,
  mentionQueryBeforeCursor,
  mentionTokenSeparator,
  splitTextSegmentByMentions,
} from "@/models/composer";
import type { IMUser, TranslateFn } from "@/models/conversations";
import { scionActorName, scionCloseReasonLabel } from "@/models/scion";
import type { CollaborationFlow } from "@/models/scionFlow";
import { localizeAPIError } from "@/shared/i18n";
import { IssueProperties, IssueEvent, IssueDate } from "./ScionIssueMetadata";
import styles from "./ScionPlan.module.css";

const maxCommentBytes = 64 * 1024;

export function ScionIssueDetail({
  room,
  repository,
  trigger,
  issue,
  flow,
  url,
  agents = [],
  canComment = true,
  t,
  onClose,
}: {
  room: string;
  repository: string;
  trigger: HTMLButtonElement;
  issue: Pick<ScionIssue, "number" | "title"> & Partial<Pick<ScionIssue, "state" | "close_reason">>;
  flow?: CollaborationFlow;
  url: string;
  agents?: IMUser[];
  canComment?: boolean;
  t: TranslateFn;
  onClose: () => void;
}) {
  const [mode, setMode] = useState<"write" | "preview">("write");
  const [draft, setDraft] = useState("");
  const [reply, setReply] = useState<ScionComment>();
  const [closeReason, setCloseReason] = useState<ScionCloseReason>("completed");
  const [edit, setEdit] = useState<{ title: string; body: string }>();
  const heading = useRef<HTMLHeadingElement>(null);
  const [mention, setMention] = useState<{ start: number; end: number; query: string }>();
  const [active, setActive] = useState(0);
  const editor = useRef<HTMLTextAreaElement>(null);
  const pendingCaret = useRef<number | null>(null);
  useLayoutEffect(() => {
    const caret = pendingCaret.current;
    if (caret === null) return;
    pendingCaret.current = null;
    editor.current?.focus();
    editor.current?.setSelectionRange(caret, caret);
  }, [draft]);
  const commentsHeadingID = useId();
  const client = useQueryClient();
  const queryKey = ["scion-issue", room, issue.number];
  const details = useQuery({
    queryKey,
    queryFn: ({ signal }) => scionIssue(room, issue.number, signal),
    retry: false,
  });
  const names = indexComposerMentionNames(agents);
  for (const agent of agents) names.set(agent.id.toLowerCase(), { id: agent.id, name: agent.id });
  const candidates = mention ? (getMentionCandidates(agents, mention.query) as MentionPickerUser[]) : [];
  const mentionIDs = [
    ...new Set(
      splitTextSegmentByMentions(draft, names).flatMap((item) => (item.type === "mention" ? [item.userId] : [])),
    ),
  ];
  const send = useMutation({
    mutationFn: ({ body, ids, replyTo }: { body: string; ids: string[]; replyTo?: number }) =>
      replyTo
        ? postScionIssueComment(room, issue.number, body, ids, replyTo)
        : ids.length
          ? postScionIssueComment(room, issue.number, body, ids)
          : postScionIssueComment(room, issue.number, body),
    retry: false,
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    onSuccess: (comment, variables) => {
      client.setQueryData<ScionIssue>(queryKey, (current) =>
        current && !current.comment_list?.some(({ id }) => comment.id === id)
          ? {
              ...current,
              linked_to_room: current.linked_to_room || (variables.ids.length > 0 && !comment.notice_failed),
              comment_list: [...(current.comment_list ?? []), comment],
            }
          : current,
      );
      setMode("write");
      setDraft("");
      setReply(undefined);
      setMention(undefined);
      void client.invalidateQueries({ queryKey: ["scion-graph", room] });
    },
    onError: () => void details.refetch(),
  });
  const data = details.data;
  const shownIssue = data ?? issue;
  const awaitingApproval = flow?.stages.some((stage) => stage.issue === issue.number && stage.status === "review");
  const activity = [
    ...(data?.timeline ?? [])
      .filter(({ kind }) => kind !== "created" && kind !== "comment")
      .map((event) => ({ type: "event" as const, at: event.created_at_ms ?? 0, event })),
    ...(data?.comment_list ?? []).map((comment) => ({
      type: "comment" as const,
      at: comment.created_at_ms ?? 0,
      comment,
    })),
  ].sort((left, right) => left.at - right.at);
  const update = useMutation({
    mutationFn: (changes: ScionIssueUpdate) => updateScionIssue(room, issue.number, changes),
    retry: false,
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    onSuccess: (updated, changes) => {
      client.setQueryData<ScionIssue>(queryKey, (current) =>
        current
          ? {
              ...current,
              ...updated,
              body: "body" in changes ? (updated.body ?? "") : current.body,
              close_reason: updated.close_reason,
              closed_at_ms: updated.closed_at_ms,
              closed_by: updated.closed_by,
              claim: updated.claim,
              submission: updated.submission,
              test_status: updated.test_status,
              actor_display_names: { ...current.actor_display_names, ...updated.actor_display_names },
            }
          : updated,
      );
      if ("title" in changes || "body" in changes) setEdit(undefined);
      void client.invalidateQueries({ queryKey: ["scion-graph", room] });
      void client.invalidateQueries({ queryKey: ["scion-board", room] });
      void client.invalidateQueries({ queryKey: ["scion-flow", room] });
      void details.refetch();
    },
    onError: () => void details.refetch(),
  });
  const busy = send.isPending || update.isPending;
  const canEdit = canComment && !!data && data.permissions?.edit !== false;
  const canTriage = canComment && !!data && data.permissions?.write !== false;
  const body = draft.trim();
  const tooLong = new TextEncoder().encode(body).length > maxCommentBytes;
  const canPost = canComment && !!data && !!body && !tooLong && !busy && !details.isFetching && !details.isError;
  const titleInvalid = !!edit && new TextEncoder().encode(edit.title.trim()).length > 256;

  function syncMention(input: HTMLTextAreaElement) {
    const end = input.selectionStart;
    const query = mentionQueryBeforeCursor(input.value.slice(0, end));
    setMention(
      query !== null && end === input.selectionEnd ? { start: end - 1 - query.length, end, query } : undefined,
    );
    setActive(0);
  }

  function chooseAgent(agent: MentionPickerUser) {
    if (!mention || send.isPending) return;
    const name = agent.display_name || agent.name || agent.id;
    const label = names.get(name.toLowerCase())?.id === agent.id ? name : agent.id;
    const token = mentionTokenSeparator(draft.slice(0, mention.start)) + "@" + label + " ";
    const caret = mention.start + token.length;
    pendingCaret.current = caret;
    setDraft(draft.slice(0, mention.start) + token + draft.slice(mention.end));
    setMention(undefined);
  }

  function editorKeys(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (!candidates.length || event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.key === "Escape") {
      event.stopPropagation();
      setMention(undefined);
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const direction = event.key === "ArrowDown" ? 1 : -1;
      setActive((index) => (index + direction + candidates.length) % candidates.length);
    } else if (event.key === "Enter") {
      event.preventDefault();
      chooseAgent(candidates[active] ?? candidates[0]);
    }
  }

  return (
    <DialogRoot open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent
        scrollBody
        className={styles.issueModal}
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
        onEscapeKeyDown={(event) => {
          if (mention) {
            event.preventDefault();
            setMention(undefined);
          }
        }}
      >
        <DialogHeader className={styles.issueModalHeader}>
          <div className={styles.issueDetailHeading}>
            <DialogTitle ref={heading} tabIndex={-1}>
              {shownIssue.title}{" "}
              <span className={styles.titleNumber} aria-hidden="true">
                #{issue.number}
              </span>
            </DialogTitle>
            <DialogDescription className={styles.issueTitleMeta}>
              {shownIssue.state && (
                <span className={styles.status} data-state={shownIssue.state === "closed" ? "completed" : undefined}>
                  {shownIssue.state === "closed" && shownIssue.close_reason
                    ? scionCloseReasonLabel(shownIssue.close_reason, t)
                    : t(shownIssue.state === "closed" ? "scionClosed" : "scionOpen")}
                </span>
              )}
              <span>{repository}</span>
              {data?.awaiting_independent_review && <span>{t("scionIssueIndependentReview")}</span>}
            </DialogDescription>
          </div>
          <div className={styles.issueModalActions}>
            {canEdit && data && (
              <IconButton
                icon={<Pencil size={16} />}
                label={t("scionIssueEdit")}
                title={t("scionIssueEdit")}
                size="sm"
                variant="tertiaryGray"
                disabled={busy || !!edit}
                onClick={() => {
                  update.reset();
                  setEdit({ title: data.title, body: data.body ?? "" });
                }}
              />
            )}
            <LinkButton
              href={url + "/issues/" + issue.number}
              target="_blank"
              rel="noreferrer"
              size="sm"
              variant="tertiaryGray"
              aria-label={t("scionOpenMenu")}
              title={t("scionOpenMenu")}
            >
              <ExternalLink size={16} aria-hidden="true" />
            </LinkButton>
            <DialogCloseButton label={t("close")} disabled={busy} />
          </div>
        </DialogHeader>
        <DialogBody className={styles.issueModalBody}>
          {details.isError && (
            <div className={styles.actions}>
              <InlineError role="alert">{t("scionIssueLoadFailed")}</InlineError>
              <Button variant="secondaryGray" size="sm" onClick={() => void details.refetch()}>
                {t("retry")}
              </Button>
            </div>
          )}
          {update.isError && (!update.variables || !("state" in update.variables)) && (
            <InlineError role="alert">{localizeAPIError(update.error, t, t("scionIssueUpdateFailed"))}</InlineError>
          )}
          {awaitingApproval && (
            <div className={styles.issueFlowApproval} role="status">
              <strong>{t("scionIssueFlowApprovalPending")}</strong>
              <span>
                {t("scionIssueFlowApprovalHint", {
                  flow: t("flowTab"),
                  section: t("flowAwaitingYou"),
                  approve: t("flowApprove"),
                })}
              </span>
            </div>
          )}
          {data && (
            <div className={styles.issueDetailGrid}>
              <div className={styles.issueDetails}>
                <div className={styles.descriptionRow}>
                  <span className={styles.commentAvatar} aria-hidden="true">
                    {Array.from(scionActorName(data.actor_display_names, data.author ?? ""))[0]?.toUpperCase() || "·"}
                  </span>
                  <article className={styles.issueDescription}>
                    {data.author && (
                      <div className={styles.commentByline}>
                        <strong>{scionActorName(data.actor_display_names, data.author)}</strong>
                        <IssueDate value={data.created_at_ms} />
                      </div>
                    )}
                    {edit && canEdit ? (
                      <form
                        className={styles.issueEditForm}
                        onSubmit={(event) => {
                          event.preventDefault();
                          if (busy || titleInvalid || !edit.title.trim()) return;
                          update.mutate({
                            ...(edit.title.trim() !== data.title ? { title: edit.title.trim() } : {}),
                            ...(edit.body !== (data.body ?? "") ? { body: edit.body } : {}),
                          });
                        }}
                      >
                        <Field
                          label={t("scionIssueTitle")}
                          error={titleInvalid ? t("scionIssueTitleTooLong") : undefined}
                        >
                          <TextInput
                            value={edit.title}
                            onChange={(event) => setEdit({ ...edit, title: event.currentTarget.value })}
                            disabled={busy}
                          />
                        </Field>
                        <Field label={t("scionIssueDescription")}>
                          <TextArea
                            rows={4}
                            value={edit.body}
                            onChange={(event) => setEdit({ ...edit, body: event.currentTarget.value })}
                            readOnly={busy}
                          />
                        </Field>
                        <div className={styles.commentActions}>
                          <Button
                            type="button"
                            size="sm"
                            variant="tertiaryGray"
                            disabled={busy}
                            onClick={() => {
                              setEdit(undefined);
                              update.reset();
                            }}
                          >
                            {t("cancel")}
                          </Button>
                          <Button
                            type="submit"
                            size="sm"
                            disabled={
                              busy ||
                              titleInvalid ||
                              !edit.title.trim() ||
                              (edit.title.trim() === data.title && edit.body === (data.body ?? ""))
                            }
                          >
                            {t("save")}
                          </Button>
                        </div>
                      </form>
                    ) : (
                      <MessageContent content={data.body || t("scionNoIssueBody")} t={t} />
                    )}
                    {!!data.workspace_attachments?.length && (
                      <section className={styles.issueAcceptance}>
                        <h3>{t("attachments")}</h3>
                        <ul>
                          {data.workspace_attachments.map((file) => (
                            <li key={file.id}>
                              <a download={file.name} href={resolveRequestPath(file.download_url)}>
                                {file.name}
                              </a>
                            </li>
                          ))}
                        </ul>
                      </section>
                    )}
                    {data.acceptance && (
                      <section className={styles.issueAcceptance}>
                        <h3>{t("scionIssueAcceptance")}</h3>
                        <MessageContent content={data.acceptance} t={t} />
                      </section>
                    )}
                  </article>
                </div>
                {data.blocked_triage && <p className={styles.note}>{t("scionIssueNeedsTriage")}</p>}
                <section aria-labelledby={commentsHeadingID} className={styles.issueComments}>
                  <h3 id={commentsHeadingID}>{t("scionComments")}</h3>
                  {activity.length ? (
                    <ol>
                      {activity.map((item, index) => {
                        if (item.type === "event") {
                          return (
                            <li key={`event-${item.at}-${index}`} className={styles.issueEvent}>
                              <IssueEvent event={item.event} names={data.actor_display_names} t={t} />
                            </li>
                          );
                        }
                        const { comment } = item;
                        const author = scionActorName(data.actor_display_names, comment.author);
                        return (
                          <li key={`comment-${comment.id}`}>
                            <span className={styles.commentAvatar} aria-hidden="true">
                              {Array.from(author)[0]?.toUpperCase() || "·"}
                            </span>
                            <div className={styles.commentBody}>
                              <div className={styles.commentByline}>
                                <strong>{author}</strong>
                                <IssueDate value={comment.created_at_ms} />
                                {canComment && (
                                  <IconButton
                                    icon={<Quote size={15} />}
                                    label={t("scionQuoteReply", { name: author })}
                                    title={t("scionQuoteReply", { name: author })}
                                    size="sm"
                                    variant="tertiaryGray"
                                    className={styles.quoteAction}
                                    disabled={send.isPending}
                                    onClick={() => {
                                      setReply(comment);
                                      if (mode === "write") editor.current?.focus();
                                      else {
                                        setMode("write");
                                        requestAnimationFrame(() => editor.current?.focus());
                                      }
                                    }}
                                  />
                                )}
                              </div>
                              <MessageContent content={comment.body} t={t} />
                            </div>
                          </li>
                        );
                      })}
                    </ol>
                  ) : (
                    <p className={styles.meta}>{t("scionNoComments")}</p>
                  )}
                </section>
                {canComment && (
                  <form
                    className={styles.commentForm}
                    onSubmit={(event) => {
                      event.preventDefault();
                      if (canPost) send.mutate({ body, ids: mentionIDs, replyTo: reply?.id });
                    }}
                  >
                    <h3 className={styles.commentHeading}>{t("scionAddComment")}</h3>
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
                            setMode(next);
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
                              {t("scionReplyingTo", { name: scionActorName(data?.actor_display_names, reply.author) })}
                            </strong>
                            <p>{reply.body}</p>
                          </div>
                          <IconButton
                            icon={<X size={15} />}
                            label={t("scionClearQuote")}
                            size="sm"
                            variant="tertiaryGray"
                            disabled={send.isPending}
                            onClick={() => setReply(undefined)}
                          />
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
                            rows={4}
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
                          {body ? <MessageContent content={body} t={t} /> : <p>{t("scionCommentPreviewEmpty")}</p>}
                        </div>
                      )}
                    </div>
                    <div className={styles.commentActions}>
                      {canEdit && data.state === "open" && (
                        <div className={styles.closeSplit}>
                          <Button
                            type="button"
                            size="sm"
                            variant="secondaryGray"
                            disabled={busy || details.isFetching || details.isError}
                            loading={update.isPending && update.variables && "state" in update.variables}
                            onClick={() => update.mutate({ state: "closed", close_reason: closeReason })}
                          >
                            {closeReason === "completed" ? (
                              <CircleCheck size={16} className={styles.completedIcon} aria-hidden="true" />
                            ) : (
                              <CircleSlash size={16} aria-hidden="true" />
                            )}
                            {t(closeReason === "completed" ? "scionIssueClose" : "scionCloseNotPlanned")}
                          </Button>
                          <DropdownMenuRoot>
                            <DropdownMenuTrigger asChild>
                              <Button
                                type="button"
                                size="sm"
                                variant="secondaryGray"
                                iconOnly
                                aria-label={t("scionIssueCloseChoose")}
                                title={t("scionIssueCloseChoose")}
                                disabled={busy || details.isFetching || details.isError}
                              >
                                <ChevronDown size={14} aria-hidden="true" />
                              </Button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent side="top" align="end" size="sm">
                              <DropdownMenuLabel>{t("scionIssueCloseChoose")}</DropdownMenuLabel>
                              {(["completed", "not_planned"] as const).map((reason) => (
                                <DropdownMenuCheckboxItem
                                  key={reason}
                                  checked={closeReason === reason}
                                  onCheckedChange={() => setCloseReason(reason)}
                                >
                                  {reason === "completed" ? (
                                    <CircleCheck size={15} className={styles.completedIcon} />
                                  ) : (
                                    <CircleSlash size={15} />
                                  )}
                                  {scionCloseReasonLabel(reason, t)}
                                </DropdownMenuCheckboxItem>
                              ))}
                            </DropdownMenuContent>
                          </DropdownMenuRoot>
                        </div>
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
                    {update.isError && update.variables && "state" in update.variables && (
                      <InlineError role="alert">
                        {localizeAPIError(update.error, t, t("scionIssueUpdateFailed"))}
                      </InlineError>
                    )}
                    {send.isSuccess && (
                      <p role="status">
                        {t(send.data.notice_failed ? "scionCommentNoticeFailed" : "scionCommentPosted")}
                      </p>
                    )}
                  </form>
                )}
              </div>
              <IssueProperties
                issue={data}
                url={url}
                room={room}
                t={t}
                onStatusChange={canTriage ? (test_status) => update.mutate({ test_status }) : undefined}
                busy={busy || details.isFetching}
              />
            </div>
          )}
          {!data && details.isFetching && <ScionIssueSkeleton label={t("scionWorking")} />}
        </DialogBody>
      </DialogContent>
    </DialogRoot>
  );
}

function ScionIssueSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-busy="true">
      <span className="sr-only">{label}</span>
      <div className={styles.issueDetailGrid} aria-hidden="true">
        <div className={styles.issueDetails}>
          <div className={styles.descriptionRow}>
            <span className={`${styles.commentAvatar} ${styles.issueSkeleton}`} />
            <div className={styles.issueDescription}>
              <div className={styles.commentByline}>
                <span className={`${styles.issueSkeleton} ${styles.issueSkeletonAuthor}`} />
              </div>
              {[0, 1, 2].map((section) => (
                <div key={section} className={styles.issueSkeletonSection}>
                  {[0, 1, 2, 3].map((line) => (
                    <span key={line} className={styles.issueSkeleton} />
                  ))}
                </div>
              ))}
            </div>
          </div>
        </div>
        <div className={styles.issueProperties}>
          {[0, 1, 2, 3].map((field) => (
            <div key={field} className={styles.issueSkeletonSection}>
              <span className={styles.issueSkeleton} />
              <span className={styles.issueSkeleton} />
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
