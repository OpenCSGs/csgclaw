import type { ReactNode } from "react";
import { InlineNotice, LinkButton } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";

export function AgentSaveError({
  children,
  billingURL,
  t,
}: {
  children: ReactNode;
  billingURL?: string;
  t: TranslateFn;
}) {
  return (
    <InlineNotice
      tone="error"
      action={
        billingURL ? (
          <LinkButton size="sm" variant="primary" href={billingURL} target="_blank" rel="noopener noreferrer">
            {t("rechargeAccount")}
          </LinkButton>
        ) : null
      }
    >
      {children}
    </InlineNotice>
  );
}
