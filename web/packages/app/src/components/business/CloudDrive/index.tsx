import { createDriveDirectory } from "@/api/driveFiles";
import { localizeAPIError } from "@/shared/i18n";
import { useId, useRef, useState, type ComponentProps, type FormEvent } from "react";
import {
  Breadcrumb,
  Button,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  Field,
  TextInput,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import styles from "./CloudDrive.module.css";

export function DriveBreadcrumb({
  parts,
  onNavigate,
  includeRoot = true,
  wrap = false,
  t,
}: {
  parts: string[];
  onNavigate: (path: string) => void;
  includeRoot?: boolean;
  wrap?: boolean;
  t: TranslateFn;
}) {
  const labels = includeRoot ? [t("driveAllProjects"), ...parts] : parts;
  return (
    <Breadcrumb
      className={styles.path}
      wrap={wrap}
      aria-label={t("driveLocation")}
      overflowLabel={t("chatBreadcrumbShowEarlier")}
      dividerSrc="icons/chevron.svg"
      dividerSize={12}
      items={labels.map((label, index) => ({
        label,
        current: index === labels.length - 1,
        onClick: () => onNavigate(parts.slice(0, index + (includeRoot ? 0 : 1)).join("/")),
      }))}
    />
  );
}

export function DriveDialogContent(
  props: Omit<ComponentProps<typeof DialogContent>, "className" | "overlayClassName">,
) {
  return (
    <DialogContent
      aria-describedby={undefined}
      className={styles.dialog}
      overlayClassName={styles.overlay}
      {...props}
    />
  );
}

export function CreateDriveDirectoryDialog({
  kind,
  parent,
  driveID,
  requireMount,
  initialName = "",
  onClose,
  onCreated,
  onCloseAutoFocus,
  t,
}: {
  kind: "project" | "folder";
  parent: string;
  driveID: string;
  requireMount?: boolean;
  initialName?: string;
  onClose: () => void;
  onCreated: (path: string) => void;
  onCloseAutoFocus?: (event: Event) => void;
  t: TranslateFn;
}) {
  const formID = useId();
  const input = useRef<HTMLInputElement>(null);
  const [name, setName] = useState(initialName);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>();

  async function create(event: FormEvent) {
    event.preventDefault();
    event.stopPropagation();
    const trimmed = name.trim();
    if (!trimmed || pending) return;
    if (trimmed === "." || trimmed === ".." || /[\\/]/.test(trimmed)) {
      setError({ code: "drive_file_invalid_path" });
      return;
    }
    const path = parent ? parent + "/" + trimmed : trimmed;
    setPending(true);
    try {
      await createDriveDirectory(driveID, path, requireMount);
    } catch (cause) {
      setError(cause);
      setPending(false);
      return;
    }
    onCreated(path);
  }

  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <DriveDialogContent
        scrollBody
        onOpenAutoFocus={(event) => {
          if (!input.current) return;
          event.preventDefault();
          input.current.focus();
          input.current.setSelectionRange(name.length, name.length);
        }}
        onCloseAutoFocus={onCloseAutoFocus}
        onKeyDown={(event) => {
          if (event.key === "Escape" && !event.nativeEvent.isComposing && !pending) {
            event.stopPropagation();
            onClose();
          }
        }}
      >
        <DialogHeader>
          <DialogTitle>{t(kind === "project" ? "driveNewProject" : "driveNewFolder")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <form id={formID} onSubmit={create}>
            <Field
              as="div"
              className={styles.createField}
              label={t(kind === "project" ? "driveProjectName" : "driveFolderName")}
              hint={t("driveCreateLocation", {
                path: [t("driveAllProjects"), ...parent.split("/").filter(Boolean)].join(" / "),
              })}
              error={error != null ? localizeAPIError(error, t) : undefined}
            >
              <TextInput
                ref={input}
                required
                readOnly={pending}
                value={name}
                onChange={(event) => {
                  setName(event.target.value);
                  setError(undefined);
                }}
                onKeyDown={(event) => {
                  if (event.key === "Enter" && (event.nativeEvent.isComposing || event.keyCode === 229))
                    event.preventDefault();
                }}
              />
            </Field>
          </form>
        </DialogBody>
        <DialogFooter>
          <Button type="button" size="sm" disabled={pending} onClick={onClose}>
            {t("cancel")}
          </Button>
          <Button
            type="submit"
            form={formID}
            size="sm"
            disabled={!name.trim()}
            loading={pending}
            loadingLabel={t("driveWriting")}
          >
            {t("create")}
          </Button>
        </DialogFooter>
      </DriveDialogContent>
    </DialogRoot>
  );
}
