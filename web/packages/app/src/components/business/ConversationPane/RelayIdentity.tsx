import type { relayIdentity } from "./relayAuthor";
import { useState } from "react";
import { Monitor } from "lucide-react";
import { Button, PopoverRoot, PopoverTrigger, PopoverContent } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import styles from "./RelayIdentity.module.css";

type Identity = NonNullable<ReturnType<typeof relayIdentity>>;

export function RelayAvatar({ identity, className, t }: { identity: Identity; className: string; t: TranslateFn }) {
  const { account, name, source } = identity;
  const [copied, setCopied] = useState<boolean | null>(null);
  const title = t("profilePreview") + " " + name;
  return (
    <PopoverRoot onOpenChange={() => setCopied(null)}>
      <PopoverTrigger className={className} aria-label={title}>
        {account ? Array.from(name)[0]?.toUpperCase() : <Monitor size="var(--space-4)" aria-hidden="true" />}
      </PopoverTrigger>
      <PopoverContent className={styles.card} aria-label={title}>
        <strong>{name}</strong>
        <span className={styles.origin}>AgenticHub · {account ? source : t("relayRemote")}</span>
        {account && (
          <>
            <div>
              {t("relayAccountID")} · <bdi className={styles.id}>{account}</bdi>
            </div>
            <Button
              size="sm"
              variant="secondaryGray"
              onClick={async () => setCopied(await writeTextToClipboard(account))}
            >
              {t("copyToClipboard")}
            </Button>
            {copied !== null && <span role="status">{t(copied ? "copiedToClipboard" : "copyTextFailed")}</span>}
          </>
        )}
      </PopoverContent>
    </PopoverRoot>
  );
}

export function RelaySource({ identity, t }: { identity: Identity; t: TranslateFn }) {
  return (
    <small className={styles.origin}>
      {" "}
      · {t("relayRemote")}
      {identity.account && identity.device ? (
        <>
          {" "}
          · <bdi>{identity.device}</bdi>
        </>
      ) : null}
    </small>
  );
}
