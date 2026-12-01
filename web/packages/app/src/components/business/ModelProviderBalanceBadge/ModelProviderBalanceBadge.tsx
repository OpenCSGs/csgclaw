import { Wallet } from "lucide-react";
import type { LocaleCode, TranslateFn } from "@/models/conversations";
import {
  modelProviderBalanceBadgeText,
  modelProviderBalanceDetailLines,
  modelProviderBalanceTimingLines,
  modelProviderBalanceTone,
  type ModelProviderBalance,
} from "@/models/modelProviderBalance";
import { classNames } from "@/shared/lib/classNames";
import styles from "./ModelProviderBalanceBadge.module.css";

function documentLocale(): LocaleCode {
  return typeof document === "undefined" ? "zh" : document.documentElement.lang;
}

export function modelProviderQuotaGroupDescription(balance: ModelProviderBalance | undefined, t: TranslateFn): string {
  if (balance?.kind !== "quota") return "";

  const locale = documentLocale();
  const badgeText = modelProviderBalanceBadgeText(balance, t, locale);
  return modelProviderBalanceTimingLines(balance, t, locale)
    .filter((line) => line !== badgeText)
    .join(" · ");
}

type ModelProviderBalanceBadgeProps = {
  balance?: ModelProviderBalance;
  compact?: boolean;
  locale?: LocaleCode;
  t: TranslateFn;
  className?: string;
};

export function ModelProviderBalanceBadge({
  balance,
  compact = false,
  locale = documentLocale(),
  t,
  className,
}: ModelProviderBalanceBadgeProps) {
  const text = modelProviderBalanceBadgeText(balance, t, locale);
  if (!balance || !text) {
    return null;
  }
  const lines = modelProviderBalanceDetailLines(balance, t, locale);
  const tone = modelProviderBalanceTone(balance);
  return (
    <span
      className={classNames(styles.badge, className)}
      data-role="model-provider-balance"
      data-tone={tone}
      data-compact={compact ? "true" : undefined}
      title={lines.join("\n")}
    >
      {compact ? null : <Wallet aria-hidden="true" />}
      <span className={styles.value}>{text}</span>
    </span>
  );
}
