import { useDesktopUpdateStorage } from "@/hooks/useDesktopUpdateStorage";
import { formatFileSize } from "@/shared/lib/fileSize";
import { useRef, useState } from "react";
import { OperationStatus } from "./OperationStatus";
import {
  Button,
  Checkbox,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogCloseButton,
  DialogBody,
  DialogFooter,
} from "@/components/ui";
import {
  formatSidebarVersionLabel,
  isLocalBuildVersion,
  upgradeErrorMessage,
  upgradeStatusLabel,
} from "@/models/upgradeStatus";
import type { UpgradePhase, UpgradeStatus } from "@/models/upgradeStatus";
import type { TranslateFn } from "@/models/conversations";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";

export type UpgradeModalProps = {
  appVersion?: string;
  onApply: (keepPrevious?: boolean) => void | Promise<void>;
  onClose: () => void;
  t: TranslateFn;
  upgradeBusy?: boolean;
  upgradeError?: string;
  upgradePhase: UpgradePhase;
  upgradeStatus?: UpgradeStatus | null;
};

export function UpgradeModal({
  t,
  upgradeStatus,
  appVersion = "",
  upgradePhase,
  upgradeBusy = false,
  upgradeError = "",
  onClose,
  onApply,
}: UpgradeModalProps) {
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const currentVersion = upgradeStatus?.current_version || appVersion || "dev";
  const manualUpgradeRequired = Boolean(
    upgradeStatus?.update_available && upgradeStatus.auto_upgrade_supported === false,
  );
  const visibleError = upgradeError || upgradeErrorMessage(upgradeStatus, t);
  const statusLabel = isLocalBuildVersion(currentVersion)
    ? t("upgradeStatusLocal")
    : manualUpgradeRequired
      ? t("upgradeStatusManualUpgrade")
      : upgradeStatusLabel(visibleError ? "error" : upgradePhase, t);
  const subtitle = manualUpgradeRequired ? t("upgradeManualUpgradeSubtitle") : t("upgradeSubtitle");
  const { storage } = useDesktopUpdateStorage();
  const [keepPrevious, setKeepPrevious] = useState(true);
  const desktopApp = Boolean(getDesktopBridge());
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent
        scrollBody
        className="upgrade-modal"
        onOpenAutoFocus={() => {
          const trigger = document.activeElement;
          if (trigger instanceof HTMLElement && trigger.closest('[role="dialog"]')) returnFocusRef.current = trigger;
        }}
        onCloseAutoFocus={(event) => {
          const trigger = returnFocusRef.current;
          if (!trigger?.isConnected || trigger.matches(":disabled")) return;
          event.preventDefault();
          trigger.focus({ preventScroll: true });
        }}
      >
        <DialogHeader>
          <div>
            <DialogTitle>{t("upgradeTitle")}</DialogTitle>
            <DialogDescription>{subtitle}</DialogDescription>
          </div>
          <DialogCloseButton label={t("close")} />
        </DialogHeader>
        <DialogBody className="flex flex-col gap-3">
          {storage && upgradeStatus?.update_available && !manualUpgradeRequired && upgradePhase !== "done" ? (
            <label className="flex items-start gap-2 text-sm">
              <Checkbox
                checked={keepPrevious}
                disabled={upgradeBusy || upgradeStatus.upgrading}
                onCheckedChange={(value) => setKeepPrevious(value === true)}
              />
              <span>
                <strong>{t("keepPreviousVersion", { size: formatFileSize(storage.currentBytes, "binary") })}</strong>
                <span className="block">{t("keepPreviousVersionHint")}</span>
              </span>
            </label>
          ) : null}
          <div className="upgrade-summary">
            <div className="upgrade-summary-row">
              <span>{t("upgradeCurrentVersion")}</span>
              <strong>{formatSidebarVersionLabel(currentVersion)}</strong>
            </div>
            <div className="upgrade-summary-row">
              <span>{t("upgradeLatestVersion")}</span>
              <strong>
                {upgradeStatus?.latest_version
                  ? formatSidebarVersionLabel(upgradeStatus.latest_version)
                  : t("upgradeNoLatest")}
              </strong>
            </div>
            <div className="upgrade-summary-row">
              <span>{t("upgradeStatus")}</span>
              <strong>{statusLabel}</strong>
            </div>
          </div>
          <OperationStatus phase={visibleError ? "error" : upgradePhase} role={visibleError ? "alert" : "status"}>
            {visibleError ||
              (upgradePhase === "unconfirmed"
                ? t("upgradeUnconfirmedBody")
                : upgradePhase === "manual_restart" || upgradeStatus?.manual_restart_required
                  ? t("upgradeManualRestartBody")
                  : manualUpgradeRequired
                    ? t("upgradeManualUpgradeBody")
                    : upgradePhase === "done"
                      ? t("upgradeDoneBody")
                      : upgradePhase === "restarting" ||
                          upgradePhase === "starting" ||
                          upgradeBusy ||
                          upgradeStatus?.upgrading
                        ? t(desktopApp ? "upgradeContinueUsing" : "upgradeRestartingBody")
                        : desktopApp
                          ? t(upgradeStatus?.downloaded ? "upgradeDesktopDownloadedBody" : "upgradeDesktopConfirmBody")
                          : t("upgradeConfirmBody"))}
          </OperationStatus>
        </DialogBody>
        <DialogFooter>
          {upgradePhase === "done" ? (
            <Button variant="primary" size="md" onClick={() => window.location.reload()}>
              {t("upgradeRefresh")}
            </Button>
          ) : manualUpgradeRequired ||
            upgradePhase === "unconfirmed" ||
            upgradePhase === "manual_restart" ||
            upgradeStatus?.manual_restart_required ? (
            <Button variant="secondaryGray" size="md" onClick={onClose}>
              {t("close")}
            </Button>
          ) : (
            <>
              <Button variant="secondaryGray" size="md" onClick={onClose}>
                {upgradeBusy || upgradeStatus?.upgrading ? t("close") : t("upgradeLater")}
              </Button>
              <Button
                variant="primary"
                size="md"
                disabled={upgradeBusy || upgradeStatus?.upgrading || !upgradeStatus?.update_available}
                onClick={() => onApply(keepPrevious)}
              >
                {upgradeBusy || upgradeStatus?.upgrading
                  ? t("upgradeActionBusy")
                  : t(desktopApp && !upgradeStatus?.downloaded ? "upgradeDownloadAction" : "upgradeConfirm")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
