import type { ReactNode } from "react";
import { classNames } from "../../lib/classNames.js";
import { noticeIcons, type NoticeTone } from "../../lib/notice.js";
import { DismissibleAlert } from "../DismissibleAlert/index.js";
import styles from "./InlineNotice.module.css";

export type InlineNoticeProps = {
  children: ReactNode;
  tone?: NoticeTone;
  action?: ReactNode;
  className?: string;
  /** Pass a localized label to enable dismissal. Omit for persistent messages. */
  closeLabel?: string;
  closeIcon?: ReactNode;
  messageKey?: string;
  onDismiss?: () => void;
};

export function InlineNotice({
  children,
  tone = "info",
  action,
  className,
  closeLabel,
  closeIcon,
  messageKey,
  onDismiss,
}: InlineNoticeProps) {
  const Icon = noticeIcons[tone];
  const classes = classNames(styles.notice, styles[tone], className);
  const content = (
    <>
      <Icon className={styles.icon} size={16} aria-hidden="true" />
      <div className={styles.body}>
        <div
          className={styles.message}
          role={tone === "error" || tone === "warning" ? "alert" : "status"}
        >
          {children}
        </div>
        {action}
      </div>
    </>
  );
  if (!closeLabel) return <div className={classes}>{content}</div>;
  return (
    <DismissibleAlert
      className={classes}
      messageKey={messageKey}
      closeLabel={closeLabel}
      closeIcon={closeIcon}
      onDismiss={onDismiss}
      live="off"
    >
      {content}
    </DismissibleAlert>
  );
}
