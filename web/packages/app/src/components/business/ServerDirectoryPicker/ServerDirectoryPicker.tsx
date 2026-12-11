import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUp, Folder, House } from "lucide-react";
import { listServerDirectories } from "@/api/agents";
import {
  Button,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";

export function ServerDirectoryPicker({
  initialPath,
  error,
  onChoose,
  onClose,
  onCloseAutoFocus,
  t,
}: {
  initialPath: string;
  error?: string;
  onChoose: (path: string) => boolean | Promise<boolean>;
  onClose: () => void;
  onCloseAutoFocus: (event: Event) => void;
  t: TranslateFn;
}) {
  const [path, setPath] = useState(initialPath);
  const [saving, setSaving] = useState(false);
  const query = useQuery({
    queryKey: ["server-directories", path],
    queryFn: ({ signal }) => listServerDirectories(path, signal),
    retry: false,
    refetchOnMount: "always",
  });
  const directory = query.data;
  async function choose() {
    if (!directory || saving || query.isFetching || query.isError) return;
    setSaving(true);
    try {
      if (await onChoose(directory.path)) onClose();
    } finally {
      setSaving(false);
    }
  }

  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
    >
      <DialogContent onCloseAutoFocus={onCloseAutoFocus}>
        <DialogHeader>
          <DialogTitle>{t("serverDirectoryChoose")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="secondaryGray" onClick={() => setPath("")} disabled={saving || !path}>
              <House size={16} aria-hidden="true" />
              {t("serverDirectoryHome")}
            </Button>
            <Button
              size="sm"
              variant="secondaryGray"
              onClick={() => directory?.parent && setPath(directory.parent)}
              disabled={saving || query.isFetching || !directory?.parent}
            >
              <ArrowUp size={16} aria-hidden="true" />
              {t("serverDirectoryParent")}
            </Button>
          </div>
          <p className="my-2 wrap-anywhere" dir="auto">
            {directory?.path || path}
          </p>
          <div className="max-h-[40vh] overflow-y-auto">
            {query.isFetching ? (
              <p role="status">{t("driveLoading")}</p>
            ) : query.isError ? (
              <div role="alert">
                <p>{localizeAPIError(query.error, t, t("errors.server_directory_unavailable"))}</p>
                <Button size="sm" onClick={() => void query.refetch()}>
                  {t("driveRetry")}
                </Button>
              </div>
            ) : directory?.directories.length ? (
              <ul className="grid gap-1">
                {directory.directories.map((child) => (
                  <li key={child.path}>
                    <Button size="sm" variant="tertiaryGray" disabled={saving} onClick={() => setPath(child.path)}>
                      <Folder size={16} aria-hidden="true" />
                      <span className="wrap-anywhere" dir="auto">
                        {child.name}
                      </span>
                    </Button>
                  </li>
                ))}
              </ul>
            ) : (
              <p>{t("serverDirectoryEmpty")}</p>
            )}
          </div>
          {error && <p role="alert">{error}</p>}
        </DialogBody>
        <DialogFooter>
          <Button size="sm" variant="secondaryGray" onClick={onClose} disabled={saving}>
            {t("cancel")}
          </Button>
          <Button
            size="sm"
            disabled={!directory || query.isError || query.isFetching || saving}
            onClick={() => void choose()}
          >
            {t("taskConfigurationApply")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
