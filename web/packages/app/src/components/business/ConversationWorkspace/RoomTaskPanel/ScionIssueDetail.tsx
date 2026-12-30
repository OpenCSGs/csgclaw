import { useContext, useEffect, useRef, useState } from "react";
import { ScionContext, type IssueNavigation, type IssueNeighbor } from "@/components/business/ScionContext";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ChevronLeft,
  ChevronRight,
  RefreshCw,
  ChevronDown,
  CircleCheck,
  CircleSlash,
  ExternalLink,
  Pencil,
} from "lucide-react";
import { QuoteIcon } from "@/components/business/Icons";
import {
  postScionIssueComment,
  scionIssue,
  updateScionIssue,
  type ScionCloseReason,
  type ScionIssue,
  type ScionIssueUpdate,
} from "@/api/scionRooms";
import { resolveRequestPath } from "@/api/client";
import { ScionCommentForm } from "./ScionCommentForm";
import { ScionDiscussion } from "./ScionDiscussion";
import { MissingScionComment } from "./ScionCommentTarget";
import { useScionCommentEditor } from "./useScionCommentEditor";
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
  Tooltip,
  InlineError,
  LinkButton,
  TextArea,
  TextInput,
} from "@/components/ui";
import { MessageContent } from "@/components/business/MessageContent";
import type { IMUser, TranslateFn } from "@/models/conversations";
import { ScionRemoteTaskPanel } from "./ScionRemoteTaskPanel";
import { scionActorName, scionCloseReasonLabel } from "@/models/scion";
import type { CollaborationFlow } from "@/models/scionFlow";
import { localizeAPIError } from "@/shared/i18n";
import { IssueProperties, IssueDate } from "./ScionIssueMetadata";
import styles from "./ScionPlan.module.css";

