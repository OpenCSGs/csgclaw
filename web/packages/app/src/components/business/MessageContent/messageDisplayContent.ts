import type { MessageContentProps } from "./types";

// Delivery-specific labels are for display only. Copy uses the message source.
export function messageDisplayContent(
  content: string | null | undefined,
  metadata: Record<string, unknown> | null | undefined,
  t?: MessageContentProps["t"],
): string {
  const delivery = metadata?.csgclaw;
  const interrupted =
    delivery &&
    typeof delivery === "object" &&
    "delivery_kind" in delivery &&
    delivery.delivery_kind === "turn_stopped";
  return interrupted && t ? t("conversationInterrupted") : String(content ?? "");
}
