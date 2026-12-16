import { useEffect, useRef, useState } from "react";
import {
  Button,
  DialogRoot,
  DialogTrigger,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogClose,
  DialogFooter,
} from "@/components/ui";
import { ArrowUp, ChevronRight, RotateCcw, Trash2 } from "lucide-react";

import {
  deleteParticipantQueueItem,
  downloadQueueItemAttachments,
  getParticipantQueue,
  sendParticipantQueueItemNow,
  withdrawParticipantQueueItem,
  type ParticipantQueueItem,
} from "@/api/participantQueue";
import { errorMessage } from "@/api/client";
import type { TranslateFn } from "@/models/conversations";
import type { QueuedRestoreDraft, QueuedRestorePlan } from "@/components/business/ConversationPane/types";
import { subscribePendingQueueItems } from "@/shared/pendingQueueEvents";

import styles from "./PendingMessageQueue.module.css";

// Poll only while a participant is working: an idle worker drains its backlog
// immediately, so there is nothing to show and no reason to hit the API.
const pollIntervalMs = 2000;

type QueueAction = "withdraw" | "delete" | "send";

function previewText(text: string): string {
  return text.replace(/<at\s+user_id="[^"]+">([\s\S]*?)<\/at>/g, "$1");
}

export function PendingMessageQueue({
  participantID,
  roomID,
  threadRootID = "",
  inThread = false,
  t,
  onRestore,
  onBeforeRestore,
}: {
  participantID?: string;
  roomID: string;
  threadRootID?: string;
  inThread?: boolean;
  t: TranslateFn;
  onRestore?: (
    item: ParticipantQueueItem,
    restoredFiles: File[] | undefined,
    capturedDraft: QueuedRestoreDraft | null,
  ) => void;
  onBeforeRestore?: (item: ParticipantQueueItem) => QueuedRestorePlan;
}) {
  const [items, setItems] = useState<ParticipantQueueItem[]>([]);
  const [timedOutIDs, setTimedOutIDs] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<{ id: string; action: QueueAction } | null>(null);
  // The draft snapshot belongs to this one withdrawal. Keeping it in component
  // state instead of a shared slot is what makes two withdrawals safe: a second
  // confirmation cannot overwrite the snapshot the first one is about to use.
  const [confirmRestore, setConfirmRestore] = useState<{
    item: ParticipantQueueItem;
    capturedDraft: QueuedRestoreDraft | null;
  } | null>(null);
  const requestSequence = useRef(0);

  useEffect(() => {
    setItems([]);
    setTimedOutIDs([]);
    setError("");
    setBusy(null);
    setConfirmRestore(null);
    if (!participantID) return;

    const controller = new AbortController();
    let disposed = false;
    const load = async () => {
      const sequence = ++requestSequence.current;
      try {
        const snapshot = await getParticipantQueue(participantID, roomID, threadRootID, controller.signal);
        if (disposed || sequence !== requestSequence.current) return;
        setItems(snapshot.items ?? []);
        setError("");
      } catch (loadError) {
        if (disposed || controller.signal.aborted || sequence !== requestSequence.current) return;
        const status = (loadError as { status?: number } | null)?.status ?? 0;
        // A participant without a live worker has no backlog. That is not a
        // user-facing error and must not turn into a permanent red banner.
        if (status === 404 || status === 503) {
          setItems([]);
          setError("");
          return;
        }
        setError(errorMessage(loadError, t("pendingMessageQueueError")));
      }
    };
    void load();
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") void load();
    }, pollIntervalMs);
    return () => {
      disposed = true;
      controller.abort();
      window.clearInterval(timer);
    };
  }, [participantID, roomID, threadRootID, t]);

  useEffect(() => {
    if (!participantID) return;
    return subscribePendingQueueItems(participantID, (item) => {
      if (item.room_id !== roomID || (item.thread_root_id ?? "") !== threadRootID) return;
      // A snapshot that was already in flight when this item arrived must not
      // overwrite the fresher event and make the panel wait for the next poll.
      requestSequence.current += 1;
      setItems((current) => [...current.filter((entry) => entry.id !== item.id), item]);
      setError("");
    });
  }, [participantID, roomID, threadRootID]);

  // Polling reconciles the queue, but a successful read does not undo a failed send.
  useEffect(() => {
    setTimedOutIDs((previous) => {
      const retained = previous.filter((id) => items.some((item) => item.id === id));
      return retained.length === previous.length ? previous : retained;
    });
  }, [items]);

  const refresh = async () => {
    if (!participantID) return;
    const sequence = ++requestSequence.current;
    try {
      const snapshot = await getParticipantQueue(participantID, roomID, threadRootID);
      if (sequence === requestSequence.current) setItems(snapshot.items ?? []);
    } catch {
      // Keep the explicit action error; the next poll retries anyway.
    }
  };

  const reportActionError = async (item: ParticipantQueueItem, action: QueueAction, actionError: unknown) => {
    const status = (actionError as { status?: number } | null)?.status ?? 0;
    const code = String((actionError as { message?: string } | null)?.message ?? "").trim();
    if (status === 404) {
      // Only the queue row disappearing is a successful reconciliation. A
      // missing room/participant is a real configuration error and must stay
      // visible instead of silently hiding the whole panel.
      const queueItemGone = code === "queue_item_not_found" || code === "message_not_found";
      if (queueItemGone) {
        setItems((current) => current.filter((entry) => entry.id !== item.id));
        setError("");
        return;
      }
      setError(
        t(
          action === "withdraw"
            ? "pendingMessageWithdrawFailed"
            : action === "delete"
              ? "pendingMessageDeleteFailed"
              : "pendingMessageSendNowFailed",
        ),
      );
      await refresh();
      return;
    }
    if (action === "send" && (code === "turn_stop_timed_out" || status === 504)) {
      setTimedOutIDs((previous) => [...previous, item.id]);
    } else if (status === 403) {
      setError(t("pendingMessageNotSender"));
    } else if (code === "queue_item_stale") {
      setError(t("pendingMessageStale"));
    } else if (code === "message_has_thread_replies") {
      setError(t("pendingMessageHasThreadReplies"));
    } else if (code === "queue_item_active") {
      setError(t("pendingMessageAlreadyStarted"));
    } else if (code === "queue_item_held") {
      setError(t("pendingMessageHeld"));
    } else if (code === "queue_item_promoting") {
      setError(t("pendingMessagePromoting"));
    } else if (code === "turn_stop_timed_out") {
      setError(t("pendingMessageStopTimedOut"));
    } else if (status === 409) {
      setError(t(action === "send" ? "pendingMessageSendNowBlocked" : "pendingMessageAlreadyStarted"));
    } else if (status === 504) {
      setError(t("pendingMessageStopTimedOut"));
    } else {
      setError(
        t(
          action === "withdraw"
            ? "pendingMessageWithdrawFailed"
            : action === "delete"
              ? "pendingMessageDeleteFailed"
              : "pendingMessageSendNowFailed",
        ),
      );
    }
    await refresh();
  };

  const withdraw = (item: ParticipantQueueItem) => {
    if (!participantID || busy) return;
    const plan = onBeforeRestore?.(item);
    if (plan?.needsConfirmation) {
      setConfirmRestore({ item, capturedDraft: plan.capturedDraft });
      return;
    }
    void performWithdraw(item, plan?.capturedDraft ?? null);
  };

  const performWithdraw = async (item: ParticipantQueueItem, capturedDraft: QueuedRestoreDraft | null) => {
    if (!participantID || busy) return;
    // Invalidate a poll that started before this mutation. Otherwise its older
    // snapshot can land after the success update and put the item back.
    requestSequence.current += 1;
    setBusy({ id: item.id, action: "withdraw" });
    try {
      // The withdraw request deletes the pending row, and the blob is only
      // reachable while that row still references it (`attachmentFileLocked`
      // answers 404 once the last reference is gone). Download first so the
      // restored draft keeps its files instead of reporting them as lost.
      const restoredFiles = item.attachments?.length ? await downloadQueueItemAttachments(item) : [];
      const response = await withdrawParticipantQueueItem(participantID, roomID, threadRootID, item.id);
      setItems((current) => current.filter((entry) => entry.id !== item.id));
      setError("");
      onRestore?.(response.item, restoredFiles, capturedDraft);
    } catch (actionError) {
      await reportActionError(item, "withdraw", actionError);
    } finally {
      setBusy(null);
    }
  };

  const remove = async (item: ParticipantQueueItem) => {
    if (!participantID || busy) return;
    requestSequence.current += 1;
    setBusy({ id: item.id, action: "delete" });
    try {
      await deleteParticipantQueueItem(participantID, roomID, threadRootID, item.id);
      setItems((current) => current.filter((entry) => entry.id !== item.id));
      setError("");
    } catch (actionError) {
      await reportActionError(item, "delete", actionError);
    } finally {
      setBusy(null);
    }
  };

  const sendNow = async (item: ParticipantQueueItem) => {
    if (!participantID || busy) return;
    requestSequence.current += 1;
    setTimedOutIDs((previous) => previous.filter((id) => id !== item.id));
    setBusy({ id: item.id, action: "send" });
    try {
      await sendParticipantQueueItemNow(participantID, roomID, threadRootID, item.id);
      setItems((current) => current.filter((entry) => entry.id !== item.id));
      setError("");
    } catch (actionError) {
      await reportActionError(item, "send", actionError);
    } finally {
      setBusy(null);
    }
  };

  const visibleItems = items.filter((item) => item.room_id === roomID && (item.thread_root_id ?? "") === threadRootID);
  if (!participantID || (!visibleItems.length && !error)) return null;

  const panelClassName = inThread ? `${styles.panel} ${styles.threadPanel}` : `${styles.panel} ${styles.mainPanel}`;

  return (
    <section className={panelClassName} aria-label={t("pendingMessages")}>
      <div className={styles.header}>
        <div className={styles.heading}>
          <span className={styles.title}>
            {t("pendingMessages")} <span className={styles.count}>{visibleItems.length}</span>
          </span>
          <span className={styles.hint}>{t("pendingMessagesHint")}</span>
        </div>
      </div>
      {error ? (
        <p role="alert" className={styles.error}>
          {error}
        </p>
      ) : null}
      {confirmRestore ? (
        <div className={styles.confirm} role="alertdialog" aria-label={t("pendingMessageReplaceDraftConfirm")}>
          <p className={styles.confirmText}>{t("pendingMessageReplaceDraftConfirm")}</p>
          <div className={styles.confirmActions}>
            <button className={styles.confirmCancel} type="button" onClick={() => setConfirmRestore(null)}>
              {t("cancel")}
            </button>
            <button
              className={styles.confirmPrimary}
              type="button"
              onClick={() => {
                const { item: confirmed, capturedDraft } = confirmRestore;
                setConfirmRestore(null);
                void performWithdraw(confirmed, capturedDraft);
              }}
            >
              {t("pendingMessageReplaceDraftAction")}
            </button>
          </div>
        </div>
      ) : null}
      <ul className={styles.list}>
        {visibleItems.map((item, index) => {
          const timedOut = timedOutIDs.includes(item.id);
          const busyAction = busy?.id === item.id ? busy.action : "";
          const disabled = Boolean(busy) || item.state !== "queued" || Boolean(item.read_only);
          const text = previewText(item.text).trim();
          const preview = text || t("pendingMessageAttachmentCount", { count: item.attachments?.length ?? 0 });
          return (
            <li className={styles.item} key={item.id}>
              <span className={styles.index}>{index + 1}</span>
              <div className={styles.itemBody}>
                <details className={styles.preview}>
                  <summary>
                    <ChevronRight size={14} aria-hidden />
                    <span className={styles.text}>{preview}</span>
                  </summary>
                </details>
                {timedOut && (
                  <p role="alert" className={styles.error}>
                    {t("pendingMessageStopTimedOut")}
                  </p>
                )}
                {item.attachments?.length ? (
                  <span className={styles.meta}>
                    {t("pendingMessageAttachmentCount", { count: item.attachments.length })}
                  </span>
                ) : null}
                {item.read_only ? <span className={styles.meta}>{t("pendingMessageBuffered")}</span> : null}
              </div>
              <div className={styles.actions}>
                <button
                  className={styles.withdraw}
                  disabled={disabled}
                  type="button"
                  onClick={() => void withdraw(item)}
                >
                  <RotateCcw aria-hidden size={12} />
                  {busyAction === "withdraw" ? t("withdrawingPendingMessage") : t("withdrawPendingMessage")}
                </button>
                <button className={styles.delete} disabled={disabled} type="button" onClick={() => void remove(item)}>
                  <Trash2 aria-hidden size={12} />
                  {busyAction === "delete" ? t("deletingPendingMessage") : t("deletePendingMessage")}
                </button>
                <DialogRoot>
                  <DialogTrigger asChild>
                    <button className={styles.send} disabled={disabled} type="button">
                      <ArrowUp aria-hidden size={12} />
                      {busyAction === "send"
                        ? t("sendingPendingMessage")
                        : timedOut
                          ? t("pendingRetrySend")
                          : t("sendPendingMessageNow")}
                    </button>
                  </DialogTrigger>
                  <DialogContent className={styles.sendDialog}>
                    <DialogHeader>
                      <div>
                        <DialogTitle>{t("pendingSendTitle")}</DialogTitle>
                        <DialogDescription>{t("pendingSendImpact")}</DialogDescription>
                      </div>
                    </DialogHeader>
                    <div className={styles.fullText} tabIndex={0}>
                      {preview}
                    </div>
                    <DialogFooter>
                      <DialogClose asChild>
                        <Button size="sm" variant="secondaryGray">
                          {t("cancel")}
                        </Button>
                      </DialogClose>
                      <DialogClose asChild>
                        <Button size="sm" variant="danger" disabled={disabled} onClick={() => void sendNow(item)}>
                          {t("pendingInterruptSend")}
                        </Button>
                      </DialogClose>
                    </DialogFooter>
                  </DialogContent>
                </DialogRoot>
              </div>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
