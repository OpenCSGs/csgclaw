import { useState } from "react";
import { deleteDriveEntry, type DriveFile } from "@/api/driveFiles";
import { DriveDialogContent } from "@/components/business/CloudDrive";
import { Button, DialogBody, DialogFooter, DialogHeader, DialogRoot, DialogTitle, InlineError } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";

export default function DeleteDriveEntriesDialog({
  driveID,
  entries,
  t,
  onDeleted,
  onClose,
}: {
  driveID: string;
  entries: Pick<DriveFile, "name" | "path" | "is_dir">[];
  t: TranslateFn;
  onDeleted: (names: string[]) => void;
  onClose: () => void;
}) {
  const [remaining, setRemaining] = useState(entries);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function confirm() {
    if (busy) return;
    setBusy(true);
    setError("");
    const deleted: string[] = [];
    try {
      for (const entry of remaining) {
        await deleteDriveEntry(driveID, entry.path, entry.is_dir);
        deleted.push(entry.name);
      }
      onClose();
    } catch (err) {
      const unfinished = remaining.slice(deleted.length);
      setRemaining(unfinished);
      setError(t("driveDeleteError", { name: unfinished[0].name, error: localizeAPIError(err, t) }));
    } finally {
      onDeleted(deleted);
      setBusy(false);
    }
  }
  return (
    <DialogRoot open onOpenChange={(open) => !open && !busy && onClose()}>
      <DriveDialogContent scrollBody>
        <DialogHeader>
          <DialogTitle>{t("driveDeleteSelected")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <p>{t("driveDeleteConfirm", { count: remaining.length })}</p>
          <ul className="list-disc pl-5 [overflow-wrap:anywhere]">
            {remaining.map((entry) => (
              <li key={entry.name}>{entry.path}</li>
            ))}
          </ul>
          {error && <InlineError role="alert">{error}</InlineError>}
        </DialogBody>
        <DialogFooter>
          <Button size="sm" disabled={busy} onClick={onClose}>
            {t("cancel")}
          </Button>
          <Button
            size="sm"
            variant="danger"
            loading={busy}
            loadingLabel={t("driveDeleting")}
            onClick={() => void confirm()}
          >
            {t("delete")}
          </Button>
        </DialogFooter>
      </DriveDialogContent>
    </DialogRoot>
  );
}
