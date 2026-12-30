import { useMemo, type Ref, type RefObject } from "react";
import { driveFileContentURL, type DriveFile } from "@/api/driveFiles";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { FilePreview } from "@/components/business/ChatSidePanel";
import { DialogCloseButton, DialogContent, DialogHeader, DialogRoot, DialogTitle } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import styles from "./DriveFilePreviewDrawer.module.css";

export default function DriveFilePreviewDrawer({
  driveID,
  path,
  file,
  loading,
  trigger,
  fallbackFocus,
  onClose,
  onDownload,
  panelHost,
  t,
}: {
  driveID: string;
  path: string;
  file?: DriveFile;
  loading: boolean;
  trigger: RefObject<HTMLElement | null>;
  fallbackFocus: RefObject<HTMLElement | null>;
  onClose: () => void;
  onDownload: (name: string) => void;
  panelHost: Ref<HTMLDivElement>;
  t: TranslateFn;
}) {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const mediaType = file?.mime_type ?? "";
  const sizeBytes = file?.size_bytes ?? 0;
  const item = useMemo(() => {
    const url = driveFileContentURL(driveID, path);
    return { id: url, name, mediaType, sizeBytes, previewURL: url, downloadURL: url };
  }, [driveID, path, name, mediaType, sizeBytes]);
  const icon = <FileTypeIcon name={name} mediaType={mediaType} />;
  const header = (
    <DialogHeader className={styles.previewHeader}>
      {icon}
      <strong title={name}>{name}</strong>
      <DialogCloseButton label={t("close")} iconOnly variant="tertiaryGray" />
    </DialogHeader>
  );
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent
        ref={panelHost}
        className={styles.previewDrawer}
        aria-describedby={undefined}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          (trigger.current?.isConnected ? trigger.current : fallbackFocus.current)?.focus({ preventScroll: true });
        }}
      >
        <DialogTitle className="sr-only">{name}</DialogTitle>
        {loading ? (
          <>
            {header}
            <p role="status">{t("attachmentPreviewLoading")}</p>
          </>
        ) : (
          <FilePreview
            item={item}
            sourceKey={item.id}
            onClose={onClose}
            onDownload={() => onDownload(name)}
            t={t}
            titleIcon={icon}
            browserHeader={header}
          />
        )}
      </DialogContent>
    </DialogRoot>
  );
}
