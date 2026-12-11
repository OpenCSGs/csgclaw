import { useCallback, useEffect, useRef, useState } from "react";
import {
  deleteParticipantQueueMessageRequest,
  dispatchParticipantQueueMessageRequest,
  getParticipantQueueRequest,
  type ParticipantQueueItem,
  type ParticipantQueueSnapshot,
} from "@/api/participants";
import type { TranslateFn } from "@/models/conversations";
import { ConversationRoomDangerConfirmDialog } from "@/components/business/ConversationPane/ConversationDialogs";
import styles from "./ParticipantQueuePanel.module.css";

const POLL_INTERVAL_MS = 5000;

// Messages that are still owned by the participant's ingress queue. The panel
// hides itself when nothing is waiting, and only polls while it has rows: an
// idle conversation must not cost a request every five seconds.
//
// 撤回 and 删除 are the same server call: the message leaves the queue and the
// transcript. The only difference is that 撤回 hands the text back so the
// composer can put it back in the input box.
export function ParticipantQueuePanel({
  participantID,
  refreshKey,
  onRestoreDraft,
  t,
}: {
  participantID: string;
  refreshKey?: string;
  onRestoreDraft?: (text: string) => void;
  t: TranslateFn;
}) {
  const [snapshot, setSnapshot] = useState<ParticipantQueueSnapshot | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [rowErrorTitles, setRowErrorTitles] = useState<Record<string, string>>({});
  const [busyMessageID, setBusyMessageID] = useState("");
  const [confirmItem, setConfirmItem] = useState<ParticipantQueueItem | null>(null);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const load = useCallback(async () => {
    if (!participantID) {
      return;
    }
    try {
      const next = await getParticipantQueueRequest(participantID);
      if (mounted.current) {
        setSnapshot(next);
      }
    } catch {
      // The panel is an indicator, not the source of truth: a failed refresh
      // keeps the last list instead of clearing the user's view.
    }
  }, [participantID]);

  useEffect(() => {
    void load();
  }, [load, refreshKey]);

  const items = snapshot?.items ?? [];
  const running = snapshot?.running ?? [];
  const hasWaiting = items.length > 0;

  useEffect(() => {
    if (!hasWaiting) {
      return;
    }
    const timer = window.setInterval(() => {
      void load();
    }, POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [hasWaiting, load]);

  if (!hasWaiting) {
    return null;
  }

  const dropRow = (messageID: string) => {
    setSnapshot((current) =>
      current ? { ...current, items: current.items.filter((item) => item.message_id !== messageID) } : current,
    );
    setRowErrors((current) => {
      const next = { ...current };
      delete next[messageID];
      return next;
    });
  };

  const removeMessage = async (item: ParticipantQueueItem, restore: boolean) => {
    setBusyMessageID(item.message_id);
    try {
      const result = await deleteParticipantQueueMessageRequest(participantID, item.message_id);
      dropRow(item.message_id);
      if (restore && result.text && onRestoreDraft) {
        onRestoreDraft(result.text);
      }
    } catch (error) {
      const status = (error as { status?: number }).status ?? 0;
      if (status === 409) {
        setRowErrors((current) => ({ ...current, [item.message_id]: t("participantQueueAlreadyStarted") }));
      } else if (status === 404) {
        // The message left the queue between the render and the click.
        dropRow(item.message_id);
        void load();
      } else if (status === 400) {
        // A referenced message is refused, never cascaded. The server reason is
        // English prose, so the row shows a translated line and keeps the
        // server text in the tooltip.
        setRowErrors((current) => ({
          ...current,
          [item.message_id]: t("participantQueueDeleteBlocked"),
        }));
        setRowErrorTitles((current) => ({
          ...current,
          [item.message_id]: (error as { message?: string }).message ?? "",
        }));
      } else {
        setRowErrors((current) => ({ ...current, [item.message_id]: t("participantQueueActionFailed") }));
      }
    } finally {
      if (mounted.current) {
        setBusyMessageID("");
      }
    }
  };

  const sendNow = async (item: ParticipantQueueItem) => {
    setBusyMessageID(item.message_id);
    try {
      await dispatchParticipantQueueMessageRequest(participantID, item.message_id);
      dropRow(item.message_id);
    } catch (error) {
      const status = (error as { status?: number }).status ?? 0;
      if (status === 404) {
        dropRow(item.message_id);
        void load();
      } else if (status === 409) {
        setRowErrors((current) => ({ ...current, [item.message_id]: t("participantQueueAlreadyStarted") }));
      } else {
        setRowErrors((current) => ({ ...current, [item.message_id]: t("participantQueueActionFailed") }));
      }
    } finally {
      if (mounted.current) {
        setBusyMessageID("");
      }
    }
  };

  return (
    <div className={styles.panel} data-testid="participant-queue-panel">
      <button
        type="button"
        className={styles.summary}
        aria-expanded={expanded}
        onClick={() => setExpanded((current) => !current)}
      >
        <span className={styles.count}>{t("participantQueueTitle", { count: items.length })}</span>
        <span className={styles.hint}>{t("participantQueueHint")}</span>
        <span className={styles.chevron} aria-hidden="true">
          {expanded ? "▾" : "▸"}
        </span>
      </button>
      {expanded ? (
        <ul className={styles.list}>
          {items.map((item) => {
            const queued = item.state === "queued";
            const busy = busyMessageID === item.message_id;
            return (
              <li className={styles.row} key={item.message_id} data-state={item.state}>
                <span className={styles.position}>{item.position}</span>
                <span className={styles.preview}>{item.text || item.message_id}</span>
                <span className={styles.actions}>
                  <button
                    type="button"
                    className={styles.action}
                    disabled={!queued || busy}
                    title={queued ? undefined : t("participantQueueAlreadyStarted")}
                    onClick={() => void removeMessage(item, true)}
                  >
                    {t("participantQueueWithdraw")}
                  </button>
                  <button
                    type="button"
                    className={styles.action}
                    disabled={!queued || busy}
                    title={queued ? undefined : t("participantQueueDeleteUnavailable")}
                    onClick={() => setConfirmItem(item)}
                  >
                    {t("participantQueueDelete")}
                  </button>
                  {running.length > 0 ? (
                    <button
                      type="button"
                      className={styles.action}
                      disabled={!queued || busy}
                      onClick={() => void sendNow(item)}
                    >
                      {t("participantQueueSendNow")}
                    </button>
                  ) : null}
                </span>
                {rowErrors[item.message_id] ? (
                  <span className={styles.error} role="status" title={rowErrorTitles[item.message_id] || undefined}>
                    {rowErrors[item.message_id]}
                  </span>
                ) : null}
              </li>
            );
          })}
        </ul>
      ) : null}
      <ConversationRoomDangerConfirmDialog
        busy={Boolean(confirmItem && busyMessageID === confirmItem.message_id)}
        cancelLabel={t("participantQueueDeleteCancel")}
        closeLabel={t("participantQueueDeleteCancel")}
        confirmLabel={t("participantQueueDeleteConfirmAction")}
        description={t("participantQueueDeleteConfirmDescription")}
        open={Boolean(confirmItem)}
        title={t("participantQueueDeleteConfirmTitle")}
        onConfirm={() => {
          const item = confirmItem;
          setConfirmItem(null);
          if (item) {
            void removeMessage(item, false);
          }
        }}
        onOpenChange={(open) => {
          if (!open) {
            setConfirmItem(null);
          }
        }}
      />
    </div>
  );
}
