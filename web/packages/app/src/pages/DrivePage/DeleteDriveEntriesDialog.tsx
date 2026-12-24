import { useLayoutEffect, useRef, useState } from "react";
import { deleteDriveEntry, type DriveFile } from "@/api/driveFiles";
import { DriveDialogContent } from "@/components/business/CloudDrive";
import { Button, DialogBody, DialogFooter, DialogHeader, DialogRoot, DialogTitle, InlineError } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";

export default function DeleteDriveEntriesDialog({
  driveID,
  entries,
  entryTypes,
  t,
  onDeleted,
  onClose,
}: {
  driveID: string;
  entries: Pick<DriveFile, "name" | "path" | "is_dir">[];
  entryTypes: ReadonlyMap<string, boolean> | null;
  t: TranslateFn;
  onDeleted: (names: string[]) => void;
  onClose: () => void;
}) {
  const [remaining, setRemaining] = useState(entries);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef(new Set<(typeof entries)[number]>());
  useLayoutEffect(() => {
    const valid = remaining.filter((entry) => entryTypes?.get(entry.name) === entry.is_dir);
    pending.current = new Set(valid);
    if (!valid.length) onClose();
    else if (valid.length !== remaining.length) {
      setRemaining(valid);
      setError("");
    }
    return () => pending.current.clear();
  }, [entryTypes, remaining, onClose]);

  async function confirm() {
    if (busy) return;
    setBusy(true);
    setError("");
    const deleted = new Set<string>();
    try {
      for (const entry of remaining) {
        // A refresh may remove an item while the preceding request is in flight.
        if (!pending.current.has(entry)) continue;
        try {
          await deleteDriveEntry(driveID, entry.path, entry.is_dir);
          deleted.add(entry.name);
        } catch (err) {
          if (!pending.current.has(entry)) continue;
          setRemaining((items) => items.filter((item) => !deleted.has(item.name)));
          setError(t("driveDeleteError", { name: entry.name, error: localizeAPIError(err, t) }));
          return;
        }
      }
      if (pending.current.size) onClose();
    } finally {
      onDeleted([...deleted]);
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
