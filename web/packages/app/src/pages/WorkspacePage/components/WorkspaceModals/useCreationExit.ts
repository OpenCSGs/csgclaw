import type { CreationDraftSaveResult } from "@/hooks/workspace/creationDrafts";
import { useRef, useState, type FocusEvent } from "react";

export type CreationDraftExit = {
  content: () => { filled: boolean; needsCredentials?: boolean };
  save: () => CreationDraftSaveResult;
  discard: () => boolean;
};

type PendingExit = {
  exit: () => void;
  needsCredentials?: boolean;
  error?: Exclude<CreationDraftSaveResult, true> | "creationDraftDiscardFailed";
};

export function useCreationExit(busy: boolean, draft?: CreationDraftExit, hasUncommittedInput = false) {
  const [opener] = useState(() => (document.activeElement instanceof HTMLElement ? document.activeElement : null));
  const [pendingExit, setPendingExit] = useState<PendingExit | null>(null);
  const editingFocus = useRef<HTMLElement | null>(null);

  function requestExit(exit: () => void) {
    if (busy || pendingExit) return;
    const content = draft?.content();
    if (!hasUncommittedInput && !content?.filled) {
      if (!draft || draft.discard()) exit();
      else setPendingExit({ exit, error: "creationDraftDiscardFailed" });
      return;
    }
    setPendingExit({ exit, needsCredentials: content?.needsCredentials });
  }

  function leave() {
    editingFocus.current = null;
    setPendingExit(null);
    pendingExit?.exit();
  }

  return {
    requestExit,
    rememberEditingFocus: (event: FocusEvent<HTMLDivElement>) => {
      const { currentTarget, target } = event;
      if (
        target instanceof HTMLElement &&
        target !== currentTarget &&
        currentTarget.contains(target) &&
        target.closest('[role="dialog"]') === currentTarget
      ) {
        editingFocus.current = target;
      }
    },
    restoreOpener: (event: Event) => {
      event.preventDefault();
      if (opener?.isConnected) opener.focus();
    },
    confirmation: {
      open: pendingExit !== null,
      needsCredentials: pendingExit?.needsCredentials,
      error: pendingExit?.error,
      onContinue: () => setPendingExit(null),
      onDiscard: () => {
        if (busy || !pendingExit) return;
        if (draft && !draft.discard()) {
          setPendingExit({ ...pendingExit, error: "creationDraftDiscardFailed" });
          return;
        }
        leave();
      },
      onSave: () => {
        if (busy || !pendingExit) return;
        const saved = hasUncommittedInput ? "creationDraftSaveFailed" : (draft?.save() ?? "creationDraftSaveFailed");
        if (saved !== true) {
          setPendingExit({ ...pendingExit, error: saved });
          return;
        }
        leave();
      },
      onCloseAutoFocus: (event: Event) => {
        event.preventDefault();
        if (editingFocus.current?.isConnected) editingFocus.current.focus();
      },
    },
  };
}