export function ScionIssueDetail({
  room,
  repository,
  navigation,
  onNavigate,
  trigger,
  issue,
  commentID,
  remoteMembers,
  flow,
  url,
  agents = [],
  canComment = true,
  t,
  onClose,
}: {
  room: string;
  repository: string;
  navigation?: IssueNavigation;
  onNavigate?: (issue: IssueNeighbor) => void;
  trigger: HTMLElement;
  issue: Pick<ScionIssue, "number" | "title"> & Partial<Pick<ScionIssue, "state" | "close_reason">>;
  commentID?: number;
  remoteMembers?: import("@/api/scionRegistry").ScionRemoteMember[];
  flow?: CollaborationFlow;
  url: string;
  agents?: IMUser[];
  canComment?: boolean;
  t: TranslateFn;
  onClose: () => void;
}) {
  const actions = useContext(ScionContext);
  const [closeReason, setCloseReason] = useState<ScionCloseReason>("completed");
  const [edit, setEdit] = useState<{ title: string; body: string }>();
  const heading = useRef<HTMLHeadingElement>(null);
  const client = useQueryClient();
  const queryKey = ["scion-issue", room, issue.number];
  const details = useQuery({
    queryKey,
    queryFn: ({ signal }) => scionIssue(room, issue.number, signal),
    refetchInterval: (query) =>
      ["working", "dispatching", "delivering"].includes(query.state.data?.remote_task?.state ?? "")
        ? 5000
        : actions
          ? 15000
          : false,
    retry: false,
  });
  const composer = useScionCommentEditor({
    agents,
    post: ({ body, ids, replyTo }) =>
      replyTo
        ? postScionIssueComment(room, issue.number, body, ids, replyTo)
        : ids.length
          ? postScionIssueComment(room, issue.number, body, ids)
          : postScionIssueComment(room, issue.number, body),
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    onSuccess: (comment, variables) => {
      client.setQueryData<ScionIssue>(queryKey, (current) =>
        current && !current.comment_list?.some(({ id }) => comment.id === id)
          ? {
              ...current,
              linked_to_room: current.linked_to_room || (variables.ids.length > 0 && !comment.notice_failed),
              comment_list: [...(current.comment_list ?? []), { ...comment, reply_to_comment_id: variables.replyTo }],
            }
          : current,
      );

      void client.invalidateQueries({ queryKey: ["scion-graph", room] });
    },
    onError: () => void details.refetch(),
  });
  const data = details.data;
  const syncGraph = !!actions;
  useEffect(() => {
    if (!syncGraph || !data) return;
    client.setQueryData<{ nodes?: ScionIssue[] }>(["scion-graph", room, true], (graph) =>
      graph?.nodes
        ? { ...graph, nodes: graph.nodes.map((node) => (node.number === data.number ? { ...node, ...data } : node)) }
        : graph,
    );
  }, [client, room, data, syncGraph]);
  const shownIssue = data ?? issue;
  const awaitingApproval = flow?.stages.some((stage) => stage.issue === issue.number && stage.status === "review");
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
  const busy = composer.send.isPending || update.isPending;
  const canEdit = canComment && !!data && data.permissions?.edit !== false;
  const canTriage = canComment && !!data && data.permissions?.write !== false;
  const titleInvalid = !!edit && new TextEncoder().encode(edit.title.trim()).length > 256;

  const titleContent = (
    <>
      {shownIssue.title}{" "}
      <span className={styles.titleNumber} aria-hidden="true">
        #{issue.number}
      </span>
    </>
  );
  const metaContent = (
    <>
      {shownIssue.state && (
        <span className={styles.status} data-state={shownIssue.state === "closed" ? "completed" : undefined}>
          {shownIssue.state === "closed" && shownIssue.close_reason
            ? scionCloseReasonLabel(shownIssue.close_reason, t)
            : t(shownIssue.state === "closed" ? "scionClosed" : "scionOpen")}
        </span>
      )}
      <span>{repository}</span>
      {actions && data && (
        <span role="status">
          {details.isFetching
            ? t("scionSyncing")
            : t("scionLastSync", {
                time: new Date(details.dataUpdatedAt).toLocaleTimeString([], {
                  hour: "2-digit",
                  minute: "2-digit",
                }),
              })}
        </span>
      )}
      {data?.awaiting_independent_review && <span>{t("scionIssueIndependentReview")}</span>}
    </>
  );
  const hasDraft = !!edit || !!composer.draft || !!composer.reply;
  const toolsContent = (
    <>
      {actions && (
        <>
          {data && (
            <Button
              variant="secondaryGray"
              size="sm"
              aria-label={t(actions.selected({ issue: data }) ? "scionInDraft" : "scionCite")}
              title={t(actions.selected({ issue: data }) ? "scionInDraft" : "scionCite")}
              disabled={actions.disabled || actions.selected({ issue: data }) || busy || hasDraft}
              onClick={() => {
                onClose();
                actions.cite({ issue: data });
              }}
            >
              <QuoteIcon size={15} />
              <span className={styles.actionText}>
                {t(actions.selected({ issue: data }) ? "scionInDraft" : "scionCite")}
              </span>
            </Button>
          )}
          <IconButton
            size="sm"
            variant="tertiaryGray"
            iconSize={15}
            icon={<RefreshCw />}
            label={t("scionRefresh")}
            title={t("scionRefresh")}
            disabled={details.isFetching}
            onClick={() => void details.refetch()}
          />
        </>
      )}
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
    </>
  );
  const bodyContent = (
    <>
      {commentID &&
        data &&
        !details.isFetching &&
        !details.isError &&
        !data.comment_list?.some(({ id }) => id === commentID) && (
          <MissingScionComment id={commentID} retry={() => void details.refetch()} t={t} />
        )}
      {details.isError && (
        <div className={styles.actions}>
          <InlineError role="alert">{t(actions && data ? "scionStale" : "scionIssueLoadFailed")}</InlineError>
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
            {data.kind !== "epic" && (remoteMembers?.length || data.remote_task) && (
              <ScionRemoteTaskPanel
                room={room}
                repository={repository}
                issue={data}
                members={remoteMembers ?? []}
                t={t}
                enabled={canTriage}
              />
            )}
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
                    <Field label={t("scionIssueTitle")} error={titleInvalid ? t("scionIssueTitleTooLong") : undefined}>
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
            <ScionDiscussion
              comments={data.comment_list ?? []}
              timeline={data.timeline}
              names={data.actor_display_names}
              target={commentID}
              composer={composer}
              disabled={busy || details.isFetching || details.isError}
              t={t}
              form={
                canComment && (
                  <ScionCommentForm
                    composer={composer}
                    agents={agents}
                    actorNames={data.actor_display_names}
                    disabled={busy || details.isFetching || details.isError}
                    t={t}
                    actions={
                      canEdit &&
                      data.state === "open" && (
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
                      )
                    }
                    error={
                      update.isError &&
                      update.variables &&
                      "state" in update.variables && (
                        <InlineError role="alert">
                          {localizeAPIError(update.error, t, t("scionIssueUpdateFailed"))}
                        </InlineError>
                      )
                    }
                  />
                )
              }
            />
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
    </>
  );

  function stepButton(target: IssueNeighbor | undefined, previous: boolean) {
    const label = t(previous ? "scionPreviousIssue" : "scionNextIssue");
    return (
      <Tooltip
        disableHoverableContent
        content={hasDraft ? t("scionFinishEdit") : label}
        contentProps={{ side: "bottom", sideOffset: 6 }}
      >
        <IconButton
          size="sm"
          variant="tertiaryGray"
          iconSize={16}
          label={label}
          icon={previous ? <ChevronLeft /> : <ChevronRight />}
          disabled={!target || busy || hasDraft}
          onClick={() => target && onNavigate?.(target)}
        />
      </Tooltip>
    );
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
          // List navigation restores the last row, which can differ from the original trigger.
          if (onNavigate) event.preventDefault();
          else if (trigger.isConnected) {
            event.preventDefault();
            trigger.focus({ preventScroll: true });
          }
        }}
        onEscapeKeyDown={(event) => {
          if (event.isComposing || hasDraft) event.preventDefault();
          composer.onEscapeKeyDown(event);
        }}
        onPointerDownOutside={(event) => {
          if (hasDraft) event.preventDefault();
        }}
      >
        <DialogHeader className={styles.issueModalHeader}>
          <div className={styles.issueDetailHeading}>
            <DialogTitle ref={heading} tabIndex={-1}>
              {titleContent}
            </DialogTitle>
            <DialogDescription className={styles.issueTitleMeta}>{metaContent}</DialogDescription>
          </div>
          <div className={styles.issueModalActions}>
            {navigation && navigation.index >= 0 && (
              <div className={styles.issueStepper}>
                {stepButton(navigation.previous, true)}
                <span role="status" aria-atomic="true">
                  {navigation.index + 1} / {navigation.total}
                </span>
                {stepButton(navigation.next, false)}
              </div>
            )}
            {toolsContent}
          </div>
        </DialogHeader>
        <DialogBody className={styles.issueModalBody}>
          {navigation?.index === -1 && <p role="status">{t("scionOutsideList")}</p>}
          {bodyContent}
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
