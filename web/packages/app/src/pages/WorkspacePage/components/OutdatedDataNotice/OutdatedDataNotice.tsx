import { dismissOutdatedDataNotice } from "@/api/app";
import { useWorkspaceBootstrapConfigQuery, workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { RuntimeBootstrapConfig } from "@/models/agents";
import type { TranslateFn } from "@/models/conversations";
import { useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, X } from "lucide-react";
import { useState } from "react";
import styles from "./OutdatedDataNotice.module.css";

type OutdatedDataNoticeProps = {
  closeLabel: string;
  t: TranslateFn;
};

export function OutdatedDataNotice({ closeLabel, t }: OutdatedDataNoticeProps) {
  const queryClient = useQueryClient();
  const bootstrapConfigQuery = useWorkspaceBootstrapConfigQuery();
  const [dismissed, setDismissed] = useState(false);
  const notice = bootstrapConfigQuery.data?.outdated_data_notice;
  const backupPath = String(notice?.backup_path || "").trim();

  if (dismissed || !backupPath) {
    return null;
  }

  const handleDismiss = () => {
    setDismissed(true);
    queryClient.setQueryData<RuntimeBootstrapConfig | null>(workspaceQueryKeys.bootstrapConfig(), (current) =>
      current ? { ...current, outdated_data_notice: null } : current,
    );
    void dismissOutdatedDataNotice().catch(() => {
      // Keep the banner dismissed for this session even if the server request fails.
    });
  };

  return (
    <div className={styles.viewport} data-app-top-notice="" aria-live="polite" aria-atomic="true">
      <div className={styles.card} role="alert">
        <div className={styles.body}>
          <span className={styles.icon} aria-hidden="true">
            <AlertTriangle size={18} strokeWidth={2.2} />
          </span>
          <span className={styles.text}>
            <strong className={styles.title}>
              {t(notice?.models_only ? "outdatedModelsNoticeTitle" : "outdatedDataNoticeTitle")}
            </strong>
            <span className={styles.message}>
              {t(notice?.models_only ? "outdatedModelsNoticeMessage" : "outdatedDataNoticeMessage", {
                path: backupPath,
              })}
            </span>
          </span>
        </div>
        <button
          type="button"
          className={styles.close}
          aria-label={closeLabel}
          title={closeLabel}
          onClick={handleDismiss}
        >
          <X size={16} strokeWidth={2.3} aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}
