import { useEffect, useRef, useState } from "react";
import { WindowApproval } from "../ChatSidePanel/ComputerUseDialog";
import { desktopApproval, statusLabel } from "@/models/agentActivity";
import {
  ACTION_CONFIRM_COMPUTER_USE,
  ACTION_DENY_COMPUTER_USE,
  ACTION_RETRY_COMPUTER_USE,
} from "@/shared/constants/messages";
import { desktopCommand } from "@/api/computerUse";
import { localizeAPIError } from "@/shared/i18n";
import { DesktopPermissionHelp } from "@/components/business/DesktopPermissionHelp/DesktopPermissionHelp";
import type { TranslateFn } from "@/models/conversations";
import { Button } from "@/components/ui";
import { StructuredMessageTitleBlock } from "./StructuredMessageCard";
import type { ActionCardPayload, MessageActionFeedback, MessageLike } from "./types";

export type ActionCardProps = {
  t?: TranslateFn;
  busyKey?: string;
  data: ActionCardPayload;
  feedback?: MessageActionFeedback | null;
  message?: MessageLike | null;
  onAction?: ActionCardPayload["actions"][number] extends infer Action
    ? (action: Action, message?: MessageLike | null) => void
    : never;
};

export function ActionCard({ data, message, busyKey, feedback, onAction, t }: ActionCardProps) {
  const actionFeedback = data.actions?.some((action) => `${message?.id || "message"}:${action.id}` === feedback?.key)
    ? feedback
    : null;
  // A completed request is spent: a second click must not restart the share or
  // answer a request the agent is no longer waiting for.
  const consumed = Boolean(actionFeedback && actionFeedback.tone === "success");

  const desktop = data.actions.some(({ id }) => id === ACTION_CONFIRM_COMPUTER_USE || id === ACTION_DENY_COMPUTER_USE);
  const approval = desktopApproval(message?.metadata);
  const [now, setNow] = useState(Date.now);
  const [extension, setExtension] = useState<{ requestID: string; expiresAt: number }>();
  const [extending, setExtending] = useState(false);
  const [extensionError, setExtensionError] = useState<unknown>();
  const extensionPending = useRef(false);
  const retryButton = useRef<HTMLButtonElement>(null);
  const localExpiry = extension?.requestID === approval.requestID ? extension?.expiresAt : undefined;
  const expiresAt = Math.max(approval.expiresAt, localExpiry ?? 0);
  const seconds = Math.max(0, Math.ceil((expiresAt - now) / 1000));
  const settled = desktop && ["allowed", "rejected", "expired", "canceled"].includes(approval.status);
  const decision = settled
    ? approval.status
    : desktop && consumed
      ? actionFeedback?.key?.endsWith(`:${ACTION_DENY_COMPUTER_USE}`)
        ? "rejected"
        : "allowed"
      : desktop && expiresAt > 0 && seconds === 0
        ? "expired"
        : "";
  const expired = decision === "expired";
  const countdown = desktop && !decision && expiresAt > 0;
  useEffect(() => {
    if (!countdown) return;
    const timer = window.setInterval(() => setNow(Date.now()), 250);
    return () => window.clearInterval(timer);
  }, [countdown]);

  async function extendApproval() {
    if (extensionPending.current || Date.now() >= expiresAt) return;
    extensionPending.current = true;
    setExtending(true);
    setExtensionError(undefined);
    try {
      const result = await desktopCommand<{ expires_at: number }>(approval.roomID, {
        action: "extend_approval",
        approval_id: approval.requestID,
      });
      setNow(Date.now());
      setExtension({ requestID: approval.requestID, expiresAt: result.expires_at });
    } catch (cause) {
      setExtensionError(cause);
    } finally {
      extensionPending.current = false;
      setExtending(false);
    }
  }

  const timing =
    countdown && t ? (
      <div className="grid gap-1">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span role="timer" className="tabular-nums">
            {t("computerUse.approvalTimeLeft", {
              time: `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`,
            })}
          </span>
          {seconds <= 30 && !approval.extended && !localExpiry && approval.requestID && approval.roomID && onAction ? (
            <Button
              size="sm"
              variant="tertiaryGray"
              disabled={extending || !!busyKey}
              onClick={() => void extendApproval()}
            >
              {extending
                ? t("computerUse.approvalExtending")
                : approval.extensionSeconds === 60
                  ? t("computerUse.approvalExtendMinute")
                  : t("computerUse.approvalExtendSeconds", { seconds: approval.extensionSeconds })}
            </Button>
          ) : null}
        </div>
        {extensionError ? (
          <div role="alert">{localizeAPIError(extensionError, t, t("computerUse.approvalExtendFailed"))}</div>
        ) : null}
      </div>
    ) : null;

  return (
    <div className="structured-message action-card">
      {decision ? (
        <div role="status">
          <StructuredMessageTitleBlock data={{ title: data.title, badge: statusLabel(decision, t) }} />
        </div>
      ) : (
        <StructuredMessageTitleBlock data={data} />
      )}
      {!decision && data.summary ? <div className="structured-message-summary">{data.summary}</div> : null}
      {timing}
      {data.actions.length && (!decision || expired) ? (
        <div className="structured-message-actions">
          {!decision &&
            data.actions.map((action) => {
              if (approval.app && action.id === ACTION_CONFIRM_COMPUTER_USE) return null;
              const key = `${message?.id || "message"}:${action.id}`;
              const busy = busyKey === key;
              const danger = action.style === "danger";
              return (
                <Button
                  key={action.id}
                  variant={danger ? "outlineDanger" : "secondaryGray"}
                  className="structured-message-action-button"
                  disabled={
                    busy || (desktop && (extending || actionFeedback?.tone === "info")) || consumed || !onAction
                  }
                  onClick={() => onAction?.(action, message)}
                >
                  {busy ? "..." : action.label}
                </Button>
              );
            })}
          {desktop &&
          t &&
          approval.requestID &&
          approval.roomID &&
          data.actions.some((a) => a.id === ACTION_CONFIRM_COMPUTER_USE) ? (
            <WindowApproval
              room={approval.roomID}
              t={t}
              requestID={approval.requestID}
              app={approval.app}
              expired={expired}
              approvalTiming={timing}
              onExpiredClose={() => retryButton.current?.focus()}
              disabled={!!busyKey || !onAction || actionFeedback?.tone === "info"}
            />
          ) : null}
          {expired && t && onAction && approval.requestID && approval.roomID && approval.agentID ? (
            <Button
              ref={retryButton}
              variant="secondaryGray"
              disabled={extending || !!busyKey}
              onClick={() =>
                onAction({ id: ACTION_RETRY_COMPUTER_USE, label: t("computerUse.approvalRetry") }, message)
              }
            >
              {t("computerUse.approvalRetry")}
            </Button>
          ) : null}
        </div>
      ) : null}
      {!decision && actionFeedback?.desktopPermission && t ? (
        <DesktopPermissionHelp
          key={actionFeedback.key + ":" + actionFeedback.desktopPermission.code}
          {...actionFeedback.desktopPermission}
          t={t}
        />
      ) : !decision && actionFeedback?.message ? (
        <div
          className={`structured-message-action-feedback ${actionFeedback.tone || "error"}`}
          role={actionFeedback.tone === "error" ? "alert" : "status"}
        >
          {actionFeedback.message}
        </div>
      ) : null}
      {!decision && data.fallback ? <div className="structured-message-subtitle">{data.fallback}</div> : null}
    </div>
  );
}
