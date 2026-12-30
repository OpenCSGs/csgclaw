import { useContext } from "react";
import { createPortal } from "react-dom";
import { ScionContext, RoomHeaderHost } from "@/components/business/ScionContext";
import { BookMarked, ExternalLink, RefreshCw } from "lucide-react";
import { IconButton, LinkButton } from "@/components/ui";
import { scionURL } from "@/models/scion";
import type { TranslateFn } from "@/models/conversations";
import { PanelTooltip } from "./PanelTooltip";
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
  const compact = Boolean(useContext(ScionContext));
  const host = useContext(RoomHeaderHost);
  const externalLink = (
    <PanelTooltip content={compact ? t("scionOpenMenu") + " · " + repo : t("scionOpenMenu")}>
      <LinkButton
        href={href}
        target="_blank"
        rel="noreferrer"
        size="sm"
        variant="tertiaryGray"
        className={compact ? styles.repoLink : undefined}
        aria-label={t("scionOpenMenu")}
      >
        {compact && <span className={styles.repoName}>{repo.split("/").at(-1)}</span>}
        <ExternalLink size={compact ? 13 : 15} aria-hidden="true" />
      </LinkButton>
    </PanelTooltip>
  );
  const header = (
    <div className={styles.header} data-room-repo={compact || undefined}>
      {compact ? (
        externalLink
      ) : (
        <div className={styles.repository} title={repo}>
          <BookMarked size={16} />
          <span>{repo}</span>
        </div>
      )}
      <PanelTooltip content={t("scionRefresh")}>
        <IconButton
          size="sm"
          variant="tertiaryGray"
          icon={<RefreshCw />}
          iconSize={16}
          label={t("scionRefresh")}
          disabled={busy}
          onClick={onRefresh}
        />
      </PanelTooltip>
      {!compact && externalLink}
    </div>
  );
  return host ? createPortal(header, host) : header;
}
