import { BookMarked, ExternalLink, RefreshCw } from "lucide-react";
import { Button, LinkButton, Tooltip } from "@/components/ui";
import { scionURL } from "@/models/scion";
import type { TranslateFn } from "@/models/conversations";
import styles from "./ScionFiles.module.css";

export function ScionHeader({
  repo,
  href = scionURL(repo),
  t,
  busy,
  onRefresh,
}: {
  repo: string;
  href?: string;
  t: TranslateFn;
  busy: boolean;
  onRefresh: () => void;
}) {
  return (
    <header className={styles.header}>
      <div className={styles.repository} title={repo}>
        <BookMarked size={16} />
        <span>{repo}</span>
      </div>
      <Tooltip content={t("scionRefresh")}>
        <Button
          size="sm"
          iconOnly
          variant="tertiaryGray"
          disabled={busy}
          aria-label={t("scionRefresh")}
          onClick={onRefresh}
        >
          <RefreshCw size={15} />
        </Button>
      </Tooltip>
      <Tooltip content={t("scionOpenMenu")}>
        <LinkButton
          href={href}
          target="_blank"
          rel="noreferrer"
          size="sm"
          variant="tertiaryGray"
          aria-label={t("scionOpenMenu")}
        >
          <ExternalLink size={15} aria-hidden="true" />
        </LinkButton>
      </Tooltip>
    </header>
  );
}
