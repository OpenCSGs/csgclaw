import { WindowApproval } from "../ChatSidePanel/ComputerUseDialog";
import { desktopApproval, statusLabel } from "@/models/agentActivity";
import { ACTION_CONFIRM_COMPUTER_USE, ACTION_DENY_COMPUTER_USE } from "@/shared/constants/messages";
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
  if (desktop) {
    const { status } = approval;
    const settled = ["allowed", "rejected", "expired", "canceled"].includes(status);
    if (settled || consumed) {
      const decision = settled
        ? status
        : actionFeedback?.key?.endsWith(`:${ACTION_DENY_COMPUTER_USE}`)
          ? "rejected"
          : "allowed";
      return (
        <div className="structured-message action-card" role="status">
          <StructuredMessageTitleBlock data={{ title: data.title, badge: statusLabel(decision, t) }} />
        </div>
      );
    }
  }

  return (
    <div className="structured-message action-card">
      <StructuredMessageTitleBlock data={data} />
      {data.summary ? <div className="structured-message-summary">{data.summary}</div> : null}
      {data.actions?.length ? (
        <div className="structured-message-actions">
          {data.actions.map((action) => {
            if (approval.app && action.id === ACTION_CONFIRM_COMPUTER_USE) return null;
            const key = `${message?.id || "message"}:${action.id}`;
            const busy = busyKey === key;
            const danger = action.style === "danger";
            return (
              <Button
                key={action.id}
                variant={danger ? "outlineDanger" : "secondaryGray"}
                className="structured-message-action-button"
                disabled={busy || (desktop && actionFeedback?.tone === "info") || consumed || !onAction}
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
              disabled={!!busyKey || !onAction || actionFeedback?.tone === "info"}
            />
          ) : null}
        </div>
      ) : null}
      {actionFeedback?.desktopPermission && t ? (
        <DesktopPermissionHelp
          key={actionFeedback.key + ":" + actionFeedback.desktopPermission.code}
          {...actionFeedback.desktopPermission}
          t={t}
        />
      ) : actionFeedback?.message ? (
        <div
          className={`structured-message-action-feedback ${actionFeedback.tone || "error"}`}
          role={actionFeedback.tone === "error" ? "alert" : "status"}
        >
          {actionFeedback.message}
        </div>
      ) : null}
      {data.fallback ? <div className="structured-message-subtitle">{data.fallback}</div> : null}
    </div>
  );
}
