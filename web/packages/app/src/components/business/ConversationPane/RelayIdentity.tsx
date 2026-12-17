import { skipToken, useQuery } from "@tanstack/react-query";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { AuthStatus } from "@/models/auth";
import type { relayIdentity } from "./relayAuthor";
import { useState } from "react";
import { Monitor } from "lucide-react";
import { Button, PopoverRoot, PopoverTrigger, PopoverContent } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import styles from "./RelayIdentity.module.css";

type Identity = NonNullable<ReturnType<typeof relayIdentity>>;

// Cached messages can outlive the login that fetched them.
function AccountDevice({ identity, t, card = false }: { identity: Identity; t: TranslateFn; card?: boolean }) {
  const { data: auth } = useQuery<AuthStatus>({ queryKey: workspaceQueryKeys.authStatus(), queryFn: skipToken });
  const visible = auth?.authenticated && auth.user_uuid === identity.account;
  if (card) return visible ? identity.source : t("relayMessageRemoteDevice");
  return visible ? (
    <>
      {" "}
      · <bdi>{identity.device}</bdi>
    </>
  ) : null;
}

export function RelayAvatar({ identity, className, t }: { identity: Identity; className: string; t: TranslateFn }) {
  const { account, name } = identity;
  const [copied, setCopied] = useState<boolean | null>(null);
  const title = t("profilePreview") + " " + name;
  return (
    <PopoverRoot onOpenChange={() => setCopied(null)}>
      <PopoverTrigger className={className} aria-label={title}>
        {account ? Array.from(name)[0]?.toUpperCase() : <Monitor size="var(--space-4)" aria-hidden="true" />}
      </PopoverTrigger>
      <PopoverContent className={styles.card} aria-label={title}>
        <strong>{name}</strong>
        <span className={styles.origin}>
          AgenticHub · {account ? <AccountDevice identity={identity} t={t} card /> : t("relayRemote")}
        </span>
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
      {identity.account && identity.device && <AccountDevice identity={identity} t={t} />}
    </small>
  );
}
