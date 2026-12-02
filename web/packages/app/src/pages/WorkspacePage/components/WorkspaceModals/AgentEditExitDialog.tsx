import { useRef } from "react";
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

type AgentEditExitDialogProps = {
  open: boolean;
  onContinue: () => void;
  onDiscard: () => void;
  onCloseAutoFocus: (event: Event) => void;
  t: TranslateFn;
};

export function AgentEditExitDialog({ open, onContinue, onDiscard, onCloseAutoFocus, t }: AgentEditExitDialogProps) {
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
            <DialogTitle>{t("agentEditExitTitle")}</DialogTitle>
            <DialogDescription size="md">{t("agentEditExitDescription")}</DialogDescription>
          </div>
        </DialogHeader>
        <DialogFooter>
          <Button variant="secondaryGray" onClick={onDiscard}>
            {t("agentEditExitDiscard")}
          </Button>
          <Button ref={continueRef} variant="primary" onClick={onContinue}>
            {t("agentEditExitContinue")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
