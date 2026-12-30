import type { ReactNode } from "react";
import { InlineNotice } from "@/components/ui";

export function ErrorNotice({
  action,
  children,
  className,
  dismissLabel,
  onDismiss,
  tone = "error",
}: {
  action?: ReactNode;
  children: ReactNode;
  className?: string;
  dismissLabel: string;
  onDismiss?: () => void;
  tone?: "error" | "warning";
}) {
  return (
    <InlineNotice
      tone={tone}
      className={className}
      action={action}
      closeLabel={onDismiss ? dismissLabel : undefined}
      onDismiss={onDismiss}
    >
      {children}
    </InlineNotice>
  );
}
