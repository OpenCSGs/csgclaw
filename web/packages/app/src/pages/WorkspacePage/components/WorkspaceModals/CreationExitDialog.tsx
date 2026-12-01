import {
  Button,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { useRef } from "react";

type CreationExitDialogProps = {
  kind: "agent" | "team";
  open: boolean;
  onContinue: () => void;
  onDiscard: () => void;
  onCloseAutoFocus: (event: Event) => void;
  t: TranslateFn;
};

export function CreationExitDialog({
  kind,
  open,
  onContinue,
  onDiscard,
  onCloseAutoFocus,
  t,
}: CreationExitDialogProps) {
  const continueRef = useRef<HTMLButtonElement>(null);

  return (
    <DialogRoot open={open} onOpenChange={(next) => !next && onContinue()}>
      <DialogContent
        role="alertdialog"
        onInteractOutside={(event) => event.preventDefault()}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          continueRef.current?.focus();
        }}
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader>
          <div>
            <DialogTitle>{t("creationExitTitle")}</DialogTitle>
            <DialogDescription size="md">
              {t(kind === "agent" ? "agentCreationExitDescription" : "teamCreationExitDescription")}
            </DialogDescription>
          </div>
        </DialogHeader>
        <DialogFooter>
          <Button variant="secondaryGray" onClick={onDiscard}>
            {t("creationExitDiscard")}
          </Button>
          <Button ref={continueRef} variant="primary" onClick={onContinue}>
            {t("creationExitContinue")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
