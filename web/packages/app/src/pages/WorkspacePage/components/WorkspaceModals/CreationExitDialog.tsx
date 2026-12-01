import {
  Button,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DialogBody,
  InlineError,
} from "@/components/ui";
import type { CreationDraftSaveResult } from "@/hooks/workspace/creationDrafts";
import type { TranslateFn } from "@/models/conversations";
import { useRef } from "react";

type CreationExitDialogProps = {
  open: boolean;
  needsCredentials?: boolean;
  error?: Exclude<CreationDraftSaveResult, true> | "creationDraftDiscardFailed";
  onContinue: () => void;
  onDiscard: () => void;
  onSave: () => void;
  onCloseAutoFocus: (event: Event) => void;
  t: TranslateFn;
};

export function CreationExitDialog({
  open,
  needsCredentials,
  error,
  onContinue,
  onDiscard,
  onSave,
  onCloseAutoFocus,
  t,
}: CreationExitDialogProps) {
  const saveRef = useRef<HTMLButtonElement>(null);

  return (
    <DialogRoot open={open} onOpenChange={(next) => !next && onContinue()}>
      <DialogContent
        role="alertdialog"
        onInteractOutside={(event) => event.preventDefault()}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          saveRef.current?.focus();
        }}
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader>
          <div>
            <DialogTitle>{t("creationExitTitle")}</DialogTitle>
            <DialogDescription size="md">
              {t("creationExitDescription")}
              {needsCredentials ? ` ${t("creationDraftCredentialsOmitted")}` : null}
            </DialogDescription>
          </div>
          <DialogCloseButton label={t("creationExitContinue")} />
        </DialogHeader>
        {error ? (
          <DialogBody>
            <InlineError role="alert">{t(error)}</InlineError>
          </DialogBody>
        ) : null}
        <DialogFooter>
          <Button variant="outlineDanger" onClick={onDiscard}>
            {t("creationExitDiscard")}
          </Button>
          <Button ref={saveRef} variant="primary" onClick={onSave}>
            {t("creationExitSave")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
