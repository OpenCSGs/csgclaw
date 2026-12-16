import type { IMMessage, TranslateFn } from "@/models/conversations";

function label(value: unknown) {
  return typeof value === "string" ? value.trim() : "";
}

export function relayIdentity(message: IMMessage, t: TranslateFn) {
  const meta = message.metadata;
  if (meta?.relay_origin !== true) return null;
  const account = label(meta.relay_account);
  const device = label(meta.relay_device);
  const name = account
    ? label(meta.relay_account_name) || account
    : device
      ? t("relayMessageDevice", { device })
      : t("relayMessageRemoteDevice");
  return {
    name,
    account,
    device,
    source: device ? t("relayMessageDevice", { device }) : t("relayMessageRemoteDevice"),
  };
}
