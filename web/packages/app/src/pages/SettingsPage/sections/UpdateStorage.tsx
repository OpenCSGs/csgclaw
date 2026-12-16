import { useState } from "react";
import { Button } from "@/components/ui";
import { useDesktopUpdateStorage } from "@/hooks/useDesktopUpdateStorage";
import type { TranslateFn } from "@/models/conversations";
import { formatFileSize } from "@/shared/lib/fileSize";
import { confirmWithFocusRecovery } from "@/shared/platform/confirm";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";
import styles from "./VersionSection.module.css";

type Category = "versions" | "cache";

export function UpdateStorage({ t, disabled }: { t: TranslateFn; disabled: boolean }) {
  const { storage, failed, refresh } = useDesktopUpdateStorage();
  const [busy, setBusy] = useState<Category | null>(null);
  const [error, setError] = useState(false);

  async function clean(kind: Category) {
    const bridge = getDesktopBridge();
    if (
      busy ||
      !bridge?.cleanUpdateStorage ||
      !confirmWithFocusRecovery(t(kind === "versions" ? "removeVersionsConfirm" : "removeCacheConfirm"))
    )
      return;
    setBusy(kind);
    setError(false);
    try {
      await bridge.cleanUpdateStorage(kind);
    } catch {
      setError(true);
    } finally {
      setBusy(null);
      refresh();
    }
  }

  if (failed)
    return (
      <div role="alert" className={styles.storageRow}>
        {t("updateStorageUnavailable")}
        <Button variant="linkGray" size="sm" onClick={refresh}>
          {t("retry")}
        </Button>
      </div>
    );
  if (!storage) return null;
  const { versions, cacheBytes, reservedBytes } = storage;
  const versionsBytes = versions.reduce((sum, item) => sum + item.bytes, 0);
  return (
    <div className="grid min-w-0 gap-3">
      <div className={styles.storageRow}>
        <div>
          <strong>
            {t("previousVersions")} · {formatFileSize(versionsBytes, "binary")}
          </strong>
          <p className={styles.upgradeNote}>
            {versions.map((item) => "v" + item.version).join(", ") || t("noPreviousVersions")}
          </p>
        </div>
        <Button
          size="sm"
          variant="secondaryGray"
          disabled={disabled || !!busy || !versions.length}
          loading={busy === "versions"}
          onClick={() => void clean("versions")}
        >
          {t("removePreviousVersions")}
        </Button>
      </div>
      <div className={styles.storageRow}>
        <div>
          <strong>
            {t("updateCache")} · {formatFileSize(cacheBytes, "binary")}
          </strong>
          <p className={styles.upgradeNote}>
            {t("updateCacheReserved", { size: formatFileSize(reservedBytes, "binary") })}
          </p>
        </div>
        <Button
          size="sm"
          variant="secondaryGray"
          disabled={disabled || !!busy || !cacheBytes}
          loading={busy === "cache"}
          onClick={() => void clean("cache")}
        >
          {t("removeUpdateCache")}
        </Button>
      </div>
      {error ? <p role="alert">{t("updateCleanupFailed")}</p> : null}
    </div>
  );
}
