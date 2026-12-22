import type { ReactNode, RefObject } from "react";
import { DialogBody, DialogCloseButton, DialogContent, DialogHeader, DialogRoot, DialogTitle } from "@/components/ui";
import styles from "./AgentOverviewDrawer.module.css";

export function AgentOverviewDrawer({
  open,
  onClose,
  title,
  closeLabel,
  triggerRef,
  fallbackFocusRef,
  bodyClassName,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  closeLabel: string;
  triggerRef: RefObject<HTMLElement | null>;
  fallbackFocusRef: RefObject<HTMLElement | null>;
  bodyClassName?: string;
  children: ReactNode;
}) {
  return (
    <DialogRoot
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) onClose();
      }}
    >
      <DialogContent
        className={styles.drawer}
        aria-describedby={undefined}
        scrollBody
        overlayClassName={styles.backdrop}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          const trigger = triggerRef.current;
          triggerRef.current = null;
          const target = trigger?.isConnected ? trigger : fallbackFocusRef.current;
          target?.focus({ preventScroll: true });
        }}
      >
        <DialogHeader className={styles.header}>
          <DialogCloseButton label={closeLabel} title="" variant="tertiaryGray" iconOnly />
          <DialogTitle className={styles.title}>{title}</DialogTitle>
        </DialogHeader>
        <DialogBody className={bodyClassName ? `${styles.body} ${bodyClassName}` : styles.body}>{children}</DialogBody>
      </DialogContent>
    </DialogRoot>
  );
}
